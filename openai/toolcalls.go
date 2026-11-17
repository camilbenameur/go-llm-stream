package openai

import (
	"context"
	"encoding/json"
	"io"
	"strings"

	"github.com/camilbenameur/go-llm-stream/fields"
	"github.com/camilbenameur/go-llm-stream/sse"
)

// ToolCallKind identifies the type of a ToolCallEvent.
type ToolCallKind uint8

const (
	// ToolCallStart: a new tool call appeared in the stream.
	ToolCallStart ToolCallKind = iota + 1
	// ToolCallField: a field event of the call's arguments (see package fields).
	ToolCallField
	// ToolCallDone: the call's arguments are complete (or failed).
	ToolCallDone
)

// String returns the name of the kind.
func (k ToolCallKind) String() string {
	switch k {
	case ToolCallStart:
		return "ToolCallStart"
	case ToolCallField:
		return "ToolCallField"
	case ToolCallDone:
		return "ToolCallDone"
	default:
		return "Unknown"
	}
}

// ToolCallEvent is one step of a streamed tool call.
type ToolCallEvent struct {
	Kind ToolCallKind

	// Choice is the choices[] index for OpenAI-style streams (0 for the
	// Anthropic shape). Index is the tool_calls[] index (OpenAI) or the content
	// block index (Anthropic). Together they identify the call.
	Choice int
	Index  int

	// ID and Name come from the first delta that carries them (OpenAI) or from
	// content_block_start (Anthropic).
	ID   string
	Name string

	// Field is set for ToolCallField: an event of the arguments object, with
	// paths relative to the arguments ("" is the whole arguments value).
	Field fields.Event

	// The following are set for ToolCallDone.

	// Arguments is the complete arguments value. An empty argument string is
	// reported as {}, matching tool calls that take no parameters.
	Arguments json.RawMessage
	// Partial reports that the arguments were truncated and healed (only with
	// WithToolCallHealing).
	Partial bool
	// Err is set if the arguments were not valid JSON, or were truncated and
	// healing is off. Arguments is nil then.
	Err error
}

// ToolCallOption configures a ToolCalls stream.
type ToolCallOption func(*toolCallOptions)

type toolCallOptions struct {
	heal       bool
	doneMarker string
}

// WithToolCallHealing makes a call whose arguments are cut off (the stream
// ended or the call finished early) complete with Partial arguments instead of
// an error. See package fields for exactly how partial values are built.
func WithToolCallHealing(enable bool) ToolCallOption {
	return func(o *toolCallOptions) { o.heal = enable }
}

// ToolCalls reads an SSE stream and extracts streamed tool-call arguments. It
// understands two shapes, which may not be mixed within one stream's calls:
//
//   - OpenAI chat completions: choices[].delta.tool_calls[].function.arguments,
//     grouped by (choice index, tool_calls index); id and name are taken from
//     the first delta that has them. A choice's calls end at its non-null
//     finish_reason.
//   - The Anthropic messages API: content_block_start (type tool_use) followed
//     by content_block_delta events with delta.partial_json, grouped by content
//     block index; a call ends at its content_block_stop. Text blocks are
//     ignored.
//
// Every call feeds its own fields.Tracker, so ToolCallField events arrive as
// each argument field completes. Calls still open when the stream ends
// ("[DONE]", message_stop or EOF) are finished then. Events that are not JSON
// or carry no tool call are skipped, like in Stream.
//
// ToolCalls is not safe for concurrent use.
type ToolCalls struct {
	decoder *sse.Decoder
	ctx     context.Context
	opts    toolCallOptions

	calls   map[callKey]*toolCall
	order   []*toolCall // calls in order of first appearance
	pending []ToolCallEvent
	done    bool
	err     error
}

type callKey struct{ choice, index int }

type toolCall struct {
	key     callKey
	id      string
	name    string
	tracker *fields.Tracker
	args    json.RawMessage // root FieldComplete value
	partial bool
	wrote   bool  // any argument bytes received
	err     error // first syntax error from the tracker
	done    bool
}

// NewToolCalls creates a tool-call extractor over an SSE stream.
func NewToolCalls(ctx context.Context, r io.Reader, options ...ToolCallOption) *ToolCalls {
	opts := toolCallOptions{doneMarker: "[DONE]"}
	for _, o := range options {
		o(&opts)
	}
	return &ToolCalls{
		decoder: sse.NewDecoder(r),
		ctx:     ctx,
		opts:    opts,
		calls:   make(map[callKey]*toolCall),
	}
}

// Next returns the next tool-call event. It returns io.EOF once the stream has
// ended and every event has been delivered.
func (s *ToolCalls) Next() (ToolCallEvent, error) {
	for {
		if len(s.pending) > 0 {
			ev := s.pending[0]
			s.pending = s.pending[1:]
			return ev, nil
		}
		if s.done {
			return ToolCallEvent{}, io.EOF
		}
		if s.err != nil {
			return ToolCallEvent{}, s.err
		}
		if err := s.ctx.Err(); err != nil {
			s.err = err
			return ToolCallEvent{}, err
		}
		if err := s.advance(); err != nil {
			s.err = err
		}
	}
}

// Err returns the error that ended the stream, if any.
func (s *ToolCalls) Err() error { return s.err }

// advance reads one SSE event and queues the tool-call events it produces. At
// end of stream it finishes every open call and sets done.
func (s *ToolCalls) advance() error {
	event, err := s.decoder.Next()
	if err == io.EOF {
		s.finishAll()
		s.done = true
		return nil
	}
	if err != nil {
		s.finishAll()
		return err
	}
	data := strings.TrimSpace(event.Data)
	if data == s.opts.doneMarker {
		s.finishAll()
		s.done = true
		return nil
	}
	var p toolCallPayload
	if json.Unmarshal([]byte(data), &p) != nil {
		return nil // not JSON: skip
	}
	s.handle(&p)
	return nil
}

// toolCallPayload covers the two supported event shapes.
type toolCallPayload struct {
	// Anthropic.
	Type         string `json:"type"`
	Index        *int   `json:"index"`
	ContentBlock *struct {
		Type string `json:"type"`
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"content_block"`
	Delta *struct {
		Type        string `json:"type"`
		PartialJSON string `json:"partial_json"`
	} `json:"delta"`

	// OpenAI.
	Choices []struct {
		Index int `json:"index"`
		Delta struct {
			ToolCalls []struct {
				Index    int    `json:"index"`
				ID       string `json:"id"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
		FinishReason *string `json:"finish_reason"`
	} `json:"choices"`
}

func (s *ToolCalls) handle(p *toolCallPayload) {
	switch p.Type {
	case "content_block_start":
		if p.Index != nil && p.ContentBlock != nil && p.ContentBlock.Type == "tool_use" {
			s.call(callKey{0, *p.Index}, p.ContentBlock.ID, p.ContentBlock.Name)
		}
		return
	case "content_block_delta":
		if p.Index != nil && p.Delta != nil && p.Delta.Type == "input_json_delta" {
			c := s.call(callKey{0, *p.Index}, "", "")
			s.write(c, p.Delta.PartialJSON)
		}
		return
	case "content_block_stop":
		if p.Index != nil {
			if c := s.calls[callKey{0, *p.Index}]; c != nil {
				s.finish(c)
			}
		}
		return
	case "message_stop":
		s.finishAll()
		return
	}
	for _, ch := range p.Choices {
		for _, tc := range ch.Delta.ToolCalls {
			c := s.call(callKey{ch.Index, tc.Index}, tc.ID, tc.Function.Name)
			s.write(c, tc.Function.Arguments)
		}
		if ch.FinishReason != nil {
			for _, c := range s.order {
				if c.key.choice == ch.Index {
					s.finish(c)
				}
			}
		}
	}
}

// call returns the call for key, creating it (and queueing ToolCallStart) on
// first sight, and records id and name when they are first provided.
func (s *ToolCalls) call(key callKey, id, name string) *toolCall {
	c := s.calls[key]
	if c == nil {
		c = &toolCall{key: key, id: id, name: name}
		c.tracker = fields.New(func(ev fields.Event) {
			if ev.Kind == fields.FieldComplete && ev.Path == "" {
				c.args, c.partial = ev.Value, ev.Partial
			}
			s.queue(c, ToolCallEvent{Kind: ToolCallField, Field: ev})
		}, fields.WithHealing(s.opts.heal))
		s.calls[key] = c
		s.order = append(s.order, c)
		s.queue(c, ToolCallEvent{Kind: ToolCallStart})
		return c
	}
	if c.id == "" {
		c.id = id
	}
	if c.name == "" {
		c.name = name
	}
	return c
}

// write feeds argument text to a call. After a syntax error the rest of the
// call's arguments are dropped and the error is reported at ToolCallDone.
func (s *ToolCalls) write(c *toolCall, args string) {
	if c.done || c.err != nil || args == "" {
		return
	}
	c.wrote = true
	if _, err := c.tracker.Write([]byte(args)); err != nil {
		c.err = err
	}
}

// finish ends a call: closes its tracker and queues ToolCallDone.
func (s *ToolCalls) finish(c *toolCall) {
	if c.done {
		return
	}
	c.done = true
	done := ToolCallEvent{Kind: ToolCallDone}
	switch {
	case c.err != nil:
		done.Err = c.err
	case !c.wrote:
		done.Arguments = json.RawMessage("{}")
	default:
		if err := c.tracker.Close(); err != nil {
			done.Err = err
		} else if c.args == nil { // only whitespace was received
			done.Err = io.ErrUnexpectedEOF
		} else {
			done.Arguments, done.Partial = c.args, c.partial
		}
	}
	s.queue(c, done)
}

func (s *ToolCalls) finishAll() {
	for _, c := range s.order {
		s.finish(c)
	}
}

// queue stamps the call's identity on ev and appends it to the output queue.
func (s *ToolCalls) queue(c *toolCall, ev ToolCallEvent) {
	ev.Choice, ev.Index, ev.ID, ev.Name = c.key.choice, c.key.index, c.id, c.name
	s.pending = append(s.pending, ev)
}
