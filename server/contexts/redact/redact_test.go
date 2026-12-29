package redact

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestScrubJSON(t *testing.T) {
	ctx := NewContext(t.Context())
	Record(ctx, "s3cr3t", `a"b<c>`, "s3cr3t-longer", "")

	var sb strings.Builder
	enc := json.NewEncoder(JSONWriter(ctx, &sb))
	require.NoError(t, enc.Encode(map[string]string{
		"reason": `invalid PayloadType: s3cr3t-longer, s3cr3t and a"b<c>`,
	}))

	out := sb.String()
	require.NotContains(t, out, "s3cr3t")
	require.NotContains(t, out, `a\"b<c>`)
	require.NotContains(t, out, "a\"b\u003c")
	require.Contains(t, out, "invalid PayloadType: [redacted], [redacted] and [redacted]")
}

func TestScrubJSONQuotedForms(t *testing.T) {
	for name, v := range map[string]string{
		"html and quote": `x&y<z>"q'`,
		"control char":   "a\x01b",
		"nbsp":           "a b",
		"zero width":     "a\u200bb",
		"invalid utf8":   "a\xff\xfeb",
		"emoji":          "a🔑b",
	} {
		t.Run(name, func(t *testing.T) {
			ctx := NewContext(t.Context())
			Record(ctx, v)

			for _, verb := range []string{"%s", "%q", "%+q"} {
				var sb strings.Builder
				reason := fmt.Sprintf("bad "+verb, v)
				require.NoError(t, json.NewEncoder(JSONWriter(ctx, &sb)).Encode(map[string]string{"reason": reason}))

				var got map[string]string
				require.NoError(t, json.Unmarshal([]byte(sb.String()), &got))
				want := "bad " + Placeholder
				if verb != "%s" {
					want = `bad "` + Placeholder + `"`
				}
				require.Equal(t, want, got["reason"], verb)
			}
		})
	}
}

func TestRecordWithoutContext(t *testing.T) {
	ctx := t.Context()
	Record(ctx, "s3cr3t")
	require.Equal(t, []byte("s3cr3t"), ScrubJSON(ctx, []byte("s3cr3t")))
}

func TestWriter(t *testing.T) {
	var sb strings.Builder
	w := Writer(&sb, []string{"sk-live-abc", "sk-live-abc-longer", `x"y`, ""})
	msg := fmt.Sprintf("invalid PayloadType: sk-live-abc-longer, sk-live-abc and %q\n", `x"y`)
	n, err := fmt.Fprint(w, msg)
	require.NoError(t, err)
	require.Equal(t, len(msg), n)
	require.Equal(t, "invalid PayloadType: [redacted], [redacted] and \"[redacted]\"\n", sb.String())
}

func TestWriterJSONEncodedForms(t *testing.T) {
	const secret = "p&ss<x>"
	enc, err := json.Marshal(secret)
	require.NoError(t, err)
	require.Contains(t, string(enc), `\u0026`)

	for _, msg := range []string{secret, fmt.Sprintf("%q", secret), fmt.Sprintf("%+q", secret), string(enc)} {
		var sb strings.Builder
		_, err := fmt.Fprint(Writer(&sb, []string{secret}), msg)
		require.NoError(t, err)
		require.NotContains(t, sb.String(), "ss")
		require.Contains(t, sb.String(), Placeholder)
	}
}

func TestPlaceholderNotRewritten(t *testing.T) {
	t.Run("Writer single secret occurring in placeholder", func(t *testing.T) {
		var sb strings.Builder
		w := Writer(&sb, []string{"e"})
		_, err := fmt.Fprint(w, "[!] skipping profile /Users/me")
		require.NoError(t, err)
		require.Equal(t, "[!] skipping profil[redacted] /Us[redacted]rs/m[redacted]", sb.String())
	})

	t.Run("Writer multiple secrets occurring in placeholder", func(t *testing.T) {
		var sb strings.Builder
		w := Writer(&sb, []string{"secret", "dact", "e"})
		_, err := fmt.Fprint(w, "secret dact e")
		require.NoError(t, err)
		require.Equal(t, "[redacted] [redacted] [redacted]", sb.String())
	})

	t.Run("ScrubJSON secret occurring in placeholder", func(t *testing.T) {
		ctx := NewContext(t.Context())
		Record(ctx, "e", "dact", "secret")

		var sb strings.Builder
		enc := json.NewEncoder(JSONWriter(ctx, &sb))
		require.NoError(t, enc.Encode(map[string]string{
			"msg": "secret dact profile",
		}))

		var got map[string]string
		require.NoError(t, json.Unmarshal([]byte(sb.String()), &got))
		require.Equal(t, "[redacted] [redacted] profil[redacted]", got["msg"])
	})
}
