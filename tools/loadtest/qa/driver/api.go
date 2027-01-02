package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fleetdm/fleet/v4/pkg/fleethttp"
)

// api is a small REST client with a context and a timeout on every call, and the status code in every result.
// (server/service.Client has neither; the driver uses it only for the live query websocket.)
type api struct {
	base   string
	token  string
	client *http.Client
}

func newAPI(base, token string, insecure bool, timeout time.Duration) *api {
	return &api{
		base:  strings.TrimRight(base, "/"),
		token: token,
		client: fleethttp.NewClient(
			fleethttp.WithTimeout(timeout),
			fleethttp.WithTLSClientConfig(&tls.Config{InsecureSkipVerify: insecure}), //nolint:gosec // opt-in flag for load-test instances with self-signed certs
		),
	}
}

// do calls Fleet as the driver's admin.
func (a *api) do(ctx context.Context, method, path string, query url.Values, body, out any) (int, error) {
	return a.doAs(ctx, a.token, method, path, query, body, out)
}

// doAs calls Fleet with another token, or none ("") for unauthenticated endpoints.
func (a *api) doAs(ctx context.Context, token, method, path string, query url.Values, body, out any) (int, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, fmt.Errorf("%s %s: encode body: %w", method, path, err)
		}
		rd = bytes.NewReader(b)
	}
	resp, err := a.send(ctx, token, method, path, query, rd)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return resp.StatusCode, statusError(method, path, resp)
	}
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			return resp.StatusCode, fmt.Errorf("%s %s: decode: %w", method, path, err)
		}
	}
	return resp.StatusCode, nil
}

// send makes one request; a JSON body is set by the caller.
func (a *api) send(ctx context.Context, token, method, path string, query url.Values, body io.Reader) (*http.Response, error) {
	u := a.base + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body) //nolint:gosec // the operator chooses the Fleet URL
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", method, path, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := a.client.Do(req) //nolint:gosec // the operator chooses the Fleet URL
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", method, path, err)
	}
	return resp, nil
}

func statusError(method, path string, resp *http.Response) error {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
	return fmt.Errorf("%s %s: %d %s", method, path, resp.StatusCode, strings.TrimSpace(string(b)))
}

// countRows GETs a list and counts the rows in the response's top-level array field as they stream in, without
// keeping them: a whole list in one response can be tens of MB. size is the body's length as read.
func (a *api) countRows(ctx context.Context, path string, query url.Values, field string) (status, rows int, size int64, err error) {
	resp, err := a.send(ctx, a.token, http.MethodGet, path, query, nil)
	if err != nil {
		return 0, 0, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return resp.StatusCode, 0, 0, statusError(http.MethodGet, path, resp)
	}
	body := &countingReader{r: resp.Body}
	rows, err = countArray(json.NewDecoder(body), field)
	if err == nil {
		_, err = io.Copy(io.Discard, body)
	}
	if err != nil {
		return resp.StatusCode, rows, body.n, fmt.Errorf("GET %s: %w", path, err)
	}
	return resp.StatusCode, rows, body.n, nil
}

type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// countArray reads a JSON object and counts the elements of its field, one element at a time. A null field counts
// as no rows; a missing one is an error.
func countArray(dec *json.Decoder, field string) (int, error) {
	if t, err := dec.Token(); err != nil {
		return 0, err
	} else if t != json.Delim('{') {
		return 0, fmt.Errorf("want a JSON object, got %v", t)
	}
	rows, found := 0, false
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return rows, err
		}
		if key, _ := t.(string); key != field {
			var skip json.RawMessage
			if err := dec.Decode(&skip); err != nil {
				return rows, err
			}
			continue
		}
		found = true
		t, err = dec.Token()
		switch {
		case err != nil:
			return rows, err
		case t == nil:
			continue
		case t != json.Delim('['):
			return rows, fmt.Errorf("%s: want an array, got %v", field, t)
		}
		for dec.More() {
			var row json.RawMessage
			if err := dec.Decode(&row); err != nil {
				return rows, err
			}
			rows++
		}
		if _, err := dec.Token(); err != nil {
			return rows, err
		}
	}
	if !found {
		return 0, fmt.Errorf("no %q in the response", field)
	}
	return rows, nil
}

type hostInfo struct {
	ID       uint   `json:"id"`
	UUID     string `json:"uuid"`
	Hostname string `json:"hostname"`
	Platform string `json:"platform"`
	FleetID  *uint  `json:"fleet_id"`
	Status   string `json:"status"`
}

// hostCache keeps the instance's host list. Listing 10k hosts takes ~20 pages and up to a minute on a loaded
// instance, so it's filled before the workload starts and refreshed in the background, never inside an action. A
// failed refresh keeps the old list.
type hostCache struct {
	api    *api
	every  time.Duration
	logger *slog.Logger

	mu    sync.RWMutex
	hosts []hostInfo
}

// start fills the list and keeps refreshing it until ctx ends.
func (c *hostCache) start(ctx context.Context) error {
	if err := c.refresh(ctx); err != nil {
		return fmt.Errorf("host list: %w", err)
	}
	go func() {
		t := time.NewTicker(c.every)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if err := c.refresh(ctx); err != nil && ctx.Err() == nil {
					c.logger.WarnContext(ctx, "host list refresh failed, keeping the old list", "err", err)
				}
			}
		}
	}()
	return nil
}

func (c *hostCache) refresh(ctx context.Context) error {
	start := time.Now()
	var all []hostInfo
	for page := 0; ; page++ {
		var resp struct {
			Hosts []hostInfo `json:"hosts"`
		}
		q := url.Values{
			"page": {strconv.Itoa(page)}, "per_page": {"500"}, "order_key": {"id"},
			"disable_issues": {"true"},
		}
		if _, err := c.api.do(ctx, http.MethodGet, "/api/latest/fleet/hosts", q, nil, &resp); err != nil {
			return err
		}
		for _, h := range resp.Hosts {
			if !strings.HasPrefix(h.Hostname, probePrefix) { // the driver's own: they run nothing an admin sends
				all = append(all, h)
			}
		}
		if len(resp.Hosts) < 500 {
			break
		}
	}
	c.mu.Lock()
	c.hosts = all
	c.mu.Unlock()
	c.logger.InfoContext(ctx, "host list refreshed", "hosts", len(all), "took", time.Since(start).Round(time.Second))
	return nil
}

// moved records a transfer until the next refresh.
func (c *hostCache) moved(ids []uint, fleetID uint) {
	set := make(map[uint]struct{}, len(ids))
	for _, id := range ids {
		set[id] = struct{}{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	hosts := slices.Clone(c.hosts) // pick may still hold the old slice
	for i := range hosts {
		if _, ok := set[hosts[i].ID]; ok {
			hosts[i].FleetID = new(fleetID)
		}
	}
	c.hosts = hosts
}

// uuids returns the known hosts' UUIDs.
func (c *hostCache) uuids() map[string]struct{} {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make(map[string]struct{}, len(c.hosts))
	for _, h := range c.hosts {
		if h.UUID != "" {
			out[h.UUID] = struct{}{}
		}
	}
	return out
}

// pick returns up to n distinct random hosts, only online ones when online is set.
func (c *hostCache) pick(n int, online bool) []hostInfo {
	c.mu.RLock()
	all := c.hosts
	c.mu.RUnlock()
	pool := all
	if online {
		pool = make([]hostInfo, 0, len(all))
		for _, h := range all {
			if h.Status == "online" {
				pool = append(pool, h)
			}
		}
	}
	if n > len(pool) {
		n = len(pool)
	}
	out := make([]hostInfo, 0, n)
	for _, i := range randPerm(len(pool))[:n] {
		out = append(out, pool[i])
	}
	return out
}
