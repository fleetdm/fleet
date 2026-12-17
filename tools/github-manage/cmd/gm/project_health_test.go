package main

import (
	"reflect"
	"testing"

	"fleetdm/gm/pkg/ghapi"
)

func TestNaturalLess(t *testing.T) {
	tests := []struct {
		a, b string
		want bool
	}{
		{"4.9", "4.10", true},
		{"4.10", "4.9", false},
		{"4.92.0", "4.92.1", true},
		{"4.92.2", "4.93.0", true},
		{"4.93.0", "fleetd-v1.61.0", true},
		{"abc", "abd", true},
		{"4.92", "4.92", false},
	}
	for _, tt := range tests {
		if got := naturalLess(tt.a, tt.b); got != tt.want {
			t.Errorf("naturalLess(%q, %q) = %v, want %v", tt.a, tt.b, got, tt.want)
		}
	}
}

func TestOrderedStatuses(t *testing.T) {
	counts := map[string]int{
		"Done":        5,
		"📨 Inbox":     2,
		"🥚 Ready":     1,
		"Weird state": 3,
	}
	want := []string{"📨 Inbox", "🥚 Ready", "Weird state", "Done"}
	if got := orderedStatuses(counts); !reflect.DeepEqual(got, want) {
		t.Errorf("orderedStatuses() = %v, want %v", got, want)
	}
}

func TestBuildProjectHealth(t *testing.T) {
	items := []ghapi.HealthItem{
		{Type: "Issue", Number: 1, State: "OPEN", Status: "📨 Inbox", Milestone: "4.93.0", Labels: []string{"P1"}},
		{Type: "Issue", Number: 2, State: "CLOSED", Status: "Done", Milestone: "4.92.0"},
		{Type: "PullRequest", Number: 3, State: "MERGED", Status: "Done", Milestone: "4.92.0"},
		{Type: "DraftIssue", Status: ""},
		{Type: "Issue", Number: 4, State: "OPEN", Status: "🐣 In progress", Labels: []string{"p2", "bug"}},
	}
	r := buildProjectHealth("byod", 112, "🤖 #g-byod", items)

	if r.Total != 5 || r.Open != 2 || r.Closed != 2 || r.Drafts != 1 {
		t.Errorf("totals = %d/%d/%d/%d, want 5/2/2/1", r.Total, r.Open, r.Closed, r.Drafts)
	}
	if r.StatusCounts["Done"] != 2 || r.StatusCounts["(no status)"] != 1 {
		t.Errorf("unexpected status counts: %v", r.StatusCounts)
	}
	wantMilestones := []milestoneHealth{
		{Milestone: "4.92.0", Closed: 2},
		{Milestone: "4.93.0", Open: 1},
	}
	if !reflect.DeepEqual(r.Milestones, wantMilestones) {
		t.Errorf("milestones = %v, want %v", r.Milestones, wantMilestones)
	}
	if len(r.PriorityIssues) != 2 ||
		r.PriorityIssues[0].Priority != "P1" || r.PriorityIssues[1].Priority != "P2" {
		t.Errorf("unexpected priority issues: %v", r.PriorityIssues)
	}
}
