# go-llm-stream: Roadmap

This page describes where the project is and where it is headed. It carries no dates; items
move from "Planned" to "Done" when they ship, and the [CHANGELOG](CHANGELOG.md) is the record
of what each release contains.

## Focus

go-llm-stream incrementally parses a single large JSON value that an LLM streams over many
chunks (structured outputs, tool-call arguments), emits sub-fields as soon as they complete,
and repairs truncated model JSON. The resumable O(n) scanner is the mechanism, not the pitch.

It is not a replacement for the official provider SDKs. For plain chat-delta streaming, where
each SSE `data:` line is a small self-contained JSON object parsed once, use the SDK: it brings
authentication, retries, typed responses and ongoing maintenance that this library does not.

## Done

- **Scanner**: resumable tokenizer that never re-reads consumed bytes, with fuzz tests that check
  it against `encoding/json`. Fuzzing found and fixed two real bugs.
- **Healer**: closes truncated JSON, strips Markdown fences, and is used by the OpenAI adapter
  (the earlier ad-hoc bracket balancer is gone).
- **Benchmarks**: reproducible head-to-head comparison on the case the library targets (one
  large value streamed in small chunks); see [docs/PERFORMANCE.md](docs/PERFORMANCE.md). Quadratic
  cost only shows up for code that re-parses the whole buffer on every chunk, so the README
  states the claim that narrowly.
- **Push API**: `stream.Writer`, an `io.Writer` entry point for callers that receive chunks
  rather than supply a reader.
- **Allocation pass**: fewer allocations and string/byte conversions in the healer, the OpenAI
  adapter and the scanner read path, with no public API change.
- **Provider shapes**: the OpenAI adapter handles several delta shapes, including Anthropic
  streams, through `WithDeltaPath`, `WithDeltaPaths` and `WithAnthropicFormat`.
- **`fields` package**: `fields.Tracker` emits `FieldStart`, `StringDelta` and `FieldComplete`
  events keyed by RFC 6901 JSON Pointers, with optional healing at `Close`. It has its own
  byte-level parser because the tokenizer only reports a string once its closing quote arrives.
- **Tool-call streaming**: `openai.NewToolCalls` for OpenAI `delta.tool_calls` and Anthropic
  `input_json_delta`, one tracker per call, tested on committed SSE fixtures.
- **Examples**: `docs/examples/structured_streaming` and `docs/examples/tool_call_streaming`,
  both runnable offline.
- **Releases**: the version history and the `go.mod` retractions are described in the
  [CHANGELOG](CHANGELOG.md).

## Planned

- Tolerate Markdown fences and trailing text directly in `fields.Tracker`, instead of relying
  on a pass through the healer first.
- Bound the Tracker's memory by the size of the largest field rather than the whole value
  (today it keeps every byte it has seen).
- Tag a release that includes the `fields` package and tool-call streaming. The version number
  is the maintainer's call.

## Ideas

Not committed to; open an issue if one of these matters to you.

- Adapters for more provider stream formats.
- A decoder that fills Go structs field by field as they complete.
