package file

import (
	"bytes"
	"fmt"
	"io"
	"testing"

	"github.com/stretchr/testify/require"
)

type arTestMember struct {
	name string
	body []byte
}

func arArchive(t *testing.T, members []arTestMember) []byte {
	t.Helper()
	var buf bytes.Buffer
	buf.WriteString(arMagic)
	for _, m := range members {
		_, err := fmt.Fprintf(&buf, "%-16s%-12d%-6d%-6d%-8o%-10d`\n", m.name, 0, 0, 0, 0o644, len(m.body))
		require.NoError(t, err)
		buf.Write(m.body)
		if len(m.body)%2 == 1 {
			buf.WriteByte('\n')
		}
	}
	return buf.Bytes()
}

func TestARReader(t *testing.T) {
	archive := arArchive(t, []arTestMember{
		{"odd", []byte("abc")},
		{"skipped", []byte("not read")},
		{"even", []byte("wxyz")},
	})

	rr := newARReader(bytes.NewReader(archive))
	hdr, err := rr.Next()
	require.NoError(t, err)
	require.Equal(t, "odd", hdr.Name)
	b, err := io.ReadAll(rr)
	require.NoError(t, err)
	require.Equal(t, "abc", string(b))

	hdr, err = rr.Next()
	require.NoError(t, err)
	require.Equal(t, "skipped", hdr.Name)

	hdr, err = rr.Next()
	require.NoError(t, err)
	require.Equal(t, "even", hdr.Name)
	b, err = io.ReadAll(rr)
	require.NoError(t, err)
	require.Equal(t, "wxyz", string(b))

	_, err = rr.Next()
	require.ErrorIs(t, err, io.EOF)
}

func TestARReaderInvalid(t *testing.T) {
	valid := arArchive(t, []arTestMember{{"member", []byte("data")}})

	cases := map[string][]byte{
		"bad magic":     []byte("!<arc>\n" + string(valid[8:])),
		"negative size": bytes.Replace(valid, []byte("4         `\n"), []byte("-4        `\n"), 1),
		"bad size":      bytes.Replace(valid, []byte("4         `\n"), []byte("4x        `\n"), 1),
		"bad trailer":   bytes.Replace(valid, []byte("`\n"), []byte("``"), 1),
		"short header":  valid[:len(arMagic)+10],
	}
	for name, archive := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := newARReader(bytes.NewReader(archive)).Next()
			require.ErrorIs(t, err, ErrInvalidInstaller)
		})
	}

	t.Run("truncated member", func(t *testing.T) {
		rr := newARReader(bytes.NewReader(valid[:len(valid)-2]))
		_, err := rr.Next()
		require.NoError(t, err)
		_, err = io.ReadAll(rr)
		require.ErrorIs(t, err, ErrInvalidInstaller)
		require.ErrorIs(t, err, io.ErrUnexpectedEOF)
	})

	t.Run("truncated deb member", func(t *testing.T) {
		deb := arArchive(t, []arTestMember{{"debian-binary", []byte("2.0\n")}})
		_, err := ExtractDebMetadata(bytes.NewReader(deb[:len(deb)-2]))
		require.ErrorIs(t, err, ErrInvalidInstaller)
	})

	t.Run("negative size deb does not panic", func(t *testing.T) {
		deb := bytes.Replace(valid, []byte("4         `\n"), []byte("-4        `\n"), 1)
		_, err := ExtractDebMetadata(bytes.NewReader(deb))
		require.ErrorIs(t, err, ErrInvalidInstaller)
	})
}
