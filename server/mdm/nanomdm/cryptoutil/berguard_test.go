package cryptoutil

import (
	"bytes"
	"encoding/asn1"
	"encoding/base64"
	"errors"
	"testing"
	"time"
)

// indefSeq is a 2-byte BER header: constructed SEQUENCE with indefinite length.
var indefSeq = []byte{0x30, 0x80}

// eoc is the 2-byte end-of-contents marker that closes an indefinite-length
// container.
var eoc = []byte{0x00, 0x00}

// buildNestedIndefiniteSequences returns a BER payload that nests N
// indefinite-length SEQUENCEs inside each other.
func buildNestedIndefiniteSequences(depth int) []byte {
	out := make([]byte, 0, depth*4)
	for range depth {
		out = append(out, indefSeq...)
	}
	for range depth {
		out = append(out, eoc...)
	}
	return out
}

func TestValidateBERDepth_RealMdmSignature(t *testing.T) {
	for name, header := range map[string]string{
		"header1": mdmSignatureHeader1,
		"header2": mdmSignatureHeader2,
	} {
		t.Run(name, func(t *testing.T) {
			sig, err := base64.StdEncoding.DecodeString(header)
			if err != nil {
				t.Fatalf("decode: %v", err)
			}
			if err := ValidateBERDepth(sig, MaxBERDepth); err != nil {
				t.Fatalf("real Apple MDM signature rejected at depth %d: %v", MaxBERDepth, err)
			}
		})
	}
}

// buildChainedEmptyIndefiniteSequences returns N empty indefinite-length SEQUENCEs, an INTEGER, and N end-of-contents markers.
// pkcs7's decoder reads one child before looking for a terminator, so it parses this as N nested levels.
func buildChainedEmptyIndefiniteSequences(depth int) []byte {
	out := append(bytes.Repeat([]byte{0x30, 0x80, 0x00, 0x00}, depth), 0x02, 0x01, 0x01)
	return append(out, bytes.Repeat(eoc, depth)...)
}

func TestValidateBERDepth_AcceptsExactlyAtCap(t *testing.T) {
	for _, build := range []func(int) []byte{buildNestedIndefiniteSequences, buildChainedEmptyIndefiniteSequences} {
		if err := ValidateBERDepth(build(MaxBERDepth), MaxBERDepth); err != nil {
			t.Fatalf("depth %d should be accepted, got: %v", MaxBERDepth, err)
		}
	}
}

func TestValidateBERDepth_RejectsOneOverCap(t *testing.T) {
	for _, build := range []func(int) []byte{buildNestedIndefiniteSequences, buildChainedEmptyIndefiniteSequences} {
		if err := ValidateBERDepth(build(MaxBERDepth+1), MaxBERDepth); !errors.Is(err, ErrBERTooDeep) {
			t.Fatalf("depth %d should be rejected with ErrBERTooDeep, got: %v", MaxBERDepth+1, err)
		}
	}
}

func TestValidateBERDepth_RejectsDoSPayloadFast(t *testing.T) {
	// 10,000 nested indefinite-length SEQUENCEs: Our pre-walk must reject
	// this in milliseconds with negligible allocation.
	payload := buildNestedIndefiniteSequences(10_000)
	start := time.Now()
	err := ValidateBERDepth(payload, MaxBERDepth)
	elapsed := time.Since(start)
	if !errors.Is(err, ErrBERTooDeep) {
		t.Fatalf("expected ErrBERTooDeep on 10k-deep payload, got: %v", err)
	}
	if elapsed > 50*time.Millisecond {
		t.Fatalf("walker too slow: %v (expected <50ms)", elapsed)
	}
}

func TestValidateBERDepth_MalformedReturnsNil(t *testing.T) {
	cases := map[string][]byte{
		"empty":                          {},
		"single tag, no length":          {0x30},
		"truncated long-form length":     {0x30, 0x82, 0x01},
		"long-form length count zero":    {0x30, 0x80, 0x80}, // n=0 is reserved
		"long-form length count nine":    {0x30, 0x89, 0, 0, 0, 0, 0, 0, 0, 0, 0},
		"length exceeds remaining bytes": {0x30, 0x05, 0x01},
		"indefinite on primitive tag":    {0x02, 0x80, 0x00, 0x00},
		"multi-byte tag truncated":       {0x1F, 0x81},
	}
	for name, payload := range cases {
		t.Run(name, func(t *testing.T) {
			if err := ValidateBERDepth(payload, MaxBERDepth); err != nil {
				t.Fatalf("expected nil on malformed %q, got %v", name, err)
			}
		})
	}
}

func TestValidateBERDepth_FlatPrimitivesUnaffected(t *testing.T) {
	// A handful of stacked top-level primitive INTEGERs: depth 0, must pass.
	var b bytes.Buffer
	for i := range 100 {
		b.Write([]byte{0x02, 0x01, byte(i)})
	}
	if err := ValidateBERDepth(b.Bytes(), MaxBERDepth); err != nil {
		t.Fatalf("flat primitives rejected: %v", err)
	}
}

func TestValidateBERDepth_MixedDefiniteAndIndefinite(t *testing.T) {
	// SEQUENCE (definite, 7 bytes content) {
	//   SEQUENCE (indefinite) {
	//     INTEGER 0x01
	//   } EOC
	// }
	payload := []byte{
		0x30, 0x07,
		0x30, 0x80,
		0x02, 0x01, 0x01,
		0x00, 0x00,
	}
	if err := ValidateBERDepth(payload, MaxBERDepth); err != nil {
		t.Fatalf("mixed structure rejected: %v", err)
	}
	// Same shape, two levels deep, with cap=1 -> should reject.
	if err := ValidateBERDepth(payload, 1); !errors.Is(err, ErrBERTooDeep) {
		t.Fatalf("expected ErrBERTooDeep with cap=1, got: %v", err)
	}
}

// buildIndefiniteSequence returns an indefinite-length SEQUENCE holding n INTEGERs.
func buildIndefiniteSequence(n int) []byte {
	out := append([]byte{0x30, 0x80}, bytes.Repeat([]byte{0x02, 0x01, 0x00}, n)...)
	return append(out, eoc...)
}

func TestValidateBERDepth_IndefiniteChildren(t *testing.T) {
	if err := ValidateBERDepth(buildIndefiniteSequence(maxBERIndefiniteChildren), MaxBERDepth); err != nil {
		t.Fatalf("%d children should be accepted, got: %v", maxBERIndefiniteChildren, err)
	}
	if err := ValidateBERDepth(buildIndefiniteSequence(maxBERIndefiniteChildren+1), MaxBERDepth); !errors.Is(err, ErrBERTooWide) {
		t.Fatalf("%d children should be rejected with ErrBERTooWide, got: %v", maxBERIndefiniteChildren+1, err)
	}

	half := buildIndefiniteSequence(maxBERIndefiniteChildren/2 + 1)
	if err := ValidateBERDepth(append(append([]byte{}, half...), half...), MaxBERDepth); !errors.Is(err, ErrBERTooWide) {
		t.Fatalf("children of separate containers should count together, got: %v", err)
	}

	definite, err := asn1.Marshal(asn1.RawValue{
		Tag:        asn1.TagSequence,
		IsCompound: true,
		Bytes:      bytes.Repeat([]byte{0x02, 0x01, 0x00}, 10_000),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := ValidateBERDepth(definite, MaxBERDepth); err != nil {
		t.Fatalf("definite-length SEQUENCE rejected: %v", err)
	}
}

func TestValidateBERDepth_RejectsWidePayloadFast(t *testing.T) {
	payload := buildIndefiniteSequence(700_000)
	start := time.Now()
	err := ValidateBERDepth(payload, MaxBERDepth)
	elapsed := time.Since(start)
	if !errors.Is(err, ErrBERTooWide) {
		t.Fatalf("expected ErrBERTooWide, got: %v", err)
	}
	if elapsed > 50*time.Millisecond {
		t.Fatalf("walker too slow: %v (expected <50ms)", elapsed)
	}
}

// buildSequencesPastParent returns n SEQUENCEs, each declaring only the header of a child SEQUENCE whose content is the
// rest of the input.
func buildSequencesPastParent(t *testing.T, n int) []byte {
	out := []byte{0x05, 0x00}
	for range n {
		child, err := asn1.Marshal(asn1.RawValue{Tag: asn1.TagSequence, IsCompound: true, Bytes: out})
		if err != nil {
			t.Fatal(err)
		}
		parent, err := asn1.Marshal(asn1.RawValue{Tag: asn1.TagSequence, IsCompound: true, Bytes: child[:len(child)-len(out)]})
		if err != nil {
			t.Fatal(err)
		}
		out = append(parent, out...)
	}
	return out
}

func TestValidateBERDepth_ElementExceedsParent(t *testing.T) {
	wide := buildIndefiniteSequence(maxBERIndefiniteChildren + 1)
	octets, err := asn1.Marshal(wide)
	if err != nil {
		t.Fatal(err)
	}
	parent, err := asn1.Marshal(asn1.RawValue{Tag: asn1.TagSequence, IsCompound: true, Bytes: octets[:len(octets)-len(wide)]})
	if err != nil {
		t.Fatal(err)
	}

	cases := map[string][]byte{
		"primitive":                           {0x30, 0x02, 0x04, 0x03, 0x01, 0x02, 0x03},
		"constructed":                         {0x30, 0x02, 0x30, 0x03, 0x02, 0x01, 0x01},
		"header":                              {0x30, 0x01, 0x02, 0x01, 0x01},
		"end-of-contents":                     {0x30, 0x06, 0x30, 0x80, 0x02, 0x01, 0x01, 0x00, 0x00},
		"primitive inside indefinite-length":  {0x30, 0x04, 0x30, 0x80, 0x04, 0x03, 0x01, 0x02, 0x03, 0x00, 0x00},
		"nested SEQUENCEs":                    buildSequencesPastParent(t, 32),
		"primitive holding indefinite-length": append(parent, wide...),
	}
	for name, payload := range cases {
		t.Run(name, func(t *testing.T) {
			if err := ValidateBERDepth(payload, MaxBERDepth); !errors.Is(err, ErrBERExceedsParent) {
				t.Fatalf("expected ErrBERExceedsParent, got: %v", err)
			}
		})
	}
}
