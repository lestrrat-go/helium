# Node Types

## Base Structs

### `docnode` — base for all nodes with tree linkage

```
Fields:
  name       string      # node name (or sentinel: "(document)", "(text)", "(CDATA)", "(comment)")
  etype      ElementType # node type enum
  firstChild Node        # linked list of children
  lastChild  Node
  parent     Node
  next       Node        # sibling links
  prev       Node
  doc        *Document   # owning document
  line       int         # source line number
```

Methods: `FirstChild()`, `LastChild()`, `NextSibling()`, `PrevSibling()`, `Parent()`, `Content()` (aggregates children),
`Type()`, `Name()`, `LocalName()`, `Line()`, `OwnerDocument()`

### `node` — extends docnode with content and namespaces

```
Fields:
  docnode                  # embedded
  content    []byte        # text content (Text, Comment, CDATA, Entity)
  properties *Attribute    # linked list of attributes (Element only)
  ns         *Namespace    # active namespace
  nsDefs     []*Namespace  # all namespace declarations on this element
```

Methods: `DeclareNamespace(prefix, uri)`, `SetActiveNamespace(prefix, uri)`, `Namespace()`, `Namespaces()`, `Prefix()`,
`URI()`, `Name()` (qualifies with prefix: `prefix:localname`)

On an element, `SetActiveNamespace` returns a `%w`-wrapped `ErrInvalidOperation` and changes nothing when the
element's own declaration or one of its attributes binds the prefix to another URI; shadowing an ancestor's
declaration is allowed. `SetNamespace` is a low-level call that returns nothing, performs no
check, and adds no declaration. `Element.SetLocalName(local)` changes
only the local name and rejects a non-NCName with `ErrInvalidOperation`. `Element.SetName(nsuri, local)` changes both. A non-empty URI must
have an unshadowed declaration in scope: the current URI keeps its prefix, another URI takes the nearest declaration.
An empty URI is rejected when a default namespace would apply to the element, since `SetName` never adds `xmlns=""`.

## Namespace Storage (critical)

Element has THREE namespace-related fields:
- **`ns *Namespace`** — active namespace qualifying the element name
- **`nsDefs []*Namespace`** — all `xmlns` declarations on this element
- **`properties *Attribute`** — attributes (some may be xmlns, stored separately in nsDefs)

`Namespace` is NOT a tree node — lightweight struct: `{etype, href, prefix, context}`. No parent/child/sibling links.

`NamespaceNodeWrapper` wraps Namespace for XPath: adds docnode linkage. `Name()` = prefix, `Content()` = URI. Read-only
(AddChild/AddSibling are no-ops).

`Element.Namespaces()` returns a cloned slice, so callers cannot replace or
append entries in the element's `nsDefs`. Namespace lookup does not clone that
slice: `LookupNSByPrefix`/`LookupNSByHref` scan the raw declarations in-package,
and sibling packages use the read-only lookup and indexed-declaration hooks
through `internal/nslookup` and `internal/domutil`. The indexed accessor reads
one declaration without cloning the complete slice, so capped consumers can
stop early. Both lookup forms preserve nearest-ancestor shadowing and empty-URI
undeclarations. The bare internal lookup does not synthesize the implicit `xml`
binding; the public `LookupNSByPrefix`/`LookupNSByHref` APIs do.

## Attribute Storage

Attributes are a **linked list via next/prev** on the Element, NOT children:
- `Element.properties` → first Attribute
- `Attribute.NextAttribute()` → next in list
- Attribute VALUE stored as children Text/EntityRef nodes of the Attribute itself
- `(*Attribute).Value()` (pointer receiver) returns the value with every entity reference expanded, the string
  libxml2's `xmlGetProp`/`xmlNodeGetContent` return. A lone `*Text` child (first child a `*Text` with a nil
  `next`) is `string(rawContent)`, one allocation; no children → `""`. Any other shape, such as the
  Text/EntityRef list a `SubstituteEntities(false)` parse builds, goes through the shared content walk
  `appendChildContent` (see "Content() Default"), which leaves comments/PIs out. So `Value()` is the same string
  under `SubstituteEntities(false)` and `(true)`: `1&e;2` with `e`="x" → `"1x2"`, and a nested `&g;` with
  `g`="a&f;b" → the fully expanded text. Whitespace is the exception: attribute-value normalization turns a
  tab in an entity value into a space only when the parser substitutes the reference, so under
  `SubstituteEntities(false)` `Value()` keeps the tab, as libxml2 does, and C14N writes it as `&#x9;`.
  `Content()` on an attribute runs the same walk and returns the same text, including for an attribute given a
  Comment/PI child through `AddChild`
- The parser keeps DTD default attributes (`parserCtx.attsDefault`) as `*Attribute` nodes built by
  `CreateAttribute`. Without entity substitution it reports a default's value in lexical form
  (`defaultAttributeValue` → `lexicalAttributeValue`: Text with `&` as `&#38;`, EntityRef as `&name;`), as
  libxml2 does, so a defaulted `d="1&e;2"` keeps its EntityRef child in the tree; the post-DTD
  `validateAttributeDefaultsWFC` walks the same lexical form
- `Attributes(elem)` (`iter.go`) iterates the `properties` chain with no slice; `findAttributeNS` (behind
  `GetAttributeNS`/`GetAttributeNodeNS`/`RemoveAttributeNS` and the deep copy's line lookup) matches by local
  name + URI without boxing an `NSPredicate`

## Node Builders (colon rule)

`Document.CreateElement(name) → (*Element, error)` and `Document.CreateAttribute(name, value, ns) →
(*Attribute, error)` REJECT a colon in `name` (the single name field holds a bare local name; a colon there is
an unbound prefix that would serialize as namespace-ill-formed XML). Supply a namespaced name through the `NS`
siblings instead: `Document.CreateElementNS(localname, ns) → (*Element, error)` rejects a colon in
`localname`, allocates the element via `CreateElement`, then installs `ns` as the active namespace with
`SetNamespace` (so `Name()` renders `prefix:localname` and the cached qname is invalidated; if `ns` is
slab-backed by another document `SetNamespace` marks that source escaped — Cross-Document Slab Safety below);
`Element.SetAttributeNS(localname, value, ns)` is the attribute counterpart. A nil receiver allocates a
standalone (heap, non-slab) element/attribute. Neither builder checks the rest of the XML Name/NCName grammar.
The parser/copy code never passes a colon — it splits a QName into prefix+local and sets the namespace via
`SetActiveNamespace`/`SetNamespace` — so the rejection only guards hand-built trees. The parser's DOM fast path
(`fastStartElement`) therefore allocates its elements from the slab directly instead of calling
`CreateElement`, and builds a reference-free attribute value with `createLiteralAttribute`.

## ElementType Enum (21 values)

```
ElementNode(1) AttributeNode(2) TextNode(3) CDATASectionNode(4) EntityRefNode(5)
EntityNode(6) ProcessingInstructionNode(7) CommentNode(8) DocumentNode(9)
DocumentTypeNode(10) DocumentFragNode(11) NotationNode(12) HTMLDocumentNode(13)
DTDNode(14) ElementDeclNode(15) AttributeDeclNode(16) EntityDeclNode(17)
NamespaceDeclNode(18) XIncludeStartNode(19) XIncludeEndNode(20) NamespaceNode(21)
```

## Node Types Summary

| Type | Struct | Base | Children | Content | Siblings | Special Fields |
|------|--------|------|----------|---------|----------|----------------|
| Document | `Document` | docnode | ✓ | — | ✗ | version, encoding, standalone, url, properties, intSubset, extSubset, ids map |
| Element | `Element` | node | ✓ | via children | ✓ | properties (Attribute linked list), ns, nsDefs, contentHasReference (parser flag: a reference appeared in content; validity-only, invisible to serialization/C14N/XPath/copy) |
| Attribute | `Attribute` | docnode | ✓ (text/entityref for value) | via children | ✓ (linked list) | ns, atype, defaultAttr, syntheticBase (parser-injected external-entity xml:base) |
| Text | `Text` | node | ✗ (merges) | ✓ content | ✓ | Adjacent text nodes auto-merge. fromCharRef (parser flag: some content came from a character reference; OR-merged on text merge; validity-only, invisible to serialization/C14N/XPath/copy) |
| CDATASection | `CDATASection` | node | ✗ | ✓ content | ✓ | — |
| Comment | `Comment` | node | ✗ | ✓ content | ✓ | — |
| PI | `ProcessingInstruction` | docnode | ✗ | data field | ✓ | target, data (Name() returns target). AddChild/AppendText route text into `data`; non-text children rejected |
| EntityRef | `EntityRef` | node | ✓ (if expanded) | ✓ (if resolved) | ✓ | References Entity by name. A parsed reference carries the line it sits on (`TreeBuilder.Reference`), the line a substituting parse gives the expansion's nodes |
| Entity | `Entity` | node | ✓ (parsed) | ✓ content | ✓ | entityType, externalID, systemID, uri, checked, attrWFCFlags, expanding, expandedSize, attrExpandedSize |
| DTD | `DTD` | docnode | ✓ (decls) | — | ✓ | attributes/attrsByElem/elements/entities/pentities/notations maps, attrDecls slice, externalID, systemID |
| ElementDecl | `ElementDecl` | docnode | — | — | ✓ | decltype, content (grammar tree), attributes, prefix |
| AttributeDecl | `AttributeDecl` | docnode | — | — | ✓ | atype, def, defvalue, tree (enumeration), prefix, elem, external (declared in external subset/PE) |
| Notation | `Notation` | docnode | — | — | ✓ | publicID, systemID |
| Namespace | `Namespace` | — | ✗ | ✗ | ✗ | href, prefix, context (lightweight, no tree linkage) |
| NamespaceNodeWrapper | `NamespaceNodeWrapper` | docnode | ✗ | ns.URI() | ✗ | ns pointer (XPath only, read-only) |

## Key Behaviors

### Text Node Consolidation
`Text.AddSibling(Text)` → content merged instead of creating sibling. Prevents whitespace node bloat. Mirrors libxml2
TEXT consolidation.

### PI Content Is A String, Not Children
A `ProcessingInstruction` stores its content in the `data` string field (mirrors libxml2's XML_PI_NODE, whose
content is the node's content string). It has NO element/text children. `AppendText` and an `AddChild` of a
Text/CDATA node append the text to `data`; `AddChild` of any other node type is rejected (so the tree cannot
be corrupted and serialization stays `<?target data?>`). The serializer reads `pi.data` directly.

### DTD Map Keys
- Elements: `name:prefix` (string)
- Attributes: `attrDeclKey{local, prefix, elem}` (struct, scoped to element)
- Entities: `name` (flat)

Attribute declarations are ALSO held in two registration-order sequences: `attrDecls []*AttributeDecl` (every
declaration in the subset) and `attrsByElem map[string][]*AttributeDecl` (the same declarations keyed by
owning element name). Registration order is declaration order — the `<!ATTLIST>` order, or the
`AddAttributeDecl` call order — and it is the order every consumer sees, so DTD validation reports attribute
diagnostics in declaration order instead of a per-run random one: the element-keyed readers
(`AttributesForElement`, `validateElementAttributes`, `checkStandaloneExternalDefaults`, `GetElementByID`)
range `attrsByElem`, and the subset-wide declaration-consistency checks (`validateDTDDeclarations`,
`validateOneIDPerElement`) range `attrDecls`. Neither ranges the `attributes` map, whose Go iteration order is
randomized per run. `AttributesForElement(elem)` returns a `slices.Clone` of the index slice, so the caller
gets a fresh copy and cannot mutate the DTD's own declarations. `registerAttribute` is the single entry point
that keeps `attributes`, `attrDecls`, and `attrsByElem` in sync; `copy_dtd.go`'s deep-copy path writes them
directly since it does not go through `registerAttribute`, and it rebuilds the two sequences from the SOURCE's
`attrDecls`, translating each source declaration through an original->copy correspondence. The child list it
walks carries the serialization order, which relinking a declaration (`AttributeDecl.AddSibling`) changes
without re-registering it, so the two orders are independent.

The QName→(name, prefix) split (`AddElementDecl`/`GetElementDesc`/`AddAttributeDecl`) splits on the FIRST
colon but treats a LEADING colon as part of the local name (mirrors libxml2 `xmlSplitQName3`): `:x` keys as
`(name=":x", prefix="")`, distinct from the unprefixed `x` (`(name="x", prefix="")`), so a leading-colon
element declaration is not a spurious redefinition of the unprefixed one (a leading colon is a legal XML 1.0
Name start character even though it is not a valid QName prefix). The attribute lookup table is keyed by an
`attrDeclKey{local, prefix, elem}` struct. A `local + ":" + prefix + ":" + elem` string would collide distinct
triples: name `"b:a"` on element `"c:d"` (local `a`, prefix `b`, elem `c:d`) and name `"c:a:b"` on element
`"d"` (local `a:b`, prefix `c`, elem `d`) both flatten to `a:b:c:d`; the struct key keeps them distinct,
mirroring the parser's `specialAttrKey`.

The `DTD.Add*` builders (`AddEntity`/`AddNotation`/`AddElementDecl`/`AddAttributeDecl`) build a declaration
from public parameters, register it in the lookup table, AND link it into the DTD child list so it serializes.
`AddAttributeDecl(elem, name, atype, def, defvalue, enumValues)` is the `<!ATTLIST>` counterpart (the writer
emits `defvalue` quoted whenever `def` is a bare default or `#FIXED`, so an empty value is written as `""`); the
low-level table-only `registerAttribute` is unexported. Like its sibling constructors, `AddAttributeDecl`
validates only the enum parameters (`atype` must be a defined `enum.Attr*` value, `def` a defined
`enum.AttrDefault*` kind — both `ErrInvalidArgument` otherwise) and rejects a duplicate
(`ErrDuplicateDeclaration`); it splits `name` into prefix+local on the first colon exactly as `AddElementDecl`
does, and clones `enumValues` before storing (a later caller mutation cannot corrupt the stored decl). It
TRUSTS the caller for well-formed names, default values, and namespace/URI syntax — it does NOT validate them
against the parser's Name/URI grammar, character ranges, or cross-declaration validity constraints (those are
enforced by `ValidateDTD` when the document is validated), matching how
`AddNotation`/`AddEntity`/`AddElementDecl` trust the caller. `AddNotation` enforces exactly one narrow name
rule on top of that trust: it rejects a colon in the notation name (`ErrInvalidArgument`), because a notation
name is an XML NCName and the parser rejects a colon-bearing `<!NOTATION>` name (`parser_dtd_attr.go` "colons
are forbidden from notation names"), so a colon would serialize to un-reparseable output.

`DTD.RemoveElement(name, prefix) → *ElementDecl` deletes the lookup-table entry AND unlinks the `ElementDecl`
node from the DTD child list (via `unlinkNode`), so a removed declaration is no longer serialized; it returns
the removed decl (nil if none). `AddElementDecl` uses it internally to drop an `UndefinedElementType`
placeholder while completing a real declaration.

### ElementContent (content-model tree)
`ElementContent` is the binary content-model tree of an `ElementDecl` (fields all private): leaves are
`ElementContentElement` (named reference, carries name/prefix) or `ElementContentPCDATA`; interior nodes are
`ElementContentSeq` (,) or `ElementContentOr` (|), each requiring BOTH `c1` and `c2`. Every node has an
occurrence indicator (`ElementContentOnce`/`Opt`/`Mult`/`Plus`). The serializer (`writer_dtd.go`) and the
matcher (`valid.go`) dereference `c1`/`c2` for seq/choice nodes, so a structurally-incomplete node (a
seq/choice with nil children) would nil-deref. `AddElementDecl` rejects such a model up front
(`validateElementContentModel`, `valid.go`) before storing it, so no stored model can panic serialization.
Safe public composition: `Document.CreateElementContent(name, etype)` (leaf),
`Document.CreateElementContentSeq(c1, c2, occur)` / `Document.CreateElementContentChoice(c1, c2, occur)`
(validated interior nodes), and `ElementContent.SetOccurrence(occur)`.

### Document ID Lookup
`Document.GetElementByID(id)` — `idsSkip` is authoritative and checked FIRST: when `SkipIDs()` is true it
returns nil immediately, resolving NO ids regardless of the `ids` table or DTD subsets. Otherwise it is O(1)
via `ids map[string]*Element` (populated during parse), falling back to an O(n) tree walk if the map is empty.
The fallback walk consults ID-typed attribute declarations in BOTH the internal and external DTD subsets
(`intSubset`, `extSubset`). `Document.SkipIDs()`/`SetSkipIDs(bool)` read/write the `idsSkip` flag (set from
parser `SkipIDs(true)`); because it is checked before the table, `SetSkipIDs(true)` suppresses resolution even
on a doc with a populated ID table, and `SetSkipIDs(false)` restores it. Carry the flag onto derived docs so
id() semantics match the source. `Document.IDTable()` returns the document's own `ids` map (read-only; nil for
API-built docs without an interned table) so a derived doc can rebuild an equivalent table by translating each
entry's element through an original->copy correspondence. `helium.CopyDoc` does exactly this for a full
document copy: it rebuilds the copy's ID table by translating each source entry through the source->copy
element correspondence recorded during the deep copy (via the `deepCopier` onCopy hook), and carries over the
`idsSkip` flag — so a SkipIDs source yields a copy that resolves NO ids, and a parsed source's ids resolve to
the COPY's own elements (never aliasing the source map). The xsl:strip-space copy (`xslt3` copyAndStrip) does
the same from `src.IDTable()`, preserving the source's interned ID-table identity — the copy resolves ids to
elements corresponding exactly to the source's, and at O(1). Re-deriving them would fall back to the lazy O(n)
walk. The fallback walk consults ID-typed ATTLIST declarations by their raw qualified name (prefix+local), so
it correctly resolves a prefixed element's qualified ATTLIST (`<!ATTLIST a:item eid ID>`) — but rebuilding
from the source table is still preferred for identity and cost fidelity. `CopyDoc` also DEEP-COPIES the
source's external subset (via `CopyDTDSubsets`), so the copy's fallback walk sees the same ID-typed ATTLIST
decls as the source. `helium.CopyDTDSubsets(src, dst *Document)` returns the source-to-copy entity declaration
correspondence and registers declarations from BOTH subsets before copying entity replacement trees, so each
reference across the subset boundary binds to the copy of its actual source declaration. Copied replacement
elements reproduce only their own namespace declarations; an active prefix cached by the parser stays name
metadata without becoming a declaration, so C14N resolves it from each EntityRef site's namespace context.
The xslt3 strip-space copy keeps the copied DTD declaration unchanged and binds each document reference to a
private replacement view keyed by its containing element and inherited `xml:space` state. This
lets top-level replacement whitespace follow each reference site's rules without changing another reference.
`helium.CopyExtSubset(src, dst *Document)` DEEP-COPIES the source's external
subset into
`dst` (independent `*DTD`; mutating one never affects the other); `CopyDTDInfo`, by contrast, copies only the
internal subset and links it into the document tree (and returns an error when `dst` already has one).

### Document Encoding (defaulted vs raw)
`Document.Encoding()` returns `"utf8"` when the `encoding` field is empty (no encoding recorded);
`Document.RawEncoding()` returns the field verbatim (empty = none recorded). The XML serializer (`writer.go`)
emits `encoding="..."` ONLY when the raw encoding is non-empty, so a faithful document copy must propagate
`RawEncoding()` — using `Encoding()` would make the copy serialize a spurious `encoding="utf8"` that was not
recorded. `CopyDoc` reads the raw field directly (same package); cross-package copiers (e.g. the
xsl:strip-space copy in `xslt3`) use `RawEncoding()`. `Version()` and `Standalone()` already return raw,
unsynthesized values.

### Content() Default
`docnode.Content()` walks children and concatenates (returns a fresh buffer). Overridden by Text, CDATA,
Comment, PI, Entity (its stored replacement text), NamespaceNodeWrapper, EntityRef (the expanded entity
value, `appendEntityRefContent`), and Document (its content without the DTD, see below). No children returns nil. Exactly one owned child (`nextOwnedChild` of it is nil)
skips the walk: a Text, CDATA or Entity child returns its own `Content()` copy (nil when empty), and a Comment,
PI or namespace-wrapper child returns nil. Both are byte-for-byte what the aggregation writes
(`TestContentMatchesAggregate` compares both paths). It has a POINTER receiver (`*docnode`) so the receiver is
the real owning node — every `Node` is a pointer (the sealed `baseDocNode()` interface method is itself
pointer-receiver), so this changes nothing for callers.

The aggregation is `appendChildContent`, a port of libxml2 `xmlBufGetChildContent`/`xmlBufGetEntityRefContent`
shared with `Attribute.Value()`, so an element's, document's or attribute's `Content()` and an attribute's
`Value()` read the same text. It writes into a `contentSink` (`*bytes.Buffer` for Content, `*strings.Builder`
for Value). Text/CDATA add their text; an EntityRef adds its entity's value (`appendEntityRefContent`:
predefined → its character; otherwise the entity's parsed children walked by the same function, recursively; an
entity with no parsed children adds its stored replacement text; an unbound reference is looked up by name in
the document, predefined entities first); an Entity child adds its stored replacement text; a Comment, PI or
namespace wrapper adds nothing; any other node recurses into its children. This matches libxml2 (`tree.c`
`xmlBufGetChildContent`), which adds only Text/CDATA text and descends into every other child, so a Comment or
PI adds nothing at any depth, whether it sits in the tree (`<t>1<!--c-->2</t>` → `"12"`) or inside an entity
value (`x<!--k-->y` → `"xy"`, also for `EntityRef.Content()`). Content of a node holding references therefore
equals the Content of the tree a `SubstituteEntities(true)` parse builds (`<g>1&g;2</g>` with `g`="a&f;b",
`f`="y" → `"1ayb2"`), and both parse modes read the same text. `Content()` on a Comment or PI node itself
returns its text, as libxml2's does. `Document.Content()` (`appendDocumentContent`, the same walk with the
`document` flag) adds only its Element, Text, CDATA and EntityRef children (`isDocumentContentChild`); the DTD
and every entity declaration in it add nothing, as in libxml2 2.9's `xmlNodeGetContent` document case. XPath
string-value (`internal/xpath.StringValue`) of an element or a document is its `Content()`.

`CharacterData(n)` runs the same walk with `ownOnly` set, which stops the descent into elements and other
containers, including inside entity expansions: Text/CDATA text and each EntityRef's expansion, with no
Comment/PI text and nothing from an element child or an element inside an entity. It is the character data n holds directly, the same with or
without entity substitution (`<m>1&m;2</m>` with `m`="a<b>c</b>d" → `"1ad2"`). A lone Text child takes the
one-allocation fast path. A Text/CDATA n returns its own text and an EntityRef n its expansion's character
data. The xsd validator reads element text for validation through it.

The walk (`contentWalk`) is iterative: an explicit stack of frames (owner, next child, per-frame
`siblingCycleGuard`), the bottom `contentWalkInlineDepth` (8) frames in an array on the goroutine stack and deeper
ones in a heap stack reused through `contentStackPool` (cleared on release; stacks over 65536 frames are dropped).
It costs one visit per node, so a 50000-deep element chain is linear. It follows only the owner's own children
(`nextOwnedSibling`): a foreign child — an entity reference's shared Entity child, owned by the DTD, whose sibling
pointers belong to the DTD declaration list — ends the list instead of spilling into another list's siblings, and
`siblingCycleGuard` (Brent) stops a cyclic sibling pointer. A container or Entity already on the current path is
skipped, so a child-pointer cycle (`element -> element -> element`) or an entity that references itself
terminates. It plays the role of libxml2's `XML_ENT_EXPANDING` flag without writing the shared Entity, so
concurrent readers do not race. It covers the path only, so a shared entity referenced twice is expanded at each
reference. The path check is O(1) without scanning the path: a frame is an ANCHOR when not entered through an
owned edge (the first frame, each Entity, a container whose parent pointer is not the frame below). A container
entered through an owned edge, or an Entity, can only repeat an anchor, so those checks scan the inline frames
and look up anchors above them in the `deep` map. A container entered through a foreign edge can repeat any
frame; the first such check on a path deeper than the inline frames puts every frame above them into `deep`,
and every later push above them goes there too.

The text-bearing leaves (Text, Comment, CDATASection) store content in an internal mutable `content []byte`.
Their exported `Content()` returns a **defensive copy** (`bytes.Clone`) so a caller mutating the result cannot
corrupt the DOM. Internal read-only hot paths (serializers in `writer.go`/`writer_xhtml.go`) use the
package-level `rawContent(Node)` helper — backed by an unexported `rawContent()` method on each of those three
leaf types — to get the raw slice without the copy. The `rawContentNode` interface gates the no-copy path; for
any other node `rawContent` falls back to `Content()`. Sibling packages reach the same helper through the
`internal/nodecontent.Raw` hook (installed in `node.go` init); c14n reads text, comment and single-text attribute
values through it. PI/EntityRef/Entity/NamespaceNodeWrapper already
returned string-derived copies and are unaffected. The same serializers handle an element's or attribute's
qualified name as its `Prefix()` and `LocalName()` parts and never join them: `checkElementQName`/
`checkAttributeQName` validate the parts, and `writeQName`/`writeAttrOpen` assemble a prefixed name in the
write session's reused `nameBuf`, so a prefixed name allocates nothing per node. The parts are joined only to
build an error message.

### Predefined Entities
5 unexported singletons: `entityLT`, `entityGT`, `entityAmpersand`, `entityApostrophe`, `entityQuote` (resolved by name
through `resolvePredefinedEntity`). Type `InternalPredefinedEntity`. Cannot be redeclared.

### NamespaceDeclNode Special Case
Skipped in `setTreeDoc()` — sentinel type rarely instantiated.

### Tree Operations
- `addChild(parent, child)` — append to end of children. Attribute-aware, BEFORE the generic child-splice: an
  `*Attribute` operand is never an ordinary child — on an `*Element` parent it is routed into the properties
  list via `addProperty` (running the preflight first for cross-document escape marking and auto-unlink from
  any prior parent/property chain, then replacing a same-named attribute in place, mirroring libxml2
  `xmlAddChild`), so `elem.AddChild(attr)` serializes as an attribute and never appears in `Children()`; on
  ANY other parent (Document, Text, Comment, PI, EntityRef, Attribute, …) an attribute has no valid placement
  and is rejected with a `%w`-wrapped `ErrInvalidOperation`. A non-attribute child takes the ordinary
  child-list path (a `*Document` accepts multiple element children — it is an XDM document node, not a
  well-formed-document constraint; single-root enforcement lives in `SetDocumentElement`, mirroring libxml2's
  `xmlDocSetRootElement`). Re-adding the exact ordinary-child node already stored as this parent's foreign
  `firstChild` or `lastChild` is a successful no-op; the node remains linked to its real owner's chain.
- `addSibling(node, sibling)` — append to end of siblings. The tree an append leaves behind is always the one
  the plain `NextSibling()` walk from the anchor produces, INCLUDING every `parent.lastChild` write, which is
  unconditional exactly as it is in that walk. What changes is how the append point is REACHED: the generic
  child-list branch resolves it from `parent.lastChild` without walking whenever `tailJumpTarget` (`node.go`)
  can prove that record is the very node the walk would have found, and otherwise walks. The proof needs two
  facts. (1) The ANCHOR is a member of the chain `parent` owns — `chainMember` (`node.go`) answers in a pointer
  comparison when the anchor is `parent.firstChild`, and otherwise walks `prev` to the head of the anchor's own
  chain and compares it against `parent.firstChild`. (An anchor that is `parent.lastChild` never reaches
  `chainMember`: `tailJumpTarget` has already declined, because the anchor and the recorded tail are the same
  node.) That walk is bounded by the anchor's distance BEHIND it, never by the chain ahead of it, so it can
  never cost more than the `NextSibling()` walk it replaces; it carries a `siblingCycleGuard` so a corrupt
  `prev` chain terminates instead of spinning, and it crosses only RECIPROCAL `prev` edges (`reciprocalPrev` —
  the `prev` node points forward at the node again), so a one-way edge cannot carry it out of the anchor's own
  chain. There is no raw `prev` setter, but a one-way `prev` edge survives whenever a node is spliced out of a
  chain from the FRONT, so the check is not hypothetical. (2) `parent.lastChild` is the final node of that same
  chain. NO local read can establish (2): two trees can have pointer-identical neighborhoods around `parent` and
  `lastChild` and differ only in a `next` pointer an unbounded distance forward from `firstChild`. It holds
  instead as an INVARIANT of the guarded paths, each of which moves `lastChild` only to a node it has just
  linked onto the chain, so what is checked is that THIS parent has not been handed a child claiming it from
  off its child list, through `holdsOffChainChildClaim` (`node.go`). The record is per-PARENT: the parent whose
  chain is at stake is the only one whose `lastChild` a claimant can invalidate, so a claim on one parent must
  never cost every other parent in the same document its O(1) resolution — reading it from the owning document
  makes one claim anywhere turn every later append in that document into a full child-list walk, which is
  quadratic over N appends. A parent holding a `firstChild` with NO `lastChild` — the shape
  `Document.stringToNodeList` leaves behind on an entity referenced from an attribute value — does not reach
  the empty-parent branch of `addChild`/`appendFastChild`, because `resolveOwnedTail` walks that child list and
  returns its true tail, so the append joins the list instead of overwriting `firstChild`. A parent whose
  `firstChild` claims someone else has no owned tail: `resolveOwnedTail` returns nil, so appending a different
  node replaces that foreign pointer without changing the foreign owner's chain. Re-adding the stored foreign
  endpoint itself is a no-op before auto-unlink, so it also leaves both links unchanged. The guarded paths
  therefore detach no child from a chain it goes on claiming, and create no claim of their own. A `*Document`
  parent is NOT declined by type: a document's child list is an ordinary sibling chain that an append walks
  exactly like any other. A document IS the one parent safe API hands such a claimant, through the DTD-subset
  copy paths,
  which gives the copied EXTERNAL subset the destination document as its parent and then leaves it reachable
  only through `ExtSubset`, never from the child list, so an append through that subset records a tail off the
  child list.
  That is a CONDITION, not a type, and `Document.offChainChildClaim` (`document.go`, set by `copy_dtd.go`)
  records it on that document as the claimed PARENT, so it declines only for appends onto the document node
  itself and never for the elements that document owns. (`CreateInternalSubset` also gives a `DTD` the document
  as its parent, but it splices that `DTD` into the child list, so it creates no claim.) Every other parent
  answers `false` in a type assertion, so an ordinary append pays nothing for the check.
  `TestTailJumpTargetDocumentParent` (`node_sibling_internal_test.go`) pins all three outcomes, including that
  a claim on the document leaves every element in it resolving in O(1), and
  `TestAppendCostIsLinearBesideAnOffChainClaim` (`node_sibling_internal_test.go`) appends through counted
  element wrappers beside a document claim and requires zero `NextSibling` calls, so a document-wide fallback
  fails deterministically. `tailJumpTarget` then makes three cheap confirmations that the record is usable
  (`tail != anchor`,
  `tail.next == nil`, `tail.parent` is this parent); they cannot fail on a parent holding no recorded claim,
  and are kept because a tree may span documents
  (`noteCrossDocumentEscape`) while the record does not, so an uncovered corner degrades to the walk instead of
  splicing onto the wrong node. They also keep the stale-`lastChild` repair path `addChild`/`appendFastChild`
  depend on: they call `AddSibling` on `parent.lastChild` precisely when that node's `next` is non-nil, so the
  resolution declines and the walk finds and repairs the true tail. WHAT THE O(1) RESOLUTION IS WORTH DEPENDS ON
  THE ANCHOR: appending through `parent.firstChild`, or at the true tail (where the anchor's `next` is nil and
  `addSibling` links directly without consulting `tailJumpTarget` at all), is O(1) per call and LINEAR over N
  appends (105µs vs 49.5ms at N=4000, a ~470x win), while appending through a MIDDLE anchor stays QUADRATIC —
  `chainMember`'s `prev` walk grows with the chain — and gains a ~3.8x constant factor instead (26.5ms vs 99.6ms
  at N=4000). `BenchmarkAddSibling` (`node_sibling_bench_test.go`) measures five arms: `tail`, `nontail` (=
  first child) and `middle` on an `*Element` parent, plus `docnontail` and `docmiddle` on a `*Document` parent,
  which track the element arms to within noise. The attribute-chain branch (an anchor genuinely reachable from
  its owning `*Element`'s `properties` chain) resolves its tail by walking, bounded by the attribute count,
  because the `properties` membership test already costs that walk. A node can claim a parent without being a
  member of that parent's child list — `CopyExtSubset`'s copied external subset, or a package-private
  `unsafeSetParent` write. An append through such a node records its own result as the parent's `lastChild`,
  moving that record off the child list. `AddSibling` walks from its anchor, while `AddChild`,
  `appendFastChild` and `appendCopiedChild` resolve the last OWNED child through `resolveOwnedTail`
  (`node.go`). The resolver trusts the recorded tail when that node claims this parent, has no `next`, AND
  this parent holds no off-chain claim (the same signal `tailJumpTarget` declines on, read through
  `holdsOffChainChildClaim`); otherwise it walks the child list under a `siblingCycleGuard` to the last node
  still claiming the parent. It returns nil when `parent.firstChild` is nil OR when the first child is foreign
  and no owned tail exists. The callers then install the appended node as a new owned child list. They NEVER
  use a foreign head as an `AddSibling` anchor: an entity reference's shared `Entity` child keeps the `DTD` as
  its parent, so the Entity's sibling links belong to the DTD declaration list and must remain unchanged when
  the reference receives a child. A stale owned record is repaired rather than followed: the
  `CopyExtSubset` shape has no reachable first child, and the `stringToNodeList` shape has an owned child list
  but no recorded tail. The `CreateReference` shape has only a foreign first child, so the new owned list
  replaces the reference's pointer to that shared Entity without changing the DTD chain. Re-adding that same
  stored Entity is handled before resolution as a successful no-op, leaving the Entity on the DTD chain and
  as the reference's foreign child.
  `TestAddChildResolvesAnOwnedTail` (`node_owned_tail_test.go`) pins all four reachable shapes, and
  `TestAddSiblingOffChainParentClaim`, `TestAddSiblingCopiedExternalSubsetClaim` and
  `TestAddSiblingCorruptShapesMatchWalk` (`node_sibling_test.go`) pin the sibling side; every expectation in
  the last of those holds for the walk-only implementation too, which is what makes it a differential check.
  `TestAppendReplacesAForeignChildList` (`node_sibling_internal_test.go`) pins the same ownership boundary on
  nodes no document owns. The raw setters record NOTHING, so a tree corrupted through them is outside this
  agreement —
  they already document the tree as inconsistent afterwards, and no importer and no production path can reach
  them.
- `replaceNode(old, new)` — swap in same position. Attribute-aware: replacing an `Attribute` updates the
  owning `Element.properties` head/chain (NOT `firstChild`/`lastChild`), and an attribute may only be replaced
  by attribute node(s) (non-attribute replacement is rejected)
- `appendFastChild(parent, child)` (`tree_fastpath.go`) — package-private no-preflight append: links child as
  last child WITHOUT the cycle-guard / duplicate-attr checks. The caller guarantees an acyclic, dup-free child
  (deep copies, freshly-built trees). Ordinary code uses `AddChild`. It backs the parser's fast SAX path
  in-package; `xslt3`'s strip-space copier reaches it through the `internal/nodelink` hook `AppendFastChild`,
  reaches `bindEntityReference` through `BindEntityReference`, and creates private context-specific entity
  views through `CloneEntityReferenceBinding`,
  and the external `helium_test` package through `UnsafeAppendChildForTesting` in `export_test.go`.
- `appendFastChildElem(parent *Element, child)` (`tree_fastpath.go`) — the parser's element and text appends
  onto an `*Element` parent. It links directly when both child endpoints are nil, or after `lastChild` when the
  parent has a first child and the recorded tail has no `next` and names this exact element as its parent, which is
  the case where
  `resolveOwnedTail` trusts the record (an element never holds an off-chain claim); every other shape goes
  to `appendFastChild`, so the result is the same as `appendFastChild`'s.
- `appendCopiedChild(parent, child)` (`copy_deep.go`) — the deep-copy core's own no-preflight link, used by
  `copyChildren` in place of `AddChild`. It mirrors `addChild`'s linking rules exactly, INCLUDING the
  adjacent-Text merge and the `pdn.lastChild` correction that follows a merge, but skips `addChild`'s
  `wouldCreateCycle` preflight. This is what makes `CopyNode`/`CopyDoc` linear instead of quadratic in tree
  depth: bottom-up child-linking through `AddChild` runs `childReaches` over each already-built child subtree
  as it is attached, so linking a deep chain one level at a time costs the sum of all subtree sizes. Skipping
  the preflight is sound here — never elsewhere — because every node `copyNode` returns is freshly allocated
  in `dc.dst` and has never been linked as an owned child. The `EntityRefNode` branch uses the active entity
  correspondence when its source reference is bound to a declaration included in the copy. With an active
  correspondence, an unbound source reference stays bare even when the copied DTD has a declaration with the
  same name; standalone `CopyNode` first resolves a bound reference in the corresponding destination subset,
  preserving internal/external identity when both subsets declare the same name, then falls back to ordinary
  destination name lookup. Numeric character references always stay bare. A declared reference carries the
  destination DTD's shared `Entity` child, and that declaration
  graph is disjoint from the fresh document subtree and cannot reach the new parent. Within a DTD entity's
  parsed replacement subtree, the same direct link is sound between fresh nodes. Each completed top-level
  replacement child is attached to its destination `Entity` through the same direct linker only after
  `copyDTDReplacements` validates the complete prospective declaration graph once with shared visit state.
  The shared state visits each node once across chained declarations while retaining cycle rejection.
  `appendCopiedChild`
  is distinct from `appendFastChild` — it is not used outside the copier — because `appendFastChild` also
  backs `xslt3`'s strip-space copier, and widening its linking rule to add a merge check would change behavior
  for that unrelated caller too. `CopyDoc` builds both DTD subsets before the fresh document child list so
  bound references bind to the copies of their actual source declarations, but records the external subset's
  off-chain claim only after the child list is complete. Each document-level append can therefore use the recorded
  owned tail instead of walking the growing child list.
- `DeclareNamespace(prefix, uri)` / `AddNamespaceDecl(ns)` — do NOT themselves add a second declaration for a
  prefix in `nsDefs`, and NEVER touch the node's active namespace (`n.ns`) or expanded name.
  `DeclareNamespace` allocates a fresh `*Namespace`; `AddNamespaceDecl` attaches the caller's existing object
  (no alloc), so a tree-builder can reuse one Namespace as both a declaration and an element's active ns. Both
  apply the same rule keyed on the prefix. The CONFLICT test runs FIRST and is ELEMENT-scoped: on a
  non-element node (Text, Comment, CDATASection, …) `n.ns` is never serialized, so there is never a conflict —
  the node skips straight to the dedup step below (never rejecting; `AddNamespaceDecl` installs on case 1/3
  and keeps the existing slot on a same-URI no-op). On an element node, whether or not an nsDefs entry exists:
  if the prefix is in use by `n.ns` or a NON-empty-prefix attribute's `ns` at a URI DIFFERENT from the
  requested URI, that is a genuine conflict and the tree is unchanged (both `DeclareNamespace` and
  `AddNamespaceDecl` return the same `%w`-wrapped `ErrInvalidOperation`, matchable with `errors.Is`). This
  covers both the fresh-append path (`SetNamespace` with `p`→X then `DeclareNamespace("p",Y)` with `Y≠X` —
  no nsDefs entry yet, but declaring `p→Y` while the reconciler synthesizes `p→X` would emit two `xmlns:p`)
  and the existing-entry path. An EMPTY-prefix attribute never uses the default namespace (an unprefixed
  attribute name is in no namespace) and the serializer skips its namespace (`reconcileOne` returns early for
  `prefix==""` && !isElement), so it is NOT counted as a conflict for the empty/default prefix — a real
  default-namespace element name via `n.ns` still counts. A use at the SAME URI is not a conflict (the
  reconciler finds the prefix already bound to that URI and synthesizes nothing). When there is no conflict:
  (1) no existing entry → append; (2) existing entry, same URI → no-op; (3) existing entry, different URI →
  COLLAPSE (replace the single slot in place: `DeclareNamespace` installs a FRESH `*Namespace`,
  `AddNamespaceDecl` installs the CALLER's object; the old slot object is left unmutated, so an aliasing
  `n.ns`/`attr.ns` or a caller-retained handle is unaffected). When `AddNamespaceDecl` RETAINS the caller's
  object (case 1 append and case 3 collapse) and that object is slab-backed by a different document than the
  node's owner, the source document is marked `slabEscaped` (Cross-Document Slab Safety below), mirroring a
  cross-document node move. A caller that rebinds an in-use prefix must clear the use itself (reassign `n.ns`
  via `SetNamespace`, or `SetActiveNamespace` once no declaration or attribute holds the prefix, and any prefixed attribute); `RemoveNamespaceByPrefix` alone drops
  only the nsDefs entry, not the use, so a rebind still rejects while the use remains. These methods do NOT
  reconcile a conflict introduced AFTER declaration by `SetNamespace` (which performs no conflict check); guaranteeing at most one `xmlns:prefix` per element ACROSS all mutators is
  a serializer-level concern, outside these mutators' scope. The serializer enforces it: `writer.go`
  `dropConflictingActiveNS` drops any `nsDefs` declaration for the ACTIVE namespace's prefix at a different
  URI (the general form of the default-namespace `xmlns=""` precedent — the active binding qualifies the
  element name, so it wins), and `reconcileNamespaces` carries a per-element `emitted` prefix set so no prefix
  is declared twice on one start tag even when two sources (name vs attribute) bind it to different URIs — the
  first occupant wins (the element's own declarations, then its name, before attributes). Both are no-ops for
  parsed documents (a real parse never binds one prefix to two URIs on an element), so no golden output
  changes. Residual limitation: when the element NAME needs prefix `p` at URI Y and an ATTRIBUTE on the same
  element needs `p` at a different URI X, one prefix cannot serve both; the writer keeps the output
  well-formed by letting the NAME win (emits `xmlns:p="Y"` once, suppresses the attribute's `X`), which
  mis-binds the attribute. Synthesizing a fresh prefix to preserve both faithfully would need
  `xmlReconciliateNs`-style prefix generation, out of scope here. `AddNamespaceDecl(nil)` returns `ErrNilNode`
  and leaves `nsDefs` unchanged (a nil declaration is rejected, not appended); the dedup scan still skips any
  nil `nsDefs` slot injected by an in-package field write. Tree construction preserves these rules through
  the private `declareNamespace` core; `declareNamespaces` supplies a prefix-to-slot index for a wide SAX
  declaration batch, while public one-at-a-time calls retain the allocation-free linear scan.
- `UnlinkNode(n)` — detach a `MutableNode` from parent and siblings (delegates to the internal `unlinkNode(Node)`)
- `unlinkNode(n)` — internal detach that works for ANY sealed node via `baseDocNode()`, including
  non-`MutableNode` nodes like `NamespaceNodeWrapper`. Attribute-aware: an `Attribute` under an `*Element` is
  detached via `spliceOutAttribute`, repairing `Element.properties`

The `MutableNode` interface exposes ONLY guarded/whole-value mutation (`AddChild`, `AddSibling`, `Replace`,
`AppendText`, `SetLine`, `SetOwnerDocument`, `SetTreeDoc`). Raw single-pointer linkage that updates just one
of `parent`/`next` — with none of the cycle detection, auto-unlinking, or reciprocal back-pointer maintenance
— is NOT on the interface and NOT a method on the node types. Two package-private functions in `node.go`
provide it, both writing `n.baseDocNode().<field>` directly: `unsafeSetNextSibling(n Node, next Node)` and
`unsafeSetParent(n Node, parent Node)`. Neither is exported. The external `helium_test` package reaches them
through `UnsafeSetNextSiblingForTesting` / `UnsafeSetParentForTesting` in `export_test.go` (test builds only),
and the cycle-guard tests in `xsd` and `xmldsig1` reach `unsafeSetNextSibling` through the `internal/nodelink`
hooks `CorruptSelfNextSibling` (writes `n.next = n`) and `CorruptTypedNilNextSibling` (writes `n.next` = a
typed-nil `*Element`), which exist for those corrupt-tree fixtures and nothing else. There is no
`prev`-pointer setter. Both can leave the tree inconsistent or cyclic; they exist for low-level construction
and for tests that must build a deliberately corrupt tree to exercise the traversal cycle guards. Ordinary
code uses `AddChild`/`AddSibling`/`Replace`/`UnlinkNode`. In-package tree builders write the docnode fields
directly (e.g. `attr.parent = n`). Neither setter records anything: `addSibling`'s O(1) append-point
resolution (see `addSibling` above) is not promised to match its walk on a tree corrupted through them.

`Document.SetDocumentElement(root MutableNode)` requires `root` to be an element: a non-element kind
(Text/Comment/DTD/NamespaceDecl/…) is rejected with `ErrInvalidOperation` and the document is left untouched,
a nil (or typed-nil) `root` returns `ErrNilNode`, and a nil receiver returns `ErrNilNode` (not a silent
success). An existing document element is replaced via `Replace`; otherwise the new root is appended via
`AddChild`, so the cycle/self preflight still runs before linking.

All three insertion paths share `wouldCreateCycle(parent, cur)`: they reject inserting a node into itself or
into one of its own descendants (which would put an ancestor below itself). The guard has TWO parts: an
ANCESTOR walk (parent's parent chain, inclusive, looking for cur) that catches every cycle at O(depth) when
parent/child links are consistent; and, ONLY when cur has children, a CHILD-pointer reachability search
(`childReaches`, an ITERATIVE stack-based DFS with a per-call visited set) that catches a cycle formed through
a FOREIGN child link. A foreign link is a child whose own parent pointer points elsewhere — an entity
reference's child is the shared Entity node, whose parent stays the DTD — so `ent.AddChild(ref)` where ref's
child is ent forms a child-pointer cycle the ancestor walk cannot see. `childReaches` enumerates each node's
OWN children via `nextOwnedSibling` (a foreign child's `next` belongs to another list, so it is not followed
as a sibling) and descends fully (it does NOT skip foreign subtrees, since a live insertion parent CAN
legitimately lie inside a shared entity expansion). It is iterative (no goroutine-stack overflow on a deep
tree) and has NO depth cap — the popped-node visited set alone bounds it (each node visited once), so it is
SOUND at any depth: a depth cap would fail OPEN and admit a cycle deeper than the cap. The popped-node visited
set (`childReachesVisited`) starts as a fixed 64-entry array scanned linearly — no allocation — and promotes
itself to a map once a call pops more than 64 distinct nodes, from which point the map is authoritative; the
64-entry cap selects a DATA STRUCTURE only, never a search cutoff, so a call past the cap keeps searching
exactly as before, backed by a map. The INNER sibling enumeration is bounded by `siblingCycleGuard` (the same
allocation-free Brent's-algorithm guard `Children`/`ChildElements`/`Descendants` use, described below) rather
than a per-call sibling-seen set: a seen set would stop at the exact first repeat, while `siblingCycleGuard`
stops within a small multiple of the cycle length, so on a corrupt sibling list a few nodes may be pushed onto
the stack more than once — harmless, since the popped-node visited set deduplicates the extra pushes on pop,
and termination is unconditional either way. The childless-cur fast path (the parser hot path appends fresh
leaves) skips the search entirely, so plain parsing is unaffected; it only runs for a subtree/entity-ref
insertion. `addChild`/`addSibling` auto-unlink an already-linked incoming node before relinking so it never
lives in two places. `addChild` instead returns a successful no-op when the incoming node is already stored as
the parent's foreign first or last child, because unlinking it would damage its real owner's chain. Rejection
leaves the tree untouched. The shared guard + auto-unlink is factored into
`addChildPreflight`/`addSiblingPreflight`. Leaf `AddChild`/`AddSibling` overrides that take a content-merge
fast path (Text, Comment, and ProcessingInstruction — whose `AddChild` merges a Text/CDATA operand's content
into the PI data string) run the matching preflight BEFORE merging, so
`txt.AddChild(txt)`/`comment.AddChild(comment)` are rejected instead of doubling content, and an
already-linked incoming leaf (including a Text/CDATA node merged into a PI) is unlinked from its old parent
before its content is merged. These overrides also reject a nil or typed-nil operand with `ErrNilNode` before
any method call on the operand, since a typed nil reaching the type switch / merge path would panic.

The read-only traversal APIs (`Walk`, `Children`, `ChildElements`, `Descendants`, and the aggregating
`Content()`) share the same two safety properties, so a hand-built or foreign-linked graph cannot make them
wander or loop. (1) OWNED BOUNDARY: they advance between siblings via `nextOwnedChild(owner, child)` (returns
`child.NextSibling()` only when `child.Parent()` is `owner`), so a foreign child — an entity reference's
shared Entity child, owned by the DTD — ends that child list instead of spilling into the DTD's unrelated
declaration siblings. (2) CYCLE SAFETY: `Walk` carries the set of nodes currently ON the DFS stack (the active
path, O(depth)) and returns the `ErrWalkCycle` sentinel when it would descend into a node already on that path
(a child-pointer back-edge, e.g. an Entity whose child links back to its reference); it also carries a
PER-FRAME `siblingCycleGuard` that returns `ErrWalkCycle` when a sibling list loops — this covers BOTH a
one-node self-loop (`child.next == child`) and a longer sibling cycle (`a -> b -> a`), which the active-path set
misses because each child is popped before its next sibling is examined. `nextWalkSibling` does NOT
special-case the self-loop: it lets the duplicate flow back so the guard reports `ErrWalkCycle`.
Special-casing it would silently terminate and report a corrupt one-node cycle as fully traversed.
`Descendants` mirrors this with an active-path set threaded through its recursion (visits a back-edge node
once, does not descend through it) plus a per-list sibling guard; `Children`/`ChildElements` use that same
per-list sibling guard. That guard is `siblingCycleGuard` (`iter.go`), Brent's cycle detection over the
sibling chain: three words of state and no allocation, so a well-formed list — every list the parser builds —
pays nothing for a check that fires only on a corrupt graph, where a seen set costs a map plus one insert per
child on EVERY list. The trade is where the walk stops: a seen set stops at the exact first repeat, Brent
stops once the chasing pointer catches its checkpoint, within a small multiple of the cycle length, so a
cyclic list can yield some of its nodes more than once before terminating. Termination is unconditional either
way, which is the property the iterators promise. `Walk` uses the same guard and turns its firing into
`ErrWalkCycle`, so on a cyclic sibling list the visitor may see a few nodes more than once before the error;
`Walk`'s memory is its frame stack plus the active-path set, O(depth), independent of list width
(`TestWalkAllocations`). None of them uses a GLOBAL visited set, so a
shared DAG node reached on two different paths (e.g. `&e;&e;` — two references to one Entity) is still visited
on EACH occurrence; only same-path back-edges are cut. On an acyclic, parent-consistent tree behavior is
byte-identical to a naive descent — `Walk` returns nil, so its error return is a non-nil `ErrWalkCycle` ONLY
on a corrupt (cyclic) tree the guarded insertion API refuses to build. Production `Walk` callers with an
error/validity channel propagate a non-nil return (a cyclic document is not valid / a failed serialization
check); the few callers with no channel (a best-effort id lookup, a result-tree mutation over a freshly-built
acyclic tree) document why the error is safely ignored. `Walk` is the exported cycle-DETECTION primitive: only
it carries an error channel. The `iter.Seq` range-over-func iterators (`Children`, `ChildElements`,
`Descendants`) cannot report an error to the range loop, so on a detected cycle they terminate and yield the
PARTIAL set gathered up to that point with no signal; their doc comments point a caller who needs to detect
(not merely survive) a cycle at `Walk`/`ErrWalkCycle`. No separate validation helper exists or is needed — a
`Walk` with a no-op visitor already returns `ErrWalkCycle` on a corrupt tree.

Every internal traversal that a corrupt (cyclic) tree could otherwise stall on routes through a cycle-safe
scan, never a raw `NextSibling()` walk, so a hang cannot precede the `Walk`-based cycle guards in validation —
with one exception: `addSibling`'s fallback walk (above) is a raw, unbounded `NextSibling()` walk, so calling
`AddSibling` through a node whose sibling list is cyclic hangs forever. The document root-element scans
(`Document.DocumentElement`/`SetDocumentElement`/`CreateInternalSubset`) and the deep-copy (`copyChildren`,
`copyDTDDeclarations`, `copyDTDReplacements`) and serializer child descents iterate the SOURCE through
`Children` (bounding a corrupt
source sibling list); `copyChildren` links each copied child into the destination via `appendCopiedChild`
(above), not `Children`; `setListDoc` (the `SetTreeDoc` sibling walker) and the serializer's attribute-chain
walks each carry a per-list seen guard (the latter also terminates a non-`*Attribute` successor that would
otherwise leave the cursor unadvanced). The serializer's guard is `attrWalkGuard` (`writer.go`, used by
`writeAttributes` and `reconcileNamespaces`): it stops at the exact first repeat, since an attribute written
twice makes an unparseable start tag, and it scans a stack reused across the write session, switching to a
map only once one chain reaches `attrDupSetThreshold`, so a short chain allocates nothing. The element
attribute-lookup hot paths
(`addProperty`/`HasAttribute`/`Attributes`/`ForEachAttribute`/`findAttributeNS` and the `Attributes`
iterator) traverse the `properties` chain with a plain
`NextAttribute` loop and NO guard: that chain is built exclusively through the guarded property-splice /
`AddSibling` paths (which reject self/cycle insertion and install no foreign link), so a well-formed chain is
a short, self-owned, acyclic list.

The auto-unlink and `replaceNode`'s splice operate through `unlinkNode`/`baseDocNode()` links, never
per-pointer setters. A non-`MutableNode` operand (e.g. a public `NamespaceNodeWrapper`, which embeds `docnode`
directly) is therefore detached and spliced safely: the preflights perform the unlink through those links
(leaving no stale old-parent links) and `replaceNode` splices without a `MutableNode` force-cast (which would
panic on such an operand). `setListDoc(Node, doc)` (the `SetTreeDoc` sibling walker) likewise accepts any
`Node`: a non-`MutableNode` sibling has its `doc` set directly via `baseDocNode()` instead of a `MutableNode`
force-cast, so `SetTreeDoc` over a tree containing a `NamespaceNodeWrapper` does not panic.

`addChild`/`addSibling`/`replaceNode` reject a nil or typed-nil operand (every replacement operand is checked)
with `ErrNilNode` BEFORE any `baseDocNode()` dereference, so the call returns an error and leaves the tree
untouched instead of panicking. The same typed-nil guard (`isNilNode`) covers the public read helpers so a
typed-nil node — notably the `*Element` `Document.DocumentElement()` returns for a rootless document, wrapped
in a non-nil `Node` interface — never panics: `AsNode` returns `(zero, false)` (never `(nil, true)`);
`Children`/`ChildElements`/`Descendants` yield nothing; `Walk`, `CopyNode`, and `Parser.ParseInNodeContext`
return `ErrNilNode`; `UnlinkNode` is a no-op.

The guarded mutation ops return matchable sentinels (`errors.Is`): a `wouldCreateCycle` rejection in
`addChild`/`addSibling`/`replaceNode` is `ErrCyclicNode` (wrapped via `%w`); an empty `Replace()` is
`ErrInvalidOperation` (matching `Document.Replace` — use `UnlinkNode` to delete a node); and the structural
rejections (a non-attribute sibling/replacement of a property attribute, duplicate replacement operands) wrap
`ErrInvalidOperation`. An `addChild` `*Attribute` operand on a non-element parent also wraps
`ErrInvalidOperation`. A leaf-node `AddChild` (`Text`, `Comment`, `CDATASection`, `ProcessingInstruction`)
that rejects a non-mergeable operand — anything but the same-kind content merge (`ProcessingInstruction`
merges a Text/CDATA operand into its `data`) — likewise wraps `ErrInvalidOperation` with a descriptive `cannot
add a <kind> as a child of a <kind> node` message, so the leaf rejections match `errors.Is` uniformly with the
shared-path ones. A leaf self-add (`Text`, `Comment`, `ProcessingInstruction`, `EntityRef`) is `ErrCyclicNode`
instead — `Text`/`Comment`/`EntityRef` catch it via the shared cycle guard, and `ProcessingInstruction`
detects it by identity (direct pointer comparison of the operand against the receiver — never dereferencing
the receiver, so a typed-nil PI receiver still gets the plain rejection error instead of a panic) before its
type rejection so `pi.AddChild(pi)` matches every other leaf self-add. An ancestor operand is NOT a self-add:
`pi.AddChild(parentElement)` (or the owning document) wraps `ErrInvalidOperation` with the shared shape,
matching the other strict leaves.

### Cross-Document Slab Safety

`Document` allocates its high-frequency nodes (`Element`, `Text`, `Namespace`, `Attribute`) and text-content
bytes from per-document SLAB allocators (`document.go`). A pooled chunk holds `slabSize` (256) nodes or
`textContentSlabSize` (64 KiB) of text and comes from a process-global `sync.Pool`; `Document.Free()` returns
pooled chunks to the pools for reuse by a later parse. A document the parser did not build (`NewDocument`,
`NewDefaultDocument`, `CopyDoc`, and every xslt3 temporary tree or result document) follows a growth schedule
first: each node allocator takes small heap chunks of `slabGrowthSizes` (8, then 32 nodes) and
the text-content allocator heap chunks of `textContentGrowthSizes` (256, then 2048 bytes, or the request size
when larger), and only then draws pooled chunks. The per-type counters (`elemGrowth`, `textGrowth`, `nsGrowth`,
`attrGrowth`, `textContentGrowth`) record how far each allocator is through its schedule. Heap chunks are never
put in a pool; GC reclaims them. A small built tree therefore holds a few KiB of chunks. The XML parser sets
`pooledSlabs` on the document it builds (`TreeBuilder.StartDocument`, `fastStartDocument`), and so does
`NewHTMLDocument`, through which the HTML parser builds its documents. Such a document skips the schedule, so a
parse followed by `Free` keeps reusing pooled chunks from its first node on. Node allocation does not clear a
node: every node chunk is zero when it is handed out (fresh from the runtime, a fresh growth-schedule slice, or
a pooled chunk `Free` cleared), and `Free` clears the used nodes of each node chunk before putting it back
(`recycleNodeChunks`; only the last chunk of each type is partly used), so a pooled chunk holds no pointers into
the freed tree. Text-content byte chunks are not cleared. A node's struct and content bytes
physically live in its owning document's slab, so recycling a chunk that a still-live node references would zero
that node during `Free` and let a subsequent parse overwrite it. The one exception is the Text child the parser's
DOM fast path gives a reference-free attribute value (`createLiteralAttribute`): its content shares the value
string's bytes, which live in the parse's `valueArena` (heap memory the GC owns, never pooled), not in a slab.

The insertion paths (`addChildPreflight`/`addSiblingPreflight`/`replaceNode`, via `noteCrossDocumentEscape`),
and `SetTreeDoc` when it changes an owner document, call `noteCrossDocumentEscape` before replacing ownership.
This preserves the original slab storage even when callers set ownership before insertion. The insertion paths
permit linking a node into a DIFFERENT document than the one that owns it — XInclude merges an included
subtree into the main document, and xslt3 moves result-tree nodes into result documents — but they mark the
SOURCE document's `slabEscaped` flag when they do. `AddNamespaceDecl` and `SetNamespace` apply the same guard
for the namespace slab (via `noteCrossDocumentNamespaceEscape`): `AddNamespaceDecl` when it RETAINS the
caller's `*Namespace` (case 1 append, case 3 collapse), and `SetNamespace` when it installs the caller's
`*Namespace` as the node's active namespace (`CreateElementNS` reaches this path), mark the source document
escaped when that Namespace is slab-backed by a document other than the receiver's owner (`Namespace.context`
non-nil and != the node's doc), so a later `Free` cannot recycle the namespace chunk out from under the
retained reference. A same-document or heap-allocated Namespace, and `AddNamespaceDecl`'s non-retaining cases
(a same-URI no-op, a declined conflict), mark nothing. `SetActiveNamespace` creates its Namespace from the
node's own document, so it is always same-document and marks nothing. `Free` is a no-op on a document whose
`slabEscaped` is set: its chunks are not returned to the pool, and GC reclaims them once the moved nodes are
no longer referenced. A node with a nil owner (created with a nil `Document` receiver — heap-allocated, not
slab-backed) triggers no marking. A same-document reparent does not mark the flag, so the common
parse-then-`Free` fast path still recycles. Insertion does NOT rewrite the moved node's `OwnerDocument`; use
`CopyNode(src, targetDoc)` to import a subtree whose storage is owned by the destination document.
