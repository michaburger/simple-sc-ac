package passport

// merge applies patch over target following RFC 7396 (JSON Merge Patch): objects are
// merged member by member, a null member removes the member, every other value replaces
// the target value outright. Neither argument is changed, the result shares no maps or
// slices with them.
func merge(target, patch map[string]any) map[string]any {
	return mergeValue(target, patch).(map[string]any)
}

func mergeValue(target, patch any) any {
	p, ok := patch.(map[string]any)
	if !ok {
		return clone(patch)
	}
	out := map[string]any{}
	if t, ok := target.(map[string]any); ok {
		for k, v := range t {
			out[k] = clone(v)
		}
	}
	for k, v := range p {
		if v == nil {
			delete(out, k)
			continue
		}
		out[k] = mergeValue(out[k], v)
	}
	return out
}

func clone(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[k] = clone(e)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = clone(e)
		}
		return out
	}
	return v
}
