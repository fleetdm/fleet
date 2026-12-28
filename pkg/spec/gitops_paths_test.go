package spec

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/fleetdm/fleet/v4/pkg/optjson"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// realTempDir returns a temp directory without symlinks in its path. On macOS, t.TempDir's has one.
func realTempDir(t *testing.T) string {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	return dir
}

func dirExists(path string) bool {
	info, err := os.Stat(path)
	if err != nil {
		return false
	}
	return info.IsDir()
}

func writeTestFile(t *testing.T, path, content string) {
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
}

func symlink(t *testing.T, target, link string) {
	require.NoError(t, os.MkdirAll(filepath.Dir(link), 0o755))
	require.NoError(t, os.Symlink(target, link))
}

// newEscapeRepo returns a git repo with a fleets and a lib directory, and a directory outside it. lib/linkdir leads to
// outside/sub, so lib/linkdir/.. is lib when cleaned but outside when opened.
func newEscapeRepo(t *testing.T) (repo, outside string) {
	tmp := realTempDir(t)
	repo, outside = filepath.Join(tmp, "repo"), filepath.Join(tmp, "outside")
	for _, dir := range []string{filepath.Join(repo, ".git"), filepath.Join(repo, "fleets"), filepath.Join(outside, "sub")} {
		require.NoError(t, os.MkdirAll(dir, 0o755))
	}
	symlink(t, filepath.Join(outside, "sub"), filepath.Join(repo, "lib", "linkdir"))
	return repo, outside
}

func TestPathResolver(t *testing.T) {
	t.Parallel()

	repo, outside := newEscapeRepo(t)
	fleets, lib := filepath.Join(repo, "fleets"), filepath.Join(repo, "lib")
	writeTestFile(t, filepath.Join(lib, "x.sh"), "inside")
	writeTestFile(t, filepath.Join(outside, "x.sh"), "outside")
	writeTestFile(t, filepath.Join(repo+"-other", "x.sh"), "outside")
	writeTestFile(t, filepath.Join(repo, ".git", "config"), "token")
	writeTestFile(t, filepath.Join(lib, "vendor", ".git", "config"), "token")
	writeTestFile(t, filepath.Join(repo, ".github", "x.sh"), "inside")
	writeTestFile(t, filepath.Join(repo, ".gitignore"), "inside")
	symlink(t, filepath.Join(outside, "x.sh"), filepath.Join(lib, "file-link.sh"))
	symlink(t, "file-link.sh", filepath.Join(lib, "chained-link.sh"))
	symlink(t, "x.sh", filepath.Join(lib, "inside-link.sh"))
	symlink(t, filepath.Join(lib, "x.sh"), filepath.Join(lib, "inside-abs-link.sh"))
	symlink(t, filepath.Join(outside, "missing"), filepath.Join(lib, "broken-link.sh"))
	symlink(t, "loop.sh", filepath.Join(lib, "loop.sh"))
	symlink(t, "../.git", filepath.Join(lib, "git-link"))
	symlink(t, repo, filepath.Join(filepath.Dir(repo), "repo-link"))
	if runtime.GOOS == "linux" {
		symlink(t, "/dev/stdin", filepath.Join(lib, "stdin.sh"))
	}

	const refused, inGit = "leads outside the GitOps root directory", "is inside a .git directory"
	cases := []struct {
		name, path string
		want       string // the resolved path
		wantErr    string
	}{
		{name: "relative", path: "../lib/x.sh", want: filepath.Join(lib, "x.sh")},
		{name: "absolute", path: filepath.Join(lib, "x.sh"), want: filepath.Join(lib, "x.sh")},
		{name: "missing", path: "../lib/missing.sh", want: filepath.Join(lib, "missing.sh")},
		{name: "missing in missing directory", path: "../missing/x.sh", want: filepath.Join(repo, "missing", "x.sh")},
		{name: "link that stays inside", path: "../lib/inside-link.sh", want: filepath.Join(lib, "inside-link.sh")},
		{name: "absolute link that stays inside", path: "../lib/inside-abs-link.sh", want: filepath.Join(lib, "inside-abs-link.sh")},
		{name: "relative through link", path: "../lib/linkdir/../x.sh", want: filepath.Join(lib, "x.sh")},
		{name: "absolute through link", path: lib + "/linkdir/../x.sh", want: filepath.Join(lib, "x.sh")},
		{name: "through the root's other name", path: filepath.Join(filepath.Dir(repo), "repo-link", "lib", "x.sh"), want: filepath.Join(filepath.Dir(repo), "repo-link", "lib", "x.sh")},
		{name: "leaves and comes back", path: "../../repo/lib/x.sh", want: filepath.Join(lib, "x.sh")},
		{name: ".github", path: "../.github/x.sh", want: filepath.Join(repo, ".github", "x.sh")},
		{name: ".gitignore", path: "../.gitignore", want: filepath.Join(repo, ".gitignore")},

		{name: "relative outside", path: "../../outside/x.sh", wantErr: refused},
		{name: "absolute outside", path: filepath.Join(outside, "x.sh"), wantErr: refused},
		{name: "outside missing", path: "../../outside/missing.sh", wantErr: refused},
		{name: "sibling with the same prefix", path: "../../repo-other/x.sh", wantErr: refused},
		{name: "file link", path: "../lib/file-link.sh", wantErr: refused},
		{name: "chained link", path: "../lib/chained-link.sh", wantErr: refused},
		{name: "broken link", path: "../lib/broken-link.sh", wantErr: refused},
		{name: "link loop", path: "../lib/loop.sh", wantErr: refused},
		{name: "directory link", path: "../lib/linkdir", wantErr: refused},
		{name: "missing in directory link", path: "../lib/linkdir/missing.sh", wantErr: refused},

		{name: ".git", path: "../.git", wantErr: inGit},
		{name: ".git file", path: "../.git/config", wantErr: inGit},
		{name: "missing .git file", path: "../.git/missing", wantErr: inGit},
		{name: "nested .git", path: "../lib/vendor/.git/config", wantErr: inGit},
		{name: "link to .git", path: "../lib/git-link/config", wantErr: inGit},
	}
	if runtime.GOOS == "linux" {
		cases = append(cases, struct{ name, path, want, wantErr string }{name: "link to stdin", path: "../lib/stdin.sh", wantErr: refused})
	}

	for _, root := range []string{repo, filepath.Join(filepath.Dir(repo), "repo-link")} {
		resolver, err := newPathResolver(root, "fleets/a.yml")
		require.NoError(t, err)
		for _, tt := range cases {
			t.Run(filepath.Base(root)+"/"+tt.name, func(t *testing.T) {
				got, err := resolver.resolve(fleets, tt.path)
				if tt.wantErr == "" {
					require.NoError(t, err)
					assert.Equal(t, tt.want, got)
					return
				}
				require.ErrorContains(t, err, tt.wantErr)
				assert.Empty(t, got)
				require.ErrorContains(t, err, fmt.Sprintf("fleets/a.yml: %q", tt.path))
				if !strings.Contains(tt.path, "outside") {
					assert.NotContains(t, err.Error(), outside, "must not say where a link leads")
				}
			})
		}
	}

	resolver := testPathResolver(t, repo)
	t.Run("same error whether or not the outside file exists", func(t *testing.T) {
		for _, paths := range [][2]string{
			{"../../outside/x.sh", "../../outside/y.sh"},
			{"../lib/file-link.sh", "../lib/broken-link.sh"},
			{"../lib/linkdir", "../lib/linkdir/missing.sh"},
		} {
			_, exists := resolver.resolve(fleets, paths[0])
			_, missing := resolver.resolve(fleets, paths[1])
			require.Error(t, exists)
			require.Error(t, missing)
			assert.Equal(t, strings.ReplaceAll(exists.Error(), paths[0], ""), strings.ReplaceAll(missing.Error(), paths[1], ""))
		}
	})

	t.Run(".git in another letter case", func(t *testing.T) {
		_, err := os.Stat(filepath.Join(repo, ".GIT", "config"))
		_, resolveErr := resolver.resolve(fleets, "../.GIT/config")
		if err != nil {
			require.NoError(t, resolveErr, "a plain missing file where the disk is case-sensitive")
			return
		}
		require.ErrorContains(t, resolveErr, inGit)
	})

	t.Run(".git is a link", func(t *testing.T) {
		for _, target := range []string{"gitdata", "lib/gitdata"} {
			repo := realTempDir(t)
			writeTestFile(t, filepath.Join(repo, target, "config"), "token")
			writeTestFile(t, filepath.Join(repo, target, "hooks", "x.sh"), "token")
			writeTestFile(t, filepath.Join(repo, "lib", "x.sh"), "inside")
			symlink(t, target, filepath.Join(repo, ".git"))
			resolver := testPathResolver(t, repo)
			for _, path := range []string{target, target + "/config", target + "/hooks/x.sh", target + "/missing", ".git/config"} {
				_, err := resolver.resolve(repo, path)
				require.ErrorContains(t, err, inGit, path)
			}
			_, err := resolver.resolve(repo, "lib/x.sh")
			require.NoError(t, err)
		}
	})

	t.Run("root in .git", func(t *testing.T) {
		repo := realTempDir(t)
		gitDir := filepath.Join(repo, ".git")
		writeTestFile(t, filepath.Join(gitDir, "x.sh"), "token")
		writeTestFile(t, filepath.Join(gitDir, "sub", "x.sh"), "token")
		symlink(t, ".git", filepath.Join(repo, "fleets"))
		for _, root := range []string{gitDir, filepath.Join(gitDir, "sub"), filepath.Join(repo, "fleets")} {
			resolver := testPathResolver(t, root)
			_, err := resolver.resolve(root, "x.sh")
			require.ErrorContains(t, err, inGit, root)
			require.ErrorContains(t, resolver.checkGlob(root, "*.sh"), inGit, root)
		}
	})

	t.Run("no root", func(t *testing.T) {
		got, err := testPathResolver(t, "").resolve(fleets, "../lib/x.sh")
		require.ErrorContains(t, err, "root directory couldn't be determined")
		assert.Empty(t, got)
		got, err = testPathResolver(t, "").resolve(fleets, "")
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("nil resolver", func(t *testing.T) {
		_, err := (*pathResolver)(nil).resolve(fleets, "../lib/x.sh")
		require.Error(t, err)
	})

	t.Run("invalid root", func(t *testing.T) {
		_, err := newPathResolver(filepath.Join(repo, "missing"), "a.yml")
		require.Error(t, err)
		_, err = newPathResolver(filepath.Join(lib, "x.sh"), "a.yml")
		require.ErrorContains(t, err, "is not a directory")
	})
}

func TestPathResolverNonUTF8Dir(t *testing.T) {
	// Cannot run t.Parallel() because it changes the working directory

	if runtime.GOOS == "windows" {
		t.Skip("Windows gives both directories the same name")
	}
	repo := realTempDir(t)
	dir := filepath.Join(repo, "fleets\xff")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Skip("this file system only allows UTF-8 names")
	}
	writeTestFile(t, filepath.Join(dir, "x.sh"), "inside")
	// In JSON, the path above becomes this one, which leads into .git.
	writeTestFile(t, filepath.Join(repo, ".git", "config"), "token")
	symlink(t, "../.git/config", filepath.Join(repo, "fleets\uFFFD", "x.sh"))
	got, err := testPathResolver(t, repo).resolve(dir, "x.sh")
	require.ErrorContains(t, err, "must be valid UTF-8")
	assert.Empty(t, got)

	// Relative paths can be made absolute before JSON, which adds the working directory's real name.
	link := filepath.Join(repo, "link")
	symlink(t, "fleets\xff", link)
	t.Chdir(link)
	resolver := testPathResolver(t, link)
	got, err = resolver.resolve(".", "x.sh")
	require.ErrorContains(t, err, "must be valid UTF-8")
	assert.Empty(t, got)
	matches, err := expandGlobPattern("*.sh", ".", "script", GlobExpandOptions{AllowedExtensions: allowedScriptExtensions, Resolver: resolver})
	require.ErrorContains(t, err, "must be valid UTF-8")
	assert.Empty(t, matches)
}

// In a working directory entered through a symlink, the directory's name and its real location disagree on where ../ leads.
// The check must agree with the OS, which opens the file.
func TestGitOpsSymlinkedWorkingDir(t *testing.T) {
	const inside, outsideMarker = "echo inside", "echo outside"
	repo, outside := newEscapeRepo(t)
	envs := filepath.Join(repo, "envs")
	writeTestFile(t, filepath.Join(repo, "flat", ".keep"), "")
	writeTestFile(t, filepath.Join(envs, "a", "b", ".keep"), "")
	symlink(t, filepath.Join(repo, "flat"), filepath.Join(envs, "prod", "eu"))
	symlink(t, filepath.Join(envs, "a", "b"), filepath.Join(repo, "shortcut"))
	for dir, content := range map[string]string{outside: outsideMarker, filepath.Join(envs, "outside"): inside, filepath.Join(repo, "lib"): inside, filepath.Join(envs, "a", "lib"): inside, filepath.Join(envs, "prod", "lib"): inside} {
		writeTestFile(t, filepath.Join(dir, "x.sh"), content)
		writeTestFile(t, filepath.Join(dir, "x.mobileconfig"), content)
	}

	// From either directory, ../../outside is inside the repo by one reading and outside by the other.
	for _, dir := range []string{filepath.Join(envs, "prod", "eu"), filepath.Join(repo, "shortcut")} {
		for _, path := range []string{"../../outside", "../lib"} {
			t.Run(filepath.Base(dir)+"/"+path, func(t *testing.T) {
				t.Chdir(dir)
				content, err := os.ReadFile(path + "/x.sh")
				require.NoError(t, err)

				require.NoError(t, os.WriteFile("x.yml", []byte(getGlobalConfig([]string{"controls"})+fmt.Sprintf(`
controls:
  scripts:
    - path: %[1]s/x.sh
  apple_settings:
    configuration_profiles:
      - path: %[1]s/x.mobileconfig
`, path)), 0o644))
				result, err := GitOpsFromFile("x.yml", ".", nil, nopLogf, GitOpsOptions{RootDir: repo})
				if string(content) == outsideMarker {
					require.ErrorContains(t, err, fmt.Sprintf("%q leads outside", path+"/x.sh"))
					require.ErrorContains(t, err, fmt.Sprintf("%q leads outside", path+"/x.mobileconfig"))
					return
				}
				require.NoError(t, err)
				for _, stored := range []string{*result.Controls.Scripts[0].Path, result.Controls.MacOSSettings.(fleet.GitOpsMacOSSettings).CustomSettings[0].Path} {
					content, err := os.ReadFile(stored)
					require.NoError(t, err)
					assert.Equal(t, inside, string(content))
				}
			})
		}
	}
}

func TestFindGitOpsRoot(t *testing.T) {
	newRepo := func(t *testing.T) string {
		repo := filepath.Join(realTempDir(t), "work", "repo")
		require.NoError(t, os.MkdirAll(filepath.Join(repo, "fleets"), 0o755))
		return repo
	}
	find := func(t *testing.T, dirs ...string) string {
		root, err := FindGitOpsRoot(dirs)
		require.NoError(t, err)
		return root
	}

	t.Run("working directory contains the files", func(t *testing.T) {
		repo := newRepo(t)
		t.Chdir(repo)
		assert.Equal(t, repo, find(t, "."))
		assert.Equal(t, repo, find(t, "fleets"))
		assert.Equal(t, repo, find(t, filepath.Join(repo, "fleets")))
		t.Chdir(filepath.Join(repo, "fleets"))
		assert.Equal(t, filepath.Join(repo, "fleets"), find(t, "."))
	})

	t.Run("working directory elsewhere", func(t *testing.T) {
		repo := newRepo(t)
		fleets := filepath.Join(repo, "fleets")
		assert.Equal(t, repo, find(t, repo, fleets))
		assert.Equal(t, fleets, find(t, fleets))
		assert.Equal(t, filepath.Dir(repo), find(t, repo, filepath.Join(filepath.Dir(repo), "other")), "two repos")
		t.Chdir(fleets)
		assert.Equal(t, repo, find(t, ".."))
		assert.Equal(t, repo, find(t, "..", "."))
	})

	t.Run("absolute path through a symlink to the working directory", func(t *testing.T) {
		repo := newRepo(t)
		link := filepath.Join(filepath.Dir(filepath.Dir(repo)), "link")
		symlink(t, repo, link)
		t.Chdir(link)
		want := repo
		if runtime.GOOS == "windows" {
			want = link // physicalAbs doesn't resolve the working directory there
		}
		assert.Equal(t, want, find(t, filepath.Join(link, "fleets")))
		assert.Equal(t, want, find(t, ".", filepath.Join(link, "fleets")))
		assert.Equal(t, want, find(t, filepath.Join(link, "missing")))
	})

	t.Run("committed symlink doesn't widen the root", func(t *testing.T) {
		repo, outside := newEscapeRepo(t)
		require.NoError(t, os.Mkdir(filepath.Join(outside, ".git"), 0o755))
		symlink(t, outside, filepath.Join(repo, "linked-fleets"))
		assert.Equal(t, repo, find(t, repo, filepath.Join(repo, "linked-fleets")))
		t.Chdir(repo)
		assert.Equal(t, repo, find(t, "linked-fleets"))
	})

	t.Run("filesystem root", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("uses Unix paths")
		}
		assert.Empty(t, find(t, "/fleet-missing-a", "/fleet-missing-b"))
		assert.Empty(t, find(t, "/"))
		t.Chdir("/")
		assert.Equal(t, "/fleet-missing-a", find(t, "/fleet-missing-a"), "working directory is /")
		assert.Empty(t, find(t, "."))
	})

	t.Run("home directory", func(t *testing.T) {
		repo := newRepo(t)
		home := filepath.Dir(repo)
		homeLink := filepath.Join(filepath.Dir(home), "home-link")
		symlink(t, home, homeLink)

		for _, env := range []string{home, homeLink} {
			t.Setenv("HOME", env)
			t.Setenv("USERPROFILE", env)
			assert.Empty(t, find(t, home), "config directly in home")
			assert.Empty(t, find(t, repo, filepath.Join(home, "repo-b")), "two repos in home")
			assert.Empty(t, find(t, repo, filepath.Join(filepath.Dir(home), "elsewhere")), "above home")
			assert.Equal(t, repo, find(t, repo))
		}

		if upper := filepath.Join(filepath.Dir(home), strings.ToUpper(filepath.Base(home))); dirExists(upper) {
			assert.Empty(t, find(t, upper), "home in another letter case, where the disk ignores it")
		}

		t.Chdir(home)
		assert.Equal(t, repo, find(t, repo), "working directory is home")

		require.NoError(t, os.Mkdir(filepath.Join(home, ".git"), 0o755))
		assert.Empty(t, find(t, home), "home is a git repo")

		t.Setenv("HOME", "")
		t.Setenv("USERPROFILE", "")
		assert.Equal(t, home, find(t, home), "home not set")
	})

	t.Run("no files", func(t *testing.T) {
		assert.Empty(t, find(t))
	})
}

// gitOpsPathField is a key in a GitOps file that takes a file path.
type gitOpsPathField struct {
	key    string // as walkGitOpsKeys reports it
	in     string // tells apart rows with the same key
	yaml   string // PATH is replaced by the path
	file   string // name of the file that PATH points to
	fleet  bool   // set in a fleet's file instead of default.yml
	extra  map[string]string
	stored func(*GitOps) string // the path kept for applying, if any
	// fromWorkingDir is set if relative paths start from the working directory instead of the YAML file's.
	fromWorkingDir bool
}

const (
	testSHA256      = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	testDeclaration = `{"Type":"com.apple.configuration.test","Identifier":"test"}`
)

func gitOpsPathFields() []gitOpsPathField {
	orgSetting := func(section, key string) func(*GitOps) string {
		return func(g *GitOps) string { return g.OrgSettings[section].(map[string]any)[key].(string) }
	}
	fields := []gitOpsPathField{
		{key: "org_settings.path", yaml: "org_settings:\n  path: PATH\n", file: "x.yml"},
		{key: "agent_options.path", yaml: "agent_options:\n  path: PATH\n", file: "x.yml"},
		{key: "settings.path", yaml: "settings:\n  path: PATH\n", file: "x.yml", fleet: true},
		{key: "org_settings.yara_rules.path", yaml: "org_settings:\n  yara_rules:\n    - path: PATH\n", file: "x.yar", stored: func(g *GitOps) string {
			return g.OrgSettings["yara_rules"].([]any)[0].(map[string]any)["path"].(string)
		}},
		{key: "controls.path", yaml: "controls:\n  path: PATH\n", file: "x.yml"},
		{key: "controls.scripts.path", yaml: "controls:\n  scripts:\n    - path: PATH\n", file: "x.sh", stored: func(g *GitOps) string { return *g.Controls.Scripts[0].Path }},
		{key: "controls.scripts.paths", yaml: "controls:\n  scripts:\n    - paths: PATH\n", file: "x.sh", stored: func(g *GitOps) string { return *g.Controls.Scripts[0].Path }},
		{
			key: "controls.apple_settings.configuration_profiles.activation", yaml: "controls:\n  apple_settings:\n    configuration_profiles:\n      - path: ../lib/d.json\n        activation: PATH\n",
			file: "x.json", extra: map[string]string{"lib/d.json": testDeclaration},
			stored: func(g *GitOps) string {
				return g.Controls.MacOSSettings.(fleet.GitOpsMacOSSettings).CustomSettings[0].Activation
			},
		},
		{key: "controls.setup_experience.apple_setup_assistant", yaml: "controls:\n  setup_experience:\n    apple_setup_assistant: PATH\n", file: "x.json", stored: func(g *GitOps) string { return g.Controls.MacOSSetup.MacOSSetupAssistant.Value }},
		{key: "controls.setup_experience.macos_script", yaml: "controls:\n  setup_experience:\n    macos_script: PATH\n", file: "x.sh", stored: func(g *GitOps) string { return g.Controls.MacOSSetup.Script.Value }},
		{key: "controls.setup_experience.software.package_path", yaml: "controls:\n  setup_experience:\n    software:\n      - package_path: PATH\n", file: "x.yml", stored: func(g *GitOps) string { return g.Controls.MacOSSetup.Software.Value[0].PackagePath }},
		{
			key: "policies.run_script.path", yaml: "controls:\n  scripts:\n    - path: ../lib/x.sh\npolicies:\n  - name: P\n    query: SELECT 1;\n    run_script:\n      path: PATH\n",
			file: "x.sh", fleet: true,
		},
		{
			key: "policies.run_script.path", in: "policies file", yaml: "controls:\n  scripts:\n    - path: ../lib/x.sh\npolicies:\n  - path: ../lib/policies.yml\n",
			file: "x.sh", fleet: true, extra: map[string]string{"lib/policies.yml": "- name: P\n  query: SELECT 1;\n  run_script:\n    path: PATH\n"},
		},
		{
			key: "policies.install_software.package_path", yaml: "software:\n  packages:\n    - path: ../lib/pkg.yml\npolicies:\n  - name: P\n    query: SELECT 1;\n    install_software:\n      package_path: PATH\n",
			file: "x.yml", fleet: true, extra: map[string]string{"lib/pkg.yml": "- hash_sha256: " + testSHA256 + "\n", "lib/x.yml": "- hash_sha256: " + testSHA256 + "\n"},
		},
		{key: "software.packages.path", yaml: "software:\n  packages:\n    - path: PATH\n", file: "x.yml", fleet: true, extra: map[string]string{"lib/x.yml": "- hash_sha256: " + testSHA256 + "\n"}, stored: func(g *GitOps) string { return g.Software.Packages[0].ReferencedYamlPath }},
		{key: "software.packages.path", in: "script", yaml: "software:\n  packages:\n    - path: PATH\n", file: "x.sh", fleet: true, stored: func(g *GitOps) string { return g.Software.Packages[0].InstallScript.Path }},
		{
			key: "software.app_store_apps.icon.path", in: "app_store_apps file", yaml: "software:\n  app_store_apps:\n    - path: ../lib/apps.yml\n", file: "x.png", fleet: true,
			extra:  map[string]string{"lib/apps.yml": "- app_store_id: \"123\"\n  icon:\n    path: PATH\n"},
			stored: func(g *GitOps) string { return g.Software.AppStoreApps[0].Icon.Path },
		},
		{
			key: "software.fleet_maintained_apps.icon.path", in: "fleet_maintained_apps file", yaml: "software:\n  fleet_maintained_apps:\n    - path: ../lib/apps.yml\n", file: "x.png", fleet: true,
			extra:  map[string]string{"lib/apps.yml": "- slug: zoom/darwin\n  icon:\n    path: PATH\n"},
			stored: func(g *GitOps) string { return g.Software.FleetMaintainedApps[0].Icon.Path },
		},
		{
			key: "software.packages.configuration.path", in: "shared with script package", yaml: "software:\n  packages:\n    - path: ../lib/p.sh\n      configuration:\n        path: PATH\n",
			file: "x.xml", fleet: true, extra: map[string]string{"lib/p.sh": "echo hi"}, fromWorkingDir: true,
			stored: func(g *GitOps) string { return g.Software.Packages[0].Configuration.Path },
		},
		{
			key: "software.packages.configuration.path", in: "shared with package file", yaml: "software:\n  packages:\n    - path: ../lib/pkg.yml\n      configuration:\n        path: PATH\n",
			file: "x.xml", fleet: true, extra: map[string]string{"lib/pkg.yml": "- hash_sha256: " + testSHA256 + "\n"}, fromWorkingDir: true,
			stored: func(g *GitOps) string { return g.Software.Packages[0].Configuration.Path },
		},
	}
	for _, key := range []string{"org_logo_path_light_mode", "org_logo_path_dark_mode"} {
		fields = append(fields, gitOpsPathField{key: "org_settings.org_info." + key, yaml: "org_settings:\n  org_info:\n    " + key + ": PATH\n", file: "x.png", stored: orgSetting("org_info", key)})
	}
	for _, key := range []string{"end_user_license_agreement", "windows_eula"} {
		fields = append(fields, gitOpsPathField{key: "org_settings.mdm." + key, yaml: "org_settings:\n  mdm:\n    " + key + ": PATH\n", file: "x.md", stored: orgSetting("mdm", key)})
	}
	fields = append(fields, gitOpsPathField{
		key: "org_settings.mdm.windows_eula", in: "org settings file", yaml: "org_settings:\n  path: ../lib/org.yml\n", file: "x.md",
		extra: map[string]string{"lib/org.yml": "mdm:\n  windows_eula: PATH\n"}, stored: orgSetting("mdm", "windows_eula"),
	})
	for _, key := range []string{"path", "paths"} {
		fields = append(
			fields,
			gitOpsPathField{key: "controls.apple_settings.configuration_profiles." + key, yaml: "controls:\n  apple_settings:\n    configuration_profiles:\n      - " + key + ": PATH\n", file: "x.json", stored: func(g *GitOps) string {
				return g.Controls.MacOSSettings.(fleet.GitOpsMacOSSettings).CustomSettings[0].Path
			}},
			gitOpsPathField{key: "controls.apple_settings.assets." + key, yaml: "controls:\n  apple_settings:\n    assets:\n      - " + key + ": PATH\n", file: "x.json", stored: func(g *GitOps) string { return g.Controls.MacOSSettings.(fleet.GitOpsMacOSSettings).Assets[0].Path }},
			gitOpsPathField{key: "controls.windows_settings.configuration_profiles." + key, yaml: "controls:\n  windows_settings:\n    configuration_profiles:\n      - " + key + ": PATH\n", file: "x.xml", stored: func(g *GitOps) string {
				return g.Controls.WindowsSettings.(fleet.GitOpsWindowsSettings).CustomSettings.Value[0].Path
			}},
			gitOpsPathField{key: "controls.android_settings.configuration_profiles." + key, yaml: "controls:\n  android_settings:\n    configuration_profiles:\n      - " + key + ": PATH\n", file: "x.json", stored: func(g *GitOps) string {
				return g.Controls.AndroidSettings.(fleet.GitOpsAndroidSettings).CustomSettings.Value[0].Path
			}},
			gitOpsPathField{key: "labels." + key, yaml: "labels:\n  - " + key + ": PATH\n", file: "x.yml"},
			gitOpsPathField{key: "policies." + key, yaml: "policies:\n  - " + key + ": PATH\n", file: "x.yml"},
			gitOpsPathField{key: "reports." + key, yaml: "reports:\n  - " + key + ": PATH\n", file: "x.yml"},
			gitOpsPathField{key: "software.app_store_apps." + key, yaml: "software:\n  app_store_apps:\n    - " + key + ": PATH\n", file: "x.yml", fleet: true},
			gitOpsPathField{key: "software.fleet_maintained_apps." + key, yaml: "software:\n  fleet_maintained_apps:\n    - " + key + ": PATH\n", file: "x.yml", fleet: true},
		)
	}

	assets := map[string]string{
		"icon": "x.png", "configuration": "x.xml", "install_script": "x.sh", "post_install_script": "x.sh", "uninstall_script": "x.sh", "pre_install_query": "x.yml",
	}
	assetPath := func(v reflect.Value, key string) string {
		name := strings.ReplaceAll(key, "_", "")
		field := v.FieldByNameFunc(func(s string) bool { return strings.EqualFold(s, name) })
		return field.FieldByName("Path").String()
	}
	for asset, file := range assets {
		add := func(key, yaml string, stored func(*GitOps) string) {
			fields = append(fields, gitOpsPathField{key: key + "." + asset + ".path", yaml: yaml, file: file, fleet: true, stored: stored})
		}
		add("software.packages", "software:\n  packages:\n    - hash_sha256: "+testSHA256+"\n      "+asset+":\n        path: PATH\n",
			func(g *GitOps) string { return assetPath(reflect.ValueOf(*g.Software.Packages[0]), asset) })
		fields = append(fields, gitOpsPathField{
			key: "software.packages." + asset + ".path", in: "package file", yaml: "software:\n  packages:\n    - path: ../lib/pkg.yml\n", file: file, fleet: true,
			extra:  map[string]string{"lib/pkg.yml": "- hash_sha256: " + testSHA256 + "\n  " + asset + ":\n    path: PATH\n"},
			stored: func(g *GitOps) string { return assetPath(reflect.ValueOf(*g.Software.Packages[0]), asset) },
		})
		if asset != "configuration" {
			add("software.fleet_maintained_apps", "software:\n  fleet_maintained_apps:\n    - slug: zoom/darwin\n      "+asset+":\n        path: PATH\n",
				func(g *GitOps) string { return assetPath(reflect.ValueOf(*g.Software.FleetMaintainedApps[0]), asset) })
		}

		app := "app_store_id: 9WZDNCRFJ3PZ\n      platform: windows\n      "
		if asset == "configuration" || asset == "icon" {
			app = "app_store_id: \"123\"\n      platform: ios\n      "
		}
		add("software.app_store_apps", "software:\n  app_store_apps:\n    - "+app+asset+":\n        path: PATH\n",
			func(g *GitOps) string { return assetPath(reflect.ValueOf(*g.Software.AppStoreApps[0]), asset) })
		if asset != "icon" {
			add("software.app_store_apps.versions", "software:\n  app_store_apps:\n    - "+app+"versions:\n        - name: V\n          "+asset+":\n            path: PATH\n",
				func(g *GitOps) string {
					return assetPath(reflect.ValueOf(g.Software.AppStoreApps[0].Versions[0]), asset)
				})
		}
	}
	return fields
}

func TestGitOpsPathFieldsConfined(t *testing.T) {
	t.Parallel()

	validContent := func(field gitOpsPathField) string {
		if content, ok := field.extra["lib/"+field.file]; ok {
			return content
		}
		switch filepath.Ext(field.file) {
		case ".json":
			return testDeclaration
		case ".sh":
			return "echo hi"
		default:
			return ""
		}
	}
	workingDir, err := physicalAbs("")
	require.NoError(t, err)

	for _, field := range gitOpsPathFields() {
		t.Run(field.key+"/"+field.in, func(t *testing.T) {
			t.Parallel()

			parse := func(t *testing.T, path func(repo, outside string) string) (*GitOps, string, error) {
				repo, outside := newEscapeRepo(t)
				writeTestFile(t, filepath.Join(repo, "lib", field.file), validContent(field))
				// Parsing fails if this is read as YAML.
				writeTestFile(t, filepath.Join(outside, field.file), "{ not: valid: [")
				symlink(t, filepath.Join(outside, field.file), filepath.Join(repo, "lib", "links", field.file))

				value := path(repo, outside)
				if field.fromWorkingDir && !filepath.IsAbs(value) {
					// Written relative to fleets, but resolved from the working directory.
					rel, err := filepath.Rel(workingDir, filepath.Join(repo, "fleets", value))
					require.NoError(t, err)
					value = rel
				}
				if strings.HasSuffix(field.key, ".paths") {
					value = value[:strings.LastIndexAny(value, `/\`)+1] + "*" + filepath.Ext(field.file)
				}
				for name, content := range field.extra {
					writeTestFile(t, filepath.Join(repo, name), strings.ReplaceAll(content, "PATH", value))
				}

				var sections []string
				for line := range strings.SplitSeq(field.yaml, "\n") {
					if name, _, ok := strings.Cut(line, ":"); ok && !strings.HasPrefix(line, " ") {
						sections = append(sections, name)
					}
				}
				getConfig := getGlobalConfig
				if field.fleet {
					getConfig = getTeamConfig
				}
				main := filepath.Join(repo, "fleets", "a.yml")
				writeTestFile(t, main, getConfig(sections)+strings.ReplaceAll(field.yaml, "PATH", value))
				result, err := GitOpsFromFile(main, filepath.Dir(main), premiumAppConfig(), nopLogf, GitOpsOptions{RootDir: repo})
				return result, repo, err
			}

			t.Run("inside", func(t *testing.T) {
				_, _, err := parse(t, func(repo, outside string) string { return "../lib/" + field.file })
				require.NoError(t, err)
			})
			for name, path := range map[string]func(repo, outside string) string{
				"relative": func(repo, outside string) string { return "../../outside/" + field.file },
				"absolute": func(repo, outside string) string { return filepath.Join(outside, field.file) },
				"symlink":  func(repo, outside string) string { return "../lib/links/" + field.file },
			} {
				t.Run(name, func(t *testing.T) {
					_, _, err := parse(t, path)
					require.ErrorContains(t, err, "leads outside the GitOps root directory")
					require.ErrorContains(t, err, "a.yml: ")
					assert.Equal(t, 1, strings.Count(err.Error(), "leads outside"), "reported once: %s", err)
					if field.fromWorkingDir {
						require.ErrorContains(t, err, "starts from the directory fleetctl runs in")
					}
				})
			}
			t.Run("absolute through a symlink", func(t *testing.T) {
				result, repo, err := parse(t, func(repo, outside string) string { return repo + "/lib/linkdir/../" + field.file })
				require.NoError(t, err)
				if field.stored != nil {
					assert.Equal(t, filepath.Join(repo, "lib", field.file), field.stored(result), "the checked path must be stored")
				}
			})
		})
	}
}

// A key that takes a file path must have a row in gitOpsPathFields, or a reason here for not needing one. If a new path is
// first read while applying, add it to confineApplyTimePaths.
func TestGitOpsPathFieldsComplete(t *testing.T) {
	t.Parallel()

	ignored := map[string]string{
		"controls.paths":                                              "not supported",
		"software.packages.paths":                                     "not supported",
		"controls.apple_settings.assets.activation":                   "not supported",
		"controls.windows_settings.configuration_profiles.activation": "refused without being read",
		"controls.android_settings.configuration_profiles.activation": "refused without being read",
		"software.packages.referenced_yaml_path":                      "set by the parser, and only its name is used",
		"org_settings.vulnerability_settings.databases_path":          "a path on the server",
		"org_settings.mdm.apple_settings.assets.path":                 "replaced by controls",
		"org_settings.mdm.apple_settings.assets.paths":                "replaced by controls",
		"org_settings.mdm.apple_settings.assets.activation":           "replaced by controls",
		"org_settings.mdm.setup_experience.software.package_path":     "replaced by controls",
	}
	ignoredPrefixes := map[string]string{
		"settings.mdm.":      "replaced by controls",
		"settings.software.": "replaced by software",
	}

	covered := map[string]struct{}{}
	for _, field := range gitOpsPathFields() {
		covered[field.key] = struct{}{}
	}
	pathLike := regexp.MustCompile(`(^|_)(paths?|script|file|license|eula|assistant|activation)(_|$)`)
	seen := map[string]struct{}{}
	visit := func(path, name string, fi fieldInfo) {
		typ := fi.typ
		for typ.Kind() == reflect.Pointer || typ.Kind() == reflect.Slice {
			typ = typ.Elem()
		}
		isString := typ.Kind() == reflect.String || typ.Kind() == reflect.Interface || typ == reflect.TypeFor[optjson.String]()
		if fi.removed || !isString || !pathLike.MatchString(name) {
			return
		}
		key := path + "." + name
		seen[key] = struct{}{}
		if _, ok := covered[key]; ok || ignored[key] != "" {
			return
		}
		for prefix := range ignoredPrefixes {
			if strings.HasPrefix(key, prefix) {
				return
			}
		}
		t.Errorf("%s looks like a file path but has no row in gitOpsPathFields", key)
	}
	walkGitOpsKeys(reflect.TypeFor[GitOpsControls](), "controls", visit)
	walkGitOpsKeys(reflect.TypeFor[GitOpsOrgSettings](), "org_settings", visit)
	walkGitOpsKeys(reflect.TypeFor[GitOpsFleetSettings](), "settings", visit)
	walkGitOpsKeys(reflect.TypeFor[Software](), "software", visit)
	walkGitOpsKeys(reflect.TypeFor[Policy](), "policies", visit)
	walkGitOpsKeys(reflect.TypeFor[Query](), "reports", visit)
	walkGitOpsKeys(reflect.TypeFor[Label](), "labels", visit)

	for key := range ignored {
		assert.Contains(t, seen, key, "no longer exists")
	}
	for key := range covered {
		switch key {
		case "org_settings.path", "settings.path", "agent_options.path": // read before the section's own type is used
		default:
			assert.Contains(t, seen, key, "the walk doesn't find it")
		}
	}
}

// Paths in a separate controls file start from the main file's directory, not from the controls file's.
func TestGitOpsControlsFilePathsStartFromMainFile(t *testing.T) {
	t.Parallel()

	repo, _ := newEscapeRepo(t)
	writeTestFile(t, filepath.Join(repo, "fleets", "scripts", "a.sh"), "echo hi")
	writeTestFile(t, filepath.Join(repo, "fleets", "scripts", "setup.sh"), "echo hi")
	writeTestFile(t, filepath.Join(repo, "lib", "deep", "controls.yml"), "scripts:\n  - path: scripts/a.sh\nsetup_experience:\n  macos_script: scripts/setup.sh\n")
	main := filepath.Join(repo, "fleets", "a.yml")
	writeTestFile(t, main, getGlobalConfig([]string{"controls"})+"controls:\n  path: ../lib/deep/controls.yml\n")

	result, err := GitOpsFromFile(main, filepath.Dir(main), nil, nopLogf, GitOpsOptions{RootDir: repo})
	require.NoError(t, err)
	require.Len(t, result.Controls.Scripts, 1)
	assert.Equal(t, filepath.Join(repo, "fleets", "scripts", "a.sh"), *result.Controls.Scripts[0].Path)
	assert.Equal(t, "scripts/setup.sh", result.Controls.MacOSSetup.Script.Value)
}

func TestExpandGlobPatternConfined(t *testing.T) {
	t.Parallel()

	repo, outside := newEscapeRepo(t)
	fleets, lib := filepath.Join(repo, "fleets"), filepath.Join(repo, "lib")
	writeTestFile(t, filepath.Join(repo, "root.sh"), "")
	writeTestFile(t, filepath.Join(lib, "a.sh"), "")
	writeTestFile(t, filepath.Join(lib, "notes.txt"), "")
	writeTestFile(t, filepath.Join(repo, ".git", "refs", "heads", "fix.sh"), "")
	writeTestFile(t, filepath.Join(repo, ".git", "hook.sh"), "")
	writeTestFile(t, filepath.Join(outside, "secret-name.sh"), "")
	writeTestFile(t, filepath.Join(outside, "secret-name.txt"), "")
	writeTestFile(t, filepath.Join(outside, "sub", "secret-sub.txt"), "")
	writeTestFile(t, filepath.Join(repo, "linked", "b.sh"), "")
	symlink(t, outside, filepath.Join(repo, "linked", "out"))
	symlink(t, filepath.Join(outside, "missing"), filepath.Join(repo, "broken", "link.sh"))

	inside := func(names ...string) []string {
		var paths []string
		for _, name := range names {
			paths = append(paths, filepath.Join(repo, name))
		}
		return paths
	}
	cases := []struct {
		name, pattern string
		want          []string
		wantErr       string
	}{
		{name: "relative", pattern: "../lib/*.sh", want: inside("lib/a.sh")},
		{name: "absolute", pattern: lib + "/*.sh", want: inside("lib/a.sh")},
		{name: "absolute through link", pattern: lib + "/linkdir/../*.sh", want: inside("lib/a.sh")},
		{name: "skips .git", pattern: "../*", want: inside("root.sh")},
		{name: "skips .git below", pattern: "../{*,.git/*,.git/**/*}.sh", wantErr: "is inside a .git directory"},
		{name: "skips .git matches of **", pattern: "../**/fix.sh"},
		{name: "wrong extension outside", pattern: "../lib/**/*.txt"},

		{name: "relative outside", pattern: "../../outside/*.sh", wantErr: "leads outside"},
		{name: "absolute outside", pattern: outside + "/*.sh", wantErr: "leads outside"},
		{name: "absolute outside with **", pattern: outside + "/**/*.sh", wantErr: "leads outside"},
		{name: "outside without matches", pattern: "../../outside/*.none", wantErr: "leads outside"},
		{name: "missing outside directory", pattern: "../../missing/*.sh", wantErr: "leads outside"},
		{name: "brace alternative outside", pattern: "../{lib,../outside}/*.sh", wantErr: "leads outside"},
		{name: "absolute brace alternative", pattern: "{../lib,/etc}/*.sh", wantErr: "leads outside"},
		{name: "** through link", pattern: "../linked/**/*.sh", wantErr: "leads outside"},
		{name: "* through link", pattern: "../linked/*/*.sh", wantErr: "leads outside"},
		{name: "broken link", pattern: "../broken/*.sh", wantErr: "leads outside"},
		{name: ".git directory", pattern: "../.git/*.sh", wantErr: "is inside a .git directory"},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if tt.name == "absolute brace alternative" && runtime.GOOS == "windows" {
				t.Skip("/etc isn't absolute on Windows")
			}
			var logs strings.Builder
			got, err := expandGlobPattern(tt.pattern, fleets, "script", GlobExpandOptions{
				AllowedExtensions: allowedScriptExtensions,
				Resolver:          testPathResolver(t, repo),
				LogFn:             func(format string, args ...any) { fmt.Fprintf(&logs, format, args...) },
			})
			assert.NotContains(t, logs.String(), "secret", "must not log outside file names")
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				require.ErrorContains(t, err, fmt.Sprintf("%q", tt.pattern))
				assert.NotContains(t, err.Error(), "secret")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}

	t.Run("missing and existing outside directories look the same", func(t *testing.T) {
		t.Parallel()
		errs := map[string]string{}
		for _, dir := range []string{"sub", "missing"} {
			pattern := "../linked/ou[t]/" + dir + "/*.sh"
			items := []fleet.BaseItem{{Paths: &pattern}}
			_, got := resolveScriptPaths(items, fleets, nopLogf, testPathResolver(t, repo))
			require.Len(t, got, 1)
			errs[dir] = strings.ReplaceAll(got[0].Error(), dir, "")
		}
		assert.Equal(t, errs["missing"], errs["sub"])
	})

	t.Run("name that JSON would change", func(t *testing.T) {
		t.Parallel()
		if runtime.GOOS == "windows" {
			t.Skip("Windows gives both files the same name")
		}
		repo := realTempDir(t)
		if err := os.WriteFile(filepath.Join(repo, "s\xff.sh"), []byte("echo hi"), 0o644); err != nil {
			t.Skip("this file system only allows UTF-8 names")
		}
		// The name above becomes this one in JSON. It's skipped on its own because it leads into .git.
		writeTestFile(t, filepath.Join(repo, ".git", "config"), "token")
		symlink(t, ".git/config", filepath.Join(repo, "s\uFFFD.sh"))
		pattern := "s*.sh"
		got, errs := resolveScriptPaths([]fleet.BaseItem{{Paths: &pattern}}, repo, nopLogf, testPathResolver(t, repo))
		require.Len(t, errs, 1)
		require.ErrorContains(t, errs[0], "must be valid UTF-8")
		assert.Empty(t, got)
	})

	t.Run("still logs skipped files inside", func(t *testing.T) {
		t.Parallel()
		var logs strings.Builder
		_, err := expandGlobPattern("../lib/*", fleets, "script", GlobExpandOptions{
			AllowedExtensions: allowedScriptExtensions, Resolver: testPathResolver(t, repo),
			LogFn: func(format string, args ...any) { fmt.Fprintf(&logs, format, args...) },
		})
		require.NoError(t, err)
		assert.Contains(t, logs.String(), "notes.txt")
	})
}

func TestGitOpsPathExtension(t *testing.T) {
	t.Parallel()

	parse := func(t *testing.T, controls, file string) error {
		dir := t.TempDir()
		writeTestFile(t, filepath.Join(dir, file), testDeclaration)
		_, err := gitOpsFromStringInDir(t, dir, getGlobalConfig([]string{"controls"})+fmt.Sprintf(controls, file))
		return err
	}
	const scripts = "controls:\n  scripts:\n    - path: %s\n"
	const assets = "controls:\n  apple_settings:\n    assets:\n      - path: %s\n"

	for _, file := range []string{"a.sh", "a.SH", "a.ps1", "a.py"} {
		require.NoError(t, parse(t, scripts, file), file)
	}
	for _, file := range []string{"a.json", "a.JSON"} {
		require.NoError(t, parse(t, assets, file), file)
	}
	for _, file := range []string{"a.txt", "id_rsa"} {
		require.ErrorContains(t, parse(t, scripts, file), fmt.Sprintf(`script "path" %q must have one of these extensions: .ps1, .py, .sh`, file))
	}
	require.ErrorContains(t, parse(t, assets, "a.txt"), `asset "path" "a.txt" must have one of these extensions: .json`)
}

func TestGitOpsNoRootDir(t *testing.T) {
	t.Parallel()

	repo, _ := newEscapeRepo(t)
	writeTestFile(t, filepath.Join(repo, "fleets", "a.sh"), "echo hi")
	main := filepath.Join(repo, "fleets", "a.yml")
	options := GitOpsOptions{NoRootDir: true}

	writeTestFile(t, main, getGlobalConfig(nil))
	_, err := GitOpsFromFile(main, filepath.Dir(main), nil, nopLogf, options)
	require.NoError(t, err, "a config without file paths doesn't need a root")

	writeTestFile(t, main, getGlobalConfig([]string{"controls"})+"controls:\n  scripts:\n    - path: a.sh\n")
	_, err = GitOpsFromFile(main, filepath.Dir(main), nil, nopLogf, options)
	require.ErrorContains(t, err, "root directory couldn't be determined")
}
