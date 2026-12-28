package packaging

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/fleetdm/fleet/v4/orbit/pkg/constant"
	"github.com/fleetdm/fleet/v4/orbit/pkg/packaging/ppkg"
	"github.com/fleetdm/fleet/v4/orbit/pkg/zerotouch/unattend"
)

// WindowsZeroTouchWritesMSI keeps fleetctl 5.1.0's zero-touch output next to the folder: the .msi as before, named by
// --outfile, and the folder named after it. Off, the folder replaces the .msi and --outfile names the folder. Turning it on
// also needs the changes file, the --zero-touch usage and fleetctl's success message rewritten. A var so tests cover both.
var WindowsZeroTouchWritesMSI = false

// The zero-touch folder's files.
const (
	windowsZeroTouchPackageFile = "fleet-zero-touch.ppkg"
	windowsZeroTouchAnswerFile  = "Unattend.xml"
	windowsZeroTouchScriptFile  = "easy-install.cmd"
)

// windowsZeroTouchSetupGroup is the setup account's group in the first-boot answer file, as in the zero-touch guide.
const windowsZeroTouchSetupGroup = "Administrators"

// BuildWindowsZeroTouch writes the zero-touch folder: a provisioning package that installs fleetd, the answer file for Windows
// setup, and a script that copies both onto a device from WinPE. It returns the folder's path. Files already in the folder are
// kept, apart from the ones it writes.
func BuildWindowsZeroTouch(opt Options) (string, error) {
	if opt.Architecture == "" {
		opt.Architecture = ArchAmd64
	}
	folder, msiPath, err := windowsZeroTouchPaths(opt)
	if err != nil {
		return "", err
	}
	tmpDir, err := os.MkdirTemp("", "fleet-zero-touch")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmpDir)

	built, err := buildMSI(opt, filepath.Join(tmpDir, "fleetd.msi"))
	if err != nil {
		return "", err
	}
	msi, err := os.ReadFile(built)
	if err != nil {
		return "", err
	}
	if err := writeWindowsZeroTouchFolder(folder, msi, opt.Architecture); err != nil {
		return "", err
	}
	if msiPath != "" {
		if err := replaceFile(msiPath, bytesWriter(msi)); err != nil {
			return "", fmt.Errorf("write msi: %w", err)
		}
	}
	return folder, nil
}

// windowsZeroTouchPaths returns the zero-touch folder and, when the .msi is also written, its path. The folder is named like
// the .msi, without the extension. It fails when a file that isn't a folder is in the way, before the .msi is built.
func windowsZeroTouchPaths(opt Options) (folder, msiPath string, err error) {
	switch {
	case WindowsZeroTouchWritesMSI:
		msiPath = filepath.Clean(msiFilename(opt))
		folder = strings.TrimSuffix(msiPath, ".msi")
	case opt.CustomOutfile != "":
		folder = filepath.Clean(opt.CustomOutfile)
	default:
		folder = strings.TrimSuffix(msiFilename(opt), ".msi")
	}
	if opt.NativeTooling {
		folder = filepath.Join("build", folder)
		if msiPath != "" {
			msiPath = filepath.Join("build", msiPath)
		}
	}
	switch info, err := os.Stat(folder); {
	case err == nil && !info.IsDir():
		return "", "", fmt.Errorf("%s already exists and isn't a folder", folder)
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return "", "", err
	}
	return folder, msiPath, nil
}

// replaceFile writes a new file and renames it over path, so it never writes through an existing file's mode or a link's
// target, and a failed write leaves no partial file.
func replaceFile(path string, write func(io.Writer) error) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	err = write(f)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}

func bytesWriter(b []byte) func(io.Writer) error {
	return func(w io.Writer) error {
		_, err := w.Write(b)
		return err
	}
}

func writeWindowsZeroTouchFolder(folder string, msi []byte, arch string) error {
	password, err := unattend.NewPassword()
	if err != nil {
		return fmt.Errorf("generate setup account password: %w", err)
	}
	answerFile, err := unattend.File{Arch: arch, Password: password, Group: windowsZeroTouchSetupGroup}.Bytes()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(folder, constant.DefaultDirMode); err != nil {
		return fmt.Errorf("create zero-touch folder: %w", err)
	}
	writePackage := func(w io.Writer) error { return ppkg.WriteMSIInstaller(w, msi) }
	if err := replaceFile(filepath.Join(folder, windowsZeroTouchPackageFile), writePackage); err != nil {
		return fmt.Errorf("write %s: %w", windowsZeroTouchPackageFile, err)
	}
	if err := replaceFile(filepath.Join(folder, windowsZeroTouchAnswerFile), bytesWriter(answerFile)); err != nil {
		return fmt.Errorf("write %s: %w", windowsZeroTouchAnswerFile, err)
	}
	script, err := windowsZeroTouchScript(arch)
	if err != nil {
		return err
	}
	if err := replaceFile(filepath.Join(folder, windowsZeroTouchScriptFile), bytesWriter(script)); err != nil {
		return fmt.Errorf("write %s: %w", windowsZeroTouchScriptFile, err)
	}
	return nil
}
