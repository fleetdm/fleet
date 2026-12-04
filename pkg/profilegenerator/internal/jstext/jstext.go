// Package jstext matches text the way the JavaScript generator's regular expressions and string methods do.
package jstext

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf16"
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

// EncodeURIComponent is encodeURIComponent(s).
func EncodeURIComponent(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || strings.IndexByte("-_.!~*'()", c) >= 0 {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// Inspect is util.inspect(s) in Node, which quotes a string the way Sails reports an invalid value.
func Inspect(s string) string {
	quote := byte('\'')
	if strings.Contains(s, "'") {
		switch {
		case !strings.Contains(s, `"`):
			quote = '"'
		case !strings.Contains(s, "`") && !strings.Contains(s, "${"):
			quote = '`'
		}
	}
	var b strings.Builder
	b.WriteByte(quote)
	for _, r := range s {
		switch {
		case r == rune(quote) || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r == '\b':
			b.WriteString(`\b`)
		case r == '\t':
			b.WriteString(`\t`)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\f':
			b.WriteString(`\f`)
		case r == '\r':
			b.WriteString(`\r`)
		case r < 0x20 || r >= 0x7f && r <= 0x9f:
			fmt.Fprintf(&b, `\x%02X`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte(quote)
	return b.String()
}

// MustCompileRegexp compiles a regular expression written for JavaScript, where \s and \S cover Unicode spaces and
// [\s\S] is any character.  It panics on \S inside a character class, which has no Go equivalent.
func MustCompileRegexp(pattern string) *regexp.Regexp {
	var b strings.Builder
	inClass := false
	for i := 0; i < len(pattern); i++ {
		c := pattern[i]
		switch {
		case !inClass && strings.HasPrefix(pattern[i:], `[\s\S]`):
			b.WriteString(`(?s:.)`)
			i += len(`[\s\S]`) - 1
		case c == '\\' && i+1 < len(pattern):
			next := pattern[i+1]
			switch {
			case next == 's' && inClass:
				b.WriteString(Space)
			case next == 's':
				b.WriteString(`[` + Space + `]`)
			case next == 'S' && inClass:
				panic(`jstext: \S inside a character class in ` + pattern)
			case next == 'S':
				b.WriteString(`[^` + Space + `]`)
			default:
				b.WriteByte(c)
				b.WriteByte(next)
			}
			i++
		case c == '[' && !inClass:
			inClass = true
			b.WriteByte(c)
			// A ] right after [ or [^ is part of the class.
			if strings.HasPrefix(pattern[i+1:], "^") {
				b.WriteByte('^')
				i++
			}
			if strings.HasPrefix(pattern[i+1:], "]") {
				b.WriteByte(']')
				i++
			}
		case c == ']' && inClass:
			inClass = false
			b.WriteByte(c)
		default:
			b.WriteByte(c)
		}
	}
	return regexp.MustCompile(b.String())
}

// Len is s.length in JavaScript, which counts UTF-16 code units.
func Len(s string) int {
	n := 0
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return n
}

// Slice is s.slice(0, end) in JavaScript, with end in UTF-16 code units.  A character it would cut in two is left out.
func Slice(s string, end int) string {
	n := 0
	for i, r := range s {
		if n+utf16.RuneLen(r) > end {
			return s[:i]
		}
		n += utf16.RuneLen(r)
	}
	return s
}

// Trunc is lodash 3's _.trunc(s, {length, omission}).
func Trunc(s string, length int, omission string) string {
	if length >= Len(s) {
		return s
	}
	end := length - Len(omission)
	if end < 1 {
		return omission
	}
	return Slice(s, end) + omission
}
