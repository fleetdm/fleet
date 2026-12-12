package service

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func makePNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.RGBA{R: 0, G: 128, B: 0, A: 255})
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, img))
	return buf.Bytes()
}

func makeJPEG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.RGBA{R: 0, G: 128, B: 0, A: 255})
	var buf bytes.Buffer
	require.NoError(t, jpeg.Encode(&buf, img, nil))
	return buf.Bytes()
}

func writeTempFile(t *testing.T, name string, body []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	require.NoError(t, os.WriteFile(path, body, 0o600))
	return path
}

func TestValidateOrgLogoFile(t *testing.T) {
	t.Parallel()

	t.Run("accepts png", func(t *testing.T) {
		assert.NoError(t, validateOrgLogoFile(writeTempFile(t, "logo.png", makePNG(t))))
	})
	t.Run("accepts jpeg", func(t *testing.T) {
		assert.NoError(t, validateOrgLogoFile(writeTempFile(t, "logo.jpg", makeJPEG(t))))
	})
	t.Run("accepts svg", func(t *testing.T) {
		svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="1" height="1"></svg>`)
		assert.NoError(t, validateOrgLogoFile(writeTempFile(t, "logo.svg", svg)))
	})
	t.Run("rejects unknown format", func(t *testing.T) {
		err := validateOrgLogoFile(writeTempFile(t, "logo.txt", []byte("not an image")))
		require.Error(t, err)
		assert.ErrorContains(t, err, "PNG, JPEG, WebP, or SVG")
	})
	t.Run("rejects oversized file", func(t *testing.T) {
		// fleet.ValidateOrgLogoBytes fires its size check before
		// image.DecodeConfig, so the body content doesn't need to
		// decode as a real image.
		body := make([]byte, orgLogoMaxFileSize+1)
		err := validateOrgLogoFile(writeTempFile(t, "big.png", body))
		require.Error(t, err)
		assert.ErrorContains(t, err, "100KB or less")
	})
	t.Run("missing file", func(t *testing.T) {
		err := validateOrgLogoFile(filepath.Join(t.TempDir(), "absent.png"))
		require.Error(t, err)
	})
}

func TestPlanAndStripOrgLogos(t *testing.T) {
	t.Parallel()

	c := &Client{}
	logFn := func(string, ...any) {}
	dir := t.TempDir()
	pngPath := filepath.Join(dir, "logo.png")
	require.NoError(t, os.WriteFile(pngPath, makePNG(t), 0o600))

	orgSettings := func(orgInfo map[string]any) map[string]any {
		return map[string]any{"org_info": orgInfo}
	}

	t.Run("path key plans upload and strips the URL key for the mode", func(t *testing.T) {
		os := orgSettings(map[string]any{
			"org_logo_path_dark_mode": "logo.png",
			"org_logo_url_dark_mode":  "",
		})
		actions, err := c.planAndStripOrgLogos(os, dir, false, logFn)
		require.NoError(t, err)
		require.Len(t, actions, 1)
		assert.Equal(t, fleet.OrgLogoModeDark, actions[0].mode)
		assert.NotEmpty(t, actions[0].uploadPath)

		orgInfo := os["org_info"].(map[string]any)
		for _, k := range []string{"org_logo_path_dark_mode", "org_logo_url_dark_mode"} {
			_, present := orgInfo[k]
			assert.False(t, present, "%s should be stripped (PUT controls the stored URL)", k)
		}
	})

	t.Run("external URL set rides on the PATCH", func(t *testing.T) {
		// Switching path → URL must preserve the new URL.
		os := orgSettings(map[string]any{
			"org_logo_url_dark_mode": "https://example.com/logo.png",
		})
		actions, err := c.planAndStripOrgLogos(os, dir, false, logFn)
		require.NoError(t, err)
		assert.Empty(t, actions, "URL changes ride on the PATCH; no follow-up action")

		orgInfo := os["org_info"].(map[string]any)
		assert.Equal(t, "https://example.com/logo.png", orgInfo["org_logo_url_dark_mode"])
	})

	t.Run("explicit empty URL is sent as empty", func(t *testing.T) {
		os := orgSettings(map[string]any{
			"org_logo_url_light_mode": "",
		})
		actions, err := c.planAndStripOrgLogos(os, dir, false, logFn)
		require.NoError(t, err)
		assert.Empty(t, actions)

		orgInfo := os["org_info"].(map[string]any)
		assert.Contains(t, orgInfo, "org_logo_url_light_mode")
		assert.Empty(t, orgInfo["org_logo_url_light_mode"])
		assert.NotContains(t, orgInfo, "org_logo_url_light_background")
	})

	t.Run("empty path key clears the URL field", func(t *testing.T) {
		// `org_logo_path_dark_mode: ""` (path key only, no URL key in YAML)
		// must produce a PATCH that clears the URL field.
		os := orgSettings(map[string]any{
			"org_logo_path_dark_mode": "",
		})
		actions, err := c.planAndStripOrgLogos(os, dir, false, logFn)
		require.NoError(t, err)
		assert.Empty(t, actions)

		orgInfo := os["org_info"].(map[string]any)
		_, pathPresent := orgInfo["org_logo_path_dark_mode"]
		assert.False(t, pathPresent, "path key should be stripped")
		assert.Contains(t, orgInfo, "org_logo_url_dark_mode")
		assert.Empty(t, orgInfo["org_logo_url_dark_mode"], "URL key must be in the PATCH as \"\"")
	})

	t.Run("missing keys preserve current state", func(t *testing.T) {
		os := orgSettings(map[string]any{"org_name": "ACME"})
		actions, err := c.planAndStripOrgLogos(os, dir, false, logFn)
		require.NoError(t, err)
		assert.Empty(t, actions, "absent keys must not trigger any action")
	})

	t.Run("both path and url for same mode rejected", func(t *testing.T) {
		os := orgSettings(map[string]any{
			"org_logo_path_dark_mode": "logo.png",
			"org_logo_url_dark_mode":  "https://example.com/logo.png",
		})
		_, err := c.planAndStripOrgLogos(os, dir, false, logFn)
		require.Error(t, err)
		assert.ErrorContains(t, err, "cannot specify both")
	})

	t.Run("missing org_info is no-op", func(t *testing.T) {
		actions, err := c.planAndStripOrgLogos(map[string]any{}, dir, false, logFn)
		require.NoError(t, err)
		assert.Empty(t, actions)
	})

	t.Run("both modes set are processed independently", func(t *testing.T) {
		os := orgSettings(map[string]any{
			"org_logo_path_dark_mode": "logo.png",
			"org_logo_url_light_mode": "https://example.com/light.png",
		})
		actions, err := c.planAndStripOrgLogos(os, dir, false, logFn)
		require.NoError(t, err)
		require.Len(t, actions, 1, "only the path-key mode queues an action; URL changes ride on the PATCH")
		assert.Equal(t, fleet.OrgLogoModeDark, actions[0].mode)
		assert.NotEmpty(t, actions[0].uploadPath, "dark mode should plan an upload")

		orgInfo := os["org_info"].(map[string]any)
		// Dark: the path and URL keys are stripped (PUT will set the URL).
		for _, k := range []string{"org_logo_path_dark_mode", "org_logo_url_dark_mode"} {
			_, present := orgInfo[k]
			assert.False(t, present, "%s should be stripped", k)
		}
		// Light: the URL rides on the PATCH.
		assert.Equal(t, "https://example.com/light.png", orgInfo["org_logo_url_light_mode"])
	})

	t.Run("missing path file surfaces a validation error", func(t *testing.T) {
		os := orgSettings(map[string]any{
			"org_logo_path_dark_mode": "does-not-exist.png",
		})
		_, err := c.planAndStripOrgLogos(os, dir, false, logFn)
		require.Error(t, err)
		require.ErrorContains(t, err, "dark")
		require.ErrorContains(t, err, "does-not-exist.png")
	})

	t.Run("invalid file format surfaces a validation error", func(t *testing.T) {
		badPath := filepath.Join(dir, "bad.png")
		require.NoError(t, os.WriteFile(badPath, []byte("not an image"), 0o600))
		settings := orgSettings(map[string]any{
			"org_logo_path_dark_mode": "bad.png",
		})
		_, err := c.planAndStripOrgLogos(settings, dir, false, logFn)
		require.Error(t, err)
		assert.ErrorContains(t, err, "PNG, JPEG, WebP, or SVG")
	})

	t.Run("dry run still validates and logs would-upload", func(t *testing.T) {
		var logs []string
		captureLog := func(format string, args ...any) {
			logs = append(logs, fmt.Sprintf(format, args...))
		}

		// Bad file should error in dry-run.
		osBad := orgSettings(map[string]any{
			"org_logo_path_dark_mode": "does-not-exist.png",
		})
		_, err := c.planAndStripOrgLogos(osBad, dir, true, captureLog)
		require.Error(t, err)

		// Valid file should plan an upload and log the would-upload line.
		osGood := orgSettings(map[string]any{
			"org_logo_path_dark_mode": "logo.png",
		})
		actions, err := c.planAndStripOrgLogos(osGood, dir, true, captureLog)
		require.NoError(t, err)
		require.Len(t, actions, 1)
		require.NotEmpty(t, logs)
		joined := strings.Join(logs, "\n")
		assert.Contains(t, joined, "would upload org logo (dark)")
	})
}

func TestPlanAndStripOrgLogosOmittedOrgInfo(t *testing.T) {
	t.Parallel()

	for name, orgSettings := range map[string]map[string]any{
		"omitted": {},
		"blank":   {"org_info": nil},
	} {
		t.Run(name, func(t *testing.T) {
			actions, err := (&Client{}).planAndStripOrgLogos(orgSettings, t.TempDir(), false, func(string, ...any) {})
			require.NoError(t, err)
			require.Empty(t, actions)
			require.Equal(t, map[string]any{"org_logo_url_light_mode": "", "org_logo_url_dark_mode": ""}, orgSettings["org_info"])
		})
	}
}

func TestApplyGitOpsOrgSettingsDefaultsSMTPPassword(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		name     string
		smtp     map[string]any
		expected any
	}{
		{"omitted is not sent", map[string]any{}, nil},
		{"blank is not sent", map[string]any{"password": nil}, nil},
		{"empty is not sent", map[string]any{"password": ""}, nil},
		{"string is sent", map[string]any{"password": "secret"}, "secret"},
		{"non-string is sent", map[string]any{"password": 123456}, 123456},
	} {
		t.Run(c.name, func(t *testing.T) {
			orgSettings := map[string]any{"smtp_settings": c.smtp}
			_, err := applyGitOpsOrgSettingsDefaults(orgSettings, nil)
			require.NoError(t, err)
			password, present := c.smtp["password"]
			require.Equal(t, c.expected != nil, present)
			require.Equal(t, c.expected, password)
		})
	}
}

func TestApplyGitOpsOrgSettingsDefaultsAIProvider(t *testing.T) {
	t.Parallel()

	current := &fleet.EnrichedAppConfig{}
	current.AIProvider = fleet.AIProviderSettings{
		Provider: fleet.AIProviderAnthropic,
		APIKey:   fleet.MaskedPassword,
		Models:   fleet.AIProviderModels{Low: "claude-low", High: "claude-high"},
	}

	t.Run("omitted clears it and warns", func(t *testing.T) {
		orgSettings := map[string]any{}
		resets, err := applyGitOpsOrgSettingsDefaults(orgSettings, current)
		require.NoError(t, err)
		require.Equal(t, map[string]any{"provider": "", "api_key": "", "models": map[string]any{"low": "", "high": ""}}, orgSettings["ai_provider"])
		require.Equal(t, []string{"api_key", "models.high", "models.low", "provider"}, resets["ai_provider"])
	})

	t.Run("a blank key is sent", func(t *testing.T) {
		// The server requires the key on every GitOps run, so a blank one isn't dropped to keep the stored key.
		aiProvider := map[string]any{"provider": "anthropic", "models": map[string]any{"low": "claude-low", "high": "claude-high"}}
		resets, err := applyGitOpsOrgSettingsDefaults(map[string]any{"ai_provider": aiProvider}, current)
		require.NoError(t, err)
		require.Contains(t, aiProvider, "api_key")
		require.Empty(t, aiProvider["api_key"])
		require.Equal(t, []string{"api_key"}, resets["ai_provider"])
	})

	t.Run("not configured", func(t *testing.T) {
		// Not sent, so a server that predates ai_provider doesn't reject the run.
		for _, current := range []*fleet.EnrichedAppConfig{nil, {}} {
			orgSettings := map[string]any{}
			resets, err := applyGitOpsOrgSettingsDefaults(orgSettings, current)
			require.NoError(t, err)
			require.NotContains(t, orgSettings, "ai_provider")
			require.NotContains(t, resets, "ai_provider")
		}
	})
}
