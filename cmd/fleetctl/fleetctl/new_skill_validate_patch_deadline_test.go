package fleetctl

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The scaffolded validator should accept and reject software.patch_deadline_settings the way
// fleet.ValidatePatchDeadlineSettings does (see TestGitOpsPatchDeadlineSettings in pkg/spec).
func TestNewFleetGitopsSkillValidatorPatchDeadlineSettings(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}

	const (
		prefix      = "software.patch_deadline_settings: "
		daysNeeded  = prefix + `"days" must include at least one day.`
		daysList    = prefix + `"days" must be a list of days, for example ["monday", "wednesday"].`
		timeFormat  = prefix + `"time" must be in HH:MM (24-hour) format, for example "17:00".`
		timeQuoted  = prefix + `"time" must be wrapped in quotes, for example "17:00".`
		timeMissing = prefix + `"time" is required.`
	)
	tests := []struct {
		name    string
		value   string // YAML under patch_deadline_settings:
		wantErr string // "" when the validator shouldn't FAIL
	}{
		{name: "valid", value: "\n    days: [thursday]\n    time: \"17:00\""},
		{name: "unquoted time", value: "\n    days: [monday]\n    time: 17:00"},
		{name: "unquoted time without a leading zero", value: "\n    days: [monday]\n    time: 9:00"},
		{name: "null", value: " null"},
		{name: "empty block", value: " {}", wantErr: daysNeeded},
		{name: "not a mapping", value: " [monday]", wantErr: "software.patch_deadline_settings must be a mapping with 'days' and 'time'"},
		{name: "days missing", value: "\n    time: \"17:00\"", wantErr: daysNeeded},
		{name: "days empty list", value: "\n    days: []\n    time: \"17:00\"", wantErr: daysNeeded},
		{name: "days empty object", value: "\n    days: {}\n    time: \"17:00\"", wantErr: daysList},
		{name: "days not a list", value: "\n    days: monday\n    time: \"17:00\"", wantErr: daysList},
		{
			name:    "days invalid value",
			value:   "\n    days: [\"Mon\"]\n    time: \"17:00\"",
			wantErr: prefix + `"days" includes an invalid value "Mon". Options are "monday", "tuesday", "wednesday", "thursday", "friday", "saturday", and "sunday".`,
		},
		{name: "days duplicate", value: "\n    days: [monday, monday]\n    time: \"17:00\"", wantErr: prefix + `"days" includes "monday" more than once.`},
		{name: "time missing", value: "\n    days: [monday]", wantErr: timeMissing},
		{name: "time empty", value: "\n    days: [monday]\n    time: \"\"", wantErr: timeMissing},
		{name: "time 5pm", value: "\n    days: [monday]\n    time: \"5pm\"", wantErr: timeFormat},
		{name: "time 24:00", value: "\n    days: [monday]\n    time: \"24:00\"", wantErr: timeFormat},
		{name: "time 11:60", value: "\n    days: [monday]\n    time: \"11:60\"", wantErr: timeFormat},
		{name: "time number 1700", value: "\n    days: [monday]\n    time: 1700", wantErr: timeQuoted},
		{name: "time number 17", value: "\n    days: [monday]\n    time: 17", wantErr: timeQuoted},
		{name: "unknown key", value: "\n    day: [monday]\n    days: [monday]\n    time: \"17:00\"", wantErr: prefix + "unknown key 'day'"},
	}

	root := t.TempDir()
	files := map[string]string{
		"default.yml":           "org_settings:\n  org_info:\n    org_name: Test\n",
		"fleets/unassigned.yml": "name: Unassigned\nsoftware:\n  patch_deadline_settings:\n    days: [friday]\n    time: \"08:30\"\n",
	}
	for i, tc := range tests {
		files[fmt.Sprintf("fleets/case-%02d.yml", i)] = fmt.Sprintf("name: %q\nsoftware:\n  patch_deadline_settings:%s\n", tc.name, tc.value)
	}
	for path, content := range files {
		path = filepath.Join(root, path)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	}

	validator := filepath.Join("templates", "new", ".agents", "skills", "fleet-gitops", "scripts", "validate.py")
	cmd := exec.Command(python, validator, root, "--offline")
	cmd.Env = append(os.Environ(), "XDG_CACHE_HOME="+t.TempDir())
	out, _ := cmd.CombinedOutput() // exits 1 on the FAIL cases
	if strings.Contains(string(out), "no YAML parser") {
		t.Skip("validator needs PyYAML or Ruby to parse YAML")
	}

	fails := map[string][]string{}
	for line := range strings.Lines(string(out)) {
		file, msg, ok := strings.Cut(strings.TrimPrefix(strings.TrimSpace(line), "FAIL "), ": ")
		if ok && strings.HasPrefix(line, "FAIL ") {
			fails[file] = append(fails[file], msg)
		}
	}
	assert.Empty(t, fails["fleets/unassigned.yml"], string(out))
	for i, tc := range tests {
		got := fails[fmt.Sprintf("fleets/case-%02d.yml", i)]
		if tc.wantErr == "" {
			assert.Empty(t, got, "%s\n%s", tc.name, out)
		} else {
			assert.Equal(t, []string{tc.wantErr}, got, "%s\n%s", tc.name, out)
		}
	}
}
