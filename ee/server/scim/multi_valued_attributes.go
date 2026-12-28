package scim

import (
	"context"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/elimity-com/scim"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/scim2/filter-parser/v2"
)

// multiValuedCoreAttributes are the multi-valued attributes of the core User schema that Fleet collects. Each of
// their values is an object with a type ("work", "home"), and Fleet stores one custom attribute per type and
// sub-attribute, named like "addresses_home_country". The "value" sub-attribute is left out of the name:
// "phoneNumbers_work". Emails and groups are not here because Fleet has fields for them.
var multiValuedCoreAttributes = []string{
	"addresses", "phoneNumbers", "ims", "photos", "entitlements", "roles", "x509Certificates",
}

// multiValuedSubAttributesNotCollected describe a value more than they are data about the user.
var multiValuedSubAttributesNotCollected = []string{typeAttr, "primary", "display", "$ref"}

// The parts of a name are joined with "_", so they can't contain it for the name to be read back.
var (
	multiValuedTypeRegexp         = regexp.MustCompile(`^[A-Za-z0-9-]+$`)
	multiValuedSubAttributeRegexp = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9-]*$`)
)

// multiValuedCoreAttribute returns the attribute in its standard case.
func multiValuedCoreAttribute(name string) (string, bool) {
	i := slices.IndexFunc(multiValuedCoreAttributes, func(known string) bool { return strings.EqualFold(known, name) })
	if i < 0 {
		return "", false
	}
	return multiValuedCoreAttributes[i], true
}

func multiValuedAttributeName(attribute, valueType, subAttribute string) (string, bool) {
	if !multiValuedTypeRegexp.MatchString(valueType) || !multiValuedSubAttributeRegexp.MatchString(subAttribute) ||
		slices.ContainsFunc(multiValuedSubAttributesNotCollected, func(s string) bool { return strings.EqualFold(s, subAttribute) }) {
		return "", false
	}
	if strings.EqualFold(subAttribute, valueAttr) {
		return attribute + "_" + valueType, true
	}
	return attribute + "_" + valueType + "_" + subAttribute, true
}

func parseMultiValuedAttributeName(name string) (attribute, valueType, subAttribute string, ok bool) {
	parts := strings.Split(name, "_")
	if len(parts) != 2 && len(parts) != 3 {
		return "", "", "", false
	}
	if attribute, ok = multiValuedCoreAttribute(parts[0]); !ok {
		return "", "", "", false
	}
	subAttribute = valueAttr
	if len(parts) == 3 {
		subAttribute = parts[2]
	}
	if _, ok := multiValuedAttributeName(attribute, parts[1], subAttribute); !ok {
		return "", "", "", false
	}
	return attribute, parts[1], subAttribute, true
}

// multiValuedCustomAttributes returns the custom attributes for the values of a multi-valued attribute, and false
// if v is not a list of values. A value without a type is skipped, since nothing would tell it from the others, and
// of two values of the same type the first one is kept.
func multiValuedCustomAttributes(attribute string, v any) ([]fleet.ScimUserCustomAttribute, bool) {
	if v == nil {
		return nil, true
	}
	values, ok := v.([]any)
	if !ok {
		return nil, false
	}
	var custom []fleet.ScimUserCustomAttribute
	var types []string
	for _, element := range values {
		value, ok := element.(map[string]any)
		if !ok {
			return nil, false
		}
		valueType := ""
		for k, sub := range value {
			if strings.EqualFold(k, typeAttr) {
				valueType, _ = sub.(string)
			}
		}
		if slices.ContainsFunc(types, func(seen string) bool { return strings.EqualFold(seen, valueType) }) {
			continue
		}
		types = append(types, valueType)
		custom = append(custom, multiValuedCustomAttributesOfValue(attribute, valueType, value)...)
	}
	return custom, true
}

func multiValuedCustomAttributesOfValue(attribute, valueType string, value map[string]any) []fleet.ScimUserCustomAttribute {
	var custom []fleet.ScimUserCustomAttribute
	// In order, so that the result doesn't depend on the order of the map.
	for _, subAttribute := range slices.Sorted(maps.Keys(value)) {
		name, ok := multiValuedAttributeName(attribute, valueType, subAttribute)
		if !ok || slices.ContainsFunc(custom, func(attr fleet.ScimUserCustomAttribute) bool { return strings.EqualFold(attr.Name, name) }) {
			continue
		}
		if s, ok := scalarString(value[subAttribute]); ok && s != "" {
			custom = append(custom, fleet.ScimUserCustomAttribute{Name: name, Value: s})
		}
	}
	return custom
}

// applyMultiValued applies an operation on one of multiValuedCoreAttributes, and reports whether it was in a form
// Fleet collects.
func (p *customAttributesPatch) applyMultiValued(ctx context.Context, op, attribute string, path filter.Path, v any) bool {
	unsupported := func() bool {
		p.u.logger.InfoContext(ctx, "unsupported multi-valued attribute patch", "path", path.String())
		return false
	}
	subAttribute := path.AttributePath.SubAttributeName()
	if subAttribute == "" {
		subAttribute = path.SubAttributeName()
	}

	// The whole attribute.
	if path.ValueExpression == nil {
		if subAttribute != "" {
			return unsupported()
		}
		if op == scim.PatchOperationRemove || v == nil {
			p.removeMultiValued(attribute, "")
			return true
		}
		if value, ok := v.(map[string]any); ok {
			v = []any{value}
		}
		custom, ok := multiValuedCustomAttributes(attribute, v)
		if !ok {
			return unsupported()
		}
		removed := false
		if op == scim.PatchOperationReplace {
			removed = p.removeMultiValued(attribute, "")
		}
		for _, attr := range custom {
			p.set("", attr.Name, attr.Value)
		}
		// Values without a type leave nothing to store.
		return removed || len(custom) > 0
	}

	// The value of one type, as in addresses[type eq "work"], or one of its sub-attributes.
	expression, ok := path.ValueExpression.(*filter.AttributeExpression)
	if !ok || !strings.EqualFold(expression.AttributePath.String(), typeAttr) || expression.Operator != filter.EQ {
		return unsupported()
	}
	valueType, ok := expression.CompareValue.(string)
	if !ok || !multiValuedTypeRegexp.MatchString(valueType) {
		return unsupported()
	}
	if subAttribute != "" {
		name, ok := multiValuedAttributeName(attribute, valueType, subAttribute)
		if !ok {
			return unsupported()
		}
		value := ""
		if op != scim.PatchOperationRemove && v != nil {
			if value, ok = scalarString(v); !ok {
				return unsupported()
			}
		}
		p.set("", name, value)
		return true
	}
	if op == scim.PatchOperationRemove || v == nil {
		p.removeMultiValued(attribute, valueType)
		return true
	}
	value, ok := v.(map[string]any)
	if !ok {
		return unsupported()
	}
	if op == scim.PatchOperationReplace {
		p.removeMultiValued(attribute, valueType)
	}
	for _, attr := range multiValuedCustomAttributesOfValue(attribute, valueType, value) {
		p.set("", attr.Name, attr.Value)
	}
	return true
}

// removeMultiValued removes what is stored for a multi-valued attribute, for every type if valueType is empty, and
// reports whether there was anything to remove.
func (p *customAttributesPatch) removeMultiValued(attribute, valueType string) bool {
	before := len(p.user.CustomAttributes)
	p.user.CustomAttributes = slices.DeleteFunc(p.user.CustomAttributes, func(attr fleet.ScimUserCustomAttribute) bool {
		if attr.SchemaURN != "" {
			return false
		}
		storedAttribute, storedType, _, ok := parseMultiValuedAttributeName(attr.Name)
		return ok && storedAttribute == attribute && (valueType == "" || strings.EqualFold(storedType, valueType))
	})
	return len(p.user.CustomAttributes) < before
}

// addMultiValuedToResource adds a stored sub-attribute to the response, in the value of its type.
func addMultiValuedToResource(attributes scim.ResourceAttributes, attribute, valueType, subAttribute, value string) {
	values, ok := attributes[attribute].([]map[string]any)
	if _, taken := attributes[attribute]; taken && !ok {
		return
	}
	i := slices.IndexFunc(values, func(v map[string]any) bool {
		storedType, _ := v[typeAttr].(string)
		return strings.EqualFold(storedType, valueType)
	})
	if i < 0 {
		values = append(values, map[string]any{typeAttr: valueType})
		i = len(values) - 1
	}
	values[i][subAttribute] = value
	attributes[attribute] = values
}
