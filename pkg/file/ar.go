package file

import (
	"bytes"
	"fmt"
	"io"
	"strconv"
	"strings"
)

const (
	arMagic      = "!<arch>\n"
	arHeaderSize = 60
)

// arReader reads the members of a Unix ar archive (the container of .deb
// files). It replaces github.com/blakesmith/ar, which is unmaintained and
// panics on a negative member size (GO-2026-6905).
type arReader struct {
	r         io.Reader
	started   bool
	remaining int64 // unread bytes of the current member
	pad       int64 // padding byte after the current member, if any
}

type arHeader struct {
	Name string
	Size int64
}

func newARReader(r io.Reader) *arReader {
	return &arReader{r: r}
}

// Next advances to the next member, skipping any unread data of the current
// one. It returns io.EOF at the end of the archive.
func (a *arReader) Next() (*arHeader, error) {
	if !a.started {
		magic := make([]byte, len(arMagic))
		if _, err := io.ReadFull(a.r, magic); err != nil {
			return nil, fmt.Errorf("read ar magic: %w", truncated(err))
		}
		if string(magic) != arMagic {
			return nil, fmt.Errorf("%w: not an ar archive", ErrInvalidInstaller)
		}
		a.started = true
	}

	if a.remaining > 0 {
		if _, err := io.CopyN(io.Discard, a.r, a.remaining); err != nil {
			return nil, truncated(err)
		}
		a.remaining = 0
	}
	if a.pad > 0 {
		a.pad = 0
		// A missing trailing pad byte just means the archive ended.
		if _, err := io.CopyN(io.Discard, a.r, 1); err != nil {
			return nil, err
		}
	}

	buf := make([]byte, arHeaderSize)
	if _, err := io.ReadFull(a.r, buf); err != nil {
		if err == io.EOF {
			return nil, io.EOF
		}
		return nil, fmt.Errorf("read ar header: %w", truncated(err))
	}
	if !bytes.Equal(buf[58:60], []byte("`\n")) {
		return nil, fmt.Errorf("%w: invalid ar header", ErrInvalidInstaller)
	}
	size, err := strconv.ParseInt(strings.TrimSpace(string(buf[48:58])), 10, 64)
	if err != nil || size < 0 {
		return nil, fmt.Errorf("%w: invalid ar member size %q", ErrInvalidInstaller, buf[48:58])
	}

	a.remaining = size
	a.pad = size % 2
	return &arHeader{
		Name: strings.TrimRight(string(buf[0:16]), " "),
		Size: size,
	}, nil
}

// Read reads from the current member.
func (a *arReader) Read(p []byte) (int, error) {
	if a.remaining <= 0 {
		return 0, io.EOF
	}
	if int64(len(p)) > a.remaining {
		p = p[:a.remaining]
	}
	n, err := a.r.Read(p)
	a.remaining -= int64(n)
	if err == io.EOF && a.remaining > 0 {
		err = truncated(err)
	}
	return n, err
}

// truncated marks an archive that ends early as an invalid installer, leaving
// other read errors as they are.
func truncated(err error) error {
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		return fmt.Errorf("%w: truncated archive: %w", ErrInvalidInstaller, io.ErrUnexpectedEOF)
	}
	return err
}
