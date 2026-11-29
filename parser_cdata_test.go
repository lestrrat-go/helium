package helium_test

import (
	"context"
	"testing"

	"github.com/lestrrat-go/helium"
	"github.com/lestrrat-go/helium/sax"
	"github.com/stretchr/testify/require"
)

func TestCDATAContentOwnership(t *testing.T) {
	input := []byte(`<root><![CDATA[first]]><![CDATA[second]]></root>`)
	doc, err := helium.NewParser().Parse(t.Context(), input)
	require.NoError(t, err)
	defer doc.Free()
	first, ok := doc.DocumentElement().FirstChild().(*helium.CDATASection)
	require.True(t, ok)
	second, ok := first.NextSibling().(*helium.CDATASection)
	require.True(t, ok)
	require.NoError(t, first.AppendText([]byte("!")))
	require.Equal(t, "first!", string(first.Content()))
	require.Equal(t, "second", string(second.Content()))

	var blocks [][]byte
	h := sax.New()
	h.SetOnCDataBlock(sax.CDataBlockFunc(func(_ context.Context, data []byte) error {
		blocks = append(blocks, data)
		return nil
	}))
	_, err = helium.NewParser().SAXHandler(h).Parse(t.Context(), input)
	require.NoError(t, err)
	require.Len(t, blocks, 2)
	require.Equal(t, "first", string(blocks[0]))
	require.Equal(t, "second", string(blocks[1]))
	blocks[0][0] = 'F'
	require.Equal(t, "second", string(blocks[1]))
}
