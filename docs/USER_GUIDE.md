# go-llm-stream User Guide

`go-llm-stream` is an $O(n)$ resumable Go library for incremental JSON parsing of Large Language Model (LLM) streams. This guide covers common tasks, including tokenization, handling malformed outputs, and OpenAI-compatible streaming.

---

## Installation

```bash
go get github.com/camilbenameur/go-llm-stream
```

Requires Go 1.23+.

---

## Core Concepts

Most LLM streaming solutions experience $O(n^2)$ performance overhead because they re-parse the entire accumulated response string every time a new chunk arrives. `go-llm-stream` addresses this with a **byte-level state machine** that processes each byte exactly once, providing **$O(n)$ performance** and zero extra memory allocations in the core scanner.

---

## Basic Usage: Streaming JSON

Use the `stream.NewReader` for incremental JSON tokenization.

```go
package main

import (
    "context"
    "fmt"
    "github.com/camilbenameur/go-llm-stream/stream"
)

func main() {
    ctx := context.Background()
    // 'r' is an io.Reader (e.g., from http.Response.Body)
    reader := stream.NewReader(ctx, r)
    defer reader.Close()

    for token := range reader.Tokens() {
        if token.Kind == stream.TokenError {
            fmt.Printf("Error: %v\n", token.Err)
            break
        }
        fmt.Printf("Token: %s, Data: %s\n", token.Kind, token.Raw)
    }
}
```

---

## Acting on Fields as They Complete

The `fields` package is the high-level API for one large JSON value (a structured output, or a tool call's arguments). A `fields.Tracker` is an `io.Writer`: write chunks as they arrive and receive events keyed by [RFC 6901 JSON Pointers](https://www.rfc-editor.org/rfc/rfc6901) (`""` is the root, `/items/0/name` an array element's member; `~` and `/` inside keys are escaped as `~0` and `~1`).

```go
import "github.com/camilbenameur/go-llm-stream/fields"

tr := fields.New(func(ev fields.Event) {
    switch {
    case ev.Kind == fields.StringDelta && ev.Path == "/body":
        fmt.Print(ev.Delta) // decoded text, as it streams
    case ev.Kind == fields.FieldComplete && ev.Path == "/title":
        render(ev.Value) // json.RawMessage: the complete value, usable now
    }
}, fields.WithHealing(true))

for chunk := range chunks { // e.g. the pieces of an HTTP body
    if _, err := tr.Write(chunk); err != nil {
        return err // *fields.SyntaxError, with the byte offset
    }
}
if err := tr.Close(); err != nil { // io.ErrUnexpectedEOF if truncated and not healing
    return err
}
```

Event kinds:

| Kind | When | Carries |
| :--- | :--- | :--- |
| `FieldStart` | first byte of a value | `Path`, `Type` |
| `StringDelta` | decoded text of a string value arrived (at the end of each `Write`, and when the string closes) | `Delta` |
| `FieldComplete` | the value ended: closing quote or bracket, last letter of `true`/`false`/`null`, or the first byte after a number | `Value` (the exact bytes received), `Partial` |

Things worth knowing:

- A number has no closing token, so it completes when the next byte (`,`, `}`, whitespace...) arrives, or at `Close` for a root number.
- `StringDelta` never splits a UTF-8 character that a chunk boundary cut in two, and never fires for object keys.
- `WithHealing(true)` makes `Close` flush every open field, innermost first, as a `FieldComplete` with `Partial` set whose value is always valid JSON (see the [package docs](../fields/doc.go) for the exact rules: a dangling key or trailing comma is dropped, a lone `-` becomes `null`, `tru` becomes `true`). Without it, `Close` reports `io.ErrUnexpectedEOF` for truncated input.
- The Tracker keeps all the bytes of the value (container values are copies), so use it for model output, not unbounded streams. It does not strip markdown fences: unwrap them first.
- It is a self-contained byte-level parser; the `scanner` package only reports a string once it is complete, so it cannot provide incremental string content.

Runnable example: [`docs/examples/structured_streaming`](examples/structured_streaming/).

---

## JSON Healing: Fixing Malformed JSON

LLMs often truncate outputs or wrap them in markdown. The `stream.NewHealer` corrects these issues in real-time.

### Common Healer Tasks:
1.  **Strip Markdown**: Removes ` ```json ` and ` ``` ` delimiters.
2.  **Auto-Close**: Automatically adds missing `}`, `]`, or `"` at the end of a stream.
3.  **Literal Completion**: Completes partial keywords like `tru` → `true`.

```go
healer := stream.NewHealer(ctx, r,
    stream.WithStripMarkdown(true),
    stream.WithAutoClose(true),
)
defer healer.Close()

for token := range healer.Tokens() {
    // These tokens are guaranteed to form a valid JSON structure
}
```

---

## SSE Decoding

If you are working with APIs that return `text/event-stream` (like OpenAI or Anthropic), use the `sse` package.

```go
package main

import (
    "github.com/camilbenameur/go-llm-stream/sse"
    "io"
)

func main() {
    decoder := sse.NewDecoder(r)
    for {
        event, err := decoder.Next()
        if err == io.EOF {
            break
        }
        // event.Data, event.Event, etc.
    }
}
```

---

## OpenAI Streaming Adapter

For an experience similar to `go-openai`, use the `openai` package. It abstracts away the SSE decoding and JSON path extraction.

```go
package main

import (
    "context"
    "fmt"
    "github.com/camilbenameur/go-llm-stream/openai"
)

func main() {
    s := openai.NewStream(context.Background(), r)

    // Method 1: Get content deltas directly
    for delta := range s.Deltas() {
        fmt.Print(delta)
    }

    // Method 2: Access full metadata chunks
    for chunk := range s.Chunks() {
        fmt.Printf("ID: %s, Model: %s\n", chunk.ID, chunk.Model)
    }
}
```

---

## Streaming Tool-Call Arguments

`openai.NewToolCalls` reads an SSE stream and extracts tool-call arguments, one `fields.Tracker` per call. Two shapes are understood:

- OpenAI chat completions: `choices[].delta.tool_calls[].function.arguments`, grouped by `(choices index, tool_calls index)`; the call's `id` and `name` come from the first delta that has them. A choice's calls end at its non-null `finish_reason`.
- The Anthropic messages API: `content_block_start` (type `tool_use`) then `content_block_delta` events with `delta.partial_json`, grouped by content block `index`; a call ends at its `content_block_stop`. Text blocks are ignored.

```go
calls := openai.NewToolCalls(ctx, resp.Body, openai.WithToolCallHealing(true))
for {
    ev, err := calls.Next()
    if err == io.EOF {
        break
    }
    if err != nil {
        return err
    }
    switch ev.Kind {
    case openai.ToolCallStart: // ev.ID, ev.Name
    case openai.ToolCallField: // ev.Field is a fields.Event; paths are relative to the arguments
        if ev.Field.Kind == fields.FieldComplete && ev.Field.Path == "/city" {
            lookUpWeather(ev.Field.Value) // start work before the other arguments arrive
        }
    case openai.ToolCallDone: // ev.Arguments (json.RawMessage), ev.Partial, ev.Err
    }
}
```

Behaviour to rely on: parallel calls may interleave; their events are delivered in stream order. Invalid arguments for one call set `Err` on that call's `ToolCallDone` and do not affect other calls. A call whose arguments are cut off ends with `Err` (`io.ErrUnexpectedEOF`), or with `Partial` arguments when `WithToolCallHealing(true)`. A call with no argument text at all is reported with `{}` as its arguments. Events that are not JSON or carry no tool call are skipped.

Runnable example (offline, from committed fixtures): [`docs/examples/tool_call_streaming`](examples/tool_call_streaming/).

---

## Configuration Options

| Option | Package | Description | Default |
| :--- | :--- | :--- | :--- |
| `WithStripMarkdown(bool)` | `stream` | Removes markdown code block wrappers | `true` |
| `WithAutoClose(bool)` | `stream` | Automatically closes uncompleted JSON | `true` |
| `WithBufferSize(int)` | `stream` | Internal buffer size for reading | `4096` |
| `WithHealJSON(bool)` | `openai` | Attempt to heal individual SSE payloads | `false` |
| `WithDeltaPath(string)` | `openai` | JSON path to extract delta content from | `choices.0.delta.content` |
| `WithDoneMarker(string)` | `openai` | SSE data string that signals completion | `[DONE]` |
| `WithHealing(bool)` | `fields` | `Close` flushes open fields as `Partial` values instead of failing | `false` |
| `WithMaxDepth(int)` | `fields` | Maximum container nesting | `10000` |
| `WithToolCallHealing(bool)` | `openai` | Heal tool-call arguments that were cut off | `false` |

---

## Performance & Memory

- **$O(n)$ Throughput**: Performance remains constant as the stream grows.
- **Zero Allocations**: The core scanner uses `sync.Pool` to reuse buffers.
- **Resumable**: Use `scanner.Snapshot()` to save state and resume from any byte offset.

---

## FAQ

**Q: Can I use this with any LLM?**  
A: Yes. While there are specific adapters for OpenAI-style APIs, the core `scanner` and `healer` work with any JSON-producing stream.

**Q: How do I handle non-JSON data?**  
A: The scanner will report `TokenError`. You can use the `healer` with `WithIgnoreTrailingJunk(true)` if you expect noise after the JSON object.

**Q: Is it concurrent safe?**  
A: A single `Reader` or `Healer` instance is not concurrent safe, but you can run many instances in parallel across different goroutines.
