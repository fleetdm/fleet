package main

import (
	"testing"

	"github.com/google/go-github/v93/github"
	"github.com/stretchr/testify/require"
)

func TestArtifactURLs(t *testing.T) {
	artifacts := func(names ...string) []*github.Artifact {
		var list []*github.Artifact
		for _, name := range names {
			list = append(list, &github.Artifact{Name: new(name), ArchiveDownloadURL: new("https://example.com/" + name)})
		}
		return list
	}
	for _, tc := range []struct {
		name      string
		artifacts []*github.Artifact
		want      map[string]string
	}{
		{
			name: "tag run with the signed archives",
			artifacts: artifacts("unsigned-dll-amd64", "unsigned-exe-amd64", "signed-dll-arm64", "signed-exe-arm64",
				"windows-sign-in-amd64.tar.gz", "windows-sign-in-arm64.tar.gz"),
			want: map[string]string{
				"windows":       "https://example.com/windows-sign-in-amd64.tar.gz",
				"windows-arm64": "https://example.com/windows-sign-in-arm64.tar.gz",
			},
		},
		{
			name:      "run still packaging",
			artifacts: artifacts("unsigned-dll-amd64", "signed-dll-amd64", "windows-sign-in-amd64.tar.gz"),
			want:      map[string]string{"windows": "https://example.com/windows-sign-in-amd64.tar.gz"},
		},
		{
			name:      "pull request run with unsigned binaries only",
			artifacts: artifacts("unsigned-dll-amd64", "unsigned-exe-amd64", "unsigned-dll-arm64", "unsigned-exe-arm64"),
			want:      map[string]string{},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, artifactURLs(tc.artifacts, windowsSignInArtifactNames))
		})
	}
}

func TestFindRun(t *testing.T) {
	const (
		tag         = "orbit-v1.2.3"
		branch      = "release-osqueryd-v1.2.3"
		commit      = "1111111111111111111111111111111111111111"
		otherCommit = "2222222222222222222222222222222222222222"
		oldCommit   = "3333333333333333333333333333333333333333"
		fleetRepo   = "fleetdm/fleet"
		otherRepo   = "someone/fleet"
	)
	run := func(id int64, repo, branch, event, sha string) *github.WorkflowRun {
		return &github.WorkflowRun{
			ID: new(id), HeadBranch: new(branch), Event: new(event), HeadSHA: new(sha),
			HeadRepository: &github.Repository{FullName: new(repo)},
		}
	}
	noRepo := run(12, fleetRepo, tag, "push", commit)
	noRepo.HeadRepository = nil
	// Newest first, as the API lists them.
	runs := []*github.WorkflowRun{
		noRepo,
		run(11, otherRepo, tag, "push", commit),
		run(10, otherRepo, tag, "pull_request", commit),
		run(9, otherRepo, branch, "pull_request", commit),
		run(8, otherRepo, branch, "pull_request", otherCommit),
		run(7, fleetRepo, branch, "push", commit),
		run(6, fleetRepo, branch, "pull_request", commit),
		run(5, fleetRepo, branch, "pull_request", oldCommit),
		run(4, fleetRepo, tag, "pull_request", commit),
		run(3, fleetRepo, "main", "push", commit),
		run(2, fleetRepo, tag, "push", commit),
		run(1, fleetRepo, tag, "push", oldCommit),
	}
	for _, tc := range []struct {
		name       string
		headBranch string
		filter     runFilter
		want       int64
	}{
		{"the tag's push run for its commit", tag, runFilter{event: "push", headSHA: commit}, 2},
		{"an older tag's push run", tag, runFilter{event: "push", headSHA: oldCommit}, 1},
		{"no push run for the commit", tag, runFilter{event: "push", headSHA: otherCommit}, 0},
		{"the branch's pull request run for its commit", branch, runFilter{event: "pull_request", headSHA: commit}, 6},
		{"no pull request run for the commit", branch, runFilter{event: "pull_request", headSHA: otherCommit}, 0},
		{"no filter matches nothing", tag, runFilter{}, 0},
		{"no commit matches nothing", tag, runFilter{event: "push"}, 0},
		{"no event matches nothing", tag, runFilter{headSHA: commit}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := findRun(runs, tc.headBranch, tc.filter)
			if tc.want == 0 {
				require.Nil(t, got)
				return
			}
			require.NotNil(t, got)
			require.Equal(t, tc.want, got.GetID())
		})
	}
}

func TestDownloadComponentsRequiresFilter(t *testing.T) {
	for _, filter := range []runFilter{{}, {event: "push"}, {headSHA: "1111111111111111111111111111111111111111"}} {
		err := downloadComponents("workflow.yml", "orbit-v1.2.3", nil, filter, t.TempDir(), "", "", false)
		require.ErrorContains(t, err, "event and commit are required")
	}
}
