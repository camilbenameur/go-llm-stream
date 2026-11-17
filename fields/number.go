package fields

// numState is the position in the JSON number grammar.
type numState uint8

const (
	numMinus numState = iota // "-"
	numZero                  // "0" or "-0"
	numInt                   // integer digits after a non-zero first digit
	numDot                   // after "."
	numFrac                  // fraction digits
	numE                     // after "e" or "E"
	numESign                 // after the exponent sign
	numExp                   // exponent digits
)

func numStartState(c byte) numState {
	switch c {
	case '-':
		return numMinus
	case '0':
		return numZero
	default:
		return numInt
	}
}

// numTerminal reports whether a number may end in state s.
func numTerminal(s numState) bool {
	return s == numZero || s == numInt || s == numFrac || s == numExp
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// advance moves to the next state on c and reports whether c continues the
// number. When it returns false the state is unchanged.
func (s *numState) advance(c byte) bool {
	switch *s {
	case numMinus:
		switch {
		case c == '0':
			*s = numZero
		case isDigit(c):
			*s = numInt
		default:
			return false
		}
	case numZero:
		return s.afterInt(c, false)
	case numInt:
		return s.afterInt(c, true)
	case numDot:
		if !isDigit(c) {
			return false
		}
		*s = numFrac
	case numFrac:
		switch {
		case isDigit(c):
		case c == 'e' || c == 'E':
			*s = numE
		default:
			return false
		}
	case numE:
		switch {
		case c == '+' || c == '-':
			*s = numESign
		case isDigit(c):
			*s = numExp
		default:
			return false
		}
	case numESign:
		if !isDigit(c) {
			return false
		}
		*s = numExp
	case numExp:
		return isDigit(c)
	}
	return true
}

// afterInt handles the byte after the integer part; digits only continue a
// number that did not start with a lone zero.
func (s *numState) afterInt(c byte, digits bool) bool {
	switch {
	case digits && isDigit(c):
	case c == '.':
		*s = numDot
	case c == 'e' || c == 'E':
		*s = numE
	default:
		return false
	}
	return true
}
