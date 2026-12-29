package helium_test

import (
	"testing"

	"github.com/lestrrat-go/helium"
	"github.com/stretchr/testify/require"
)

const (
	renameNSP = "urn:p"
	renameNSX = "urn:x"
)

func TestSetActiveNamespaceClash(t *testing.T) {
	parse := func(t *testing.T, src string) (*helium.Document, *helium.Element) {
		t.Helper()
		doc, err := helium.NewParser().Parse(t.Context(), []byte(src))
		require.NoError(t, err)
		a, ok := helium.AsNode[*helium.Element](doc.DocumentElement().FirstChild())
		require.True(t, ok)
		return doc, a
	}

	testcases := []struct {
		name string
		src  string
	}{
		{name: "attribute", src: `<r xmlns:x="urn:one"><a xmlns:x="urn:one" x:k="v"/></r>`},
		{name: "attribute only", src: `<r xmlns:x="urn:one"><a x:k="v"/></r>`},
		{name: "declaration only", src: `<r><a xmlns:x="urn:one"/></r>`},
	}
	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			doc, a := parse(t, tc.src)
			before, err := helium.WriteString(doc)
			require.NoError(t, err)

			require.ErrorIs(t, a.SetActiveNamespace("x", "urn:two"), helium.ErrInvalidOperation)
			require.Equal(t, "a", a.Name())
			after, err := helium.WriteString(doc)
			require.NoError(t, err)
			require.Equal(t, before, after)

			require.NoError(t, a.SetActiveNamespace("x", "urn:one"))
			require.Equal(t, "x:a", a.Name())
		})
	}

	t.Run("default namespace declaration", func(t *testing.T) {
		_, a := parse(t, `<r><a xmlns="urn:one"/></r>`)
		require.ErrorIs(t, a.SetActiveNamespace("", "urn:two"), helium.ErrInvalidOperation)
		require.Equal(t, "urn:one", a.URI())
	})

	t.Run("ancestor declaration may be shadowed", func(t *testing.T) {
		_, a := parse(t, `<r xmlns:x="urn:one"><a/></r>`)
		require.NoError(t, a.SetActiveNamespace("x", "urn:two"))
		require.Equal(t, "urn:two", a.URI())
	})

	t.Run("copy keeps an existing clash", func(t *testing.T) {
		doc, a := parse(t, `<r><a xmlns:x="urn:one"/></r>`)
		ns, err := doc.CreateNamespace("x", "urn:two")
		require.NoError(t, err)
		a.SetNamespace(ns)

		copied, err := helium.CopyNode(a, helium.NewDefaultDocument())
		require.NoError(t, err)
		e, ok := helium.AsNode[*helium.Element](copied)
		require.True(t, ok)
		require.Equal(t, "urn:two", e.URI())
	})
}

func TestElementSetLocalName(t *testing.T) {
	const src = `<r xmlns:p="urn:p"><p:a xml:id="i" k="v"><b/></p:a></r>`
	doc, err := helium.NewParser().Parse(t.Context(), []byte(src))
	require.NoError(t, err)
	a, ok := helium.AsNode[*helium.Element](doc.DocumentElement().FirstChild())
	require.True(t, ok)
	require.Equal(t, "p:a", a.Name())

	for _, bad := range []string{"", "p:z", "1a", "a b"} {
		require.ErrorIs(t, a.SetLocalName(bad), helium.ErrInvalidOperation, "name %q", bad)
		require.Equal(t, "p:a", a.Name())
	}

	require.NoError(t, a.SetLocalName("z"))
	require.Equal(t, "p:z", a.Name())
	require.Equal(t, renameNSP, a.URI())
	require.True(t, a == doc.GetElementByID("i"))
	out, err := helium.WriteString(doc)
	require.NoError(t, err)
	require.Contains(t, out, `<p:z xml:id="i" k="v"><b/></p:z>`)
}

func TestElementSetName(t *testing.T) {
	// The target element is the first element with local name "t".
	find := func(doc *helium.Document) *helium.Element {
		var walk func(helium.Node) *helium.Element
		walk = func(n helium.Node) *helium.Element {
			if e, ok := n.(*helium.Element); ok && e.LocalName() == "t" {
				return e
			}
			for c := n.FirstChild(); c != nil; c = c.NextSibling() {
				if e := walk(c); e != nil {
					return e
				}
			}
			return nil
		}
		return walk(doc.DocumentElement())
	}

	testcases := []struct {
		name  string
		src   string
		nsuri string
		qname string // empty means SetName must fail
	}{
		{name: "current URI keeps prefix", src: `<r xmlns:a="urn:x" xmlns:b="urn:x"><b:t/></r>`, nsuri: renameNSX, qname: "b:u"},
		{name: "declared on element", src: `<r><t xmlns:p="urn:p"/></r>`, nsuri: renameNSP, qname: "p:u"},
		{name: "declared on ancestor", src: `<r xmlns:p="urn:p"><m><t/></m></r>`, nsuri: renameNSP, qname: "p:u"},
		{name: "default declaration", src: `<r xmlns="urn:d" xmlns:p="urn:p"><p:t/></r>`, nsuri: "urn:d", qname: "u"},
		{name: "nearest declaration", src: `<r xmlns:far="urn:x"><m xmlns:near="urn:x"><t/></m></r>`, nsuri: renameNSX, qname: "near:u"},
		{name: "shadowed declaration skipped", src: `<r xmlns:p="urn:x" xmlns:q="urn:x"><m xmlns:p="urn:other"><t/></m></r>`, nsuri: renameNSX, qname: "q:u"},
		{name: "only declaration shadowed", src: `<r xmlns:p="urn:x"><t xmlns:p="urn:other"/></r>`, nsuri: renameNSX},
		{name: "undeclared", src: `<r><t/></r>`, nsuri: renameNSX},
		{name: "declared on sibling only", src: `<r><s xmlns:p="urn:x"/><t/></r>`, nsuri: renameNSX},
		{name: "no namespace", src: `<r xmlns:p="urn:p"><p:t/></r>`, qname: "u"},
		{name: "no namespace below undeclared default", src: `<r xmlns="urn:d"><m xmlns=""><t/></m></r>`, qname: "u"},
		{name: "no namespace captured by inherited default", src: `<r xmlns="urn:d" xmlns:p="urn:p"><p:t/></r>`},
		{name: "no namespace captured by own default", src: `<r><t xmlns="urn:d"/></r>`},
	}
	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			doc, err := helium.NewParser().Parse(t.Context(), []byte(tc.src))
			require.NoError(t, err)
			e := find(doc)
			require.NotNil(t, e)
			before, err := helium.WriteString(doc)
			require.NoError(t, err)

			err = e.SetName(tc.nsuri, "u")
			after, werr := helium.WriteString(doc)
			require.NoError(t, werr)
			if tc.qname == "" {
				require.ErrorIs(t, err, helium.ErrInvalidOperation)
				require.Equal(t, before, after)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.qname, e.Name())

			reparsed, err := helium.NewParser().Parse(t.Context(), []byte(after))
			require.NoError(t, err)
			require.Contains(t, after, "<"+tc.qname)
			var got *helium.Element
			var walk func(helium.Node)
			walk = func(n helium.Node) {
				if el, ok := n.(*helium.Element); ok && el.LocalName() == "u" {
					got = el
				}
				for c := n.FirstChild(); c != nil; c = c.NextSibling() {
					walk(c)
				}
			}
			walk(reparsed.DocumentElement())
			require.NotNil(t, got)
			require.Equal(t, tc.nsuri, got.URI())
		})
	}

	t.Run("no namespace captured by an ancestor's undeclared default", func(t *testing.T) {
		doc := helium.NewDefaultDocument()
		root, err := doc.CreateElement("r")
		require.NoError(t, err)
		require.NoError(t, root.SetActiveNamespace("", "urn:d"))
		child, err := doc.CreateElement("t")
		require.NoError(t, err)
		require.NoError(t, root.AddChild(child))
		require.ErrorIs(t, child.SetName("", "u"), helium.ErrInvalidOperation)
		require.Equal(t, "t", child.LocalName())
	})

	t.Run("current URI without a declaration", func(t *testing.T) {
		doc := helium.NewDefaultDocument()
		e, err := doc.CreateElement("t")
		require.NoError(t, err)
		require.NoError(t, e.SetActiveNamespace("p", renameNSP))
		require.ErrorIs(t, e.SetName(renameNSP, "u"), helium.ErrInvalidOperation)
		require.Equal(t, "p:t", e.Name())
	})

	t.Run("xml namespace needs no declaration", func(t *testing.T) {
		doc, err := helium.NewParser().Parse(t.Context(), []byte(`<r><xml:t/></r>`))
		require.NoError(t, err)
		e := find(doc)
		require.NoError(t, e.SetName(e.URI(), "u"))
		require.Equal(t, "xml:u", e.Name())
	})

	t.Run("prefix held by an attribute is skipped", func(t *testing.T) {
		doc := helium.NewDefaultDocument()
		root, err := doc.CreateElement("r")
		require.NoError(t, err)
		require.NoError(t, root.DeclareNamespace("p", renameNSX))
		child, err := doc.CreateElement("t")
		require.NoError(t, err)
		require.NoError(t, root.AddChild(child))
		require.NoError(t, child.SetAttributeNS("k", "v", helium.NewNamespace("p", "urn:other")))
		require.ErrorIs(t, child.SetName(renameNSX, "u"), helium.ErrInvalidOperation)
		require.Equal(t, "t", child.Name())
	})

	t.Run("invalid local name", func(t *testing.T) {
		doc := helium.NewDefaultDocument()
		e, err := doc.CreateElement("t")
		require.NoError(t, err)
		require.ErrorIs(t, e.SetName("", "p:u"), helium.ErrInvalidOperation)
		require.Equal(t, "t", e.Name())
	})
}
