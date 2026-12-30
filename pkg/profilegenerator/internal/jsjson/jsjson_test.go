package jsjson

import (
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The expected outputs are what Node's JSON.stringify(JSON.parse(in), null, 2) gives.
func TestStringifyMatchesJavaScript(t *testing.T) {
	cases := []struct {
		name, in, out string
	}{
		{
			name: "key order kept, empty containers inline",
			in:   `{"b":1,"a":[1,2,{"c":null}],"d":{},"e":[],"f":"x"}`,
			out:  "{\n  \"b\": 1,\n  \"a\": [\n    1,\n    2,\n    {\n      \"c\": null\n    }\n  ],\n  \"d\": {},\n  \"e\": [],\n  \"f\": \"x\"\n}",
		},
		{
			name: "numbers",
			in:   `{"n":1.0,"m":1e21,"k":1e20,"j":0.000001,"i":1e-7,"h":-0,"g":123456789012345678901,"f":1.5e300,"e":0.1,"d":-2.50,"c":100,"b":1E3,"a":5e-324}`,
			out:  "{\n  \"n\": 1,\n  \"m\": 1e+21,\n  \"k\": 100000000000000000000,\n  \"j\": 0.000001,\n  \"i\": 1e-7,\n  \"h\": 0,\n  \"g\": 123456789012345680000,\n  \"f\": 1.5e+300,\n  \"e\": 0.1,\n  \"d\": -2.5,\n  \"c\": 100,\n  \"b\": 1000,\n  \"a\": 5e-324\n}",
		},
		{
			name: "string escapes",
			in:   `{"s":"quote\" back\\ slash\/ <tag> & amp é \u0001 \u001f \u007f \u2028 \t \n \r \b \f"}`,
			out:  "{\n  \"s\": \"quote\\\" back\\\\ slash/ <tag> & amp é \\u0001 \\u001f \x7f \u2028 \\t \\n \\r \\b \\f\"\n}",
		},
		{
			name: "repeated key keeps its first position and last value",
			in:   `{"dup":1,"x":2,"dup":3}`,
			out:  "{\n  \"dup\": 3,\n  \"x\": 2\n}",
		},
		{
			name: "array-index keys come first, ascending",
			in:   `{"2":"a","1":"b","foo":"c","0":"d","10":"e","01":"f","-1":"g","4294967294":"h","4294967295":"i"}`,
			out:  "{\n  \"0\": \"d\",\n  \"1\": \"b\",\n  \"2\": \"a\",\n  \"10\": \"e\",\n  \"4294967294\": \"h\",\n  \"foo\": \"c\",\n  \"01\": \"f\",\n  \"-1\": \"g\",\n  \"4294967295\": \"i\"\n}",
		},
		{
			name: "array of scalars",
			in:   `[true,false,null,"",0]`,
			out:  "[\n  true,\n  false,\n  null,\n  \"\",\n  0\n]",
		},
		{
			name: "top-level string",
			in:   `"top-level string"`,
			out:  `"top-level string"`,
		},
		{
			name: "astral character",
			in:   `{"emoji":"😀"}`,
			out:  "{\n  \"emoji\": \"😀\"\n}",
		},
		{
			name: "nested empty containers",
			in:   `{"nested":{"a":{"b":[[],{}]}}}`,
			out:  "{\n  \"nested\": {\n    \"a\": {\n      \"b\": [\n        [],\n        {}\n      ]\n    }\n  }\n}",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v, err := Parse([]byte(c.in))
			require.NoError(t, err)
			assert.Equal(t, c.out, Stringify(v, "  "))
		})
	}
}

func TestStringifyWithoutIndent(t *testing.T) {
	v, err := Parse([]byte(` { "a" : [ 1 , { } ] , "b" : "c" } `))
	require.NoError(t, err)
	// Exact bytes, not JSON equality, are what's under test.
	want := `{"a":[1,{}],"b":"c"}`
	assert.Equal(t, want, Stringify(v, ""))
}

func TestParseRejectsWhatJSONParseRejects(t *testing.T) {
	for _, in := range []string{
		``,
		`{`,
		`{"a":1}}`,
		`{"a":1} x`,
		`[1,]`,
		`{'a':1}`,
		`NaN`,
		`01`,
		`"\u12"`,
		`"\u12G4"`,
		`"\x"`,
		`"\u+123"`,
		"\"a\x01\"",
		`{"a" 1}`,
		`-`,
		`1.`,
		`.5`,
		`1e`,
		`tru`,
		`nul`,
		`-01`,
		`"abc`,
		strings.Repeat("[", maxDepth+2),
	} {
		_, err := Parse([]byte(in))
		assert.Error(t, err, in)
	}
}

func TestOutOfRangeNumberWritesNull(t *testing.T) {
	v, err := Parse([]byte(`[1e400,-1e400]`))
	require.NoError(t, err)
	want := `[null,null]`
	assert.Equal(t, want, Stringify(v, ""))
}

func TestNumberString(t *testing.T) {
	for f, want := range map[float64]string{
		0:                           "0",
		math.Copysign(0, -1):        "0",
		-1:                          "-1",
		123.456:                     "123.456",
		1e21:                        "1e+21",
		-1.25e-7:                    "-1.25e-7",
		0.0000012:                   "0.0000012",
		999999999999999900000:       "999999999999999900000",
		math.MaxFloat64:             "1.7976931348623157e+308",
		math.SmallestNonzeroFloat64: "5e-324",
	} {
		assert.Equal(t, want, NumberString(f), "%v", f)
	}
	assert.Equal(t, "null", NumberString(math.NaN()))
	assert.Equal(t, "null", NumberString(math.Inf(1)))
}

func TestSetAddsNewKeysLast(t *testing.T) {
	obj := NewObject()
	obj.Set("b", Value{Kind: Number, Number: 1})
	obj.Set("a", Value{Kind: Number, Number: 2})
	obj.Set("b", Value{Kind: Number, Number: 3})
	want := `{"b":3,"a":2}`
	assert.Equal(t, want, Stringify(obj, ""))
	got, ok := obj.Get("a")
	assert.True(t, ok)
	assert.Equal(t, "2", Stringify(got, ""))
	_, ok = Value{Kind: Array}.Get("a")
	assert.False(t, ok)
}

// JSON.parse keeps an escaped lone surrogate, and JSON.stringify writes it back as the escape.  The expected values are
// what Node returns.
func TestLoneSurrogatesAreKept(t *testing.T) {
	for _, in := range []string{
		`{"\ud800":1,"\ud801":2}`,
		`{"\ud83d":{"\udc00":"\ud800A"}}`,
	} {
		v, err := Parse([]byte(in))
		require.NoError(t, err, in)
		assert.Equal(t, in, Stringify(v, ""), in)
	}

	v, err := Parse([]byte(`["a\udc00b","😀","\ud83d","\ud83dx","\ude00\ud83d","\ud83d😀","𐀀","Aé"]`))
	require.NoError(t, err)
	assert.Equal(t, `["a\udc00b","😀","\ud83d","\ud83dx","\ude00\ud83d","\ud83d😀","𐀀","Aé"]`, Stringify(v, ""))
	assert.Len(t, v.Items[0].String, 5, "a lone surrogate is held as three bytes")
}

// The expected values are what String() returns in JavaScript.
func TestToString(t *testing.T) {
	for in, want := range map[string]string{
		`null`:               "null",
		`true`:               "true",
		`1.5`:                "1.5",
		`1e21`:               "1e+21",
		`"s"`:                "s",
		`[1,null,[2,3],"x"]`: "1,,2,3,x",
		`{"a":1}`:            "[object Object]",
		`[]`:                 "",
		`1e400`:              "Infinity",
		`-1e400`:             "-Infinity",
	} {
		v, err := Parse([]byte(in))
		require.NoError(t, err)
		assert.Equal(t, want, ToString(v), in)
	}
}

// The expected value is what the JavaScript generator's framework (rttc) makes of the same JSON.
func TestJSONCompatible(t *testing.T) {
	v, err := Parse([]byte(`[{"a":1e400,"b":-1e400,"c":[1e400,1.5],"d":{"e":-1e400},"f":"x"}]`))
	require.NoError(t, err)
	want := `[{"a":0,"b":0,"c":[0,1.5],"d":{"e":0},"f":"x"}]`
	assert.Equal(t, want, Stringify(JSONCompatible(v), ""))
	assert.True(t, math.IsInf(v.Items[0].Fields["a"].Number, 1), "the original is unchanged")
}

func TestCodePointWidth(t *testing.T) {
	loneSurrogate, err := Parse([]byte(`"\ud800x"`))
	require.NoError(t, err)
	for s, want := range map[string]int{"": 0, "a": 1, "é": 2, "😀": 4, loneSurrogate.String: 3, "\xff": 1} {
		assert.Equal(t, want, CodePointWidth(s), "%q", s)
	}
}
