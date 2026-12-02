package variables

import (
	"errors"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"
)

// Dialect is the interpreter a preamble is written for.
type Dialect int

const (
	DialectPOSIX Dialect = iota
	DialectPowerShell
	// DialectPython takes no preamble; see PythonEscape.
	DialectPython
)

// ErrPowerShellLeadingParamBlock reports that a preamble can't be placed around
// the script's leading param() block.
var ErrPowerShellLeadingParamBlock = errors.New("PowerShell script starts with a param() block")

const utf8BOM = "\ufeff"

// PosixQuote returns value as a single-quoted word. It is only safe inside the
// LC_ALL=C region Preamble builds: some libc decoders accept 0x27 as a multi-byte
// trail byte, letting a value ending on a lead byte consume its closing quote.
func PosixQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

// PowerShellCharArray returns an expression evaluating to value, built from its
// UTF-16 code units. Nothing from value reaches the script as source text, so the
// four Unicode code points PowerShell also treats as single quotes can't break
// out. It avoids method calls so it still evaluates under ConstrainedLanguage.
func PowerShellCharArray(value string) string {
	if value == "" {
		return "''"
	}
	units := utf16.Encode([]rune(value))
	var b strings.Builder
	b.WriteString("([char[]](")
	for i, u := range units {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatUint(uint64(u), 10))
	}
	b.WriteString(") -join '')")
	return b.String()
}

// Preamble builds the assignments defining vars, keyed by the full variable
// name (e.g. FLEET_VAR_HOST_UUID). Output is ordered by name.
func Preamble(vars map[string]string, dialect Dialect) string {
	if len(vars) == 0 || dialect == DialectPython {
		return ""
	}
	names := make([]string, 0, len(vars))
	for name := range vars {
		names = append(names, name)
	}
	sort.Strings(names)

	var b strings.Builder
	if dialect == DialectPowerShell {
		for _, name := range names {
			b.WriteByte('$')
			b.WriteString(name)
			b.WriteString(" = ")
			b.WriteString(PowerShellCharArray(vars[name]))
			b.WriteString("\r\n")
		}
		return b.String()
	}

	// see PosixQuote: the assignments must parse in a single-byte locale
	b.WriteString("__fleet_lc=${LC_ALL-}; __fleet_lg=${LANG-}; LC_ALL=C; LANG=C\n")
	b.WriteString("export")
	for _, name := range names {
		b.WriteByte(' ')
		b.WriteString(name)
		b.WriteByte('=')
		b.WriteString(PosixQuote(vars[name]))
	}
	b.WriteString("\nLC_ALL=${__fleet_lc}; LANG=${__fleet_lg}; unset __fleet_lc __fleet_lg\n")
	return b.String()
}

// CheckPreamble reports whether InsertPreamble would refuse to place a preamble
// in contents for dialect, so callers can find out before paying for a value.
func CheckPreamble(contents string, dialect Dialect) error {
	if dialect != DialectPowerShell {
		return nil
	}
	_, err := powerShellPreamblePos(contents)
	return err
}

// InsertPreamble places preamble ahead of the body, keeping any shebang on line
// 1 so the interpreter is still chosen the same way.
func InsertPreamble(contents, preamble string, dialect Dialect) (string, error) {
	if preamble == "" {
		return contents, nil
	}
	if dialect == DialectPowerShell {
		pos, err := powerShellPreamblePos(contents)
		if err != nil {
			return "", err
		}
		if before := strings.TrimPrefix(contents[:pos], utf8BOM); before != "" && !strings.HasSuffix(before, "\n") {
			preamble = "\r\n" + preamble
		}
		return contents[:pos] + preamble + contents[pos:], nil
	}
	if !strings.HasPrefix(contents, "#!") {
		return preamble + contents, nil
	}
	if i := strings.IndexByte(contents, '\n'); i >= 0 {
		return contents[:i+1] + preamble + contents[i+1:], nil
	}
	return contents + "\n" + preamble, nil
}

// powerShellPreamblePos returns the offset to insert a preamble at. PowerShell
// wants a byte order mark, using statements, and a param() block each to come
// first, so the preamble goes after all of them.
func powerShellPreamblePos(contents string) (int, error) {
	pos := 0
	if strings.HasPrefix(contents, utf8BOM) {
		pos = len(utf8BOM)
	}
	insert := pos

	for {
		trimmed := strings.TrimLeft(contents[pos:], " \t\r\n")
		pos = len(contents) - len(trimmed)
		switch {
		case trimmed == "":
			return insert, nil

		case strings.HasPrefix(trimmed, "<#"):
			// block comments do not nest, and PowerShell rejects an unterminated one
			end := strings.Index(trimmed, "#>")
			if end < 0 {
				return insert, nil
			}
			pos += end + len("#>")

		case strings.HasPrefix(trimmed, "#"):
			nl := strings.IndexByte(trimmed, '\n')
			if nl < 0 {
				return insert, nil
			}
			pos += nl + 1

		case hasKeyword(trimmed, "using"):
			nl := strings.IndexByte(trimmed, '\n')
			if nl < 0 {
				return len(contents), nil
			}
			pos += nl + 1
			insert = pos

		case strings.HasPrefix(trimmed, "["):
			// [CmdletBinding()] may precede param(); [Type]::Member is ordinary code
			after, ok := skipBracketed(trimmed)
			if !ok {
				return insert, nil
			}
			pos = len(contents) - len(after)

		default:
			if hasKeyword(trimmed, "param") {
				n, ok := skipParamBlock(trimmed)
				// a default can't use a variable the preamble defines below it
				if !ok || referencesPreambleVariable(trimmed[:n]) {
					return 0, ErrPowerShellLeadingParamBlock
				}
				return startOfNextLine(contents, pos+n), nil
			}
			return insert, nil
		}
	}
}

func referencesPreambleVariable(s string) bool {
	for _, prefix := range []string{"FLEET_VAR_", "FLEET_HOST_VITAL_"} {
		if strings.Contains(s, "$"+prefix) || strings.Contains(s, "${"+prefix) {
			return true
		}
	}
	return false
}

// startOfNextLine advances past the rest of the line at i.
func startOfNextLine(s string, i int) int {
	for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '\r') {
		i++
	}
	if i < len(s) && s[i] == '\n' {
		i++
	}
	return i
}

// skipParamBlock returns the offset past a param(...) block, reporting false
// when it never closes.
func skipParamBlock(s string) (int, bool) {
	i := strings.IndexByte(s, '(')
	if i < 0 {
		return 0, false
	}
	depth := 0
	for i < len(s) {
		switch s[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i + 1, true
			}
		case '\'':
			i = skipSingleQuoted(s, i)
			continue
		case '"':
			i = skipDoubleQuoted(s, i)
			continue
		case '<':
			if i+1 < len(s) && s[i+1] == '#' {
				end := strings.Index(s[i:], "#>")
				if end < 0 {
					return 0, false
				}
				i += end + len("#>")
				continue
			}
		case '#':
			nl := strings.IndexByte(s[i:], '\n')
			if nl < 0 {
				return 0, false
			}
			i += nl + 1
			continue
		}
		i++
	}
	return 0, false
}

// skipSingleQuoted returns the offset past a '...' string, where a doubled
// quote is a literal one.
func skipSingleQuoted(s string, i int) int {
	for i++; i < len(s); i++ {
		if s[i] != '\'' {
			continue
		}
		if i+1 < len(s) && s[i+1] == '\'' {
			i++
			continue
		}
		return i + 1
	}
	return len(s)
}

// skipDoubleQuoted returns the offset past a "..." string; a backtick escapes.
func skipDoubleQuoted(s string, i int) int {
	for i++; i < len(s); i++ {
		switch s[i] {
		case '`':
			i++
		case '"':
			if i+1 < len(s) && s[i+1] == '"' {
				i++
				continue
			}
			return i + 1
		}
	}
	return len(s)
}

func skipBracketed(s string) (string, bool) {
	depth := 0
	for i, c := range s {
		switch c {
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 {
				return s[i+1:], true
			}
		}
	}
	return "", false
}

// hasKeyword reports whether s opens with kw as a complete word.
func hasKeyword(s, kw string) bool {
	if len(s) < len(kw) || !strings.EqualFold(s[:len(kw)], kw) {
		return false
	}
	after := s[len(kw):]
	if after == "" {
		return true
	}
	c := after[0]
	return !(c == '_' || c == '-' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z'))
}
