package fleetctl

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/fleetdm/fleet/v4/cmd/fleetctl/fleetctl/testing_utils"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/service"
	"github.com/stretchr/testify/require"
)

func TestGitOpsRootDir(t *testing.T) {
	// Cannot run t.Parallel() because it sets environment variables and changes the working directory

	_, ds := testing_utils.RunServerWithMockedDS(t, &service.TestServerOpts{License: &fleet.LicenseInfo{Tier: fleet.TierPremium}})
	setupEmptyGitOpsMocks(ds)

	// The parent has a repo and a directory next to it.
	parent, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	repo, shared := filepath.Join(parent, "repo"), filepath.Join(parent, "shared")
	for _, dir := range []string{filepath.Join(repo, "fleets"), filepath.Join(repo, "lib"), shared} {
		require.NoError(t, os.MkdirAll(dir, 0o755))
	}
	for _, file := range []string{filepath.Join(shared, "options.yml"), filepath.Join(repo, "lib", "options.yml")} {
		require.NoError(t, os.WriteFile(file, []byte("config: {}\n"), 0o644))
	}
	writeConfig := func(t *testing.T, dir, agentOptionsPath string) string {
		agentOptions := "agent_options:\n"
		if agentOptionsPath != "" {
			agentOptions += "  path: " + agentOptionsPath + "\n"
		}
		return writeGitOpsFile(t, dir, fmt.Sprintf(`
controls:
reports:
policies:
%sorg_settings:
  server_settings:
    server_url: https://fleet.example.com
  org_info:
    org_name: Root dir test
  secrets:
`, agentOptions))
	}
	run := func(args ...string) error {
		_, err := runAppNoChecks(append([]string{"gitops", "--dry-run"}, args...))
		return err
	}

	const outside = "leads outside the GitOps root directory"

	t.Run("working directory elsewhere", func(t *testing.T) {
		require.NoError(t, run("-f", writeConfig(t, repo, "lib/options.yml")))
		require.ErrorContains(t, run("-f", writeConfig(t, repo, "../shared/options.yml")), outside)
	})

	t.Run("working directory", func(t *testing.T) {
		fleetFile := filepath.Join(repo, "fleets", "fleet.yml")
		require.NoError(t, os.WriteFile(fleetFile, []byte("name: Fleet A\nsettings:\n  secrets:\ncontrols:\nreports:\npolicies:\nagent_options:\n  path: ../lib/options.yml\n"), 0o644))
		writeConfig(t, repo, "lib/options.yml")

		t.Chdir(repo)
		require.NoError(t, run("-f", "global.yml"))
		require.NoError(t, run("-f", "fleets/fleet.yml"))

		t.Chdir(filepath.Join(repo, "fleets"))
		require.NoError(t, run("-f", "../global.yml"))
		require.NoError(t, run("-f", "../global.yml", "-f", "fleet.yml"))
		require.ErrorContains(t, run("-f", "fleet.yml"), "Run fleetctl from the top directory of your GitOps repository")

		writeConfig(t, repo, "../shared/options.yml")
		require.ErrorContains(t, run("-f", "../global.yml"), outside)
		t.Chdir(repo)
		require.ErrorContains(t, run("-f", "global.yml"), outside)
	})

	t.Run("no safe root", func(t *testing.T) {
		// The closest directory that has both files is the home directory.
		t.Setenv("HOME", parent)
		t.Setenv("USERPROFILE", parent) // used instead of HOME on Windows
		fleetFile := filepath.Join(shared, "fleet.yml")
		require.NoError(t, os.WriteFile(fleetFile, []byte("name: Fleet A\nsettings:\n  secrets:\ncontrols:\nreports:\npolicies:\nagent_options:\n"), 0o644))

		err := run("-f", writeConfig(t, repo, "lib/options.yml"), "-f", fleetFile)
		require.ErrorContains(t, err, "root directory couldn't be determined")
		require.NoError(t, run("-f", writeConfig(t, repo, ""), "-f", fleetFile), "no root is needed without file paths")
	})
}
