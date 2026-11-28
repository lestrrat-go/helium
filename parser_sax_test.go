package helium_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lestrrat-go/helium"
	"github.com/lestrrat-go/helium/enum"
	"github.com/lestrrat-go/helium/sax"
	"github.com/stretchr/testify/require"
)

func TestSAXRepeatedEntityExpansion(t *testing.T) {
	for _, tc := range []struct {
		name, value, want string
	}{
		{"text", "hello", "hellohello"},
		{"markup", "<entity-child>hello</entity-child>", "<entity-child>hello</entity-child><entity-child>hello</entity-child>"},
	} {
		for _, reader := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/reader=%t", tc.name, reader), func(t *testing.T) {
				doc := helium.NewDefaultDocument()
				dtd, err := doc.CreateInternalSubset("root", "", "")
				require.NoError(t, err)
				var output strings.Builder
				h := sax.New()
				h.SetOnEntityDecl(sax.EntityDeclFunc(func(_ context.Context, name string, typ enum.EntityType, publicID, systemID, content string) error {
					_, err := dtd.AddEntity(name, typ, publicID, systemID, content)
					return err
				}))
				h.SetOnGetEntity(sax.GetEntityFunc(func(_ context.Context, name string) (sax.Entity, error) {
					ent, ok := dtd.LookupEntity(name)
					if !ok {
						return nil, errors.New("entity not found")
					}
					return ent, nil
				}))
				h.SetOnCharacters(sax.CharactersFunc(func(_ context.Context, data []byte) error {
					output.Write(data)
					return nil
				}))
				h.SetOnStartElementNS(sax.StartElementNSFunc(func(_ context.Context, local, _, _ string, _ []sax.Namespace, _ []sax.Attribute) error {
					if local == "entity-child" {
						output.WriteString("<entity-child>")
					}
					return nil
				}))
				h.SetOnEndElementNS(sax.EndElementNSFunc(func(_ context.Context, local, _, _ string) error {
					if local == "entity-child" {
						output.WriteString("</entity-child>")
					}
					return nil
				}))
				input := `<!DOCTYPE root [<!ENTITY e "` + tc.value + `">]><root>&e;&e;</root>`
				p := helium.NewParser().SubstituteEntities(true).SAXHandler(h)
				if reader {
					_, err = p.ParseReader(t.Context(), strings.NewReader(input))
				} else {
					_, err = p.Parse(t.Context(), []byte(input))
				}
				require.NoError(t, err)
				require.Equal(t, tc.want, output.String())
			})
		}
	}
}

func newEventEmitter(out io.Writer) sax.SAX2Handler {
	entities := map[string]*helium.Entity{}
	s := sax.New()
	s.SetOnSetDocumentLocator(sax.SetDocumentLocatorFunc(func(_ context.Context, loc sax.DocumentLocator) error {
		_, _ = fmt.Fprintf(out, "SAX.SetDocumentLocator()\n")
		return nil
	}))
	s.SetOnAttributeDecl(sax.AttributeDeclFunc(func(_ context.Context, elemName string, attrName string, typ enum.AttributeType, deftype enum.AttributeDefault, defvalue string, enum sax.Enumeration) error {
		// eek, defvalue is an interface, and interface == nil is only true
		// if the interface has no value AND not type, so.. hmmm.
		if defvalue == "" {
			defvalue = "NULL"
		}
		_, _ = fmt.Fprintf(out, "SAX.AttributeDecl(%s, %s, %d, %d, %s, ...)\n", elemName, attrName, typ, deftype, defvalue)
		return nil
	}))
	s.SetOnInternalSubset(sax.InternalSubsetFunc(func(_ context.Context, name, externalID, systemID string) error {
		_, _ = fmt.Fprintf(out, "SAX.InternalSubset(%s, %s, %s)\n", name, externalID, systemID)
		return nil
	}))
	s.SetOnReference(sax.ReferenceFunc(func(_ context.Context, name string) error {
		_, _ = fmt.Fprintf(out, "SAX.Reference(%s)\n", name)
		return nil
	}))
	s.SetOnGetEntity(sax.GetEntityFunc(func(_ context.Context, name string) (sax.Entity, error) {
		_, _ = fmt.Fprintf(out, "SAX.ResolveEntity(%s)\n", name)

		ent, ok := entities[name]
		if !ok {
			return nil, errors.New("entity not found")
		}
		return ent, nil
	}))

	s.SetOnGetParameterEntity(sax.GetParameterEntityFunc(func(_ context.Context, name string) (sax.Entity, error) {
		_, _ = fmt.Fprintf(out, "SAX.ResolveEntity(%s)\n", name)

		ent, ok := entities[name]
		if !ok {
			return nil, errors.New("entity not found")
		}
		return ent, nil
	}))

	s.SetOnEntityDecl(sax.EntityDeclFunc(func(ctxif context.Context, name string, typ enum.EntityType, publicID string, systemID string, notation string) error {
		_, _ = fmt.Fprintf(out, "SAX.UnparsedEntityDecl(%s, %d, %s, %s, %s)\n",
			name, typ, publicID, systemID, notation)

		doc := helium.NewDefaultDocument()
		dtd, err := doc.CreateInternalSubset("root", "", "")
		if err != nil {
			return err
		}
		if typ == enum.ExternalGeneralUnparsedEntity {
			if _, err := dtd.AddNotation(notation, "", ""); err != nil {
				return err
			}
		}
		ent, err := dtd.AddEntity(name, typ, publicID, systemID, notation)
		if err != nil {
			return err
		}
		entities[name] = ent
		return nil
	}))
	s.SetOnExternalSubset(sax.ExternalSubsetFunc(func(_ context.Context, name, externalID, systemID string) error {
		_, _ = fmt.Fprintf(out, "SAX.ExternalSubset(%s, %s, %s)\n", name, externalID, systemID)
		return nil
	}))
	s.SetOnElementDecl(sax.ElementDeclFunc(func(_ context.Context, name string, typ enum.ElementType, content sax.ElementContent) error {
		_, _ = fmt.Fprintf(out, "SAX.ElementDecl(%s, %d, ...)\n", name, typ)
		return nil
	}))
	s.SetOnStartDocument(sax.StartDocumentFunc(func(_ context.Context) error {
		_, _ = fmt.Fprintf(out, "SAX.StartDocument()\n")
		return nil
	}))
	s.SetOnEndDocument(sax.EndDocumentFunc(func(_ context.Context) error {
		_, _ = fmt.Fprintf(out, "SAX.EndDocument()\n")
		return nil
	}))
	s.SetOnComment(sax.CommentFunc(func(_ context.Context, data []byte) error {
		_, _ = fmt.Fprintf(out, "SAX.Comment(%s)\n", data)
		return nil
	}))
	charHandler := func(name string, _ context.Context, data []byte) error { //nolint:unparam // always nil but matches SAX handler signature
		var output string
		if len(data) > 30 {
			output = string(data[:30])
		} else {
			output = string(data)
		}

		_, _ = fmt.Fprintf(out, "SAX.%s(%s, %d)\n", name, output, len(data))
		return nil
	}
	s.SetOnIgnorableWhitespace(sax.IgnorableWhitespaceFunc(func(ctx context.Context, data []byte) error {
		return charHandler("IgnorableWhitespace", ctx, data)
	}))
	s.SetOnCharacters(sax.CharactersFunc(func(ctx context.Context, data []byte) error {
		return charHandler("Characters", ctx, data)
	}))
	s.SetOnStartElementNS(sax.StartElementNSFunc(func(_ context.Context, localname, prefix, uri string, namespaces []sax.Namespace, attrs []sax.Attribute) error {
		_, _ = fmt.Fprintf(out, "SAX.StartElementNS(%s, ", localname)

		if prefix != "" {
			_, _ = fmt.Fprintf(out, "%s, ", prefix)
		} else {
			_, _ = fmt.Fprintf(out, "NULL, ")
		}

		if uri != "" {
			_, _ = fmt.Fprintf(out, "'%s', ", uri)
		} else {
			_, _ = fmt.Fprintf(out, "NULL, ")
		}

		lns := len(namespaces)
		_, _ = fmt.Fprintf(out, "%d, ", lns)
		for _, ns := range namespaces {
			if prefix := ns.Prefix(); prefix != "" {
				_, _ = fmt.Fprintf(out, "xmlns:%s='%s'", ns.Prefix(), ns.URI())
			} else {
				_, _ = fmt.Fprintf(out, "xmlns='%s'", ns.URI())
			}
			_, _ = fmt.Fprintf(out, ", ")
		}

		defaulted := 0
		for _, attr := range attrs {
			if attr.IsDefault() {
				defaulted++
			}
		}

		_, _ = fmt.Fprintf(out, "%d, %d",
			len(attrs),
			defaulted, /* TODO - number of defaulted attributes */
		)

		if len(attrs) > 0 {
			_, _ = fmt.Fprintf(out, ", ")
			for i, attr := range attrs {
				_, _ = fmt.Fprintf(out, "%s='%.4s...', %d", attr.Name(), attr.Value(), len(attr.Value()))
				if i < len(attrs)-1 {
					_, _ = fmt.Fprintf(out, ", ")
				}
			}
		}

		_, _ = fmt.Fprintln(out, ")")

		return nil
	}))
	s.SetOnEndElementNS(sax.EndElementNSFunc(func(_ context.Context, localname, prefix, uri string) error {
		_, _ = fmt.Fprintf(out, "SAX.EndElementNS(%s, ", localname)

		if prefix != "" {
			_, _ = fmt.Fprintf(out, "%s, ", prefix)
		} else {
			_, _ = fmt.Fprintf(out, "NULL, ")
		}

		if uri != "" {
			_, _ = fmt.Fprintf(out, "'%s')\n", uri)
		} else {
			_, _ = fmt.Fprintf(out, "NULL)\n")
		}

		return nil
	}))
	return s
}

type parserChunkedReader struct {
	data  []byte
	chunk int
}

func (r *parserChunkedReader) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, io.EOF
	}
	n := min(r.chunk, len(r.data), len(p))
	copy(p, r.data[:n])
	r.data = r.data[n:]
	return n, nil
}

func newStopParserEntityHandler(seen *[]string, resolve sax.ResolveEntityFunc) sax.SAX2Handler {
	tb := helium.NewTreeBuilder()
	wrapper := sax.New()

	wrapper.SetOnSetDocumentLocator(sax.SetDocumentLocatorFunc(func(ctx context.Context, loc sax.DocumentLocator) error {
		return tb.SetDocumentLocator(ctx, loc)
	}))
	wrapper.SetOnStartDocument(sax.StartDocumentFunc(func(ctx context.Context) error {
		return tb.StartDocument(ctx)
	}))
	wrapper.SetOnEndDocument(sax.EndDocumentFunc(func(ctx context.Context) error {
		return tb.EndDocument(ctx)
	}))
	wrapper.SetOnInternalSubset(sax.InternalSubsetFunc(func(ctx context.Context, name, externalID, systemID string) error {
		return tb.InternalSubset(ctx, name, externalID, systemID)
	}))
	wrapper.SetOnExternalSubset(sax.ExternalSubsetFunc(func(ctx context.Context, name, externalID, systemID string) error {
		return tb.ExternalSubset(ctx, name, externalID, systemID)
	}))
	wrapper.SetOnEntityDecl(sax.EntityDeclFunc(func(ctx context.Context, name string, typ enum.EntityType, publicID, systemID, notation string) error {
		return tb.EntityDecl(ctx, name, typ, publicID, systemID, notation)
	}))
	wrapper.SetOnGetEntity(sax.GetEntityFunc(func(ctx context.Context, name string) (sax.Entity, error) {
		return tb.GetEntity(ctx, name)
	}))
	wrapper.SetOnGetParameterEntity(sax.GetParameterEntityFunc(func(ctx context.Context, name string) (sax.Entity, error) {
		return tb.GetParameterEntity(ctx, name)
	}))
	wrapper.SetOnResolveEntity(sax.ResolveEntityFunc(func(ctx context.Context, publicID, systemID string) (sax.ParseInput, error) {
		if resolve != nil {
			return resolve(ctx, publicID, systemID)
		}
		return tb.ResolveEntity(ctx, publicID, systemID)
	}))
	wrapper.SetOnStartElementNS(sax.StartElementNSFunc(func(ctx context.Context, localname, prefix, uri string, namespaces []sax.Namespace, attrs []sax.Attribute) error {
		*seen = append(*seen, localname)
		if err := tb.StartElementNS(ctx, localname, prefix, uri, namespaces, attrs); err != nil {
			return err
		}
		if localname == "stop" {
			helium.StopParser(ctx)
			return nil
		}
		return nil
	}))
	wrapper.SetOnEndElementNS(sax.EndElementNSFunc(func(ctx context.Context, localname, prefix, uri string) error {
		return tb.EndElementNS(ctx, localname, prefix, uri)
	}))
	wrapper.SetOnCharacters(sax.CharactersFunc(func(ctx context.Context, ch []byte) error {
		return tb.Characters(ctx, ch)
	}))
	wrapper.SetOnIgnorableWhitespace(sax.IgnorableWhitespaceFunc(func(ctx context.Context, ch []byte) error {
		return tb.IgnorableWhitespace(ctx, ch)
	}))
	wrapper.SetOnComment(sax.CommentFunc(func(ctx context.Context, value []byte) error {
		return tb.Comment(ctx, value)
	}))
	wrapper.SetOnProcessingInstruction(sax.ProcessingInstructionFunc(func(ctx context.Context, target, data string) error {
		return tb.ProcessingInstruction(ctx, target, data)
	}))
	wrapper.SetOnCDataBlock(sax.CDataBlockFunc(func(ctx context.Context, value []byte) error {
		return tb.CDataBlock(ctx, value)
	}))
	wrapper.SetOnReference(sax.ReferenceFunc(func(ctx context.Context, name string) error {
		return tb.Reference(ctx, name)
	}))

	return wrapper
}

// startElementRecorder builds a SAX handler that records start-element local
// names, so a test can prove the buffered bytes were parsed before any read
// error was surfaced.
func startElementRecorder(seen *[]string) sax.SAX2Handler {
	h := sax.New()
	h.SetOnStartElementNS(sax.StartElementNSFunc(func(_ context.Context, local, _, _ string, _ []sax.Namespace, _ []sax.Attribute) error {
		*seen = append(*seen, local)
		return nil
	}))
	return h
}

func TestSAXEvents(t *testing.T) {
	t.Parallel()

	t.Run("events", func(t *testing.T) {
		skipped := map[string]struct{}{}

		dir := "test"
		files, err := os.ReadDir(dir)
		require.NoError(t, err, "os.ReadDir should succeed")

		for _, fi := range files {
			if fi.IsDir() {
				continue
			}

			if _, ok := skipped[fi.Name()]; ok {
				t.Logf("Skipping test for '%s' for now...", fi.Name())
				continue
			}

			fn := filepath.Join(dir, fi.Name())
			if !strings.HasSuffix(fn, ".xml") {
				continue
			}

			goldenfn := strings.ReplaceAll(fn, ".xml", ".sax2")
			if _, err := os.Stat(goldenfn); err != nil {
				continue
			}

			t.Logf("Testing %s...", fn)

			in, err := os.ReadFile(fn)
			require.NoError(t, err, "os.ReadFile should succeed")

			golden, err := os.ReadFile(goldenfn)
			require.NoError(t, err, "os.ReadFile should succeed")

			out := bytes.Buffer{}
			p := helium.NewParser().SAXHandler(newEventEmitter(&out))

			_, err = p.Parse(t.Context(), in)
			if err != nil {
				t.Logf("source XML: %s", in)
			}
			require.NoError(t, err, "Parse should succeed (file = %s)", fn)

			if string(golden) != out.String() {
				errout, err := os.OpenFile(fn+".err", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
				if err != nil {
					t.Logf("Failed to file to save output: %s", err)
					return
				}
				defer func() { _ = errout.Close() }()

				_, _ = errout.Write(out.Bytes())
			}
			require.Equal(t, string(golden), out.String(), "SAX event streams should match (file = %s)", fn)
		}
	})

	// the attribute-value WFC
	// walk resolves nested references through the SAX getEntity callback, so a pure
	// SAX-event parse — a custom handler that REPLACES the tree builder, leaving no
	// document being built and thus an empty document entity table — still catches
	// an INDIRECT external reference in an attribute value.
	//
	// The document references the outer entity in element CONTENT before the
	// attribute. Under SubstituteEntities(false) that content reference marks the
	// entity checked, so the attribute-value path cannot lean on a one-shot
	// replacement-text re-validation gated on the checked bit; the memoized
	// attribute-value WFC walk must run regardless, resolving the nested external
	// entity — reachable ONLY through the custom handler's GetEntity — and rejecting
	// it ("No External Entity References"). A document-table-only walk misses this.
	t.Run("an indirect entity reference in an attribute value", func(t *testing.T) {
		// An external parsed entity is legal in element content but a WFC violation
		// when reached (directly or indirectly) from an attribute value, so it is the
		// clean way to check an entity in content first and still violate in an
		// attribute. It is known ONLY to the custom GetEntity, never declared in the
		// parsed DTD nor present in any document table.
		extDoc := helium.NewDefaultDocument()
		extDTD, err := extDoc.CreateInternalSubset("r", "", "")
		require.NoError(t, err)
		ext, err := extDTD.AddEntity("ext", enum.ExternalGeneralParsedEntity, "", "nul", "")
		require.NoError(t, err)

		// A pure SAX-event handler (NOT a TreeBuilder): no document tree is built, so
		// pctx.doc is absent and the document entity table is empty. Declared entities
		// are captured from the entity-declaration callback; the nested "ext" is
		// pre-seeded so only GetEntity can resolve it.
		h := sax.New()
		entities := map[string]*helium.Entity{"ext": ext}
		h.SetOnEntityDecl(sax.EntityDeclFunc(func(_ context.Context, name string, typ enum.EntityType, publicID, systemID, notation string) error {
			d := helium.NewDefaultDocument()
			dtd, derr := d.CreateInternalSubset("r", "", "")
			if derr != nil {
				return derr
			}
			e, derr := dtd.AddEntity(name, typ, publicID, systemID, notation)
			if derr != nil {
				return derr
			}
			entities[name] = e
			return nil
		}))
		h.SetOnGetEntity(sax.GetEntityFunc(func(_ context.Context, name string) (sax.Entity, error) {
			if e, ok := entities[name]; ok {
				return e, nil
			}
			return nil, nil //nolint:nilnil
		}))

		const doc = `<!DOCTYPE r [
<!ELEMENT r ANY>
<!ELEMENT e EMPTY>
<!ATTLIST e a CDATA #IMPLIED>
<!ENTITY outer "&ext;">
]>
<r>&outer;<e a="&outer;"/></r>`

		_, perr := helium.NewParser().SubstituteEntities(false).SAXHandler(h).
			Parse(t.Context(), []byte(doc))
		require.Error(t, perr, "an indirect external reference resolvable only via SAX GetEntity must violate the attribute-value WFC even after the entity is used in content")
		require.Contains(t, perr.Error(), "attribute references external entity")
	})

	// Start and end events report the local name and the prefix of ASCII and
	// non-ASCII qualified names, with DTD defaults applied by qualified name.
	t.Run("qualified names", func(t *testing.T) {
		const doc = `<!DOCTYPE p:r [<!ATTLIST p:c a CDATA "d">]>` +
			`<p:r xmlns:p="urn:p" xmlns:é="urn:e"><p:c/><é:ŕ é:a="1"><r/></é:ŕ></p:r>`
		const want = "SAX.StartElementNS(r, p, 'urn:p', 2, xmlns:p='urn:p', xmlns:é='urn:e', 0, 0)\n" +
			"SAX.StartElementNS(c, p, 'urn:p', 0, 1, 1, a='d...', 1)\n" +
			"SAX.EndElementNS(c, p, 'urn:p')\n" +
			"SAX.StartElementNS(ŕ, é, 'urn:e', 0, 1, 0, é:a='1...', 1)\n" +
			"SAX.StartElementNS(r, NULL, NULL, 0, 0, 0)\n" + //nolint:dupword // NULL prefix and NULL URI
			"SAX.EndElementNS(r, NULL, NULL)\n" +
			"SAX.EndElementNS(ŕ, é, 'urn:e')\n" +
			"SAX.EndElementNS(r, p, 'urn:p')\n"

		var out bytes.Buffer
		_, err := helium.NewParser().DefaultDTDAttributes(true).SAXHandler(newEventEmitter(&out)).
			Parse(t.Context(), []byte(doc))
		require.NoError(t, err, "Parse should succeed")

		var got strings.Builder
		for line := range strings.Lines(out.String()) {
			if strings.HasPrefix(line, "SAX.StartElementNS(") || strings.HasPrefix(line, "SAX.EndElementNS(") {
				got.WriteString(line)
			}
		}
		require.Equal(t, want, got.String(), "element events must carry the local name and prefix")
	})
}

func TestDocumentLocator(t *testing.T) {
	t.Parallel()

	t.Run("IDs", func(t *testing.T) {
		const baseURI = "test://document.xml"
		var gotPublicID, gotSystemID string

		s := sax.New()
		s.SetOnSetDocumentLocator(sax.SetDocumentLocatorFunc(func(_ context.Context, loc sax.DocumentLocator) error {
			gotPublicID = loc.GetPublicID()
			gotSystemID = loc.GetSystemID()
			return nil
		}))
		s.SetOnStartDocument(sax.StartDocumentFunc(func(_ context.Context) error { return nil }))
		s.SetOnEndDocument(sax.EndDocumentFunc(func(_ context.Context) error { return nil }))
		s.SetOnStartElementNS(sax.StartElementNSFunc(func(_ context.Context, _, _, _ string, _ []sax.Namespace, _ []sax.Attribute) error {
			return nil
		}))
		s.SetOnEndElementNS(sax.EndElementNSFunc(func(_ context.Context, _, _, _ string) error { return nil }))
		s.SetOnCharacters(sax.CharactersFunc(func(_ context.Context, _ []byte) error { return nil }))

		p := helium.NewParser().SAXHandler(s).BaseURI(baseURI)

		_, err := p.Parse(t.Context(), []byte(`<root/>`))
		require.NoError(t, err, "Parse should succeed")
		require.Equal(t, "", gotPublicID, "GetPublicID should return empty string")
		require.Equal(t, baseURI, gotSystemID, "GetSystemID should return base URI")
	})

	t.Run("current input ID", func(t *testing.T) {
		const input = `<?xml version="1.0"?>
<!DOCTYPE doc [
  <!ENTITY x "hello">
]>
<doc>&x;</doc>`

		p := helium.NewParser().SubstituteEntities(true)
		doc, err := p.Parse(t.Context(), []byte(input))
		require.NoError(t, err)
		require.NotNil(t, doc)
		require.Equal(t, "hello", string(doc.DocumentElement().Content()))
	})
}

func TestStopParser(t *testing.T) {
	t.Parallel()

	t.Run("in Characters", func(t *testing.T) {
		t.Parallel()
		const input = `<?xml version="1.0"?>
<root>
  <a>hello</a>
  <b>world</b>
</root>`

		s := sax.New()
		s.SetOnCharacters(sax.CharactersFunc(func(ctx context.Context, ch []byte) error {
			if string(ch) == "hello" {
				helium.StopParser(ctx)
			}
			return nil
		}))

		p := helium.NewParser().SAXHandler(s)

		_, err := p.Parse(t.Context(), []byte(input))
		require.NoError(t, err, "StopParser should not produce an error")
	})

	t.Run("on final chunk of a multi-chunk char-data run", func(t *testing.T) {
		t.Parallel()
		// Regression: a SAX handler that stops on the LAST sub-chunk of a
		// chunked character-data callback must not let the parser scan/emit any
		// further chunk. A pure-whitespace prefix larger than the blank-prefix
		// budget is reclassified as character data and flushed via a single
		// multi-chunk callback, then the rest of the run is streamed in bounded
		// chunks. Stopping on the final sub-chunk of that flush previously
		// returned nil, so the streaming tail still read and emitted one more
		// chunk after the stop.
		//
		// With CharBufferSize(8) the budget floor is 64 KiB, so the prefix is
		// reclassified once the buffered blanks first exceed 64 KiB: the first
		// multiple of 8 strictly greater than 65536 is 65544. Stop exactly when
		// that prefix has been delivered (its final sub-chunk).
		const prefix = 65544
		input := "<root>" + strings.Repeat(" ", prefix+4000) + "<child/></root>"

		var total int
		var stopped bool
		var afterStop int

		s := sax.New()
		s.SetOnCharacters(sax.CharactersFunc(func(ctx context.Context, ch []byte) error {
			if stopped {
				afterStop += len(ch)
			}
			total += len(ch)
			if !stopped && total == prefix {
				helium.StopParser(ctx)
				stopped = true
			}
			return nil
		}))

		p := helium.NewParser().SAXHandler(s).CharBufferSize(8)

		_, err := p.Parse(t.Context(), []byte(input))
		require.NoError(t, err, "StopParser should not produce an error")
		require.True(t, stopped, "StopParser should have fired on the prefix's final sub-chunk")
		require.Zero(t, afterStop, "no character data should be emitted after StopParser")
	})

	t.Run("in StartElementNS", func(t *testing.T) {
		t.Parallel()
		const input = `<?xml version="1.0"?>
<root>
  <a>hello</a>
  <target>stop here</target>
  <c>should not reach</c>
</root>`

		var seen []string
		s := sax.New()
		s.SetOnStartElementNS(sax.StartElementNSFunc(func(ctx context.Context, localname, prefix, uri string, namespaces []sax.Namespace, attrs []sax.Attribute) error {
			seen = append(seen, localname)
			if localname == "target" {
				helium.StopParser(ctx)
			}
			return nil
		}))

		p := helium.NewParser().SAXHandler(s)

		_, err := p.Parse(t.Context(), []byte(input))
		require.NoError(t, err, "StopParser should not produce an error")
		require.Contains(t, seen, "root")
		require.Contains(t, seen, "a")
		require.Contains(t, seen, "target")
		require.NotContains(t, seen, "c", "elements after stop should not be seen")
	})

	t.Run("via PushParser", func(t *testing.T) {
		t.Parallel()
		const input = `<?xml version="1.0"?>
<root>
  <a>hello</a>
  <b>world</b>
</root>`

		s := sax.New()
		s.SetOnStartElementNS(sax.StartElementNSFunc(func(ctx context.Context, localname, prefix, uri string, namespaces []sax.Namespace, attrs []sax.Attribute) error {
			if localname == "b" {
				helium.StopParser(ctx)
			}
			return nil
		}))

		p := helium.NewParser().SAXHandler(s)
		pp := p.NewPushParser(t.Context())
		require.NoError(t, pp.Push([]byte(input)))
		_, err := pp.Close()
		require.NoError(t, err, "PushParser Close should not produce an error after StopParser")
	})

	t.Run("in StartDocument", func(t *testing.T) {
		t.Parallel()
		const input = `<?xml version="1.0"?><root><child/></root>`

		s := sax.New()
		s.SetOnStartDocument(sax.StartDocumentFunc(func(ctx context.Context) error {
			helium.StopParser(ctx)
			return nil
		}))

		p := helium.NewParser().SAXHandler(s)

		_, err := p.Parse(t.Context(), []byte(input))
		require.NoError(t, err, "StopParser in StartDocument should not produce an error")
	})

	t.Run("returns partial doc", func(t *testing.T) {
		t.Parallel()
		const input = `<?xml version="1.0"?>
<root>
  <a>hello</a>
  <b>world</b>
  <c>end</c>
</root>`

		tb := helium.NewTreeBuilder()
		wrapper := sax.New()
		wrapper.SetOnSetDocumentLocator(sax.SetDocumentLocatorFunc(func(ctx context.Context, loc sax.DocumentLocator) error {
			return tb.SetDocumentLocator(ctx, loc)
		}))
		wrapper.SetOnStartDocument(sax.StartDocumentFunc(func(ctx context.Context) error {
			return tb.StartDocument(ctx)
		}))
		wrapper.SetOnEndDocument(sax.EndDocumentFunc(func(ctx context.Context) error {
			return tb.EndDocument(ctx)
		}))
		wrapper.SetOnStartElementNS(sax.StartElementNSFunc(func(ctx context.Context, localname, prefix, uri string, namespaces []sax.Namespace, attrs []sax.Attribute) error {
			if localname == "b" {
				helium.StopParser(ctx)
				return nil
			}
			return tb.StartElementNS(ctx, localname, prefix, uri, namespaces, attrs)
		}))
		wrapper.SetOnEndElementNS(sax.EndElementNSFunc(func(ctx context.Context, localname, prefix, uri string) error {
			return tb.EndElementNS(ctx, localname, prefix, uri)
		}))
		wrapper.SetOnCharacters(sax.CharactersFunc(func(ctx context.Context, ch []byte) error {
			return tb.Characters(ctx, ch)
		}))
		wrapper.SetOnIgnorableWhitespace(sax.IgnorableWhitespaceFunc(func(ctx context.Context, ch []byte) error {
			return tb.IgnorableWhitespace(ctx, ch)
		}))
		wrapper.SetOnComment(sax.CommentFunc(func(ctx context.Context, value []byte) error {
			return tb.Comment(ctx, value)
		}))
		wrapper.SetOnProcessingInstruction(sax.ProcessingInstructionFunc(func(ctx context.Context, target, data string) error {
			return tb.ProcessingInstruction(ctx, target, data)
		}))
		wrapper.SetOnCDataBlock(sax.CDataBlockFunc(func(ctx context.Context, value []byte) error {
			return tb.CDataBlock(ctx, value)
		}))
		wrapper.SetOnReference(sax.ReferenceFunc(func(ctx context.Context, name string) error {
			return tb.Reference(ctx, name)
		}))

		p := helium.NewParser().SAXHandler(wrapper)

		doc, err := p.Parse(t.Context(), []byte(input))
		require.NoError(t, err)
		require.NotNil(t, doc)

		var buf bytes.Buffer
		d := helium.NewWriter()
		require.NoError(t, d.WriteTo(&buf, doc))
		out := buf.String()
		require.Contains(t, out, "<a>")
		require.Contains(t, out, "hello")
		require.NotContains(t, out, "<b>")
		require.NotContains(t, out, "<c>")
	})

	t.Run("nil context", func(t *testing.T) {
		t.Parallel()
		helium.StopParser(nil) //nolint:staticcheck // intentional: verifying nil-context guard in StopParser
		helium.StopParser(context.Background())
	})

	t.Run("via ParseReader", func(t *testing.T) {
		t.Parallel()
		const input = `<?xml version="1.0"?>
<root>
  <a>hello</a>
  <b>world</b>
</root>`

		s := sax.New()
		s.SetOnStartElementNS(sax.StartElementNSFunc(func(ctx context.Context, localname, prefix, uri string, namespaces []sax.Namespace, attrs []sax.Attribute) error {
			if localname == "b" {
				helium.StopParser(ctx)
			}
			return nil
		}))

		p := helium.NewParser().SAXHandler(s)

		_, err := p.ParseReader(t.Context(), bytes.NewReader([]byte(input)))
		require.NoError(t, err, "StopParser should not produce an error via ParseReader")
	})

	t.Run("in expanded internal entity", func(t *testing.T) {
		// Not parallel: uses shared `seen` slice via newStopParserEntityHandler
		const input = `<?xml version="1.0"?>
<!DOCTYPE root [
  <!ENTITY inner "<stop/><entity-after/>">
]>
<root>&inner;<after/></root>`

		var seen []string
		s := newStopParserEntityHandler(&seen, nil)

		p := helium.NewParser().SAXHandler(s).SubstituteEntities(true)

		_, err := p.Parse(t.Context(), []byte(input))
		require.NoError(t, err, "StopParser should work while expanding internal parsed entities")
		require.Contains(t, seen, "root")
		require.Contains(t, seen, "stop")
		require.NotContains(t, seen, "entity-after")
		require.NotContains(t, seen, "after")
	})

	t.Run("in expanded external entity", func(t *testing.T) {
		// Not parallel: uses shared `seen` slice via newStopParserEntityHandler
		const input = `<?xml version="1.0"?>
<!DOCTYPE root [
  <!ENTITY ext SYSTEM "ext.xml">
]>
<root>&ext;<after/></root>`

		var seen []string
		s := newStopParserEntityHandler(&seen, sax.ResolveEntityFunc(func(_ context.Context, publicID, systemID string) (sax.ParseInput, error) {
			if systemID == "ext.xml" {
				return newStringParseInput("<stop/><entity-after/>", systemID), nil
			}
			return nil, sax.ErrHandlerUnspecified
		}))

		p := helium.NewParser().BlockXXE(false).SAXHandler(s).SubstituteEntities(true)

		_, err := p.Parse(t.Context(), []byte(input))
		require.NoError(t, err, "StopParser should work while expanding external parsed entities")
		require.Contains(t, seen, "root")
		require.Contains(t, seen, "stop")
		require.NotContains(t, seen, "entity-after")
		require.NotContains(t, seen, "after")
	})
}

func TestSAXWhitespace(t *testing.T) {
	t.Parallel()

	// A SAX wrapper that delegates to a TreeBuilder builds a DOM yet has
	// pctx.treeBuilder == nil (it is not the concrete *TreeBuilder). With
	// StripBlanks(true) and a tiny CharBufferSize, a pure-whitespace run longer than
	// the blank-prefix budget must still be classified over the whole run and
	// delivered via IgnorableWhitespace (which the TreeBuilder drops under
	// StripBlanks) — not downgraded to Characters by the chunked path's budget cap,
	// which would leave a stray whitespace text node in the DOM.
	t.Run("the char buffer strips blanks through the TreeBuilder wrapper", func(t *testing.T) {
		tb := helium.NewTreeBuilder()
		wrapper := sax.New()
		wrapper.SetOnSetDocumentLocator(sax.SetDocumentLocatorFunc(func(ctx context.Context, loc sax.DocumentLocator) error {
			return tb.SetDocumentLocator(ctx, loc)
		}))
		wrapper.SetOnStartDocument(sax.StartDocumentFunc(func(ctx context.Context) error {
			return tb.StartDocument(ctx)
		}))
		wrapper.SetOnEndDocument(sax.EndDocumentFunc(func(ctx context.Context) error {
			return tb.EndDocument(ctx)
		}))
		wrapper.SetOnStartElementNS(sax.StartElementNSFunc(func(ctx context.Context, localname, prefix, uri string, namespaces []sax.Namespace, attrs []sax.Attribute) error {
			return tb.StartElementNS(ctx, localname, prefix, uri, namespaces, attrs)
		}))
		wrapper.SetOnEndElementNS(sax.EndElementNSFunc(func(ctx context.Context, localname, prefix, uri string) error {
			return tb.EndElementNS(ctx, localname, prefix, uri)
		}))
		wrapper.SetOnCharacters(sax.CharactersFunc(func(ctx context.Context, ch []byte) error {
			return tb.Characters(ctx, ch)
		}))
		wrapper.SetOnIgnorableWhitespace(sax.IgnorableWhitespaceFunc(func(ctx context.Context, ch []byte) error {
			return tb.IgnorableWhitespace(ctx, ch)
		}))

		// CharBufferSize(8) gives a blank-prefix budget floored at 64 KiB; a
		// whitespace run past that budget is what the chunked path would downgrade
		// to Characters. Keep it well above the floor.
		input := "<root>" + strings.Repeat(" ", 70000) + "<child/></root>"

		p := helium.NewParser().SAXHandler(wrapper).StripBlanks(true).CharBufferSize(8)
		doc, err := p.Parse(t.Context(), []byte(input))
		require.NoError(t, err)
		require.NotNil(t, doc)

		root := findDocumentElement(doc)
		require.NotNil(t, root, "document element must exist")
		first := root.FirstChild()
		require.NotNil(t, first, "root must have children")
		require.Equal(t, helium.ElementNode, first.Type(),
			"large whitespace run must be dropped as ignorable whitespace, not delivered as a text node")
	})

	t.Run("a chunked reader preserves ignorable-whitespace classification", func(t *testing.T) {
		var events []string

		h := sax.New()
		h.SetOnSetDocumentLocator(sax.SetDocumentLocatorFunc(func(context.Context, sax.DocumentLocator) error { return nil }))
		h.SetOnStartDocument(sax.StartDocumentFunc(func(context.Context) error { return nil }))
		h.SetOnEndDocument(sax.EndDocumentFunc(func(context.Context) error { return nil }))
		h.SetOnStartElementNS(sax.StartElementNSFunc(func(context.Context, string, string, string, []sax.Namespace, []sax.Attribute) error {
			return nil
		}))
		h.SetOnEndElementNS(sax.EndElementNSFunc(func(context.Context, string, string, string) error { return nil }))
		h.SetOnCharacters(sax.CharactersFunc(func(_ context.Context, ch []byte) error {
			events = append(events, "characters:"+string(ch))
			return nil
		}))
		h.SetOnIgnorableWhitespace(sax.IgnorableWhitespaceFunc(func(_ context.Context, ch []byte) error {
			events = append(events, "ignorable:"+string(ch))
			return nil
		}))

		xml := "<root>\n  <a/>\n  <b/>\n</root>"
		reader := &parserChunkedReader{
			data:  []byte(xml),
			chunk: 2,
		}

		doc, err := helium.NewParser().SAXHandler(h).ParseReader(t.Context(), reader)
		require.NoError(t, err)
		require.Nil(t, doc)

		for _, event := range events {
			require.False(t, strings.HasPrefix(event, "characters:"), "unexpected character event: %s", event)
		}
		require.Equal(t, []string{
			"ignorable:\n  ",
			"ignorable:\n  ",
			"ignorable:\n",
		}, events)
	})
}

func TestDisableSAX(t *testing.T) {
	t.Parallel()

	t.Run("recover continues parsing", func(t *testing.T) {
		t.Parallel()

		// XML with a broken sibling element (mismatched end tag) followed by valid content
		const input = `<?xml version="1.0"?>
<root>
  <good>ok</good>
  <bad>text</baaaad>
  <after>more</after>
</root>`

		p := helium.NewParser().RecoverOnError(true)
		doc, err := p.Parse(t.Context(), []byte(input))
		require.Error(t, err, "malformed XML should return error")
		require.NotNil(t, doc, "Recover should return a partial document")

		root := doc.DocumentElement()
		require.NotNil(t, root, "root element should exist")
		require.Equal(t, "root", root.Name())
	})

	t.Run("callbacks suppressed", func(t *testing.T) {
		t.Parallel()

		const input = `<?xml version="1.0"?>
<root>
  <before/>
  <bad>text</baaaad>
  <after/>
</root>`

		var elements []string
		sh := sax.New()
		sh.SetOnStartElementNS(sax.StartElementNSFunc(func(_ context.Context, localname string, _ string, _ string, _ []sax.Namespace, _ []sax.Attribute) error {
			elements = append(elements, localname)
			return nil
		}))

		p := helium.NewParser().SAXHandler(sh).RecoverOnError(true)
		_, err := p.Parse(t.Context(), []byte(input))
		require.Error(t, err)

		// "root" and "before" should have been delivered before the error.
		// "bad" starts parsing (StartElementNS fires before content error).
		// "after" should NOT appear because disableSAX is set after the error.
		require.Contains(t, elements, "root")
		require.Contains(t, elements, "before")
		require.NotContains(t, elements, "after", "elements after error should be suppressed")
	})

	t.Run("no effect without recover", func(t *testing.T) {
		t.Parallel()

		const input = `<?xml version="1.0"?>
<root>
  <bad>text</baaaad>
  <after/>
</root>`

		p := helium.NewParser()
		doc, err := p.Parse(t.Context(), []byte(input))
		require.Error(t, err, "malformed XML should fail")
		require.Nil(t, doc, "without RecoverOnError, no document should be returned")
	})
}
