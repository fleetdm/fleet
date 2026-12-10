package file

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

const (
	rpmLeadSize        = 96
	rpmMaxHeaderSize   = 32 << 20
	rpmTagName         = 1000
	rpmTagVersion      = 1001
	rpmTagTypeString   = 6
	rpmIndexEntrySize  = 16
	rpmHeaderIntroSize = 16
)

var (
	rpmLeadMagic   = []byte{0xED, 0xAB, 0xEE, 0xDB}
	rpmHeaderMagic = []byte{0x8E, 0xAD, 0xE8}
)

func ExtractRPMMetadata(r io.Reader) (*InstallerMetadata, error) {
	h := sha256.New()
	r = io.TeeReader(r, h)

	name, version, err := readRPMNameVersion(r)
	if err != nil {
		return nil, fmt.Errorf("read headers: %w", err)
	}
	// r is now positioned at the RPM payload.

	// Ensure the whole file is read to get the correct hash
	if _, err := io.Copy(io.Discard, r); err != nil {
		return nil, fmt.Errorf("read all RPM content: %w", err)
	}

	return &InstallerMetadata{
		Name:       name,
		Version:    version,
		SHASum:     h.Sum(nil),
		PackageIDs: []string{name},
	}, nil
}

// readRPMNameVersion parses the lead, skips the signature header and returns
// the name and version tags from the main header, leaving r at the payload.
// See https://rpm-software-management.github.io/rpm/manual/format_v4.html.
func readRPMNameVersion(r io.Reader) (name, version string, err error) {
	lead := make([]byte, rpmLeadSize)
	if _, err := io.ReadFull(r, lead); err != nil {
		return "", "", fmt.Errorf("read lead: %w", err)
	}
	if !bytes.Equal(lead[:4], rpmLeadMagic) {
		return "", "", errors.New("not an rpm file")
	}
	if major := lead[4]; major < 3 || major > 4 {
		return "", "", fmt.Errorf("unsupported rpm version: %d", major)
	}

	// The signature header is padded to an 8-byte boundary.
	nindex, size, err := readRPMHeaderIntro(r)
	if err != nil {
		return "", "", fmt.Errorf("signature header: %w", err)
	}
	skip := nindex*rpmIndexEntrySize + size + (8-size%8)%8
	if _, err := io.CopyN(io.Discard, r, skip); err != nil {
		return "", "", fmt.Errorf("skip signature header: %w", err)
	}

	nindex, size, err = readRPMHeaderIntro(r)
	if err != nil {
		return "", "", fmt.Errorf("main header: %w", err)
	}
	index := make([]byte, nindex*rpmIndexEntrySize)
	if _, err := io.ReadFull(r, index); err != nil {
		return "", "", fmt.Errorf("read main header index: %w", err)
	}
	store := make([]byte, size)
	if _, err := io.ReadFull(r, store); err != nil {
		return "", "", fmt.Errorf("read main header store: %w", err)
	}

	for i := 0; i < len(index); i += rpmIndexEntrySize {
		e := index[i : i+rpmIndexEntrySize]
		tag := binary.BigEndian.Uint32(e[0:4])
		if tag != rpmTagName && tag != rpmTagVersion {
			continue
		}
		if typ := binary.BigEndian.Uint32(e[4:8]); typ != rpmTagTypeString {
			return "", "", fmt.Errorf("tag %d has unexpected type %d", tag, typ)
		}
		off := int64(binary.BigEndian.Uint32(e[8:12]))
		if off >= size {
			return "", "", fmt.Errorf("tag %d offset out of range", tag)
		}
		end := bytes.IndexByte(store[off:], 0)
		if end < 0 {
			return "", "", fmt.Errorf("tag %d value is not terminated", tag)
		}
		if tag == rpmTagName {
			name = string(store[off : off+int64(end)])
		} else {
			version = string(store[off : off+int64(end)])
		}
	}
	return name, version, nil
}

func readRPMHeaderIntro(r io.Reader) (nindex, size int64, err error) {
	intro := make([]byte, rpmHeaderIntroSize)
	if _, err := io.ReadFull(r, intro); err != nil {
		return 0, 0, err
	}
	if !bytes.Equal(intro[:3], rpmHeaderMagic) {
		return 0, 0, errors.New("bad header magic")
	}
	nindex = int64(binary.BigEndian.Uint32(intro[8:12]))
	size = int64(binary.BigEndian.Uint32(intro[12:16]))
	if size > rpmMaxHeaderSize || nindex*rpmIndexEntrySize > rpmMaxHeaderSize {
		return 0, 0, fmt.Errorf("header exceeds the maximum size of %d bytes", rpmMaxHeaderSize)
	}
	return nindex, size, nil
}
