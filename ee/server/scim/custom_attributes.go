package scim

import (
	"cmp"
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/elimity-com/scim"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/scim2/filter-parser/v2"
)

const (
	managerAttr  = "manager"
	passwordAttr = "password"
)

// coreAttributesNeverCustom are the attributes of the core User schema that are never collected as custom
// attributes: the ones Fleet has fields for and the ones the server sets.
var coreAttributesNeverCustom = []string{
	userNameAttr, nameAttr, emailsAttr, activeAttr, groupsAttr, externalIdAttr, "id", "meta", "schemas",
}

func isSchemaURN(s string) bool {
	return len(s) > 4 && strings.EqualFold(s[:4], "urn:")
}

// normalizeSchemaURN returns the schema as Fleet stores it: empty for the core User schema, and the enterprise
// extension in its canonical case, because IdP admins type these by hand. It returns false for a schema that is
// not a URN, which the path parser accepts ("userName:x").
func normalizeSchemaURN(schemaURN string) (string, bool) {
	switch {
	case schemaURN == "" || strings.EqualFold(schemaURN, userSchemaID):
		return "", true
	case strings.EqualFold(schemaURN, extensionEnterpriseUserAttributes):
		return extensionEnterpriseUserAttributes, true
	}
	return schemaURN, isSchemaURN(schemaURN)
}

func isEnterpriseManager(schemaURN, name string) bool {
	return schemaURN == extensionEnterpriseUserAttributes && strings.EqualFold(name, managerAttr)
}

func isEnterpriseDepartment(schemaURN, name string) bool {
	return schemaURN == extensionEnterpriseUserAttributes && strings.EqualFold(name, departmentAttr)
}

// attributeNameRegexp is the ATTRNAME rule of RFC 7643 section 2.1.
var attributeNameRegexp = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]*$`)

// isCustomAttribute reports whether Fleet collects the attribute as a custom one. schemaURN is a normalized one.
func isCustomAttribute(schemaURN, name string) bool {
	switch {
	case strings.EqualFold(name, passwordAttr) || !attributeNameRegexp.MatchString(name):
		return false
	case schemaURN == "":
		return !slices.ContainsFunc(coreAttributesNeverCustom, func(known string) bool { return strings.EqualFold(known, name) })
	}
	return !isEnterpriseDepartment(schemaURN, name)
}

// redactPasswords removes passwords from the operations, so that they can't end up in an error or a log that
// describes an operation.
func redactPasswords(operations []scim.PatchOperation) {
	var redact func(v any)
	redact = func(v any) {
		switch v := v.(type) {
		case map[string]any:
			for k, member := range v {
				if path, err := filter.ParsePath([]byte(k)); strings.EqualFold(k, passwordAttr) ||
					(err == nil && strings.EqualFold(path.AttributePath.AttributeName, passwordAttr)) {
					delete(v, k)
					continue
				}
				redact(member)
			}
		case []any:
			for _, element := range v {
				redact(element)
			}
		}
	}
	for i, op := range operations {
		if op.Path != nil && strings.EqualFold(op.Path.AttributePath.AttributeName, passwordAttr) {
			operations[i].Value = nil
			continue
		}
		redact(op.Value)
	}
}

func scalarString(v any) (string, bool) {
	switch v := v.(type) {
	case string:
		return v, true
	case bool:
		return strconv.FormatBool(v), true
	case json.Number:
		return v.String(), true
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64), true
	}
	return "", false
}

// customAttributeValue returns what Fleet stores for the value an IdP sent, and false if it doesn't store such a
// value. An empty string means the attribute is unset.
func customAttributeValue(schemaURN, name string, v any) (string, bool) {
	switch v := v.(type) {
	case nil:
		return "", true
	case []any:
		// The multi-valued attributes of the core schema that Fleet collects are handled before this, see
		// multiValuedCoreAttributes.
		if schemaURN == "" {
			return "", false
		}
		values := make([]string, 0, len(v))
		for _, element := range v {
			value, ok := scalarString(element)
			if !ok {
				return "", false
			}
			values = append(values, value)
		}
		return strings.Join(values, ","), true
	case map[string]any:
		if !isEnterpriseManager(schemaURN, name) {
			return "", false
		}
		var displayName, value string
		for k, sub := range v {
			s, _ := sub.(string)
			switch {
			case strings.EqualFold(k, displayNameAttr):
				displayName = s
			case strings.EqualFold(k, valueAttr):
				value = s
			}
		}
		return cmp.Or(displayName, value), true
	}
	return scalarString(v)
}

// customAttributesFromResource collects the custom attributes of a user sent in a POST or PUT.
func (u *UserHandler) customAttributesFromResource(
	ctx context.Context, userName string, attributes scim.ResourceAttributes,
) []fleet.ScimUserCustomAttribute {
	var custom []fleet.ScimUserCustomAttribute
	add := func(schemaURN, name string, v any) {
		schemaURN, ok := normalizeSchemaURN(schemaURN)
		if !ok || !isCustomAttribute(schemaURN, name) {
			return
		}
		if attribute, ok := multiValuedCoreAttribute(name); ok && schemaURN == "" {
			values, ok := multiValuedCustomAttributes(attribute, v)
			if !ok {
				u.logger.InfoContext(ctx, "unsupported multi-valued attribute value", userNameAttr, userName, "attribute", name)
			}
			custom = append(custom, values...)
			return
		}
		value, ok := customAttributeValue(schemaURN, name, v)
		if !ok {
			u.logger.InfoContext(ctx, "unsupported custom attribute value",
				userNameAttr, userName, "schema", schemaURN, "attribute", name)
			return
		}
		custom = append(custom, fleet.ScimUserCustomAttribute{SchemaURN: schemaURN, Name: name, Value: value})
	}
	for k, v := range attributes {
		if !isSchemaURN(k) {
			add("", k, v)
			continue
		}
		members, ok := v.(map[string]any)
		if !ok {
			u.logger.InfoContext(ctx, "unsupported schema extension value", userNameAttr, userName, "schema", k)
			continue
		}
		for name, member := range members {
			add(k, name, member)
		}
	}
	// Only one attribute is stored per name, so the order decides which one when two schemas use the same name.
	slices.SortFunc(custom, func(a, b fleet.ScimUserCustomAttribute) int {
		return cmp.Or(cmp.Compare(a.SchemaURN, b.SchemaURN), cmp.Compare(a.Name, b.Name), cmp.Compare(a.Value, b.Value))
	})
	return custom
}

// customAttributesPatch applies the operations of one PATCH request on custom attributes to the user.
type customAttributesPatch struct {
	u    *UserHandler
	user *fleet.ScimUser
	// managerDisplayNameSet is set once the request has set the manager from its displayName, which is preferred
	// over its value whatever the order of the operations.
	managerDisplayNameSet bool
}

// applyPath applies an operation that has a path, and reports whether it targeted a custom attribute or, in a
// form the handler doesn't match itself, the department.
func (p *customAttributesPatch) applyPath(ctx context.Context, op string, path filter.Path, v any) (bool, error) {
	if schemaURN, ok := normalizeSchemaURN(path.AttributePath.URI()); ok && schemaURN == "" {
		if attribute, ok := multiValuedCoreAttribute(path.AttributePath.AttributeName); ok {
			return p.applyMultiValued(ctx, op, attribute, path, v), nil
		}
	}
	// A value filter targets a multi-valued attribute.
	if path.ValueExpression != nil {
		return false, nil
	}
	subAttribute := path.AttributePath.SubAttributeName()
	if subAttribute == "" {
		subAttribute = path.SubAttributeName()
	}

	// The parser reads a path that is only a schema as an attribute named by the last segment of the schema. Such
	// a path is for the attributes of that schema, sent as an object.
	if whole := path.AttributePath.String(); subAttribute == "" && p.isSchema(whole) {
		members, ok := v.(map[string]any)
		if !ok {
			p.u.logger.InfoContext(ctx, "unsupported value for a schema in a patch", "schema", whole)
			return false, nil
		}
		recognized := false
		for name, member := range members {
			ok, err := p.apply(ctx, op, whole, name, "", member)
			if err != nil {
				return false, err
			}
			recognized = recognized || ok
		}
		return recognized, nil
	}

	return p.apply(ctx, op, path.AttributePath.URI(), path.AttributePath.AttributeName, subAttribute, v)
}

// isSchema reports whether a path or key names a whole schema and not one of its attributes. Fleet has no list of
// the IdP's schemas, so it relies on the schemas of a User ending in ":User", as the standard ones do.
func isSchema(s string) bool {
	const suffix = ":User"
	return isSchemaURN(s) && len(s) > len(suffix) && strings.EqualFold(s[len(s)-len(suffix):], suffix)
}

// isSchema is isSchema that also knows the schemas the user already has attributes of, whatever they end in.
func (p *customAttributesPatch) isSchema(s string) bool {
	return isSchema(s) || slices.ContainsFunc(p.user.CustomAttributes, func(attr fleet.ScimUserCustomAttribute) bool {
		return strings.EqualFold(attr.SchemaURN, s)
	})
}

// applyKey applies one member of the value of an operation that has no path. See applyPath.
func (p *customAttributesPatch) applyKey(ctx context.Context, op string, key string, v any) (bool, error) {
	path, err := filter.ParsePath([]byte(key))
	if err != nil {
		return false, nil //nolint:nilerr // not a path, so not something Fleet collects
	}
	return p.applyPath(ctx, op, path, v)
}

func (p *customAttributesPatch) apply(ctx context.Context, op, schemaURN, name, subAttribute string, v any) (bool, error) {
	unsupported := func() (bool, error) {
		p.u.logger.InfoContext(ctx, "unsupported custom attribute patch",
			"schema", schemaURN, "attribute", name, "sub_attribute", subAttribute)
		return false, nil
	}
	schemaURN, ok := normalizeSchemaURN(schemaURN)
	if !ok {
		return unsupported()
	}
	if isEnterpriseDepartment(schemaURN, name) && subAttribute == "" {
		return true, p.u.patchDepartment(ctx, op, v, p.user)
	}
	if attribute, ok := multiValuedCoreAttribute(name); ok && schemaURN == "" {
		path := filter.Path{AttributePath: filter.AttributePath{AttributeName: name}}
		if subAttribute != "" {
			path.SubAttribute = &subAttribute
		}
		return p.applyMultiValued(ctx, op, attribute, path, v), nil
	}
	if !isCustomAttribute(schemaURN, name) {
		return false, nil
	}

	var value string
	if op != scim.PatchOperationRemove {
		if value, ok = customAttributeValue(schemaURN, name, v); !ok {
			return unsupported()
		}
	}
	if subAttribute == "" && value == "" && isEnterpriseManager(schemaURN, name) {
		// The display name set earlier in the request went with the manager.
		p.managerDisplayNameSet = false
	}
	if subAttribute != "" {
		switch {
		case !isEnterpriseManager(schemaURN, name):
			return unsupported()
		case strings.EqualFold(subAttribute, displayNameAttr):
			// Without a display name the manager is still known by its value.
			if value == "" {
				return true, nil
			}
			p.managerDisplayNameSet = true
		case strings.EqualFold(subAttribute, valueAttr):
			if p.managerDisplayNameSet {
				return true, nil
			}
		default:
			return unsupported()
		}
	}

	p.set(schemaURN, name, value)
	return true, nil
}

// set stores the value of a custom attribute, and removes the attribute if the value is empty.
func (p *customAttributesPatch) set(schemaURN, name, value string) {
	i := slices.IndexFunc(p.user.CustomAttributes, func(attr fleet.ScimUserCustomAttribute) bool {
		return strings.EqualFold(attr.Name, name)
	})
	switch {
	case value == "":
		// Another schema's attribute of the same name is not this one.
		if i >= 0 && p.user.CustomAttributes[i].SchemaURN == schemaURN {
			p.user.CustomAttributes = slices.Delete(p.user.CustomAttributes, i, i+1)
		}
	case i >= 0:
		p.user.CustomAttributes[i].SchemaURN = schemaURN
		p.user.CustomAttributes[i].Value = value
	default:
		p.user.CustomAttributes = append(p.user.CustomAttributes,
			fleet.ScimUserCustomAttribute{SchemaURN: schemaURN, Name: name, Value: value})
	}
}

// addCustomAttributesToResource adds the custom attributes to the response under the schema they were sent in, and
// returns the schemas of the response. The manager is left out: Fleet keeps one string for it, not the object it is
// in the enterprise schema.
func addCustomAttributesToResource(attributes scim.ResourceAttributes, custom []fleet.ScimUserCustomAttribute) []string {
	schemas := []string{userSchemaID, extensionEnterpriseUserAttributes}
	for _, attr := range custom {
		if isEnterpriseManager(attr.SchemaURN, attr.Name) {
			continue
		}
		if attribute, valueType, subAttribute, ok := parseMultiValuedAttributeName(attr.Name); ok && attr.SchemaURN == "" {
			addMultiValuedToResource(attributes, attribute, valueType, subAttribute, attr.Value)
			continue
		}
		if attr.SchemaURN == "" {
			if _, taken := attributes[attr.Name]; !taken {
				attributes[attr.Name] = attr.Value
			}
			continue
		}
		// An attribute that didn't come from SCIM may have no URN to give it back under.
		if !isSchemaURN(attr.SchemaURN) {
			continue
		}
		extension, ok := attributes[attr.SchemaURN].(scim.ResourceAttributes)
		if !ok {
			extension = make(scim.ResourceAttributes)
			attributes[attr.SchemaURN] = extension
		}
		extension[attr.Name] = attr.Value
		if !slices.Contains(schemas, attr.SchemaURN) {
			schemas = append(schemas, attr.SchemaURN)
		}
	}
	return schemas
}
