package fields

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"
	"unicode/utf8"
)

// FuzzTracker feeds arbitrary bytes, split at a fuzzed position, and checks
// that the Tracker never panics, keeps its path stack balanced, and agrees
// with encoding/json on valid input.
func FuzzTracker(f *testing.F) {
	for _, doc := range validDocs {
		f.Add([]byte(doc), uint8(len(doc)/2))
	}
	for _, s := range []string{
		`{"a":[1,"x`, `{"s":"é\ud83d`, `[1,2.`, `{"a":tru`, `{"a":1,}`, `[1 2]`, `"\u12`, `-`, `{"k"`, `[[[`,
		"\xff\xfe", `"` + "\xc3", `{"a":"` + "\xe6\x97",
	} {
		f.Add([]byte(s), uint8(3))
	}

	f.Fuzz(func(t *testing.T, data []byte, split uint8) {
		cut := int(split)
		if cut > len(data) {
			cut = len(data)
		}

		var evs []Event
		tr := New(func(ev Event) { evs = append(evs, ev) }, WithHealing(true))
		var werr error
		for _, chunk := range [][]byte{data[:cut], data[cut:]} {
			if _, werr = tr.Write(chunk); werr != nil {
				break
			}
		}
		cerr := tr.Close()

		if werr == nil {
			// Healing makes Close succeed and leaves nothing open.
			if cerr != nil {
				t.Fatalf("Close with healing failed: %v", cerr)
			}
			if tr.Depth() != 0 || tr.Path() != "" {
				t.Fatalf("unbalanced after Close: depth %d path %q", tr.Depth(), tr.Path())
			}
			checkNesting(t, evs)
		}

		if json.Valid(data) {
			if werr != nil {
				t.Fatalf("valid JSON rejected: %v", werr)
			}
			strict, err := run([][]byte{data[:cut], data[cut:]})
			if err != nil {
				t.Fatalf("valid JSON failed without healing: %v", err)
			}
			root, ok := rootValue(strict)
			if !ok || !bytes.Equal(root, bytes.TrimSpace(data)) {
				t.Fatalf("root %q, want %q", root, bytes.TrimSpace(data))
			}
			if !reflect.DeepEqual(strict, evs) {
				t.Fatalf("healing changed the events of a complete document")
			}
			if utf8.Valid(data) {
				var want any
				// Valid JSON can still overflow float64 (1e700): no oracle then.
				if err := json.Unmarshal(data, &want); err != nil {
					return
				}
				for _, ev := range strict {
					if ev.Kind != FieldComplete || ev.Path != "" {
						continue
					}
					var got any
					if err := json.Unmarshal(ev.Value, &got); err != nil || !reflect.DeepEqual(got, want) {
						t.Fatalf("root decodes to %v (%v), want %v", got, err, want)
					}
				}
			}
		}
	})
}
