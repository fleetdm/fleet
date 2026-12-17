package ghapi

import "testing"

func TestHealthItemPriority(t *testing.T) {
	tests := []struct {
		name   string
		labels []string
		want   string
	}{
		{"no labels", nil, ""},
		{"no priority label", []string{"bug", "#g-byod"}, ""},
		{"uppercase", []string{"bug", "P1"}, "P1"},
		{"lowercase normalized", []string{"p2"}, "P2"},
		{"highest priority wins", []string{"p3", "P1", "p2"}, "P1"},
		{"p-prefixed non-priority ignored", []string{"P9", "priority", "p2x"}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := HealthItem{Labels: tt.labels}
			if got := h.Priority(); got != tt.want {
				t.Errorf("Priority() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestHealthItemIsDraft(t *testing.T) {
	tests := []struct {
		typ  string
		want bool
	}{
		{"Issue", false},
		{"PullRequest", false},
		{"DraftIssue", true},
		{"", true}, // redacted content counts as draft/other
	}
	for _, tt := range tests {
		h := HealthItem{Type: tt.typ}
		if got := h.IsDraft(); got != tt.want {
			t.Errorf("IsDraft() with type %q = %v, want %v", tt.typ, got, tt.want)
		}
	}
}
