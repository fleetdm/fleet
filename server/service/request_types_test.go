package service

import (
	"context"
	"crypto/x509"
	"encoding"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/mock"
	"github.com/fleetdm/fleet/v4/server/platform/endpointer"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// bodySettableUntaggedFields returns the exported fields of a request type, and of the JSON payloads nested in it, that have
// no json, query or url tag. The decoder unmarshals any JSON body into the request, whatever the method, and encoding/json
// matches such a field by its Go name, so a client can set fields the server is meant to fill in, like a license flag.
func bodySettableUntaggedFields(request reflect.Type) []string {
	// MakeDecoder checks RequestDecoder on the value as registered, but bodyDecoder on a pointer to it. Most self-decoding
	// types read multipart, XML or plist bodies, so they're skipped; the few that JSON-decode into themselves (e.g.
	// getClientConfigRequest) aren't covered.
	if request.Implements(reflect.TypeFor[endpointer.RequestDecoder]()) {
		return nil
	}
	for request.Kind() == reflect.Pointer {
		request = request.Elem()
	}
	if reflect.PointerTo(request).Implements(reflect.TypeFor[bodyDecoder]()) {
		return nil
	}

	var found []string
	seen := make(map[reflect.Type]struct{})
	var walk func(t reflect.Type, prefix string)
	walk = func(t reflect.Type, prefix string) {
		for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice || t.Kind() == reflect.Array || t.Kind() == reflect.Map {
			t = t.Elem()
		}
		if t.Kind() != reflect.Struct || unmarshalsItself(t) {
			return
		}
		if _, ok := seen[t]; ok {
			return
		}
		seen[t] = struct{}{}
		for f := range t.Fields() {
			jsonTag, hasJSON := f.Tag.Lookup("json")
			if jsonTag == "-" {
				continue
			}
			jsonName, _, _ := strings.Cut(jsonTag, ",")
			// encoding/json promotes the fields of an embedded struct unless the json tag names it. An embedded non-struct is
			// a field named after its type.
			if f.Anonymous && jsonName == "" && indirect(f.Type).Kind() == reflect.Struct {
				walk(f.Type, prefix+f.Name+".")
				continue
			}
			if !f.IsExported() {
				continue
			}
			_, hasQuery := f.Tag.Lookup("query")
			_, hasURL := f.Tag.Lookup("url")
			switch {
			case !hasJSON && !hasQuery && !hasURL:
				found = append(found, prefix+f.Name)
			case hasJSON && !hasQuery && !hasURL:
				walk(f.Type, prefix+f.Name+".")
			}
		}
	}
	walk(request, "")
	return found
}

// unmarshalsItself reports whether encoding/json hands t's whole value to its own unmarshaler instead of matching fields. That
// includes a struct embedding json.RawMessage, which promotes RawMessage's UnmarshalJSON.
func unmarshalsItself(t reflect.Type) bool {
	ptr := reflect.PointerTo(t)
	return ptr.Implements(reflect.TypeFor[json.Unmarshaler]()) || ptr.Implements(reflect.TypeFor[encoding.TextUnmarshaler]())
}

func indirect(t reflect.Type) reflect.Type {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return t
}

func TestRequestBodyCannotSetUntaggedFields(t *testing.T) {
	ds := new(mock.Store)
	svc, _ := newTestService(t, ds, nil, nil)
	router := newAPIHandler(t, config.TestConfig(), productionFeatureRoutes(t, svc))

	var checked int
	for _, rt := range router.Routes() {
		if rt.Request == nil {
			continue
		}
		checked++
		for _, field := range bodySettableUntaggedFields(rt.Request) {
			t.Errorf("%v %s: %s.%s has no json, query or url tag, so a JSON request body can set it. "+
				"Tag it `json:\"-\"` if the server sets it, or give it a json or query tag if clients send it.",
				rt.Methods, rt.Path, rt.Request, field)
		}
	}
	require.NotZero(t, checked, "no route recorded its request type")
}

type untaggedFieldsOptions struct {
	ServerSet bool
	Page      int `query:"page,optional"`
}

type untaggedFieldsEmbedded struct {
	EmbeddedServerSet bool
}

type UntaggedFieldsFlag bool

type untaggedFieldsItem struct {
	Name      string `json:"name"`
	ServerSet bool
}

type untaggedFieldsRequest struct {
	ID        uint                  `url:"id"`
	Name      string                `json:"name"`
	Opts      untaggedFieldsOptions `url:"list_options"`
	Internal  bool                  `json:"-"`
	ServerSet bool
	Items     []untaggedFieldsItem `json:"items"`
	When      time.Time            `json:"when"`
	untaggedFieldsEmbedded
	UntaggedFieldsFlag
}

type untaggedFieldsRawBody struct {
	DryRun bool `json:"-" query:"dry_run,optional"`
	json.RawMessage
}

type untaggedFieldsSelfDecoding struct {
	ServerSet bool
}

func (*untaggedFieldsSelfDecoding) DecodeRequest(context.Context, *http.Request) (any, error) {
	return nil, nil
}

type untaggedFieldsBodyDecoding struct {
	ServerSet bool
}

func (*untaggedFieldsBodyDecoding) DecodeBody(context.Context, io.Reader, url.Values, []*x509.Certificate) error {
	return nil
}

func TestBodySettableUntaggedFields(t *testing.T) {
	got := bodySettableUntaggedFields(reflect.TypeFor[untaggedFieldsRequest]())
	slices.Sort(got)
	assert.Equal(t, []string{"Items.ServerSet", "ServerSet", "UntaggedFieldsFlag", "untaggedFieldsEmbedded.EmbeddedServerSet"}, got)
	assert.ElementsMatch(t, got, bodySettableUntaggedFields(reflect.TypeFor[*untaggedFieldsRequest]()))

	assert.Empty(t, bodySettableUntaggedFields(reflect.TypeFor[untaggedFieldsRawBody]()))

	// Registered by value, a pointer-receiver DecodeRequest isn't used, so the body is decoded as JSON.
	assert.Equal(t, []string{"ServerSet"}, bodySettableUntaggedFields(reflect.TypeFor[untaggedFieldsSelfDecoding]()))
	assert.Empty(t, bodySettableUntaggedFields(reflect.TypeFor[*untaggedFieldsSelfDecoding]()))

	assert.Empty(t, bodySettableUntaggedFields(reflect.TypeFor[untaggedFieldsBodyDecoding]()))
}
