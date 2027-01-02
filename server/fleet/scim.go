package fleet

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// SCIMMaxFieldLength is the default maximum length for SCIM fields
const SCIMMaxFieldLength = 255

// SCIMMaxCustomAttributes is the maximum number of custom attributes stored for a SCIM user.
const SCIMMaxCustomAttributes = 100

// SCIMValidationError is returned when a SCIM field fails validation (e.g., exceeds max length).
type SCIMValidationError struct {
	Field   string
	Message string
}

func (e *SCIMValidationError) Error() string {
	return fmt.Sprintf("%s %s", e.Field, e.Message)
}

// ScimUser represents a SCIM user in the database
type ScimUser struct {
	ID         uint      `db:"id"`
	ExternalID *string   `db:"external_id"`
	UserName   string    `db:"user_name"`
	GivenName  *string   `db:"given_name"`
	FamilyName *string   `db:"family_name"`
	Department *string   `db:"department"`
	Active     *bool     `db:"active"`
	UpdatedAt  time.Time `db:"updated_at"`
	// FleetUserID is the durable link to the matching Fleet user, used to
	// deprovision that user on deactivation regardless of later changes to
	// userName/emails. Nil when no matching Fleet user has been resolved.
	FleetUserID *uint `db:"user_id"`
	Emails      []ScimUserEmail
	Groups      []ScimUserGroup
	// CustomAttributes are the attributes the IdP sends that Fleet doesn't model, sorted by name when loaded.
	CustomAttributes []ScimUserCustomAttribute
}

// ScimUserCustomAttribute is an IdP attribute of a SCIM user that Fleet has no dedicated field for.
type ScimUserCustomAttribute struct {
	ScimUserID uint `db:"scim_user_id"`
	// SchemaURN is the SCIM schema the attribute was sent under, empty for the core User schema.
	SchemaURN string `db:"schema_urn"`
	Name      string `db:"name"`
	Value     string `db:"value"`
}

// SkippedScimUserCustomAttribute is an attribute NormalizeScimUserCustomAttributes dropped.
type SkippedScimUserCustomAttribute struct {
	Name   string
	Reason string
}

// NormalizeScimUserCustomAttributes returns the attributes that can be stored, in the given order, and the ones that
// can't. Names are case-insensitive, so the first of two that differ only in case wins. An empty value means the
// attribute is unset, and is dropped without being reported as skipped.
func NormalizeScimUserCustomAttributes(attrs []ScimUserCustomAttribute) (kept []ScimUserCustomAttribute, skipped []SkippedScimUserCustomAttribute) {
	seen := make(map[string]struct{}, len(attrs))
	skip := func(name, reason string) {
		if r := []rune(name); len(r) > SCIMMaxFieldLength {
			name = string(r[:SCIMMaxFieldLength])
		}
		skipped = append(skipped, SkippedScimUserCustomAttribute{Name: name, Reason: reason})
	}
	for _, attr := range attrs {
		attr.Name = strings.TrimSpace(attr.Name)
		key := strings.ToLower(attr.Name)
		switch {
		case attr.Name == "":
			skip(attr.Name, "empty name")
		case attr.Value == "":
		case utf8.RuneCountInString(attr.Name) > SCIMMaxFieldLength:
			skip(attr.Name, fmt.Sprintf("name exceeds maximum length of %d characters", SCIMMaxFieldLength))
		case utf8.RuneCountInString(attr.Value) > SCIMMaxFieldLength:
			skip(attr.Name, fmt.Sprintf("value exceeds maximum length of %d characters", SCIMMaxFieldLength))
		case utf8.RuneCountInString(attr.SchemaURN) > SCIMMaxFieldLength:
			skip(attr.Name, fmt.Sprintf("schema URN exceeds maximum length of %d characters", SCIMMaxFieldLength))
		case mapHas(seen, key):
			skip(attr.Name, "duplicate name")
		case len(kept) >= SCIMMaxCustomAttributes:
			skip(attr.Name, fmt.Sprintf("user exceeds maximum of %d custom attributes", SCIMMaxCustomAttributes))
		default:
			seen[key] = struct{}{}
			kept = append(kept, attr)
		}
	}
	return kept, skipped
}

func mapHas(m map[string]struct{}, key string) bool {
	_, ok := m[key]
	return ok
}

// HostScimUser is the SCIM user linked to a host, as ScimUserByHostID returns it.
type HostScimUser struct {
	ScimUser
	// DeviceReportedHostLink is set when the host is linked to this user only because it reported the user as its Entra join user,
	// which nothing verifies.
	DeviceReportedHostLink bool `db:"device_reported_host_link"`
}

type ScimUserGroup struct {
	ID          uint   `db:"id"`
	DisplayName string `db:"display_name"`
}

func (su *ScimUser) AuthzType() string {
	return "scim_user"
}

func (su *ScimUser) DisplayName() string {
	switch {
	case su.GivenName != nil && len(*su.GivenName) > 0 && su.FamilyName != nil && len(*su.FamilyName) > 0:
		return *su.GivenName + " " + *su.FamilyName
	case su.GivenName != nil && len(*su.GivenName) > 0:
		return *su.GivenName
	case su.FamilyName != nil && len(*su.FamilyName) > 0:
		return *su.FamilyName
	default:
		return ""
	}
}

// ScimUserEmail represents an email address associated with a SCIM user
type ScimUserEmail struct {
	ScimUserID uint    `db:"scim_user_id"`
	Email      string  `db:"email"`
	Primary    *bool   `db:"primary"`
	Type       *string `db:"type"`
}

// GenerateComparisonKey generates a unique string representation of the email
// that can be used for comparison, properly handling nil values.
func (e ScimUserEmail) GenerateComparisonKey() string {
	// Handle Type field which can be nil
	typeValue := "nil"
	if e.Type != nil {
		typeValue = *e.Type
	}

	// Handle Primary field which can be nil
	primaryValue := "nil"
	if e.Primary != nil {
		if *e.Primary {
			primaryValue = "true"
		} else {
			primaryValue = "false"
		}
	}

	return e.Email + ":" + typeValue + ":" + primaryValue
}

type ScimListOptions struct {
	// 1-based index of the first result to return (must be positive integer)
	StartIndex uint
	// How many results per page (must be positive integer)
	PerPage uint
}

type ScimUsersListOptions struct {
	ScimListOptions

	// UserNameFilter filters by userName -- max of 1 response is expected
	// Cannot be used with other filters.
	UserNameFilter *string

	// EmailTypeFilter and EmailValueFilter are needed to support Entra ID filter: emails[type eq "work"].value eq "user@contoso.com"
	// https://learn.microsoft.com/en-us/entra/identity/app-provisioning/use-scim-to-provision-users-and-groups#users
	// Cannot be used with other filters.
	EmailTypeFilter  *string
	EmailValueFilter *string
}

type ScimGroupsListOptions struct {
	ScimListOptions

	// DisplayNameFilter filters by displayName
	DisplayNameFilter *string

	// ExcludeUsers if true, the group's users will not be fetched
	ExcludeUsers bool
}

type ScimGroup struct {
	ID          uint    `db:"id"`
	ExternalID  *string `db:"external_id"`
	DisplayName string  `db:"display_name"`
	ScimUsers   []uint
	// ChildGroups holds the IDs of SCIM groups that are direct (nested) members
	// of this group. Microsoft Entra ID provisions nested groups by sending
	// group-type members rather than flattening them into user members.
	ChildGroups []uint
}

// ScimGroupMemberDeltas describes a targeted change to a SCIM group's
// membership.
type ScimGroupMemberDeltas struct {
	AddUsers          []uint
	RemoveUsers       []uint
	AddChildGroups    []uint
	RemoveChildGroups []uint
}

func (d *ScimGroupMemberDeltas) AddUser(id uint) { record(&d.AddUsers, &d.RemoveUsers, id) }

func (d *ScimGroupMemberDeltas) RemoveUser(id uint) { record(&d.RemoveUsers, &d.AddUsers, id) }

func (d *ScimGroupMemberDeltas) AddChildGroup(id uint) {
	record(&d.AddChildGroups, &d.RemoveChildGroups, id)
}

func (d *ScimGroupMemberDeltas) RemoveChildGroup(id uint) {
	record(&d.RemoveChildGroups, &d.AddChildGroups, id)
}

// record folds one member change into the deltas, keeping the two invariants the
// write relies on: a member appears at most once in a list, and never in both
// lists. Changes are recorded in the order the caller applies them, so the last
// one wins, an add after a remove leaves only the add.
func record(into, from *[]uint, id uint) {
	if !slices.Contains(*into, id) {
		*into = append(*into, id)
	}
	if i := slices.Index(*from, id); i >= 0 {
		*from = slices.Delete(*from, i, i+1)
	}
}

type ScimLastRequest struct {
	Status      string    `db:"status" json:"status"`
	Details     string    `db:"details" json:"details"`
	RequestedAt time.Time `db:"updated_at" json:"requested_at"`
}

// ScimCustomAttribute is a custom attribute that an IdP has sent for at least one user.
type ScimCustomAttribute struct {
	Name string `json:"name"`
}

type ScimDetails struct {
	LastRequest *ScimLastRequest `json:"last_request"`
}
