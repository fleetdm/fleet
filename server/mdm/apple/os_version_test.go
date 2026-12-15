package apple_mdm

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOSVersionFromBuild(t *testing.T) {
	cases := []struct {
		product, build, want string
	}{
		{"MacBookPro18,3", "23A344", "14.0"}, // macOS 14.0
		{"Mac16,12", "25B78", "26.1"},        // macOS 26.1
		{"Mac16,12", "26A5279m", "27.0"},     // a macOS 27 beta
		{"MacBookPro18,3", "22G90", "13.6"},  // macOS 13.5: the letter only approximates the minor version, but never crosses a major one
		{"iPhone14,5", "23F77", "26.5"},      // iOS 26.5
		{"iPad13,18", "23F77", "26.5"},       // iPadOS 26.5
		{"iPhone10,1", "20A362", "16.0"},     // iOS 16.0
		{"iPad8,1", "20B82", "16.1"},         // iPadOS 16.1
		{"iPhone10,1", "19H12", "15.7"},      // iOS 15.7
		{"iPhone10,1", "", ""},               // no build
		{"iPhone10,1", "not-a-build", ""},    // unreadable
		{"MacBookPro18,3", "2A344", ""},      // too short
	}
	for _, c := range cases {
		require.Equal(t, c.want, OSVersionFromBuild(c.product, c.build), "%s %s", c.product, c.build)
	}
}
