// Command tool_call_streaming prints the arguments of streamed tool calls
// field by field, as each field completes, from committed SSE fixtures: one in
// the OpenAI chat completions shape and one in the Anthropic messages shape.
// It runs offline with no API key.
//
// Run it:
//
//	go run ./docs/examples/tool_call_streaming
package main

import (
	"context"
	"embed"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/camilbenameur/go-llm-stream/fields"
	"github.com/camilbenameur/go-llm-stream/openai"
)

//go:embed testdata/*.sse
var fixtures embed.FS

func main() {
	for _, name := range []string{"tool_calls_openai.sse", "tool_calls_anthropic.sse"} {
		fmt.Printf("=== %s ===\n", name)
		f, err := fixtures.Open("testdata/" + name)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		err = show(f)
		f.Close()
		if err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			os.Exit(1)
		}
		fmt.Println()
	}
}

// show prints every event of the tool calls streamed in r.
func show(r io.Reader) error {
	calls := openai.NewToolCalls(context.Background(), r, openai.WithToolCallHealing(true))
	for {
		ev, err := calls.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		label := fmt.Sprintf("#%d %s", ev.Index, ev.Name)
		switch ev.Kind {
		case openai.ToolCallStart:
			fmt.Printf("%s: call %q started\n", label, ev.ID)
		case openai.ToolCallField:
			// Scalars and the string content as it completes; containers are
			// reported once, when they close.
			if ev.Field.Kind == fields.FieldComplete && ev.Field.Path != "" {
				fmt.Printf("%s: %-16s = %s\n", label, ev.Field.Path, ev.Field.Value)
			}
		case openai.ToolCallDone:
			if ev.Err != nil {
				fmt.Printf("%s: failed: %v\n", label, ev.Err)
				continue
			}
			fmt.Printf("%s: done, arguments %s\n", label, strings.TrimSpace(string(ev.Arguments)))
		}
	}
}
