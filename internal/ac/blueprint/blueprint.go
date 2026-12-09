// Package blueprint validates mioty blueprints and decodes payloads with them. A
// blueprint is the JSON description of the payload formats of an end-point type, defined
// by the mioty Application Layer Specification.
//
// The work is done by a JavaScript engine that runs inside the program, in a pure Go
// interpreter. The engine is a file: it has to define the global object MiotyALB with
// the functions validate, decodeHex and runSelfTest, and the self-test has to pass
// before the engine is used.
package blueprint

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/dop251/goja"
)

// Finding is one problem the engine reports.
type Finding struct {
	ID       string `json:"id"`
	Severity string `json:"severity"` // error, warning or info
	Message  string `json:"message"`
	Path     string `json:"path,omitempty"`
}

// Validation is the result of checking a blueprint.
type Validation struct {
	OK       bool      `json:"ok"`
	Findings []Finding `json:"findings"`
}

// Decoded is the result of decoding one payload.
type Decoded struct {
	OK       bool           `json:"ok"`
	Values   map[string]any `json:"values"`
	Fields   []Field        `json:"fields,omitempty"`
	Findings []Finding      `json:"findings,omitempty"`
}

// Field is one decoded field with its unit and label. Hidden fields are not in Values.
type Field struct {
	Name   string `json:"name"`
	Label  string `json:"label,omitempty"`
	Unit   string `json:"unit,omitempty"`
	Value  any    `json:"value"`
	Hidden bool   `json:"hidden,omitempty"`
}

// Engine runs the JavaScript engine. It is safe for concurrent use, calls run one after
// the other.
type Engine struct {
	mu      sync.Mutex
	vm      *goja.Runtime
	api     *goja.Object
	parse   goja.Callable
	strfy   goja.Callable
	Version string
	// Timeout ends a call that takes longer, e.g. a blueprint that never terminates.
	Timeout time.Duration
}

// Load runs the engine source and its self-test.
func Load(src []byte) (*Engine, error) {
	vm := goja.New()
	if _, err := vm.RunString(string(src)); err != nil {
		return nil, fmt.Errorf("blueprint engine: %w", err)
	}
	apiV := vm.Get("MiotyALB")
	if apiV == nil || goja.IsUndefined(apiV) {
		return nil, errors.New("blueprint engine: the file defines no MiotyALB object")
	}
	e := &Engine{vm: vm, api: apiV.ToObject(vm), Timeout: 2 * time.Second}
	jsonObj := vm.Get("JSON").ToObject(vm)
	e.parse, _ = goja.AssertFunction(jsonObj.Get("parse"))
	e.strfy, _ = goja.AssertFunction(jsonObj.Get("stringify"))
	for _, fn := range []string{"validate", "decodeHex", "runSelfTest"} {
		if _, ok := goja.AssertFunction(e.api.Get(fn)); !ok {
			return nil, fmt.Errorf("blueprint engine: MiotyALB.%s is missing", fn)
		}
	}
	if v := e.api.Get("version"); v != nil {
		e.Version = v.String()
	}
	var st struct {
		Pass     bool     `json:"pass"`
		Failures []string `json:"failures"`
	}
	if err := e.call(&st, "runSelfTest"); err != nil {
		return nil, err
	}
	if !st.Pass {
		return nil, fmt.Errorf("blueprint engine: self-test failed: %s", strings.Join(st.Failures, "; "))
	}
	return e, nil
}

// call runs MiotyALB.name(args...) and decodes its JSON form into out. Arguments of type
// json.RawMessage are passed as parsed JSON, others as they are.
func (e *Engine) call(out any, name string, args ...any) (err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	fn, _ := goja.AssertFunction(e.api.Get(name))
	vals := make([]goja.Value, len(args))
	for i, a := range args {
		if raw, ok := a.(json.RawMessage); ok {
			v, err := e.parse(goja.Undefined(), e.vm.ToValue(string(raw)))
			if err != nil {
				return fmt.Errorf("blueprint: %w", err)
			}
			vals[i] = v
		} else {
			vals[i] = e.vm.ToValue(a)
		}
	}
	if e.Timeout > 0 {
		fired := make(chan struct{})
		t := time.AfterFunc(e.Timeout, func() {
			e.vm.Interrupt("time limit of " + e.Timeout.String() + " reached")
			close(fired)
		})
		defer func() {
			if !t.Stop() {
				<-fired // a late interrupt would otherwise hit the next call
			}
			e.vm.ClearInterrupt()
		}()
	}
	res, err := fn(e.api, vals...)
	if err != nil {
		var ex *goja.Exception
		if errors.As(err, &ex) {
			return fmt.Errorf("blueprint: %s", ex.Value().String())
		}
		return fmt.Errorf("blueprint: %w", err)
	}
	js, err := e.strfy(goja.Undefined(), res)
	if err != nil {
		return fmt.Errorf("blueprint: %w", err)
	}
	dec := json.NewDecoder(strings.NewReader(js.String()))
	dec.UseNumber()
	return dec.Decode(out)
}

// Validate checks a blueprint, given as JSON text.
func (e *Engine) Validate(bp []byte) (Validation, error) {
	var v Validation
	err := e.call(&v, "validate", string(bp), map[string]any{})
	if v.Findings == nil {
		v.Findings = []Finding{}
	}
	return v, err
}

// Decode decodes the payload of one format of a blueprint. direction is "uplink" or
// "downlink". calib, if not empty, is a JSON object with calibration values that replace
// those of the blueprint.
func (e *Engine) Decode(bp json.RawMessage, direction string, format int, payload []byte, calib json.RawMessage) (Decoded, error) {
	opts := json.RawMessage(`{}`)
	if len(calib) > 0 {
		opts = json.RawMessage(`{"calibration":` + string(calib) + `}`)
	}
	var d Decoded
	err := e.call(&d, "decodeHex", bp, direction, format, hex.EncodeToString(payload), opts)
	return d, err
}

// TypeEUI returns the typeEui of a blueprint, upper case, without checking the rest.
func TypeEUI(bp []byte) (string, error) {
	var head struct {
		TypeEUI string `json:"typeEui"`
	}
	if err := json.Unmarshal(bp, &head); err != nil {
		return "", fmt.Errorf("blueprint: %w", err)
	}
	if head.TypeEUI == "" {
		return "", errors.New("blueprint: no typeEui")
	}
	return strings.ToUpper(head.TypeEUI), nil
}
