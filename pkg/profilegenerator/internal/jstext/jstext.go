// Package jstext matches text the way the JavaScript generator's regular expressions and string methods do.
package jstext

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"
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

var (
	jsDecimal = regexp.MustCompile(`^[+-]?(?:Infinity|(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][+-]?[0-9]+)?)$`)
	jsRadix   = regexp.MustCompile(`^0([xXoObB])([0-9a-fA-F]+)$`)
)

// Number is Number(s) in JavaScript: NaN for text that isn't a number, 0 for blank text.
func Number(s string) float64 {
	s = Trim(s)
	switch {
	case s == "":
		return 0
	case jsDecimal.MatchString(s):
		f, err := strconv.ParseFloat(strings.Replace(s, "Infinity", "Inf", 1), 64)
		if err != nil && !errors.Is(err, strconv.ErrRange) {
			return math.NaN()
		}
		return f
	}
	if match := jsRadix.FindStringSubmatch(s); match != nil {
		base := map[byte]int{'x': 16, 'X': 16, 'o': 8, 'O': 8, 'b': 2, 'B': 2}[match[1][0]]
		// Any length, rounded to the nearest float64 the way JavaScript rounds it, and Infinity past the largest.
		n, ok := new(big.Int).SetString(match[2], base)
		if !ok {
			return math.NaN()
		}
		f, _ := new(big.Float).SetInt(n).Float64()
		return f
	}
	return math.NaN()
}

// lodash 3's deburr table for Latin-1 letters.
var deburredLetters = strings.NewReplacer(
	"À", "A", "Á", "A", "Â", "A", "Ã", "A", "Ä", "A", "Å", "A",
	"à", "a", "á", "a", "â", "a", "ã", "a", "ä", "a", "å", "a",
	"Ç", "C", "ç", "c", "Ð", "D", "ð", "d",
	"È", "E", "É", "E", "Ê", "E", "Ë", "E", "è", "e", "é", "e", "ê", "e", "ë", "e",
	"Ì", "I", "Í", "I", "Î", "I", "Ï", "I", "ì", "i", "í", "i", "î", "i", "ï", "i",
	"Ñ", "N", "ñ", "n",
	"Ò", "O", "Ó", "O", "Ô", "O", "Õ", "O", "Ö", "O", "Ø", "O",
	"ò", "o", "ó", "o", "ô", "o", "õ", "o", "ö", "o", "ø", "o",
	"Ù", "U", "Ú", "U", "Û", "U", "Ü", "U", "ù", "u", "ú", "u", "û", "u", "ü", "u",
	"Ý", "Y", "ý", "y", "ÿ", "y",
	"Æ", "Ae", "æ", "ae", "Þ", "Th", "þ", "th", "ß", "ss",
)

var comboMarks = regexp.MustCompile(`[\x{0300}-\x{036f}\x{fe20}-\x{fe23}]`)

// KebabCase is lodash 3's _.kebabCase(s).
func KebabCase(s string) string {
	s = comboMarks.ReplaceAllString(deburredLetters.Replace(s), "")
	isUpper := func(c byte) bool { return c >= 'A' && c <= 'Z' }
	isLower := func(c byte) bool { return c >= 'a' && c <= 'z' }
	isDigit := func(c byte) bool { return c >= '0' && c <= '9' }
	var words []string
	// Lodash's words: an upper-case run before a capitalized word, a capitalized or lower-case word, an upper-case
	// run, or digits, whichever matches first at the leftmost position.
	for i := 0; i < len(s); {
		j := i
		switch {
		case isUpper(s[i]):
			for j < len(s) && isUpper(s[j]) {
				j++
			}
			switch {
			case j-i >= 2 && j < len(s) && isLower(s[j]):
				j-- // The run's last letter starts the next word.
			case j-i == 1 && j < len(s) && isLower(s[j]):
				for j < len(s) && isLower(s[j]) {
					j++
				}
			}
		case isLower(s[i]):
			for j < len(s) && isLower(s[j]) {
				j++
			}
		case isDigit(s[i]):
			for j < len(s) && isDigit(s[j]) {
				j++
			}
		default:
			i++
			continue
		}
		words = append(words, strings.ToLower(s[i:j]))
		i = j
	}
	return strings.Join(words, "-")
}

var isoDate = regexp.MustCompile(`^([+-][0-9]{6}|[0-9]{4})(?:-([0-9]{2})(?:-([0-9]{2}))?)?(?:[Tt ]([0-9]{2}):([0-9]{2})(?::([0-9]{2})(?:\.([0-9]+))?)?([Zz]|[+-][0-9]{2}:?[0-9]{2})?)?$`)

// maxDateMillis is how far from 1970 a JavaScript date can be.
const maxDateMillis = 8.64e15

// ParseDate is new Date(s) in JavaScript for an ISO 8601 date or date and time, with a time without an offset in UTC,
// as on a server that runs in UTC.  JavaScript's looser forms, like "Dec 25, 2026", aren't read.
func ParseDate(s string) (time.Time, bool) {
	m := isoDate.FindStringSubmatch(s)
	if m == nil {
		return time.Time{}, false
	}
	number := func(text string, fallback int) int {
		if text == "" {
			return fallback
		}
		n, _ := strconv.Atoi(strings.TrimPrefix(text, "+"))
		return n
	}
	year, month, day := number(m[1], 0), number(m[2], 1), number(m[3], 1)
	hour, minute, second := number(m[4], 0), number(m[5], 0), number(m[6], 0)
	millis := 0
	if m[7] != "" {
		millis = number((m[7] + "00")[:3], 0)
	}
	if month < 1 || month > 12 || day < 1 || day > 31 || hour > 24 || minute > 59 || second > 59 || hour == 24 && (minute > 0 || second > 0 || millis > 0) {
		return time.Time{}, false
	}
	offset := 0
	if zone := m[8]; zone != "" && zone != "Z" && zone != "z" {
		offsetHours, offsetMinutes := number(zone[1:3], 0), number(zone[len(zone)-2:], 0)
		if offsetHours > 23 || offsetMinutes > 59 {
			return time.Time{}, false
		}
		offset = (offsetHours*60 + offsetMinutes) * 60
		if zone[0] == '-' {
			offset = -offset
		}
	}
	// Days past the end of a month roll over into the next one, as in JavaScript.
	date := time.Date(year, time.Month(month), day, hour, minute, second, millis*int(time.Millisecond), time.UTC).Add(-time.Duration(offset) * time.Second)
	if math.Abs(float64(date.UnixMilli())) > maxDateMillis {
		return time.Time{}, false
	}
	return date, true
}

// ISOString is date.toISOString() in JavaScript.
func ISOString(t time.Time) string {
	t = t.UTC()
	year := fmt.Sprintf("%04d", t.Year())
	if t.Year() < 0 || t.Year() > 9999 {
		year = fmt.Sprintf("%+07d", t.Year())
	}
	return year + t.Format("-01-02T15:04:05.000Z")
}
