package bench_test

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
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
const featureItemCount = 1000

func featureCases() []struct{ name, prefix, item, suffix, text string } {
	const rootClose = `</root>`
	const featureText = "hello world"
	return []struct{ name, prefix, item, suffix, text string }{
		{"plain", `<root>`, `<item>hello world</item>`, rootClose, featureText},
		{"namespaces", `<root xmlns:a="urn:a" xmlns:b="urn:b">`, `<a:item b:id="123">hello world</a:item>`, rootClose, featureText},
		{"cdata", `<root>`, `<item><![CDATA[hello world]]></item>`, rootClose, featureText},
		{"entities", `<!DOCTYPE root [<!ENTITY e "hello world">]><root>`, `<item>&e;</item>`, rootClose, featureText},
		{"entities-nested", `<!DOCTYPE root [<!ENTITY word "hello world"><!ENTITY e "&word;">]><root>`, `<item>&e;</item>`, rootClose, featureText},
		{"entities-markup", `<!DOCTYPE root [<!ENTITY e "<part>hello world</part>">]><root>`, `<item>&e;</item>`, rootClose, featureText},
	}
}

// encoding/xml does not read general entity declarations from the DTD.
func BenchmarkStdlibFeatures(b *testing.B) {
	for _, tc := range featureCases() {
		if strings.HasPrefix(tc.name, "entities") {
			continue
		}
		data := []byte(tc.prefix + strings.Repeat(tc.item, featureItemCount) + tc.suffix)
		b.Run(tc.name, func(b *testing.B) {
			parse := func(check bool) error {
				dec := xml.NewDecoder(bytes.NewReader(data))
				var output strings.Builder
				for {
					token, err := dec.Token()
					if err == io.EOF {
						break
					}
					if err != nil {
						return err
					}
					if chars, ok := token.(xml.CharData); check && ok {
						output.Write(chars)
					}
				}
				if check && output.String() != strings.Repeat(tc.text, featureItemCount) {
					return errors.New("text mismatch")
				}
				return nil
			}
			if err := parse(true); err != nil {
				b.Fatal(err)
			}
			b.SetBytes(int64(len(data)))
			b.ReportAllocs()
			for b.Loop() {
				if err := parse(false); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkParseFeatures(b *testing.B) {
	for _, tc := range featureCases() {
		data := []byte(tc.prefix + strings.Repeat(tc.item, featureItemCount) + tc.suffix)
		limits := []struct {
			name  string
			value int
		}{{"default-limit", 0}}
		if strings.HasPrefix(tc.name, "entities") {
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
						if check && got != strings.Repeat(tc.text, featureItemCount) {
							return fmt.Errorf("text mismatch: got %d bytes, want %d", len(got), featureItemCount*len(tc.text))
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
