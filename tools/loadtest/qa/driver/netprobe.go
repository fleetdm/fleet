package main

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/fleetdm/fleet/v4/pkg/fleethttp"
)

// netProbe tells "Fleet didn't answer" from "this machine has no network" (a laptop asleep, waking up or off the
// network): a request that got no response at all counts against Fleet only while another endpoint answers. Without
// it, a laptop's lost network trips the workload as if Fleet were down.
type netProbe struct {
	url    string
	client *http.Client

	mu     sync.Mutex
	at     time.Time
	online bool
}

const netProbeEvery = 30 * time.Second

func newNetProbe(url string) *netProbe {
	if url == "" {
		return nil
	}
	return &netProbe{url: url, client: fleethttp.NewClient(fleethttp.WithTimeout(10 * time.Second))}
}

// offline reports whether the probe endpoint is unreachable, asking it at most every netProbeEvery. A nil probe is
// never offline.
func (p *netProbe) offline(ctx context.Context) bool {
	if p == nil {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if time.Since(p.at) < netProbeEvery {
		return !p.online
	}
	p.online = false
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, p.url, nil)
	if err == nil {
		resp, derr := p.client.Do(req) //nolint:gosec // the operator's probe URL
		if derr == nil {
			resp.Body.Close()
			p.online = true // any HTTP answer will do
		}
	}
	p.at = time.Now()
	return !p.online
}

// wallSince is the wall-clock time since t. A machine that slept doesn't advance Go's monotonic clock on every OS,
// and the point here is to notice that it slept.
func wallSince(t time.Time) time.Duration {
	return time.Now().Round(0).Sub(t.Round(0))
}
