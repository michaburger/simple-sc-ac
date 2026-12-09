package scaci

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"testing"
)

// A clean close logs no err attribute, a lost connection keeps it.
func TestLogDisconnected(t *testing.T) {
	cases := []struct {
		name    string
		err     error
		wantErr bool
	}{
		{"clean close", nil, false},
		{"end of stream", io.EOF, false},
		{"closed here", net.ErrClosed, false},
		{"lost connection", errors.New("read: connection reset by peer"), true},
	}
	for _, c := range cases {
		var buf bytes.Buffer
		logDisconnected(slog.New(slog.NewJSONHandler(&buf, nil)), c.err)
		var rec map[string]any
		if err := json.Unmarshal(buf.Bytes(), &rec); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if rec["msg"] != "Application Center disconnected" {
			t.Errorf("%s: msg %v", c.name, rec["msg"])
		}
		if _, has := rec["err"]; has != c.wantErr {
			t.Errorf("%s: err attribute present %v, want %v (%s)", c.name, has, c.wantErr, buf.String())
		}
	}
}
