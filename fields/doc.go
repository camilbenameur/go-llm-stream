// Package fields turns one JSON value that streams in over many chunks into
// per-field events, so a caller can act on a field the moment it completes.
//
// A Tracker is a push-style io.Writer (like stream.Writer): write chunks of a
// single JSON value as they arrive and receive Events through a callback.
// Every event carries the location of the field as an RFC 6901 JSON Pointer
// ("" is the root, "/items/0/name" an array element's member, with "~" and "/"
// inside keys escaped as "~0" and "~1").
//
//	tr := fields.New(func(ev fields.Event) {
//	    if ev.Kind == fields.FieldComplete && ev.Path == "/title" {
//	        render(ev.Value) // usable long before "/body" has finished
//	    }
//	})
//	for chunk := range chunks {
//	    if _, err := tr.Write(chunk); err != nil { ... }
//	}
//	err := tr.Close()
//
// # Why a byte-level parser
//
// The scanner package only reports a string once its closing quote has been
// seen, so a token stream cannot express incremental string content. Tracker
// therefore runs its own small incremental parser over the bytes. It does not
// build on, or modify, the scanner package. Each byte is examined once.
//
// # Event contract
//
// For every value in the document, in document order, a Tracker emits:
//
//   - FieldStart when the first byte of the value arrives: "{" or "[" for
//     containers, the opening quote of a string, or the first character of a
//     number, true, false or null. Event.Type says which.
//   - StringDelta, for string values only (never for object keys): newly
//     decoded text, with escapes resolved and \uXXXX surrogate pairs combined.
//     Deltas are emitted when a Write call ends and when the string completes,
//     so their granularity is the Write granularity. A delta never splits a
//     UTF-8 sequence: bytes of a rune cut by a chunk boundary are held back
//     until the rest arrives. Concatenating all deltas of a field gives the
//     decoded string, for input that is valid UTF-8.
//   - FieldComplete when the value ends, carrying the complete value as a
//     freshly allocated json.RawMessage, exactly the bytes received (no
//     re-encoding, whitespace inside containers preserved). It fires on:
//     the closing quote of a string; the last letter of true, false or null;
//     the closing "}" or "]" of a container; and, for a number, the first byte
//     after it (a number has no closing token), or Close for a root number.
//
// Events nest like the document: the FieldStart/FieldComplete pair of a child
// lies strictly between those of its parent, and a container's FieldComplete
// comes after those of all its children. Object members whose key has arrived
// but whose value has not started produce no event. Duplicate keys are not
// merged; each occurrence produces its own events.
//
// The callback runs synchronously inside Write and Close, and must not call
// the Tracker. Event.Value is only set on FieldComplete.
//
// # Errors
//
// Input that is not valid JSON makes Write return a *SyntaxError carrying the
// byte offset; the Tracker then stays failed. Content after the root value
// other than whitespace is also an error, and so is nesting deeper than
// WithMaxDepth (default 10000, the encoding/json limit). Tracker does not strip
// markdown fences; unwrap them first if the model may add them.
//
// # Cost
//
// Tracker keeps every byte of the root value (FieldComplete of a container
// carries a copy of its bytes), and every event carries its full pointer
// string, so memory is proportional to the document size and the work for very
// deep documents grows with depth times size. It is meant for model output
// (structured outputs, tool arguments), not for unbounded streams.
//
// # Healing truncated input
//
// By default Close reports io.ErrUnexpectedEOF if the value is incomplete.
// With WithHealing(true), Close instead flushes every open field, innermost
// first: a final StringDelta for an open string, then a FieldComplete with
// Partial set whose Value is valid JSON. Partial values are built as follows:
//
//   - an open string is closed (an incomplete escape or UTF-8 sequence at the
//     cut is dropped);
//   - an open number loses its dangling ".", "e", "e+" or "e-"; a lone "-" has
//     no numeric prefix and becomes null;
//   - a partly written true, false or null is completed;
//   - an open object or array keeps the members and elements completed so far
//     plus the healed child that was in progress, and is closed; a dangling
//     key, a key without a value and a trailing comma are dropped.
//
// This is deliberately stricter than the healer package, whose output for some
// cuts (for example "[1,2." or a string cut after a backslash) is not valid
// JSON. After Close with healing the path stack is empty and every FieldStart
// has been matched by one FieldComplete.
package fields
