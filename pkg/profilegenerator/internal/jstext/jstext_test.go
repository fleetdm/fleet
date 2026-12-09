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

// The expected values are what Node returns.
func TestEncodeURIComponent(t *testing.T) {
	assert.Equal(t, "Corp%20Net", EncodeURIComponent("Corp Net"))
	assert.Equal(t, "a%26b%2Fc%3Fd%3D%C3%A9%F0%9F%98%80", EncodeURIComponent("a&b/c?d=é😀"))
	assert.Equal(t, "-_.!~*'()", EncodeURIComponent("-_.!~*'()"))
}

func TestInspect(t *testing.T) {
	for in, want := range map[string]string{
		"plain":                           `'plain'`,
		"it's":                            `"it's"`,
		`say "hi" it's`:                   "`say \"hi\" it's`",
		"a`b'c\"d":                        `'a` + "`" + `b\'c"d'`,
		"x${y}'\"":                        `'x${y}\'"'`,
		"tab\there\x01\x7f\u009f\u00a0é😀": "'tab\\there\\x01\\x7F\\x9F\u00a0é😀'",
		`back\slash`:                      `'back\\slash'`,
		"nl\nret\r":                       `'nl\nret\r'`,
	} {
		assert.Equal(t, want, Inspect(in), in)
	}
}

func TestMustCompileRegexp(t *testing.T) {
	assert.True(t, MustCompileRegexp(`^a\sb$`).MatchString("a\u00a0b"))
	assert.True(t, MustCompileRegexp(`^a\Sb$`).MatchString("axb"))
	assert.False(t, MustCompileRegexp(`^a\Sb$`).MatchString("a\u2028b"))
	assert.True(t, MustCompileRegexp(`^[^/<\s]+$`).MatchString("ab"))
	assert.False(t, MustCompileRegexp(`^[^/<\s]+$`).MatchString("a\ufeffb"))
	assert.True(t, MustCompileRegexp(`^<a>[\s\S]*?</a>$`).MatchString("<a>\n</a>"))
	assert.True(t, MustCompileRegexp(`^[\]\s]+$`).MatchString("] "))
	assert.True(t, MustCompileRegexp(`^\\s$`).MatchString(`\s`))
	assert.Panics(t, func() { MustCompileRegexp(`[\S]`) })
}

// The expected values are what JavaScript and lodash 3 return.
func TestUTF16Lengths(t *testing.T) {
	assert.Equal(t, 4, Len("aé😀"))
	assert.Equal(t, "aé", Slice("aé😀b", 3))
	assert.Equal(t, "aé😀", Slice("aé😀b", 4))
	assert.Equal(t, "abcdefg", Trunc("abcdefg", 7, "..."))
	assert.Equal(t, "abc...", Trunc("abcdefgh", 6, "..."))
	assert.Equal(t, "abcdef", Trunc("abcdefgh", 6, ""))
	assert.Equal(t, "...", Trunc("abcdefgh", 3, "..."))
}
