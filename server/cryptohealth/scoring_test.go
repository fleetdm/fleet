package cryptohealth

import (
	"fmt"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAnalyzeCertificates_Empty(t *testing.T) {
	sr := AnalyzeCertificates(nil)
	require.NotNil(t, sr)
	assert.Equal(t, 0, sr.TotalHosts)
	assert.Equal(t, 0, sr.TotalCerts)
	assert.Equal(t, "A", sr.Grade)
}

func TestAnalyzeCertificates_AllHealthy(t *testing.T) {
	future := time.Now().Add(365 * 24 * time.Hour).Format(time.RFC3339)
	rows := []fleet.HostQueryResultRow{
		{
			HostID: 1, Hostname: "host1",
			Columns: map[string]string{
				"not_valid_after":   future,
				"signing_algorithm": "sha256WithRSAEncryption",
				"key_algorithm":     "rsaEncryption",
				"key_strength":      "4096",
				"self_signed":       "0",
			},
		},
		{
			HostID: 2, Hostname: "host2",
			Columns: map[string]string{
				"not_valid_after":   future,
				"signing_algorithm": "sha256WithRSAEncryption",
				"key_algorithm":     "rsaEncryption",
				"key_strength":      "2048",
				"self_signed":       "0",
			},
		},
	}
	sr := AnalyzeCertificates(rows)
	assert.Equal(t, 2, sr.TotalHosts)
	assert.Equal(t, 2, sr.TotalCerts)
	assert.Equal(t, 0, sr.Expired)
	assert.Equal(t, 0, sr.WeakAlgorithm)
	assert.Equal(t, 0, sr.WeakKey)
	assert.Equal(t, "A", sr.Grade)
}

func TestAnalyzeCertificates_ExpiredCert(t *testing.T) {
	past := time.Now().Add(-24 * time.Hour).Format(time.RFC3339)
	rows := []fleet.HostQueryResultRow{
		{
			HostID: 1, Hostname: "host1",
			Columns: map[string]string{
				"not_valid_after":   past,
				"signing_algorithm": "sha256WithRSAEncryption",
				"key_algorithm":     "rsaEncryption",
				"key_strength":      "2048",
				"self_signed":       "0",
			},
		},
	}
	sr := AnalyzeCertificates(rows)
	assert.Equal(t, 1, sr.Expired)
	assert.Equal(t, "F", sr.Grade)
}

func TestAnalyzeCertificates_ExpiringSoon(t *testing.T) {
	in15Days := time.Now().Add(15 * 24 * time.Hour).Format(time.RFC3339)
	in60Days := time.Now().Add(60 * 24 * time.Hour).Format(time.RFC3339)
	future := time.Now().Add(365 * 24 * time.Hour).Format(time.RFC3339)

	rows := []fleet.HostQueryResultRow{
		{HostID: 1, Hostname: "h1", Columns: map[string]string{"not_valid_after": in15Days, "signing_algorithm": "sha256", "key_algorithm": "rsa", "key_strength": "2048", "self_signed": "0"}},
		{HostID: 2, Hostname: "h2", Columns: map[string]string{"not_valid_after": in60Days, "signing_algorithm": "sha256", "key_algorithm": "rsa", "key_strength": "2048", "self_signed": "0"}},
		{HostID: 3, Hostname: "h3", Columns: map[string]string{"not_valid_after": future, "signing_algorithm": "sha256", "key_algorithm": "rsa", "key_strength": "2048", "self_signed": "0"}},
	}
	sr := AnalyzeCertificates(rows)
	assert.Equal(t, 1, sr.ExpiringSoon30)
	assert.Equal(t, 1, sr.ExpiringSoon90)
	assert.Equal(t, 0, sr.Expired)
}

func TestAnalyzeCertificates_WeakAlgorithm(t *testing.T) {
	future := time.Now().Add(365 * 24 * time.Hour).Format(time.RFC3339)
	rows := []fleet.HostQueryResultRow{
		{HostID: 1, Hostname: "h1", Columns: map[string]string{"not_valid_after": future, "signing_algorithm": "sha1WithRSAEncryption", "key_algorithm": "rsa", "key_strength": "2048", "self_signed": "0"}},
		{HostID: 2, Hostname: "h2", Columns: map[string]string{"not_valid_after": future, "signing_algorithm": "md5WithRSAEncryption", "key_algorithm": "rsa", "key_strength": "2048", "self_signed": "0"}},
	}
	sr := AnalyzeCertificates(rows)
	assert.Equal(t, 2, sr.WeakAlgorithm)
}

func TestAnalyzeCertificates_WeakKey(t *testing.T) {
	future := time.Now().Add(365 * 24 * time.Hour).Format(time.RFC3339)
	rows := []fleet.HostQueryResultRow{
		{HostID: 1, Hostname: "h1", Columns: map[string]string{"not_valid_after": future, "signing_algorithm": "sha256", "key_algorithm": "rsaEncryption", "key_strength": "1024", "self_signed": "0"}},
		// EC key with small strength should NOT be flagged.
		{HostID: 2, Hostname: "h2", Columns: map[string]string{"not_valid_after": future, "signing_algorithm": "sha256", "key_algorithm": "id-ecPublicKey", "key_strength": "256", "self_signed": "0"}},
	}
	sr := AnalyzeCertificates(rows)
	assert.Equal(t, 1, sr.WeakKey)
}

func TestAnalyzeCertificates_SelfSigned(t *testing.T) {
	future := time.Now().Add(365 * 24 * time.Hour).Format(time.RFC3339)
	rows := []fleet.HostQueryResultRow{
		{HostID: 1, Hostname: "h1", Columns: map[string]string{"not_valid_after": future, "signing_algorithm": "sha256", "key_algorithm": "rsa", "key_strength": "2048", "self_signed": "1"}},
		{HostID: 2, Hostname: "h2", Columns: map[string]string{"not_valid_after": future, "signing_algorithm": "sha256", "key_algorithm": "rsa", "key_strength": "2048", "self_signed": "0"}},
	}
	sr := AnalyzeCertificates(rows)
	assert.Equal(t, 1, sr.SelfSigned)
}

func TestAnalyzeCertificates_MissingColumns(t *testing.T) {
	rows := []fleet.HostQueryResultRow{
		{HostID: 1, Hostname: "h1", Columns: map[string]string{}},
		{HostID: 2, Hostname: "h2", Columns: map[string]string{"not_valid_after": "garbage"}},
	}
	sr := AnalyzeCertificates(rows)
	assert.Equal(t, 2, sr.TotalCerts)
	assert.Equal(t, 0, sr.Expired)
	assert.Equal(t, 0, sr.WeakAlgorithm)
	assert.Equal(t, "A", sr.Grade)
}

func TestAnalyzeCertificates_MultipleRowsSameHost(t *testing.T) {
	future := time.Now().Add(365 * 24 * time.Hour).Format(time.RFC3339)
	rows := []fleet.HostQueryResultRow{
		{HostID: 1, Hostname: "h1", Columns: map[string]string{"not_valid_after": future, "signing_algorithm": "sha256", "key_algorithm": "rsa", "key_strength": "2048", "self_signed": "0"}},
		{HostID: 1, Hostname: "h1", Columns: map[string]string{"not_valid_after": future, "signing_algorithm": "sha256", "key_algorithm": "rsa", "key_strength": "2048", "self_signed": "0"}},
	}
	sr := AnalyzeCertificates(rows)
	assert.Equal(t, 1, sr.TotalHosts)
	assert.Equal(t, 2, sr.TotalCerts)
}

func TestComputeGrade(t *testing.T) {
	tests := []struct {
		name     string
		sr       ScanResult
		expected string
	}{
		{"empty", ScanResult{TotalCerts: 0}, "A"},
		{"all healthy", ScanResult{TotalCerts: 100}, "A"},
		{"few expiring 90d", ScanResult{TotalCerts: 100, ExpiringSoon90: 4}, "A"},
		{"many expiring 90d", ScanResult{TotalCerts: 100, ExpiringSoon90: 5}, "B"},
		{"weak under 2pct", ScanResult{TotalCerts: 100, WeakAlgorithm: 1}, "B"},
		{"weak 2pct", ScanResult{TotalCerts: 100, WeakAlgorithm: 2}, "C"},
		{"expired under 1pct weak under 5pct", ScanResult{TotalCerts: 200, WeakAlgorithm: 9}, "C"},
		{"expired 1pct", ScanResult{TotalCerts: 100, Expired: 1, WeakAlgorithm: 3}, "D"},
		{"expired 5pct", ScanResult{TotalCerts: 100, Expired: 5}, "F"},
		{"weak 10pct", ScanResult{TotalCerts: 100, WeakAlgorithm: 10}, "F"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.expected, computeGrade(&tc.sr))
		})
	}
}

func TestAnalyzeCertificates_WeakDSAKey(t *testing.T) {
	future := time.Now().Add(365 * 24 * time.Hour).Format(time.RFC3339)
	rows := []fleet.HostQueryResultRow{
		{HostID: 1, Hostname: "h1", Columns: map[string]string{
			"not_valid_after": future, "signing_algorithm": "sha256", "key_algorithm": "dsaEncryption", "key_strength": "1024", "self_signed": "0",
		}},
		// DSA with strong key should NOT be flagged
		{HostID: 2, Hostname: "h2", Columns: map[string]string{
			"not_valid_after": future, "signing_algorithm": "sha256", "key_algorithm": "dsaEncryption", "key_strength": "2048", "self_signed": "0",
		}},
	}
	sr := AnalyzeCertificates(rows)
	assert.Equal(t, 1, sr.WeakKey)
}

func TestAnalyzeCertificates_EmptyKeyStrength(t *testing.T) {
	future := time.Now().Add(365 * 24 * time.Hour).Format(time.RFC3339)
	rows := []fleet.HostQueryResultRow{
		{HostID: 1, Hostname: "h1", Columns: map[string]string{
			"not_valid_after": future, "signing_algorithm": "sha256", "key_algorithm": "rsaEncryption", "key_strength": "", "self_signed": "0",
		}},
	}
	sr := AnalyzeCertificates(rows)
	assert.Equal(t, 0, sr.WeakKey)
}

func TestAnalyzeCertificates_NonNumericKeyStrength(t *testing.T) {
	future := time.Now().Add(365 * 24 * time.Hour).Format(time.RFC3339)
	rows := []fleet.HostQueryResultRow{
		{HostID: 1, Hostname: "h1", Columns: map[string]string{
			"not_valid_after": future, "signing_algorithm": "sha256", "key_algorithm": "rsaEncryption", "key_strength": "unknown", "self_signed": "0",
		}},
	}
	sr := AnalyzeCertificates(rows)
	assert.Equal(t, 0, sr.WeakKey)
}

func TestAnalyzeCertificates_EmptySigningAlgorithm(t *testing.T) {
	future := time.Now().Add(365 * 24 * time.Hour).Format(time.RFC3339)
	rows := []fleet.HostQueryResultRow{
		{HostID: 1, Hostname: "h1", Columns: map[string]string{
			"not_valid_after": future, "signing_algorithm": "", "key_algorithm": "rsa", "key_strength": "2048", "self_signed": "0",
		}},
	}
	sr := AnalyzeCertificates(rows)
	assert.Equal(t, 0, sr.WeakAlgorithm)
}

func TestPct(t *testing.T) {
	assert.Equal(t, 0.0, pct(0, 0))
	assert.Equal(t, 50.0, pct(1, 2))
	assert.Equal(t, 100.0, pct(10, 10))
	assert.InDelta(t, 33.33, pct(1, 3), 0.01)
}

func TestComputeGrade_BoundaryConditions(t *testing.T) {
	tests := []struct {
		name     string
		sr       ScanResult
		expected string
	}{
		// Boundary: expiring90 exactly 5% with no other issues => B (not A)
		{"5pct expiring 90d", ScanResult{TotalCerts: 100, ExpiringSoon90: 5}, "B"},
		// Boundary: weak exactly 2% with no expired => C (not B)
		{"2pct weak exact", ScanResult{TotalCerts: 100, WeakAlgorithm: 2}, "C"},
		// WeakKey counts in pctWeak
		{"weak key only", ScanResult{TotalCerts: 100, WeakKey: 2}, "C"},
		// Mixed weak: algorithm + key
		{"mixed weak 5pct", ScanResult{TotalCerts: 100, WeakAlgorithm: 3, WeakKey: 2}, "D"},
		// D boundary: expired < 5% and weak < 10%
		{"D boundary", ScanResult{TotalCerts: 100, Expired: 4, WeakAlgorithm: 9}, "D"},
		// ExpiringSoon30 contributes to pctExpiring90 total
		{"expiring30 adds to 90", ScanResult{TotalCerts: 100, ExpiringSoon30: 3, ExpiringSoon90: 2}, "B"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.expected, computeGrade(&tc.sr))
		})
	}
}

func TestParseTime(t *testing.T) {
	tests := []struct {
		input   string
		wantErr bool
	}{
		{"2024-01-15T10:30:00Z", false},
		{"2024-01-15 10:30:00", false},
		{"Jan 15 10:30:00 2024 GMT", false},
		{"Jan  2 10:30:00 2024 GMT", false},
		{"garbage", true},
		{"", true},
	}
	for _, tc := range tests {
		t.Run(fmt.Sprintf("%q", tc.input), func(t *testing.T) {
			_, err := parseTime(tc.input)
			if tc.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}
