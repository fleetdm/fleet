package eval

import (
	"context"
	"fmt"
	"io"
	"maps"
	"slices"
	"sync"

	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/llm"
)

// UsageCounter is a client that tallies the tokens each model used, so a run shows whether repeat requests were read
// from the provider's prompt cache.
type UsageCounter struct {
	llm.Client
	mu      sync.Mutex
	byModel map[string]*ModelUsage
}

// ModelUsage is the tokens one model used, as the provider reported them.  OpenAI counts cache reads in InputTokens
// and Anthropic doesn't.
type ModelUsage struct {
	// Requests is the requests that were answered, and so have usage.
	Requests int
	// Failed is the requests that weren't, such as rate-limited ones, which the providers report no usage for.
	Failed int
	llm.Usage
}

// CountUsage wraps a client to tally its token usage by model.
func CountUsage(client llm.Client) *UsageCounter {
	return &UsageCounter{Client: client, byModel: map[string]*ModelUsage{}}
}

func (c *UsageCounter) Prompt(ctx context.Context, req llm.Request) (*llm.Response, error) {
	resp, err := c.Client.Prompt(ctx, req)
	c.mu.Lock()
	defer c.mu.Unlock()
	usage, ok := c.byModel[req.Model]
	if !ok {
		usage = &ModelUsage{}
		c.byModel[req.Model] = usage
	}
	if resp == nil {
		usage.Failed++
		return resp, err
	}
	usage.Requests++
	usage.InputTokens += resp.Usage.InputTokens
	usage.OutputTokens += resp.Usage.OutputTokens
	usage.CacheReadTokens += resp.Usage.CacheReadTokens
	usage.CacheWriteTokens += resp.Usage.CacheWriteTokens
	return resp, err
}

// ByModel is a copy of the tally so far.
func (c *UsageCounter) ByModel() map[string]ModelUsage {
	c.mu.Lock()
	defer c.mu.Unlock()
	usage := make(map[string]ModelUsage, len(c.byModel))
	for model, u := range c.byModel {
		usage[model] = *u
	}
	return usage
}

func (c *UsageCounter) write(w io.Writer) {
	usage := c.ByModel()
	if len(usage) == 0 {
		return
	}
	fmt.Fprintln(w, "\n  Tokens by model:")
	for _, model := range slices.Sorted(maps.Keys(usage)) {
		u := usage[model]
		fmt.Fprintf(w, "    %s: requests %d, input %d (cache read %d, cache write %d), output %d",
			model, u.Requests, u.InputTokens, u.CacheReadTokens, u.CacheWriteTokens, u.OutputTokens)
		if u.Failed > 0 {
			fmt.Fprintf(w, "; %d failed", u.Failed)
		}
		fmt.Fprintln(w)
	}
}
