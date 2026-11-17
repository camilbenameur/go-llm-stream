package fields

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"
)

// run feeds chunks to a new Tracker, closes it and returns every event.
func run(chunks [][]byte, opts ...Option) ([]Event, error) {
	var evs []Event
	tr := New(func(ev Event) { evs = append(evs, ev) }, opts...)
	for _, c := range chunks {
		if _, err := tr.Write(c); err != nil {
			return evs, err
		}
	}
	return evs, tr.Close()
}

func whole(s string) [][]byte { return [][]byte{[]byte(s)} }

// bytewise splits s into 1-byte chunks.
func bytewise(s string) [][]byte {
	out := make([][]byte, len(s))
	for i := 0; i < len(s); i++ {
		out[i] = []byte{s[i]}
	}
	return out
}

// brief renders events compactly: "S /a Number", `D /s "text"`, `C /a 1`,
// with a trailing "!" on partial completions.
func brief(evs []Event) []string {
	var out []string
	for _, ev := range evs {
		switch ev.Kind {
		case FieldStart:
			out = append(out, fmt.Sprintf("S %s %s", ev.Path, ev.Type))
		case StringDelta:
			out = append(out, fmt.Sprintf("D %s %q", ev.Path, ev.Delta))
		case FieldComplete:
			s := fmt.Sprintf("C %s %s", ev.Path, ev.Value)
			if ev.Partial {
				s += " !"
			}
			out = append(out, s)
		}
	}
	return out
}

// withoutDeltas drops StringDelta events and merges nothing else, so runs with
// different chunking can be compared.
func withoutDeltas(evs []Event) []Event {
	var out []Event
	for _, ev := range evs {
		if ev.Kind != StringDelta {
			out = append(out, ev)
		}
	}
	return out
}

// deltasByPath concatenates the deltas of every string field.
func deltasByPath(evs []Event) map[string]string {
	m := map[string]string{}
	for _, ev := range evs {
		if ev.Kind == StringDelta {
			m[ev.Path] += ev.Delta
		}
	}
	return m
}

// rootValue returns the Value of the FieldComplete event for the root.
func rootValue(evs []Event) (json.RawMessage, bool) {
	for _, ev := range evs {
		if ev.Kind == FieldComplete && ev.Path == "" {
			return ev.Value, true
		}
	}
	return nil, false
}

// resolve follows an RFC 6901 pointer in a value decoded by encoding/json.
func resolve(doc any, ptr string) (any, bool) {
	if ptr == "" {
		return doc, true
	}
	for _, seg := range strings.Split(ptr[1:], "/") {
		seg = strings.ReplaceAll(strings.ReplaceAll(seg, "~1", "/"), "~0", "~")
		switch d := doc.(type) {
		case map[string]any:
			v, ok := d[seg]
			if !ok {
				return nil, false
			}
			doc = v
		case []any:
			i, err := strconv.Atoi(seg)
			if err != nil || i < 0 || i >= len(d) {
				return nil, false
			}
			doc = d[i]
		default:
			return nil, false
		}
	}
	return doc, true
}

// checkNesting verifies the structural contract of an event sequence: starts
// and completes pair up like brackets, the path of a child extends its
// parent's, and deltas belong to the innermost open string.
func checkNesting(t testing.TB, evs []Event) {
	t.Helper()
	var open []Event
	for i, ev := range evs {
		switch ev.Kind {
		case FieldStart:
			if n := len(open); n > 0 && !strings.HasPrefix(ev.Path, open[n-1].Path+"/") {
				t.Fatalf("event %d: path %q is not below open field %q", i, ev.Path, open[n-1].Path)
			}
			open = append(open, ev)
		case StringDelta:
			if n := len(open); n == 0 || open[n-1].Path != ev.Path || open[n-1].Type != String {
				t.Fatalf("event %d: delta for %q outside its string", i, ev.Path)
			}
		case FieldComplete:
			n := len(open)
			if n == 0 || open[n-1].Path != ev.Path {
				t.Fatalf("event %d: complete %q does not match innermost open field", i, ev.Path)
			}
			if !json.Valid(ev.Value) {
				t.Fatalf("event %d: value %q of %q is not valid JSON", i, ev.Value, ev.Path)
			}
			open = open[:n-1]
		}
	}
	if len(open) != 0 {
		t.Fatalf("%d fields started but never completed", len(open))
	}
}

func mustEqualJSON(t testing.TB, got, want []byte) {
	t.Helper()
	var g, w any
	if err := json.Unmarshal(got, &g); err != nil {
		t.Fatalf("unmarshal got %q: %v", got, err)
	}
	if err := json.Unmarshal(want, &w); err != nil {
		t.Fatalf("unmarshal want %q: %v", want, err)
	}
	if !bytes.Equal(mustMarshal(t, g), mustMarshal(t, w)) {
		t.Fatalf("JSON differs:\n got %s\nwant %s", got, want)
	}
}

func mustMarshal(t testing.TB, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
