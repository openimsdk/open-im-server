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
		"short":                       "你好",
		"ascii":                       strings.Repeat("a", 1000),
		"character across the buffer": strings.Repeat("中", 256),
		"several buffers":             strings.Repeat("中", 5000),
		"four byte characters":        "a" + strings.Repeat("😀", 700),
		"mixed":                       "你好" + strings.Repeat("a", 251) + "完",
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
	got, err := readUTF8(t, io.MultiReader(strings.NewReader("你好"), iotest.ErrReader(broken)))
	assert.ErrorIs(t, err, broken)
	assert.Equal(t, "你好", got)

	got, err = readUTF8(t, strings.NewReader("你好"+"中"[:2]))
	assert.Error(t, err)
	assert.NotErrorIs(t, err, io.EOF, "a truncated character is not a normal end")
	assert.Equal(t, "你好", got)

	got, err = readUTF8(t, io.MultiReader(strings.NewReader("你好\xff"), strings.NewReader(strings.Repeat("a", 5000))))
	assert.Error(t, err)
	assert.NotErrorIs(t, err, io.EOF)
	assert.Equal(t, "你好", got)
}
