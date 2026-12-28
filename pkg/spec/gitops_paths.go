package spec

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf8"

	"github.com/bmatcuk/doublestar/v4"
)

var (
	errOutsideGitOpsRoot = errors.New("path is outside the GitOps root directory")
	errInsideGitDir      = errors.New("path is inside a .git directory")
	errNoGitOpsRoot      = errors.New("no GitOps root directory")
)

// physicalAbs is filepath.Abs, except that it names the file the OS opens for a relative path. On Unix, that starts from the
// real working directory, while filepath.Abs trusts $PWD, which can contain a symlink. Windows has no such difference.
func physicalAbs(path string) (string, error) {
	if filepath.IsAbs(path) || runtime.GOOS == "windows" {
		return filepath.Abs(path)
	}
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	if wd, err = filepath.EvalSymlinks(wd); err != nil {
		return "", err
	}
	return filepath.Join(wd, path), nil
}

// dirContainsPath reports whether path is dir or is below it. Both must be absolute and clean.
func dirContainsPath(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && filepath.IsLocal(rel)
}

func isFilesystemRoot(dir string) bool {
	return filepath.Dir(dir) == dir
}

// isSameOrAbove reports whether dir is path or one of its parents. It compares the directories instead of their names, which
// can differ in letter case or have symlinks.
func isSameOrAbove(dir, path string) bool {
	dirInfo, err := os.Stat(dir)
	if err != nil {
		return false
	}
	for {
		if info, err := os.Stat(path); err == nil && os.SameFile(info, dirInfo) {
			return true
		}
		if isFilesystemRoot(path) {
			return false
		}
		path = filepath.Dir(path)
	}
}

// canBeGitOpsRoot reports whether dir is safe to use as the root: not the filesystem root, the user's home directory or a
// directory that contains it.
func canBeGitOpsRoot(dir string) bool {
	if isFilesystemRoot(dir) {
		return false
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return true
	}
	if realHome, err := filepath.EvalSymlinks(home); err == nil {
		home = realHome
	}
	return !isSameOrAbove(dir, home)
}

// FindGitOpsRoot returns the directory that file paths in GitOps files must stay inside, given the directories of all the
// files in a run: the working directory if it contains them, or else their closest common directory. It returns "" if neither
// is safe to pick.
//
// It doesn't follow symlinks in dirs, because a symlink committed to the repo could then widen the root.
func FindGitOpsRoot(dirs []string) (string, error) {
	if len(dirs) == 0 {
		return "", nil
	}

	wd, err := physicalAbs("")
	if err != nil {
		return "", fmt.Errorf("finding the GitOps root directory: %w", err)
	}
	wdContainsAll := true
	var common string
	for i, dir := range dirs {
		abs, err := physicalAbs(dir)
		if err != nil {
			return "", fmt.Errorf("finding the GitOps root directory: %w", err)
		}
		wdContainsAll = wdContainsAll && isSameOrAbove(wd, abs)
		if i == 0 {
			common = abs
		}
		for !dirContainsPath(common, abs) && !isFilesystemRoot(common) {
			common = filepath.Dir(common)
		}
	}

	if wdContainsAll && canBeGitOpsRoot(wd) {
		return wd, nil
	}
	if canBeGitOpsRoot(common) {
		return common, nil
	}
	return "", nil
}

// pathResolver turns the file paths in a GitOps file into the paths to read, refusing any that lead outside the root
// directory or into a .git directory.
type pathResolver struct {
	root     string // for messages
	realRoot string // root with symlinks resolved, or "" if there is no root
	yamlFile string // for messages
}

// newPathResolver returns a resolver for the paths in yamlFile. With an empty root, it refuses every path.
func newPathResolver(root, yamlFile string) (*pathResolver, error) {
	r := &pathResolver{yamlFile: yamlFile}
	if root == "" {
		return r, nil
	}
	abs, err := physicalAbs(root)
	if err != nil {
		return nil, fmt.Errorf("resolving GitOps root directory %q: %w", root, err)
	}
	info, err := os.Stat(abs)
	if err != nil {
		return nil, fmt.Errorf("GitOps root directory: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("GitOps root directory %q is not a directory", root)
	}
	r.root = abs
	if r.realRoot, err = filepath.EvalSymlinks(abs); err != nil {
		return nil, fmt.Errorf("resolving GitOps root directory %q: %w", root, err)
	}
	return r, nil
}

// resolve returns the path to read for a path written in a file in baseDir. Callers must use the returned path: it's
// cleaned, and the path as written can lead somewhere else.
func (r *pathResolver) resolve(baseDir, path string) (string, error) {
	if path == "" {
		return "", nil
	}
	resolved := filepath.Clean(resolveRelativePath(baseDir, path))
	if err := r.check(resolved); err != nil {
		return "", r.describe(path, err)
	}
	if err := r.checkUTF8(path, resolved); err != nil {
		return "", err
	}
	return resolved, nil
}

// checkUTF8 returns an error if resolved, which comes from the path or pattern as written, isn't valid UTF-8. Paths go
// through JSON before they're read, which would change such a path into the name of another file. Some are made absolute
// first, so the working directory counts too.
func (r *pathResolver) checkUTF8(written, resolved string) error {
	abs, err := physicalAbs(resolved)
	if err != nil {
		return r.describe(written, err)
	}
	if !utf8.ValidString(abs) {
		return fmt.Errorf("%s: %q can't be used because its full path must be valid UTF-8: %q", r.yamlFile, written, abs)
	}
	return nil
}

// from returns resolve for a fixed baseDir.
func (r *pathResolver) from(baseDir string) func(string) (string, error) {
	return func(path string) (string, error) { return r.resolve(baseDir, path) }
}

// check returns an error if the clean path leads outside the root or into a .git directory. A missing file inside the
// root is fine: reading it gives a better error.
func (r *pathResolver) check(path string) error {
	if r == nil {
		return errors.New("GitOps path resolver is not set")
	}
	if r.realRoot == "" {
		return errNoGitOpsRoot
	}
	abs, err := physicalAbs(path)
	if err != nil {
		return err
	}
	// Don't touch a path written with another volume: on Windows, opening \\server\share sends credentials to the server. A
	// symlink to one is still followed before it's refused.
	if vol := filepath.VolumeName(abs); !strings.EqualFold(vol, filepath.VolumeName(r.root)) && !strings.EqualFold(vol, filepath.VolumeName(r.realRoot)) {
		return errOutsideGitOpsRoot
	}

	realPath, evalErr := filepath.EvalSymlinks(abs)
	if evalErr != nil {
		// Judge the closest ancestor that exists. A broken link counts as outside, even if its target is reported as
		// missing: a link to /dev/stdin is, but it can still be opened.
		existing := abs
		for {
			if _, err := os.Lstat(existing); err == nil {
				break
			}
			if isFilesystemRoot(existing) {
				return errOutsideGitOpsRoot
			}
			existing = filepath.Dir(existing)
		}
		if realPath, err = filepath.EvalSymlinks(existing); err != nil {
			return errOutsideGitOpsRoot
		}
	}
	if !dirContainsPath(r.realRoot, realPath) {
		return errOutsideGitOpsRoot
	}
	if isInGitDir(realPath) {
		return errInsideGitDir
	}
	if evalErr != nil && !errors.Is(evalErr, fs.ErrNotExist) {
		return evalErr
	}
	return nil
}

// isInGitDir reports whether realPath, which must be absolute, is a .git entry or is below one. It starts from the
// filesystem root because the GitOps root can itself be in a .git directory.
func isInGitDir(realPath string) bool {
	dir := filepath.VolumeName(realPath) + string(filepath.Separator)
	rel, err := filepath.Rel(dir, realPath)
	if err != nil {
		return true
	}
	for part := range strings.SplitSeq(rel, string(filepath.Separator)) {
		if strings.EqualFold(part, ".git") {
			return true
		}
		// .git can have another name, as a link to a directory in the repo or on file systems that ignore some characters.
		entry := filepath.Join(dir, part)
		if gitInfo, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			if info, err := os.Stat(entry); err == nil && os.SameFile(info, gitInfo) {
				return true
			}
		}
		dir = entry
	}
	return false
}

// checkGlob checks the directories that a glob pattern written in a file in baseDir starts from.
func (r *pathResolver) checkGlob(baseDir, pattern string) error {
	for _, alt := range expandBraceAlternatives(filepath.ToSlash(pattern)) {
		start, _ := doublestar.SplitPattern(filepath.ToSlash(filepath.Clean(resolveRelativePath(baseDir, alt))))
		if err := r.check(filepath.FromSlash(start)); err != nil {
			return r.describe(pattern, err)
		}
	}
	return nil
}

// describe turns an error from check into a message about the path as written. It never says where the path leads or
// whether that exists.
func (r *pathResolver) describe(path string, err error) error {
	switch {
	case errors.Is(err, errOutsideGitOpsRoot):
		return fmt.Errorf("%s: %q leads outside the GitOps root directory %q, directly or through a symbolic link, or is a broken link. Run fleetctl from the top directory of your GitOps repository, and keep all the files it uses in there.",
			r.yamlFile, path, r.root)
	case errors.Is(err, errInsideGitDir):
		return fmt.Errorf("%s: %q is inside a .git directory, which GitOps files can't reference.", r.yamlFile, path)
	case errors.Is(err, errNoGitOpsRoot):
		return fmt.Errorf("%s: %q can't be used because the GitOps root directory couldn't be determined. Keep your GitOps files in one directory that isn't your home directory, and run fleetctl from there.", r.yamlFile, path)
	default:
		return fmt.Errorf("resolving path %q: %w", path, err)
	}
}

// resolveRelativePath joins a relative path to baseDir, the directory of the YAML file it's written in.
func resolveRelativePath(baseDir, path string) string {
	if baseDir == "" || filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(baseDir, path)
}

// confineApplyTimePaths checks the paths that are first read while applying, which happens in server/service/client.go
// without a pathResolver.
func confineApplyTimePaths(result *GitOps, baseDir string) []error {
	var errs []error
	confine := func(path string) string {
		resolved, err := result.resolver.resolve(baseDir, path)
		if err != nil {
			errs = append(errs, err)
			return path
		}
		// Applying cleans relative paths when it joins them, but uses absolute ones as they are.
		if filepath.IsAbs(path) {
			return resolved
		}
		return path
	}

	if setup := result.Controls.MacOSSetup; setup != nil {
		setup.MacOSSetupAssistant.Value = confine(setup.MacOSSetupAssistant.Value)
		setup.Script.Value = confine(setup.Script.Value)
		for _, sw := range setup.Software.Value {
			if sw != nil {
				sw.PackagePath = confine(sw.PackagePath)
			}
		}
	}

	updateOrgSettingsPaths(result.OrgSettings, confine)
	return errs
}
