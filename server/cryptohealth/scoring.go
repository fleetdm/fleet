package cryptohealth

import (
	"strconv"
	"strings"
	"time"

	"github.com/fleetdm/fleet/v4/server/fleet"
)

// ScanResult holds the aggregated certificate health metrics.
type ScanResult struct {
	TotalHosts     int
	TotalCerts     int
	Expired        int
	ExpiringSoon30 int // within 30 days
	ExpiringSoon90 int // within 90 days
	WeakAlgorithm  int // SHA-1, MD5
	WeakKey        int // RSA/DSA < 2048
	SelfSigned     int
	Grade          string // A, B, C, D, F
}

// AnalyzeCertificates processes query result rows and computes a ScanResult.
func AnalyzeCertificates(results []fleet.HostQueryResultRow) *ScanResult {
	now := time.Now()
	soon30 := now.Add(30 * 24 * time.Hour)
	soon90 := now.Add(90 * 24 * time.Hour)

	hosts := make(map[uint]struct{})
	sr := &ScanResult{}

	for _, row := range results {
		hosts[row.HostID] = struct{}{}
		sr.TotalCerts++

		analyzeExpiry(row.Columns, now, soon30, soon90, sr)
		analyzeAlgorithm(row.Columns, sr)
		analyzeKeyStrength(row.Columns, sr)

		if row.Columns["self_signed"] == "1" {
			sr.SelfSigned++
		}
	}

	sr.TotalHosts = len(hosts)
	sr.Grade = computeGrade(sr)
	return sr
}

func analyzeExpiry(cols map[string]string, now, soon30, soon90 time.Time, sr *ScanResult) {
	raw, ok := cols["not_valid_after"]
	if !ok || raw == "" {
		return
	}
	t, err := parseTime(raw)
	if err != nil {
		return
	}
	switch {
	case t.Before(now):
		sr.Expired++
	case t.Before(soon30):
		sr.ExpiringSoon30++
	case t.Before(soon90):
		sr.ExpiringSoon90++
	}
}

func analyzeAlgorithm(cols map[string]string, sr *ScanResult) {
	algo := strings.ToLower(cols["signing_algorithm"])
	if algo == "" {
		return
	}
	if strings.Contains(algo, "sha1") || strings.Contains(algo, "md5") {
		sr.WeakAlgorithm++
	}
}

func analyzeKeyStrength(cols map[string]string, sr *ScanResult) {
	keyAlgo := strings.ToLower(cols["key_algorithm"])
	// Only flag RSA and DSA keys; EC keys use much smaller key sizes
	// that are not comparable.
	if !strings.Contains(keyAlgo, "rsa") && !strings.Contains(keyAlgo, "dsa") {
		return
	}
	raw := cols["key_strength"]
	if raw == "" {
		return
	}
	bits, err := strconv.Atoi(raw)
	if err != nil {
		return
	}
	if bits < 2048 {
		sr.WeakKey++
	}
}

// parseTime tries common osquery date formats.
func parseTime(s string) (time.Time, error) {
	for _, layout := range []string{
		time.RFC3339,
		"2006-01-02 15:04:05",
		"2006-01-02T15:04:05Z",
		"Jan 2 15:04:05 2006 GMT",
		"Jan  2 15:04:05 2006 GMT",
	} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, &time.ParseError{Value: s, Message: "unrecognized format"}
}

// computeGrade assigns a letter grade based on the percentage of
// problematic certificates.
func computeGrade(sr *ScanResult) string {
	if sr.TotalCerts == 0 {
		return "A"
	}
	pctExpired := pct(sr.Expired, sr.TotalCerts)
	pctWeak := pct(sr.WeakAlgorithm+sr.WeakKey, sr.TotalCerts)
	pctExpiring90 := pct(sr.ExpiringSoon90+sr.ExpiringSoon30, sr.TotalCerts)

	switch {
	case sr.Expired == 0 && sr.WeakAlgorithm == 0 && sr.WeakKey == 0 && pctExpiring90 < 5:
		return "A"
	case sr.Expired == 0 && pctWeak < 2:
		return "B"
	case pctExpired < 1 && pctWeak < 5:
		return "C"
	case pctExpired < 5 && pctWeak < 10:
		return "D"
	default:
		return "F"
	}
}

func pct(count, total int) float64 {
	if total == 0 {
		return 0
	}
	return float64(count) / float64(total) * 100
}
