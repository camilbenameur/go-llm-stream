package fields

import "encoding/json"

// Kind identifies the type of an Event.
type Kind uint8

// Event kinds. See the package documentation for the exact contract.
const (
	// FieldStart: the first byte of a value has arrived.
	FieldStart Kind = iota + 1
	// StringDelta: more decoded text of a string value.
	StringDelta
	// FieldComplete: a value has ended; Event.Value holds it.
	FieldComplete
)

// String returns the name of the kind.
func (k Kind) String() string {
	switch k {
	case FieldStart:
		return "FieldStart"
	case StringDelta:
		return "StringDelta"
	case FieldComplete:
		return "FieldComplete"
	default:
		return "Unknown"
	}
}

// Type is the JSON type of a field.
type Type uint8

// JSON value types.
const (
	Object Type = iota + 1
	Array
	String
	Number
	Bool
	Null
)

// String returns the name of the type.
func (t Type) String() string {
	switch t {
	case Object:
		return "Object"
	case Array:
		return "Array"
	case String:
		return "String"
	case Number:
		return "Number"
	case Bool:
		return "Bool"
	case Null:
		return "Null"
	default:
		return "Unknown"
	}
}

// Event describes something that happened to one field of the streamed value.
type Event struct {
	Kind Kind

	// Path is the RFC 6901 JSON Pointer of the field: "" for the root,
	// "/a/0/b" for member b of element 0 of member a.
	Path string

	// Type is the JSON type of the field. For a Null produced by healing a
	// lone "-" it is Number on FieldStart and Null on FieldComplete.
	Type Type

	// Delta is the newly decoded text (StringDelta only).
	Delta string

	// Value is the complete value (FieldComplete only). It is a private copy
	// and may be retained.
	Value json.RawMessage

	// Partial reports a FieldComplete produced by healing at Close: the value
	// is valid JSON but the model never finished it.
	Partial bool
}
