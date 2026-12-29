package service

import (
	"context"
	"crypto/x509"
	"encoding"
	"encoding/base64"
	"encoding/json"
	"fmt"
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

// debugLogSentinel is a value filled into a request field, with the JSON name of the field, the struct that declares it and
// the text it marshals to.
type debugLogSentinel struct {
	owner, name, text string
}

// fillDebugLogSentinels sets every string, *string and []byte reachable from v, through nested and embedded structs,
// pointers, slices and string-keyed maps, to a distinct value, and records each one.
func fillDebugLogSentinels(v reflect.Value, owner, name string, sentinels *[]debugLogSentinel, inProgress map[reflect.Type]bool) {
	t := v.Type()
	if t.Implements(reflect.TypeFor[json.Marshaler]()) || t.Implements(reflect.TypeFor[encoding.TextMarshaler]()) ||
		reflect.PointerTo(t).Implements(reflect.TypeFor[json.Marshaler]()) {
		return
	}
	switch t.Kind() {
	case reflect.String:
		if v.CanSet() {
			text := fmt.Sprintf("sentinel-%04d-end", len(*sentinels))
			v.SetString(text)
			*sentinels = append(*sentinels, debugLogSentinel{owner: owner, name: name, text: text})
		}
	case reflect.Slice:
		if !v.CanSet() {
			return
		}
		if t.Elem().Kind() == reflect.Uint8 {
			raw := fmt.Sprintf("sentinel-%04d-end", len(*sentinels))
			v.SetBytes([]byte(raw))
			text := base64.StdEncoding.EncodeToString([]byte(raw))
			*sentinels = append(*sentinels, debugLogSentinel{owner: owner, name: name, text: text})
			return
		}
		s := reflect.MakeSlice(t, 1, 1)
		fillDebugLogSentinels(s.Index(0), owner, name, sentinels, inProgress)
		v.Set(s)
	case reflect.Pointer:
		if !v.CanSet() || inProgress[t.Elem()] {
			return
		}
		p := reflect.New(t.Elem())
		fillDebugLogSentinels(p.Elem(), owner, name, sentinels, inProgress)
		v.Set(p)
	case reflect.Map:
		if !v.CanSet() || t.Key().Kind() != reflect.String {
			return
		}
		elem := reflect.New(t.Elem()).Elem()
		fillDebugLogSentinels(elem, owner, name, sentinels, inProgress)
		m := reflect.MakeMap(t)
		m.SetMapIndex(reflect.ValueOf("k").Convert(t.Key()), elem)
		v.Set(m)
	case reflect.Struct:
		if inProgress[t] {
			return
		}
		inProgress[t] = true
		defer delete(inProgress, t)
		for i := range t.NumField() {
			f := t.Field(i)
			jsonTag := f.Tag.Get("json")
			if jsonTag == "-" {
				continue
			}
			jsonName, _, _ := strings.Cut(jsonTag, ",")
			if f.Anonymous && jsonName == "" && indirect(f.Type).Kind() == reflect.Struct {
				fillDebugLogSentinels(v.Field(i), owner, name, sentinels, inProgress)
				continue
			}
			if !f.IsExported() {
				continue
			}
			if jsonName == "" {
				jsonName = f.Name
			}
			fillDebugLogSentinels(v.Field(i), t.String(), jsonName, sentinels, inProgress)
		}
	}
}

// debugLogNameLooksSensitive keeps its own word list, apart from the masking's, so a change to those can't also loosen this
// check. It adds the word "key", so every new *_key field gets a decision.
func debugLogNameLooksSensitive(name string) bool {
	for _, word := range debugLogKeyWords(name) {
		switch word {
		case "key", "secret", "password", "passphrase", "token", "pin", "salt", "challenge", "credential", "credentials":
			return true
		}
	}
	return false
}

func TestHostRequestDebugLogMasksSensitiveFields(t *testing.T) {
	ds := new(mock.Store)
	svc, _ := newTestService(t, ds, nil, nil)
	router := newAPIHandler(t, config.TestConfig(), productionFeatureRoutes(t, svc))

	// Routes whose auth middleware logs the request and response bodies for hosts in server_settings.debug_host_ids.
	prefixes := []string{"/api/_version_/fleet/device/", "/api/fleet/orbit/", "/api/osquery/", "/api/v1/osquery/", "/api/fleetd/"}
	hostAuthGetters := []reflect.Type{
		reflect.TypeFor[interface{ deviceAuthToken() string }](),
		reflect.TypeFor[interface{ DeviceAuthToken() string }](),
		reflect.TypeFor[interface{ hostNodeKey() string }](),
		reflect.TypeFor[interface{ HostNodeKey() string }](),
		reflect.TypeFor[interface{ OrbitHostNodeKey() string }](),
	}
	// Fields that look sensitive but are not, by declaring type, with the reason.
	reviewed := map[string]string{
		"fleet.ListOptions.OrderKey":              "the column to sort by",
		"fleet.ListOptions.TestSecondaryOrderKey": "the second column to sort by",
		"fleet.OrbitPostLUKSRequest.key_type":     "which kind of key the host escrowed",
	}

	checked := make(map[string]int)
	for _, rt := range router.Routes() {
		var prefix string
		for _, p := range prefixes {
			if strings.HasPrefix(rt.Path, p) {
				prefix = p
				break
			}
		}
		if prefix == "" {
			if rt.Request != nil {
				for _, getter := range hostAuthGetters {
					assert.Falsef(t, reflect.PointerTo(indirect(rt.Request)).Implements(getter),
						"%v %s authenticates a host with %v but is outside %v, so this test does not check it", rt.Methods, rt.Path,
						getter, prefixes)
				}
			}
			continue
		}
		if !assert.NotNilf(t, rt.Request, "%v %s does not record its request type", rt.Methods, rt.Path) {
			continue
		}
		checked[prefix]++

		request := reflect.New(indirect(rt.Request))
		var sentinels []debugLogSentinel
		fillDebugLogSentinels(request.Elem(), "", "", &sentinels, make(map[reflect.Type]bool))
		got, err := marshalForDebugLog(t.Context(), request.Interface())
		require.NoErrorf(t, err, "%v %s", rt.Methods, rt.Path)
		for _, s := range sentinels {
			if !debugLogNameLooksSensitive(s.name) || reviewed[s.owner+"."+s.name] != "" {
				continue
			}
			assert.NotContainsf(t, string(got), s.text, "%v %s: %s.%s looks sensitive and is written to debug logs as is. Add it "+
				"to debugLogSensitiveKeys or debugLogSensitiveWords, or to this test's reviewed fields with the reason.",
				rt.Methods, rt.Path, s.owner, s.name)
		}
	}
	for _, p := range prefixes {
		assert.NotZerof(t, checked[p], "no route under %s", p)
	}
}
