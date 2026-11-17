package fields

import (
	"errors"
	"fmt"
	"io"
	"strconv"
)

// DefaultMaxDepth is the default nesting limit, the same as encoding/json.
const DefaultMaxDepth = 10000

// SyntaxError reports input that is not valid JSON.
type SyntaxError struct {
	Offset int64 // byte offset of the offending byte
	Msg    string
}

func (e *SyntaxError) Error() string {
	return fmt.Sprintf("fields: %s at offset %d", e.Msg, e.Offset)
}

var errClosed = errors.New("fields: Write on closed Tracker")

// Option configures a Tracker.
type Option func(*Tracker)

// WithHealing makes Close flush open fields as Partial values instead of
// reporting io.ErrUnexpectedEOF. See the package documentation.
func WithHealing(enable bool) Option {
	return func(t *Tracker) { t.heal = enable }
}

// WithMaxDepth sets the maximum container nesting depth (default
// DefaultMaxDepth). Values below 1 are ignored.
func WithMaxDepth(n int) Option {
	return func(t *Tracker) {
		if n >= 1 {
			t.maxDepth = n
		}
	}
}

// expect is what the innermost container wants next.
type expect uint8

const (
	expValue      expect = iota // a value is required
	expValueOrEnd               // a value or "]" (right after "[")
	expKeyOrEnd                 // a key or "}" (right after "{")
	expKey                      // a key (after ",")
	expColon                    // ":"
	expCommaOrEnd               // "," or the closing bracket
)

// lexState is the token being lexed, if any.
type lexState uint8

const (
	lexNone lexState = iota
	lexString
	lexEscape
	lexUnicode
	lexNumber
	lexLiteral
)

// frame is one open container.
type frame struct {
	isObject bool
	expect   expect
	start    int // offset of the opening bracket in Tracker.buf
	outerLen int // len(path) before this container's own segment
	pathLen  int // len(path) including it
	goodEnd  int // offset just after the last complete member/element
	count    int // elements begun so far (array index of the next one)
}

// Tracker incrementally parses one JSON value written to it in chunks and
// reports field events. It is not safe for concurrent use.
type Tracker struct {
	emit     func(Event)
	heal     bool
	maxDepth int

	buf     []byte // every byte of the root value so far
	started bool   // first byte of the root value seen
	done    bool   // root value complete
	closed  bool
	err     error
	offset  int64 // bytes consumed

	stack []frame
	path  []byte // JSON Pointer of the field being parsed
	key   []byte // escaped pointer segment of the last complete key

	lex lexState

	// Scalar in progress.
	scalarStart int // offset in buf
	scalarOuter int // len(path) before its segment
	scalarType  Type
	isKey       bool

	// String decoding (keys and values share the buffers).
	dec         []byte // decoded text not yet emitted (values) or the key
	escStart    int    // offset in buf of the current escape's backslash
	hex         rune
	hexN        int
	pendingHigh rune // high surrogate waiting for its pair

	num    numState
	lit    string
	litIdx int
}

// New returns a Tracker that reports events to onEvent (nil discards them).
func New(onEvent func(Event), opts ...Option) *Tracker {
	t := &Tracker{emit: onEvent, maxDepth: DefaultMaxDepth}
	if t.emit == nil {
		t.emit = func(Event) {}
	}
	for _, o := range opts {
		o(t)
	}
	return t
}

// Write feeds the next chunk of the value and emits the events it completes.
// On a syntax error it returns the number of bytes consumed before the error
// and the error; the Tracker then rejects further input.
func (t *Tracker) Write(p []byte) (int, error) {
	if t.closed {
		return 0, errClosed
	}
	if t.err != nil {
		return 0, t.err
	}
	for i, c := range p {
		if err := t.step(c); err != nil {
			t.err = err
			return i, err
		}
		t.offset++
	}
	if t.inValueString() {
		t.flushDelta(false)
	}
	return len(p), nil
}

// Close signals the end of input. It reports whether the value was complete,
// or, with WithHealing, flushes open fields as Partial values. Close is
// idempotent and returns the same error on every call.
func (t *Tracker) Close() error {
	if t.closed {
		return t.err
	}
	t.closed = true
	if t.err != nil {
		return t.err
	}
	if t.inValueString() {
		t.flushDelta(false)
	}
	// A root number has no closing token: the end of input completes it.
	if t.lex == lexNumber && len(t.stack) == 0 && numTerminal(t.num) {
		t.completeScalar()
	}
	if t.done || (!t.started && t.heal) {
		return nil
	}
	if !t.heal {
		t.err = io.ErrUnexpectedEOF
		return t.err
	}
	t.healOpen()
	return nil
}

// Depth returns the number of open containers.
func (t *Tracker) Depth() int { return len(t.stack) }

// Path returns the JSON Pointer of the field currently being parsed.
func (t *Tracker) Path() string { return string(t.path) }

// Done reports whether the root value is complete.
func (t *Tracker) Done() bool { return t.done }

func (t *Tracker) syntaxErr(msg string) error {
	return &SyntaxError{Offset: t.offset, Msg: msg}
}

// step consumes one byte.
func (t *Tracker) step(c byte) error {
	switch t.lex {
	case lexString:
		return t.stepString(c)
	case lexEscape:
		return t.stepEscape(c)
	case lexUnicode:
		return t.stepUnicode(c)
	case lexLiteral:
		return t.stepLiteral(c)
	case lexNumber:
		if t.num.advance(c) {
			t.buf = append(t.buf, c)
			return nil
		}
		if !numTerminal(t.num) {
			return t.syntaxErr("invalid number")
		}
		t.completeScalar()
	}
	return t.stepStructural(c)
}

func isSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }

// stepStructural handles a byte between tokens.
func (t *Tracker) stepStructural(c byte) error {
	if isSpace(c) {
		if t.started && !t.done {
			t.buf = append(t.buf, c)
		}
		return nil
	}
	if t.done {
		return t.syntaxErr("unexpected content after top-level value")
	}
	t.started = true
	t.buf = append(t.buf, c)

	if len(t.stack) == 0 {
		return t.beginValue(c)
	}
	top := &t.stack[len(t.stack)-1]
	switch top.expect {
	case expValue:
		return t.beginValue(c)
	case expValueOrEnd:
		if c == ']' {
			t.closeContainer()
			return nil
		}
		return t.beginValue(c)
	case expKeyOrEnd:
		if c == '}' {
			t.closeContainer()
			return nil
		}
		return t.beginKey(c)
	case expKey:
		return t.beginKey(c)
	case expColon:
		if c != ':' {
			return t.syntaxErr("expected ':' after object key")
		}
		top.expect = expValue
		return nil
	default: // expCommaOrEnd
		switch {
		case c == ',' && top.isObject:
			top.expect = expKey
		case c == ',':
			top.expect = expValue
		case c == '}' && top.isObject, c == ']' && !top.isObject:
			t.closeContainer()
		default:
			return t.syntaxErr("expected ',' or closing bracket")
		}
		return nil
	}
}

func (t *Tracker) beginKey(c byte) error {
	if c != '"' {
		return t.syntaxErr("expected object key")
	}
	t.lex = lexString
	t.isKey = true
	t.dec = t.dec[:0]
	return nil
}

// beginValue starts a value whose first byte c is already in buf.
func (t *Tracker) beginValue(c byte) error {
	outer := len(t.path)
	if n := len(t.stack); n > 0 {
		top := &t.stack[n-1]
		t.path = append(t.path, '/')
		if top.isObject {
			t.path = append(t.path, t.key...)
		} else {
			t.path = strconv.AppendInt(t.path, int64(top.count), 10)
			top.count++
		}
	}
	start := len(t.buf) - 1

	var typ Type
	switch {
	case c == '{' || c == '[':
		if len(t.stack) >= t.maxDepth {
			return t.syntaxErr("exceeded maximum nesting depth")
		}
		f := frame{start: start, outerLen: outer, pathLen: len(t.path), goodEnd: len(t.buf), expect: expValueOrEnd}
		typ = Array
		if c == '{' {
			f.isObject, f.expect, typ = true, expKeyOrEnd, Object
		}
		t.stack = append(t.stack, f)
	case c == '"':
		typ = String
		t.lex = lexString
		t.isKey = false
		t.dec = t.dec[:0]
	case c == '-' || (c >= '0' && c <= '9'):
		typ = Number
		t.lex = lexNumber
		t.num = numStartState(c)
	case c == 't' || c == 'f' || c == 'n':
		t.lex = lexLiteral
		t.lit, typ = literalFor(c)
		t.litIdx = 1
	default:
		return t.syntaxErr("invalid character at start of value")
	}
	if typ != Object && typ != Array {
		t.scalarStart, t.scalarOuter, t.scalarType = start, outer, typ
	}
	t.emit(Event{Kind: FieldStart, Path: string(t.path), Type: typ})
	return nil
}

func literalFor(c byte) (string, Type) {
	switch c {
	case 't':
		return "true", Bool
	case 'f':
		return "false", Bool
	default:
		return "null", Null
	}
}

func (t *Tracker) stepLiteral(c byte) error {
	if c != t.lit[t.litIdx] {
		return t.syntaxErr("invalid literal")
	}
	t.buf = append(t.buf, c)
	t.litIdx++
	if t.litIdx == len(t.lit) {
		t.completeScalar()
	}
	return nil
}

// completeScalar ends the scalar in progress; its last byte is the last byte
// of buf.
func (t *Tracker) completeScalar() {
	t.lex = lexNone
	value := append([]byte(nil), t.buf[t.scalarStart:]...)
	t.emit(Event{Kind: FieldComplete, Path: string(t.path), Type: t.scalarType, Value: value})
	t.path = t.path[:t.scalarOuter]
	t.valueDone(len(t.buf))
}

// closeContainer ends the innermost container; its closing byte is the last
// byte of buf.
func (t *Tracker) closeContainer() {
	f := t.stack[len(t.stack)-1]
	typ := Array
	if f.isObject {
		typ = Object
	}
	value := append([]byte(nil), t.buf[f.start:]...)
	t.emit(Event{Kind: FieldComplete, Path: string(t.path), Type: typ, Value: value})
	t.stack = t.stack[:len(t.stack)-1]
	t.path = t.path[:f.outerLen]
	t.valueDone(len(t.buf))
}

// valueDone records that a value ending at buf[:end] finished.
func (t *Tracker) valueDone(end int) {
	if n := len(t.stack); n > 0 {
		top := &t.stack[n-1]
		top.goodEnd = end
		top.expect = expCommaOrEnd
		return
	}
	t.done = true
	t.buf = nil
}
