package main

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"fleetdm/gm/pkg/ghapi"
	"fleetdm/gm/pkg/util"

	"github.com/spf13/cobra"
)

// statusPipeline is the canonical board order; unknown statuses sort after
// these, before "Done".
var statusPipeline = []string{
	"📨 Inbox",
	"🦢 Drafting",
	"🥚 Ready",
	"🐣 In progress",
	"🐥 Ready for review",
	"✔️Awaiting QA",
	"🚧 Blocked",
	"✅ Ready for release",
	"Done",
}

const noStatus = "(no status)"

type milestoneHealth struct {
	Milestone string `json:"milestone"`
	Closed    int    `json:"closed"`
	Open      int    `json:"open"`
}

type priorityIssueHealth struct {
	Priority  string `json:"priority"`
	Number    int    `json:"number"`
	Title     string `json:"title"`
	Repo      string `json:"repo"`
	State     string `json:"state"`
	Status    string `json:"status"`
	Milestone string `json:"milestone,omitempty"`
}

type projectHealth struct {
	Alias          string                `json:"alias"`
	ProjectID      int                   `json:"projectId"`
	Title          string                `json:"title"`
	Total          int                   `json:"total"`
	Open           int                   `json:"open"`
	Closed         int                   `json:"closed"`
	Drafts         int                   `json:"drafts"`
	StatusCounts   map[string]int        `json:"statusCounts"`
	Milestones     []milestoneHealth     `json:"milestones"`
	PriorityIssues []priorityIssueHealth `json:"priorityIssues"`
}

var reportsProjectHealthCmd = &cobra.Command{
	Use:   "project-health <alias[,alias...]>",
	Short: "Report board status, milestone throughput, and priority issues for one or more projects",
	Long: `Report the health of one or more GitHub projects:
  1. Item counts per board status column.
  2. Throughput per milestone: items closed (shipped) vs still open.
  3. Every P0-P3 issue on the board with its current status.

Projects are given as a comma-separated list of gm project aliases (or numeric
project IDs); see 'gm project' for the alias list.

Usage:
  gm reports project-health apple-at-work,auto-patching,byod
  gm reports project-health aaw,ap --format json`,
	Args: cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		format, _ := cmd.Flags().GetString("format")

		var identifiers []string
		for _, arg := range args {
			for _, id := range strings.Split(arg, ",") {
				if id = strings.TrimSpace(id); id != "" {
					identifiers = append(identifiers, id)
				}
			}
		}
		if len(identifiers) == 0 {
			return fmt.Errorf("no project aliases given")
		}

		var reports []projectHealth
		for _, id := range identifiers {
			projectID, err := ghapi.ResolveProjectID(id)
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "Fetching project %s (%d)...\n", id, projectID)
			items, title, err := ghapi.GetProjectHealthItems(projectID)
			if err != nil {
				return err
			}
			reports = append(reports, buildProjectHealth(id, projectID, title, items))
		}

		if strings.EqualFold(strings.TrimSpace(format), "json") {
			b, err := json.MarshalIndent(reports, "", "  ")
			if err != nil {
				return fmt.Errorf("failed to marshal JSON: %v", err)
			}
			fmt.Println(string(b))
			return nil
		}

		for _, r := range reports {
			printProjectHealth(r)
		}
		return nil
	},
}

func buildProjectHealth(alias string, projectID int, title string, items []ghapi.HealthItem) projectHealth {
	r := projectHealth{
		Alias:        alias,
		ProjectID:    projectID,
		Title:        title,
		Total:        len(items),
		StatusCounts: map[string]int{},
	}
	milestones := map[string]*milestoneHealth{}
	for _, it := range items {
		status := it.Status
		if status == "" {
			status = noStatus
		}
		r.StatusCounts[status]++

		switch {
		case it.IsDraft():
			r.Drafts++
		case it.State == "OPEN":
			r.Open++
		default:
			r.Closed++
		}

		if it.Milestone != "" {
			m := milestones[it.Milestone]
			if m == nil {
				m = &milestoneHealth{Milestone: it.Milestone}
				milestones[it.Milestone] = m
			}
			if it.State == "OPEN" {
				m.Open++
			} else if !it.IsDraft() {
				m.Closed++
			}
		}

		if p := it.Priority(); p != "" {
			r.PriorityIssues = append(r.PriorityIssues, priorityIssueHealth{
				Priority:  p,
				Number:    it.Number,
				Title:     it.Title,
				Repo:      it.Repo,
				State:     it.State,
				Status:    status,
				Milestone: it.Milestone,
			})
		}
	}
	for _, m := range milestones {
		r.Milestones = append(r.Milestones, *m)
	}
	sort.Slice(r.Milestones, func(a, b int) bool {
		return naturalLess(r.Milestones[a].Milestone, r.Milestones[b].Milestone)
	})
	sort.Slice(r.PriorityIssues, func(a, b int) bool {
		pa, pb := r.PriorityIssues[a], r.PriorityIssues[b]
		if pa.Priority != pb.Priority {
			return pa.Priority < pb.Priority
		}
		if (pa.State == "OPEN") != (pb.State == "OPEN") {
			return pa.State == "OPEN"
		}
		return pa.Number < pb.Number
	})
	return r
}

// naturalLess compares strings so numeric runs sort by value (4.9 < 4.10).
func naturalLess(a, b string) bool {
	for a != "" && b != "" {
		na, ra := leadingInt(a)
		nb, rb := leadingInt(b)
		if na >= 0 && nb >= 0 {
			if na != nb {
				return na < nb
			}
			a, b = ra, rb
			continue
		}
		if a[0] != b[0] {
			return a[0] < b[0]
		}
		a, b = a[1:], b[1:]
	}
	return a < b
}

// leadingInt returns the integer at the start of s (or -1) and the remainder.
func leadingInt(s string) (int, string) {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == 0 {
		return -1, s
	}
	n := 0
	for _, c := range s[:i] {
		n = n*10 + int(c-'0')
	}
	return n, s[i:]
}

// orderedStatuses returns the statuses present in counts, pipeline first, then
// any unknown statuses alphabetically, with "Done" always last.
func orderedStatuses(counts map[string]int) []string {
	const done = "Done"
	seen := map[string]bool{done: true}
	var out []string
	for _, s := range statusPipeline {
		if s != done && counts[s] > 0 {
			out = append(out, s)
			seen[s] = true
		}
	}
	var extra []string
	for s := range counts {
		if !seen[s] {
			extra = append(extra, s)
		}
	}
	sort.Strings(extra)
	out = append(out, extra...)
	if counts[done] > 0 {
		out = append(out, done)
	}
	return out
}

func printProjectHealth(r projectHealth) {
	bar := strings.Repeat("=", 60)
	fmt.Println(bar)
	fmt.Printf("%s — project %d (%s)\n", r.Title, r.ProjectID, r.Alias)
	fmt.Println(bar)
	fmt.Printf("\n%d items: %d open, %d closed", r.Total, r.Open, r.Closed)
	if r.Drafts > 0 {
		fmt.Printf(", %d draft", r.Drafts)
	}
	fmt.Println()

	// 1. Status counts.
	fmt.Println("\nStatus:")
	maxCount := 0
	for _, c := range r.StatusCounts {
		if c > maxCount {
			maxCount = c
		}
	}
	for _, s := range orderedStatuses(r.StatusCounts) {
		c := r.StatusCounts[s]
		fmt.Printf("  %-24s %5d  %s\n", util.StripEmojis(s), c, scaledBar(c, maxCount, 40))
	}

	// 2. Throughput per milestone.
	fmt.Println("\nThroughput per milestone (closed = shipped, open = remaining):")
	if len(r.Milestones) == 0 {
		fmt.Println("  No items with a milestone.")
	} else {
		fmt.Printf("  %-28s %7s %7s\n", "Milestone", "Closed", "Open")
		for _, m := range r.Milestones {
			fmt.Printf("  %-28s %7d %7d\n", m.Milestone, m.Closed, m.Open)
		}
	}

	// 3. Priority issues.
	fmt.Println("\nPriority issues (P0-P3):")
	if len(r.PriorityIssues) == 0 {
		fmt.Println("  None on this board.")
	}
	openByPriority := map[string]int{}
	closedByPriority := map[string]int{}
	for _, p := range r.PriorityIssues {
		if p.State == "OPEN" {
			openByPriority[p.Priority]++
		} else {
			closedByPriority[p.Priority]++
		}
	}
	lastPriority := ""
	for _, p := range r.PriorityIssues {
		if p.Priority != lastPriority {
			fmt.Printf("  %s — %d open, %d closed:\n", p.Priority, openByPriority[p.Priority], closedByPriority[p.Priority])
			lastPriority = p.Priority
		}
		state := ""
		if p.State != "OPEN" {
			state = " [closed]"
		}
		fmt.Printf("    %-22s %-20s %s%s\n",
			fmt.Sprintf("%s#%d", strings.TrimPrefix(p.Repo, "fleetdm/"), p.Number),
			util.TruncateTitle(util.StripEmojis(p.Status), 20),
			util.TruncateTitle(p.Title, 70),
			state)
	}
	fmt.Println()
}

func init() {
	reportsCmd.AddCommand(reportsProjectHealthCmd)
	reportsProjectHealthCmd.Flags().StringP("format", "f", "", "Output format: json, or default (human-readable)")
}
