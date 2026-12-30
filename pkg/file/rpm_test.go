package file

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/fleetdm/fleet/v4/orbit/pkg/constant"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/goreleaser/nfpm/v2"
	"github.com/goreleaser/nfpm/v2/files"
	"github.com/goreleaser/nfpm/v2/rpm"
	"github.com/stretchr/testify/require"
)

func TestExtractRPMMetadata(t *testing.T) {
	//
	// Build an RPM package on the fly with nfpm.
	//
	tmpDir := t.TempDir()
	err := os.WriteFile(filepath.Join(tmpDir, "foo.sh"), []byte("#!/bin/sh\n\necho \"Foo!\"\n"), constant.DefaultFileMode)
	require.NoError(t, err)
	contents := files.Contents{
		&files.Content{
			Source:      filepath.Join(tmpDir, "**"),
			Destination: "/",
		},
	}
	postInstallPath := filepath.Join(t.TempDir(), "postinstall.sh")
	err = os.WriteFile(postInstallPath, []byte("#!/bin/sh\n\necho \"Hello world!\"\n"), constant.DefaultFileMode)
	require.NoError(t, err)
	info := &nfpm.Info{
		Name:        "foobar",
		Version:     "1.2.3",
		Description: "Foo bar",
		Arch:        "x86_64",
		Maintainer:  "Fleet Device Management",
		Vendor:      "Fleet Device Management",
		License:     "LICENSE",
		Homepage:    "https://example.com",
		Overridables: nfpm.Overridables{
			Contents: contents,
			Scripts: nfpm.Scripts{
				PostInstall: postInstallPath,
			},
		},
	}
	rpmPath := filepath.Join(t.TempDir(), "foobar.rpm")
	out, err := os.OpenFile(rpmPath, os.O_CREATE|os.O_RDWR, constant.DefaultFileMode)
	require.NoError(t, err)
	t.Cleanup(func() {
		out.Close()
	})
	err = rpm.DefaultRPM.Package(info, out)
	require.NoError(t, err)
	err = out.Close()
	require.NoError(t, err)

	//
	// Test ExtractRPMMetadata with the generated package.
	// Using ExtractInstallerMetadata for broader testing (for a file
	// with rpm extension it will call ExtractRPMMetadata).
	//
	tfr, err := fleet.NewKeepFileReader(rpmPath)
	require.NoError(t, err)
	t.Cleanup(func() { tfr.Close() })
	m, err := ExtractInstallerMetadata(tfr)
	require.NoError(t, err)
	require.Empty(t, m.BundleIdentifier)
	require.Equal(t, "rpm", m.Extension)
	require.Equal(t, "foobar", m.Name)
	require.Equal(t, []string{"foobar"}, m.PackageIDs)
	require.Equal(t, sha256FilePath(t, rpmPath), m.SHASum)
	require.Equal(t, "1.2.3", m.Version)
}

func sha256FilePath(t *testing.T, path string) []byte {
	f, err := os.Open(path)
	require.NoError(t, err)
	t.Cleanup(func() {
		f.Close()
	})
	h := sha256.New()
	_, err = io.Copy(h, f)
	require.NoError(t, err)
	err = f.Close()
	require.NoError(t, err)
	return h.Sum(nil)
}

func TestExtractRPMMetadataInvalid(t *testing.T) {
	lead := make([]byte, rpmLeadSize)
	copy(lead, rpmLeadMagic)
	lead[4] = 3

	intro := func(nindex, size uint32) []byte {
		b := make([]byte, rpmHeaderIntroSize)
		copy(b, rpmHeaderMagic)
		b[3] = 1
		binary.BigEndian.PutUint32(b[8:12], nindex)
		binary.BigEndian.PutUint32(b[12:16], size)
		return b
	}
	entry := func(tag, typ, off, count uint32) []byte {
		b := make([]byte, rpmIndexEntrySize)
		binary.BigEndian.PutUint32(b[0:4], tag)
		binary.BigEndian.PutUint32(b[4:8], typ)
		binary.BigEndian.PutUint32(b[8:12], off)
		binary.BigEndian.PutUint32(b[12:16], count)
		return b
	}
	cat := func(parts ...[]byte) []byte { return bytes.Join(parts, nil) }
	emptySig := intro(0, 0)

	cases := map[string][]byte{
		"empty":               nil,
		"bad lead magic":      make([]byte, rpmLeadSize),
		"truncated sig":       cat(lead, emptySig[:8]),
		"bad header magic":    cat(lead, make([]byte, rpmHeaderIntroSize)),
		"oversized sig store": cat(lead, intro(0, rpmMaxHeaderSize+1)),
		"oversized index":     cat(lead, emptySig, intro(rpmMaxHeaderSize/rpmIndexEntrySize+1, 0)),
		"offset out of range": cat(lead, emptySig, intro(1, 4), entry(rpmTagName, rpmTagTypeString, 4, 1), []byte("foo\x00")),
		"unterminated name":   cat(lead, emptySig, intro(1, 3), entry(rpmTagName, rpmTagTypeString, 0, 1), []byte("foo")),
		"wrong name type":     cat(lead, emptySig, intro(1, 4), entry(rpmTagName, 4, 0, 1), []byte("foo\x00")),
		"truncated store":     cat(lead, emptySig, intro(1, 8), entry(rpmTagName, rpmTagTypeString, 0, 1), []byte("foo\x00")),
	}
	for name, b := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := ExtractRPMMetadata(bytes.NewReader(b))
			require.ErrorIs(t, err, ErrInvalidInstaller)
		})
	}

	// The signature header store is padded to 8 bytes.
	valid := cat(lead, intro(0, 3), []byte("sig\x00\x00\x00\x00\x00"),
		intro(2, 10), entry(rpmTagName, rpmTagTypeString, 0, 1), entry(rpmTagVersion, rpmTagTypeString, 4, 1),
		[]byte("foo\x001.2.3\x00"), []byte("payload"))
	m, err := ExtractRPMMetadata(bytes.NewReader(valid))
	require.NoError(t, err)
	require.Equal(t, "foo", m.Name)
	require.Equal(t, "1.2.3", m.Version)
}
