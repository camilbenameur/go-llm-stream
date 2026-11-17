package openai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/camilbenameur/go-llm-stream/fields"
)

func collectToolCalls(t *testing.T, r io.Reader, opts ...ToolCallOption) []ToolCallEvent {
	t.Helper()
	s := NewToolCalls(context.Background(), r, opts...)
	var evs []ToolCallEvent
	for {
		ev, err := s.Next()
		if err == io.EOF {
			return evs
		}
		if err != nil {
			t.Fatalf("Next: %v", err)
		}
		evs = append(evs, ev)
	}
}

func fixture(t *testing.T, name string) *os.File {
	t.Helper()
	f, err := os.Open("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

// doneEvents returns the ToolCallDone events keyed by index.
func doneEvents(evs []ToolCallEvent) map[int]ToolCallEvent {
	m := map[int]ToolCallEvent{}
	for _, ev := range evs {
		if ev.Kind == ToolCallDone {
			m[ev.Index] = ev
		}
	}
	return m
}

// completedPaths lists, in order, the paths of FieldComplete events of a call.
func completedPaths(evs []ToolCallEvent, index int) []string {
	var out []string
	for _, ev := range evs {
		if ev.Kind == ToolCallField && ev.Index == index && ev.Field.Kind == fields.FieldComplete {
			out = append(out, ev.Field.Path)
		}
	}
	return out
}

func assertJSON(t *testing.T, got json.RawMessage, want string) {
	t.Helper()
	var g, w any
	if err := json.Unmarshal(got, &g); err != nil {
		t.Fatalf("arguments %q: %v", got, err)
	}
	if err := json.Unmarshal([]byte(want), &w); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(g, w) {
		t.Fatalf("arguments %s, want %s", got, want)
	}
}

func TestToolCalls_OpenAIFixture(t *testing.T) {
	evs := collectToolCalls(t, fixture(t, "tool_calls_openai.sse"))

	var starts []ToolCallEvent
	for _, ev := range evs {
		if ev.Kind == ToolCallStart {
			starts = append(starts, ev)
		}
	}
	if len(starts) != 2 ||
		starts[0].Index != 0 || starts[0].ID != "call_weather" || starts[0].Name != "get_weather" ||
		starts[1].Index != 1 || starts[1].ID != "call_search" || starts[1].Name != "search_docs" {
		t.Fatalf("starts: %+v", starts)
	}

	done := doneEvents(evs)
	assertJSON(t, done[0].Arguments, `{"city":"Zürich","unit":"celsius","days":3,"details":{"wind":true,"tags":["a/b","c~d"]}}`)
	assertJSON(t, done[1].Arguments, `{"query":"streaming json \"parsing\" 😀","limit":5}`)
	if done[0].Err != nil || done[0].Partial || done[0].ID != "call_weather" || done[0].Name != "get_weather" {
		t.Fatalf("done[0] = %+v", done[0])
	}

	wantPaths := []string{"/city", "/unit", "/days", "/details/wind", "/details/tags/0", "/details/tags/1", "/details/tags", "/details", ""}
	if got := completedPaths(evs, 0); !reflect.DeepEqual(got, wantPaths) {
		t.Fatalf("call 0 completed %q, want %q", got, wantPaths)
	}
	wantPaths = []string{"/query", "/limit", ""}
	if got := completedPaths(evs, 1); !reflect.DeepEqual(got, wantPaths) {
		t.Fatalf("call 1 completed %q, want %q", got, wantPaths)
	}

	// Field events of a call precede its Done event, and the string deltas of
	// call 1's query concatenate to the decoded text.
	var query strings.Builder
	doneSeen := map[int]bool{}
	for _, ev := range evs {
		switch {
		case ev.Kind == ToolCallDone:
			doneSeen[ev.Index] = true
		case ev.Kind == ToolCallField && doneSeen[ev.Index]:
			t.Fatalf("field event after Done for call %d", ev.Index)
		case ev.Kind == ToolCallField && ev.Index == 1 && ev.Field.Kind == fields.StringDelta && ev.Field.Path == "/query":
			query.WriteString(ev.Field.Delta)
		}
	}
	if query.String() != "streaming json \"parsing\" 😀" {
		t.Fatalf("query deltas %q", query.String())
	}
}

func TestToolCalls_AnthropicFixture(t *testing.T) {
	evs := collectToolCalls(t, fixture(t, "tool_calls_anthropic.sse"))

	done := doneEvents(evs)
	if len(done) != 2 {
		t.Fatalf("done: %+v", done)
	}
	if done[1].ID != "toolu_weather" || done[1].Name != "get_weather" {
		t.Fatalf("done[1] = %+v", done[1])
	}
	assertJSON(t, done[1].Arguments, `{"city":"Zürich","unit":"celsius","days":3,"details":{"wind":true,"tags":["a/b","c~d"]}}`)
	// A tool that takes no input streams only empty partial_json.
	if done[2].Name != "current_time" || string(done[2].Arguments) != "{}" || done[2].Err != nil {
		t.Fatalf("done[2] = %+v", done[2])
	}
	// The text block (index 0) is not a tool call.
	for _, ev := range evs {
		if ev.Index == 0 {
			t.Fatalf("event for the text block: %+v", ev)
		}
	}
	// A call ends at its content_block_stop, before the next block starts.
	var order []string
	for _, ev := range evs {
		if ev.Kind != ToolCallField {
			order = append(order, ev.Kind.String()+string(rune('0'+ev.Index)))
		}
	}
	if want := []string{"ToolCallStart1", "ToolCallDone1", "ToolCallStart2", "ToolCallDone2"}; !reflect.DeepEqual(order, want) {
		t.Fatalf("order %q, want %q", order, want)
	}
}

func TestToolCalls_Truncated(t *testing.T) {
	t.Run("strict", func(t *testing.T) {
		evs := collectToolCalls(t, fixture(t, "tool_calls_openai_truncated.sse"))
		done := doneEvents(evs)[0]
		if !errors.Is(done.Err, io.ErrUnexpectedEOF) || done.Arguments != nil {
			t.Fatalf("done = %+v", done)
		}
		if got := completedPaths(evs, 0); !reflect.DeepEqual(got, []string{"/title", "/priority"}) {
			t.Fatalf("completed %q", got)
		}
	})
	t.Run("healed", func(t *testing.T) {
		evs := collectToolCalls(t, fixture(t, "tool_calls_openai_truncated.sse"), WithToolCallHealing(true))
		done := doneEvents(evs)[0]
		if done.Err != nil || !done.Partial {
			t.Fatalf("done = %+v", done)
		}
		assertJSON(t, done.Arguments, `{"title":"Draft","priority":2,"body":"The model hit its to"}`)
		wantTail := []string{"/title", "/priority", "/body", ""}
		if got := completedPaths(evs, 0); !reflect.DeepEqual(got, wantTail) {
			t.Fatalf("completed %q, want %q", got, wantTail)
		}
	})
}

func TestToolCalls_GroupsByChoiceAndIndex(t *testing.T) {
	in := `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"a","function":{"name":"f","arguments":"{\"x\":"}}]}},{"index":1,"delta":{"tool_calls":[{"index":0,"id":"b","function":{"name":"g","arguments":"{\"y\":"}}]}}]}

data: {"choices":[{"index":1,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"2}"}}]},"finish_reason":"tool_calls"}]}

data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"1}"}}]},"finish_reason":"tool_calls"}]}

data: [DONE]

`
	evs := collectToolCalls(t, strings.NewReader(in))
	var done []ToolCallEvent
	for _, ev := range evs {
		if ev.Kind == ToolCallDone {
			done = append(done, ev)
		}
	}
	if len(done) != 2 {
		t.Fatalf("done: %+v", done)
	}
	// Choice 1 finished first.
	if done[0].Choice != 1 || done[0].ID != "b" || string(done[0].Arguments) != `{"y":2}` {
		t.Fatalf("done[0] = %+v", done[0])
	}
	if done[1].Choice != 0 || done[1].ID != "a" || string(done[1].Arguments) != `{"x":1}` {
		t.Fatalf("done[1] = %+v", done[1])
	}
}

func TestToolCalls_InvalidArgumentsDoNotAffectOtherCalls(t *testing.T) {
	in := `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"bad","function":{"name":"f","arguments":"{\"x\" 1}"}},{"index":1,"id":"ok","function":{"name":"g","arguments":"{\"y\":2}"}}]}}]}

data: [DONE]

`
	done := doneEvents(collectToolCalls(t, strings.NewReader(in)))
	var se *fields.SyntaxError
	if !errors.As(done[0].Err, &se) || done[0].Arguments != nil {
		t.Fatalf("done[0] = %+v", done[0])
	}
	if done[1].Err != nil || string(done[1].Arguments) != `{"y":2}` {
		t.Fatalf("done[1] = %+v", done[1])
	}
}

func TestToolCalls_SkipsUnrelatedEvents(t *testing.T) {
	in := `: comment

data: not json

data: {"choices":[{"index":0,"delta":{"content":"hello"}}]}

data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"x"}}

data: [DONE]

`
	if evs := collectToolCalls(t, strings.NewReader(in)); len(evs) != 0 {
		t.Fatalf("events: %+v", evs)
	}
}

// stepReader hands out its pieces one Read at a time and counts them.
type stepReader struct {
	pieces []string
	next   int
}

func (r *stepReader) Read(p []byte) (int, error) {
	if r.next == len(r.pieces) {
		return 0, io.EOF
	}
	n := copy(p, r.pieces[r.next])
	r.pieces[r.next] = r.pieces[r.next][n:]
	if r.pieces[r.next] == "" {
		r.next++
	}
	return n, nil
}

// A field is delivered while the rest of the stream has not been read yet.
func TestToolCalls_FieldArrivesBeforeStreamEnds(t *testing.T) {
	event := func(args string) string {
		b, _ := json.Marshal(args)
		return `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"c","function":{"name":"f","arguments":` + string(b) + `}}]}}]}` + "\n\n"
	}
	r := &stepReader{pieces: []string{event(`{"title":"Hi","bo`), event(`dy":"long`), event(` text"}`), "data: [DONE]\n\n"}}
	s := NewToolCalls(context.Background(), r)
	for {
		ev, err := s.Next()
		if err != nil {
			t.Fatal("title never arrived:", err)
		}
		if ev.Kind == ToolCallField && ev.Field.Kind == fields.FieldComplete && ev.Field.Path == "/title" {
			if string(ev.Field.Value) != `"Hi"` {
				t.Fatalf("value %s", ev.Field.Value)
			}
			if r.next >= 2 {
				t.Fatalf("title delivered only after %d of 4 pieces were read", r.next)
			}
			return
		}
	}
}

func TestToolCalls_ContextCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s := NewToolCalls(ctx, strings.NewReader("data: [DONE]\n\n"))
	if _, err := s.Next(); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	if !errors.Is(s.Err(), context.Canceled) {
		t.Fatalf("Err() = %v", s.Err())
	}
}

func TestToolCallKind_String(t *testing.T) {
	for k, want := range map[ToolCallKind]string{ToolCallStart: "ToolCallStart", ToolCallField: "ToolCallField", ToolCallDone: "ToolCallDone", 0: "Unknown"} {
		if k.String() != want {
			t.Errorf("%d: %q", k, k.String())
		}
	}
}

func TestToolCalls_WhitespaceOnlyArgumentsAreAnError(t *testing.T) {
	in := `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"c","function":{"name":"f","arguments":"  "}}]},"finish_reason":"stop"}]}

`
	for _, heal := range []bool{false, true} {
		done := doneEvents(collectToolCalls(t, strings.NewReader(in), WithToolCallHealing(heal)))[0]
		if !errors.Is(done.Err, io.ErrUnexpectedEOF) {
			t.Fatalf("heal=%v: %+v", heal, done)
		}
	}
}

func TestToolCalls_IDAndNameMayArriveAfterTheFirstDelta(t *testing.T) {
	in := `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{"}}]}}]}

data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"late","function":{"name":"slow","arguments":"}"}}]},"finish_reason":"tool_calls"}]}

`
	done := doneEvents(collectToolCalls(t, strings.NewReader(in)))[0]
	if done.ID != "late" || done.Name != "slow" || string(done.Arguments) != "{}" {
		t.Fatalf("done = %+v", done)
	}
}
