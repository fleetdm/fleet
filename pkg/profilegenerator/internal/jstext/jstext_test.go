package jstext

import (
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSpaceAndIsSpaceAgree(t *testing.T) {
	space := regexp.MustCompile(`^[` + Space + `]$`)
	for r := rune(0); r <= 0xffff; r++ {
		if r >= 0xd800 && r <= 0xdfff {
			continue
		}
		if space.MatchString(string(r)) != IsSpace(r) {
			t.Errorf("Space and IsSpace disagree on U+%04X", r)
		}
	}
}

func TestSpaces(t *testing.T) {
	s := " a \t\n b\u00a0\u2028c\ufeff "
	assert.Equal(t, "abc", WithoutSpaces(s))
	assert.Equal(t, " a b c ", CollapseSpaces(s))
	assert.Equal(t, "a \t\n b\u00a0\u2028c", Trim(s))
}
