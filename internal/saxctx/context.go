// Package saxctx carries parser state and the public SAX locator independently.
package saxctx

import "context"

type key struct{}

// Values holds the parser and locator associated with a callback.
type Values struct {
	Parser  any
	Locator any
}

// Get returns the values in ctx, or nil when ctx has none.
func Get(ctx context.Context) *Values {
	if ctx == nil {
		return nil
	}
	v, _ := ctx.Value(key{}).(*Values)
	return v
}

// WithValues associates v with ctx. The caller must not mutate v afterward.
func WithValues(ctx context.Context, v *Values) context.Context {
	return context.WithValue(ctx, key{}, v)
}
