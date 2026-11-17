# Tool-call streaming demo

Runs offline with **no API key**, from two committed SSE fixtures in `testdata/`
(copies of `openai/testdata/`):

- `tool_calls_openai.sse`: two interleaved parallel calls in the OpenAI chat completions
  shape (`choices[].delta.tool_calls[].function.arguments`), with arguments split at
  awkward places (inside a `\u` escape, between a surrogate pair).
- `tool_calls_anthropic.sse`: a text block, then a tool call and a no-argument tool call in
  the Anthropic messages shape (`content_block_delta` / `input_json_delta.partial_json`).

[`openai.ToolCalls`](../../../openai/toolcalls.go) groups the fragments per call and feeds one
`fields.Tracker` each; the example prints every completed argument field as it arrives.
Values are printed as the raw JSON that was streamed, so escapes such as `ü` stay
as written.

## Run

```bash
go run ./docs/examples/tool_call_streaming
```
