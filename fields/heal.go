package fields

// healOpen flushes every open field as a Partial value, innermost first, and
// leaves the Tracker with an empty stack and path.
func (t *Tracker) healOpen() {
	var child []byte // healed value of the field one level down, if any
	childStart := 0  // its offset in buf

	if t.lex != lexNone && !t.isKey {
		child = t.healScalar()
		childStart = t.scalarStart
	}
	for i := len(t.stack) - 1; i >= 0; i-- {
		f := t.stack[i]
		var v []byte
		if child != nil {
			v = append(v, t.buf[f.start:childStart]...)
			v = append(v, child...)
		} else {
			v = append(v, t.buf[f.start:f.goodEnd]...)
		}
		typ, closer := Array, byte(']')
		if f.isObject {
			typ, closer = Object, '}'
		}
		v = append(v, closer)
		t.emit(Event{Kind: FieldComplete, Path: string(t.path[:f.pathLen]), Type: typ, Value: v, Partial: true})
		child, childStart = v, f.start
	}
	t.stack = t.stack[:0]
	t.path = t.path[:0]
	t.lex = lexNone
	t.done = true
	t.buf = nil
}

// healScalar emits the final events of the scalar in progress and returns its
// healed JSON value.
func (t *Tracker) healScalar() []byte {
	raw := t.buf[t.scalarStart:]
	var value []byte
	typ := t.scalarType
	switch t.lex {
	case lexNumber:
		switch t.num {
		case numMinus:
			value, typ = []byte("null"), Null
		case numDot, numE:
			value = raw[:len(raw)-1]
		case numESign:
			value = raw[:len(raw)-2]
		default:
			value = raw
		}
	case lexLiteral:
		value = []byte(t.lit)
	default: // a string, possibly cut inside an escape or a UTF-8 sequence
		if t.lex != lexString {
			raw = raw[:t.escStart-t.scalarStart]
		}
		
		raw = raw[:len(raw)-incompleteTail(raw)]
		value = append(append([]byte(nil), raw...), '"')
		t.flushHigh()
		t.flushDelta(false)
	}
	value = append([]byte(nil), value...)
	t.emit(Event{Kind: FieldComplete, Path: string(t.path), Type: typ, Value: value, Partial: true})
	return value
}
