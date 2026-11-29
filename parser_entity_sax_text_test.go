package helium_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/lestrrat-go/helium"
	"github.com/lestrrat-go/helium/sax"
	"github.com/stretchr/testify/require"
)

func TestSAXEntityNamesAcrossReaderBoundaries(t *testing.T) {
	for _, name := range []string{"short", "é", "under_score-9"} {
		t.Run(name, func(t *testing.T) {
			input := `<!DOCTYPE root [<!ENTITY ` + name + ` "value">]><root>&` + name + `;&` + name + `;</root>`
			var events [2]bytes.Buffer
			for i := range events {
				p := helium.NewParser().SAXHandler(newEventEmitter(&events[i])).SubstituteEntities(true)
				var err error
				if i == 0 {
					_, err = p.Parse(t.Context(), []byte(input))
				} else {
					_, err = p.ParseReader(t.Context(), iotest.OneByteReader(strings.NewReader(input)))
				}
				require.NoError(t, err)
			}
			require.Equal(t, events[0].String(), events[1].String())
		})
	}
}

// Recovery takes the general scanner path, giving the simple-text path the
// same SAX events to compare against for each valid replacement.
func TestSAXEntityTextEvents(t *testing.T) {
	for _, replacement := range []string{"hello earth", "  text  ", "  ", "line&#10;two", "<inner>hello</inner>", "&inner;"} {
		t.Run(replacement, func(t *testing.T) {
			input := `<!DOCTYPE root [<!ENTITY inner "hello"><!ENTITY e "` + replacement + `">]><root>&e;&e;</root>`
			var events [2]bytes.Buffer
			for i := range events {
				p := helium.NewParser().SAXHandler(newEventEmitter(&events[i])).SubstituteEntities(true).RecoverOnError(i == 1)
				_, err := p.Parse(t.Context(), []byte(input))
				require.NoError(t, err)
			}
			require.Equal(t, events[1].String(), events[0].String())
		})
	}
}

type entityCharacterRecorder struct {
	sax.SAX2Handler
	texts    []string
	locators []sax.DocumentLocator
	stop     bool
	fail     error
	cancel   context.CancelFunc
}

func (h *entityCharacterRecorder) Characters(ctx context.Context, data []byte) error {
	h.texts = append(h.texts, string(data))
	h.locators = append(h.locators, sax.GetDocumentLocator(ctx))
	if len(data) != 0 {
		data[0] = 'X'
	}
	if h.stop {
		helium.StopParser(ctx)
	}
	if h.cancel != nil {
		h.cancel()
	}
	return h.fail
}

func TestSAXEntityTextCallbackCancel(t *testing.T) {
	input := `<!DOCTYPE root [<!ENTITY e "hello earth">]><root>&e;</root>`
	for _, recover := range []bool{false, true} {
		ctx, cancel := context.WithCancel(t.Context())
		h := &entityCharacterRecorder{SAX2Handler: newEventEmitter(&strings.Builder{}), cancel: cancel}
		_, err := helium.NewParser().SAXHandler(h).SubstituteEntities(true).RecoverOnError(recover).Parse(ctx, []byte(input))
		cancel()
		require.ErrorIs(t, err, context.Canceled)
	}
}

func TestSAXEntityTextCallbackError(t *testing.T) {
	input := `<!DOCTYPE root [<!ENTITY e "hello earth">]><root>&e;</root>`
	want := errors.New("callback failed")
	var messages [2]string
	for i, size := range []int{0, 1} {
		h := &entityCharacterRecorder{SAX2Handler: newEventEmitter(&strings.Builder{}), fail: want}
		_, err := helium.NewParser().SAXHandler(h).SubstituteEntities(true).CharBufferSize(size).Parse(t.Context(), []byte(input))
		require.ErrorIs(t, err, want)
		messages[i] = err.Error()
	}
	require.Equal(t, messages[1], messages[0])
}

func TestSAXEntityTextCallback(t *testing.T) {
	input := `<!DOCTYPE root [<!ENTITY e "hello earth">]><root>&e;&e;</root>`
	for _, stop := range []bool{false, true} {
		h := &entityCharacterRecorder{SAX2Handler: newEventEmitter(&strings.Builder{}), stop: stop}
		_, err := helium.NewParser().SAXHandler(h).SubstituteEntities(true).Parse(t.Context(), []byte(input))
		require.NoError(t, err)
		if stop {
			require.Equal(t, []string{"hello earth"}, h.texts)
		} else {
			require.Equal(t, []string{"hello earth", "hello earth"}, h.texts)
		}
		for _, loc := range h.locators {
			require.Equal(t, 1, loc.LineNumber())
			require.Equal(t, 12, loc.ColumnNumber())
		}
	}
}
