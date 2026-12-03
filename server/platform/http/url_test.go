package http

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMaskURL(t *testing.T) {
	cases := []struct {
		name     string
		in       string
		expected string
	}{
		{"empty", "", ""},
		{"path and query", "https://hooks.example.com/services/T000/B000/abc?token=xyz", "https://hooks.example.com"},
		{"userinfo and port", "http://user:pass@hooks.example.com:8080/path", "http://hooks.example.com:8080"},
		{"host only", "https://hooks.example.com", "https://hooks.example.com"},
		{"no scheme", "hooks.example.com/path", ""},
		{"unparsable", "https://hooks.example.com/%zz", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			require.Equal(t, c.expected, MaskURL(c.in))
		})
	}
}
