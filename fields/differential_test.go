package fields

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

// validDocs are well-formed documents without duplicate keys.
var validDocs = []string{
	`null`, `true`, `false`, `0`, `-0`, `1`, `-1.5`, `1e10`, `1E+2`, `2.5e-3`, `123456789012345678901234567890`,
	`""`, `"plain"`, `"a b\tc\nd\\e\/f\"g"`, `"\u0000\u001fé€😀"`, `"héllo 日本語 😀"`,
	`{}`, `[]`, `[[]]`, `[{}]`, `{"a":{}}`, `{"a":[]}`,
	`{"a":1,"b":[true,false,null],"c":{"d":"e"}}`,
	"  {\n\t\"a\" : [ 1 , 2 ,\r\n 3 ] ,\n  \"b\" : { \"c\" : \"d\" }\n}  \n",
	`[1,2.5,"x",null,true,{"k":[1,[2,[3]]]}]`,
	`{"a/b":1,"m~n":2,"~1":3,"":4,"é\/x":5,"é":6,"\"":7,"\\":8}`,
	`{"title":"Streaming","tags":["a","b"],"meta":{"n":3,"ok":true},"body":"line1\nline2 ☃"}`,
	`[0,-0,0.0,0e0,1.0E-0,10,100]`,
	`{"emoji":"😀 😀","cjk":"日本語","esc":"éé"}`,
	`[[[[[[[[[[1]]]]]]]]]]`,
	`{"a":{"b":{"c":{"d":{"e":{"f":"deep"}}}}}}`,
}

func TestDifferentialAgainstEncodingJSON(t *testing.T) {
	for i, doc := range validDocs {
		t.Run(fmt.Sprintf("doc%d", i), func(t *testing.T) { checkAgainstStdlib(t, doc) })
	}
}

func TestDifferentialRandomDocuments(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	for i := 0; i < 300; i++ {
		doc := randomDoc(rng, 5)
		checkAgainstStdlib(t, doc)
	}
}

// checkAgainstStdlib checks one valid document against encoding/json, with
// whole-input and 1-byte chunks.
func checkAgainstStdlib(t *testing.T, doc string) {
	t.Helper()
	var want any
	if err := json.Unmarshal([]byte(doc), &want); err != nil {
		t.Fatalf("bad corpus entry %q: %v", doc, err)
	}
	for name, chunks := range map[string][][]byte{"whole": whole(doc), "bytewise": bytewise(doc)} {
		evs, err := run(chunks)
		if err != nil {
			t.Fatalf("%s %q: %v", name, doc, err)
		}
		checkNesting(t, evs)

		// The root value is exactly the input, and decodes like it.
		root, ok := rootValue(evs)
		if !ok {
			t.Fatalf("%s %q: no root FieldComplete", name, doc)
		}
		if !bytes.Equal(root, bytes.TrimSpace([]byte(doc))) {
			t.Fatalf("%s: root %q differs from input %q", name, root, doc)
		}
		var got any
		if err := json.Unmarshal(root, &got); err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("%s %q: root decodes to %v (%v), want %v", name, doc, got, err, want)
		}

		// Every completed field is the value found at its pointer.
		deltas := deltasByPath(evs)
		for _, ev := range evs {
			if ev.Kind != FieldComplete {
				continue
			}
			wantAt, ok := resolve(want, ev.Path)
			if !ok {
				t.Fatalf("%s %q: path %q does not resolve", name, doc, ev.Path)
			}
			var gotAt any
			if err := json.Unmarshal(ev.Value, &gotAt); err != nil || !reflect.DeepEqual(gotAt, wantAt) {
				t.Fatalf("%s %q: value at %q is %v (%v), want %v", name, doc, ev.Path, gotAt, err, wantAt)
			}
			if s, isStr := wantAt.(string); isStr && utf8.ValidString(s) && deltas[ev.Path] != s {
				t.Fatalf("%s %q: deltas at %q are %q, want %q", name, doc, ev.Path, deltas[ev.Path], s)
			}
		}
	}
}

// randomDoc builds a valid document with distinct keys per object.
func randomDoc(rng *rand.Rand, depth int) string {
	var b strings.Builder
	writeRandom(&b, rng, depth)
	return b.String()
}

func writeRandom(b *strings.Builder, rng *rand.Rand, depth int) {
	pick := rng.Intn(8)
	if depth == 0 && pick > 5 {
		pick = rng.Intn(6)
	}
	ws := func() {
		if rng.Intn(4) == 0 {
			b.WriteString([]string{" ", "\n", "\t", "\r\n"}[rng.Intn(4)])
		}
	}
	switch pick {
	case 0:
		b.WriteString("null")
	case 1:
		b.WriteString([]string{"true", "false"}[rng.Intn(2)])
	case 2:
		fmt.Fprintf(b, "%d", rng.Intn(2000)-1000)
	case 3:
		fmt.Fprintf(b, "%g", rng.NormFloat64()*1e3)
	case 4, 5:
		b.WriteString(randomString(rng))
	case 6:
		b.WriteByte('[')
		for i, n := 0, rng.Intn(5); i < n; i++ {
			if i > 0 {
				b.WriteByte(',')
			}
			ws()
			writeRandom(b, rng, depth-1)
			ws()
		}
		b.WriteByte(']')
	default:
		b.WriteByte('{')
		for i, n := 0, rng.Intn(5); i < n; i++ {
			if i > 0 {
				b.WriteByte(',')
			}
			ws()
			fmt.Fprintf(b, "%q", fmt.Sprintf("k%d%s", i, randomKeyTail(rng)))
			ws()
			b.WriteByte(':')
			ws()
			writeRandom(b, rng, depth-1)
			ws()
		}
		b.WriteByte('}')
	}
}

func randomKeyTail(rng *rand.Rand) string {
	return []string{"", "/", "~", "é", "a b", "日"}[rng.Intn(6)]
}

func randomString(rng *rand.Rand) string {
	pieces := []string{"a", "Z", " ", "é", "日", "😀", `\n`, `\"`, `\\`, `\/`, `é`, `😀`, `\t`, "~", "/"}
	var b strings.Builder
	b.WriteByte('"')
	for i, n := 0, rng.Intn(12); i < n; i++ {
		b.WriteString(pieces[rng.Intn(len(pieces))])
	}
	b.WriteByte('"')
	return b.String()
}

// Splitting the input anywhere must not change what is reported.
func TestChunkBoundaryEquivalence(t *testing.T) {
	docs := append([]string{}, validDocs...)
	docs = append(docs, `{"a":[1,"x`, `{"s":"é\ud83d`, `[1,2.`, `{"a":tru`)
	for _, doc := range docs {
		for _, heal := range []bool{false, true} {
			opts := []Option{WithHealing(heal)}
			ref, refErr := run(whole(doc), opts...)
			if refErr != nil && heal {
				t.Fatalf("%q: %v", doc, refErr)
			}
			check := func(label string, chunks [][]byte) {
				got, err := run(chunks, opts...)
				if (err == nil) != (refErr == nil) {
					t.Fatalf("%q %s: err %v, whole-input err %v", doc, label, err, refErr)
				}
				if !reflect.DeepEqual(withoutDeltas(got), withoutDeltas(ref)) {
					t.Fatalf("%q %s heal=%v: events differ\n got %q\nwant %q", doc, label, heal, brief(got), brief(ref))
				}
				if !reflect.DeepEqual(deltasByPath(got), deltasByPath(ref)) {
					t.Fatalf("%q %s: deltas differ: %q vs %q", doc, label, deltasByPath(got), deltasByPath(ref))
				}
			}
			check("1-byte", bytewise(doc))
			for cut := 1; cut < len(doc); cut++ {
				check(fmt.Sprintf("cut@%d", cut), [][]byte{[]byte(doc[:cut]), []byte(doc[cut:])})
			}
		}
	}
}
