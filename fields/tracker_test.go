package fields

import (
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestEvents(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want []string
	}{
		{"string", `"hi"`, []string{`S  String`, `D  "hi"`, `C  "hi"`}},
		{"number at end", `12.5`, []string{`S  Number`, `C  12.5`}},
		{"true", `true`, []string{`S  Bool`, `C  true`}},
		{"null", ` null `, []string{`S  Null`, `C  null`}},
		{"empty object", `{}`, []string{`S  Object`, `C  {}`}},
		{"empty array", `[ ]`, []string{`S  Array`, `C  [ ]`}},
		{
			"flat object", `{"a":1,"b":"x","c":false}`,
			[]string{
				`S  Object`,
				`S /a Number`, `C /a 1`,
				`S /b String`, `D /b "x"`, `C /b "x"`,
				`S /c Bool`, `C /c false`,
				`C  {"a":1,"b":"x","c":false}`,
			},
		},
		{
			"nested", `{"u":{"n":[10,{"k":null}]}}`,
			[]string{
				`S  Object`,
				`S /u Object`,
				`S /u/n Array`,
				`S /u/n/0 Number`, `C /u/n/0 10`,
				`S /u/n/1 Object`,
				`S /u/n/1/k Null`, `C /u/n/1/k null`,
				`C /u/n/1 {"k":null}`,
				`C /u/n [10,{"k":null}]`,
				`C /u {"n":[10,{"k":null}]}`,
				`C  {"u":{"n":[10,{"k":null}]}}`,
			},
		},
		{
			"whitespace is preserved in values", "{ \"a\" : [ 1 , 2 ] }",
			[]string{
				`S  Object`, `S /a Array`,
				`S /a/0 Number`, `C /a/0 1`,
				`S /a/1 Number`, `C /a/1 2`,
				`C /a [ 1 , 2 ]`,
				`C  { "a" : [ 1 , 2 ] }`,
			},
		},
		{
			"escapes are decoded in deltas but kept in values", `["a\nbé\"😀"]`,
			[]string{
				`S  Array`, `S /0 String`,
				"D /0 \"a\\nbé\\\"\U0001F600\"",
				`C /0 "a\nbé\"😀"`,
				`C  ["a\nbé\"😀"]`,
			},
		},
		{
			"object keys produce no deltas", `{"kA":"v"}`,
			[]string{`S  Object`, `S /kA String`, `D /kA "v"`, `C /kA "v"`, `C  {"kA":"v"}`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			evs, err := run(whole(tt.in))
			if err != nil {
				t.Fatal(err)
			}
			if got := brief(evs); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("events:\n got %q\nwant %q", got, tt.want)
			}
			checkNesting(t, evs)
		})
	}
}

func TestPointerEscaping(t *testing.T) {
	in := `{"a/b":1,"m~n":2,"~1":3,"":4,"é\/x":5,"k~":6,"t":[[7]]}`
	evs, err := run(whole(in))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, ev := range evs {
		if ev.Kind == FieldComplete && ev.Type == Number {
			got = append(got, ev.Path+"="+string(ev.Value))
		}
	}
	want := []string{"/a~1b=1", "/m~0n=2", "/~01=3", "/=4", "/é~1x=5", "/k~0=6", "/t/0/0=7"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}

// The central promise: a field is reported as soon as its closing token has
// been written, not when the document ends.
func TestFieldCompletesBeforeDocumentEnds(t *testing.T) {
	var done []string
	tr := New(func(ev Event) {
		if ev.Kind == FieldComplete {
			done = append(done, ev.Path)
		}
	})
	steps := []struct {
		chunk string
		want  []string
	}{
		{`{"title":"Hel`, nil},
		{`lo","n":4`, []string{"/title"}},
		{`2,"tags":["a",`, []string{"/title", "/n", "/tags/0"}},
		{`"b"],"body":"long te`, []string{"/title", "/n", "/tags/0", "/tags/1", "/tags"}},
		{`xt"}`, []string{"/title", "/n", "/tags/0", "/tags/1", "/tags", "/body", ""}},
	}
	for _, s := range steps {
		if _, err := tr.Write([]byte(s.chunk)); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(done, s.want) {
			t.Fatalf("after %q: completed %q, want %q", s.chunk, done, s.want)
		}
	}
	if !tr.Done() || tr.Depth() != 0 || tr.Path() != "" {
		t.Fatalf("Done=%v Depth=%d Path=%q after root completed", tr.Done(), tr.Depth(), tr.Path())
	}
	if err := tr.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestStringDeltasAreIncremental(t *testing.T) {
	var deltas []string
	tr := New(func(ev Event) {
		if ev.Kind == StringDelta {
			deltas = append(deltas, ev.Delta)
		}
	})
	for _, c := range []string{`{"s":"ab`, `cd\n`, `\u00`, `e9z`, `"}`} {
		if _, err := tr.Write([]byte(c)); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"ab", "cd\n", "éz"}
	if !reflect.DeepEqual(deltas, want) {
		t.Fatalf("deltas %q, want %q", deltas, want)
	}
}

func TestDeltaNeverSplitsRune(t *testing.T) {
	in := `{"s":"héllo wörld 日本語 😀 end"}`
	evs, err := run(bytewise(in))
	if err != nil {
		t.Fatal(err)
	}
	var n int
	for _, ev := range evs {
		if ev.Kind == StringDelta {
			n++
			if !utf8.ValidString(ev.Delta) {
				t.Fatalf("delta %q is not valid UTF-8", ev.Delta)
			}
		}
	}
	if n < 10 {
		t.Fatalf("expected many incremental deltas, got %d", n)
	}
	if got := deltasByPath(evs)["/s"]; got != "héllo wörld 日本語 😀 end" {
		t.Fatalf("concatenated deltas %q", got)
	}
}

func TestSurrogates(t *testing.T) {
	tests := map[string]string{
		`"😀"`:              "\U0001F600",
		`"\ud83dx"`:        "�x",
		`"\ud83dA"`:        "�A",
		`"\ude00"`:         "�",
		`"\ud83d"`:         "�",
		`"a\ud83d\ud83d!"`: "a��!",
	}
	for in, want := range tests {
		for _, chunks := range [][][]byte{whole(in), bytewise(in)} {
			evs, err := run(chunks)
			if err != nil {
				t.Fatalf("%s: %v", in, err)
			}
			if got := deltasByPath(evs)[""]; got != want {
				t.Errorf("%s: got %q want %q", in, got, want)
			}
		}
	}
}

func TestSyntaxErrors(t *testing.T) {
	tests := []struct {
		in     string
		offset int64
	}{
		{`}`, 0},
		{`{"a" 1}`, 5},
		{`{"a":1,}`, 7},
		{`[1,]`, 3},
		{`[1 2]`, 3},
		{`{1:2}`, 1},
		{`{"a":1]`, 6},
		{`[1}`, 2},
		{`tru3`, 3},
		{`01`, 1},
		{`-x`, 1},
		{`1.x`, 2},
		{`"a` + "\n" + `"`, 2},
		{`"\x"`, 2},
		{`"\u12g4"`, 5},
		{`{} x`, 3},
		{`[] []`, 3},
		{`@`, 0},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			_, err := run(whole(tt.in))
			var se *SyntaxError
			if !errors.As(err, &se) {
				t.Fatalf("got %v, want *SyntaxError", err)
			}
			if se.Offset != tt.offset {
				t.Fatalf("offset %d, want %d (%v)", se.Offset, tt.offset, se)
			}
			if !strings.Contains(se.Error(), "offset") {
				t.Fatalf("message %q", se.Error())
			}
		})
	}
}

func TestErrorIsSticky(t *testing.T) {
	tr := New(nil)
	n, err := tr.Write([]byte(`[1,x]`))
	if err == nil || n != 3 {
		t.Fatalf("Write = %d, %v", n, err)
	}
	if _, err2 := tr.Write([]byte(`1`)); err2 != err {
		t.Fatalf("second Write: %v", err2)
	}
	if err2 := tr.Close(); err2 != err {
		t.Fatalf("Close: %v", err2)
	}
}

func TestClose(t *testing.T) {
	t.Run("write after close", func(t *testing.T) {
		tr := New(nil)
		tr.Write([]byte(`1`))
		if err := tr.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := tr.Write([]byte(` `)); err == nil {
			t.Fatal("expected error")
		}
		if err := tr.Close(); err != nil {
			t.Fatalf("second Close: %v", err)
		}
	})
	t.Run("root number completes at close", func(t *testing.T) {
		evs, err := run(bytewise(`-12.5e3`))
		if err != nil {
			t.Fatal(err)
		}
		if got := brief(evs); !reflect.DeepEqual(got, []string{`S  Number`, `C  -12.5e3`}) {
			t.Fatal(got)
		}
	})
	t.Run("truncation without healing", func(t *testing.T) {
		for _, in := range []string{``, `{`, `{"a":`, `1.`, `1e+`, `[1,2`, `"abc`, `{"a":1.`, `tr`, `-`} {
			if _, err := run(whole(in)); !errors.Is(err, io.ErrUnexpectedEOF) {
				t.Errorf("%q: got %v, want io.ErrUnexpectedEOF", in, err)
			}
		}
	})
	t.Run("empty input with healing", func(t *testing.T) {
		evs, err := run(whole(" \n"), WithHealing(true))
		if err != nil || len(evs) != 0 {
			t.Fatalf("%v %v", evs, err)
		}
	})
}

func TestHealing(t *testing.T) {
	tests := []struct {
		in   string
		root string // healed root value
	}{
		{`{"a":1,"b":`, `{"a":1}`},
		{`{"a":1,"b"`, `{"a":1}`},
		{`{"a":1,"b`, `{"a":1}`},
		{`{"a":1,`, `{"a":1}`},
		{`{"a":1`, `{"a":1}`},
		{`{"a":`, `{}`},
		{`{`, `{}`},
		{`[`, `[]`},
		{`[1,2,`, `[1,2]`},
		{`[1,2.`, `[1,2]`},
		{`[1,2.5`, `[1,2.5]`},
		{`[1e`, `[1]`},
		{`[1e+`, `[1]`},
		{`[1E-5`, `[1E-5]`},
		{`[-`, `[null]`},
		{`[0.`, `[0]`},
		{`{"a":tru`, `{"a":true}`},
		{`{"a":f`, `{"a":false}`},
		{`[nu`, `[null]`},
		{`{"s":"abc`, `{"s":"abc"}`},
		{`{"s":"abc\`, `{"s":"abc"}`},
		{`{"s":"abc\u00`, `{"s":"abc"}`},
		{`{"s":"abc\u00e`, `{"s":"abc"}`},
		{`{"s":"é`, `{"s":"é"}`},
		{`{"a":[1,{"b":"x`, `{"a":[1,{"b":"x"}]}`},
		{`{"a":[1,{"b":"x"},{"c":[`, `{"a":[1,{"b":"x"},{"c":[]}]}`},
		{`{"a":{"b":{"c":2}},"d":[`, `{"a":{"b":{"c":2}},"d":[]}`},
		{`"half`, `"half"`},
		{`12`, `12`},
		{`tr`, `true`},
	}
	for _, tt := range tests {
		for name, chunks := range map[string][][]byte{"whole": whole(tt.in), "bytewise": bytewise(tt.in)} {
			evs, err := run(chunks, WithHealing(true))
			if err != nil {
				t.Fatalf("%q/%s: %v", tt.in, name, err)
			}
			checkNesting(t, evs)
			root, ok := rootValue(evs)
			if !ok || string(root) != tt.root {
				t.Errorf("%q/%s: root %q, want %q", tt.in, name, root, tt.root)
			}
		}
	}
}

func TestHealingEmitsPartialEventsInnerFirst(t *testing.T) {
	evs, err := run(whole(`{"a":[1,"xy`), WithHealing(true))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		`S  Object`, `S /a Array`, `S /a/0 Number`, `C /a/0 1`,
		`S /a/1 String`, `D /a/1 "xy"`, `C /a/1 "xy" !`,
		`C /a [1,"xy"] !`, `C  {"a":[1,"xy"]} !`,
	}
	if got := brief(evs); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}

func TestHealedStringDeltasMatchValue(t *testing.T) {
	in := `{"s":"a\n\ud83d` // a pending high surrogate at the cut
	evs, err := run(bytewise(in), WithHealing(true))
	if err != nil {
		t.Fatal(err)
	}
	if got := deltasByPath(evs)["/s"]; got != "a\n�" {
		t.Fatalf("deltas %q", got)
	}
}

func TestMaxDepth(t *testing.T) {
	deep := strings.Repeat("[", 11)
	if _, err := run(whole(deep), WithMaxDepth(10)); err == nil || !strings.Contains(err.Error(), "depth") {
		t.Fatalf("got %v", err)
	}
	if _, err := run(whole(strings.Repeat("[", 10)+strings.Repeat("]", 10)), WithMaxDepth(10)); err != nil {
		t.Fatal(err)
	}
	if _, err := run(whole(deep), WithMaxDepth(0), WithHealing(true)); err != nil {
		t.Fatalf("WithMaxDepth(0) must be ignored: %v", err)
	}
}

func TestDeepNesting(t *testing.T) {
	const depth = 1000
	in := strings.Repeat(`{"k":[`, depth) + `7` + strings.Repeat(`]}`, depth)
	for _, chunks := range [][][]byte{whole(in), bytewise(in[:2000]), {[]byte(in[:len(in)/3]), []byte(in[len(in)/3:])}} {
		_, err := run(chunks, WithHealing(true))
		if err != nil {
			t.Fatal(err)
		}
	}
	var leaf string
	var maxDepth int
	tr := New(func(ev Event) {
		if ev.Kind == FieldComplete && ev.Type == Number {
			leaf = ev.Path
		}
	})
	if _, err := tr.Write([]byte(in)); err != nil {
		t.Fatal(err)
	}
	if err := tr.Close(); err != nil {
		t.Fatal(err)
	}
	maxDepth = strings.Count(leaf, "/")
	if maxDepth != 2*depth || !strings.HasSuffix(leaf, "/k/0") {
		t.Fatalf("leaf path has %d segments: ...%s", maxDepth, leaf[len(leaf)-12:])
	}
	if tr.Depth() != 0 || tr.Path() != "" {
		t.Fatal("stack not balanced")
	}
}

func TestHealingDropsCutUTF8Sequence(t *testing.T) {
	for _, in := range []string{"{\"s\":\"a\xc3", "{\"s\":\"a\xe6\x97", "{\"s\":\"a\xf0\x9f\x98"} {
		evs, err := run(bytewise(in), WithHealing(true))
		if err != nil {
			t.Fatal(err)
		}
		root, _ := rootValue(evs)
		if string(root) != `{"s":"a"}` {
			t.Errorf("%q: root %q", in, root)
		}
		if got := deltasByPath(evs)["/s"]; got != "a" {
			t.Errorf("%q: deltas %q", in, got)
		}
	}
}
