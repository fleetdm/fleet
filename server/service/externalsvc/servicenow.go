package externalsvc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/fleetdm/fleet/v4/pkg/fleethttp"
)

// ServiceNowDiscoverySource must exist in the instance's discovery_source
// choices on cmdb_ci, otherwise the Identification and Reconciliation Engine
// (IRE) rejects every record.
const ServiceNowDiscoverySource = "Fleet"

const (
	serviceNowPageSize       = 1000
	serviceNowMaxAttempts    = 4
	serviceNowMaxRetryWait   = 30 * time.Second
	serviceNowRequestTimeout = 90 * time.Second
)

type ServiceNow struct {
	baseURL string
	apiKey  string
	client  *http.Client
	// retryWait is overridden in tests to avoid sleeping.
	retryWait func(attempt int, retryAfter string) time.Duration
}

// ServiceNowError is every failure that comes from talking to the instance,
// so callers can tell them apart from Fleet's own errors. StatusCode is 0
// when no usable response arrived.
type ServiceNowError struct {
	StatusCode int
	Message    string
	Detail     string
	Err        error
}

func (e *ServiceNowError) Error() string {
	if e.StatusCode == 0 {
		return e.Err.Error()
	}
	msg := strings.TrimPrefix(e.Message+": "+e.Detail, ": ")
	msg = strings.TrimSuffix(msg, ": ")
	if msg == "" {
		msg = http.StatusText(e.StatusCode)
	}
	return fmt.Sprintf("ServiceNow responded with status %d: %s", e.StatusCode, msg)
}

func (e *ServiceNowError) Unwrap() error { return e.Err }

func serviceNowStatus(err error) int {
	if snErr, ok := errors.AsType[*ServiceNowError](err); ok {
		return snErr.StatusCode
	}
	return 0
}

func NewServiceNowClient(rawURL, apiKey string) (*ServiceNow, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, fmt.Errorf("parse ServiceNow URL: %w", err)
	}
	if (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, errors.New("ServiceNow URL must be a full URL, like https://example.service-now.com")
	}
	// A pasted key often ends with a newline, which isn't valid in a header.
	apiKey = strings.TrimSpace(apiKey)
	if apiKey == "" {
		return nil, errors.New("ServiceNow API key is required")
	}
	return &ServiceNow{
		baseURL:   u.Scheme + "://" + u.Host,
		apiKey:    apiKey,
		client:    fleethttp.NewClient(fleethttp.WithTimeout(serviceNowRequestTimeout)),
		retryWait: serviceNowRetryWait,
	}, nil
}

func serviceNowRetryWait(attempt int, retryAfter string) time.Duration {
	if secs, err := strconv.Atoi(strings.TrimSpace(retryAfter)); err == nil && secs > 0 {
		return time.Duration(min(secs, int(serviceNowMaxRetryWait/time.Second))) * time.Second
	}
	return min(time.Duration(1<<attempt)*time.Second, serviceNowMaxRetryWait)
}

func (s *ServiceNow) do(ctx context.Context, method, path string, query url.Values, body, out any) (http.Header, error) {
	var payload []byte
	if body != nil {
		var err error
		if payload, err = json.Marshal(body); err != nil {
			return nil, fmt.Errorf("marshal ServiceNow request: %w", err)
		}
	}
	endpoint := s.baseURL + path
	if len(query) > 0 {
		endpoint += "?" + query.Encode()
	}

	var lastErr error
	for attempt := range serviceNowMaxAttempts {
		header, retryable, err := s.doOnce(ctx, method, endpoint, payload, out)
		if err == nil {
			return header, nil
		}
		lastErr = err
		if !retryable || attempt == serviceNowMaxAttempts-1 {
			break
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(s.retryWait(attempt, header.Get("Retry-After"))):
		}
	}
	return nil, lastErr
}

// doOnce reports whether a failed request is safe to send again. Every
// request Fleet makes is: reads and deletes are idempotent, and the IRE
// matches a re-sent record instead of duplicating it.
func (s *ServiceNow) doOnce(ctx context.Context, method, endpoint string, payload []byte, out any) (header http.Header, retryable bool, err error) {
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, false, fmt.Errorf("create ServiceNow request: %w", err)
	}
	req.Header.Set("x-sn-apikey", s.apiKey)
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, ctx.Err() == nil, &ServiceNowError{Err: fmt.Errorf("couldn't reach ServiceNow: %w", err)}
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, ctx.Err() == nil, &ServiceNowError{Err: fmt.Errorf("couldn't read ServiceNow's response: %w", err)}
	}

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		snErr := &ServiceNowError{StatusCode: resp.StatusCode}
		var parsed struct {
			Error struct {
				Message string `json:"message"`
				Detail  string `json:"detail"`
			} `json:"error"`
		}
		if json.Unmarshal(raw, &parsed) == nil {
			snErr.Message, snErr.Detail = parsed.Error.Message, parsed.Error.Detail
		}
		switch resp.StatusCode {
		case http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			return resp.Header, true, snErr
		}
		return nil, false, snErr
	}

	if out != nil && len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return nil, false, &ServiceNowError{Err: fmt.Errorf("unexpected response from ServiceNow: %w", err)}
		}
	}
	return resp.Header, false, nil
}

// TestConnection checks what a sync needs before any record is written: the
// key works on both APIs and the instance accepts Fleet as a discovery source.
func (s *ServiceNow) TestConnection(ctx context.Context) error {
	rows, _, err := s.queryPage(ctx, "sys_choice",
		"name=cmdb_ci^element=discovery_source^value="+ServiceNowDiscoverySource, []string{"label"}, 1, 0)
	switch status := serviceNowStatus(err); {
	case status == http.StatusUnauthorized:
		return errors.New("ServiceNow rejected the API key. Check the key, and that the Table API has an access policy that allows API keys")
	case status == http.StatusForbidden:
		// The integration user may not be allowed to read choice lists. The
		// first sync reports a missing discovery source in that case.
	case err != nil:
		return err
	case len(rows) == 0:
		return fmt.Errorf("ServiceNow has no %q discovery source. Add it to the discovery source choices on the cmdb_ci table", ServiceNowDiscoverySource)
	}

	_, err = s.IdentifyReconcile(ctx, nil, true)
	switch status := serviceNowStatus(err); {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return errors.New("ServiceNow rejected the API key on the Identification and Reconciliation API. Check that the API has an access policy that allows API keys, and the integration user's roles")
	case err != nil:
		return err
	}
	return nil
}

// TableExists distinguishes a table the instance doesn't have (for example
// the software installation table without SAM) from one the integration user
// can't read, which is returned as an error.
func (s *ServiceNow) TableExists(ctx context.Context, table string) (bool, error) {
	_, _, err := s.queryPage(ctx, table, "", []string{"sys_id"}, 1, 0)
	if snErr, ok := errors.AsType[*ServiceNowError](err); ok && snErr.StatusCode == http.StatusBadRequest &&
		strings.Contains(strings.ToLower(snErr.Message), "invalid table") {
		return false, nil
	}
	return err == nil, err
}

// FieldExists relies on the Table API leaving out of each row any requested
// field the table doesn't have. It can't tell on an empty table.
func (s *ServiceNow) FieldExists(ctx context.Context, table, field string) (bool, error) {
	rows, _, err := s.queryPage(ctx, table, "", []string{field}, 1, 0)
	if err != nil || len(rows) == 0 {
		return false, err
	}
	_, ok := rows[0][field]
	return ok, nil
}

// queryPage also returns how many records match in all, or -1 when
// ServiceNow doesn't say.
func (s *ServiceNow) queryPage(ctx context.Context, table, query string, fields []string, limit, offset int) ([]map[string]string, int, error) {
	// A stable order is required for offset paging to return every row once.
	order := "ORDERBYsys_id"
	if query != "" {
		order = query + "^" + order
	}
	params := url.Values{
		"sysparm_query":                  {order},
		"sysparm_fields":                 {strings.Join(fields, ",")},
		"sysparm_limit":                  {strconv.Itoa(limit)},
		"sysparm_offset":                 {strconv.Itoa(offset)},
		"sysparm_exclude_reference_link": {"true"},
	}
	var out struct {
		Result []map[string]string `json:"result"`
	}
	header, err := s.do(ctx, http.MethodGet, "/api/now/table/"+url.PathEscape(table), params, nil, &out)
	if err != nil {
		return nil, 0, err
	}
	total, err := strconv.Atoi(header.Get("X-Total-Count"))
	if err != nil {
		total = -1
	}
	return out.Result, total, nil
}

// QueryPages calls fn with each page of records matching an encoded query,
// until fn returns false. ServiceNow drops a condition on a field that
// doesn't exist or that the user can't read and returns unfiltered rows, so
// fn must check the returned values instead of trusting the filter.
func (s *ServiceNow) QueryPages(ctx context.Context, table, query string, fields []string, fn func([]map[string]string) bool) error {
	for offset := 0; ; offset += serviceNowPageSize {
		page, total, err := s.queryPage(ctx, table, query, fields, serviceNowPageSize, offset)
		if err != nil {
			return err
		}
		if len(page) > 0 && !fn(page) {
			return nil
		}
		// ServiceNow removes the rows the user can't read after it applies the
		// limit, so a page can come back short before the last one. The total it
		// reports is the only reliable end.
		done := len(page) < serviceNowPageSize
		if total >= 0 {
			done = offset+serviceNowPageSize >= total
		}
		if done {
			return nil
		}
	}
}

func (s *ServiceNow) Query(ctx context.Context, table, query string, fields ...string) ([]map[string]string, error) {
	var all []map[string]string
	err := s.QueryPages(ctx, table, query, fields, func(page []map[string]string) bool {
		all = append(all, page...)
		return true
	})
	return all, err
}

func (s *ServiceNow) Delete(ctx context.Context, table, sysID string) error {
	_, err := s.do(ctx, http.MethodDelete, "/api/now/table/"+url.PathEscape(table)+"/"+url.PathEscape(sysID), nil, nil, nil)
	if serviceNowStatus(err) == http.StatusNotFound {
		return nil
	}
	return err
}

type ServiceNowIREItem struct {
	ClassName string                 `json:"className"`
	Values    map[string]string      `json:"values"`
	Source    *ServiceNowIRESource   `json:"sys_object_source_info,omitempty"`
	Lookup    []ServiceNowIRERelated `json:"lookup,omitempty"`
	Related   []ServiceNowIRERelated `json:"related,omitempty"`
}

// ServiceNowIRESource is the sender's own key for a record. The IRE matches
// on it before any identification rule.
type ServiceNowIRESource struct {
	Name      string `json:"source_name"`
	NativeKey string `json:"source_native_key"`
}

type ServiceNowIRERelated struct {
	ClassName string            `json:"className"`
	Values    map[string]string `json:"values"`
}

type ServiceNowIREError struct {
	Code    string `json:"error"`
	Message string `json:"message"`
}

type ServiceNowIREResultItem struct {
	ClassName    string               `json:"className"`
	Operation    string               `json:"operation"`
	SysID        string               `json:"sysId"`
	Errors       []ServiceNowIREError `json:"errors"`
	RelatedItems []struct {
		Operation string               `json:"operation"`
		Errors    []ServiceNowIREError `json:"errors"`
	} `json:"relatedItems"`
}

// Err returns the first error ServiceNow reported for the record or any of
// its related records. The IRE reports these inside an HTTP 200.
func (i ServiceNowIREResultItem) Err() error {
	for _, e := range i.Errors {
		return fmt.Errorf("%s: %s", e.Code, e.Message)
	}
	for _, rel := range i.RelatedItems {
		for _, e := range rel.Errors {
			return fmt.Errorf("%s: %s", e.Code, e.Message)
		}
	}
	return nil
}

// Matched reports whether the record matched an existing CI. A dry run
// returns that CI's ID and current class.
func (i ServiceNowIREResultItem) Matched() bool {
	return i.Operation != "" && i.Operation != "INSERT" && len(i.SysID) == 32
}

// IdentifyReconcile sends records through the IRE as the Fleet discovery
// source. With dryRun, ServiceNow reports what it would do without writing.
func (s *ServiceNow) IdentifyReconcile(ctx context.Context, items []ServiceNowIREItem, dryRun bool) ([]ServiceNowIREResultItem, error) {
	path := "/api/now/identifyreconcile"
	if dryRun {
		path += "/query"
	}
	if items == nil {
		items = []ServiceNowIREItem{}
	}
	body := struct {
		Items []ServiceNowIREItem `json:"items"`
	}{items}
	var out struct {
		Result struct {
			Items []ServiceNowIREResultItem `json:"items"`
		} `json:"result"`
	}
	params := url.Values{"sysparm_data_source": {ServiceNowDiscoverySource}}
	if _, err := s.do(ctx, http.MethodPost, path, params, body, &out); err != nil {
		return nil, err
	}
	if len(out.Result.Items) != len(items) {
		return nil, &ServiceNowError{Err: fmt.Errorf("ServiceNow returned %d results for %d records", len(out.Result.Items), len(items))}
	}
	return out.Result.Items, nil
}
