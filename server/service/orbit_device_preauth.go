package service

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"

	"github.com/fleetdm/fleet/v4/server/fleet"
)

// orbitPreAuthMaxPrefix bounds how much of an orbit request body is read before the orbit node key is checked.
const orbitPreAuthMaxPrefix = 4096

type orbitPreAuthResult struct {
	nodeKey string
	host    *fleet.Host
	debug   bool
	err     error
}

type orbitPreAuthCtxKey struct{}

func orbitPreAuthFromContext(ctx context.Context) (*orbitPreAuthResult, bool) {
	res, ok := ctx.Value(orbitPreAuthCtxKey{}).(*orbitPreAuthResult)
	return res, ok
}

// orbitNodeKeyPreAuth authenticates orbit requests from the start of the body so that unauthenticated requests can't
// make the server read and decode a large body. fleetd marshals request structs whose first field is the node key, so
// anything else is rejected.
//
// On failure the body is replaced by one holding only the node key, and the endpoint's own auth middleware rejects
// the request with its usual response. On success the endpoint reuses this result instead of authenticating again.
func orbitNodeKeyPreAuth(svc fleet.Service) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := r.Context()

			var prefix bytes.Buffer
			var nodeKey string
			var found bool
			// fleetd never compresses orbit requests.
			if r.Header.Get("Content-Encoding") == "" {
				nodeKey, found = readLeadingOrbitNodeKey(io.TeeReader(io.LimitReader(r.Body, orbitPreAuthMaxPrefix), &prefix))
			}

			res := &orbitPreAuthResult{nodeKey: nodeKey}
			if found {
				res.host, res.debug, res.err = svc.AuthenticateOrbitHost(ctx, nodeKey)
				ctx = context.WithValue(ctx, orbitPreAuthCtxKey{}, res)
			}

			r = r.WithContext(ctx)
			if found && res.err == nil {
				r.Body = readCloser{Reader: io.MultiReader(&prefix, r.Body), Closer: r.Body}
			} else {
				replaceRequestBody(r, map[string]string{"orbit_node_key": nodeKey})
			}
			next.ServeHTTP(w, r)
		})
	}
}

// readLeadingOrbitNodeKey returns the node key if it is the body's first JSON field. It also accepts the misspelled
// "orbot_node_key" sent by orbit <= 1.38.0, and an empty "Alt" field before the key, which
// fleet.OrbitDownloadSoftwareInstallerRequest marshals first.
func readLeadingOrbitNodeKey(r io.Reader) (string, bool) {
	dec := json.NewDecoder(r)
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return "", false
	}
	for i := range 2 {
		keyTok, err := dec.Token()
		if err != nil {
			return "", false
		}
		key, ok := keyTok.(string)
		if !ok {
			return "", false
		}
		valTok, err := dec.Token()
		if err != nil {
			return "", false
		}
		val, ok := valTok.(string)
		if !ok {
			return "", false
		}
		switch {
		case key == "orbit_node_key" || key == "orbot_node_key":
			return val, val != ""
		case key == "Alt" && i == 0 && val == "":
			continue
		default:
			return "", false
		}
	}
	return "", false
}

type devicePreAuthCtxKey struct{}

func devicePreAuthFromContext(ctx context.Context) (*deviceAuthResult, bool) {
	res, ok := ctx.Value(devicePreAuthCtxKey{}).(*deviceAuthResult)
	return res, ok
}

// deviceTokenPreAuth authenticates the device token in the URL path before the body is read. On failure the body is
// dropped and the endpoint's own auth middleware (behind the error limiter) rejects the request with its usual
// response. Either way the endpoint reuses this result instead of authenticating again.
func deviceTokenPreAuth(svc fleet.Service) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			res := authenticateDeviceIdentifier(r.Context(), svc, r.PathValue("token"))
			r = r.WithContext(context.WithValue(r.Context(), devicePreAuthCtxKey{}, res))
			if res.err != nil {
				replaceRequestBody(r, map[string]string{})
			}
			next.ServeHTTP(w, r)
		})
	}
}

// replaceRequestBody swaps r's body for v encoded as JSON. r must be a copy made for this handler.
func replaceRequestBody(r *http.Request, v any) {
	body, _ := json.Marshal(v)
	r.Body = io.NopCloser(bytes.NewReader(body))
	r.ContentLength = int64(len(body))
	r.TransferEncoding = nil
	r.Header = r.Header.Clone()
	r.Header.Del("Content-Encoding")
	r.Header.Del("Content-Length")
}

type readCloser struct {
	io.Reader
	io.Closer
}
