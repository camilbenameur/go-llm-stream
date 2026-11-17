package fields

import "unicode/utf8"

// stepString consumes a byte inside a string (key or value).
func (t *Tracker) stepString(c byte) error {
	t.buf = append(t.buf, c)
	switch {
	case c == '"':
		t.endString()
	case c == '\\':
		t.lex = lexEscape
		t.escStart = len(t.buf) - 1
	case c < 0x20:
		return t.syntaxErr("control character in string")
	default:
		t.appendDecoded(c)
	}
	return nil
}

func (t *Tracker) stepEscape(c byte) error {
	t.buf = append(t.buf, c)
	var out byte
	switch c {
	case '"', '\\', '/':
		out = c
	case 'b':
		out = '\b'
	case 'f':
		out = '\f'
	case 'n':
		out = '\n'
	case 'r':
		out = '\r'
	case 't':
		out = '\t'
	case 'u':
		t.lex = lexUnicode
		t.hex, t.hexN = 0, 0
		return nil
	default:
		return t.syntaxErr("invalid escape sequence")
	}
	t.lex = lexString
	t.appendDecoded(out)
	return nil
}

func (t *Tracker) stepUnicode(c byte) error {
	var d byte
	switch {
	case c >= '0' && c <= '9':
		d = c - '0'
	case c >= 'a' && c <= 'f':
		d = c - 'a' + 10
	case c >= 'A' && c <= 'F':
		d = c - 'A' + 10
	default:
		return t.syntaxErr("invalid \\u escape")
	}
	t.buf = append(t.buf, c)
	t.hex = t.hex<<4 | rune(d)
	if t.hexN++; t.hexN < 4 {
		return nil
	}
	t.lex = lexString
	t.appendRune(t.hex)
	return nil
}

// appendRune decodes one \uXXXX unit, combining surrogate pairs and mapping
// lone surrogates to U+FFFD like encoding/json.
func (t *Tracker) appendRune(r rune) {
	switch {
	case t.pendingHigh != 0 && r >= 0xDC00 && r < 0xE000:
		pair := 0x10000 + (t.pendingHigh-0xD800)<<10 + (r - 0xDC00)
		t.pendingHigh = 0
		t.dec = utf8.AppendRune(t.dec, pair)
		return
	case t.pendingHigh != 0:
		t.flushHigh()
	}
	switch {
	case r >= 0xD800 && r < 0xDC00:
		t.pendingHigh = r
	case r >= 0xDC00 && r < 0xE000:
		t.dec = utf8.AppendRune(t.dec, utf8.RuneError)
	default:
		t.dec = utf8.AppendRune(t.dec, r)
	}
}

// appendDecoded appends one decoded byte (an unescaped byte or a simple
// escape's value).
func (t *Tracker) appendDecoded(b byte) {
	t.flushHigh()
	t.dec = append(t.dec, b)
}

// flushHigh turns an unpaired high surrogate into U+FFFD.
func (t *Tracker) flushHigh() {
	if t.pendingHigh != 0 {
		t.pendingHigh = 0
		t.dec = utf8.AppendRune(t.dec, utf8.RuneError)
	}
}

// endString handles the closing quote of a key or a string value.
func (t *Tracker) endString() {
	t.flushHigh()
	if t.isKey {
		t.lex = lexNone
		t.key = appendPointerSegment(t.key[:0], t.dec)
		t.stack[len(t.stack)-1].expect = expColon
		t.isKey = false
		return
	}
	t.flushDelta(true)
	t.completeScalar() // sets lex = lexNone
}

// appendPointerSegment appends key to dst with "~" and "/" escaped (RFC 6901).
func appendPointerSegment(dst, key []byte) []byte {
	for _, c := range key {
		switch c {
		case '~':
			dst = append(dst, '~', '0')
		case '/':
			dst = append(dst, '~', '1')
		default:
			dst = append(dst, c)
		}
	}
	return dst
}

// inValueString reports whether a string value (not a key) is being lexed.
func (t *Tracker) inValueString() bool {
	return !t.isKey && (t.lex == lexString || t.lex == lexEscape || t.lex == lexUnicode)
}

// flushDelta emits the decoded text of the string value in progress. Unless
// final, the bytes of a UTF-8 sequence still missing its tail stay buffered.
func (t *Tracker) flushDelta(final bool) {
	n := len(t.dec)
	if !final {
		n -= incompleteTail(t.dec)
	}
	if n == 0 {
		return
	}
	t.emit(Event{Kind: StringDelta, Path: string(t.path), Type: String, Delta: string(t.dec[:n])})
	t.dec = append(t.dec[:0], t.dec[n:]...)
}

// incompleteTail returns the length of a trailing, not yet complete UTF-8
// sequence in b (0 if b ends on a sequence boundary or in invalid bytes).
func incompleteTail(b []byte) int {
	for i := 1; i < utf8.UTFMax && i <= len(b); i++ {
		c := b[len(b)-i]
		if !utf8.RuneStart(c) {
			continue
		}
		if c >= 0xC0 && !utf8.FullRune(b[len(b)-i:]) {
			return i
		}
		return 0
	}
	return 0
}
