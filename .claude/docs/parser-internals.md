# Parser Internals

Index to the XML/HTML parse pipeline. Each concern points at the file/function
that owns it — the deep invariants (DoS caps, cancellation, spec citations) live
as doc comments AT those functions; read the code for the mechanics.

## Entry Points

- **`Parse(ctx, []byte)`** / **`ParseReader(ctx, io.Reader)`** — main entry points
- **`NewParser()`** — configurable parser; set options, SAX handler, catalog, baseURI, maxDepth, FS
- **`p := helium.NewParser(); pp := p.NewPushParser(ctx)`** — background push parser (incremental)
- **`ParseInNodeContext(ctx, node, []byte)`** — parse fragment in element context

Key files:
- `parser.go` — public parser builder/API
- `parserctx.go` — parser context/state, cursor stack, SAX dispatch, error handling
- `parser_document.go` — top-level document/prolog/epilogue flow
- `parser_element.go` — element/start-tag/end-tag/attribute/chardata parsing
- `parser_whitespace.go` — blank skipping and ignorable-whitespace classification
- `parser_xml_decl.go` + `parser_decl.go` — XML declaration and name/QName helpers
- `parser_dtd_subset.go` + `parser_dtd_element.go` + `parser_dtd_attr.go` — DTD subset/declaration parsing
- `parser_entity_decl.go` + `parser_entity_ref.go` — entity declaration and reference expansion
- `parser_encoding.go` — encoding detection/switching and low-level cursor helpers
- `parser_content.go` — comments, PI, CDATA, misc
- `tree_builder.go` — SAX→DOM

## Parse Pipeline

```
INPUT ([]byte or io.Reader)
  → ByteCursor on inputStack
  → detectEncoding() — BOM/pattern/EBCDIC scan
  → parseXMLDecl() — version, encoding, standalone
  → switchEncoding() — UTF8Cursor over the bytes (UTF-8) or the decoder, continuing the ByteCursor's position
  → SetDocumentLocator SAX callback
  → StartDocument SAX → create Document
  → parseMisc() — comments, PIs before DOCTYPE
  → parseDocTypeDecl() + parseInternalSubset()
    → EntityDecl, AttlistDecl, ElementDecl, NotationDecl
    → ExternalSubset SAX → load external DTD
  → parseMisc() — between DOCTYPE and root
  → parseElement() [root + recursive content]
    → parseStartTag() → parseAttribute() → pushNS()
    → StartElementNS SAX → create Element
    → parseContent() [children: elements, text, comments, PIs, CDATA, refs]
    → parseEndTag() → EndElementNS SAX
  → parseMisc() — epilogue
  → EndDocument SAX
  → finalize(): XInclude substitution (if XInclude(proc) injected) then DTD validation (if ValidateDTD(true))
  → RETURN Document + error
```

## Parser Context (`parserCtx`)

Central state struct (`parserctx.go`). Key fields:

### Input Management
- `inputTab` (inputStack) — LIFO stack of ByteCursor/UTF8Cursor; `switchEncoding`, external DTDs and parameter
  entities push new cursors, all before element content starts (see the `pushInput` comment)
- `getCursor()` — current cursor; auto-pops exhausted ones, caches the active cursor between calls
- Buffer sizes — `init` takes the input's size (-1 for a stream of unknown length). When the size plus
  `inputLookahead` (16) is below `smallInputMax` (4096), `inputBufSize` sizes the document `ByteCursor` and the
  `UTF8Cursor` `switchEncoding` installs over raw UTF-8 bytes to that, so a small document does not allocate the
  4 KiB and 8 KiB defaults; the slack lets a lookahead past the last byte fit without growing the buffer. A
  decoder's output can be longer than its input, so a decoding `UTF8Cursor` keeps the default. A sized buffer
  holds the whole input, so no refill splits a text run where the default buffer would not
- `UTF8Cursor` buffering (`internal/strcursor/utf8cursor.go`) — `fillBuffer` reads into the free space after the
  buffered bytes and compacts only when a request does not fit after `bufpos`, growing the buffer when it still
  does not. `compact` keeps the current line's text from `lineStart` (the last LF, at most `LineContextMax` = 1024
  bytes back), so `Line()` returns the same text however reads split the input; a reader returning a few bytes per
  `Read` moves that text once per buffer, not once per read. `ScanCharDataSlice` refills whenever its scan reaches
  the end of the buffered bytes, including right after a CR/CRLF or a multi-byte character, so a character-data run
  is one SAX event, classified over the whole run, wherever a `Read` or the buffer ends. Internal entity
  replacement text uses `InitBytes` to read its owned UTF-8 bytes without a reader or another buffer
- Element content reads one concrete `*strcursor.UTF8Cursor`. `contentCursor` (`parser_document.go`) fetches it
  once where content starts: `parseDocument` for the root element, and `parseContentInput` for a sub-parse
  (internal and external entity content, `ParseInNodeContext`). `parseContent`, `parseElement`,
  `parseStartTag`, `parseEndTag`, `parseAttribute`, `parseAttributeValue`, `parseQName` and
  `parseCharDataContent` take it as a parameter, so its small methods inline instead of going through
  `strcursor.Cursor`. Every entry point installs a UTF-8 cursor before content (`switchEncoding` decodes
  every other encoding into one), so `contentCursor`'s `errContentCursor` is unreachable; `TestContentCursor`
  (`parser_document_test.go`) and the `FuzzParse`/`FuzzParseRoundtrip` targets assert it never surfaces.
  Functions the DTD and prolog share (`skipBlanks`, `parseAttributeValueInternal`, `parseAttributeValueComplex`, `parseQNameSlow`,
  `parseNCName`, `parseName`, `parseReference`, `parseComment`, `parsePI`) keep reading the cursor from the
  stack through the interface; `parseAttributeValueInState` hands a UTF-8 cursor to the one fast path,
  `parseAttributeValueUTF8`. Start/end tags skip blanks with `skipBlanksUTF8`/`skipBlankRunUTF8`, the same
  scan as `skipBlanks`/`skipBlankRun` on the concrete cursor

### Parser State Machine
States: `psStart`, `psContent`, `psPrologue`, `psEpilogue`, `psCDATA`, `psDTD`, `psEntityDecl`,
`psAttributeValue`, `psComment`, `psStartTag`, `psEndTag`, `psSystemLiteral`, `psPublicLiteral`,
`psEntityValue`, `psIgnore`, `psMisc`, `psPI`, `psEOF`. State affects parsing rules (e.g. external entity refs
forbidden in `psAttributeValue`; PE handling restricted in `psDTD`).

### Element/Namespace Stacks
- `nodeTab` (nodeStack) — element nesting stack; each `nodeEntry` caches its element's DTD content-model type on
  the first whitespace classification that needs it (`nodeDeclType`, `parser_whitespace.go`). Both DTD subsets
  are complete before the root element opens, so the cached answer holds for the entry's lifetime
- `nsTab` (nsStack) — prefix→URI bindings; `Push`/`Lookup`/`Pop(n)`
- `nsNrTab []int` — namespace count per element level (pop exact count on close)
- `spaceTab []int` — xml:space stack (-1=inherit, 0=default, 1=preserve)
- The `internal/stack` stacks (`inputTab`, `nodeTab`, `nsTab`) keep their capacity on pop and clear the popped slots,
  so walking back up and down the tree reuses one backing array; `nodeStack.Pop` truncates its slice directly

### XML 1.1 Version-Gated Rules
`pctx.isXML11()` gates version-specific rules; every non-1.1 document stays byte-identical:
- Literal line endings are normalized after decoding and reading the XMLDecl/TextDecl, before markup parsing
  (`parser_line_endings.go`). A streaming transformer maps CRLF, CR+NEL, CR, NEL, and LS to LF, including
  sequences split across reads. Declarations reject NEL/LS, as XML 1.1 section 2.11 requires. External DTD,
  parameter-entity, and general-entity content uses the effective TextDecl version in the shared decoder.
  Internal replacement text is not normalized again, preserving NEL/LS produced by character references.
  `ParseInNodeContext` inherits the owning document's version and normalizes the supplied fragment.
- Namespace prefix undeclaration (`xmlns:pfx=""`) — `parser_element.go` `validatePrefixedNamespaceDecl`
- Restricted characters — raw literal values reject in text, attributes, comments, PIs, CDATA, non-PUBLIC DTD
  literals, cached external-PE bodies, and external-DTD `IGNORE` sections via `parser_content.go`
  `isLiteralChar` / `isLiteralCharWidth`, `parser_dtd_attr.go` `scanQuotedLiteral`, and `parser_dtd_subset.go`
  `parseConditionalSections` / `loadExternalParameterEntityContent`; cached PE bodies use their effective
  TextDecl version. `IGNORE` scans decode non-delimiter UTF-8 as runes before validation. The per-character
  rule lives in one place, `internal/xmlchar` `IsLiteralChar` (XML 1.0 `IsChar`; XML 1.1 `IsXML11Char` minus
  `IsXML11RestrictedChar`); every check below is built from it. Invalid UTF-8 (a width-one `RuneError`) is
  rejected by each caller, while a real U+FFFD is valid.
- Text runs on a `UTF8Cursor` are validated by the scanner itself: `parseCharDataContent`,
  `parseCharDataChunkedSAX`, and `streamCharDataChunks` pass `pctx.isXML11()` to `ScanCharDataSlice`, which
  returns a validity flag with the run. Where a run stops is the same in both versions (`<`, `&`, `]]>`, invalid
  UTF-8, or a character outside the XML 1.0 Char production); an XML 1.1 RestrictedChar (DEL, U+0080-U+0084,
  U+0086-U+009F) stays in the run and clears the flag, so the parser raises `ErrInvalidChar` at the run start
  after the node-content cap check, without a second pass over the bytes. The scanner's per-version byte
  table (`charDataByteClass`) is built from `IsChar` / `IsLiteralChar`; restricted ASCII bytes end its 16-byte
  fast path, are recorded, and the run continues.
- Other whole runs (XML 1.1 simple attribute values from `ScanSimpleAttrValue`, external-PE bodies) go through
  `literalBytesValid`, which resolves the version once per call, checks printable ASCII eight bytes at a time
  (`literalWordValid`), checks other ASCII bytes by table (`literalASCIIValid`), and decodes only non-ASCII bytes
  as runes; it checks every byte itself, so callers need not pre-scan the run. An XML 1.0 simple attribute
  value skips that pass: `ScanSimpleAttrValue` accepts only ASCII at or above 0x20 and well-formed UTF-8 that
  is an `xmlchar.IsChar`, which is `IsLiteralChar`'s XML 1.0 rule (`parseAttributeValueInState`)
- Character references accept their XML 1.1 values via `parser_entity_ref.go` `parseCharRef` /
  `parseStringCharRef` / `xmlchar.IsXML11Char`; parsed internal entity values retain XML 1.1
  restricted-character-reference segments for nested reparse while `Entity.Content()` remains decoded

### SAX & Tree Building
- `sax` (sax.SAX2Handler) — callbacks (default: TreeBuilder; `Parser.SAXHandler(nil)` restores that default, so this is
  never nil at parse time)
- `doc *Document` — parsed document; `elem *Element` — current element

### DTD & Entities
- `attsSpecial` / `attsSpecialExternal` — DTD special-attribute normalization keying + external-markup
  provenance (§2.9 standalone VC); see `addSpecialAttribute` / `parseAttribute` (`parser_element.go`).
  `xml:id` unconditional normalization is a deliberate XPath-3.1/xml:id-§4 divergence from libxml2.
  Both are nil until `addSpecialAttribute` records the first declaration
- `attsDefault` — DTD default attributes (nil until the first default; see `allocAttributeDefaults` below)
- Entity redeclaration (§4.2: the first declaration binds) — `DTD.AddEntity` returns the existing entity, and
  `parseEntityDecl` records the literal (`orig`) and XML 1.1 replacement spelling only while `Entity.origSet` is
  false (libxml2: `orig == NULL`), so an empty first EntityValue is never overwritten by a later declaration
- `inSubset int` — 0=none, 1=internal, 2=external
- `replaceEntities bool` — expand entity refs (SubstituteEntities(true))
- `fsys fs.FS` — filesystem for external DTDs/entities; defaults to `internal/iofs.DenyAll{}`
  (safe-by-default), overridden via `Parser.FS()`; `catalogOpenName` (`tree_builder.go`) maps `file:` URIs to
  local paths. `openExternalResource` (`tree_builder.go`) opens through `fsys`: it tries the raw resolved name
  first (a `file:` URI/absolute path verbatim, so `iofs.PermissiveRoot`/os.Open and a file-URI-keyed FS are
  unchanged), and on an `fs.ErrInvalid` rejection — returned by `os.DirFS`/`os.Root.FS`/`fs.Sub`, never by
  PermissiveRoot/DenyAll — retries with the name made relative to the **fixed top-level document base**'s
  directory (`documentBaseURI`, captured once at parse start via `parserCtx.init` and carried through nested
  sub-parses by `inheritNestedParserState`, NOT the moving per-resource `baseURI`), via
  `catalogOpenName`→`baseRelativeFSName`, so a confined FS rooted at the document's directory resolves a
  SYSTEM id — including a nested resource in a subdirectory (relativized against the document root). The retry
  fires **only for an originally-relative reference**: `openExternalResource` takes a `retryEligible` bool
  gated by `systemIDRetryEligible` on the SYSTEM id **as declared** (before URI resolution / catalog mapping)
  — ineligible when the id is an absolute path, carries a URI scheme, **or has a colon anywhere in its first
  path segment** (the part before the first `/`/`\`; this catches a one-letter RFC 3986 scheme like `x:opaque`
  and a bare drive letter, which `HasURIScheme`'s 2-char minimum does not) — so an originally-absolute,
  `file:`-URI, or otherwise scheme-carrying SYSTEM id is never retried, even one naming an in-root file whose
  base-relative form would be a valid `fs.ValidPath` (`filepath.Rel` would re-relativize it, so eligibility,
  NOT the retry name's path-shape, enforces the promise). Eligibility is passed directly by `ExternalSubset`;
  for entity resolution the two entity loaders (`parseExternalEntityPrivate`,
  `loadExternalParameterEntityContent`) set `parserCtx.extRefRelative` from the entity's declared `systemID`
  around the `ResolveEntity` call. The supported confined-FS document base is an **absolute path or `file:`
  URI** (as `ParseFile` sets); a relative document base is out of scope — `BuildURI` yields a valid-but-absent
  relative path that fails with `fs.ErrNotExist` (not `fs.ErrInvalid`), so the retry never fires
  (`helium.DirFS(root)` — `internal/iofs.ConfinedDir`, which serves an in-root absolute name directly — is the
  general fix for an FS rooted elsewhere than the document directory). The retry name is a validated
  `fs.ValidPath` (leading `/` or surviving `..` disqualifies it → blocks `../`/absolute path escape; does NOT
  confine symlinks — `os.DirFS` follows an in-root symlink out of root, only `os.Root.FS` is symlink-safe).
  `openExternalResource` is the single network-guard enforcement point: `networkAccessForbidden` runs on the
  primary AND the retry name (returning `ErrNetworkAccessForbidden`), so a base-relative retry that becomes a
  network-scheme name is refused too
- Entity sub-parsers seed nested context via `inheritNestedParserState` (`parser_entity_decl.go`) — copies
  policy + running resource-accounting (depth, `ebcdicConsumed`). An external DTD or external parsed
  parameter/general entity uses its compatible TextDecl version only while its replacement text is parsed;
  input-pop restoration preserves the parent parser state and the document's recorded version; see the parser
  context and entity-loader doc comments

### Entity Amplification Guard
- `sizeentcopy` (cumulative expansion bytes), `maxAmpl` (5 default; 0 with MaxEntityAmplification(-1)), `inputSize`
- 1 MiB baseline before ratio check; 20-byte fixed cost per entity ref; see `entityCheck` (`parser_entity_ref.go`)
- An attribute-value reference kept unexpanded (`SubstituteEntities(false)`) is charged too, at parse time:
  `parseAttributeValueInternal` adds the entity's `attrExpandedSize` + fixed cost and runs `entityCheckLimits`
  (libxml2 `xmlParseAttValueInternal` → `xmlParserEntityCheck`), so it fails with the same errors and lifts
  with the same `MaxEntityAmplification(-1)` as the substituting path

### Error Recovery
- `disableSAX` — suppress callbacks after fatal; `recoverErr` — first fatal (RecoverOnError); `stopped` — StopParser()

## Encoding Detection

`detectEncoding()` order: UCS-4 BE/LE/2143/3412 (PEEK, not consume) → EBCDIC invariant prefix → UTF-8 BOM →
UTF-16 BOM → UTF-16 by context → default ASCII/UTF-8. `switchEncoding()` pops the ByteCursor, pushes a
`UTF8Cursor` over it (UTF-8) or over a decoder, started at the ByteCursor's line, column, and line text
(`utf8CursorAfter`), so positions after a byte-level XML declaration count it. A consumed byte-order mark leaves
the position unchanged (`consumeBOM`). UTF-16 switches encoding before parsing the decl; EBCDIC extracts the name
from the invariant charset (default IBM-037); ASCII-compatible parses the decl at byte level then switches.

- BOM vs declared encoding — `checkBOMEncodingConflict` (`parser_encoding.go`): a declared name resolving to a
  different Unicode family than a consumed BOM is fatal `ErrEncodingBOMMismatch` (§4.3.3; stricter than
  libxml2). Reads `pctx.declaredEncoding` (recorded unconditionally at the leaf EncName parsers), so it fires
  under `IgnoreEncoding`/`LenientXMLDecl`.
- Strict fixed-width decode — `withStrictDecode` (`internal/encoding/strict.go`): malformed UTF-16/32/UCS-2/4 → fatal
  `ErrInvalidEncodedChar`; surfaced via `UTF8Cursor.Err()` at the document-end gate.
- Strict US-ASCII decode — `asciiEncoding` (`internal/encoding/ascii.go`): any byte ≥ 0x80 → fatal `ErrInvalidASCII`.
- Single-byte charsets — `withC1Fallback` (`internal/encoding/c1fallback.go`) maps 0x80-0x9F to the C1 controls
  where x/text yields U+FFFD; its decoder copies ASCII eight bytes at a time and decodes other bytes one by one.

## File Responsibilities

Each file's functions carry the spec citations (XML/Namespaces clauses, W3C test IDs) and libxml2-parity notes in their
doc comments; below is the ownership map.

- `parserctx.go` — parser context, input/cursor stack, SAX dispatch, location/error reporting (`errorAtLevel`
  blank-run/cursor-error preference)
- `parser_document.go` — top-level pipeline (`parseDocument`, `parseContent`, recovery re-sync)
- `parser_element.go` — recursive element parsing; `parseStartTag` enforces P40/P44 inter-attribute whitespace +
  Namespaces §3 prefix-binding/reserved-URI WFCs (`validateDefaultNamespaceDecl`)
- `parser_xml_decl.go` / `parser_decl.go` — XML/Text declaration parsing; EncodingDecl [80]/EncName [81] enforcement
  (`parseEncodingName`, `parseEncodingDeclFromCursor`); name/QName helpers
- `parser_dtd_*` — DTD handling by declaration kind; `parseExternalID` found-bool (empty-vs-absent ExternalID);
  NotationDecl [82] / EntityDef [73] mandatory-body enforcement
- `parser_entity_decl.go` — entity declaration bodies, balanced-chunk parsing
- `parser_entity_ref.go` — references, char refs, replay, amplification checks

## Entity Expansion

`parseReference` reparses an uncached entity once per reference when a SAX handler builds no child nodes;
the same reference must not enter the fallback reparse after that parse has already delivered callbacks.
`parseEntityRef` interns a complete NCName followed by `;` through an already-present name cache, falling back
to `parseName` for other names, over-limit names and malformed input.
`parseBalancedChunkInternal` gives each expansion a distinct nested parser and locator, with inline initial stacks,
cursor and synthetic root. Short replacement text uses inline source storage. Markup-bearing internal entities
share the parent parse's name caches; plain text needs no name cache. With a custom SAX handler,
nonblank printable ASCII text without `<`, `&` or `]` is delivered as one character event after checking the
node-content cap, cancellation and stop state; recovery and small character-buffer settings use the normal scanner.
The default DOM builder replays cached text directly into the destination and replays cached elements without
attributes or namespace declarations through its start/end fast path. Both retain text character-reference origin
and element-depth checks.

Flow: `parseReference()` → `parseEntityRef()` → `entityCheck()` → parse content (`parseBalancedChunkInternal`
/ `parseExternalEntityPrivate`) → deliver to SAX (expand + replay node children when `replaceEntities`, else
fire `Reference`, whose tree builder records the reference's line on the EntityRef node: the line the replay
gives every node of the expansion). Each invariant lives at its function:

- Amplification guard — `entityCheck` / `entityCheckBytes` (`parser_entity_ref.go`); external content read through
  `io.LimitReader` (`externalEntityMaxBytes` 10 MiB) charged raw-only to avoid double-counting the fixed cost
- WFC Entity Declared under standalone="yes" (§4.1/§2.9) — `getEntity` / `undeclaredEntityValidityError`
  (`parser_entity_ref.go`)
- Balanced replacement text (WFC §4.3.2) — `parseBalancedChunkInternal` → `ErrEntityNotWellBalanced`; nested
  internal-entity parsing inherits the parent effective XML version, and its lexical replacement form retains
  XML 1.1 restricted-character-reference origin so XML 1.1 validates a reference separately from a raw literal
- External entity/DTD TextDecl handling + version check (§4.3.1/§4.3.4) — `parseExternalEntityPrivate`
  (`parser_entity_decl.go`), `decodeExternalPEContentVersion` / `decodeNonASCIIExternalContent`,
  `checkEntityVersion`; the effective compatible TextDecl version is scoped to the decoded external DTD or
  parameter/general-entity input. One decoder serves external general entities, external parameter entities
  and the external subset. ASCII-compatible content drops a leading UTF-8 BOM, parses a following TextDecl at
  byte level, and rejects a TextDecl name that contradicts that BOM with `ErrEncodingBOMMismatch`, as for the
  document entity (libxml2 rejects only a UTF-16 name there). UTF-16 / UCS-4 / EBCDIC content
  (`nonASCIIExternalEncoding`) is decoded first and its TextDecl read on the rune cursor; EBCDIC is recognized
  by an encoded `<?xm` and takes its code page from the TextDecl via `encoding.ExtractEBCDICEncoding`
  (default IBM-037). A TextDecl name contradicting a UTF-16 BOM is not checked on that path. The decoder
  also returns the position past the TextDecl (`strcursor.Position`); the external subset cursor, the external
  parameter-entity cursor (`Entity.contentStart`, cached with the content), and the external general entity's
  nested parser start there, so error positions are relative to the resource and count the TextDecl
- Document XMLDecl VersionNum constraint (§2.8) — `checkDocumentVersion` (`parser_xml_decl.go`), applied on
  all four document-declaration paths (`parseXMLDecl`, `parseXMLDeclFromCursor`, and both `LenientXMLDecl`
  variants — that option relaxes pseudo-attribute ORDER only), never on a TextDecl. `versionNumLen`
  (`parser_decl.go`) is the single definition of the VersionNum grammar and accepts the looser `[0-9] '.'
  [0-9]+` (a faithful port of libxml2 `xmlParseVersionNum`); BOTH version parsers scan through it — the byte
  path (`parseVersionNum`) and the rune-cursor path used for UTF-16/UCS-4 (`parseVersionInfoFromCursor`) — so
  the two accept exactly the same VersionNum language. The remaining constraint is enforced separately,
  mirroring libxml2 `xmlParseXMLDecl`: `1.0`/`1.1` pass silently; another `1.x` warns
  (`XML_WAR_UNKNOWN_VERSION`) and parsing continues with the declared version retained; anything outside the
  1.x family is fatal `ErrUnsupportedXMLVersion` (`XML_ERR_UNKNOWN_VERSION`). libxml2 warns on `1.1` too —
  helium implements XML 1.1 (`isXML11`), so it stays silent there. Both halves are load-bearing for the
  roundtrip invariant — every version the parser accepts serializes through the `Writer`, whose `'1.' [0-9]+`
  check (`isValidXMLVersion`) is stricter than the grammar: the family check alone would pass a non-VersionNum
  like `1.x` (it has the `1.` prefix) and the grammar alone would pass `2.0`. A path enforcing only one of the
  two reopens the accept-then-fail-to-serialize gap
- Character-reference provenance (element-content validity, §3.2.1 E15) — `charDataFromCharRef` flag in
  `parseReference`; `fromCharRef` node field (see `node-types.md`)
- Parameter entity refs — `parsePEReference` (`parser_dtd_subset.go`): pushes an internal or external PE's
  replacement text verbatim as a new input (`pushInternalPEInput` / `pushExternalPEInput`), so the declaration
  loop parses it as markup in place, as libxml2 `xmlParsePEReference` does. The text is never decoded again: a
  `% name` declaration marker, a `%`/`&` that came from a character reference, and a `%name;` naming a PE the
  text itself declares are ordinary markup there. Charges the PE's OWN replacement bytes; a reference inside the
  text is charged when it is parsed. `padPEContent` §4.4.8. Both kinds share the active-PE recursion guard
  (`peScopes`/`parameterEntityActive`, cleared in `popInput`); `externalPEDepth` counts the external ones for
  `effectivelyExternal`. External PE load via `loadExternalParameterEntityContent` (XXE-gated, base-URI- and
  TextDecl-version-scoped). Inside an internal PE's replacement text in the internal subset the WFC PEs in
  Internal Subset still applies (no PE expansion inside a declaration or an entity value), as in newer libxml2
  (`PARSER_EXTERNAL`); libxml2 2.9.14 expands both
- PE references inside/adjacent to markup decls (external subset) — `skipBlanksPE` (`parser_whitespace.go`) +
  `dtdRefetch`; boundary violations → `ErrEntityBoundary` (VC Proper Declaration/Group/PE Nesting)
- Conditional sections across PE boundaries (§3.4 VC Proper Conditional Section/PE Nesting) —
  `parseConditionalSections` reads the section's content input from the stack directly, so an exhausted
  PE input that opened the section cannot be auto-popped and let the input below supply the `]]>`. A `]]>`
  from a different input than the section content is a fatal `ErrEntityBoundary` in both subsets, validating
  or not (§2.8 WFC PE Between Declarations; `checkCondSectionClose`). `resumeCondSectionBelow` handles a content
  input that ran out first: in the internal subset it fails at once (`ErrEntityBoundary` when `]]>` follows,
  else `ErrConditionalSectionNotFinished`); in the external subset the section keeps reading in the input below,
  never past `dtdInputFloor`, and fails at its `]]>` (`ErrEntityBoundary`) or at the end of the external subset
  (`ErrConditionalSectionNotFinished`). The opening side (`checkCondSectionEntityBoundary`, keyword and `[` from
  another input than `<![`) is reported only when validating. INCLUDE and IGNORE follow the same rules
- WFC PEs in Internal Subset (§2.8) — `expandEntityValueForRefCheck` `%` branch → `ErrPEReferenceInInternalSubset`
- Attribute-value entity WFCs (No External Ref / No `<` / Entity Declared) — `checkEntityInAttValue` /
  `lookupGeneralEntity`, memoized via `entWFCValidated`/`entWFCChecked`; DTD defaults re-scanned by
  `validateAttributeDefaultsWFC`. The same depth-first walk (`walkAttrValueWFC`, explicit frame stack)
  computes each entity's `attrExpandedSize` (replacement length + nested size + fixed cost per nested
  reference, libxml2 `xmlCheckEntityInAttValue`) and stores it only with `entWFCChecked`, i.e. outside the DTD
  subset; inside the subset a reference is charged only the fixed cost, as in libxml2. `attrExpandedSize` is
  separate from the content path's `expandedSize`, so content-reference accounting is unaffected. A reference
  back into an entity whose frame is still on the stack is a cycle (WFC No Recursion) and fails with
  `errEntityLoop` (libxml2 `XML_ENT_EXPANDING` → `XML_ERR_ENTITY_LOOP`), in body attributes, in an ATTLIST
  default inside the subset, and in the post-DTD default re-check; an entity reached twice without a cycle
  reuses its computed size
- Recursion (WFC No Recursion) — `errEntityLoop` (`parser_entity_decl.go`, "entity loop"): the expanding paths
  (`decodeEntitiesToSink`, `parseBalancedChunkInternal`, `parseExternalEntityPrivate`,
  `expandEntityValueForRefCheck`) raise it once nesting passes depth 40; the unexpanded attribute-value walk
  and `parsePEReference` (an internal PE whose input is still on the stack) raise it on the first re-entry
- `decodeEntities()` — SubstitutionType None(0)/Ref(1)/PERef(2)/Both(3); recursion capped at depth > 40

## Tree Builder (SAX→DOM)

CDATA parsing clones its pooled buffer once; the DOM fast path gives that owned slice directly to the new
CDATA node. SAX callbacks receive the owned slice and may retain it after the callback.

`TreeBuilder` (`tree_builder.go`) implements `sax.SAX2Handler`, mapping callbacks to DOM nodes:

- `StartDocument` → create Document with `pooledSlabs` set, so its slab chunks come from the pools from the first
  node on (the DOM fast path's `fastStartDocument` does the same; see node-types.md "Cross-Document Slab Safety")
- `StartElementNS` → create Element, declare namespaces, add attributes, register IDs, append to parent
- `EndElementNS` → pop element, restore parent
- `Characters` → AppendText (merges adjacent text)
- `CDataBlock` → CDATASection; `Comment` → Comment; `ProcessingInstruction` → PI
- `InternalSubset` → internal DTD
- `ExternalSubset` → load decision resolved ONCE from three independent intents (matching libxml2): load iff
  `parseDTDValid` (ValidateDTD) OR `DetectIDs` (LoadExternalDTD → parseDTDLoad) OR `CompleteAttrs`
  (DefaultDTDAttributes → parseDTDAttr) — so call order never changes whether the subset loads. The
  `LoadExternalDTD`/`DefaultDTDAttributes`/`ValidateDTD` setters each touch only their own option bit. A
  requested-but-failed `fsys.Open` (the gate passed, so loading WAS requested) emits a non-fatal `warning`
  (naming the resolved URI, gated by `parseNoWarning`) instead of a silent drop, then continues; under
  validation the missing content model surfaces downstream as `ErrDTDValidationFailed`. Then bounded read
  (`maxExtDTDSize`, `io.LimitReader`), baseURI scoping, TextDecl decode with input-scoped XML version,
  PE-expanding declaration loop (`parseExternalSubsetDeclStep`), conditional sections — see the function's doc
  comments
- `GetEntity`/`GetParameterEntity` → document entity table lookup

Parent selection: DTD subset → add to DTD; no current element → add to document; else → append as child.

DOM fast path: when the default parser builds a DOM, start-tag attribute/ID/child linking bypasses generic
duplicate-checking setters where parser invariants already guarantee the `xmlAddChild` preconditions.
`fastStartElement` (`tree_fastpath.go`) draws the element from the document slab without `CreateElement`'s
colon check (the local name is an NCName from `parseQName`), and builds an attribute whose value has no `&`
as a single Text child (`createLiteralAttribute`), the node list `CreateAttribute` builds for such a value.
That Text's content shares the value string's bytes instead of copying them into the text slab; its capacity
equals its length, so an `AppendText` moves it to new memory before writing, and nothing writes a Text's
content in place.
Elements and text runs under an element are linked by `appendFastChildElem`, which links an empty parent directly or
appends after the recorded tail under the same conditions `resolveOwnedTail` trusts it; `fastEndElement` reads the
parent pointer directly. Both
the direct path and `TreeBuilder.StartElementNS` bulk-declare namespaces through `declareNamespaces`: it uses
the allocation-free `DeclareNamespace` scan below `attrDupSetThreshold` and a prefix-to-slot index at or above
it. Declaration order, prefix-collapse behavior, and public DOM shape are preserved.

## Hardening / Resource-Bound Pointers

Each cap is enforced DURING accumulation (fail-closed before the whole run buffers) and its rationale (DoS
intent, spec, strict-greater edges, cancellation) lives at the function. `NewParser` applies secure defaults;
the negative-sentinel option disables the cap for trusted input.

- **Node-content cap** (`MaxNodeContentSize`, 10 MiB; `resolveLimit`/`nodeContentTooLong`) — caps a single
  indivisible run: CDATA/comment/PI (`parseCDataContent`/`parsePI`/`parseComment`, `parser_content.go`), DTD
  quoted literals (`scanQuotedLiteral`, `parser_dtd_attr.go`), char data (`parseCharDataContent` via
  `nodeContentScanBudget` + `ScanCharDataSlice`), attribute values
  (`parseAttributeValueInternal` fast path + `writeAttr*`/`attrEntitySink` slow path). Over-cap →
  `ErrNodeContentTooLarge`. Entity sub-parses inherit the cap via `inheritNestedParserState`; the
  streaming-SAX char-data path is exempt (already chunked).
- **Blank-run cap** (`skipBlankRun`/`blankRunLimit`, `parser_whitespace.go`) — the same cap bounds a
  contiguous whitespace run in 4 KiB chunks; sticky `blankRunErr`, preferred by `errorAtLevel`. DTD
  subset/INCLUDE loops call `skipBlankRun` directly (not `skipBlanks`, which consumes `%pe;` unexpanded).
  `skipBlanks` returns before the scan when the cursor holds a non-blank byte (a non-zero `Peek`), so only
  an actual run, a NUL, or an exhausted input reaches `skipBlankRun` and its context poll.
- **Character buffering** (`deliverCharacters`, `CharBufferSize`) — UTF-8-boundary-respecting chunking; bounded
  streaming-SAX char-data path `parseCharDataChunkedSAX` (no DOM built) with a documented over-budget blank-run
  reclassification policy.
- **UTF-8 fast paths** — `parseQName`/`parseNCName`/`parseAttributeValueUTF8` try
  `ScanQNameBytes`/`ScanNCNameBytes`/`ScanSimpleAttrValue`, which return slices borrowed from the cursor
  buffer, and intern or copy them before advancing (advance may compact the cursor buffer, invalidating borrowed
  slices). A QName, a matched end-tag name, and a simple attribute
  value hold no newline, so they advance with `AdvanceNoNewline`, which moves the column by the run length
  without reading the bytes again when the run is buffered; character data and `parseNCName` advance with
  `AdvanceFast`, which counts newlines in one loop for runs up to `advanceScanInline` (32) bytes and with
  `bytes.LastIndexByte`/`bytes.Count` above it. `PeekAt` and `HasByteAt` serve a buffered position
  inline and refill out of line (`peekAtSlow`, `hasByteAtSlow`), and `Advance(1)` over a buffered
  non-newline byte returns before `advanceSlow`. `ScanSimpleAttrValue` skips printable ASCII other than the
  quote, `&` and `<` sixteen bytes at a time (`attrValueByteClass`), re-checking its byte budget after each
  skip exactly where the byte-at-a-time walk would. See `internal/strcursor/utf8cursor.go`.
- **Qualified names** — `parseQName` returns the local name, the prefix, and the whole QName as written. Its
  ASCII fast path interns the whole name once and slices the prefix and local name out of it, so a
  prefixed name costs no concatenation; `parseQNameSlow` (non-ASCII, malformed) joins
  `prefix:local` once. `parseStartTag` keys ATTLIST defaults and the node stack (end-tag matching,
  `elementDeclType` whitespace lookups) on that name, and `parseAttribute` keys tokenized-type lookups on
  the attribute's. `DTD.LookupElement` builds its `name:prefix` key in a stack buffer, so a lookup
  allocates nothing for names that fit.
- **Attribute value strings** (`value_arena.go`) — `parseAttributeValueUTF8` (simple values) and
  `parseAttributeValueComplex` copy each value into `parserCtx.values`, a per-parse `valueArena`, and return an
  `unsafe.String` view of the copy, so a document's attribute values cost one allocation per chunk instead of one
  per value. Chunks start at 256 bytes and double up to 2 KiB; a value over 256 bytes gets its own allocation. The
  chunks are ordinary heap memory owned by that one parse: they never go to a pool and the arena never writes
  bytes it has handed out, so a value a SAX handler, the DOM, or the ID table keeps never changes. A nested
  parser context has its own arena. A retained value keeps its whole chunk alive.
- **Name interning** (`intern.go`) — `internNameBytes` first checks a per-parse direct-mapped cache
  (`parserCtx.nameCacheFast`, keyed by length and three bytes); a hit costs one string comparison. `init`
  allocates `nameCacheSize(size)` slots for reader input; a slice-backed entity context allocates its cache on
  first name lookup. The cache has one slot per 16 input bytes rounded up to a power of two, between 16 and
  256, and 256 for a stream of unknown size. A miss goes to the global lexicon seed (a `(first byte, length)` cheap-check before the map probe)
  and the per-parse map, and the result replaces the slot, so every cached string is the one the map holds.
- **Entity-amplification / external bounds** — see Entity Expansion above.
- **Start-tag duplicate detection** (`parser_element.go` `attrDupSetThreshold` = 32) — per-start-tag attribute
  (qualified-name and expanded-name) and namespace-declaration duplicate checks scan the tag's own
  `attrs`/`nsDeclared` linearly below the threshold (unchanged, no allocation); at or above it each switches
  once to a map-backed set (`ensureAttrSet`/`ensureNsSet`, keyed by `attrKey`{local, prefix-or-URI} or bare
  prefix string), so a tag with many attributes or namespace declarations is linear instead of quadratic.
  `addAttributeDefault` (`parser_dtd_attr.go`) uses a map with no threshold (`parserCtx.attsDefaultSeen`,
  shared with `attsDefault` via `inheritNestedParserState`), since it already does a map probe/store per call.
  Both maps are DTD-only, so `allocAttributeDefaults` allocates them together on the first `<!ATTLIST>`
  default and a document without a DTD allocates nothing for them; `inheritNestedParserState` materializes
  them through that method so parent and nested sub-parse share ONE pair (a plain copy of nil maps would let
  the sub-parse build its own and lose cross-boundary dedup). `parser_attlist_test.go` checks that a no-DTD
  parse leaves the dedup set unallocated.

## Context Cancellation (parse abort)

`context.Canceled`/`context.DeadlineExceeded` BYPASS recovery (even under `RecoverOnError`), return a nil
document + the context error (never a partial tree), and do NOT invoke the SAX `Error` handler. Checked
BETWEEN reads/parse steps — an in-progress `io.Reader.Read` cannot be interrupted generically (`Parse([]byte)`
has no blocking read; `ParseReader` needs a context-honoring reader; the push parser's stream wait is a
`sync.Cond` unblocked by a watcher goroutine on `ctx.Done()`). Bounded scanners (blank scan, char-data,
char-ref) re-check `ctx.Err()` and disambiguate exhaustion from a sticky cursor read error via
`HasByteAt`/`Err()` for push-cancel safety. See `parseDocument`, `skipBlankRun`, and the `push` package.

While the root element is parsed, the per-step polls in `parseContent` and `skipBlankRun` go through
`pollErr` (`parserctx.go`). `armBodyPoll` reads the parse context's `Done` once; when it is nil (a context
that can never be cancelled, such as `context.Background()`) `pollErr` returns nil without calling `Err`.
Every other poll, including every poll of a cancellable context, calls `Err`.

## Push Parser

Both push parsers use the `push` package (`push.Parser[T]`): a background goroutine reading a thread-safe stream via
`ParseReader`; `pp.Push(chunk)` / `doc, err := pp.Close()`.

- **XML** (`parser.go` + `push/`) — progressive from the first byte; stream `Read` returns available bytes without
  waiting to fill, context-aware wait (see Context Cancellation)
- **HTML** (`html/html.go` + `push/`) — progressive only AFTER the 1024-byte (or EOF) charset prescan
  (`wrapReaderForHTML`, `html/encoding_reader.go`) and once a streamable encoding is settled; an undeclared
  valid-UTF-8 stream defers to EOF/Close (`deferredLatin1Reader`, bounded by `contentLimit()`, fail-closed at
  the cap)
- `ParseFile` (XML/HTML) opens the file and delegates to `ParseReader` so limits + cancellation apply during the read
- **EBCDIC over a reader** (`parser_document.go` `encEBCDIC` branch) — non-ASCII-compatible; the name is
  recovered by `encoding.ExtractEBCDICEncoding` from a bounded sniff prefix, then STREAM-decoded (not buffered
  whole); `countingReader`/`ebcdicConsumed` feeds the amplification guard the real consumed-byte count. See
  `ParseReader` doc comments.

## HTML Content Bounding (`html/parser.go`, `html/options.go`)

`Parser.MaxContentSize` (`parseConfig.maxContentSize`, effective via `contentLimit()`, 16 MiB default). Two meanings;
rationale at each function:

- **Soft cap (chunkable)**: normal data-state text (`parseCharacters`), raw-text (`parseRawContent`), RCDATA
  (`parseRCDATAContent`), plaintext (`parsePlaintext`) — chunk boundaries never split a rune
  (`clampTextChunkToRune`, `peekRuneToken`); a section over the cap still parses, in multiple chunks
- **Hard cap (indivisible)**: comments/bogus comments/PIs (`parseComment`/`parseBogusComment`/`parsePI`) → `fatalErr`
  wrapping `ErrContentSizeExceeded`
- **Hard cap (tag-level tokens)**: `parseName`/`parseAttrName`/`skipWhitespace` bound `PeekAt` growth against
  `scanTokenLimit()` (floored at 16 MiB so a small `MaxContentSize` never rejects `script`)
- **Leading-whitespace deferral** — `emitCharacters` + `pendingWS`/`deferPendingWS`: significance (`StripBlanks`) +
  implied-`<body>` insertion are decided at the first non-whitespace byte; `pendingWS` bounded by `contentLimit()`,
  fail-closed
- **Char-ref bounding** — `parseCharRefBounded` (shared by normal data + RCDATA): fixed 32-byte name
  lookahead; unresolved-literal / ambiguous-legacy-prefix work charged against the cap;
  `consumeNumericCharRefBounded` (saturating digit run), `parseSaturatedCharRefLiteral` (bounded spool, no
  emit before the resolve-vs-literal-vs-error decision)
- **Surfacing** — `parser.fatalErr` (in-band overruns) and `p.cur.Err()` (deferred-reader `capErr`) both match
  `errors.Is(err, ErrContentSizeExceeded)`; `parseWhileMaxErr` disambiguates exhaustion from a read error via
  `HasByteAt`. Every bounded scanner checks `ctx.Err()` between steps and unwinds without emitting a partial
  node.

## Attribute Default Application

After parsing a start tag (`parser_element.go`): (1) DTD lookup; (2) apply default `xmlns` first — only if the
default namespace was NOT explicitly declared on the same tag; (3) apply default `xmlns:prefix` next — only if
that prefix (incl. reserved `xml`) was NOT explicitly declared; (4) remaining defaults (skip if an explicit
attr exists). Explicit namespace declarations always win over ATTLIST defaults.

`parseAttributeListDecl` (`parser_dtd_attr.go`) registers a default whenever the DefaultDecl kind carries a value
(`attrHasDefaultValue`: a bare default or `#FIXED`), including an empty one, as libxml2 `xmlAddDefAttrs` does for any
non-NULL default. So `x CDATA ""` defaults `x=""`, and an empty `xmlns:p` default meets the same empty-URI check as a
literal `xmlns:p=""`. A reference to an undeclared entity in a default is dropped from the value when it is only a
warning (external subset or PE references present), as libxml2 `xmlParseAttValueInternal` does, so `"&undef;"`
leaves an empty default.

## Recovery Mode / Early Termination

- **RecoverOnError** — on a recoverable error in `parseContent()`: save `recoverErr`, `disableSAX=true`,
  `skipToRecoverPoint()` (advance to next `<`), continue, return partial document + saved error. Applies to
  genuine parse errors only — NOT context cancellation (above).
- **StopParser(ctx)** — finds the innermost parse through the `parserCtx` that `parseDocument` and every
  sub-parse store on the callback context (`getParserCtx`), then sets `stopped=true`, `instate=psEOF`; returns
  the parsed-so-far document + nil error (partial document, unlike cancellation's nil document + context error).

## Key Parser Fluent Method Effects

| Method | Effect |
|--------|--------|
| StripBlanks(true) | keepBlanks=false (discard ignorable whitespace) |
| SubstituteEntities(true) | replaceEntities=true (expand entities inline; external parsed entities replayed as full SAX node subtrees) |
| LoadExternalDTD(true) | loadsubset.Set(DetectIDs) (load external DTD; system IDs resolve relative to the DTD base URI) |
| DefaultDTDAttributes(true) | loadsubset.Set(CompleteAttrs) (apply default attrs) |
| ValidateDTD(true) | validate content models after parse |
| MaxEntityAmplification(-1) | maxAmpl=0 (disable amplification ratio check; 1 GiB hard ceiling still applies) |
| MaxNameLength(-1) / MaxContentModelDepth(-1) | disable the name-length / DTD content-model-depth caps |
| MaxNodeContentSize(-1) | disable the node-content + blank-run caps |
| MaxDepth(-1) | maxElemDepth=0 (disable the element-nesting cap; MaxDepth(0) selects the 256 default) |
| MergeCDATA(true) | deliver CDATA as Characters (not CDataBlock) |
| RecoverOnError(true) | error recovery (continue on errors) |
| IgnoreEncoding(true) | don't use XML decl encoding |
| BlockXXE(true) | reject external entity loads |
| SkipIDs(true) | don't register ID attributes |
