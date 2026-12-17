package ghapi

import (
	"encoding/json"
	"fmt"
	"strings"

	"fleetdm/gm/pkg/util"
)

// HealthItem is one project item with the fields the project-health report
// needs. gh's `project item-list` output omits issue state (open/closed), so
// these are fetched via GraphQL instead.
type HealthItem struct {
	Type      string   `json:"type"` // Issue, PullRequest, DraftIssue; "" if redacted
	Number    int      `json:"number"`
	Title     string   `json:"title"`
	Repo      string   `json:"repo"`
	State     string   `json:"state"` // OPEN, CLOSED, MERGED; "" for draft items
	Status    string   `json:"status"`
	Milestone string   `json:"milestone"`
	Labels    []string `json:"labels"`
}

// IsDraft reports whether the item is a draft card, or content the viewer
// can't see (redacted items have no type and are lumped in with drafts).
func (h HealthItem) IsDraft() bool { return h.Type != "Issue" && h.Type != "PullRequest" }

// Priority returns the item's priority label (P0..P3, upper-cased), or "".
// Labels are fetched with `labels(first: 20)`, so a priority label past an
// item's 20th label would be missed.
func (h HealthItem) Priority() string {
	best := ""
	for _, l := range h.Labels {
		u := strings.ToUpper(strings.TrimSpace(l))
		if len(u) == 2 && u[0] == 'P' && u[1] >= '0' && u[1] <= '3' {
			if best == "" || u < best {
				best = u
			}
		}
	}
	return best
}

const healthItemsQuery = `query {
  organization(login: "fleetdm") {
    projectV2(number: %d) {
      title
      items(first: 100%s) {
        pageInfo { hasNextPage endCursor }
        nodes {
          fieldValueByName(name: "Status") {
            ... on ProjectV2ItemFieldSingleSelectValue { name }
          }
          content {
            __typename
            ... on Issue {
              number title state
              milestone { title }
              labels(first: 20) { nodes { name } }
              repository { nameWithOwner }
            }
            ... on PullRequest {
              number title state
              milestone { title }
              labels(first: 20) { nodes { name } }
              repository { nameWithOwner }
            }
            ... on DraftIssue { title }
          }
        }
      }
    }
  }
}`

type healthItemsResponse struct {
	Data struct {
		Organization struct {
			ProjectV2 *struct {
				Title string `json:"title"`
				Items struct {
					PageInfo struct {
						HasNextPage bool   `json:"hasNextPage"`
						EndCursor   string `json:"endCursor"`
					} `json:"pageInfo"`
					Nodes []struct {
						FieldValueByName *struct {
							Name string `json:"name"`
						} `json:"fieldValueByName"`
						Content struct {
							Typename  string `json:"__typename"`
							Number    int    `json:"number"`
							Title     string `json:"title"`
							State     string `json:"state"`
							Milestone *struct {
								Title string `json:"title"`
							} `json:"milestone"`
							Labels struct {
								Nodes []struct {
									Name string `json:"name"`
								} `json:"nodes"`
							} `json:"labels"`
							Repository struct {
								NameWithOwner string `json:"nameWithOwner"`
							} `json:"repository"`
						} `json:"content"`
					} `json:"nodes"`
				} `json:"items"`
			} `json:"projectV2"`
		} `json:"organization"`
	} `json:"data"`
}

// GetProjectHealthItems fetches every item of an org project with status,
// issue state, milestone, and labels. Returns the items and the project title.
func GetProjectHealthItems(projectID int) ([]HealthItem, string, error) {
	var items []HealthItem
	title := ""
	after := ""
	for {
		query := fmt.Sprintf(healthItemsQuery, projectID, after)
		output, err := RunGHWithRetry(3, "api", "graphql", "-f", "query="+query)
		if err != nil {
			return nil, "", fmt.Errorf("failed to query project %d items: %v: %s", projectID, err, util.TruncateTitle(string(output), 500))
		}
		var resp healthItemsResponse
		if err := json.Unmarshal(output, &resp); err != nil {
			return nil, "", fmt.Errorf("failed to parse project %d items response: %v: %s", projectID, err, util.TruncateTitle(string(output), 500))
		}
		proj := resp.Data.Organization.ProjectV2
		if proj == nil {
			return nil, "", fmt.Errorf("project %d not found in org fleetdm", projectID)
		}
		title = proj.Title
		for _, n := range proj.Items.Nodes {
			item := HealthItem{
				Type:   n.Content.Typename,
				Number: n.Content.Number,
				Title:  n.Content.Title,
				Repo:   n.Content.Repository.NameWithOwner,
				State:  n.Content.State,
			}
			if n.FieldValueByName != nil {
				item.Status = n.FieldValueByName.Name
			}
			if n.Content.Milestone != nil {
				item.Milestone = n.Content.Milestone.Title
			}
			for _, l := range n.Content.Labels.Nodes {
				item.Labels = append(item.Labels, l.Name)
			}
			items = append(items, item)
		}
		if !proj.Items.PageInfo.HasNextPage {
			break
		}
		after = fmt.Sprintf(`, after: "%s"`, proj.Items.PageInfo.EndCursor)
	}
	return items, title, nil
}
