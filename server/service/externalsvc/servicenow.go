package externalsvc

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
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
	serviceNowPageSize     = 1000
	serviceNowMaxAttempts  = 4
	serviceNowMaxRetryWait = 30 * time.Second
	// A page of 1,000 rows is about 0.5 MB, and a write result is 0.5 to 1 KB per
	// record, so callers should send at most about 500 records per write.
	serviceNowMaxResponseSize = 2 << 20
)

type ServiceNow struct {
	baseURL   string
	apiKey    string
	client    *http.Client
	retryWait func(attempt int, retryAfter string) time.Duration
}

func NewServiceNowClient(rawURL, apiKey string) (*ServiceNow, error) {
	return newServiceNowClient(rawURL, apiKey)
}

func newServiceNowClient(rawURL, apiKey string, opts ...fleethttp.ClientOpt) (*ServiceNow, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, fmt.Errorf("parse ServiceNow URL: %w", err)
	}
	if u.Scheme != "https" || u.Host == "" {
		return nil, errors.New("ServiceNow URL must be an HTTPS URL, like https://example.service-now.com")
	}
	apiKey = strings.TrimSpace(apiKey)
	if apiKey == "" {
		return nil, errors.New("ServiceNow API key is required")
	}
	return &ServiceNow{
		baseURL: u.Scheme + "://" + u.Host,
		apiKey:  apiKey,
		client: fleethttp.NewClient(append(opts,
			fleethttp.WithMaxResponseSize(serviceNowMaxResponseSize),
			// Go resends custom headers to the redirect target, which would hand the key to another host.
			fleethttp.WithFollowRedir(false),
		)...),
		retryWait: serviceNowRetryWait,
	}, nil
}

func serviceNowRetryWait(attempt int, retryAfter string) time.Duration {
	if wait := serviceNowRetryAfter(retryAfter); wait > 0 {
		return min(wait, serviceNowMaxRetryWait)
	}
	return min(time.Duration(1<<attempt)*time.Second, serviceNowMaxRetryWait)
}

// serviceNowRetryAfter is 0 when the header is missing, invalid, or not in the
// future. Past the cap the exact value doesn't matter, and a huge one would
// overflow, so it's clamped just above the cap.
func serviceNowRetryAfter(value string) time.Duration {
	value = strings.TrimSpace(value)
	overCap := serviceNowMaxRetryWait + time.Second
	secs, err := strconv.ParseInt(value, 10, 64)
	switch {
	case err == nil:
		return time.Duration(max(min(secs, int64(overCap/time.Second)), 0)) * time.Second
	case errors.Is(err, strconv.ErrRange) && !strings.HasPrefix(value, "-"):
		return overCap
	}
	// The header can also be a date, which a proxy in front of the instance may send.
	if at, err := http.ParseTime(value); err == nil {
		return max(min(time.Until(at), overCap), 0)
	}
	return 0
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

// doOnce reports whether a failed request is worth sending again.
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
		// url.Error repeats the whole request URL, which buries the cause in the message an admin sees.
		if urlErr, ok := errors.AsType[*url.Error](err); ok {
			err = urlErr.Err
		}
		return nil, serviceNowRetryable(ctx, err), &ServiceNowError{Err: fmt.Errorf("couldn't reach ServiceNow: %w", err)}
	}
	defer resp.Body.Close()

	raw, readErr := io.ReadAll(resp.Body)

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		// The body of a failed response only adds detail, so one that can't be
		// read doesn't change what the status and headers say to do.
		snErr := &ServiceNowError{StatusCode: resp.StatusCode, Err: readErr}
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
			// ServiceNow rate limits count requests per hour and Retry-After says when
			// the hour resets. A wait past the cap can't be shortened by retrying sooner.
			worthRetrying := serviceNowRetryAfter(resp.Header.Get("Retry-After")) <= serviceNowMaxRetryWait
			if readErr != nil {
				worthRetrying = worthRetrying && serviceNowRetryable(ctx, readErr)
			}
			return resp.Header, worthRetrying, snErr
		}
		return nil, false, snErr
	}
	if readErr != nil {
		return nil, serviceNowRetryable(ctx, readErr), &ServiceNowError{Err: fmt.Errorf("couldn't read ServiceNow's response: %w", readErr)}
	}

	if out != nil && len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return nil, false, &ServiceNowError{Err: fmt.Errorf("unexpected response from ServiceNow: %w", err)}
		}
	}
	return resp.Header, false, nil
}

func serviceNowRetryable(ctx context.Context, err error) bool {
	_, tooLarge := errors.AsType[*http.MaxBytesError](err)
	_, badCert := errors.AsType[*tls.CertificateVerificationError](err)
	dnsErr, _ := errors.AsType[*net.DNSError](err)
	switch {
	case tooLarge, badCert, dnsErr != nil && dnsErr.IsNotFound:
		return false
	case errors.Is(err, fleethttp.ErrMaxSizeExceeded), errors.Is(err, fleethttp.ErrPrivateNetworkBlocked):
		return false
	}
	return ctx.Err() == nil
}

// TestConnection calls the Table API and the Identification and Reconciliation
// API once each, because each needs its own access policy that allows API keys
// and a key can work on one and be rejected on the other.
func (s *ServiceNow) TestConnection(ctx context.Context) error {
	// Table API: reading the discovery source choices shows that the key is
	// accepted there and that the instance has "Fleet" as a discovery source,
	// which every record Fleet writes is tagged with.
	choices, err := s.tablePage(ctx, "sys_choice",
		"name=cmdb_ci^element=discovery_source^value="+ServiceNowDiscoverySource, []string{"label"}, 1, 0)
	switch status := serviceNowStatus(err); {
	case status == http.StatusUnauthorized:
		return errors.New("ServiceNow rejected the API key. Check the key, and that the Table API has an access policy that allows API keys")
	case status == http.StatusForbidden:
		// The integration user may not be allowed to read choice lists, and the
		// first sync reports a missing discovery source in that case. The same
		// status comes back when the user can't use the Table API at all, so
		// read a table the sync needs.
		_, err := s.tablePage(ctx, "cmdb_ci", "", []string{"sys_id"}, 1, 0)
		switch status := serviceNowStatus(err); {
		case status == http.StatusUnauthorized || status == http.StatusForbidden:
			return errors.New("ServiceNow denied access to the Table API. Check the integration user's roles, and that the Table API has an access policy that allows API keys")
		case err != nil:
			return err
		}
	case err != nil:
		return err
	case len(choices.rows) == 0:
		return fmt.Errorf("ServiceNow has no %q discovery source. Add it to the discovery source choices on the cmdb_ci table", ServiceNowDiscoverySource)
	}

	// Identification and Reconciliation API: a dry run with no records shows
	// that the key is accepted there, without writing anything.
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
	_, err := s.tablePage(ctx, table, "", []string{"sys_id"}, 1, 0)
	if snErr, ok := errors.AsType[*ServiceNowError](err); ok && snErr.StatusCode == http.StatusBadRequest &&
		strings.Contains(strings.ToLower(snErr.Message), "invalid table") {
		return false, nil
	}
	return err == nil, err
}

type serviceNowPage struct {
	rows []map[string]string
	// total is how many records match in all, or -1 when ServiceNow doesn't say.
	total int
	// next is whether ServiceNow links to a next page.
	next bool
}

func (s *ServiceNow) tablePage(ctx context.Context, table, query string, fields []string, limit, offset int) (serviceNowPage, error) {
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
	// A pointer tells a response without "result", which isn't ServiceNow's, from an empty one.
	var out struct {
		Result *[]map[string]string `json:"result"`
	}
	header, err := s.do(ctx, http.MethodGet, "/api/now/table/"+url.PathEscape(table), params, nil, &out)
	if err != nil {
		return serviceNowPage{}, err
	}
	if out.Result == nil {
		return serviceNowPage{}, &ServiceNowError{Err: errors.New("unexpected response from ServiceNow: no result")}
	}
	total, err := strconv.Atoi(header.Get("X-Total-Count"))
	if err != nil {
		total = -1
	}
	next := strings.Contains(strings.Join(header.Values("Link"), ","), `rel="next"`)
	return serviceNowPage{rows: *out.Result, total: total, next: next}, nil
}

// QueryPages calls fn with each page of records matching an encoded query,
// until fn returns false. ServiceNow drops a condition on a field that
// doesn't exist or that the user can't read and returns unfiltered rows, so
// fn must check the returned values instead of trusting the filter. Offsets
// shift when records are added or deleted mid-read, so fn must not write to
// the table.
func (s *ServiceNow) QueryPages(ctx context.Context, table, query string, fields []string, fn func([]map[string]string) bool) error {
	for offset := 0; ; offset += serviceNowPageSize {
		page, err := s.tablePage(ctx, table, query, fields, serviceNowPageSize, offset)
		if err != nil {
			return err
		}
		if len(page.rows) > 0 && !fn(page.rows) {
			return nil
		}
		// ServiceNow removes the rows the user can't read after it applies the
		// limit, so a page can come back short before the last one. The total it
		// reports is the reliable end, then its link to a next page. An empty
		// page ends the read without a total, so a stray link can't loop forever.
		done := len(page.rows) == 0 || (len(page.rows) < serviceNowPageSize && !page.next)
		if page.total >= 0 {
			done = offset+serviceNowPageSize >= page.total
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

// Delete counts a record that's already gone as deleted, so a delete whose
// response was lost can be sent again.
func (s *ServiceNow) Delete(ctx context.Context, table, sysID string) error {
	_, err := s.do(ctx, http.MethodDelete, "/api/now/table/"+url.PathEscape(table)+"/"+url.PathEscape(sysID), nil, nil, nil)
	if err == nil {
		return nil
	}
	if serviceNowStatus(err) != http.StatusNotFound {
		return err
	}

	// ServiceNow answers 404 when the record is gone and also when an access
	// rule keeps the user from deleting it. Callers delete records they've
	// read, so reading it again tells the two apart.
	page, readErr := s.tablePage(ctx, table, "sys_id="+sysID, []string{"sys_id"}, 1, 0)
	if readErr != nil {
		return readErr
	}
	stillThere := len(page.rows) > 0 && page.rows[0]["sys_id"] == sysID
	if stillThere {
		return err
	}
	return nil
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

func (e ServiceNowIREError) Error() string { return e.Code + ": " + e.Message }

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
	if len(i.Errors) > 0 {
		return i.Errors[0]
	}
	for _, rel := range i.RelatedItems {
		if len(rel.Errors) > 0 {
			return rel.Errors[0]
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
			Items *[]ServiceNowIREResultItem `json:"items"`
		} `json:"result"`
	}
	params := url.Values{"sysparm_data_source": {ServiceNowDiscoverySource}}
	if _, err := s.do(ctx, http.MethodPost, path, params, body, &out); err != nil {
		return nil, err
	}
	if out.Result.Items == nil {
		return nil, &ServiceNowError{Err: errors.New("unexpected response from ServiceNow: no result items")}
	}
	results := *out.Result.Items
	if len(results) != len(items) {
		return nil, &ServiceNowError{Err: fmt.Errorf("ServiceNow returned %d results for %d records", len(results), len(items))}
	}
	return results, nil
}

type ServiceNowError struct {
	StatusCode int
	Message    string
	Detail     string
	Err        error
}

func (e *ServiceNowError) Error() string {
	switch {
	// No usable response arrived from ServiceNow.
	case e.StatusCode == 0:
		return e.Err.Error()
	case e.StatusCode >= 300 && e.StatusCode < 400:
		return fmt.Sprintf("ServiceNow redirected the request (status %d). Check that the URL is your instance's own address, like https://example.service-now.com", e.StatusCode)
	}
	var parts []string
	for _, part := range []string{e.Message, e.Detail} {
		if part != "" {
			parts = append(parts, part)
		}
	}
	if len(parts) == 0 {
		parts = append(parts, http.StatusText(e.StatusCode))
	}
	return fmt.Sprintf("ServiceNow responded with status %d: %s", e.StatusCode, strings.Join(parts, ": "))
}

func (e *ServiceNowError) Unwrap() error { return e.Err }

func serviceNowStatus(err error) int {
	if snErr, ok := errors.AsType[*ServiceNowError](err); ok {
		return snErr.StatusCode
	}
	return 0
}
