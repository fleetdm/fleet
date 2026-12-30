//go:build windows
// +build windows

package bitlocker_key_protectors

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/fleetdm/fleet/v4/orbit/pkg/table/tablehelpers"
	"github.com/osquery/osquery-go/plugin/table"
	"github.com/rs/zerolog"
)

const name = "bitlocker_key_protectors"

type BitLockerVolume struct {
	MountPoint       string `json:"MountPoint"`
	KeyProtectorType int    `json:"KeyProtectorType"`
}

type Table struct {
	logger zerolog.Logger
}

func TablePlugin(logger zerolog.Logger) *table.Plugin {
	columns := []table.ColumnDefinition{
		table.TextColumn("drive_letter"),
		table.IntegerColumn("key_protector_type"),
	}

	t := &Table{
		logger: logger.With().Str("table", name).Logger(),
	}

	return table.NewPlugin(name, columns, t.generate)
}

func (t *Table) generate(
	ctx context.Context,
	queryContext table.QueryContext,
) ([]map[string]string, error) {

	// Get-BitLockerVolume only exists where BitLocker is installed, which is optional on Windows Server. Without it there
	// are no protectors, so emit nothing instead.
	// The script must run under Constrained Language Mode (enforced by WDAC or AppLocker), which rejects [PSCustomObject]
	// but allows hashtables and [int]. Errors are made terminating so they exit non-zero rather than read as no protectors.
	cmd := `$ErrorActionPreference = 'Stop'
	if (-not (Get-Command Get-BitLockerVolume -ErrorAction SilentlyContinue)) { exit 0 }
	ConvertTo-Json -InputObject @(Get-BitLockerVolume | ForEach-Object {
		$vol = $_
		$vol.KeyProtector | ForEach-Object {
			@{
				MountPoint = $vol.MountPoint
				KeyProtectorType = [int]$_.KeyProtectorType
			}
		}
	})`

	// Stderr stays out of the output, which must be JSON only.
	output, err := tablehelpers.Exec(
		ctx,
		t.logger,
		30,
		[]string{"powershell.exe"},
		[]string{"-NoProfile", "-NonInteractive", "-Command", cmd},
		false,
	)

	if err != nil {
		t.logger.Info().Err(err).Msg("failed to get BitLocker volume data")
		return nil, fmt.Errorf("failed to get BitLocker volume data: %w", err)
	}

	return t.parseOutput(output)

}

func (t *Table) parseOutput(output []byte) ([]map[string]string, error) {
	if len(output) == 0 {
		return nil, nil
	}

	var results []map[string]string

	// The PS cmdlet might return a list if the system has more than one volume,
	// so first we try to parse it as an array ...
	var volumes []BitLockerVolume
	if err := json.Unmarshal(output, &volumes); err != nil {
		// If array parsing fails, try parsing as single object ...
		var volume BitLockerVolume
		if err := json.Unmarshal(output, &volume); err != nil {
			t.logger.Info().Err(err).Msg("failed to parse BitLocker volume data")
			return nil, fmt.Errorf("failed to parse BitLocker volume data: %w", err)
		}
		volumes = []BitLockerVolume{volume}
	}

	for _, volume := range volumes {
		results = append(results, map[string]string{
			"drive_letter":       volume.MountPoint,
			"key_protector_type": fmt.Sprintf("%d", volume.KeyProtectorType),
		})
	}

	return results, nil
}
