package api

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// readUTF8 reads like PutStreamMsg: with a buffer of 256 bytes, sending every piece as its own packet.
func readUTF8(t *testing.T, r io.Reader) (string, error) {
	t.Helper()
	var out bytes.Buffer
	body, buf := NewUTF8Reader(r), make([]byte, 256)
	for {
		n, err := body.Read(buf)
		require.True(t, utf8.Valid(buf[:n]), "a packet must not split a character")
		out.Write(buf[:n])
		if err != nil {
			return out.String(), err
		}
	}
}

func TestUTF8Reader_ReturnsTheWholeBody(t *testing.T) {
	for name, body := range map[string]string{
		"empty":                       "",
		"short":                       "\u4f60\u597d",
		"ascii":                       strings.Repeat("a", 1000),
		"character across the buffer": strings.Repeat("\u4e2d", 256),
		"several buffers":             strings.Repeat("\u4e2d", 5000),
		"four byte characters":        "a" + strings.Repeat("\U0001f600", 700),
		"mixed":                       "\u4f60\u597d" + strings.Repeat("a", 251) + "\u5b8c",
	} {
		t.Run(name, func(t *testing.T) {
			for _, r := range []io.Reader{
				strings.NewReader(body),
				iotest.OneByteReader(strings.NewReader(body)),
				iotest.DataErrReader(strings.NewReader(body)),
			} {
				got, err := readUTF8(t, r)
				assert.ErrorIs(t, err, io.EOF)
				assert.True(t, got == body, "%d of %d bytes were returned", len(got), len(body))
			}
		})
	}
}

func TestUTF8Reader_Errors(t *testing.T) {
	broken := errors.New("connection reset")
	got, err := readUTF8(t, io.MultiReader(strings.NewReader("\u4f60\u597d"), iotest.ErrReader(broken)))
	assert.ErrorIs(t, err, broken)
	assert.Equal(t, "\u4f60\u597d", got)

	got, err = readUTF8(t, strings.NewReader("\u4f60\u597d"+"\u4e2d"[:2]))
	assert.Error(t, err)
	assert.NotErrorIs(t, err, io.EOF, "a truncated character is not a normal end")
	assert.Equal(t, "\u4f60\u597d", got)

	got, err = readUTF8(t, io.MultiReader(strings.NewReader("\u4f60\u597d\xff"), strings.NewReader(strings.Repeat("a", 5000))))
	assert.Error(t, err)
	assert.NotErrorIs(t, err, io.EOF)
	assert.Equal(t, "\u4f60\u597d", got)
}
