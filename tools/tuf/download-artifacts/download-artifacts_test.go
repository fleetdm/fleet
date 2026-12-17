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
	const tag, commit = "windows-sign-in-v1.2.3", "1111111111111111111111111111111111111111"
	run := func(id int64, branch, event, sha string) *github.WorkflowRun {
		return &github.WorkflowRun{ID: new(id), HeadBranch: new(branch), Event: new(event), HeadSHA: new(sha)}
	}
	// Newest first, as the API lists them.
	runs := []*github.WorkflowRun{
		run(5, tag, "pull_request", commit),
		run(4, tag, "pull_request", "2222222222222222222222222222222222222222"),
		run(3, "main", "push", commit),
		run(2, tag, "push", commit),
		run(1, tag, "push", "3333333333333333333333333333333333333333"),
	}
	for _, tc := range []struct {
		name   string
		filter runFilter
		want   int64
	}{
		{"the tag's push run for its commit", runFilter{event: "push", headSHA: commit}, 2},
		{"an older tag's push run", runFilter{event: "push", headSHA: "3333333333333333333333333333333333333333"}, 1},
		{"no push run for the commit", runFilter{event: "push", headSHA: "2222222222222222222222222222222222222222"}, 0},
		{"no filter takes the newest run for the name", runFilter{}, 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := findRun(runs, tag, tc.filter)
			if tc.want == 0 {
				require.Nil(t, got)
				return
			}
			require.NotNil(t, got)
			require.Equal(t, tc.want, got.GetID())
		})
	}
}
