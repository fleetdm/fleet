package scim

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/elimity-com/scim/schema"
)

const (
	passEnterpriseURN = "urn:ietf:params:scim:schemas:extension:enterprise:2.0:User"
	passCustomURN     = "urn:ietf:params:scim:schemas:extension:CustomExtensionName:2.0:User"
)

func passUnknownResourceType(pass bool) ResourceType {
	return ResourceType{
		Name:     "User",
		Endpoint: "/Users",
		Schema: schema.Schema{
			ID: schema.UserSchema,
			Attributes: []schema.CoreAttribute{
				schema.SimpleCoreAttribute(schema.SimpleStringParams(schema.StringParams{Name: "userName", Required: true})),
				schema.SimpleCoreAttribute(schema.SimpleBooleanParams(schema.BooleanParams{Name: "active"})),
				schema.ComplexCoreAttribute(schema.ComplexParams{
					Name: "name",
					SubAttributes: []schema.SimpleParams{
						schema.SimpleStringParams(schema.StringParams{Name: "givenName"}),
					},
				}),
				schema.ComplexCoreAttribute(schema.ComplexParams{
					Name:        "emails",
					MultiValued: true,
					SubAttributes: []schema.SimpleParams{
						schema.SimpleStringParams(schema.StringParams{Name: "value"}),
						schema.SimpleStringParams(schema.StringParams{Name: "type"}),
					},
				}),
			},
		},
		SchemaExtensions: []SchemaExtension{{Schema: schema.Schema{
			ID: passEnterpriseURN,
			Attributes: []schema.CoreAttribute{
				schema.SimpleCoreAttribute(schema.SimpleStringParams(schema.StringParams{Name: "department"})),
			},
		}}},
		PassUnknownAttributes: pass,
	}
}

func passUnknownPatch(t *testing.T, resourceType ResourceType, operations string) ([]PatchOperation, bool) {
	t.Helper()
	body := `{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[` + operations + `]}`
	ops, scimErr := resourceType.validatePatch(httptest.NewRequest(http.MethodPatch, "/Users/1", strings.NewReader(body)))
	return ops, scimErr == nil
}

func TestPassUnknownAttributesValidate(t *testing.T) {
	body := `{
		"schemas": ["` + schema.UserSchema + `", "` + passEnterpriseURN + `", "` + passCustomURN + `"],
		"id": "client-id",
		"meta": {"resourceType": "User"},
		"externalId": "ext-1",
		"userName": "user@example.com",
		"name": {"givenName": "Ada", "middleName": "M"},
		"title": "Engineer",
		"phoneNumbers": [{"value": "555", "type": "work"}],
		"` + passEnterpriseURN + `": {"department": "Eng", "costCenter": 4410, "manager": "boss-id"},
		"` + strings.ToLower(passEnterpriseURN) + `": {"department": "wrong case"},
		"` + passCustomURN + `": {"badgeId": "B-1", "floor": 3}
	}`

	t.Run("dropped by default", func(t *testing.T) {
		got, scimErr := passUnknownResourceType(false).validate([]byte(body))
		if scimErr != nil {
			t.Fatal(scimErr)
		}
		want := ResourceAttributes{
			"externalId":      "ext-1",
			"userName":        "user@example.com",
			"name":            map[string]interface{}{"givenName": "Ada"},
			passEnterpriseURN: map[string]interface{}{"department": "Eng"},
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("got %#v, want %#v", got, want)
		}
	})

	t.Run("passed", func(t *testing.T) {
		got, scimErr := passUnknownResourceType(true).validate([]byte(body))
		if scimErr != nil {
			t.Fatal(scimErr)
		}
		want := ResourceAttributes{
			"externalId": "ext-1",
			"userName":   "user@example.com",
			// Unknown sub-attributes of a known attribute are still dropped.
			"name":  map[string]interface{}{"givenName": "Ada"},
			"title": "Engineer",
			"phoneNumbers": []interface{}{
				map[string]interface{}{"value": "555", "type": "work"},
			},
			passEnterpriseURN: map[string]interface{}{
				"department": "Eng",
				"costCenter": json.Number("4410"),
				"manager":    "boss-id",
			},
			strings.ToLower(passEnterpriseURN): map[string]interface{}{"department": "wrong case"},
			passCustomURN: map[string]interface{}{
				"badgeId": "B-1",
				"floor":   json.Number("3"),
			},
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("got %#v, want %#v", got, want)
		}
	})

	t.Run("known attributes are still validated", func(t *testing.T) {
		for _, body := range []string{
			`{"title": "no userName"}`,
			`{"userName": "u", "active": "not a boolean"}`,
			`{"userName": "u", "` + passEnterpriseURN + `": {"department": 1}}`,
			`{"userName": "u", "` + passEnterpriseURN + `": "not an object"}`,
		} {
			if _, scimErr := passUnknownResourceType(true).validate([]byte(body)); scimErr == nil {
				t.Errorf("expected an error for %s", body)
			}
		}
	})
}

func TestPassUnknownAttributesValidatePatch(t *testing.T) {
	strict, passing := passUnknownResourceType(false), passUnknownResourceType(true)

	t.Run("operations with a path", func(t *testing.T) {
		for _, tc := range []struct {
			name      string
			operation string
			wantPath  string
			wantValue interface{}
		}{
			{
				name:      "custom extension",
				operation: `{"op":"Add","path":"` + passCustomURN + `:badgeId","value":"B-2"}`,
				wantPath:  passCustomURN + ":badgeId",
				wantValue: "B-2",
			},
			{
				name:      "extension with a short URN",
				operation: `{"op":"replace","path":"urn:okta:custom:1.0:user:badge_id","value":7}`,
				wantPath:  "urn:okta:custom:1.0:user:badge_id",
				wantValue: json.Number("7"),
			},
			{
				name:      "unknown attribute of a known extension, complex value sent as a string",
				operation: `{"op":"add","path":"` + passEnterpriseURN + `:manager","value":"boss-id"}`,
				wantPath:  passEnterpriseURN + ":manager",
				wantValue: "boss-id",
			},
			{
				name:      "sub-attribute of an unknown attribute",
				operation: `{"op":"add","path":"` + passEnterpriseURN + `:manager.displayName","value":"Boss"}`,
				wantPath:  passEnterpriseURN + ":manager.displayName",
				wantValue: "Boss",
			},
			{
				name:      "core attribute",
				operation: `{"op":"replace","path":"title","value":"Boss"}`,
				wantPath:  "title",
				wantValue: "Boss",
			},
			{
				name:      "value filter on an unknown attribute",
				operation: `{"op":"replace","path":"phoneNumbers[type eq \"work\"].value","value":"555"}`,
				wantPath:  `phoneNumbers[type eq "work"].value`,
				wantValue: "555",
			},
			{
				name:      "remove",
				operation: `{"op":"Remove","path":"` + passCustomURN + `:badgeId"}`,
				wantPath:  passCustomURN + ":badgeId",
			},
			{
				name:      "replace with null",
				operation: `{"op":"replace","path":"title","value":null}`,
				wantPath:  "title",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				if _, ok := passUnknownPatch(t, strict, tc.operation); ok {
					t.Error("expected the operation to be rejected by default")
				}
				// A known operation next to it is validated as usual.
				ops, ok := passUnknownPatch(t, passing, `{"op":"replace","path":"active","value":false},`+tc.operation)
				if !ok {
					t.Fatal("expected the operation to be accepted")
				}
				if len(ops) != 2 {
					t.Fatalf("got %d operations, want 2", len(ops))
				}
				if ops[0].Path.String() != "active" || ops[0].Value != false {
					t.Errorf("unexpected known operation: %#v", ops[0])
				}
				if got := ops[1].Path.String(); got != tc.wantPath {
					t.Errorf("got path %q, want %q", got, tc.wantPath)
				}
				if !reflect.DeepEqual(ops[1].Value, tc.wantValue) {
					t.Errorf("got value %#v, want %#v", ops[1].Value, tc.wantValue)
				}
			})
		}
	})

	t.Run("operations without a path", func(t *testing.T) {
		const operation = `{"op":"replace","value":{
			"active": false,
			"title": "Boss",
			"` + passEnterpriseURN + `:department": "Eng",
			"` + passEnterpriseURN + `:costCenter": "4410",
			"` + passCustomURN + `:badgeId": "B-2",
			"` + passCustomURN + `": {"floor": 3},
			"` + passEnterpriseURN + `": {"department": "Ops", "manager": {"value": "boss-id"}}
		}}`
		if _, ok := passUnknownPatch(t, strict, operation); ok {
			t.Error("expected the operation to be rejected by default")
		}
		ops, ok := passUnknownPatch(t, passing, operation)
		if !ok {
			t.Fatal("expected the operation to be accepted")
		}
		if len(ops) != 1 || ops[0].Path != nil {
			t.Fatalf("unexpected operations: %#v", ops)
		}
		want := map[string]interface{}{
			"active":                          false,
			"title":                           "Boss",
			passEnterpriseURN + ":department": "Eng",
			passEnterpriseURN + ":costCenter": "4410",
			passCustomURN + ":badgeId":        "B-2",
			passCustomURN:                     map[string]interface{}{"floor": json.Number("3")},
			passEnterpriseURN: map[string]interface{}{
				"department": "Ops",
				"manager":    map[string]interface{}{"value": "boss-id"},
			},
		}
		if !reflect.DeepEqual(ops[0].Value, want) {
			t.Errorf("got %#v, want %#v", ops[0].Value, want)
		}
	})

	t.Run("still rejected", func(t *testing.T) {
		for name, operation := range map[string]string{
			"wrong type for a known attribute":            `{"op":"replace","path":"active","value":"nope"}`,
			"wrong type for a known extension attribute":  `{"op":"replace","path":"` + passEnterpriseURN + `:department","value":1}`,
			"unknown sub-attribute of a known attribute":  `{"op":"replace","path":"name.middleName","value":"M"}`,
			"wrong type in an extension without a path":   `{"op":"replace","value":{"` + passEnterpriseURN + `":{"department":1}}}`,
			"extension without a path that isn't complex": `{"op":"replace","value":{"` + passEnterpriseURN + `":"Eng"}}`,
			"remove without a path":                       `{"op":"remove"}`,
			"unknown op on an unknown attribute":          `{"op":"move","path":"title","value":"Boss"}`,
			"malformed path":                              `{"op":"replace","path":"title[","value":"Boss"}`,
			"no operations":                               ``,
		} {
			if _, ok := passUnknownPatch(t, passing, operation); ok {
				t.Errorf("%s: expected the operation to be rejected", name)
			}
		}
	})
}

func TestResourceResponseSchemas(t *testing.T) {
	resourceType := passUnknownResourceType(true)

	got := Resource{ID: "1"}.response(resourceType)["schemas"]
	if want := []string{schema.UserSchema, passEnterpriseURN}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}

	resource := Resource{
		ID:         "1",
		Schemas:    []string{schema.UserSchema, passCustomURN},
		Attributes: ResourceAttributes{passCustomURN: map[string]interface{}{"badgeId": "B-1"}, "title": "Engineer"},
	}
	raw, err := json.Marshal(resource.response(resourceType))
	if err != nil {
		t.Fatal(err)
	}
	var response map[string]interface{}
	if err := json.Unmarshal(raw, &response); err != nil {
		t.Fatal(err)
	}
	if want := []interface{}{schema.UserSchema, passCustomURN}; !reflect.DeepEqual(response["schemas"], want) {
		t.Errorf("got %v, want %v", response["schemas"], want)
	}
	if want := map[string]interface{}{"badgeId": "B-1"}; !reflect.DeepEqual(response[passCustomURN], want) {
		t.Errorf("got %v, want %v", response[passCustomURN], want)
	}
	if response["title"] != "Engineer" {
		t.Errorf("got %v, want Engineer", response["title"])
	}
}
