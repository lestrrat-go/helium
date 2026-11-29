//go:build cgo && libxml2bench

package bench_test

import (
	"strings"
	"testing"

	"github.com/lestrrat-go/helium/bench"
)

func BenchmarkLibxml2Features(b *testing.B) {
	bench.Libxml2Init()
	for _, tc := range featureCases() {
		data := []byte(tc.prefix + strings.Repeat(tc.item, featureItemCount) + tc.suffix)
		for _, mode := range []struct {
			name string
			kind int
		}{{"dom", 0}, {"reader", 1}, {"sax", 2}, {"reader-64", 3}, {"sax-64", 4}} {
			b.Run(tc.name+"/"+mode.name, func(b *testing.B) {
				got := bench.Libxml2ParseFeature(data, mode.kind, true)
				if want := int64(featureItemCount * len(tc.text)); got != want {
					b.Fatalf("text bytes: got %d, want %d", got, want)
				}
				b.SetBytes(int64(len(data)))
				b.ReportAllocs()
				for b.Loop() {
					if bench.Libxml2ParseFeature(data, mode.kind, false) < 0 {
						b.Fatal("libxml2 parse failed")
					}
				}
			})
		}
	}
}

func BenchmarkLibxml2Parse(b *testing.B) {
	loadCorpus(b)

	bench.Libxml2Init()
	b.Cleanup(bench.Libxml2Cleanup)

	for _, tc := range corpus {
		data := *tc.data
		b.Run(tc.name, func(b *testing.B) {
			b.SetBytes(int64(len(data)))
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				if !bench.Libxml2ParseAndFree(data) {
					b.Fatal("xmlParseMemory failed")
				}
			}
		})
	}
}
