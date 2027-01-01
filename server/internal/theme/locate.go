package theme

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// fault is a manifest value the author has to fix: what is wrong, and the keys
// (or array indexes) that lead to it.
type fault struct {
	at     []string
	reason string
}

func (e *fault) Error() string { return e.reason }

func faultf(at []string, format string, args ...any) error {
	return &fault{at: at, reason: fmt.Sprintf(format, args...)}
}

// withLine puts the theme.json line in front of an error that has one.
func withLine(raw []byte, err error) error {
	var (
		f   *fault
		syn *json.SyntaxError
		typ *json.UnmarshalTypeError
	)
	switch {
	case errors.As(err, &f):
		return fmt.Errorf("theme.json line %d: %w", lineAt(raw, locate(raw, f.at)), err)
	case errors.As(err, &syn):
		return fmt.Errorf("theme.json line %d: %w", lineAt(raw, int(syn.Offset)-1), err)
	case errors.As(err, &typ):
		return fmt.Errorf("theme.json line %d: %w", lineAt(raw, int(typ.Offset)-1), err)
	}
	return err
}

func lineAt(raw []byte, offset int) int {
	return 1 + bytes.Count(raw[:min(max(offset, 0), len(raw))], []byte("\n"))
}

// locate returns the offset of the value at path. A step that is not there
// (a missing "name") stops at the value it is missing from.
func locate(raw []byte, path []string) int {
	base := 0
	for i, step := range path {
		// These two are maps, so their keys are data and "DAY" is not "day".
		exact := i > 0 && (path[i-1] == "images" || path[i-1] == "landing_backgrounds")
		start, end, ok := child(raw[base:], step, exact)
		if !ok {
			break
		}
		raw, base = raw[:base+end], base+start
	}
	return base + len(raw[base:]) - len(bytes.TrimLeft(raw[base:], " \t\r\n"))
}

// child finds one member of the object or array doc starts with. Names match
// the way encoding/json matches them: any case for a struct field, exactly for
// a map key, and the last one wins.
func child(doc []byte, step string, exact bool) (start, end int, ok bool) {
	dec := json.NewDecoder(bytes.NewReader(doc))
	open, err := dec.Token()
	if err != nil {
		return 0, 0, false
	}
	for i := 0; dec.More(); i++ {
		name := strconv.Itoa(i)
		if open == json.Delim('{') {
			key, err := dec.Token()
			if err != nil {
				return 0, 0, false
			}
			name, _ = key.(string)
		}
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return start, end, ok
		}
		if name == step || !exact && strings.EqualFold(name, step) {
			end = int(dec.InputOffset())
			start, ok = end-len(v), true
		}
	}
	return start, end, ok
}
