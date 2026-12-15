package externalsvc

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/pkg/fleethttp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const serviceNowTestKey = "sn-test-key"

type serviceNowRequest struct {
	method string
	path   string
	query  url.Values
	header http.Header
	body   string
}

type serviceNowWait struct {
	attempt    int
	retryAfter string
}

type serviceNowFake struct {
	srv   *httptest.Server
	waits []serviceNowWait

	mu       sync.Mutex
	requests []serviceNowRequest
}

func (f *serviceNowFake) recorded() []serviceNowRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.requests)
}

func newServiceNowFake(t *testing.T, handler http.Handler) (*ServiceNow, *serviceNowFake) {
	t.Helper()
	fake := &serviceNowFake{}
	fake.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		fake.mu.Lock()
		fake.requests = append(fake.requests, serviceNowRequest{
			method: r.Method,
			path:   r.URL.Path,
			query:  r.URL.Query(),
			header: r.Header.Clone(),
			body:   string(body),
		})
		fake.mu.Unlock()
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(fake.srv.Close)
	return fake.newClient(t, fake.srv.URL), fake
}

func (f *serviceNowFake) newClient(t *testing.T, rawURL string) *ServiceNow {
	t.Helper()
	trusted := f.srv.Client().Transport.(*http.Transport).TLSClientConfig
	client, err := newServiceNowClient(rawURL, serviceNowTestKey, fleethttp.WithTLSClientConfig(trusted))
	require.NoError(t, err)
	client.retryWait = func(attempt int, retryAfter string) time.Duration {
		f.waits = append(f.waits, serviceNowWait{attempt: attempt, retryAfter: retryAfter})
		return 0
	}
	return client
}

type serviceNowReply struct {
	status     int
	body       string
	retryAfter string
}

func (r serviceNowReply) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	if r.retryAfter != "" {
		w.Header().Set("Retry-After", r.retryAfter)
	}
	w.WriteHeader(r.status)
	_, _ = w.Write([]byte(r.body))
}

// serviceNowReplies answers the nth request with the nth reply, then keeps
// repeating the last one.
func serviceNowReplies(replies ...serviceNowReply) http.Handler {
	var mu sync.Mutex
	var n int
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		reply := replies[min(n, len(replies)-1)]
		n++
		mu.Unlock()
		reply.ServeHTTP(w, r)
	})
}

func serviceNowRows(n int) []map[string]string {
	rows := make([]map[string]string, n)
	for i := range rows {
		rows[i] = map[string]string{"sys_id": fmt.Sprintf("%032x", i), "name": fmt.Sprintf("host-%d", i)}
	}
	return rows
}

func serviceNowTable(rows []map[string]string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		limit, _ := strconv.Atoi(r.URL.Query().Get("sysparm_limit"))
		offset, _ := strconv.Atoi(r.URL.Query().Get("sysparm_offset"))
		page := rows[min(offset, len(rows)):min(offset+limit, len(rows))]
		_ = json.NewEncoder(w).Encode(map[string]any{"result": page})
	})
}

func requireServiceNowError(t *testing.T, err error) *ServiceNowError {
	t.Helper()
	var snErr *ServiceNowError
	require.ErrorAs(t, err, &snErr)
	require.NotNil(t, snErr)
	return snErr
}

func requireServiceNowStatus(t *testing.T, err error, status int) {
	t.Helper()
	require.Equal(t, status, requireServiceNowError(t, err).StatusCode)
}

func TestNewServiceNowClient(t *testing.T) {
	t.Run("rejects invalid input", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			rawURL  string
			apiKey  string
			wantErr string
		}{
			{"empty API key", "https://example.service-now.com", "", "API key is required"},
			{"unsupported scheme", "ftp://example.service-now.com", serviceNowTestKey, "ServiceNow URL"},
			{"plain HTTP", "http://example.service-now.com", serviceNowTestKey, "must be an HTTPS URL"},
			{"missing scheme", "example.service-now.com", serviceNowTestKey, "ServiceNow URL"},
			{"missing host", "https:///api/now", serviceNowTestKey, "ServiceNow URL"},
			{"empty URL", "", serviceNowTestKey, "ServiceNow URL"},
			{"unparseable URL", "https://example.service-now.com/%zz", serviceNowTestKey, "ServiceNow URL"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				client, err := NewServiceNowClient(tc.rawURL, tc.apiKey)
				require.ErrorContains(t, err, tc.wantErr)
				assert.Nil(t, client)
			})
		}
	})

	t.Run("normalizes the base URL", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			format string
		}{
			{"surrounding whitespace", "  %s\n"},
			{"trailing slash", "%s/"},
			{"path", "%s/now/nav/ui/classic/"},
			{"path, query and fragment", "\t%s/navpage.do?sysparm_view=mobile#top "},
		} {
			t.Run(tc.name, func(t *testing.T) {
				_, fake := newServiceNowFake(t, serviceNowReply{status: http.StatusOK, body: `{"result":[]}`})
				client := fake.newClient(t, fmt.Sprintf(tc.format, fake.srv.URL))

				_, err := client.TableExists(t.Context(), "cmdb_ci")
				require.NoError(t, err)

				reqs := fake.recorded()
				require.Len(t, reqs, 1)
				assert.Equal(t, "/api/now/table/cmdb_ci", reqs[0].path)
			})
		}
	})
}

func TestServiceNowRequestHeaders(t *testing.T) {
	for _, tc := range []struct {
		name            string
		reply           serviceNowReply
		call            func(ctx context.Context, client *ServiceNow) error
		wantMethod      string
		wantContentType string
	}{
		{
			name:  "GET",
			reply: serviceNowReply{status: http.StatusOK, body: `{"result":[]}`},
			call: func(ctx context.Context, client *ServiceNow) error {
				_, err := client.Query(ctx, "cmdb_ci_computer", "", "sys_id")
				return err
			},
			wantMethod: http.MethodGet,
		},
		{
			name:  "DELETE",
			reply: serviceNowReply{status: http.StatusNoContent},
			call: func(ctx context.Context, client *ServiceNow) error {
				return client.Delete(ctx, "cmdb_ci_computer", strings.Repeat("a", 32))
			},
			wantMethod: http.MethodDelete,
		},
		{
			name:  "POST",
			reply: serviceNowReply{status: http.StatusOK, body: `{"result":{"items":[]}}`},
			call: func(ctx context.Context, client *ServiceNow) error {
				_, err := client.IdentifyReconcile(ctx, nil, false)
				return err
			},
			wantMethod:      http.MethodPost,
			wantContentType: "application/json",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, fake := newServiceNowFake(t, tc.reply)
			require.NoError(t, tc.call(t.Context(), client))

			reqs := fake.recorded()
			require.Len(t, reqs, 1)
			assert.Equal(t, tc.wantMethod, reqs[0].method)
			assert.Equal(t, serviceNowTestKey, reqs[0].header.Get("x-sn-apikey"))
			assert.Equal(t, "application/json", reqs[0].header.Get("Accept"))
			assert.Equal(t, tc.wantContentType, reqs[0].header.Get("Content-Type"))
		})
	}
}

func TestServiceNowRedirects(t *testing.T) {
	var elsewhere atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { elsewhere.Add(1) }))
	t.Cleanup(other.Close)
	client, fake := newServiceNowFake(t, http.RedirectHandler(other.URL, http.StatusFound))

	_, err := client.Query(t.Context(), "cmdb_ci_computer", "")

	requireServiceNowStatus(t, err, http.StatusFound)
	assert.Len(t, fake.recorded(), 1)
	assert.Zero(t, elsewhere.Load(), "the API key must not follow a redirect to another host")
}

func TestServiceNowResponseSizeLimit(t *testing.T) {
	for _, tc := range []struct {
		name     string
		handler  http.HandlerFunc
		tooLarge func(error) bool
	}{
		{"declared length", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", strconv.Itoa(serviceNowMaxResponseSize+1))
		}, func(err error) bool {
			return errors.Is(err, fleethttp.ErrMaxSizeExceeded)
		}},
		{"streamed", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write(make([]byte, serviceNowMaxResponseSize+1))
		}, func(err error) bool {
			_, ok := errors.AsType[*http.MaxBytesError](err)
			return ok
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, fake := newServiceNowFake(t, tc.handler)

			_, err := client.Query(t.Context(), "cmdb_ci_computer", "")

			requireServiceNowStatus(t, err, 0)
			require.True(t, tc.tooLarge(err), "got %v", err)
			assert.Len(t, fake.recorded(), 1, "a response that is too large isn't requested again")
		})
	}
}

func TestServiceNowTestConnection(t *testing.T) {
	oneChoice := serviceNowReply{status: http.StatusOK, body: `{"result":[{"label":"Fleet"}]}`}
	noChoices := serviceNowReply{status: http.StatusOK, body: `{"result":[]}`}
	noItems := serviceNowReply{
		status: http.StatusOK,
		body:   `{"result":{"items":[],"additionalCommittedItems":[],"relations":[],"additionalCommittedRelations":[],"hasError":false,"hasWarning":false}}`,
	}
	serverError := serviceNowReply{
		status: http.StatusInternalServerError,
		body:   `{"error":{"message":"Exception while executing request: Cannot invoke \"com.snc.cmdb.identify_reconcile.APIPayload.updatePayload()\" because \"this.fInput\" is null","detail":"Check logs for error trace or enable glide.rest.debug property to verify REST request processing"},"status":"failure"}`,
	}
	redirect := serviceNowReply{status: http.StatusFound}
	unauthorized := serviceNowReply{
		status: http.StatusUnauthorized,
		body:   `{"error":{"message":"User is not authenticated","detail":"Required to provide Auth information"},"status":"failure"}`,
	}
	forbidden := serviceNowReply{
		status: http.StatusForbidden,
		body:   `{"error":{"message":"User Not Authorized","detail":"Failed API level ACL Validation"},"status":"failure"}`,
	}
	choicesForbidden := serviceNowReply{
		status: http.StatusForbidden,
		body:   `{"error":{"message":"User Not Authorized","detail":"User is unauthorized to access table: sys_choice"},"status":"failure"}`,
	}
	oneCI := serviceNowReply{status: http.StatusOK, body: `{"result":[{"sys_id":"0123456789abcdef0123456789abcdef"}]}`}
	const choicePath, ciPath, irePath = "/api/now/table/sys_choice", "/api/now/table/cmdb_ci", "/api/now/identifyreconcile/query"

	for _, tc := range []struct {
		name      string
		choice    serviceNowReply
		ci        serviceNowReply
		ire       serviceNowReply
		wantErr   string
		wantPaths []string
	}{
		{name: "success", choice: oneChoice, ire: noItems, wantPaths: []string{choicePath, irePath}},
		{name: "Table API rejects the key", choice: unauthorized, ire: noItems, wantErr: "rejected the API key", wantPaths: []string{choicePath}},
		{name: "redirect", choice: redirect, ire: noItems, wantErr: "redirected the request", wantPaths: []string{choicePath}},
		{name: "discovery source missing", choice: noChoices, ire: noItems, wantErr: `no "Fleet" discovery source`, wantPaths: []string{choicePath}},
		{name: "choice list read forbidden", choice: choicesForbidden, ci: oneCI, ire: noItems, wantPaths: []string{choicePath, ciPath, irePath}},
		{name: "Table API denied", choice: forbidden, ci: forbidden, ire: noItems, wantErr: "denied access to the Table API", wantPaths: []string{choicePath, ciPath}},
		{name: "Table API fails after the choice list read is forbidden", choice: choicesForbidden, ci: serverError, ire: noItems, wantErr: "ServiceNow responded with status 500", wantPaths: []string{choicePath, ciPath}},
		{name: "other Table API failure", choice: serverError, ire: noItems, wantErr: "ServiceNow responded with status 500", wantPaths: []string{choicePath}},
		{name: "not a ServiceNow response", choice: serviceNowReply{status: http.StatusOK, body: `{}`}, ire: noItems, wantErr: "unexpected response from ServiceNow", wantPaths: []string{choicePath}},
		{name: "IRE unauthorized", choice: oneChoice, ire: unauthorized, wantErr: "Identification and Reconciliation API", wantPaths: []string{choicePath, irePath}},
		{name: "IRE forbidden", choice: oneChoice, ire: forbidden, wantErr: "Identification and Reconciliation API", wantPaths: []string{choicePath, irePath}},
		{name: "other IRE failure", choice: oneChoice, ire: serverError, wantErr: "ServiceNow responded with status 500", wantPaths: []string{choicePath, irePath}},
		{name: "IRE answers without result items", choice: oneChoice, ire: serviceNowReply{status: http.StatusOK, body: `{}`}, wantErr: "unexpected response from ServiceNow", wantPaths: []string{choicePath, irePath}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.Handle("GET "+choicePath, tc.choice)
			mux.Handle("GET "+ciPath, tc.ci)
			mux.Handle("POST "+irePath, tc.ire)
			client, fake := newServiceNowFake(t, mux)

			err := client.TestConnection(t.Context())
			if tc.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tc.wantErr)
			}

			reqs := fake.recorded()
			var paths []string
			for _, req := range reqs {
				paths = append(paths, req.path)
			}
			require.Equal(t, tc.wantPaths, paths)
			assert.Contains(t, reqs[0].query.Get("sysparm_query"), "name=cmdb_ci^element=discovery_source^value=Fleet")
			if last := reqs[len(reqs)-1]; last.path == irePath {
				assert.Equal(t, http.MethodPost, last.method)
				assert.JSONEq(t, `{"items":[]}`, last.body)
			}
		})
	}

	t.Run("instance unreachable", func(t *testing.T) {
		client, fake := newServiceNowFake(t, oneChoice)
		fake.srv.Close()

		err := client.TestConnection(t.Context())
		requireServiceNowStatus(t, err, 0)
		require.ErrorContains(t, err, "couldn't reach ServiceNow: dial tcp")
		assert.NotContains(t, err.Error(), "/api/now", "the request URL isn't repeated in the message")
	})
}

func TestServiceNowTableExists(t *testing.T) {
	for _, tc := range []struct {
		name       string
		reply      serviceNowReply
		want       bool
		wantStatus int
		wantErr    string
	}{
		{
			name:  "table missing",
			reply: serviceNowReply{status: http.StatusBadRequest, body: `{"error":{"message":"Invalid table foo","detail":null},"status":"failure"}`},
		},
		{
			name:  "table with rows",
			reply: serviceNowReply{status: http.StatusOK, body: `{"result":[{"sys_id":"0123456789abcdef0123456789abcdef"}]}`},
			want:  true,
		},
		{
			name:  "empty table",
			reply: serviceNowReply{status: http.StatusOK, body: `{"result":[]}`},
			want:  true,
		},
		{
			name:       "read forbidden",
			reply:      serviceNowReply{status: http.StatusForbidden, body: `{"error":{"message":"User Not Authorized","detail":"User is unauthorized to access table: foo"},"status":"failure"}`},
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "other bad request",
			reply:      serviceNowReply{status: http.StatusBadRequest, body: `{"error":{"message":"Invalid value given for sysparm_limit","detail":"The value \"abc\" of sysparm_limit is not a valid integer"},"status":"failure"}`},
			wantStatus: http.StatusBadRequest,
		},
		{name: "response without result", reply: serviceNowReply{status: http.StatusOK, body: `{}`}, wantErr: "unexpected response from ServiceNow"},
		{name: "null result", reply: serviceNowReply{status: http.StatusOK, body: `{"result":null}`}, wantErr: "unexpected response from ServiceNow"},
		{name: "empty response", reply: serviceNowReply{status: http.StatusOK}, wantErr: "unexpected response from ServiceNow"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, fake := newServiceNowFake(t, tc.reply)

			exists, err := client.TableExists(t.Context(), "foo")
			switch {
			case tc.wantErr != "":
				requireServiceNowStatus(t, err, 0)
				require.ErrorContains(t, err, tc.wantErr)
			case tc.wantStatus == 0:
				require.NoError(t, err)
			default:
				requireServiceNowStatus(t, err, tc.wantStatus)
			}
			assert.Equal(t, tc.want, exists)

			reqs := fake.recorded()
			require.Len(t, reqs, 1)
			assert.Equal(t, http.MethodGet, reqs[0].method)
			assert.Equal(t, "/api/now/table/foo", reqs[0].path)
			assert.Equal(t, "1", reqs[0].query.Get("sysparm_limit"))
		})
	}
}

func TestServiceNowQuery(t *testing.T) {
	t.Run("pages through every row in order", func(t *testing.T) {
		rows := serviceNowRows(2*serviceNowPageSize + 300)
		client, fake := newServiceNowFake(t, serviceNowTable(rows))

		got, err := client.Query(t.Context(), "cmdb_ci_computer", "discovery_source=Fleet", "sys_id", "name")
		require.NoError(t, err)
		require.Len(t, got, len(rows))
		require.Equal(t, rows, got)

		reqs := fake.recorded()
		require.Len(t, reqs, 3)
		for i, req := range reqs {
			assert.Equal(t, http.MethodGet, req.method)
			assert.Equal(t, "/api/now/table/cmdb_ci_computer", req.path)
			assert.Equal(t, "discovery_source=Fleet^ORDERBYsys_id", req.query.Get("sysparm_query"))
			assert.Equal(t, "sys_id,name", req.query.Get("sysparm_fields"))
			assert.Equal(t, strconv.Itoa(serviceNowPageSize), req.query.Get("sysparm_limit"))
			assert.Equal(t, strconv.Itoa(i*serviceNowPageSize), req.query.Get("sysparm_offset"))
			assert.Equal(t, "true", req.query.Get("sysparm_exclude_reference_link"))
		}
	})

	t.Run("keeps paging after a page that access rules made short", func(t *testing.T) {
		rows := serviceNowRows(2*serviceNowPageSize + 300)
		hidden := 10
		client, fake := newServiceNowFake(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			offset, _ := strconv.Atoi(r.URL.Query().Get("sysparm_offset"))
			page := rows[min(offset, len(rows)):min(offset+serviceNowPageSize, len(rows))]
			if offset == 0 {
				page = page[hidden:]
			}
			w.Header().Set("X-Total-Count", strconv.Itoa(len(rows)))
			_ = json.NewEncoder(w).Encode(map[string]any{"result": page})
		}))

		got, err := client.Query(t.Context(), "cmdb_ci_computer", "", "sys_id")
		require.NoError(t, err)
		require.Equal(t, rows[hidden:], got)
		require.Len(t, fake.recorded(), 3)
	})

	t.Run("follows the next page link when there is no total", func(t *testing.T) {
		rows := serviceNowRows(serviceNowPageSize + 300)
		hidden := 10
		client, fake := newServiceNowFake(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			offset, _ := strconv.Atoi(r.URL.Query().Get("sysparm_offset"))
			page := rows[min(offset, len(rows)):min(offset+serviceNowPageSize, len(rows))]
			const link = `<https://elsewhere.example/api/now/table/cmdb_ci_computer?sysparm_offset=`
			if offset == 0 {
				page = page[hidden:]
				w.Header().Set("Link", link+`0>;rel="first",`+link+`1000>;rel="next",`+link+`1000>;rel="last"`)
			} else {
				w.Header().Set("Link", link+`0>;rel="first",`+link+`0>;rel="prev",`+link+`1000>;rel="last"`)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"result": page})
		}))

		got, err := client.Query(t.Context(), "cmdb_ci_computer", "", "sys_id")
		require.NoError(t, err)
		require.Equal(t, rows[hidden:], got)
		reqs := fake.recorded()
		require.Len(t, reqs, 2, "the next page is requested from the instance, not from the link")
		assert.Equal(t, strconv.Itoa(serviceNowPageSize), reqs[1].query.Get("sysparm_offset"))
	})

	t.Run("an empty page ends a read that keeps linking to a next page", func(t *testing.T) {
		client, fake := newServiceNowFake(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Link", `<https://elsewhere.example/next>;rel="next"`)
			_, _ = w.Write([]byte(`{"result":[]}`))
		}))

		got, err := client.Query(t.Context(), "cmdb_ci_computer", "", "sys_id")
		require.NoError(t, err)
		require.Empty(t, got)
		require.Len(t, fake.recorded(), 1)
	})

	t.Run("stops at the reported total", func(t *testing.T) {
		for _, n := range []int{0, 2 * serviceNowPageSize} {
			rows := serviceNowRows(n)
			client, fake := newServiceNowFake(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				offset, _ := strconv.Atoi(r.URL.Query().Get("sysparm_offset"))
				w.Header().Set("X-Total-Count", strconv.Itoa(n))
				_ = json.NewEncoder(w).Encode(map[string]any{"result": rows[min(offset, n):min(offset+serviceNowPageSize, n)]})
			}))

			var pages int
			err := client.QueryPages(t.Context(), "cmdb_ci_computer", "", []string{"sys_id"}, func([]map[string]string) bool {
				pages++
				return true
			})
			require.NoError(t, err)
			assert.Equal(t, n/serviceNowPageSize, pages)
			assert.Len(t, fake.recorded(), max(1, n/serviceNowPageSize))
		}
	})

	t.Run("only orders when the caller has no query", func(t *testing.T) {
		rows := serviceNowRows(3)
		client, fake := newServiceNowFake(t, serviceNowTable(rows))

		got, err := client.Query(t.Context(), "cmdb_ci_computer", "", "sys_id")
		require.NoError(t, err)
		require.Equal(t, rows, got)

		reqs := fake.recorded()
		require.Len(t, reqs, 1)
		assert.Equal(t, "ORDERBYsys_id", reqs[0].query.Get("sysparm_query"))
		assert.Equal(t, "sys_id", reqs[0].query.Get("sysparm_fields"))
	})

	t.Run("QueryPages stops when the callback returns false", func(t *testing.T) {
		rows := serviceNowRows(2*serviceNowPageSize + 300)
		client, fake := newServiceNowFake(t, serviceNowTable(rows))

		var pages [][]map[string]string
		err := client.QueryPages(t.Context(), "cmdb_ci_computer", "", []string{"sys_id", "name"}, func(page []map[string]string) bool {
			pages = append(pages, page)
			return len(pages) < 2
		})
		require.NoError(t, err)
		require.Len(t, pages, 2)
		assert.Equal(t, rows[:serviceNowPageSize], pages[0])
		assert.Equal(t, rows[serviceNowPageSize:2*serviceNowPageSize], pages[1])
		require.Len(t, fake.recorded(), 2)
	})

	t.Run("QueryPages skips the callback for an empty last page", func(t *testing.T) {
		client, fake := newServiceNowFake(t, serviceNowTable(serviceNowRows(2*serviceNowPageSize)))

		var pageSizes []int
		err := client.QueryPages(t.Context(), "cmdb_ci_computer", "", []string{"sys_id"}, func(page []map[string]string) bool {
			pageSizes = append(pageSizes, len(page))
			return true
		})
		require.NoError(t, err)
		assert.Equal(t, []int{serviceNowPageSize, serviceNowPageSize}, pageSizes)
		require.Len(t, fake.recorded(), 3)
	})

	t.Run("stops at a failed page", func(t *testing.T) {
		firstPage, err := json.Marshal(map[string]any{"result": serviceNowRows(serviceNowPageSize)})
		require.NoError(t, err)
		client, fake := newServiceNowFake(t, serviceNowReplies(
			serviceNowReply{status: http.StatusOK, body: string(firstPage)},
			serviceNowReply{status: http.StatusForbidden},
		))

		_, err = client.Query(t.Context(), "cmdb_ci_computer", "", "sys_id")
		requireServiceNowStatus(t, err, http.StatusForbidden)
		require.Len(t, fake.recorded(), 2)
	})
}

func TestServiceNowDelete(t *testing.T) {
	sysID := strings.Repeat("0123456789abcdef", 2)

	notFound := serviceNowReply{
		status: http.StatusNotFound,
		body:   `{"error":{"message":"No Record found","detail":"Record doesn't exist or ACL restricts the record retrieval"},"status":"failure"}`,
	}
	gone := serviceNowReply{status: http.StatusOK, body: `{"result":[]}`}
	stillThere := serviceNowReply{status: http.StatusOK, body: `{"result":[{"sys_id":"` + sysID + `"}]}`}

	for _, tc := range []struct {
		name       string
		deletes    []serviceNowReply
		read       serviceNowReply
		wantStatus int
		wantReads  int
	}{
		{name: "deleted", deletes: []serviceNowReply{{status: http.StatusNoContent}}},
		{name: "already gone", deletes: []serviceNowReply{notFound}, read: gone, wantReads: 1},
		{name: "already gone after a retry", deletes: []serviceNowReply{{status: http.StatusServiceUnavailable}, notFound}, read: gone, wantReads: 1},
		{name: "not found but still there", deletes: []serviceNowReply{notFound}, read: stillThere, wantStatus: http.StatusNotFound, wantReads: 1},
		{name: "not found and the read fails", deletes: []serviceNowReply{notFound}, read: serviceNowReply{status: http.StatusForbidden}, wantStatus: http.StatusForbidden, wantReads: 1},
		{name: "forbidden", deletes: []serviceNowReply{{status: http.StatusForbidden}}, wantStatus: http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.Handle("DELETE /api/now/table/cmdb_sam_sw_install/"+sysID, serviceNowReplies(tc.deletes...))
			mux.Handle("GET /api/now/table/cmdb_sam_sw_install", tc.read)
			client, fake := newServiceNowFake(t, mux)

			err := client.Delete(t.Context(), "cmdb_sam_sw_install", sysID)
			if tc.wantStatus == 0 {
				require.NoError(t, err)
			} else {
				requireServiceNowStatus(t, err, tc.wantStatus)
			}

			reqs := fake.recorded()
			require.Len(t, reqs, len(tc.deletes)+tc.wantReads)
			assert.Equal(t, http.MethodDelete, reqs[0].method)
			assert.Equal(t, "/api/now/table/cmdb_sam_sw_install/"+sysID, reqs[0].path)
			assert.Empty(t, reqs[0].query)
			assert.Empty(t, reqs[0].body)
			if tc.wantReads > 0 {
				read := reqs[len(reqs)-1]
				assert.Equal(t, http.MethodGet, read.method)
				assert.Contains(t, read.query.Get("sysparm_query"), "sys_id="+sysID)
			}
		})
	}
}

func TestServiceNowIdentifyReconcile(t *testing.T) {
	sysID := strings.Repeat("0123456789abcdef", 2)
	items := []ServiceNowIREItem{
		{
			ClassName: "cmdb_ci_computer",
			Values:    map[string]string{"name": "host-1", "serial_number": "C02ABC"},
			Source:    &ServiceNowIRESource{Name: "Fleet", NativeKey: "host-uuid-1"},
			Lookup:    []ServiceNowIRERelated{{ClassName: "cmdb_serial_number", Values: map[string]string{"serial_number": "C02ABC"}}},
			Related:   []ServiceNowIRERelated{{ClassName: "cmdb_ci_network_adapter", Values: map[string]string{"mac_address": "aa:bb:cc:dd:ee:ff"}}},
		},
		{ClassName: "cmdb_ci_computer", Values: map[string]string{"name": "host-2"}},
	}
	const wantBody = `{"items":[
		{
			"className": "cmdb_ci_computer",
			"values": {"name": "host-1", "serial_number": "C02ABC"},
			"sys_object_source_info": {"source_name": "Fleet", "source_native_key": "host-uuid-1"},
			"lookup": [{"className": "cmdb_serial_number", "values": {"serial_number": "C02ABC"}}],
			"related": [{"className": "cmdb_ci_network_adapter", "values": {"mac_address": "aa:bb:cc:dd:ee:ff"}}]
		},
		{"className": "cmdb_ci_computer", "values": {"name": "host-2"}}
	]}`
	reply := serviceNowReply{status: http.StatusOK, body: `{"result":{
		"items":[
			{
				"className": "cmdb_ci_computer", "operation": "UPDATE", "sysId": "` + sysID + `",
				"relatedSysIds": [null],
				"relatedItems": [{
					"errors": [], "operation": "INSERT", "info": [], "className": "cmdb_ci_network_adapter",
					"errorCount": 0, "warningCount": 0, "mergedPayloadIds": [], "markers": [],
					"inputIndices": [{"mainIndex": 0, "subIndex": 0}]
				}],
				"identifierEntrySysId": "dynamic",
				"identificationAttempts": [{
					"attributes": ["name", "serial_number"], "attemptResult": "MATCHED", "neighborhoodItemCount": 1,
					"matchedItemScore": 2, "filterCondition": "serial_number=?^ORmac_address=?^ORname=?^EQ", "searchOnTable": "cmdb_ci_hardware"
				}],
				"info": [], "errorCount": 0, "warningCount": 0, "mergedPayloadIds": [], "markers": [], "inputIndices": [0]
			},
			{
				"className": "cmdb_ci_computer", "sysId": "Unknown", "identifierEntrySysId": "Unknown",
				"errors": [{"error": "ABANDONED", "message": "Abandoned due to too many errors"}],
				"identificationAttempts": [], "info": [], "errorCount": 1, "warningCount": 0,
				"mergedPayloadIds": [], "markers": [], "inputIndices": [1]
			}
		],
		"additionalCommittedItems": [], "relations": [], "additionalCommittedRelations": [],
		"hasError": true, "hasWarning": false, "logContextId": "5785b6a347059310a430a09f016d430d"
	}}`}

	for _, tc := range []struct {
		name     string
		dryRun   bool
		wantPath string
	}{
		{"commit", false, "/api/now/identifyreconcile"},
		{"dry run", true, "/api/now/identifyreconcile/query"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, fake := newServiceNowFake(t, reply)

			results, err := client.IdentifyReconcile(t.Context(), items, tc.dryRun)
			require.NoError(t, err)
			require.Len(t, results, 2)

			assert.Equal(t, "cmdb_ci_computer", results[0].ClassName)
			assert.Equal(t, "UPDATE", results[0].Operation)
			assert.Equal(t, sysID, results[0].SysID)
			assert.Empty(t, results[0].Errors)
			require.Len(t, results[0].RelatedItems, 1)
			assert.Equal(t, "INSERT", results[0].RelatedItems[0].Operation)
			assert.True(t, results[0].Matched())
			require.NoError(t, results[0].Err())

			assert.Empty(t, results[1].Operation)
			assert.Equal(t, "Unknown", results[1].SysID)
			assert.Equal(t, []ServiceNowIREError{{Code: "ABANDONED", Message: "Abandoned due to too many errors"}}, results[1].Errors)
			assert.False(t, results[1].Matched())

			reqs := fake.recorded()
			require.Len(t, reqs, 1)
			assert.Equal(t, http.MethodPost, reqs[0].method)
			assert.Equal(t, tc.wantPath, reqs[0].path)
			assert.Equal(t, url.Values{"sysparm_data_source": {"Fleet"}}, reqs[0].query)
			assert.JSONEq(t, wantBody, reqs[0].body)
		})
	}

	t.Run("nil items are sent as an empty array", func(t *testing.T) {
		client, fake := newServiceNowFake(t, serviceNowReply{status: http.StatusOK, body: `{"result":{"items":[]}}`})

		results, err := client.IdentifyReconcile(t.Context(), nil, true)
		require.NoError(t, err)
		assert.Empty(t, results)

		reqs := fake.recorded()
		require.Len(t, reqs, 1)
		assert.JSONEq(t, `{"items":[]}`, reqs[0].body)
	})

	t.Run("result count differs from the request", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			body    string
			wantErr string
		}{
			{"no result items", `{"result":{}}`, "unexpected response from ServiceNow: no result items"},
			{"fewer results", `{"result":{"items":[]}}`, "ServiceNow returned 0 results for 1 records"},
			{"more results", `{"result":{"items":[{"operation":"INSERT"},{"operation":"INSERT"}]}}`, "ServiceNow returned 2 results for 1 records"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				client, _ := newServiceNowFake(t, serviceNowReply{status: http.StatusOK, body: tc.body})

				results, err := client.IdentifyReconcile(t.Context(), items[:1], false)
				requireServiceNowStatus(t, err, 0)
				require.EqualError(t, err, tc.wantErr)
				assert.Nil(t, results)
			})
		}
	})
}

func TestServiceNowIREResultItem(t *testing.T) {
	t.Run("Err", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			item    string
			wantErr string
		}{
			{
				name: "no errors",
				item: `{"className":"cmdb_ci_computer","operation":"UPDATE","sysId":"0123456789abcdef0123456789abcdef",
					"relatedItems":[{"errors":[],"operation":"INSERT","className":"cmdb_sam_sw_install","errorCount":0}],"errorCount":0}`,
			},
			{
				name: "record of a class that doesn't exist",
				item: `{"className":"cmdb_ci_no_such_class","sysId":"Unknown","identifierEntrySysId":"Unknown","errorCount":1,
					"errors":[{"error":"IDENTIFICATION_RULE_MISSING","message":"Non-CMDB CI class is not allowed as top level item. Non-CMDB CI class: [cmdb_ci_no_such_class]"}]}`,
				wantErr: "IDENTIFICATION_RULE_MISSING: Non-CMDB CI class is not allowed as top level item. Non-CMDB CI class: [cmdb_ci_no_such_class]",
			},
			{
				name: "record dropped because another one in the request failed",
				item: `{"className":"cmdb_ci_computer","sysId":"Unknown","errorCount":1,
					"errors":[{"error":"ABANDONED","message":"Abandoned due to too many errors"}]}`,
				wantErr: "ABANDONED: Abandoned due to too many errors",
			},
			{
				name: "related record without the fields its identification rule needs",
				item: `{"className":"cmdb_ci_computer","operation":"UPDATE","sysId":"0123456789abcdef0123456789abcdef","errorCount":0,
					"relatedItems":[{"className":"cmdb_sam_sw_install","sysId":"Unknown","errorCount":1,
						"errors":[{"error":"MISSING_MATCHING_ATTRIBUTES","message":"In payload missing minimum set of input values for criterion (matching) attributes from identify rule for table [cmdb_sam_sw_install]."}]}]}`,
				wantErr: "MISSING_MATCHING_ATTRIBUTES: In payload missing minimum set of input values for criterion (matching) attributes from identify rule for table [cmdb_sam_sw_install].",
			},
			{
				name:    "first of several item errors",
				item:    `{"errors":[{"error":"FIRST","message":"first"},{"error":"OTHER","message":"second"}]}`,
				wantErr: "FIRST: first",
			},
			{
				name:    "item error wins over a related item error",
				item:    `{"errors":[{"error":"ITEM","message":"item failed"}],"relatedItems":[{"errors":[{"error":"RELATED","message":"related failed"}]}]}`,
				wantErr: "ITEM: item failed",
			},
			{
				name: "first related item error",
				item: `{"errors":[],"relatedItems":[
					{"errors":[]},
					{"errors":[{"error":"RELATED_1","message":"first"}]},
					{"errors":[{"error":"RELATED_2","message":"second"}]}
				]}`,
				wantErr: "RELATED_1: first",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var item ServiceNowIREResultItem
				require.NoError(t, json.Unmarshal([]byte(tc.item), &item))

				if tc.wantErr == "" {
					require.NoError(t, item.Err())
					return
				}
				require.EqualError(t, item.Err(), tc.wantErr)
			})
		}
	})

	t.Run("Matched", func(t *testing.T) {
		sysID := strings.Repeat("0123456789abcdef", 2)
		for _, tc := range []struct {
			name      string
			operation string
			sysID     string
			want      bool
		}{
			{"inserted", "INSERT", sysID, false},
			{"would be inserted by a dry run", "INSERT", "", false},
			{"rejected", "", "Unknown", false},
			{"updated", "UPDATE", sysID, true},
			{"unchanged", "NO_CHANGE", sysID, true},
			{"no operation", "", sysID, false},
			{"no CI ID", "UPDATE", "Unknown", false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				item := ServiceNowIREResultItem{Operation: tc.operation, SysID: tc.sysID}
				require.Equal(t, tc.want, item.Matched())
			})
		}
	})
}

func TestServiceNowRetries(t *testing.T) {
	oneRow := serviceNowReply{status: http.StatusOK, body: `{"result":[{"sys_id":"1"}]}`}

	for _, tc := range []struct {
		name  string
		first serviceNowReply
	}{
		{"429 with Retry-After", serviceNowReply{status: http.StatusTooManyRequests, retryAfter: "7"}},
		{"503 without Retry-After", serviceNowReply{status: http.StatusServiceUnavailable}},
	} {
		t.Run("retries a "+tc.name, func(t *testing.T) {
			client, fake := newServiceNowFake(t, serviceNowReplies(tc.first, oneRow))

			rows, err := client.Query(t.Context(), "cmdb_ci_computer", "", "sys_id")
			require.NoError(t, err)
			assert.Equal(t, []map[string]string{{"sys_id": "1"}}, rows)
			require.Len(t, fake.recorded(), 2)
			assert.Equal(t, []serviceNowWait{{attempt: 0, retryAfter: tc.first.retryAfter}}, fake.waits)
		})
	}

	for _, tc := range []struct {
		name         string
		retryAfter   string
		wantRequests int
	}{
		{"at the longest wait", "30", 2},
		{"past the longest wait", "31", 1},
		{"until the hourly limit resets", "3600", 1},
		{"too large for an integer", "99999999999999999999999", 1},
		{"as a date past the longest wait", time.Now().Add(10 * time.Minute).UTC().Format(http.TimeFormat), 1},
	} {
		t.Run("Retry-After "+tc.name, func(t *testing.T) {
			for _, status := range []int{http.StatusTooManyRequests, http.StatusServiceUnavailable} {
				client, fake := newServiceNowFake(t, serviceNowReplies(serviceNowReply{status: status, retryAfter: tc.retryAfter}, oneRow))

				_, err := client.Query(t.Context(), "cmdb_ci_computer", "", "sys_id")

				if tc.wantRequests == 1 {
					requireServiceNowStatus(t, err, status)
				} else {
					require.NoError(t, err)
				}
				assert.Len(t, fake.recorded(), tc.wantRequests)
				assert.Len(t, fake.waits, tc.wantRequests-1)
			}
		})
	}

	t.Run("a failed response keeps its status when its body is cut short", func(t *testing.T) {
		client, fake := newServiceNowFake(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Retry-After", "3600")
			w.Header().Set("Content-Length", "50")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":`))
		}))

		_, err := client.Query(t.Context(), "cmdb_ci_computer", "", "sys_id")

		requireServiceNowStatus(t, err, http.StatusTooManyRequests)
		assert.Len(t, fake.recorded(), 1)
		assert.Empty(t, fake.waits)
	})

	t.Run("a failed response that is too large isn't requested again", func(t *testing.T) {
		client, fake := newServiceNowFake(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write(make([]byte, serviceNowMaxResponseSize+1))
		}))

		_, err := client.Query(t.Context(), "cmdb_ci_computer", "", "sys_id")

		requireServiceNowStatus(t, err, http.StatusServiceUnavailable)
		_, tooLarge := errors.AsType[*http.MaxBytesError](err)
		require.True(t, tooLarge, "got %v", err)
		assert.Len(t, fake.recorded(), 1)
	})

	t.Run("a failed response with its body cut short is still retried", func(t *testing.T) {
		client, fake := newServiceNowFake(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "50")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":`))
		}))

		_, err := client.Query(t.Context(), "cmdb_ci_computer", "", "sys_id")

		requireServiceNowStatus(t, err, http.StatusServiceUnavailable)
		assert.Len(t, fake.recorded(), serviceNowMaxAttempts)
	})

	t.Run("re-sends the body of a retried POST", func(t *testing.T) {
		client, fake := newServiceNowFake(t, serviceNowReplies(
			serviceNowReply{status: http.StatusServiceUnavailable},
			serviceNowReply{status: http.StatusOK, body: `{"result":{"items":[{"operation":"INSERT"}]}}`},
		))

		_, err := client.IdentifyReconcile(t.Context(),
			[]ServiceNowIREItem{{ClassName: "cmdb_ci_computer", Values: map[string]string{"name": "host-1"}}}, false)
		require.NoError(t, err)

		reqs := fake.recorded()
		require.Len(t, reqs, 2)
		assert.JSONEq(t, `{"items":[{"className":"cmdb_ci_computer","values":{"name":"host-1"}}]}`, reqs[0].body)
		assert.Equal(t, reqs[0].body, reqs[1].body)
		assert.Equal(t, reqs[0].header.Get("Content-Type"), reqs[1].header.Get("Content-Type"))
	})

	t.Run("gives up after the max attempts with the last error", func(t *testing.T) {
		replies := slices.Repeat([]serviceNowReply{{status: http.StatusTooManyRequests}}, serviceNowMaxAttempts-1)
		replies = append(replies, serviceNowReply{
			status: http.StatusServiceUnavailable,
			body:   `{"error":{"message":"last attempt","detail":""}}`,
		})
		client, fake := newServiceNowFake(t, serviceNowReplies(replies...))

		_, err := client.Query(t.Context(), "cmdb_ci_computer", "", "sys_id")
		snErr := requireServiceNowError(t, err)
		assert.Equal(t, http.StatusServiceUnavailable, snErr.StatusCode)
		assert.Equal(t, "last attempt", snErr.Message)
		require.Len(t, fake.recorded(), serviceNowMaxAttempts)
		require.Len(t, fake.waits, serviceNowMaxAttempts-1)
	})

	t.Run("retries a transport failure", func(t *testing.T) {
		client, fake := newServiceNowFake(t, oneRow)
		fake.srv.Close()

		_, err := client.Query(t.Context(), "cmdb_ci_computer", "", "sys_id")
		requireServiceNowStatus(t, err, 0)
		require.Len(t, fake.waits, serviceNowMaxAttempts-1)
	})

	for _, status := range []int{
		http.StatusBadRequest,
		http.StatusUnauthorized,
		http.StatusForbidden,
		http.StatusNotFound,
		http.StatusInternalServerError,
	} {
		t.Run(fmt.Sprintf("does not retry a %d", status), func(t *testing.T) {
			client, fake := newServiceNowFake(t, serviceNowReplies(serviceNowReply{status: status}, oneRow))

			_, err := client.Query(t.Context(), "cmdb_ci_computer", "", "sys_id")
			requireServiceNowStatus(t, err, status)
			require.Len(t, fake.recorded(), 1)
			assert.Empty(t, fake.waits)
		})
	}

	t.Run("stops when the context is canceled between attempts", func(t *testing.T) {
		client, fake := newServiceNowFake(t, serviceNowReplies(serviceNowReply{status: http.StatusServiceUnavailable}, oneRow))
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		// A long wait leaves the canceled context as the only ready select case.
		client.retryWait = func(int, string) time.Duration {
			cancel()
			return time.Hour
		}

		_, err := client.Query(ctx, "cmdb_ci_computer", "", "sys_id")
		require.ErrorIs(t, err, context.Canceled)
		require.Len(t, fake.recorded(), 1)
	})

	t.Run("does not retry a request canceled in flight", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		client, fake := newServiceNowFake(t, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			cancel()
			<-r.Context().Done()
		}))

		_, err := client.Query(ctx, "cmdb_ci_computer", "", "sys_id")
		requireServiceNowStatus(t, err, 0)
		require.ErrorIs(t, err, context.Canceled)
		require.Len(t, fake.recorded(), 1)
		assert.Empty(t, fake.waits)
	})
}

type serviceNowTransport func(*http.Request) (*http.Response, error)

func (f serviceNowTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestServiceNowTransportFailures(t *testing.T) {
	for _, tc := range []struct {
		name         string
		err          error
		wantAttempts int
	}{
		{"host not found", &net.DNSError{Err: "no such host", Name: "nope.example", IsNotFound: true}, 1},
		{"blocked address", fmt.Errorf("%w: 10.0.0.1", fleethttp.ErrPrivateNetworkBlocked), 1},
		{"certificate doesn't verify", &tls.CertificateVerificationError{Err: errors.New("unknown authority")}, 1},
		{"DNS timeout", &net.DNSError{Err: "i/o timeout", Name: "slow.example", IsTimeout: true}, serviceNowMaxAttempts},
		{"connection refused", errors.New("connect: connection refused"), serviceNowMaxAttempts},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, _ := newServiceNowFake(t, http.NotFoundHandler())
			var attempts int
			client.client.Transport = serviceNowTransport(func(*http.Request) (*http.Response, error) {
				attempts++
				return nil, tc.err
			})

			_, err := client.Query(t.Context(), "cmdb_ci_computer", "", "sys_id")

			requireServiceNowStatus(t, err, 0)
			assert.Equal(t, tc.wantAttempts, attempts)
		})
	}
}

func TestServiceNowRetryWait(t *testing.T) {
	for _, tc := range []struct {
		name       string
		attempt    int
		retryAfter string
		want       time.Duration
	}{
		{"Retry-After in seconds", 0, "7", 7 * time.Second},
		{"Retry-After with surrounding whitespace", 0, " 7 ", 7 * time.Second},
		{"Retry-After wins over the attempt number", 3, "2", 2 * time.Second},
		{"Retry-After above the cap", 0, "3600", serviceNowMaxRetryWait},
		{"Retry-After that would overflow a duration", 0, "9223372037", serviceNowMaxRetryWait},
		{"no Retry-After, first attempt", 0, "", 1 * time.Second},
		{"no Retry-After, second attempt", 1, "", 2 * time.Second},
		{"no Retry-After, third attempt", 2, "", 4 * time.Second},
		{"exponential fallback above the cap", 10, "", serviceNowMaxRetryWait},
		{"zero Retry-After", 1, "0", 2 * time.Second},
		{"negative Retry-After", 1, "-5", 2 * time.Second},
		{"Retry-After too large for an integer", 0, "99999999999999999999999", serviceNowMaxRetryWait},
		{"Retry-After as a date in the past", 1, "Wed, 21 Oct 2015 07:28:00 GMT", 2 * time.Second},
		{"Retry-After as a date past the cap", 0, time.Now().Add(10 * time.Minute).UTC().Format(http.TimeFormat), serviceNowMaxRetryWait},
		{"Retry-After that isn't a number or a date", 1, "soon", 2 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, serviceNowRetryWait(tc.attempt, tc.retryAfter))
		})
	}

	t.Run("Retry-After as a date within the cap", func(t *testing.T) {
		wait := serviceNowRetryWait(0, time.Now().Add(20*time.Second).UTC().Format(http.TimeFormat))
		require.Greater(t, wait, 15*time.Second)
		require.LessOrEqual(t, wait, 20*time.Second)
	})
}

func TestServiceNowErrorDecoding(t *testing.T) {
	for _, tc := range []struct {
		name        string
		status      int
		body        string
		wantMessage string
		wantDetail  string
		wantErr     string
	}{
		{
			name:        "message and detail",
			status:      http.StatusForbidden,
			body:        `{"error":{"message":"M","detail":"D"}}`,
			wantMessage: "M",
			wantDetail:  "D",
			wantErr:     "ServiceNow responded with status 403: M: D",
		},
		{
			name:        "message only",
			status:      http.StatusBadRequest,
			body:        `{"error":{"message":"M","detail":null},"status":"failure"}`,
			wantMessage: "M",
			wantErr:     "ServiceNow responded with status 400: M",
		},
		{
			name:    "non-JSON body",
			status:  http.StatusForbidden,
			body:    `<html><body>Blocked by the proxy</body></html>`,
			wantErr: "ServiceNow responded with status 403: Forbidden",
		},
		{
			name:    "JSON body without an error",
			status:  http.StatusNotFound,
			body:    `{"status":"failure"}`,
			wantErr: "ServiceNow responded with status 404: Not Found",
		},
		{
			name:    "empty body",
			status:  http.StatusInternalServerError,
			wantErr: "ServiceNow responded with status 500: Internal Server Error",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, _ := newServiceNowFake(t, serviceNowReply{status: tc.status, body: tc.body})

			_, err := client.Query(t.Context(), "cmdb_ci_computer", "", "sys_id")
			snErr := requireServiceNowError(t, err)
			assert.Equal(t, tc.status, snErr.StatusCode)
			assert.Equal(t, tc.wantMessage, snErr.Message)
			assert.Equal(t, tc.wantDetail, snErr.Detail)
			require.EqualError(t, err, tc.wantErr)
		})
	}

	t.Run("2xx with a body that is not JSON", func(t *testing.T) {
		client, fake := newServiceNowFake(t, serviceNowReply{status: http.StatusOK, body: `<html><body>Instance hibernating</body></html>`})

		_, err := client.Query(t.Context(), "cmdb_ci_computer", "", "sys_id")
		requireServiceNowStatus(t, err, 0)
		require.ErrorContains(t, err, "unexpected response from ServiceNow")
		require.Len(t, fake.recorded(), 1)
		assert.Empty(t, fake.waits)
	})
}
