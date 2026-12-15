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
