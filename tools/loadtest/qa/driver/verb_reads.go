package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// apiRead reads list endpoints the way an integration polls the API. Each run reads the next of its paths. With a
// per_page it reads one page and moves that path on a page, back to the first after a short page, so the poll walks
// the whole list over many runs. With per_page 0 it leaves per_page out and gets the whole list in one response, as an
// export integration does (fleetdm/fleet#62039). Rows are counted as the body streams in, never kept.
type apiRead struct {
	paths     []*readPath
	perPage   int
	skipWhile string
	skipFor   time.Duration
	next      int // runs of one spec never overlap, so the cursors need no lock
}

type readPath struct {
	path string
	rows string // the response field holding the rows
	page int
}

func newAPIRead(p *params) (verb, error) {
	raw, ok := p.get("paths")
	if !ok {
		return nil, errors.New("with.paths: map each list path to its rows field")
	}
	m, ok := raw.(map[string]any)
	if !ok || len(m) == 0 {
		return nil, errors.New("with.paths: want a map of path: rows field")
	}
	v := &apiRead{}
	for _, path := range slices.Sorted(maps.Keys(m)) {
		field, ok := m[path].(string)
		if !ok || field == "" || !strings.HasPrefix(path, "/api/") {
			return nil, fmt.Errorf("with.paths: want /api/...: field, got %s: %v", path, m[path])
		}
		v.paths = append(v.paths, &readPath{path: path, rows: field})
	}
	var err error
	if v.perPage, err = p.integer("per_page", 100); err != nil {
		return nil, err
	}
	if v.perPage < 0 {
		return nil, fmt.Errorf("with.per_page %d", v.perPage)
	}
	// A marker file to wait out, such as the GitOps apply's busy file. One older than skip_for is a leftover.
	skip, err := p.str("skip_while", "")
	if err != nil {
		return nil, err
	}
	v.skipWhile = os.ExpandEnv(skip)
	if v.skipFor, err = p.duration("skip_for", 45*time.Minute); err != nil {
		return nil, err
	}
	return v, nil
}

func (v *apiRead) setup(context.Context, *env) error { return nil }

func (v *apiRead) run(ctx context.Context, e *env) result {
	if v.skipWhile != "" {
		if st, err := os.Stat(v.skipWhile); err == nil && time.Since(st.ModTime()) < v.skipFor {
			return result{skip: filepath.Base(v.skipWhile) + " is there (skip_while)"}
		}
	}
	p := v.paths[v.next%len(v.paths)]
	v.next++
	q := url.Values{}
	if v.perPage > 0 {
		q.Set("per_page", strconv.Itoa(v.perPage))
		q.Set("page", strconv.Itoa(p.page))
	}
	status, rows, size, err := e.api.countRows(ctx, p.path, q, p.rows)
	detail := map[string]any{"path": p.path, "rows": rows, "bytes": size}
	if v.perPage > 0 {
		detail["page"] = p.page
		switch {
		case err != nil:
		case rows < v.perPage:
			p.page = 0
		default:
			p.page++
		}
	}
	return result{status: status, err: err, detail: detail}
}
