// Package jsjson reads and writes JSON the way JavaScript's JSON.parse and JSON.stringify do, so output written here
// matches fleetdm.com's generator byte for byte.  Go's encoding/json differs: it sorts map keys, escapes <, > and &,
// and keeps number literals as written.
package jsjson

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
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

// Parse reads JSON as JSON.parse does: a repeated key keeps its first position and takes its last value, and every
// number becomes a float64.
func Parse(data []byte) (Value, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	v, err := parseValue(dec)
	if err != nil {
		return Value{}, err
	}
	if len(bytes.TrimLeft(data[dec.InputOffset():], " \t\r\n")) > 0 {
		return Value{}, errors.New("unexpected data after the JSON value")
	}
	return v, nil
}

func parseValue(dec *json.Decoder) (Value, error) {
	tok, err := dec.Token()
	if err != nil {
		return Value{}, err
	}
	switch t := tok.(type) {
	case nil:
		return Value{Kind: Null}, nil
	case bool:
		return Value{Kind: Bool, Bool: t}, nil
	case string:
		return Value{Kind: String, String: t}, nil
	case json.Number:
		f, err := strconv.ParseFloat(string(t), 64)
		// JavaScript rounds an out-of-range number to Infinity, which JSON.stringify then writes as null.
		if err != nil && !errors.Is(err, strconv.ErrRange) {
			return Value{}, err
		}
		return Value{Kind: Number, Number: f}, nil
	case json.Delim:
		switch t {
		case '[':
			arr := Value{Kind: Array}
			for dec.More() {
				item, err := parseValue(dec)
				if err != nil {
					return Value{}, err
				}
				arr.Items = append(arr.Items, item)
			}
			if _, err := dec.Token(); err != nil {
				return Value{}, err
			}
			return arr, nil
		case '{':
			obj := NewObject()
			for dec.More() {
				keyTok, err := dec.Token()
				if err != nil {
					return Value{}, err
				}
				key, ok := keyTok.(string)
				if !ok {
					return Value{}, fmt.Errorf("object key %v is not a string", keyTok)
				}
				field, err := parseValue(dec)
				if err != nil {
					return Value{}, err
				}
				obj.Set(key, field)
			}
			if _, err := dec.Token(); err != nil {
				return Value{}, err
			}
			return obj, nil
		}
	}
	return Value{}, fmt.Errorf("unexpected JSON token %v", tok)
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
