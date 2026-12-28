//go:build darwin

package ioreg

import (
	"strings"
	"testing"

	"github.com/fleetdm/fleet/v4/pkg/plist"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"
)

func TestFlattenOutputAllowsLargeRegistry(t *testing.T) {
	t.Parallel()
	n := plist.DefaultLimits.MaxNodes + 1
	out := `<plist version="1.0"><array>` + strings.Repeat("<true/>", n) + `</array></plist>`
	rows, err := (&Table{logger: zerolog.Nop()}).flattenOutput("*", []byte(out))
	require.NoError(t, err)
	require.Len(t, rows, n)
}
