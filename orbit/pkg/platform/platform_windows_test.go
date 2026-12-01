//go:build windows
// +build windows

package platform

import (
	"io"
	"os"
	"path/filepath"
	"testing"
	"unsafe"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

func TestUUIDNotPresent(t *testing.T) {
	uuidBytes := []byte{0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00}
	_, err := isValidUUID(uuidBytes)

	assert.NotNil(t, err, "UUID not present: ")
}

func TestUUIDNotSet(t *testing.T) {
	uuidBytes := []byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}
	_, err := isValidUUID(uuidBytes)

	assert.NotNil(t, err, "UUID not set: ")
}

func TestUUIDInvalidSize(t *testing.T) {
	uuidBytes := []byte{0x11, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}
	_, err := isValidUUID(uuidBytes)

	assert.NotNil(t, err, "UUID validation size: ")
}

func TestUUIDValid(t *testing.T) {
	uuidBytes := []byte{0x11, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0x00, 0x00, 0x00, 0x00}
	_, err := isValidUUID(uuidBytes)

	assert.Nil(t, err, "UUID validation error: ")
}

func TestUUIDStringsIncludedInSectionPayload(t *testing.T) {
	payloadWithUUIDAndStrings := []byte{0x11, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0x00, 0x00, 0x00, 0x00, 0x73, 0x6d, 0x62, 0x69, 0x6f, 0x73, 0x00}
	_, err := isValidUUID(payloadWithUUIDAndStrings)

	assert.Nil(t, err, "UUID validation error: ")
}

func TestChmodRestrictFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "restricted.txt")
	require.NoError(t, os.WriteFile(path, []byte("contents"), 0o600))
	require.NoError(t, ChmodRestrictFile(path))
	requireRestricted(t, path)
}

func TestCreateRestrictedFile(t *testing.T) {
	for _, existing := range []string{"", "an older, longer value"} {
		path := filepath.Join(t.TempDir(), "secret.txt")
		if existing != "" {
			require.NoError(t, os.WriteFile(path, []byte(existing), 0o600))
		}
		f, err := CreateRestrictedFile(path)
		require.NoError(t, err)
		_, err = os.Open(path)
		require.ErrorIs(t, err, windows.ERROR_SHARING_VIOLATION, "no other open while the file is being written")
		_, err = f.WriteString("new")
		require.NoError(t, err)
		require.NoError(t, f.Close())

		requireRestricted(t, path)
		got, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.Equal(t, "new", string(got))
	}

	t.Run("open handle", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "secret.txt")
		require.NoError(t, os.WriteFile(path, []byte("old"), 0o600))
		reader, err := os.Open(path)
		require.NoError(t, err)
		defer reader.Close()

		_, err = CreateRestrictedFile(path)
		require.ErrorIs(t, err, windows.ERROR_SHARING_VIOLATION)
		got, err := io.ReadAll(reader)
		require.NoError(t, err)
		assert.Equal(t, "old", string(got))
	})

	t.Run("mapped file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "secret.txt")
		require.NoError(t, os.WriteFile(path, []byte("old"), 0o600))
		reader, err := os.Open(path)
		require.NoError(t, err)
		mapping, err := windows.CreateFileMapping(windows.Handle(reader.Fd()), nil, windows.PAGE_READONLY, 0, 0, nil)
		require.NoError(t, err)
		addr, err := windows.MapViewOfFile(mapping, windows.FILE_MAP_READ, 0, 0, 0)
		require.NoError(t, err)
		defer windows.UnmapViewOfFile(addr) //nolint:errcheck
		// Only the view is left: no handle to the file or the mapping.
		require.NoError(t, windows.CloseHandle(mapping))
		require.NoError(t, reader.Close())

		_, err = CreateRestrictedFile(path)
		require.ErrorIs(t, err, windows.ERROR_USER_MAPPED_FILE)
		got, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.Equal(t, "old", string(got))
	})
}

// requireRestricted asserts the DACL ChmodRestrictFile sets: protected, with access only for SYSTEM and Administrators.
func requireRestricted(t *testing.T, path string) {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	require.NoError(t, err)
	control, _, err := sd.Control()
	require.NoError(t, err)
	assert.NotZero(t, control&windows.SE_DACL_PROTECTED, "DACL must not inherit from the parent directory")

	dacl, _, err := sd.DACL()
	require.NoError(t, err)
	require.NotNil(t, dacl)
	var granted []string
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		require.NoError(t, windows.GetAce(dacl, i, &ace))
		if ace.Mask == 0 {
			continue
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart)) //nolint:gosec // G103: the ACE stores its SID inline.
		granted = append(granted, sid.String())
		assert.True(t, sid.IsWellKnown(windows.WinLocalSystemSid) || sid.IsWellKnown(windows.WinBuiltinAdministratorsSid),
			"unexpected access granted to %s", sid.String())
	}
	assert.Len(t, granted, 2)
}
