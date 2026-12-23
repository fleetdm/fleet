package main

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fleetdm/fleet/v4/orbit/pkg/constant"
	"github.com/fleetdm/fleet/v4/pkg/fleethttp"
	"github.com/google/go-github/v93/github"
	"github.com/urfave/cli/v2"
)

func main() {
	app := cli.NewApp()
	app.Name = "download-artifacts"
	app.Usage = "CLI to download TUF artifacts from Github Actions"
	app.Commands = []*cli.Command{
		orbitCommand(),
		desktopCommand(),
		osquerydCommand(),
		windowsSignInCommand(),
	}
	if err := app.Run(os.Args); err != nil {
		fmt.Fprintf(os.Stdout, "Error: %+v\n", err)
		os.Exit(1)
	}
}

func orbitCommand() *cli.Command {
	var (
		gitTag          string
		gitCommit       string
		outputDirectory string
		githubUsername  string
		githubAPIToken  string
		retry           bool
	)
	return &cli.Command{
		Name:  "orbit",
		Usage: "Fetch orbit executables from the goreleaser-orbit.yaml action",
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:        "git-tag",
				EnvVars:     []string{"DOWNLOAD_ARTIFACTS_GIT_TAG"},
				Required:    true,
				Destination: &gitTag,
				Usage:       "git tag generated for the orbit release",
			},
			&cli.StringFlag{
				Name:        "git-commit",
				EnvVars:     []string{"DOWNLOAD_ARTIFACTS_GIT_COMMIT"},
				Required:    true,
				Destination: &gitCommit,
				Usage:       "commit the git tag points to",
			},
			&cli.StringFlag{
				Name:        "output-directory",
				EnvVars:     []string{"DOWNLOAD_ARTIFACTS_OUTPUT_DIRECTORY"},
				Required:    true,
				Destination: &outputDirectory,
				Usage:       "name of the output directory to create and download the orbit executables",
			},
			&cli.StringFlag{
				Name:        "github-username",
				EnvVars:     []string{"DOWNLOAD_ARTIFACTS_GITHUB_USERNAME"},
				Required:    true,
				Destination: &githubUsername,
				Usage:       "Github username",
			},
			&cli.StringFlag{
				Name:        "github-api-token",
				EnvVars:     []string{"DOWNLOAD_ARTIFACTS_GITHUB_API_TOKEN"},
				Required:    true,
				Destination: &githubAPIToken,
				Usage:       "Github API token (https://github.com/settings/tokens)",
			},
			&cli.BoolFlag{
				Name:        "retry",
				EnvVars:     []string{"DOWNLOAD_ARTIFACTS_RETRY"},
				Destination: &retry,
				Usage:       "Whether to retry if the artifact doesn't exist yet",
			},
		},
		Action: func(c *cli.Context) error {
			return downloadComponents("goreleaser-orbit.yaml", gitTag, map[string]string{
				"macos":         "orbit-macos",
				"linux":         "orbit-linux",
				"linux-arm64":   "orbit-linux-arm64",
				"windows":       "orbit-windows",
				"windows-arm64": "orbit-windows-arm64",
			}, runFilter{event: "push", headSHA: gitCommit}, outputDirectory, githubUsername, githubAPIToken, retry)
		},
	}
}

func desktopCommand() *cli.Command {
	var (
		gitTag          string
		gitCommit       string
		outputDirectory string
		githubUsername  string
		githubAPIToken  string
		retry           bool
	)
	return &cli.Command{
		Name:  "desktop",
		Usage: "Fetch Fleet Desktop executables from the generate-desktop-targets.yml action",
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:        "git-tag",
				EnvVars:     []string{"DOWNLOAD_ARTIFACTS_GIT_TAG"},
				Required:    true,
				Destination: &gitTag,
				Usage:       "git tag generated for the desktop release",
			},
			&cli.StringFlag{
				Name:        "git-commit",
				EnvVars:     []string{"DOWNLOAD_ARTIFACTS_GIT_COMMIT"},
				Required:    true,
				Destination: &gitCommit,
				Usage:       "commit the git tag points to",
			},
			&cli.StringFlag{
				Name:        "output-directory",
				EnvVars:     []string{"DOWNLOAD_ARTIFACTS_OUTPUT_DIRECTORY"},
				Required:    true,
				Destination: &outputDirectory,
				Usage:       "name of the output directory to create and download the Fleet Desktop executables",
			},
			&cli.StringFlag{
				Name:        "github-username",
				EnvVars:     []string{"DOWNLOAD_ARTIFACTS_GITHUB_USERNAME"},
				Required:    true,
				Destination: &githubUsername,
				Usage:       "Github username",
			},
			&cli.StringFlag{
				Name:        "github-api-token",
				EnvVars:     []string{"DOWNLOAD_ARTIFACTS_GITHUB_API_TOKEN"},
				Required:    true,
				Destination: &githubAPIToken,
				Usage:       "Github API token (https://github.com/settings/tokens)",
			},
			&cli.BoolFlag{
				Name:        "retry",
				EnvVars:     []string{"DOWNLOAD_ARTIFACTS_RETRY"},
				Destination: &retry,
				Usage:       "Whether to retry if the artifact doesn't exist yet",
			},
		},
		Action: func(c *cli.Context) error {
			return downloadComponents("generate-desktop-targets.yml", gitTag, map[string]string{
				"macos":         "desktop.app.tar.gz",
				"linux":         "desktop.tar.gz",
				"linux-arm64":   "desktop-arm64.tar.gz",
				"windows":       "fleet-desktop.exe",
				"windows-arm64": "fleet-desktop-arm64.exe",
			}, runFilter{event: "push", headSHA: gitCommit}, outputDirectory, githubUsername, githubAPIToken, retry)
		},
	}
}

func downloadAndExtractZip(client *http.Client, githubUsername string, githubAPIToken string, urlPath string, destPath string) error {
	zipFile, err := os.CreateTemp("", "file.zip")
	if err != nil {
		return fmt.Errorf("create file: %w", err)
	}
	defer zipFile.Close()
	defer os.Remove(zipFile.Name())

	req, err := http.NewRequest(http.MethodGet, urlPath, nil)
	if err != nil {
		return err
	}
	req.SetBasicAuth(githubUsername, githubAPIToken)

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("could not download %s: %w", urlPath, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("could not download %s: received http status code %s", urlPath, resp.Status)
	}
	_, err = io.Copy(zipFile, resp.Body)
	if err != nil {
		return fmt.Errorf("could not write %s: %w", zipFile.Name(), err)
	}

	// Open the downloaded file for reading. With zip, we cannot unzip directly from resp.Body
	zipReader, err := zip.OpenReader(zipFile.Name())
	if err != nil {
		return fmt.Errorf("could not open %s: %w", zipFile.Name(), err)
	}
	defer zipReader.Close()

	err = os.MkdirAll(filepath.Dir(destPath), 0o755)
	if err != nil {
		return fmt.Errorf("could not create directory %s: %w", filepath.Dir(destPath), err)
	}

	// Extract each file in the archive
	for _, archiveReader := range zipReader.File {
		err = extractZipFile(archiveReader, destPath)
		if err != nil {
			return err
		}
	}

	return nil
}

func extractZipFile(archiveReader *zip.File, destPath string) error {
	if archiveReader.FileInfo().Mode()&os.ModeSymlink != 0 {
		// Skip symlinks for security reasons
		return nil
	}

	// Open the file in the archive
	archiveFile, err := archiveReader.Open()
	if err != nil {
		return fmt.Errorf("could not open archive %s: %w", archiveReader.Name, err)
	}
	defer archiveFile.Close()

	// Clean the archive path to prevent extracting files outside the destination.
	archivePath := filepath.Clean(archiveReader.Name)
	if strings.HasPrefix(archivePath, ".."+string(filepath.Separator)) {
		// Skip relative paths for security reasons
		return nil
	}
	// Prepare to write the file
	finalPath := filepath.Join(destPath, archivePath)

	// Check if the file to extract is just a directory
	if archiveReader.FileInfo().IsDir() {
		err = os.MkdirAll(finalPath, 0o755)
		if err != nil {
			return fmt.Errorf("could not create directory %s: %w", finalPath, err)
		}
	} else {
		// Create all needed directories
		if err := os.MkdirAll(filepath.Dir(finalPath), 0o755); err != nil {
			return fmt.Errorf("could not create directory %s: %w", filepath.Dir(finalPath), err)
		}

		// Prepare to write the destination file
		destinationFile, err := os.OpenFile(finalPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, archiveReader.Mode())
		if err != nil {
			return fmt.Errorf("could not open file %s: %w", finalPath, err)
		}
		defer destinationFile.Close()

		// Write the destination file
		// Ignoring gosec's G110 warning as these are artifacts downloaded from Fleet's Github.
		if _, err = io.Copy(destinationFile, archiveFile); err != nil { //nolint:gosec
			return fmt.Errorf("could not write file %s: %w", finalPath, err)
		}
	}
	return nil
}

func windowsSignInCommand() *cli.Command {
	var (
		gitTag          string
		gitCommit       string
		outputDirectory string
		githubUsername  string
		githubAPIToken  string
		retry           bool
	)
	return &cli.Command{
		Name:  "windows-sign-in",
		Usage: "Fetch the windows-sign-in archives from the build-windows-sign-in.yml action",
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:        "git-tag",
				EnvVars:     []string{"DOWNLOAD_ARTIFACTS_GIT_TAG"},
				Required:    true,
				Destination: &gitTag,
				Usage:       "git tag generated for the windows-sign-in release",
			},
			&cli.StringFlag{
				Name:        "git-commit",
				EnvVars:     []string{"DOWNLOAD_ARTIFACTS_GIT_COMMIT"},
				Required:    true,
				Destination: &gitCommit,
				Usage:       "commit the git tag points to",
			},
			&cli.StringFlag{
				Name:        "output-directory",
				EnvVars:     []string{"DOWNLOAD_ARTIFACTS_OUTPUT_DIRECTORY"},
				Required:    true,
				Destination: &outputDirectory,
				Usage:       "name of the output directory to create and download the windows-sign-in archives",
			},
			&cli.StringFlag{
				Name:        "github-username",
				EnvVars:     []string{"DOWNLOAD_ARTIFACTS_GITHUB_USERNAME"},
				Required:    true,
				Destination: &githubUsername,
				Usage:       "Github username",
			},
			&cli.StringFlag{
				Name:        "github-api-token",
				EnvVars:     []string{"DOWNLOAD_ARTIFACTS_GITHUB_API_TOKEN"},
				Required:    true,
				Destination: &githubAPIToken,
				Usage:       "Github API token (https://github.com/settings/tokens)",
			},
			&cli.BoolFlag{
				Name:        "retry",
				EnvVars:     []string{"DOWNLOAD_ARTIFACTS_RETRY"},
				Destination: &retry,
				Usage:       "Whether to retry if the artifact doesn't exist yet",
			},
		},
		Action: func(c *cli.Context) error {
			// The tag's own push run: pull request runs hold no signed archives.
			return downloadComponents("build-windows-sign-in.yml", gitTag, windowsSignInArtifactNames,
				runFilter{event: "push", headSHA: gitCommit}, outputDirectory, githubUsername, githubAPIToken, retry)
		},
	}
}

// windowsSignInArtifactNames are the signed archives the workflow's package job uploads; a run also holds unsigned binaries.
var windowsSignInArtifactNames = map[string]string{
	"windows":       "windows-sign-in-amd64.tar.gz",
	"windows-arm64": "windows-sign-in-arm64.tar.gz",
}

const (
	repoOwner = "fleetdm"
	repoName  = "fleet"
)

// runFilter pins the run lookup to a release's own build. Both fields are required.
type runFilter struct {
	event   string
	headSHA string
}

// findRun returns the newest run for headBranch that matches filter and was built from Fleet's repository.
func findRun(runs []*github.WorkflowRun, headBranch string, filter runFilter) *github.WorkflowRun {
	if headBranch == "" || filter.event == "" || filter.headSHA == "" {
		return nil
	}
	for _, wr := range runs {
		if wr.GetHeadBranch() == headBranch &&
			wr.GetEvent() == filter.event &&
			wr.GetHeadSHA() == filter.headSHA &&
			wr.GetHeadRepository().GetFullName() == repoOwner+"/"+repoName {
			return wr
		}
	}
	return nil
}

// artifactURLs maps each platform in artifactNames to the download URL of its artifact in a run.
func artifactURLs(artifacts []*github.Artifact, artifactNames map[string]string) map[string]string {
	urls := make(map[string]string)
	for _, artifact := range artifacts {
		found := false
		for platform, name := range artifactNames {
			if artifact.GetName() == name {
				urls[platform] = artifact.GetArchiveDownloadURL()
				found = true
			}
		}
		if !found {
			fmt.Printf("skipping artifact name: %q\n", artifact.GetName())
		}
	}
	return urls
}

func downloadComponents(workflowName string, headBranch string, artifactNames map[string]string, filter runFilter, outputDirectory string,
	githubUsername string, githubAPIToken string, retry bool,
) error {
	if filter.event == "" || filter.headSHA == "" {
		return errors.New("the workflow run's event and commit are required")
	}
	if err := os.RemoveAll(outputDirectory); err != nil {
		return err
	}
	for osPath := range artifactNames {
		if err := os.MkdirAll(filepath.Join(outputDirectory, osPath), constant.DefaultDirMode); err != nil {
			return err
		}
	}
	ctx := context.Background()
	var workflowRun *github.WorkflowRun
	gc, err := github.NewClient(github.WithHTTPClient(fleethttp.NewClient()))
	if err != nil {
		return err
	}
	for {
		workflow, _, err := gc.Actions.GetWorkflowByFileName(ctx, repoOwner, repoName, workflowName)
		if err != nil {
			return err
		}
		// Also filter on the server, so the run isn't missed past the first page.
		opts := &github.ListWorkflowRunsOptions{Branch: headBranch, Event: filter.event, HeadSHA: filter.headSHA}
		workflowRuns, _, err := gc.Actions.ListWorkflowRunsByID(ctx, repoOwner, repoName, *workflow.ID, opts)
		if err != nil {
			return err
		}
		workflowRun = findRun(workflowRuns.WorkflowRuns, headBranch, filter)
		if workflowRun != nil || !retry {
			break
		}
		fmt.Printf("Workflow not available yet, it might be queued, retrying in 60s...\n")
		fmt.Printf("Looking for workflow: %s\n", workflowName)
		fmt.Printf("Looking for branch/tag: %s\n", headBranch)
		fmt.Printf("Looking for commit: %s (event: %s)\n", filter.headSHA, filter.event)
		fmt.Printf("Recent workflow runs found:\n")
		for i, wr := range workflowRuns.WorkflowRuns {
			if i >= 5 {
				break
			}
			fmt.Printf("  - Branch: %s, Status: %s, Conclusion: %s, URL: %s\n", *wr.HeadBranch, *wr.Status, wr.GetConclusion(), *wr.HTMLURL)
		}
		time.Sleep(60 * time.Second)
	}
	if workflowRun == nil {
		return fmt.Errorf("workflow run for %s at commit %s not found", headBranch, filter.headSHA)
	}
	fmt.Printf("Found workflow run:\n")
	fmt.Printf("  Workflow: %s\n", workflowName)
	fmt.Printf("  Branch/Tag: %s\n", headBranch)
	fmt.Printf("  Commit: %s\n", filter.headSHA)
	fmt.Printf("  Run ID: %d\n", *workflowRun.ID)
	fmt.Printf("  Status: %s\n", *workflowRun.Status)
	fmt.Printf("  Conclusion: %s\n", workflowRun.GetConclusion())
	fmt.Printf("  URL: %s\n", *workflowRun.HTMLURL)
	var urls map[string]string
	for {
		artifactList, _, err := gc.Actions.ListWorkflowRunArtifacts(ctx, repoOwner, repoName, *workflowRun.ID, nil)
		if err != nil {
			return err
		}
		urls = artifactURLs(artifactList.Artifacts, artifactNames)
		if len(urls) == len(artifactNames) || !retry {
			break
		}
		fmt.Printf("All artifacts are not available yet, the workflow might still be running, retrying in 60s...\n")
		fmt.Printf("Workflow Run ID: %d\n", *workflowRun.ID)
		fmt.Printf("Workflow Run URL: %s\n", *workflowRun.HTMLURL)
		fmt.Printf("Artifacts found (%d/%d):\n", len(urls), len(artifactNames))
		for platform := range urls {
			fmt.Printf("  ✓ %s (%s)\n", platform, artifactNames[platform])
		}
		var missing []string
		for platform, artifactName := range artifactNames {
			if _, found := urls[platform]; !found {
				missing = append(missing, fmt.Sprintf("  ✗ %s (%s)", platform, artifactName))
			}
		}
		if len(missing) > 0 {
			fmt.Printf("Artifacts missing:\n")
			for _, m := range missing {
				fmt.Printf("%s\n", m)
			}
		}
		time.Sleep(60 * time.Second)
	}
	if len(urls) != len(artifactNames) {
		return fmt.Errorf("missing some artifact: %+v", urls)
	}
	for osName, downloadURL := range urls {
		outputDir := filepath.Join(outputDirectory, osName)
		fmt.Printf("Downloading and extracting %s into %s...\n", downloadURL, outputDir)
		if err := downloadAndExtractZip(fleethttp.NewClient(fleethttp.WithNoTimeout()), githubUsername, githubAPIToken, downloadURL, outputDir); err != nil {
			return err
		}
	}
	return nil
}

func osquerydCommand() *cli.Command {
	var (
		gitBranch       string
		gitCommit       string
		outputDirectory string
		githubUsername  string
		githubAPIToken  string
		retry           bool
	)
	return &cli.Command{
		Name:  "osqueryd",
		Usage: "Fetch osqueryd executables from the generate-osqueryd-targets.yml action",
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:        "git-branch",
				EnvVars:     []string{"DOWNLOAD_ARTIFACTS_GIT_BRANCH"},
				Required:    true,
				Destination: &gitBranch,
				Usage:       "branch name used to bump the osqueryd version",
			},
			&cli.StringFlag{
				Name:        "git-commit",
				EnvVars:     []string{"DOWNLOAD_ARTIFACTS_GIT_COMMIT"},
				Required:    true,
				Destination: &gitCommit,
				Usage:       "head commit of the git branch",
			},
			&cli.StringFlag{
				Name:        "output-directory",
				EnvVars:     []string{"DOWNLOAD_ARTIFACTS_OUTPUT_DIRECTORY"},
				Required:    true,
				Destination: &outputDirectory,
				Usage:       "name of the output directory to create and download the osqueryd executables",
			},
			&cli.StringFlag{
				Name:        "github-username",
				EnvVars:     []string{"DOWNLOAD_ARTIFACTS_GITHUB_USERNAME"},
				Required:    true,
				Destination: &githubUsername,
				Usage:       "Github username",
			},
			&cli.StringFlag{
				Name:        "github-api-token",
				EnvVars:     []string{"DOWNLOAD_ARTIFACTS_GITHUB_API_TOKEN"},
				Required:    true,
				Destination: &githubAPIToken,
				Usage:       "Github API token (https://github.com/settings/tokens)",
			},
			&cli.BoolFlag{
				Name:        "retry",
				EnvVars:     []string{"DOWNLOAD_ARTIFACTS_RETRY"},
				Destination: &retry,
				Usage:       "Whether to retry if the artifact doesn't exist yet",
			},
		},
		Action: func(c *cli.Context) error {
			// osqueryd is built by the version bump PR, not by a tag push.
			return downloadComponents("generate-osqueryd-targets.yml", gitBranch, map[string]string{
				"macos":         "osqueryd.app.tar.gz",
				"linux":         "osqueryd",
				"linux-arm64":   "osqueryd-arm64",
				"windows":       "osqueryd.exe",
				"windows-arm64": "osqueryd-arm64.exe",
			}, runFilter{event: "pull_request", headSHA: gitCommit}, outputDirectory, githubUsername, githubAPIToken, retry)
		},
	}
}
