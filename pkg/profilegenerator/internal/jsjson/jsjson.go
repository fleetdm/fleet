// Package jsjson reads and writes JSON the way JavaScript's JSON.parse and JSON.stringify do, so output written here
// matches the JavaScript generator's byte for byte.  Go's encoding/json differs: it sorts map keys, escapes <, > and &,
// and keeps number literals as written.
package jsjson

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// Kind is the type of a JSON value.
type Kind int

const (
	Null Kind = iota
	Bool
	Number
	String
	Array
	Object
)

// Value is a JSON value.
type Value struct {
	Kind   Kind
	Bool   bool
	Number float64
	String string
	Items  []Value
	// Keys and Fields hold an object's members.  Keys is in the order they were added; Stringify writes them in
	// JavaScript's order.
	Keys   []string
	Fields map[string]Value
}

// Get is an object's member, and whether it has one by that key.
func (v Value) Get(key string) (Value, bool) {
	if v.Kind != Object {
		return Value{}, false
	}
	field, ok := v.Fields[key]
	return field, ok
}

// Set adds or replaces a member of v, which must be an object.  A new key goes last.
func (v *Value) Set(key string, field Value) {
	if v.Fields == nil {
		v.Fields = map[string]Value{}
	}
	if _, ok := v.Fields[key]; !ok {
		v.Keys = append(v.Keys, key)
	}
	v.Fields[key] = field
}

// NewObject is an empty object.
func NewObject() Value { return Value{Kind: Object, Fields: map[string]Value{}} }

// Parse reads JSON as JSON.parse does: a repeated key keeps its first position and takes its last value, every
// number becomes a float64, and an escaped lone surrogate, such as \ud800, is kept.  Go strings can't hold a lone
// surrogate as a character, so it is kept as its three-byte encoding, which Stringify writes back as the escape.
func Parse(data []byte) (Value, error) {
	p := parser{data: data}
	p.skipSpace()
	v, err := p.value(0)
	if err != nil {
		return Value{}, err
	}
	p.skipSpace()
	if p.pos < len(p.data) {
		return Value{}, p.errorf("unexpected data after the JSON value")
	}
	return v, nil
}

// maxDepth bounds nesting, where JSON.parse would run out of stack.
const maxDepth = 10000

type parser struct {
	data []byte
	pos  int
}

func (p *parser) errorf(format string, args ...any) error {
	return fmt.Errorf("invalid JSON at offset %d: %s", p.pos, fmt.Sprintf(format, args...))
}

func (p *parser) skipSpace() {
	for p.pos < len(p.data) && strings.IndexByte(" \t\n\r", p.data[p.pos]) >= 0 {
		p.pos++
	}
}

func (p *parser) consume(literal string) bool {
	if bytes.HasPrefix(p.data[p.pos:], []byte(literal)) {
		p.pos += len(literal)
		return true
	}
	return false
}

func (p *parser) value(depth int) (Value, error) {
	if depth > maxDepth {
		return Value{}, p.errorf("nested too deeply")
	}
	if p.pos >= len(p.data) {
		return Value{}, p.errorf("unexpected end of input")
	}
	switch c := p.data[p.pos]; {
	case c == '{':
		return p.object(depth)
	case c == '[':
		return p.array(depth)
	case c == '"':
		s, err := p.string()
		return Value{Kind: String, String: s}, err
	case p.consume("true"):
		return Value{Kind: Bool, Bool: true}, nil
	case p.consume("false"):
		return Value{Kind: Bool}, nil
	case p.consume("null"):
		return Value{Kind: Null}, nil
	case c == '-' || c >= '0' && c <= '9':
		return p.number()
	}
	return Value{}, p.errorf("unexpected character %q", p.data[p.pos])
}

func (p *parser) object(depth int) (Value, error) {
	p.pos++
	obj := NewObject()
	p.skipSpace()
	if p.consume("}") {
		return obj, nil
	}
	for {
		p.skipSpace()
		if p.pos >= len(p.data) || p.data[p.pos] != '"' {
			return Value{}, p.errorf("expected a string key")
		}
		key, err := p.string()
		if err != nil {
			return Value{}, err
		}
		p.skipSpace()
		if !p.consume(":") {
			return Value{}, p.errorf("expected ':'")
		}
		p.skipSpace()
		field, err := p.value(depth + 1)
		if err != nil {
			return Value{}, err
		}
		obj.Set(key, field)
		p.skipSpace()
		if p.consume("}") {
			return obj, nil
		}
		if !p.consume(",") {
			return Value{}, p.errorf("expected ',' or '}'")
		}
	}
}

func (p *parser) array(depth int) (Value, error) {
	p.pos++
	arr := Value{Kind: Array}
	p.skipSpace()
	if p.consume("]") {
		return arr, nil
	}
	for {
		p.skipSpace()
		item, err := p.value(depth + 1)
		if err != nil {
			return Value{}, err
		}
		arr.Items = append(arr.Items, item)
		p.skipSpace()
		if p.consume("]") {
			return arr, nil
		}
		if !p.consume(",") {
			return Value{}, p.errorf("expected ',' or ']'")
		}
	}
}

var jsonNumber = regexp.MustCompile(`^-?(?:0|[1-9][0-9]*)(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?`)

func (p *parser) number() (Value, error) {
	literal := jsonNumber.Find(p.data[p.pos:])
	if literal == nil {
		return Value{}, p.errorf("invalid number")
	}
	f, err := strconv.ParseFloat(string(literal), 64)
	// JavaScript rounds an out-of-range number to Infinity, which JSON.stringify then writes as null.
	if err != nil && !errors.Is(err, strconv.ErrRange) {
		return Value{}, p.errorf("invalid number")
	}
	p.pos += len(literal)
	return Value{Kind: Number, Number: f}, nil
}

func (p *parser) string() (string, error) {
	p.pos++
	var b strings.Builder
	for {
		if p.pos >= len(p.data) {
			return "", p.errorf("unterminated string")
		}
		c := p.data[p.pos]
		switch {
		case c == '"':
			p.pos++
			return b.String(), nil
		case c < 0x20:
			return "", p.errorf("control character in string")
		case c == '\\':
			if err := p.escape(&b); err != nil {
				return "", err
			}
		default:
			// Invalid UTF-8 becomes U+FFFD, as it does when JavaScript decodes the bytes.
			r, size := utf8.DecodeRune(p.data[p.pos:])
			b.WriteRune(r)
			p.pos += size
		}
	}
}

func (p *parser) escape(b *strings.Builder) error {
	p.pos++
	if p.pos >= len(p.data) {
		return p.errorf("unterminated escape")
	}
	c := p.data[p.pos]
	p.pos++
	if simple := strings.IndexByte(`"\/bfnrt`, c); simple >= 0 {
		b.WriteByte("\"\\/\b\f\n\r\t"[simple])
		return nil
	}
	if c != 'u' {
		return p.errorf("invalid escape")
	}
	unit, err := p.hex4()
	if err != nil {
		return err
	}
	if utf16.IsSurrogate(rune(unit)) && unit < 0xdc00 && bytes.HasPrefix(p.data[p.pos:], []byte(`\u`)) {
		save := p.pos
		p.pos += 2
		low, err := p.hex4()
		if err == nil && low >= 0xdc00 && low <= 0xdfff {
			b.WriteRune(utf16.DecodeRune(rune(unit), rune(low)))
			return nil
		}
		p.pos = save
	}
	if utf16.IsSurrogate(rune(unit)) {
		writeLoneSurrogate(b, unit)
		return nil
	}
	b.WriteRune(rune(unit))
	return nil
}

func (p *parser) hex4() (uint16, error) {
	if p.pos+4 > len(p.data) {
		return 0, p.errorf("invalid \\u escape")
	}
	n, err := strconv.ParseUint(string(p.data[p.pos:p.pos+4]), 16, 16)
	if err != nil || bytes.ContainsAny(p.data[p.pos:p.pos+4], "+-_") {
		return 0, p.errorf("invalid \\u escape")
	}
	p.pos += 4
	return uint16(n), nil
}

// writeLoneSurrogate writes a surrogate's three-byte encoding, which isn't valid UTF-8, so nothing else produces it.
func writeLoneSurrogate(b *strings.Builder, unit uint16) {
	b.WriteByte(0xe0 | byte(unit>>12))
	b.WriteByte(0x80 | byte((unit>>6)&0x3f))
	b.WriteByte(0x80 | byte(unit&0x3f))
}

// CodePointWidth is how many bytes the code point s starts with takes, counting a lone surrogate Parse kept as one code
// point, as JavaScript does.  It is 0 for an empty s.
func CodePointWidth(s string) int {
	if s == "" {
		return 0
	}
	if _, ok := loneSurrogateAt(s); ok {
		return 3
	}
	_, width := utf8.DecodeRuneInString(s)
	return width
}

// loneSurrogateAt is the lone surrogate s starts with, if it starts with one's three-byte encoding.
func loneSurrogateAt(s string) (uint16, bool) {
	if len(s) < 3 || s[0] != 0xed || s[1] < 0xa0 || s[1] > 0xbf || s[2]&0xc0 != 0x80 {
		return 0, false
	}
	return uint16(s[0]&0x0f)<<12 | uint16(s[1]&0x3f)<<6 | uint16(s[2]&0x3f), true
}

// Stringify writes a value as JSON.stringify(value, null, indent) does.  An empty indent writes it on one line.
func Stringify(v Value, indent string) string {
	var b strings.Builder
	writeValue(&b, v, indent, "")
	return b.String()
}

func writeValue(b *strings.Builder, v Value, indent, current string) {
	switch v.Kind {
	case Null:
		b.WriteString("null")
	case Bool:
		b.WriteString(strconv.FormatBool(v.Bool))
	case Number:
		b.WriteString(NumberString(v.Number))
	case String:
		writeString(b, v.String)
	case Array:
		if len(v.Items) == 0 {
			b.WriteString("[]")
			return
		}
		inner := current + indent
		b.WriteByte('[')
		for i, item := range v.Items {
			if i > 0 {
				b.WriteByte(',')
			}
			if indent != "" {
				b.WriteString("\n" + inner)
			}
			writeValue(b, item, indent, inner)
		}
		if indent != "" {
			b.WriteString("\n" + current)
		}
		b.WriteByte(']')
	case Object:
		if len(v.Keys) == 0 {
			b.WriteString("{}")
			return
		}
		inner := current + indent
		b.WriteByte('{')
		for i, key := range orderedKeys(v.Keys) {
			if i > 0 {
				b.WriteByte(',')
			}
			if indent != "" {
				b.WriteString("\n" + inner)
			}
			writeString(b, key)
			b.WriteByte(':')
			if indent != "" {
				b.WriteByte(' ')
			}
			writeValue(b, v.Fields[key], indent, inner)
		}
		if indent != "" {
			b.WriteString("\n" + current)
		}
		b.WriteByte('}')
	}
}

// orderedKeys is keys in the order JavaScript enumerates an object's properties: array indexes first, ascending, then
// the rest in the order they were added.
func orderedKeys(keys []string) []string {
	var indexes, others []string
	for _, key := range keys {
		if isArrayIndex(key) {
			indexes = append(indexes, key)
		} else {
			others = append(others, key)
		}
	}
	if len(indexes) == 0 {
		return keys
	}
	slices.SortFunc(indexes, func(a, b string) int {
		return cmp.Or(cmp.Compare(len(a), len(b)), strings.Compare(a, b))
	})
	return append(indexes, others...)
}

// isArrayIndex is whether key is an integer from 0 to 2^32-2 written without leading zeros.
func isArrayIndex(key string) bool {
	if key == "" || len(key) > 10 || (len(key) > 1 && key[0] == '0') {
		return false
	}
	n, err := strconv.ParseUint(key, 10, 64)
	return err == nil && n < math.MaxUint32
}

// writeString escapes only what JSON.stringify escapes: the quote, the backslash, and control characters below U+0020.
func writeString(b *strings.Builder, s string) {
	b.WriteByte('"')
	for len(s) > 0 {
		// JSON.stringify escapes a lone surrogate, and Parse keeps one as its three-byte encoding.
		if unit, ok := loneSurrogateAt(s); ok {
			fmt.Fprintf(b, `\u%04x`, unit)
			s = s[3:]
			continue
		}
		r, size := utf8.DecodeRuneInString(s)
		switch {
		case r == '"':
			b.WriteString(`\"`)
		case r == '\\':
			b.WriteString(`\\`)
		case r == '\b':
			b.WriteString(`\b`)
		case r == '\f':
			b.WriteString(`\f`)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case r < 0x20:
			fmt.Fprintf(b, `\u%04x`, r)
		default:
			b.WriteString(s[:size])
		}
		s = s[size:]
	}
	b.WriteByte('"')
}

// NumberString is JavaScript's Number.prototype.toString for a finite number, and "null" otherwise, as
// JSON.stringify writes them.
func NumberString(f float64) string {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return "null"
	}
	if f == 0 {
		return "0"
	}
	sign := ""
	if f < 0 {
		sign = "-"
		f = -f
	}
	// The shortest digits that round-trip, and the exponent n such that the number is 0.digits × 10^n.
	mantissa, exp, _ := strings.Cut(strconv.FormatFloat(f, 'e', -1, 64), "e")
	digits := strings.Replace(mantissa, ".", "", 1)
	e, _ := strconv.Atoi(exp)
	n := e + 1
	k := len(digits)
	switch {
	case k <= n && n <= 21:
		return sign + digits + strings.Repeat("0", n-k)
	case 0 < n && n <= 21:
		return sign + digits[:n] + "." + digits[n:]
	case -6 < n && n <= 0:
		return sign + "0." + strings.Repeat("0", -n) + digits
	}
	exponent := "e+" + strconv.Itoa(n-1)
	if n-1 < 0 {
		exponent = "e-" + strconv.Itoa(-(n - 1))
	}
	if k == 1 {
		return sign + digits + exponent
	}
	return sign + digits[:1] + "." + digits[1:] + exponent
}

// Quote is JSON.stringify(s).
func Quote(s string) string {
	var b strings.Builder
	writeString(&b, s)
	return b.String()
}

// ToString is String(v) in JavaScript.
func ToString(v Value) string {
	switch v.Kind {
	case Null:
		return "null"
	case Bool:
		return strconv.FormatBool(v.Bool)
	case Number:
		// JSON.stringify writes these as null, and String() by name.
		switch {
		case math.IsNaN(v.Number):
			return "NaN"
		case math.IsInf(v.Number, 1):
			return "Infinity"
		case math.IsInf(v.Number, -1):
			return "-Infinity"
		}
		return NumberString(v.Number)
	case String:
		return v.String
	case Array:
		// Array.prototype.join writes null as nothing.
		items := make([]string, len(v.Items))
		for i, item := range v.Items {
			if item.Kind != Null {
				items[i] = ToString(item)
			}
		}
		return strings.Join(items, ",")
	}
	return "[object Object]"
}

// JSONCompatible is v with every number JSON can't hold, Infinity or NaN, as 0, which is what the JavaScript
// generator's framework does to a JSON value it passes to a helper.
func JSONCompatible(v Value) Value {
	switch v.Kind {
	case Number:
		if math.IsInf(v.Number, 0) || math.IsNaN(v.Number) {
			v.Number = 0
		}
	case Array:
		items := make([]Value, len(v.Items))
		for i, item := range v.Items {
			items[i] = JSONCompatible(item)
		}
		v.Items = items
	case Object:
		compatible := NewObject()
		for _, key := range v.Keys {
			compatible.Set(key, JSONCompatible(v.Fields[key]))
		}
		return compatible
	}
	return v
}

// OrderedKeys is an object's keys in JavaScript's order, as Object.keys returns them: array indexes first, ascending,
// then the rest in the order they were added.
func (v Value) OrderedKeys() []string { return orderedKeys(v.Keys) }

// Clone is a copy of an object that can be changed without changing v.
func (v Value) Clone() Value {
	if v.Kind != Object {
		return v
	}
	clone := NewObject()
	for _, key := range v.Keys {
		clone.Set(key, v.Fields[key])
	}
	return clone
}

// Delete removes an object's member.
func (v *Value) Delete(key string) {
	if _, ok := v.Fields[key]; !ok {
		return
	}
	delete(v.Fields, key)
	v.Keys = slices.DeleteFunc(v.Keys, func(k string) bool { return k == key })
}

// KeyOrder is keys, added to an object in this order, in the order JavaScript enumerates them.
func KeyOrder(keys []string) []string { return orderedKeys(slices.Clone(keys)) }
