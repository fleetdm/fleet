// Package redact tracks secret values expanded while serving a request so they
// can be scrubbed from what is sent back to the caller. Validation runs on
// secret-expanded content, so any error that quotes that content would
// otherwise leak the secret.
package redact

import (
	"cmp"
	"context"
	"encoding/json"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
)

type key int

const secretsKey key = 0

// Placeholder replaces every recorded secret value.
const Placeholder = "[redacted]"

type secrets struct {
	mu   sync.Mutex
	vals map[string]struct{}
}

// NewContext returns a context that records expanded secret values.
func NewContext(ctx context.Context) context.Context {
	return context.WithValue(ctx, secretsKey, &secrets{vals: make(map[string]struct{})})
}

// Record adds vals to the context's secrets. It is a no-op when the context was
// not created with NewContext (e.g. cron jobs).
func Record(ctx context.Context, vals ...string) {
	s, ok := ctx.Value(secretsKey).(*secrets)
	if !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, v := range vals {
		if v != "" {
			s.vals[v] = struct{}{}
		}
	}
}

// values returns the recorded secrets.
func values(ctx context.Context) []string {
	s, ok := ctx.Value(secretsKey).(*secrets)
	if !ok {
		return nil
	}
	s.mu.Lock()
	vals := slices.Collect(maps.Keys(s.vals))
	s.mu.Unlock()
	return vals
}

// newReplacer builds a single-pass replacer for patterns (longest first,
// deduplicated) so inserted Placeholder text is never rewritten by later
// matches.
func newReplacer(patterns []string) *strings.Replacer {
	seen := make(map[string]struct{}, len(patterns))
	unique := make([]string, 0, len(patterns))
	for _, p := range patterns {
		if p == "" {
			continue
		}
		if _, ok := seen[p]; ok {
			continue
		}
		seen[p] = struct{}{}
		unique = append(unique, p)
	}
	if len(unique) == 0 {
		return nil
	}
	slices.SortFunc(unique, func(a, b string) int { return cmp.Compare(len(b), len(a)) })
	oldnew := make([]string, 0, len(unique)*2)
	for _, p := range unique {
		oldnew = append(oldnew, p, Placeholder)
	}
	return strings.NewReplacer(oldnew...)
}

// forms returns v as is and as quoted by %q and %+q, since errors format values
// all three ways.
func forms(v string) []string {
	return []string{v, unquoted(strconv.Quote(v)), unquoted(strconv.QuoteToASCII(v))}
}

// ScrubJSON replaces recorded secrets in an encoded JSON document. Each of the
// value's forms is matched raw and JSON-encoded (as written by encoding/json,
// including HTML escaping).
func ScrubJSON(ctx context.Context, doc []byte) []byte {
	vals := values(ctx)
	if len(vals) == 0 {
		return doc
	}
	var patterns []string
	for _, v := range vals {
		for _, form := range forms(v) {
			if enc, err := json.Marshal(form); err == nil {
				patterns = append(patterns, unquoted(string(enc)))
			}
			patterns = append(patterns, form)
		}
	}
	r := newReplacer(patterns)
	if r == nil {
		return doc
	}
	return []byte(r.Replace(string(doc)))
}

func unquoted(s string) string { return s[1 : len(s)-1] }

// JSONWriter wraps w so that each Write is scrubbed with ScrubJSON. It relies
// on json.Encoder writing each encoded value in a single Write.
func JSONWriter(ctx context.Context, w io.Writer) io.Writer {
	return jsonWriter{ctx: ctx, w: w}
}

type jsonWriter struct {
	ctx context.Context
	w   io.Writer
}

func (jw jsonWriter) Write(p []byte) (int, error) {
	if _, err := jw.w.Write(ScrubJSON(jw.ctx, p)); err != nil {
		return 0, err
	}
	return len(p), nil
}

// Writer wraps w so that each Write has every non-empty value in vals (in any
// of its forms) replaced with Placeholder. Like JSONWriter, it relies on each
// message being written in a single Write.
func Writer(w io.Writer, vals []string) io.Writer {
	var patterns []string
	for _, v := range vals {
		if v == "" {
			continue
		}
		patterns = append(patterns, forms(v)...)
	}
	return scrubWriter{w: w, replacer: newReplacer(patterns)}
}

type scrubWriter struct {
	w        io.Writer
	replacer *strings.Replacer
}

func (sw scrubWriter) Write(p []byte) (int, error) {
	out := p
	if sw.replacer != nil {
		out = []byte(sw.replacer.Replace(string(p)))
	}
	if _, err := sw.w.Write(out); err != nil {
		return 0, err
	}
	return len(p), nil
}
