// Package jstext matches text the way the JavaScript generator's regular expressions and string methods do.
package jstext

import (
	"regexp"
	"strings"
)

// Space is the inside of a character class matching what \s matches in JavaScript, which, unlike Go's \s, includes
// Unicode spaces.
const Space = `\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}`

var spaces = regexp.MustCompile(`[` + Space + `]+`)

// IsSpace is whether String.prototype.trim removes r.
func IsSpace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0xa0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff:
		return true
	}
	return r >= 0x2000 && r <= 0x200a
}

// Trim is String.prototype.trim.
func Trim(s string) string { return strings.TrimFunc(s, IsSpace) }

// WithoutSpaces is s with every run of JavaScript whitespace removed.
func WithoutSpaces(s string) string { return spaces.ReplaceAllString(s, "") }

// CollapseSpaces is s with every run of JavaScript whitespace replaced by one space.
func CollapseSpaces(s string) string { return spaces.ReplaceAllString(s, " ") }
