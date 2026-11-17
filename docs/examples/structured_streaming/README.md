# Structured streaming demo

Runs offline with **no API key**. A mock structured-output response, deliberately
truncated inside `body` like a model that hit its token limit, is streamed in 16-byte
chunks into a [`fields.Tracker`](../../../fields/). The example prints each top-level field
the moment it completes, with how many bytes had arrived by then, and shows that
`encoding/json` rejects the same bytes.

The whole example is a callback on `fields.FieldComplete` events plus a loop that writes
chunks; healing is one option (`fields.WithHealing(true)`).

## Run

```bash
go run ./docs/examples/structured_streaming
```

## Output

```
Streaming a truncated structured output in 16-byte chunks...

  [ 48 bytes in] /title   = "The Rise of Incremental Parsing"
  [ 64 bytes in] /score   = 9
  [ 80 bytes in] /tags    = ["go","streaming"]
  [128 bytes in] /summary = "Process each byte once."
  [162 bytes in] /body    = "Streaming LLMs emit JSON one token at a"   <- truncated by the model, completed by healing

encoding/json.Unmarshal on the same bytes: unexpected end of JSON input
```

`title` is usable after 48 bytes while `summary` only arrives at 128. The truncated
`body` is reported with the text that did arrive, and the event carries `Partial`
so the caller knows it is not the model's complete value. Nothing is measured here:
the byte counts are chunk-granular positions in a fixed mock string.
