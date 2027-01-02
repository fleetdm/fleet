package patch

import (
	"bytes"
	"encoding/json"
	"fmt"
	f "github.com/elimity-com/scim/filter"
	"strings"

	"github.com/elimity-com/scim/schema"
	"github.com/scim2/filter-parser/v2"
)

// Op represents the possible value the operation is to perform.
// Possible values are one of "add", "remove", or "replace".
type Op string

const (
	// OperationAdd is used to add a new attribute value to an existing resource.
	OperationAdd Op = "add"
	// OperationRemove removes the value at the target location specified by the required attribute "path".
	OperationRemove Op = "remove"
	// OperationReplace replaces the value at the target location specified by the "path".
	OperationReplace Op = "replace"
)

// OperationValidator represents a validator to validate PATCH requests.
type OperationValidator struct {
	Op    Op
	Path  *filter.Path
	value interface{}

	schema  schema.Schema
	schemas map[string]schema.Schema

	// passUnknown makes the validator accept a target that the schemas don't define, and return its value as given.
	passUnknown bool
}

// NewValidator creates an OperationValidator based on the given JSON string and reference schemas.
// Returns an error if patchReq is not valid.
func NewValidator(patchReq []byte, s schema.Schema, extensions ...schema.Schema) (OperationValidator, error) {
	return newValidator(patchReq, false, s, extensions...)
}

// NewValidatorPassingUnknown is like NewValidator, but the validator accepts operations on attributes that the
// reference schemas don't define. Validate returns the value of such an operation as given. A sub-attribute or value
// filter on an attribute that is defined is still validated.
func NewValidatorPassingUnknown(patchReq []byte, s schema.Schema, extensions ...schema.Schema) (OperationValidator, error) {
	return newValidator(patchReq, true, s, extensions...)
}

func newValidator(patchReq []byte, passUnknown bool, s schema.Schema, extensions ...schema.Schema) (OperationValidator, error) {
	var operation struct {
		Op    string
		Path  string
		Value interface{}
	}

	d := json.NewDecoder(bytes.NewReader(patchReq))
	d.UseNumber()
	if err := d.Decode(&operation); err != nil {
		return OperationValidator{}, err
	}

	operation.Op = strings.ToLower(operation.Op)

	switch v := operation.Value.(type) {
	// Okta also send the ID on PATCH requests.
	// See: internal/idp_test/testdata/okta/update_group_name.json
	// https://developer.okta.com/docs/reference/scim/scim-20/#update-a-specific-group-name
	case map[string]interface{}:
		var key string
		var found bool
		for k := range v {
			if strings.ToLower(k) == "id" {
				if found {
					return OperationValidator{}, fmt.Errorf("duplicate attributes: %s and %s", k, key)
				}
				found = true
				key = k
			}
		}
		delete(v, key)
	}

	schemas := map[string]schema.Schema{
		s.ID: s,
	}
	for _, e := range extensions {
		schemas[e.ID] = e
	}
	v := OperationValidator{
		Op:    Op(operation.Op),
		value: operation.Value,

		schema:  s,
		schemas: schemas,

		passUnknown: passUnknown,
	}

	if operation.Path != "" {
		validator, err := f.NewPathValidator(operation.Path, s, extensions...)
		if err != nil {
			return OperationValidator{}, err
		}
		p := validator.Path()
		if !v.passes(p.AttributePath) {
			if err := validator.Validate(); err != nil {
				return OperationValidator{}, err
			}
		}
		v.Path = &p
	}
	return v, nil
}

// passes reports whether an operation on the given attribute path skips validation, because the validator passes
// unknown attributes and no reference schema defines this one.
func (v OperationValidator) passes(attrPath filter.AttributePath) bool {
	if !v.passUnknown {
		return false
	}
	refSchema := v.schema
	if uri := attrPath.URI(); uri != "" {
		var ok bool
		if refSchema, ok = v.schemas[uri]; !ok {
			return true
		}
	}
	_, defined := refSchema.Attributes.ContainsAttribute(attrPath.AttributeName)
	return !defined
}

// Validate validates the PATCH operation. Unknown attributes in complex values are ignored. The returned interface
// contains a (sanitised) version of given value based on the attribute it targets. Multi-valued attributes will always
// be returned wrapped in a slice, even if it is just one value that was defined within the operation.
func (v OperationValidator) Validate() (interface{}, error) {
	if v.Path != nil && v.passes(v.Path.AttributePath) {
		switch v.Op {
		case OperationAdd, OperationReplace, OperationRemove:
			return v.value, nil
		}
	}
	switch v.Op {
	case OperationAdd, OperationReplace:
		return v.validateUpdate()
	case OperationRemove:
		return v.validateRemove()
	default:
		return nil, fmt.Errorf("invalid operation Op: %s", v.Op)
	}
}

// getRefAttribute returns the corresponding attribute based on the given attribute path.
//
// e.g.
//   - `userName` would return the `userName` attribute.
//   - `name.givenName` would return the `givenName` attribute.
//   - `ext:employeeNumber` would return the `employeeNumber` attribute from the extension.
func (v OperationValidator) getRefAttribute(attrPath filter.AttributePath) (*schema.CoreAttribute, error) {
	// Get the corresponding schema, this can be the main schema or an extension.
	var refSchema = v.schema
	if uri := attrPath.URI(); uri != "" {
		// It can also be an extension if it has a uri prefix.
		var ok bool
		if refSchema, ok = v.schemas[uri]; !ok {
			return nil, fmt.Errorf("invalid uri prefix: %s", uri)
		}
	}

	// Get the correct attribute corresponding to the given attribute path.
	var (
		refAttr  *schema.CoreAttribute
		attrName = attrPath.AttributeName
	)
	for _, attr := range refSchema.Attributes {
		if strings.EqualFold(attr.Name(), attrName) {
			refAttr = &attr
			break
		}
	}
	if refAttr == nil {
		return nil, fmt.Errorf("could not find attribute %s", v.Path)
	}
	if subAttrName := attrPath.SubAttributeName(); subAttrName != "" {
		refSubAttr, err := v.getRefSubAttribute(refAttr, subAttrName)
		if err != nil {
			return nil, err
		}
		refAttr = refSubAttr
	}
	return refAttr, nil
}

// getRefSubAttribute returns the sub-attribute of the reference attribute that matches the given subAttrName, if none
// are found it will return an error.
func (v OperationValidator) getRefSubAttribute(refAttr *schema.CoreAttribute, subAttrName string) (*schema.CoreAttribute, error) {
	if !refAttr.HasSubAttributes() {
		return nil, fmt.Errorf("the referred attribute has no sub-attributes: %s", v.Path)
	}
	var refSubAttr *schema.CoreAttribute
	for _, attr := range refAttr.SubAttributes() {
		if strings.EqualFold(attr.Name(), subAttrName) {
			refSubAttr = &attr
			break
		}
	}
	if refSubAttr == nil {
		return nil, fmt.Errorf("could not find attribute %s", v.Path)
	}
	return refSubAttr, nil
}

// validateEmptyPath validates paths that don't have a "path" value. In this case the target location is assumed to be
// the resource itself. The "value" parameter contains a set of attributes to be added to the resource.
func (v OperationValidator) validateEmptyPath() (interface{}, error) {
	attributes, ok := v.value.(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("the given value should be a complex attribute if path is empty")
	}

	rootValue := map[string]interface{}{}
	for p, value := range attributes {
		// A key that is the ID of an extension holds that extension's attributes (RFC 7643 Section 3.3).
		if extSchema, ok := v.schemas[p]; ok && v.passUnknown && p != v.schema.ID {
			extAttributes, ok := value.(map[string]interface{})
			if !ok {
				return nil, fmt.Errorf("the value of %s should be a complex attribute", p)
			}
			extValue, err := OperationValidator{
				Op:          v.Op,
				value:       extAttributes,
				schema:      extSchema,
				schemas:     v.schemas,
				passUnknown: v.passUnknown,
			}.validateEmptyPath()
			if err != nil {
				return nil, err
			}
			rootValue[p] = extValue
			continue
		}

		path, err := filter.ParsePath([]byte(p))
		if err != nil {
			return nil, fmt.Errorf("invalid attribute path: %s", p)
		}
		validator := OperationValidator{
			Op:      v.Op,
			Path:    &path,
			value:   value,
			schema:  v.schema,
			schemas: v.schemas,

			passUnknown: v.passUnknown,
		}
		v, err := validator.Validate()
		if err != nil {
			return nil, err
		}
		rootValue[p] = v
	}
	return rootValue, nil
}
