package jstext

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

// The expected values are what Node returns.
func TestKebabCase(t *testing.T) {
	for in, want := range map[string]string{
		"Restrictions Profile": "restrictions-profile",
		"camera.mobileconfig":  "camera-mobileconfig",
		"XMLHttpRequest":       "xml-http-request",
		"fooBar":               "foo-bar",
		"Foo-Bar_baz":          "foo-bar-baz",
		"HTTPServer2Go":        "http-server-2-go",
		"éclair Café":          "eclair-cafe",
		"ÆØÅ straße":           "ae-oa-strasse",
		"a1b2C3":               "a-1-b-2-c-3",
		"  --  ":               "",
		"":                     "",
		"DNS-over-HTTPS (DoH)": "dns-over-https-do-h",
		"ABCDef":               "abc-def",
		"ABC":                  "abc",
		"abcDEF":               "abc-def",
		"Ünïcödé":              "unicode",
		"日本語 profile":          "profile",
	} {
		assert.Equal(t, want, KebabCase(in), in)
	}
}

func TestNumber(t *testing.T) {
	for in, want := range map[string]string{
		"1": "1", "  2 ": "2", "1e3": "1000", "0x1F": "31", "0o17": "15", "0b11": "3", "-0x1": "NaN", "+5": "5",
		".5": "0.5", "5.": "5", "Infinity": "Infinity", "-Infinity": "-Infinity", "1_000": "NaN", "": "0", "  ": "0",
		"abc": "NaN", "007": "7", "1e400": "Infinity", "\u00a012\u2028": "12", "+.e1": "NaN", "12px": "NaN", "-0": "0",
		// Past 2^64, rounded the way JavaScript rounds them.
		"0x10000000000000000": "18446744073709552000", "0x1fffffffffffffffffff": "151115727451828650000000",
		"0b1111111111111111111111111111111111111111111111111111111111111111111111": "1180591620717411300000",
		"0o7777777777777777777777777": "37778931862957160000000", "0x" + strings.Repeat("f", 300): "Infinity",
	} {
		got := Number(in)
		switch {
		case math.IsNaN(got):
			assert.Equal(t, want, "NaN", in)
		case math.IsInf(got, 1):
			assert.Equal(t, want, "Infinity", in)
		case math.IsInf(got, -1):
			assert.Equal(t, want, "-Infinity", in)
		case got == 0:
			// String(-0) is "0".
			assert.Equal(t, want, "0", in)
		default:
			assert.Equal(t, want, strconv.FormatFloat(got, 'f', -1, 64), in)
		}
	}
}

func TestParseDate(t *testing.T) {
	for in, want := range map[string]string{
		"2026-12-25":                "2026-12-25T00:00:00.000Z",
		"2026-12-25T10:00:00Z":      "2026-12-25T10:00:00.000Z",
		"2026-12-25T10:00Z":         "2026-12-25T10:00:00.000Z",
		"2026-12-25T10:00:00.123Z":  "2026-12-25T10:00:00.123Z",
		"2026-12-25T10:00:00+05:30": "2026-12-25T04:30:00.000Z",
		"2026":                      "2026-01-01T00:00:00.000Z",
		"2026-12":                   "2026-12-01T00:00:00.000Z",
		"2026-02-30":                "2026-03-02T00:00:00.000Z",
		"2026-13-01":                "",
		"+012026-01-01":             "+012026-01-01T00:00:00.000Z",
		"2026-12-25T24:00:00Z":      "2026-12-26T00:00:00.000Z",
		"2026-12-25 10:00:00Z":      "2026-12-25T10:00:00.000Z",
		"2026-12-25T10:00:00.1234Z": "2026-12-25T10:00:00.123Z",
		"2026-12-25t10:00:00z":      "2026-12-25T10:00:00.000Z",
		"2026-12-25T10:00:60Z":      "",
		// The offset without its colon, and offsets and dates past what JavaScript takes.
		"2026-12-25T10:00:00+0530":     "2026-12-25T04:30:00.000Z",
		"2026-12-25T10:00+0530":        "2026-12-25T04:30:00.000Z",
		"2026-12-25T10:00:00.5-0130":   "2026-12-25T11:30:00.500Z",
		"2026-12-25T10:00:00+23:59":    "2026-12-24T10:01:00.000Z",
		"2026-12-25T10:00:00+05:60":    "",
		"2026-12-25T10:00:00+00:60":    "",
		"2026-12-25T10:00:00+24:00":    "",
		"2026-12-25T10:00:00+053":      "",
		"+275760-09-13T00:00:00.000Z":  "+275760-09-13T00:00:00.000Z",
		"+275760-09-13T00:00:00.001Z":  "",
		"-271821-04-20T00:00:00.000Z":  "-271821-04-20T00:00:00.000Z",
		"-271821-04-19T23:59:59.999Z":  "",
		"+275760-09-13T00:00:00-00:01": "",
	} {
		got, ok := ParseDate(in)
		if want == "" {
			assert.False(t, ok, in)
			continue
		}
		require.True(t, ok, in)
		assert.Equal(t, want, ISOString(got), in)
	}
}
