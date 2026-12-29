package helium

import (
	"fmt"
	"strings"

	"github.com/lestrrat-go/helium/internal/lexicon"
	"github.com/lestrrat-go/helium/internal/xmlchar"
)

// Element represents an XML element node (libxml2: xmlNode with type XML_ELEMENT_NODE).
type Element struct {
	node
	// contentHasReference records that a reference (a character reference or a
	// general-entity reference) appeared directly in this element's content. A
	// reference is content per XML production [43], so an element declared EMPTY
	// that contains one is invalid (VC: Element Valid, errata 2e E15a) even when
	// the reference expands to nothing and leaves the element childless. It is set
	// by the parser and read ONLY by element-content validity; it is invisible to
	// serialization, C14N, XPath, and copy.
	contentHasReference bool
}

func newElement(name string) *Element {
	e := Element{}
	e.name = name
	e.etype = ElementNode
	return &e
}

// SetLocalName changes the element's local name in place (libxml2:
// xmlNodeSetName). The namespace, prefix, declarations, attributes, children and
// position are unchanged. Attribute types assigned from a DTD keep the values
// they got for the old name. It returns a %w-wrapped ErrInvalidOperation,
// leaving the element unchanged, when local is not a valid NCName.
func (n *Element) SetLocalName(local string) error {
	if !xmlchar.IsValidNCName(local) {
		return fmt.Errorf("%w: invalid element local name %q", ErrInvalidOperation, local)
	}
	n.name = local
	n.invalidateQName()
	return nil
}

// SetName changes the element's namespace and local name in place.
//
// A non-empty nsuri must be declared on the element or an ancestor, by a
// declaration that no closer declaration of the same prefix shadows. The
// element's current URI then keeps the current prefix. Any other URI takes the
// prefix of the nearest such declaration that no attribute of the element binds
// to another URI. That declaration may be the default namespace, which leaves
// the name unprefixed. SetName never adds a declaration for a non-empty nsuri.
//
// An empty nsuri puts the element in no namespace. SetName never adds xmlns="",
// so it returns an error when a default namespace would apply to the unprefixed
// name: one declared on the element or an ancestor, or used by an ancestor's own
// name.
//
// It returns a %w-wrapped ErrInvalidOperation, leaving the element unchanged,
// when local is not a valid NCName, when nsuri has no usable declaration, or when
// nsuri is empty and a default namespace would apply to the element.
func (n *Element) SetName(nsuri, local string) error {
	if !xmlchar.IsValidNCName(local) {
		return fmt.Errorf("%w: invalid element local name %q", ErrInvalidOperation, local)
	}
	if nsuri == "" {
		if uri := n.inScopeDefaultURI(); uri != "" {
			return fmt.Errorf("%w: default namespace %q would apply to element %q in no namespace", ErrInvalidOperation, uri, local)
		}
		n.SetNamespace(nil)
		return n.SetLocalName(local)
	}

	// The xml namespace is bound without a declaration.
	keepsXML := nsuri == n.URI() && nsuri == lexicon.NamespaceXML
	if !keepsXML {
		ns := n.declarationForURI(nsuri)
		if ns == nil {
			return fmt.Errorf("%w: namespace %q has no usable declaration in scope", ErrInvalidOperation, nsuri)
		}
		if nsuri != n.URI() {
			n.SetNamespace(ns)
		}
	}
	return n.SetLocalName(local)
}

// declarationForURI returns the nearest unshadowed declaration of uri, on n or
// an ancestor, whose prefix n's attributes do not bind to another URI.
func (n *Element) declarationForURI(uri string) *Namespace {
	seen := make(map[string]struct{})
	for cur := Node(n); cur != nil; cur = cur.Parent() {
		e, ok := cur.(*Element)
		if !ok {
			continue
		}
		for _, ns := range e.nsDefs {
			if ns == nil {
				continue
			}
			prefix := ns.Prefix()
			if _, shadowed := seen[prefix]; shadowed {
				continue
			}
			seen[prefix] = struct{}{}
			if ns.URI() != uri {
				continue
			}
			if prefix != "" && n.attributeConflictsPrefix(prefix, uri) {
				continue
			}
			return ns
		}
	}
	return nil
}

// inScopeDefaultURI returns the default namespace that would apply to an
// unprefixed name on n in the serialized form if the name itself bound none: the
// one n declares, else the one an ancestor declares or uses for its own name (the
// writer declares the latter).
func (n *Element) inScopeDefaultURI() string {
	for cur := Node(n); cur != nil; cur = cur.Parent() {
		e, ok := cur.(*Element)
		if !ok {
			continue
		}
		if e != n && e.ns != nil && e.ns.Prefix() == "" && e.ns.URI() != "" {
			return e.ns.URI()
		}
		for _, ns := range e.nsDefs {
			if ns != nil && ns.Prefix() == "" {
				return ns.URI()
			}
		}
	}
	return ""
}

// AddChild adds a new child node to the end of the children nodes (libxml2: xmlAddChild).
func (n *Element) AddChild(cur Node) error {
	return addChild(n, cur)
}

// AppendText appends text content to this node (libxml2: xmlNodeAddContent).
func (n *Element) AppendText(b []byte) error {
	return appendText(n, b)
}

// AddSibling adds a new sibling to the end of the sibling nodes (libxml2: xmlAddSibling).
func (n *Element) AddSibling(cur Node) error {
	return addSibling(n, cur)
}

// Replace swaps this element out of its parent, inserting nodes in its place
// (libxml2: xmlReplaceNode). It returns an error if any operand is nil.
func (n *Element) Replace(nodes ...Node) error {
	return replaceNode(n, nodes...)
}

// SetTreeDoc sets the owning document of this element and of every node in its
// subtree (libxml2: xmlSetTreeDoc).
func (n *Element) SetTreeDoc(doc *Document) {
	setTreeDoc(n, doc)
}

// SetAttribute creates or replaces the attribute named name, storing value
// verbatim as a literal text child WITHOUT parsing it for entity references
// (so "A&B" is stored as the four characters A&B, and "&amp;" as the five
// characters &amp;). This mirrors libxml2 xmlSetProp. An existing attribute
// with the same QName is replaced in place. An empty value creates a text
// child with empty content, distinguishing it from a boolean attribute (see
// SetBooleanAttribute) which has no children. The name must not contain a
// colon; use SetAttributeNS for namespaced attributes. To parse entity
// references in value into the attribute's child list, use SetParsedAttribute.
func (n *Element) SetAttribute(name, value string) error {
	if strings.ContainsRune(name, ':') {
		return fmt.Errorf("attribute name %q contains a colon: use SetAttributeNS with a local name and Namespace parameter", name)
	}
	attr := newAttribute(name, nil)
	attr.doc = n.doc
	t := newText([]byte(value))
	t.doc = n.doc
	setFirstChild(attr, t)
	setLastChild(attr, t)
	t.parent = attr
	n.addProperty(attr)
	return nil
}

// SetParsedAttribute creates or replaces the attribute named name, parsing
// value for entity references into the attribute's child node list (so
// "&amp;" resolves to a single '&', and a malformed reference such as "A&B"
// is an error). This mirrors libxml2 xmlNewDocProp. Prefer SetAttribute,
// which stores value verbatim; this variant is for callers that genuinely
// need raw XML entity syntax in value expanded (e.g. a parser building the
// DOM from unresolved attribute text). An existing attribute with the same
// QName is replaced in place. The name must not contain a colon; use
// SetParsedAttributeNS for namespaced attributes.
func (n *Element) SetParsedAttribute(name, value string) error {
	attr, err := n.doc.CreateAttribute(name, value, nil)
	if err != nil {
		return err
	}

	n.addProperty(attr)
	return nil
}

// SetBooleanAttribute creates a boolean attribute (name only, no value).
// The attribute has no children, distinguishing it from an attribute with
// an empty string value.
func (n *Element) SetBooleanAttribute(name string) error {
	if strings.ContainsRune(name, ':') {
		return fmt.Errorf("attribute name %q contains a colon", name)
	}
	attr := newAttribute(name, nil)
	attr.doc = n.doc
	n.addProperty(attr)
	return nil
}

// attrMatches reports whether existing and the attribute identified by
// (qname, nsURI, localName) are the same attribute for the purposes of
// duplicate detection. Two attributes collide when EITHER their expanded
// name (namespace URI + local name) matches OR their serialized QName
// matches. The expanded-name test catches duplicates declared through
// different namespace prefixes that resolve to the same URI (e.g. p:a and
// q:a both bound to {urn:x}a); the QName test catches duplicates among
// no-namespace attributes and any other identical serialization.
//
// This is the single attribute-identity check used by addProperty, which
// backs every attribute-creation entry point (SetAttribute, SetAttributeNS,
// SetParsedAttribute, and SetParsedAttributeNS). A matching attribute is
// replaced in place; a new one is appended.
func attrMatches(existing *Attribute, qname, nsURI, localName string) bool {
	if existing.URI() == nsURI && existing.LocalName() == localName {
		return true
	}
	return existing.Name() == qname
}

// addProperty inserts or replaces an attribute in the element's property list.
func (n *Element) addProperty(attr *Attribute) {
	p := n.properties
	if p == nil {
		n.properties = attr
		attr.parent = n
		return
	}

	qname := attr.Name()
	nsURI := attr.URI()
	localName := attr.LocalName()

	var last *Attribute
	for ; p != nil; p = p.NextAttribute() {
		if attrMatches(p, qname, nsURI, localName) {
			// Replace existing attribute in-place: splice new attr
			// into the same position in the linked list.
			pdn := p.baseDocNode()
			attr.prev = pdn.prev
			attr.next = pdn.next
			attr.parent = n
			if prev := pdn.prev; prev != nil {
				prev.baseDocNode().next = attr
			}
			if next := pdn.next; next != nil {
				next.baseDocNode().prev = attr
			}
			if n.properties == p {
				n.properties = attr
			}
			// Detach old attribute
			pdn.parent = nil
			pdn.prev = nil
			pdn.next = nil
			return
		}

		last = p
	}

	last.next = attr
	attr.prev = last
	attr.parent = n
}

// SetAttributeNS creates or replaces the attribute with the given local name
// and namespace, storing value verbatim as a literal text child WITHOUT
// parsing it for entity references. This is the namespaced analogue of
// SetAttribute and mirrors libxml2 xmlSetProp. An existing attribute with the
// same expanded name (namespace URI + local name) or serialized QName is
// replaced in place. The local name must not contain a colon. To parse entity
// references in value into the attribute's child list, use
// SetParsedAttributeNS.
func (n *Element) SetAttributeNS(localname, value string, ns *Namespace) error {
	if strings.ContainsRune(localname, ':') {
		return fmt.Errorf("attribute local name %q contains a colon", localname)
	}
	attr := newAttribute(localname, ns)
	attr.doc = n.doc
	t := newText([]byte(value))
	t.doc = n.doc
	setFirstChild(attr, t)
	setLastChild(attr, t)
	t.parent = attr
	n.addProperty(attr)
	return nil
}

// SetParsedAttributeNS creates or replaces the attribute with the given local
// name and namespace, parsing value for entity references into the attribute's
// child node list. This is the namespaced analogue of SetParsedAttribute and
// mirrors libxml2 xmlNewDocProp. Prefer SetAttributeNS, which stores value
// verbatim; this variant is for callers that genuinely need raw XML entity
// syntax in value expanded. An existing attribute with the same expanded name
// (namespace URI + local name) or serialized QName is replaced in place. The
// local name must not contain a colon.
func (n *Element) SetParsedAttributeNS(localname, value string, ns *Namespace) error {
	attr, err := n.doc.CreateAttribute(localname, value, ns)
	if err != nil {
		return err
	}

	n.addProperty(attr)
	return nil
}

// AttributePredicate reports whether an attribute matches a lookup.
// Implementations are used by FindAttribute to support alternate
// matching semantics without exposing the property list layout.
type AttributePredicate interface {
	Match(*Attribute) bool
}

// QNamePredicate matches an attribute by QName as returned by Attribute.Name.
type QNamePredicate string

func (p QNamePredicate) Match(a *Attribute) bool {
	return a.Name() == string(p)
}

// LocalNamePredicate matches an attribute by local name only.
// If multiple attributes share the same local name, FindAttribute returns
// the first match in property order.
type LocalNamePredicate string

func (p LocalNamePredicate) Match(a *Attribute) bool {
	return a.LocalName() == string(p)
}

// NSPredicate matches an attribute by local name + namespace URI.
type NSPredicate struct {
	Local        string
	NamespaceURI string
}

func (p NSPredicate) Match(a *Attribute) bool {
	return a.LocalName() == p.Local && a.URI() == p.NamespaceURI
}

// FindAttribute returns the first attribute that matches ap in property order.
// A nil predicate matches nothing and returns nil, false.
func (n *Element) FindAttribute(ap AttributePredicate) (*Attribute, bool) {
	if ap == nil {
		return nil, false
	}
	for p := n.properties; p != nil; p = p.NextAttribute() {
		if ap.Match(p) {
			return p, true
		}
	}
	return nil, false
}

// findAttributeNS returns the first attribute whose local name and namespace URI
// match, in property order. It applies the same test as NSPredicate.Match
// without boxing a predicate into the AttributePredicate interface, so a lookup
// allocates nothing.
func (n *Element) findAttributeNS(localName, nsURI string) (*Attribute, bool) {
	for p := n.properties; p != nil; p = p.NextAttribute() {
		if p.LocalName() == localName && p.URI() == nsURI {
			return p, true
		}
	}
	return nil, false
}

// GetAttribute returns the value of the attribute with the given QName,
// or empty string and false if not found.
func (n *Element) GetAttribute(name string) (string, bool) {
	attr, ok := n.FindAttribute(QNamePredicate(name))
	if !ok {
		return "", false
	}
	return attr.Value(), true
}

// HasAttribute reports whether the element has an attribute with the given name.
func (n *Element) HasAttribute(name string) bool {
	_, ok := n.FindAttribute(QNamePredicate(name))
	return ok
}

// GetAttributeNS returns the value of the attribute with the given
// local name and namespace URI, or empty string and false if not found.
func (n *Element) GetAttributeNS(localName, nsURI string) (string, bool) {
	attr, ok := n.findAttributeNS(localName, nsURI)
	if !ok {
		return "", false
	}
	return attr.Value(), true
}

// GetAttributeNodeNS returns the Attribute node with the given local name and
// namespace URI, or nil if not found. This is the equivalent of libxml2's
// xmlHasNsProp, returning the node itself for further inspection (e.g.,
// checking atype or whether it is a default attribute).
func (n *Element) GetAttributeNodeNS(localName, nsURI string) *Attribute {
	attr, ok := n.findAttributeNS(localName, nsURI)
	if !ok {
		return nil
	}
	return attr
}

// RemoveAttribute removes the attribute with the given QName from the element.
// Returns true if an attribute was removed.
func (n *Element) RemoveAttribute(name string) bool {
	attr, ok := n.FindAttribute(QNamePredicate(name))
	if !ok {
		return false
	}
	n.spliceOutAttribute(attr)
	return true
}

// RemoveAttributeNS removes the attribute with the given local name and
// namespace URI. Returns true if an attribute was removed.
func (n *Element) RemoveAttributeNS(localName, nsURI string) bool {
	attr, ok := n.findAttributeNS(localName, nsURI)
	if !ok {
		return false
	}
	n.spliceOutAttribute(attr)
	return true
}

// hasAttributeInProperties reports whether p is reachable from this element's
// properties linked list by identity. An *Attribute whose parent is an *Element
// is not guaranteed to live in that element's properties chain: a generic
// Replace(attr) that swaps a child node for an attribute places the attribute in
// the normal child list instead (elem.AddChild(attr) always routes into the
// properties list, so it never produces such a case). Property-list splicing must
// only be used when the attribute is genuinely a property; otherwise
// firstChild/lastChild would be left stale.
func (n *Element) hasAttributeInProperties(p *Attribute) bool {
	for attr := n.properties; attr != nil; attr = attr.NextAttribute() {
		if attr == p {
			return true
		}
	}
	return false
}

// spliceOutAttribute removes an attribute from the element's property linked list.
func (n *Element) spliceOutAttribute(p *Attribute) {
	pdn := p.baseDocNode()
	if prev := pdn.prev; prev != nil {
		prev.baseDocNode().next = pdn.next
	}
	if next := pdn.next; next != nil {
		next.baseDocNode().prev = pdn.prev
	}
	if n.properties == p {
		n.properties = p.NextAttribute()
	}
	pdn.parent = nil
	pdn.prev = nil
	pdn.next = nil
}

// Attributes returns a newly allocated slice of the element's attributes in
// property order. The returned slice is a snapshot: appending to or reordering
// it does not affect the element, though the *Attribute elements still point at
// the live attribute nodes. Use ForEachAttribute to avoid the slice allocation.
func (n *Element) Attributes() []*Attribute {
	attrs := []*Attribute{}
	for attr := n.properties; attr != nil; attr = attr.NextAttribute() {
		attrs = append(attrs, attr)
	}

	return attrs
}

// ForEachAttribute calls fn for each attribute on the element.
// If fn returns false, iteration stops early.
// This avoids the slice allocation of Attributes().
//
// attr_test.go covers both full iteration and the early-stop path; the
// nine production call sites all return true, so attr_test.go is the
// early-stop path's only exercise.
//
// The loop walks the properties chain via NextAttribute() and asserts
// nothing: the chain is attribute-only by construction (field typed
// *Attribute, only *Attribute nodes are ever linked in).
func (n *Element) ForEachAttribute(fn func(*Attribute) bool) {
	for attr := n.properties; attr != nil; attr = attr.NextAttribute() {
		if !fn(attr) {
			return
		}
	}
}
