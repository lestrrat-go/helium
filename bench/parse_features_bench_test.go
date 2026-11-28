package bench_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/lestrrat-go/helium"
	"github.com/lestrrat-go/helium/enum"
	"github.com/lestrrat-go/helium/sax"
)

type featureHandler struct {
	sax.SAX2Handler
	dtd    *helium.DTD
	output *strings.Builder
}

func newFeatureHandler(b *testing.B) *featureHandler {
	b.Helper()
	doc := helium.NewDocument("1.0", "", helium.StandaloneImplicitNo)
	dtd, err := doc.CreateInternalSubset("root", "", "")
	if err != nil {
		b.Fatal(err)
	}
	h := &featureHandler{dtd: dtd}
	s := sax.New()
	consume := func(_ context.Context, data []byte) error {
		if h.output != nil {
			h.output.Write(data)
		}
		return nil
	}
	s.SetOnCharacters(sax.CharactersFunc(consume))
	s.SetOnCDataBlock(sax.CDataBlockFunc(consume))
	h.SAX2Handler = s
	return h
}

func (h *featureHandler) EntityDecl(_ context.Context, name string, typ enum.EntityType, publicID, systemID, content string) error {
	_, err := h.dtd.AddEntity(name, typ, publicID, systemID, content)
	return err
}

func (h *featureHandler) GetEntity(_ context.Context, name string) (sax.Entity, error) {
	ent, ok := h.dtd.LookupEntity(name)
	if !ok {
		return nil, errors.New("entity not found")
	}
	return ent, nil
}

// BenchmarkParseFeatures compares the same documents with a DOM, SAX callbacks,
// and SAX callbacks fed through 64-byte reads. All cases expand entities.
func BenchmarkParseFeatures(b *testing.B) {
	const count = 1000
	cases := []struct{ name, prefix, item, suffix, text string }{
		{"plain", `<root>`, `<item>hello world</item>`, `</root>`, "hello world"},
		{"namespaces", `<root xmlns:a="urn:a" xmlns:b="urn:b">`, `<a:item b:id="123">hello world</a:item>`, `</root>`, "hello world"},
		{"cdata", `<root>`, `<item><![CDATA[hello world]]></item>`, `</root>`, "hello world"},
		{"entities", `<!DOCTYPE root [<!ENTITY e "hello world">]><root>`, `<item>&e;</item>`, `</root>`, "hello world"},
	}
	for _, tc := range cases {
		data := []byte(tc.prefix + strings.Repeat(tc.item, count) + tc.suffix)
		limits := []struct {
			name  string
			value int
		}{{"default-limit", 0}}
		if tc.name == "entities" {
			limits = append(limits, struct {
				name  string
				value int
			}{"no-ratio-limit", -1})
		}
		for _, limit := range limits {
			for _, mode := range []string{"dom", "sax", "stream"} {
				b.Run(tc.name+"/"+limit.name+"/"+mode, func(b *testing.B) {
					parse := func(check bool) error {
						p := helium.NewParser().SubstituteEntities(true).MaxEntityAmplification(limit.value)
						var h *featureHandler
						var output strings.Builder
						if mode != "dom" {
							h = newFeatureHandler(b)
							if check {
								h.output = &output
							}
							p = p.SAXHandler(h)
						}
						var doc *helium.Document
						var err error
						if mode == "stream" {
							doc, err = p.ParseReader(context.Background(), &cappedReader{r: bytes.NewReader(data), size: 64})
						} else {
							doc, err = p.Parse(context.Background(), data)
						}
						if err != nil {
							return err
						}
						got := ""
						if h != nil {
							got = output.String()
						} else {
							if check {
								got = string(doc.DocumentElement().Content())
							}
							doc.Free()
						}
						if check && got != strings.Repeat(tc.text, count) {
							return fmt.Errorf("text mismatch: got %d bytes, want %d", len(got), count*len(tc.text))
						}
						return nil
					}
					if err := parse(true); err != nil {
						b.Fatal(err)
					}
					b.SetBytes(int64(len(data)))
					b.ReportAllocs()
					b.ResetTimer()
					for b.Loop() {
						if err := parse(false); err != nil {
							b.Fatal(err)
						}
					}
				})
			}
		}
	}
}
