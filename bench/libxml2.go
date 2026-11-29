//go:build cgo && libxml2bench

package bench

/*
#cgo pkg-config: libxml-2.0
#include <libxml/parser.h>
#include <libxml/parserInternals.h>
#include <libxml/tree.h>
#include <libxml/xmlreader.h>
#include <string.h>

// parseAndFree parses XML from memory, frees the document, and returns 0
// on success or -1 on failure. Keeping parse+free in a single C function
// avoids paying ~100ns cgo-crossing overhead twice per iteration.
static int parseAndFree(const char *buf, int len) {
	xmlDocPtr doc = xmlParseMemory(buf, len);
	if (doc == NULL) {
		return -1;
	}
	xmlFreeDoc(doc);
	return 0;
}

static long checkFeatureText(const xmlChar *value, long offset) {
	static const char expected[] = "hello world";
	if (!value) return offset;
	while (*value) {
		if (*value++ != expected[offset % (sizeof(expected) - 1)]) return -1;
		offset++;
	}
	return offset;
}

typedef struct { long text; int check; } featureSaxState;
typedef struct { const char *data; int len; int pos; } featureInput;
static int featureRead(void *v, char *buffer, int len) {
	featureInput *input = v;
	int n = input->len - input->pos;
	if (n > len) n = len;
	if (n > 64) n = 64;
	if (n > 0) { memcpy(buffer, input->data + input->pos, n); input->pos += n; }
	return n;
}
static void featureStart(void *v, const xmlChar *local, const xmlChar *prefix, const xmlChar *uri,
		int nns, const xmlChar **ns, int nattrs, int ndefaulted, const xmlChar **attrs) {}
static void featureEnd(void *v, const xmlChar *local, const xmlChar *prefix, const xmlChar *uri) {}
static void featureCharacters(void *v, const xmlChar *ch, int len) {
	xmlParserCtxtPtr ctx = v;
	featureSaxState *state = ctx->_private;
	if (!state->check || state->text < 0) return;
	static const char expected[] = "hello world";
	for (int i = 0; i < len; i++) {
		if (ch[i] != expected[state->text % (sizeof(expected) - 1)]) { state->text = -1; return; }
		state->text++;
	}
}

// Return the number of verified expanded text bytes, or -1 on failure.
static long parseFeature(const char *buf, int len, int reader, int check) {
	const char *url = NULL;
	const char *encoding = NULL;
	if (reader == 2 || reader == 4) {
		xmlSAXHandlerPtr handler = NULL;
		void *userData = NULL;
		const char *initial = NULL;
		xmlParserCtxtPtr ctx = reader == 2 ? xmlCreateMemoryParserCtxt(buf, len)
			: xmlCreatePushParserCtxt(handler, userData, initial, 0, url);
		if (!ctx) return -1;
		featureSaxState state = {0, check};
		ctx->_private = &state;
		ctx->userData = ctx;
		ctx->sax->startElementNs = featureStart;
		ctx->sax->endElementNs = featureEnd;
		ctx->sax->characters = featureCharacters;
		ctx->sax->cdataBlock = featureCharacters;
		ctx->sax->ignorableWhitespace = featureCharacters;
		xmlCtxtUseOptions(ctx, XML_PARSE_NOENT | XML_PARSE_NONET);
		int status = 0;
		if (reader == 2) {
			status = xmlParseDocument(ctx);
		} else {
			for (int off = 0; off < len && status == 0; off += 64) {
				int n = len - off < 64 ? len - off : 64;
				status = xmlParseChunk(ctx, buf + off, n, 0);
			}
			if (!status) status = xmlParseChunk(ctx, NULL, 0, 1);
		}
		xmlDocPtr doc = ctx->myDoc;
		xmlFreeParserCtxt(ctx);
		if (doc) xmlFreeDoc(doc);
		return status != 0 ? -1 : state.text;
	}
	if (reader) {
		featureInput input = {buf, len, 0};
		xmlTextReaderPtr r = reader == 3
			? xmlReaderForIO(featureRead, NULL, &input, url, encoding, XML_PARSE_NOENT | XML_PARSE_NONET)
			: xmlReaderForMemory(buf, len, url, encoding, XML_PARSE_NOENT | XML_PARSE_NONET);
		if (!r) return -1;
		long text = 0;
		int status;
		while ((status = xmlTextReaderRead(r)) == 1) {
			int type = xmlTextReaderNodeType(r);
			if (check && (type == XML_READER_TYPE_TEXT || type == XML_READER_TYPE_CDATA)) {
				const xmlChar *value = xmlTextReaderConstValue(r);
				text = checkFeatureText(value, text);
				if (text < 0) { xmlFreeTextReader(r); return -1; }
			}
		}
		xmlFreeTextReader(r);
		return status < 0 ? -1 : text;
	}
	xmlDocPtr doc = xmlReadMemory(buf, len, url, encoding, XML_PARSE_NOENT | XML_PARSE_NONET);
	if (!doc) return -1;
	long text = 0;
	if (check) {
		xmlChar *value = xmlNodeGetContent(xmlDocGetRootElement(doc));
		if (value) { text = checkFeatureText(value, 0); xmlFree(value); }
	}
	xmlFreeDoc(doc);
	return text;
}
*/
import "C"

import "unsafe"

// Libxml2Init initializes the libxml2 parser. Call once before benchmarking.
func Libxml2Init() {
	C.xmlInitParser()
}

// Libxml2Cleanup frees libxml2 global state.
func Libxml2Cleanup() {
	C.xmlCleanupParser()
}

// Libxml2ParseAndFree parses XML from a byte slice using libxml2 and
// immediately frees the resulting document. Returns an error if parsing fails.
func Libxml2ParseAndFree(data []byte) bool {
	cBuf := (*C.char)(unsafe.Pointer(&data[0]))
	cLen := C.int(len(data))
	return C.parseAndFree(cBuf, cLen) == 0
}

// Libxml2ParseFeature parses a feature corpus input with mode 0 (DOM), 1
// (reader), 2 (SAX), 3 (64-byte reader) or 4 (64-byte push SAX). With check,
// it verifies and returns the expanded text length; it returns -1 on failure.
func Libxml2ParseFeature(data []byte, mode int, check bool) int64 {
	var checkFlag C.int
	if check {
		checkFlag = 1
	}
	return int64(C.parseFeature((*C.char)(unsafe.Pointer(&data[0])), C.int(len(data)), C.int(mode), checkFlag))
}
