package fleet

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestNVDDetailsLink(t *testing.T) {
	published := time.Now()
	assert.Equal(t, "https://nvd.nist.gov/vuln/detail/CVE-2024-1234", NVDDetailsLink("CVE-2024-1234", &published))
	assert.Empty(t, NVDDetailsLink("CVE-2024-1234", nil))
}
