package service

import (
	"context"
	"crypto/x509"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"testing"

	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/mock"
	"github.com/fleetdm/fleet/v4/server/platform/endpointer"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// bodySettableUntaggedFields returns the exported fields of a request type that have no json, query or url tag. The decoder
// unmarshals any JSON body into the request, whatever the method, and encoding/json matches such a field by its Go name, so a
// client can set fields the server is meant to fill in, like a license flag.
func bodySettableUntaggedFields(request reflect.Type) []string {
	for request.Kind() == reflect.Pointer {
		request = request.Elem()
	}
	ptr := reflect.PointerTo(request)
	// Most self-decoding types read multipart, XML or plist bodies, so they're skipped; the few that JSON-decode into
	// themselves (e.g. getClientConfigRequest) aren't covered.
	if ptr.Implements(reflect.TypeFor[endpointer.RequestDecoder]()) || ptr.Implements(reflect.TypeFor[bodyDecoder]()) {
		return nil
	}

	var found []string
	var walk func(t reflect.Type, prefix string)
	walk = func(t reflect.Type, prefix string) {
		for t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		if t.Kind() != reflect.Struct {
			return
		}
		for f := range t.Fields() {
			jsonTag, hasJSON := f.Tag.Lookup("json")
			if jsonTag == "-" {
				continue
			}
			// encoding/json promotes the fields of an embedded struct unless the json tag names it.
			if f.Anonymous && (!hasJSON || jsonTag == "" || jsonTag[0] == ',') {
				walk(f.Type, prefix+f.Name+".")
				continue
			}
			if !f.IsExported() {
				continue
			}
			_, hasQuery := f.Tag.Lookup("query")
			_, hasURL := f.Tag.Lookup("url")
			if !hasJSON && !hasQuery && !hasURL {
				found = append(found, prefix+f.Name)
			}
		}
	}
	walk(request, "")
	return found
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

type untaggedFieldsRequest struct {
	ID        uint                  `url:"id"`
	Name      string                `json:"name"`
	Opts      untaggedFieldsOptions `url:"list_options"`
	Internal  bool                  `json:"-"`
	ServerSet bool
	untaggedFieldsEmbedded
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
	assert.Equal(t, []string{"ServerSet", "untaggedFieldsEmbedded.EmbeddedServerSet"}, got)

	assert.Equal(t, got, bodySettableUntaggedFields(reflect.TypeFor[*untaggedFieldsRequest]()))
	assert.Empty(t, bodySettableUntaggedFields(reflect.TypeFor[untaggedFieldsSelfDecoding]()))
	assert.Empty(t, bodySettableUntaggedFields(reflect.TypeFor[untaggedFieldsBodyDecoding]()))
}
