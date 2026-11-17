package fields

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// benchDoc is an object with nested arrays and long strings, about 60 KB.
func benchDoc() []byte {
	var b strings.Builder
	b.WriteString(`{"title":"Streaming structured output","items":[`)
	for i := 0; i < 400; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"id":%d,"name":"item number %d","score":%d.5,"ok":true,"note":"some text with an escape \n and unicode é and more words to make it longer","tags":["a","b","c"]}`, i, i, i)
	}
	b.WriteString(`],"body":"` + strings.Repeat("lorem ipsum ", 500) + `"}`)
	return []byte(b.String())
}

func benchmarkTracker(b *testing.B, chunkSize int) {
	doc := benchDoc()
	b.SetBytes(int64(len(doc)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var n int
		tr := New(func(Event) { n++ })
		for off := 0; off < len(doc); off += chunkSize {
			end := min(off+chunkSize, len(doc))
			if _, err := tr.Write(doc[off:end]); err != nil {
				b.Fatal(err)
			}
		}
		if err := tr.Close(); err != nil || n == 0 {
			b.Fatal(err, n)
		}
	}
}

func BenchmarkTrackerWhole(b *testing.B)   { benchmarkTracker(b, 1<<30) }
func BenchmarkTracker64Bytes(b *testing.B) { benchmarkTracker(b, 64) }
func BenchmarkTracker1Byte(b *testing.B)   { benchmarkTracker(b, 1) }

// BenchmarkUnmarshal is a baseline: the stdlib decoding the same document at
// once. It reports no events, so it is a floor, not a like-for-like contest.
func BenchmarkUnmarshal(b *testing.B) {
	doc := benchDoc()
	b.SetBytes(int64(len(doc)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var v any
		if err := json.Unmarshal(doc, &v); err != nil {
			b.Fatal(err)
		}
	}
}
