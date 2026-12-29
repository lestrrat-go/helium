package xslt3

import (
	"context"

	"github.com/lestrrat-go/helium"
	"github.com/lestrrat-go/helium/enum"
	"github.com/lestrrat-go/helium/internal/lexicon"
	ixpath "github.com/lestrrat-go/helium/internal/xpath"
	"github.com/lestrrat-go/helium/xpath3"
)

// applyBuiltinRules applies the built-in template rules per XSLT spec.
func (ec *execContext) applyBuiltinRules(ctx context.Context, node helium.Node, mode string, paramValues ...map[string]xpath3.Sequence) error {
	// Check for xsl:mode on-no-match behavior
	onNoMatch := onNoMatchTextOnlyCopy // XSLT 3.0 default
	modeDefs := ec.effectiveModeDefs()
	if md := modeDefs[mode]; md != nil {
		if md.OnNoMatch != "" {
			onNoMatch = md.OnNoMatch
		}
	} else if mode == "" {
		if md := modeDefs[modeDefault]; md != nil {
			if md.OnNoMatch != "" {
				onNoMatch = md.OnNoMatch
			}
		}
	}
	// Built-in template rules apply templates in the same mode. When the
	// current mode is "" (the unnamed mode), use "#unnamed" so that recursive
	// applyTemplates calls don't re-resolve "" to the stylesheet's default-mode.
	builtinMode := mode
	if builtinMode == "" {
		builtinMode = modeUnnamed
	}
	return ec.applyOnNoMatch(ctx, node, builtinMode, onNoMatch, paramValues...)
}

func (ec *execContext) applyOnNoMatch(ctx context.Context, node helium.Node, mode, behavior string, paramValues ...map[string]xpath3.Sequence) error {
	switch behavior {
	case onNoMatchShallowCopy:
		return ec.onNoMatchShallowCopy(ctx, node, mode, paramValues...)
	case onNoMatchDeepCopy:
		return ec.onNoMatchDeepCopy(node)
	case onNoMatchShallowSkip:
		switch node.Type() {
		case helium.ElementNode:
			// XSLT 3.0: shallow-skip for elements applies templates to
			// attributes and children (but does not copy the element).
			srcElem, _ := helium.AsNode[*helium.Element](node)
			for _, attr := range srcElem.Attributes() {
				if err := ec.applyTemplates(ctx, attr, mode, paramValues...); err != nil {
					return err
				}
			}
			return ec.applyTemplatesToChildren(ctx, node, mode, paramValues...)
		case helium.DocumentNode:
			return ec.applyTemplatesToChildren(ctx, node, mode, paramValues...)
		}
		return nil
	case onNoMatchDeepSkip:
		// Per XSLT 3.0 spec (bug #30219): the built-in template rule for
		// document nodes always processes children, even with deep-skip.
		if node.Type() == helium.DocumentNode {
			return ec.applyTemplatesToChildren(ctx, node, mode, paramValues...)
		}
		return nil
	case onNoMatchFail:
		// Per XSLT 3.0 spec (bug #30219): the built-in template rule for
		// document nodes always processes children, even with on-no-match=fail.
		if node.Type() == helium.DocumentNode {
			return ec.applyTemplatesToChildren(ctx, node, mode, paramValues...)
		}
		return dynamicError(lexicon.ErrXTDE0555, "no matching template in mode %q (on-no-match=fail)", mode)
	default: // "text-only-copy"
		return ec.onNoMatchTextOnlyCopy(ctx, node, mode, paramValues...)
	}
}

func (ec *execContext) onNoMatchTextOnlyCopy(ctx context.Context, node helium.Node, mode string, paramValues ...map[string]xpath3.Sequence) error {
	switch node.Type() {
	case helium.DocumentNode, helium.ElementNode:
		return ec.applyTemplatesToChildren(ctx, node, mode, paramValues...)
	case helium.TextNode, helium.CDATASectionNode:
		if ec.shouldStripWhitespace(node) {
			return nil
		}
		text := ec.resultDoc.CreateText(node.Content())
		return ec.addNode(text)
	case helium.AttributeNode:
		attr, ok := node.(*helium.Attribute)
		if !ok {
			return nil
		}
		text := ec.resultDoc.CreateText([]byte(attr.Value()))
		return ec.addNode(text)
	default:
		return nil
	}
}

func (ec *execContext) onNoMatchShallowCopy(ctx context.Context, node helium.Node, mode string, paramValues ...map[string]xpath3.Sequence) error {
	switch node.Type() {
	case helium.DocumentNode:
		// The built-in template for document nodes in shallow-copy mode
		// creates a new document node and applies templates to the children.
		// When in sequence mode (e.g., inside a function returning
		// document-node()), wrap the result in a document node so the
		// return type matches. Otherwise, emit children directly.
		out := ec.currentOutput()
		if out.sequenceMode || (out.captureItems && out.current != nil && out.current.Type() != helium.DocumentNode) {
			tmpDoc := helium.NewDefaultDocument()
			// Preserve source document URL for fn:base-uri on the copy.
			if srcDoc, ok := node.(*helium.Document); ok {
				tmpDoc.SetURL(srcDoc.URL())
			}
			frame := &outputFrame{doc: tmpDoc, current: tmpDoc}
			ec.outputStack = append(ec.outputStack, frame)
			err := ec.applyTemplatesToChildren(ctx, node, mode, paramValues...)
			ec.outputStack = ec.outputStack[:len(ec.outputStack)-1]
			if err != nil {
				return err
			}
			// Always capture the document (even empty) so fn:base-uri works.
			out.pendingItems = append(out.pendingItems, xpath3.NodeItem{Node: tmpDoc})
			out.noteOutput()
			return nil
		}
		return ec.applyTemplatesToChildren(ctx, node, mode, paramValues...)
	case helium.ElementNode:
		srcElem, _ := helium.AsNode[*helium.Element](node)
		newElem, err := ec.resultDoc.CreateElement(srcElem.LocalName())
		if err != nil {
			return err
		}
		for _, ns := range srcElem.Namespaces() {
			_ = newElem.DeclareNamespace(ns.Prefix(), ns.URI())
		}
		if srcElem.URI() != "" {
			// SetNamespace reproduces the source even when one of its own
			// declarations binds the same prefix to another URI.
			if ns, err := ec.resultDoc.CreateNamespace(srcElem.Prefix(), srcElem.URI()); err == nil {
				newElem.SetNamespace(ns)
			}
		}
		if err := ec.addNode(newElem); err != nil {
			return err
		}
		if newElem.Parent() == nil {
			if srcBase := helium.NodeGetBase(srcElem.OwnerDocument(), srcElem); srcBase != "" {
				helium.SetNodeBaseURI(newElem, srcBase)
			}
		}
		out := ec.currentOutput()
		savedCurrent := out.current
		savedSeqMode := out.sequenceMode
		savedCapture := out.captureItems
		out.current = newElem
		// Temporarily disable sequenceMode and captureItems so that
		// children are added to this element normally (not captured as
		// separate items in the sequence). This mirrors execElement.
		out.sequenceMode = false
		out.captureItems = false
		defer func() {
			out.current = savedCurrent
			out.sequenceMode = savedSeqMode
			out.captureItems = savedCapture
		}()
		// Apply templates to attributes first (so user templates can
		// intercept attribute nodes, e.g. match="w/@id"), then children.
		for _, attr := range srcElem.Attributes() {
			if err := ec.applyTemplates(ctx, attr, mode, paramValues...); err != nil {
				return err
			}
		}
		return ec.applyTemplatesToChildren(ctx, srcElem, mode, paramValues...)
	case helium.TextNode, helium.CDATASectionNode:
		text := ec.resultDoc.CreateText(node.Content())
		return ec.addNode(text)
	case helium.CommentNode:
		comment := ec.resultDoc.CreateComment(node.Content())
		return ec.addNode(comment)
	case helium.ProcessingInstructionNode:
		pi := ec.resultDoc.CreatePI(node.Name(), string(node.Content()))
		return ec.addNode(pi)
	case helium.AttributeNode:
		attr, _ := helium.AsNode[*helium.Attribute](node)
		out := ec.currentOutput()
		if outElem, ok := helium.AsNode[*helium.Element](out.current); ok {
			copyAttributeToElement(outElem, attr)
			out.noteOutput()
		}
		return nil
	default:
		return nil
	}
}

func (ec *execContext) onNoMatchDeepCopy(node helium.Node) error {
	// Deep copy: copy the entire subtree to the output without template matching.
	switch node.Type() {
	case helium.DocumentNode:
		out := ec.currentOutput()
		if out.sequenceMode || (out.captureItems && out.current != nil && out.current.Type() != helium.DocumentNode) {
			srcDoc, _ := node.(*helium.Document)
			copied, err := helium.CopyNode(node, ec.resultDoc)
			if err != nil {
				return err
			}
			if srcDoc != nil {
				if copiedDoc, ok := copied.(*helium.Document); ok {
					copiedDoc.SetURL(srcDoc.URL())
				}
			}
			out.pendingItems = append(out.pendingItems, xpath3.NodeItem{Node: copied})
			out.noteOutput()
			return nil
		}
		for child := range helium.Children(node) {
			if err := ec.onNoMatchDeepCopy(child); err != nil {
				return err
			}
		}
		return nil
	case helium.ElementNode, helium.TextNode, helium.CDATASectionNode,
		helium.CommentNode, helium.ProcessingInstructionNode:
		out := ec.currentOutput()
		pendingBefore := len(out.pendingItems)
		copied, err := helium.CopyNode(node, ec.resultDoc)
		if err != nil {
			return err
		}
		if err := ec.addNode(copied); err != nil {
			return err
		}
		if node.Type() == helium.ElementNode && copied.Parent() == nil {
			srcElem, _ := helium.AsNode[*helium.Element](node)
			if srcBase := helium.NodeGetBase(srcElem.OwnerDocument(), srcElem); srcBase != "" {
				helium.SetNodeBaseURI(copied, srcBase)
			}
		}
		// XSLT 3.0 §16.1.1: on-no-match="deep-copy" preserves type annotations.
		// Transfer the source subtree's annotations to the copy and surface them
		// on the captured NodeItem so instance-of checks on the result succeed.
		ec.deepTransferAnnotations(node, copied)
		ec.propagateValidationAnnotationsToPending(out, pendingBefore)
		return nil
	case helium.AttributeNode:
		attr, ok := node.(*helium.Attribute)
		if !ok {
			return nil
		}
		out := ec.currentOutput()
		// In sequence mode (e.g. an xsl:variable with as="attribute()"), capture
		// the copied attribute as a standalone item, attaching it to
		// no capturing element, mirroring xsl:copy-of. Preserve the source
		// attribute's type annotation per XSLT 3.0 §16.1.1.
		if out.sequenceMode {
			var attrNS *helium.Namespace
			if attr.URI() != "" {
				if ns, nsErr := out.doc.CreateNamespace(attr.Prefix(), attr.URI()); nsErr == nil {
					attrNS = ns
				}
			}
			copiedAttr, err := newStandaloneAttribute(out.doc, attr.LocalName(), attr.Value(), attrNS)
			if err != nil {
				return err
			}
			if ann, found := ec.typeAnnotations[attr]; found {
				ec.annotateNode(copiedAttr, ann)
			}
			out.pendingItems = append(out.pendingItems, xpath3.NodeItem{Node: copiedAttr, TypeAnnotation: ec.typeAnnotations[attr]})
			out.noteOutput()
			return nil
		}
		if outElem, ok := out.current.(*helium.Element); ok {
			copyAttributeToElement(outElem, attr)
			out.noteOutput()
			return nil
		}
		return nil
	default:
		return nil
	}
}

// textStripParent returns the element whose strip/preserve verdict applies to
// node, and whether node is even a candidate: a text/CDATA node with an element
// parent. It looks only at the tree shape, never at the text itself.
func textStripParent(node helium.Node) (*helium.Element, bool) {
	if normalizeNode(node) == nil {
		return nil, false
	}
	// Only strip text/CDATA nodes, not elements or other node types
	if node.Type() != helium.TextNode && node.Type() != helium.CDATASectionNode {
		return nil, false
	}
	parent := node.Parent()
	if parent == nil || parent.Type() != helium.ElementNode {
		return nil, false
	}
	return helium.AsNode[*helium.Element](parent)
}

// isWhitespaceOnlyText reports whether node's content consists only of XML
// whitespace (space, tab, CR, LF). Reading the content copies it, so callers
// run this after their cheaper checks.
func isWhitespaceOnlyText(node helium.Node) bool {
	for _, b := range node.Content() {
		if b != ' ' && b != '\t' && b != '\n' && b != '\r' {
			return false
		}
	}
	return true
}

// whitespaceStripParent returns the parent element to evaluate strip/preserve
// verdicts against for node, and whether node is even a candidate: a
// whitespace-only text/CDATA node with an element parent. It is the preamble
// of the strip pre-pass (stripWhitespaceFromNodeInto).
func whitespaceStripParent(node helium.Node) (*helium.Element, bool) {
	elem, ok := textStripParent(node)
	if !ok || !isWhitespaceOnlyText(node) {
		return nil, false
	}
	return elem, true
}

// stripVerdict reports whether elem's whitespace-only text-node children would
// be stripped, per the schema classifier, xsl:strip-space/preserve-space rules,
// and DTD element-only content — everything shouldStripWhitespace decides
// EXCEPT the xml:space ancestor override, which the caller applies afterward.
func (ec *execContext) stripVerdict(elem *helium.Element) bool {
	// A schema type annotation overrides xsl:strip-space / xsl:preserve-space per
	// XSLT 3.0 §4.4.2: element-only content strips regardless of preserve-space;
	// simple/mixed content (or an assertion-bearing ancestor) preserves regardless
	// of strip-space. Only source trees validated by this transform carry
	// annotations, so unvalidated fn:doc() trees fall straight through.
	if ec.typeAnnotations != nil {
		switch newSchemaWSClassifier(ec.typeAnnotations, ec.schemaRegistry).mode(elem) {
		case schemaWSStrip:
			return true
		case schemaWSPreserve:
			return false
		}
	}
	if ec.isElementStripped(elem) {
		return true
	}
	// Per XDM 3.1 Section 6.7.1: if the element is validated as having
	// element-only content (from a DTD), whitespace-only text node children
	// are stripped. This ensures documents parsed with DTD element content
	// models behave correctly even without xsl:strip-space.
	return hasElementOnlyContent(elem)
}

// shouldStripWhitespace returns true if a text node is whitespace-only
// and its parent element matches a strip-space pattern or has element-only
// content per its DTD declaration (XDM 3.1 Section 6.7.1).
//
// inheritedXMLSpace's ancestor walk runs LAST, after stripVerdict, rather than
// first: xml:space="preserve" can only ever convert a strip verdict into a
// preserve, never the reverse, so it cannot change stripVerdict's answer for
// any node. Deferring it means the common case — no xsl:strip-space, no DTD
// element-only content, no schema annotations, where stripVerdict is false —
// never walks the ancestor chain at all.
//
// Without schema type annotations, stripVerdict is a strip-rule scan plus a DTD
// lookup, which is cheaper than reading the text (a copy), so it runs before
// the whitespace check and the common no-strip case never reads the text. With
// annotations, stripVerdict walks the ancestors, so the text check runs first.
func (ec *execContext) shouldStripWhitespace(node helium.Node) bool {
	elem, ok := textStripParent(node)
	if !ok {
		return false
	}
	if ec.typeAnnotations == nil {
		if !ec.stripVerdict(elem) || !isWhitespaceOnlyText(node) {
			return false
		}
	} else if !isWhitespaceOnlyText(node) || !ec.stripVerdict(elem) {
		return false
	}
	return !ec.xmlSpacePreserve(elem)
}

// xmlSpacePreserve is inheritedXMLSpace(elem) == lexicon.SpacePreserve, memoized
// per transform in ec.xmlSpacePreserveMemo (see the field comment on
// execContext for the invariant that makes this safe). It targets the
// retained-whitespace case: xsl:strip-space matches an element, but an
// xml:space="preserve" ancestor keeps its whitespace, so every whitespace-only
// text node under that ancestor is re-checked as applyTemplates visits it —
// without the memo, each check re-walks the full ancestor chain.
//
// The walk stops at the first memoized ancestor or the first element with its
// own xml:space attribute, then backfills every element it passed with that
// same verdict (correct because xml:space is inherited unchanged down to the
// first override, so all of them share it).
func (ec *execContext) xmlSpacePreserve(elem *helium.Element) bool {
	if v, ok := ec.xmlSpacePreserveMemo[elem]; ok {
		return v
	}
	var chain []*helium.Element
	preserve := false
	for n := helium.Node(elem); n != nil; n = n.Parent() {
		e, ok := n.(*helium.Element)
		if !ok {
			continue
		}
		if v, ok := ec.xmlSpacePreserveMemo[e]; ok {
			preserve = v
			break
		}
		if v, ok := e.GetAttribute("xml:space"); ok {
			preserve = v == lexicon.SpacePreserve
			chain = append(chain, e)
			break
		}
		chain = append(chain, e)
	}
	if ec.xmlSpacePreserveMemo == nil {
		ec.xmlSpacePreserveMemo = make(map[*helium.Element]bool, len(chain))
	}
	for _, e := range chain {
		ec.xmlSpacePreserveMemo[e] = preserve
	}
	return preserve
}

// inheritedXMLSpace walks up the ancestor chain, starting at node itself, to
// find the nearest xml:space attribute and returns its value ("preserve" or
// "default"). Returns "" if no xml:space is declared on node or any ancestor.
// node need not be an *helium.Element (e.g. the strip pre-pass seeds from a
// *helium.Document root); non-element nodes are simply skipped while walking.
func inheritedXMLSpace(node helium.Node) string {
	for n := node; n != nil; n = n.Parent() {
		e, ok := n.(*helium.Element)
		if !ok {
			continue
		}
		if v, ok := e.GetAttribute("xml:space"); ok {
			return v
		}
	}
	return ""
}

// isElementStripped checks if an element matches strip-space rules.
// preserve-space overrides strip-space for the same element.
// Uses the effective (package-scoped) strip/preserve rules.
func (ec *execContext) isElementStripped(elem *helium.Element) bool {
	stripRules := ec.effectiveStripSpace()
	if len(stripRules) == 0 {
		return false
	}

	// Find the most authoritative matching strip rule, ordered first by import
	// precedence (higher wins) and then by NameTest specificity priority.
	stripPrec, stripPriority, stripped := -1, -1, false
	for _, nt := range stripRules {
		if !matchSpaceNameTest(nt, elem) {
			continue
		}
		if !stripped || rankSpaceRule(nt) > packSpaceRank(stripPrec, stripPriority) {
			stripPrec = nt.ImportPrec
			stripPriority = nameTestPriority(nt)
			stripped = true
		}
	}

	if !stripped {
		return false
	}

	// A matching preserve rule overrides strip when it is at least as
	// authoritative (import precedence, then specificity).
	stripRank := packSpaceRank(stripPrec, stripPriority)
	for _, nt := range ec.effectivePreserveSpace() {
		if matchSpaceNameTest(nt, elem) && rankSpaceRule(nt) >= stripRank {
			return false
		}
	}
	return true
}

// rankSpaceRule combines a rule's import precedence and NameTest specificity
// into a single comparable rank (import precedence dominates).
func rankSpaceRule(nt nameTest) int {
	return packSpaceRank(nt.ImportPrec, nameTestPriority(nt))
}

func packSpaceRank(importPrec, priority int) int {
	return importPrec<<2 | priority
}

// hasElementOnlyContent returns true if the element has element-only content
// per its DTD declaration. This is used to strip whitespace-only text nodes
// in elements with element-only content, per XDM 3.1 Section 6.7.1.
func hasElementOnlyContent(elem *helium.Element) bool {
	doc := elem.OwnerDocument()
	if doc == nil {
		return false
	}
	name := elem.LocalName()
	prefix := elem.Prefix()
	// Check both internal and external DTD subsets
	for _, dtd := range []*helium.DTD{doc.IntSubset(), doc.ExtSubset()} {
		if dtd == nil {
			continue
		}
		if edecl, ok := dtd.LookupElement(name, prefix); ok {
			return edecl.DeclType() == enum.ElementElementType
		}
	}
	return false
}

// matchSpaceNameTest checks if an element matches a strip/preserve-space
// nameTest pattern. The namespace URI of a prefixed or default-namespace name
// is resolved at compile time (nt.URI / nt.HasURI), using the namespace context
// in scope at the declaration, so no runtime binding map is consulted here.
func matchSpaceNameTest(nt nameTest, elem *helium.Element) bool {
	return matchSpaceExpandedName(nt, elem.LocalName(), elem.URI())
}

func matchSpaceExpandedName(nt nameTest, local, uri string) bool {
	if nt.Local == "*" && nt.Prefix == "" && !nt.HasURI {
		return true // "*" matches all
	}
	if nt.Prefix == "*" {
		// "*:NCName" matches elements with given local name in any namespace
		return local == nt.Local
	}
	if nt.Local == "*" {
		// "prefix:*" matches elements in the resolved namespace
		return nt.HasURI && uri == nt.URI
	}
	// Named test: namespace URI was resolved at compile time.
	if nt.HasURI {
		return local == nt.Local && uri == nt.URI
	}
	// "local" with no namespace binding matches the local name in no namespace.
	return local == nt.Local && uri == ""
}

// nameTestPriority returns the priority of a nameTest for conflict resolution.
// Specific names > prefix:* or *:NCName > *
func nameTestPriority(nt nameTest) int {
	if nt.Local == "*" && nt.Prefix == "" && !nt.HasURI {
		return 0 // "*" (matches any element in any namespace)
	}
	if nt.Local == "*" || nt.Prefix == "*" {
		// "prefix:*" / "Q{uri}*" (namespace wildcard) or "*:NCName"
		return 1
	}
	return 2 // specific name
}

// stripWhitespaceFromDoc removes whitespace-only text nodes from a document
// tree according to the stylesheet's xsl:strip-space and xsl:preserve-space rules.
// This is called when loading documents so that XPath evaluation sees the
// correctly stripped tree.
func (ec *execContext) stripWhitespaceFromDoc(doc *helium.Document) {
	ec.stripWhitespaceFromNode(doc)
}

func (ec *execContext) stripWhitespaceFromNode(root helium.Node) {
	ec.stripWhitespaceFromNodeInto(root, nil)
}

// stripStackFrame is one entry of stripWhitespaceFromNodeInto's explicit
// traversal stack: node, plus the xml:space preserve state in effect for
// node's own children.
type stripStackFrame struct {
	node     helium.Node
	preserve bool
}

// stripWhitespaceFromNodeInto is stripWhitespaceFromNode with an optional out
// parameter: when removed is non-nil, every unlinked whitespace-only node is
// recorded in it. The in-place strip of a schema-validated source copy uses this
// so a selected node the strip removes can be dropped from the initial match
// selection.
//
// preserve threads the in-scope xml:space state top-down through the stack,
// mirroring copyAndStrip's childPreserve: it is seeded once from root via
// inheritedXMLSpace (root can be an element subtree with real ancestors of its
// own, not always a document root — see execute_transform.go's in-place strip
// of a schema-validated copy), then recomputed at each pushed element from its
// own xml:space attribute if it declares one, else inherited from its parent
// frame. This replaces a per-whitespace-node ancestor walk with one O(1) check
// per node, and keeps this pre-pass consistent with shouldStripWhitespace
// (both ultimately consult stripVerdict) without calling it directly.
func (ec *execContext) stripWhitespaceFromNodeInto(root helium.Node, removed map[helium.Node]struct{}) {
	// Use an explicit stack to avoid deep recursion on large documents.
	stack := make([]stripStackFrame, 0, 32)
	stack = append(stack, stripStackFrame{node: root, preserve: inheritedXMLSpace(root) == lexicon.SpacePreserve})
	for len(stack) > 0 {
		frame := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		child := frame.node.FirstChild()
		for child != nil {
			next := child.NextSibling()
			if elem, ok := whitespaceStripParent(child); ok && !frame.preserve && ec.stripVerdict(elem) {
				if removed != nil {
					removed[child] = struct{}{}
				}
				helium.UnlinkNode(child.(helium.MutableNode)) //nolint:forcetypeassert
			} else if child.FirstChild() != nil {
				stack = append(stack, stripStackFrame{node: child, preserve: childXMLSpacePreserve(child, frame.preserve)})
			}
			child = next
		}
	}
}

// childXMLSpacePreserve computes the xml:space preserve state to apply to
// node's own children: node's own xml:space attribute if it declares one,
// otherwise the state inherited from its parent frame.
func childXMLSpacePreserve(node helium.Node, inherited bool) bool {
	elem, ok := helium.AsNode[*helium.Element](node)
	if !ok {
		return inherited
	}
	if v, ok := elem.GetAttribute("xml:space"); ok {
		return v == lexicon.SpacePreserve
	}
	return inherited
}

// applyTemplatesToChildren applies templates in mode to the XDM children of
// node, in document order, as the built-in template rules do. A DOCTYPE
// declaration or an entity reference is not an XDM child, so no rule sees it.
func (ec *execContext) applyTemplatesToChildren(ctx context.Context, node helium.Node, mode string, paramValues ...map[string]xpath3.Sequence) error {
	for child := range helium.Children(node) {
		if !ixpath.IsXDMChild(child) {
			continue
		}
		if err := ec.applyTemplates(ctx, child, mode, paramValues...); err != nil {
			return err
		}
	}
	return nil
}

// selectDefaultNodes returns the default node-set for apply-templates
// (child::node()): the XDM children of node. An attribute or namespace node
// has no children, and a DOCTYPE declaration or an entity reference is not an
// XDM child.
func selectDefaultNodes(node helium.Node) []helium.Node {
	node = normalizeNode(node)
	if node == nil {
		return nil
	}
	switch node.Type() {
	case helium.AttributeNode, helium.NamespaceNode:
		return nil
	}
	var nodes []helium.Node
	for child := range helium.Children(node) {
		if ixpath.IsXDMChild(child) {
			nodes = append(nodes, child)
		}
	}
	return nodes
}
