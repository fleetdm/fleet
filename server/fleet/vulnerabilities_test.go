package fleet

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestNVDDetailsLink(t *testing.T) {
	published := time.Now()
	const link = "https://nvd.nist.gov/vuln/detail/CVE-2024-1234"

	cases := []struct {
		name       string
		metaLoaded bool
		published  *time.Time
		want       string
	}{
		{"free without published date", false, nil, link},
		{"premium with published date", true, &published, link},
		{"premium without published date", true, nil, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, NVDDetailsLink("CVE-2024-1234", c.metaLoaded, c.published))
		})
	}
}
