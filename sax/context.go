package sax

import (
	"context"

	"github.com/lestrrat-go/helium/internal/saxctx"
)

// WithDocumentLocator stores a DocumentLocator in the returned context.
func WithDocumentLocator(ctx context.Context, loc DocumentLocator) context.Context {
	v := &saxctx.Values{Locator: loc}
	if prev := saxctx.Get(ctx); prev != nil {
		v.Parser = prev.Parser
	}
	return saxctx.WithValues(ctx, v)
}

// GetDocumentLocator retrieves the DocumentLocator from ctx. Returns nil if none is set.
func GetDocumentLocator(ctx context.Context) DocumentLocator {
	if ctx == nil {
		return nil
	}
	v := saxctx.Get(ctx)
	if v == nil {
		return nil
	}
	loc, _ := v.Locator.(DocumentLocator)
	return loc
}
