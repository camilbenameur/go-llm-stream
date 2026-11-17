// Command structured_streaming shows how to act on the fields of one
// structured-output object while it is still streaming, using a mock model
// response so it runs offline with no API key.
//
// The mock response is cut off mid-"body", like a model that hit its token
// limit. encoding/json rejects it outright; a fields.Tracker with healing
// reports each field as it completes and recovers the rest as a partial value.
//
// Run it:
//
//	go run ./docs/examples/structured_streaming
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/camilbenameur/go-llm-stream/fields"
)

// mockResponse is what a model might stream for a structured-output request,
// truncated inside "body": no closing quote, no closing brace.
const mockResponse = `{"title":"The Rise of Incremental Parsing",` +
	`"score":9,` +
	`"tags":["go","streaming"],` +
	`"summary":"Process each byte once.",` +
	`"body":"Streaming LLMs emit JSON one token at a`

const chunkSize = 16

func main() {
	fmt.Printf("Streaming a truncated structured output in %d-byte chunks...\n\n", chunkSize)

	var received int // bytes written so far, to show how much had arrived when each field completed
	tr := fields.New(func(ev fields.Event) {
		// Only top-level fields; nested events carry longer paths.
		if ev.Kind != fields.FieldComplete || strings.Count(ev.Path, "/") != 1 {
			return
		}
		note := ""
		if ev.Partial {
			note = "   <- truncated by the model, completed by healing"
		}
		fmt.Printf("  [%3d bytes in] %-8s = %s%s\n", received, ev.Path, ev.Value, note)
	}, fields.WithHealing(true))

	if err := feed(tr, strings.NewReader(mockResponse), &received); err != nil {
		fmt.Println("error:", err)
		return
	}

	var viaStdlib map[string]any
	err := json.Unmarshal([]byte(mockResponse), &viaStdlib)
	fmt.Printf("\nencoding/json.Unmarshal on the same bytes: %v\n", err)
}

// feed copies r into tr chunk by chunk with a small delay, like a network
// stream, then closes tr.
func feed(tr *fields.Tracker, r io.Reader, received *int) error {
	buf := make([]byte, chunkSize)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			*received += n
			if _, werr := tr.Write(buf[:n]); werr != nil {
				return werr
			}
			time.Sleep(5 * time.Millisecond)
		}
		if err == io.EOF {
			return tr.Close()
		}
		if err != nil {
			return err
		}
	}
}
