package fleet

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// ModifyLabelPayload is used to change editable fields for a Label
type ModifyLabelPayload struct {
	Name        *string `json:"name"`
	Description *string `json:"description"`
	// Hosts is the new list of host identifiers to apply for this label, only
	// valid for manual labels. If it is nil (not just len() == 0, but == nil),
	// then the list of hosts is not modified. If it is not nil and len == 0,
	// then all members are removed.
	Hosts   []string `json:"hosts"`
	HostIDs []uint   `json:"host_ids"`
}

type HostVitalOperator string

const (
	HostVitalOperatorEqual    HostVitalOperator = "="
	HostVitalOperatorNotEqual HostVitalOperator = "!="
	HostVitalOperatorGreater  HostVitalOperator = ">"
	HostVitalOperatorLess     HostVitalOperator = "<"
	HostVitalOperatorLike     HostVitalOperator = "LIKE"
)

type HostVitalCriteria struct {
	Vital    *string            `json:"vital,omitempty"`
	Value    *string            `json:"value,omitempty"`
	Operator *HostVitalOperator `json:"operator,omitempty"`
	// CustomHostVitalID is required when Vital is "custom_host_vital": that name
	// alone doesn't identify which custom vital to match, so the id selects it.
	CustomHostVitalID *uint               `json:"custom_host_vital_id,omitempty"`
	And               []HostVitalCriteria `json:"and,omitempty"`
	Or                []HostVitalCriteria `json:"or,omitempty"`

	// IdpCustomAttribute is required when Vital is "end_user_idp_custom_attribute": the name of the attribute to match, as the IdP
	// sends it.
	IdpCustomAttribute *string `json:"idp_custom_attribute,omitempty"`
}

type LabelPayload struct {
	Name string `json:"name"`
	// Query is the SQL query that defines the label. This defines a dynamic
	// label, where the hosts that are part of the label are determined based on
	// the query result. Must be empty for a manual label, must be provided for a
	// dynamic one.
	Query       string `json:"query"`
	Platform    string `json:"platform"`
	Description string `json:"description"`
	// Hosts is the list of host identifier (serial, uuid, name, etc. as
	// supported by HostByIdentifier) that are part of the label. This defines a
	// manual label. Can be empty for a manual label that doesn't target any
	// host. Must be empty for a dynamic label.
	Hosts   []string `json:"hosts"`
	HostIDs []uint   `json:"host_ids"`
	// Criteria is the set of criteria that defines a host vitals label.
	Criteria *HostVitalCriteria `json:"criteria,omitempty"`
}

// LabelType is used to catagorize the kind of label
type LabelType uint

const (
	// LabelTypeRegular is for user created labels that can be modified.
	LabelTypeRegular LabelType = iota
	// LabelTypeBuiltIn is for labels built into Fleet that cannot be
	// modified by users.
	LabelTypeBuiltIn
)

func (t LabelType) MarshalJSON() ([]byte, error) {
	switch t {
	case LabelTypeRegular:
		return []byte(`"regular"`), nil
	case LabelTypeBuiltIn:
		return []byte(`"builtin"`), nil
	default:
		return nil, fmt.Errorf("invalid LabelType: %d", t)
	}
}

func (t *LabelType) UnmarshalJSON(b []byte) error {
	switch string(b) {
	case `"regular"`, "0":
		*t = LabelTypeRegular
	case `"builtin"`, "1":
		*t = LabelTypeBuiltIn
	default:
		return fmt.Errorf("invalid LabelType: %s", string(b))
	}
	return nil
}

// LabelMembershipType sets how the membership of the label is determined.
type LabelMembershipType uint

const (
	// LabelTypeDynamic indicates that the label is populated dynamically (by
	// the execution of a label query).
	LabelMembershipTypeDynamic LabelMembershipType = iota
	// LabelTypeManual indicates that the label is populated manually.
	LabelMembershipTypeManual
	// LabelMembershipTypeHostVitals indicates that the label is populated
	// dynamically based on host vitals data.
	LabelMembershipTypeHostVitals
)

func (t LabelMembershipType) MarshalJSON() ([]byte, error) {
	switch t {
	case LabelMembershipTypeDynamic:
		return []byte(`"dynamic"`), nil
	case LabelMembershipTypeManual:
		return []byte(`"manual"`), nil
	case LabelMembershipTypeHostVitals:
		return []byte(`"host_vitals"`), nil
	default:
		return nil, fmt.Errorf("invalid LabelMembershipType: %d", t)
	}
}

func (t *LabelMembershipType) UnmarshalJSON(b []byte) error {
	switch string(b) {
	case `"dynamic"`:
		*t = LabelMembershipTypeDynamic
	case `"manual"`:
		*t = LabelMembershipTypeManual
	case `"host_vitals"`:
		*t = LabelMembershipTypeHostVitals
	default:
		return fmt.Errorf("invalid LabelMembershipType: %s", string(b))
	}
	return nil
}

// Create a separate interface for host vitals labels to allow for
// different query generation logic in tests.
type HostVitalsLabel interface {
	CalculateHostVitalsQuery() (query string, values []any, err error)
	GetLabel() *Label
}

var ValidLabelPlatformVariants = map[string]struct{}{
	"":        {}, // empty platform is valid value
	"darwin":  {},
	"windows": {},
	"linux":   {}, // matches hosts on any Linux distribution
}

// LabelNameMaxLength and LabelDescriptionMaxLength match the varchar(255) size
// of labels.name and labels.description in MySQL. Enforce them before
// insert/update so callers get an InvalidArgumentError instead of a raw
// "Data too long" MySQL error, and so GitOps dry runs catch them.
const (
	LabelNameMaxLength        = 255
	LabelDescriptionMaxLength = 255
)

// ValidateLabelFieldLengths checks that a label's name and description fit
// their database columns. It returns nil if both fit.
func ValidateLabelFieldLengths(name, description string) *InvalidArgumentError {
	var invalid InvalidArgumentError
	label := name
	if utf8.RuneCountInString(name) > LabelNameMaxLength {
		// Show only the start of an over-long name so the message stays readable.
		label = string([]rune(name)[:40]) + "..."
		invalid.Append("name", fmt.Sprintf("label %q name may not exceed %d characters", label, LabelNameMaxLength))
	}
	if utf8.RuneCountInString(description) > LabelDescriptionMaxLength {
		invalid.Append("description", fmt.Sprintf("label %q description may not exceed %d characters", label, LabelDescriptionMaxLength))
	}
	if invalid.HasErrors() {
		return &invalid
	}
	return nil
}

// ValidateLabelMembershipFields checks that the fields on a label spec are
// consistent with its declared membership type. It returns an
// InvalidArgumentError with field-specific entries, or nil if valid.
func ValidateLabelMembershipFields(spec *LabelSpec) *InvalidArgumentError {
	var invalid InvalidArgumentError
	switch spec.LabelMembershipType {
	case LabelMembershipTypeManual:
		if spec.Query != "" {
			invalid.Append("query", fmt.Sprintf("label %q is declared as manual but contains a query", spec.Name))
		}
		if spec.HostVitalsCriteria != nil {
			invalid.Append("criteria", fmt.Sprintf("label %q is declared as manual but contains criteria", spec.Name))
		}
		if spec.Platform != "" {
			invalid.Append("platform", fmt.Sprintf("label %q is declared as manual but contains a platform", spec.Name))
		}
	case LabelMembershipTypeDynamic:
		if strings.TrimSpace(spec.Query) == "" {
			invalid.Append("query", fmt.Sprintf("label %q is declared as dynamic but is missing a query", spec.Name))
		}
		if spec.HostVitalsCriteria != nil {
			invalid.Append("criteria", fmt.Sprintf("label %q is declared as dynamic but contains criteria", spec.Name))
		}
		if len(spec.Hosts) > 0 {
			invalid.Append("hosts", fmt.Sprintf("label %q is declared as dynamic but contains hosts", spec.Name))
		}
		if spec.Platform != "" {
			if _, ok := ValidLabelPlatformVariants[spec.Platform]; !ok {
				invalid.Append("platform", fmt.Sprintf("label %q has invalid platform: %q", spec.Name, spec.Platform))
			}
		}
	case LabelMembershipTypeHostVitals:
		if spec.HostVitalsCriteria == nil {
			invalid.Append("criteria", fmt.Sprintf("label %q is declared as host_vitals but is missing criteria", spec.Name))
		}
		if spec.Query != "" {
			invalid.Append("query", fmt.Sprintf("label %q is declared as host_vitals but contains a query", spec.Name))
		}
		if spec.Platform != "" {
			invalid.Append("platform", fmt.Sprintf("label %q is declared as host_vitals but contains a platform", spec.Name))
		}
		if len(spec.Hosts) > 0 {
			invalid.Append("hosts", fmt.Sprintf("label %q is declared as host_vitals but contains hosts", spec.Name))
		}
	}
	if invalid.HasErrors() {
		return &invalid
	}
	return nil
}

type Label struct {
	UpdateCreateTimestamps
	ID                  uint                `json:"id"`
	AuthorID            *uint               `json:"author_id" db:"author_id"`
	Name                string              `json:"name"`
	Description         string              `json:"description"`
	Query               string              `json:"query"`
	HostVitalsCriteria  *json.RawMessage    `json:"criteria,omitempty" db:"criteria"`
	Platform            string              `json:"platform"`
	LabelType           LabelType           `json:"label_type" db:"label_type"`
	LabelMembershipType LabelMembershipType `json:"label_membership_type" db:"label_membership_type"`
	HostCount           int                 `json:"host_count,omitempty" db:"host_count"`
	TeamID              *uint               `json:"fleet_id" db:"team_id"`
}

type LabelWithTeamName struct {
	Label
	TeamName *string `json:"fleet_name" db:"team_name"`
}

// Implement the HostVitalsLabel interface.
func (l *Label) GetLabel() *Label {
	return l
}

type LabelSummary struct {
	ID          uint      `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	TeamID      *uint     `json:"fleet_id" db:"team_id"`
	LabelType   LabelType `json:"label_type" db:"label_type"`
}

func (l Label) AuthzType() string {
	return "label"
}

const (
	LabelKind = "label"
)

type LabelQueryExecution struct {
	ID        uint
	UpdatedAt time.Time
	Matches   bool
	LabelID   uint
	HostID    uint
}

type HostsSlice []string

// Custom unmarshaler to handle both string and integer host identifiers.
func (s *HostsSlice) UnmarshalJSON(data []byte) error {
	var raw []interface{}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if raw == nil {
		// Differentiate between nil and empty array.
		return nil
	}
	result := make([]string, 0, len(raw))
	for _, v := range raw {
		switch val := v.(type) {
		case string:
			result = append(result, val)
		case float64:
			// Check if the float64 is actually an integer.
			if val != float64(int64(val)) {
				return fmt.Errorf("hosts must be strings or integers, got float %g", val)
			}
			// Convert to string.
			result = append(result, fmt.Sprintf("%.0f", val))
		default:
			return fmt.Errorf("hosts must be strings or integers, got %T", v)
		}
	}
	*s = result
	return nil
}

type LabelSpec struct {
	ID                  uint                `json:"id" db:"id"`
	Name                string              `json:"name"`
	Description         string              `json:"description"`
	Query               string              `json:"query"`
	Platform            string              `json:"platform,omitempty"`
	LabelType           LabelType           `json:"label_type,omitempty" db:"label_type"`
	LabelMembershipType LabelMembershipType `json:"label_membership_type" db:"label_membership_type"`
	Hosts               HostsSlice          `json:"hosts"`
	HostVitalsCriteria  *json.RawMessage    `json:"criteria,omitempty" db:"criteria"`
	TeamID              *uint               `json:"fleet_id" db:"team_id"`
}

const (
	BuiltinLabelNameAllHosts    = "All Hosts"
	BuiltinLabelNameMacOS       = "macOS"
	BuiltinLabelNameUbuntuLinux = "Ubuntu Linux"
	BuiltinLabelNameCentOSLinux = "CentOS Linux"
	BuiltinLabelNameWindows     = "MS Windows"
	BuiltinLabelNameRedHatLinux = "Red Hat Linux"
	BuiltinLabelNameAllLinux    = "All Linux"
	BuiltinLabelNameChrome      = "chrome"
	BuiltinLabelMacOS14Plus     = "macOS 14+ (Sonoma+)"
	BuiltinLabelIOS             = "iOS"
	BuiltinLabelIPadOS          = "iPadOS"
	BuiltinLabelTvOS            = "tvOS"
	BuiltinLabelFedoraLinux     = "Fedora Linux"
	BuiltinLabelNameAndroid     = "Android"
)

// ReservedLabelNames returns a map of label name strings
// that are reserved by Fleet.
func ReservedLabelNames() map[string]struct{} {
	return map[string]struct{}{
		BuiltinLabelNameAllHosts:    {},
		BuiltinLabelNameMacOS:       {},
		BuiltinLabelNameUbuntuLinux: {},
		BuiltinLabelNameCentOSLinux: {},
		BuiltinLabelNameWindows:     {},
		BuiltinLabelNameRedHatLinux: {},
		BuiltinLabelNameAllLinux:    {},
		BuiltinLabelNameChrome:      {},
		BuiltinLabelMacOS14Plus:     {},
		BuiltinLabelIOS:             {},
		BuiltinLabelIPadOS:          {},
		BuiltinLabelTvOS:            {},
		BuiltinLabelFedoraLinux:     {},
		BuiltinLabelNameAndroid:     {},
	}
}

// IsReservedLabelName reports whether name refers to a built-in label, returning
// the canonical built-in name. The comparison is case-insensitive.
func IsReservedLabelName(name string) (string, bool) {
	for reserved := range ReservedLabelNames() {
		if strings.EqualFold(name, reserved) {
			return reserved, true
		}
	}
	return "", false
}

// Fleets can share label names, but every fleet also sees the global labels, so a name can't be used by both
// a global label and a fleet label.
const (
	LabelNameInUseGloballyErrMsg = "Globally-scoped labels and fleet-scoped labels cannot have duplicate names. This name is already in use at the global level."
	LabelNameInUseByFleetsErrMsg = "Globally-scoped labels and fleet-scoped labels cannot have duplicate names. This name is already in use by one or more fleets."
)

// NewAmbiguousLabelNameError is returned where a label is identified by name alone and the caller can see that name
// on more than one fleet.
func NewAmbiguousLabelNameError(name string) error {
	return &ConflictError{Message: fmt.Sprintf("More than one fleet has a label named %q.", name)}
}

// SetAsideLabelName is the temporary name a label gets when GitOps moves its name between the global level and
// a fleet, so the label can be deleted after the label at the destination is created.
func SetAsideLabelName(name string, teamID *uint) string {
	var id uint
	if teamID != nil {
		id = *teamID
	}
	return fmt.Sprintf("%s__team_%d", name, id)
}

// DetectMissingLabels returns a list of labels present in the unvalidatedLabels list that could not be found in the validLabelMap.
func DetectMissingLabels(validLabelMap map[string]uint, unvalidatedLabels []string) []string {
	missingLabels := make([]string, 0, len(unvalidatedLabels))

	for _, rawLabel := range unvalidatedLabels {
		label := strings.TrimSpace(rawLabel)
		if _, ok := validLabelMap[label]; len(label) > 0 && !ok {
			missingLabels = append(missingLabels, label)
		}
	}

	return missingLabels
}

// LabelIdent is a simple struct to hold the ID and Name of a label
type LabelIdent struct {
	LabelID   uint   `json:"id"`
	LabelName string `json:"name"`
}

// LabelNamesToIdents wraps each label name in a bare LabelIdent (with LabelID
// left zero).
func LabelNamesToIdents(names []string) []LabelIdent {
	if len(names) == 0 {
		return nil
	}
	out := make([]LabelIdent, len(names))
	for i, name := range names {
		out[i] = LabelIdent{LabelName: name}
	}
	return out
}

// LabelIdentsToNames extracts the label names from a slice of LabelIdent.
func LabelIdentsToNames(idents []LabelIdent) []string {
	if len(idents) == 0 {
		return nil
	}
	out := make([]string, len(idents))
	for i, ident := range idents {
		out[i] = ident.LabelName
	}
	return out
}

// LabelOverlap returns the first label name that appears in both the include
// list and the exclude list, or an empty string if there is none.
// `include` should be the union of all include scopes (e.g. labels_include_all and
// labels_include_any).
// `exclude` should be the union of all exclude scopes.
func LabelOverlap(include, exclude []string) string {
	seen := make(map[string]struct{}, len(include))
	for _, n := range include {
		seen[n] = struct{}{}
	}
	for _, n := range exclude {
		if _, overlapExists := seen[n]; overlapExists {
			return n
		}
	}
	return ""
}

// LabelScope identifies the manner by which labels may be used to scope entities, such as MDM
// profiles and software installers, to subsets of hosts.
type LabelScope string

const (
	// LabelScopeExcludeAny indicates that a label-scoped entity (e.g., MDM profiles, software
	// installers) should NOT be applied to a host if the host is a mamber of any of the associated labels.
	LabelScopeExcludeAny LabelScope = "exclude_any"
	// LabelScopeIncludeAny indicates that a label-scoped entity (e.g., MDM profiles, software
	// installers) should be applied to a host that if the host is a member of all of the associated labels.
	LabelScopeIncludeAny LabelScope = "include_any"
	// LabelScopeIncludeAll indicates that a label-scoped entity (e.g., MDM profiles, software
	// installers) should be applied to a host if the host is a member of all of the associated labels.
	LabelScopeIncludeAll LabelScope = "include_all"
)

type LabelIdentsWithScope struct {
	LabelScope LabelScope
	ByName     map[string]LabelIdent
}

// Equal returns whether or not 2 LabelIdentsWithScope pointers point to equivalent values.
func (l *LabelIdentsWithScope) Equal(other *LabelIdentsWithScope) bool {
	if l == nil || other == nil {
		return l == other
	}

	if l.LabelScope != other.LabelScope {
		return false
	}

	if l.ByName == nil && other.ByName == nil {
		return true
	}

	if len(l.ByName) != len(other.ByName) {
		return false
	}

	for k, v := range l.ByName {
		otherV, ok := other.ByName[k]
		if !ok {
			return false
		}

		if v != otherV {
			return false
		}
	}

	return true
}

// Translate label host vitals crteria into a query.
// TODO -- add caching support for this query?
func (l *Label) CalculateHostVitalsQuery() (query string, values []any, err error) {
	var criteria *HostVitalCriteria
	if l.HostVitalsCriteria == nil {
		return "", nil, errors.New("label has no host vitals criteria")
	}
	// Unmarshal the criteria from JSON.
	if err := json.Unmarshal(*l.HostVitalsCriteria, &criteria); err != nil {
		return "", nil, fmt.Errorf("unmarshalling host vitals criteria: %w", err)
	}

	// We'll use a set to gather the foreign vitals groups we need to join on,
	// so that we can avoid duplicates.
	foreignVitalsGroups := make(map[*HostForeignVitalGroup]struct{})
	// Hold values to be substituted in the parameterized query.
	values = make([]any, 0)
	// Recursively parse the criteria to build the WHERE clause.
	whereClause, err := parseHostVitalCriteria(criteria, foreignVitalsGroups, &values)
	if err != nil {
		return "", nil, fmt.Errorf("parsing host vitals criteria: %w", err)
	}
	// If there are foreign vitals groups, concatenate all their joins.
	joins := make([]string, 0, len(foreignVitalsGroups))
	if len(foreignVitalsGroups) > 0 {
		for group := range foreignVitalsGroups {
			joins = append(joins, group.Query)
		}
	}

	// Leave SELECT and FROM to be filled in later for flexibility.
	query = "SELECT %s FROM %s " + strings.Join(joins, " ") + " WHERE " + whereClause + " GROUP BY hosts.id"
	return
}

// Translates a HostVitalCriteria into part of a SQL WHERE clause
// TODO: add support for And/Or criteria
func parseHostVitalCriteria(criteria *HostVitalCriteria, foreignVitalsGroups map[*HostForeignVitalGroup]struct{}, values *[]any) (string, error) {
	// We don't support anything other than vital/value right now.
	if criteria.And != nil || criteria.Or != nil {
		return "", errors.New("And/Or criteria not supported in host vitals labels yet")
	}
	if criteria.Vital == nil {
		return "", errors.New("vital criteria must have a vital")
	}
	if criteria.Value == nil {
		return "", fmt.Errorf("vital %s must have a value", *criteria.Vital)
	}
	// Look up the vital in the map.
	vital, ok := hostVitals[*criteria.Vital]
	if !ok {
		return "", fmt.Errorf("unknown vital %s", *criteria.Vital)
	}
	if criteria.IdpCustomAttribute != nil && vital.VitalType != HostVitalTypeIdpCustomAttribute {
		return "", fmt.Errorf("idp_custom_attribute can only be set when vital is %s", HostVitalEndUserIdpCustomAttribute)
	}
	switch vital.VitalType {
	case HostVitalTypeForeign:
		// If the vital is a foreign vitals group, add it to the list of foreign vitals groups.
		foreignVitalsGroup, ok := hostForeignVitalGroups[*vital.ForeignVitalGroup]
		if !ok {
			return "", fmt.Errorf("unknown foreign vital group %s", *vital.ForeignVitalGroup)
		}
		foreignVitalsGroups[&foreignVitalsGroup] = struct{}{}
	case HostVitalTypeCustom:
		if criteria.CustomHostVitalID == nil {
			return "", errors.New("custom_host_vital criteria must have a custom_host_vital_id")
		}
		// Join only this vital's per-host rows. The id is appended to values
		// before the criterion value below because the join is concatenated
		// ahead of the WHERE clause in CalculateHostVitalsQuery, so its
		// placeholder must bind first. A fresh group per call is fine: only a
		// single criterion is supported (And/Or are rejected above), so at most
		// one parameterized join exists.
		group := HostForeignVitalGroup{
			Name:  "custom_host_vital",
			Query: "JOIN host_custom_host_vitals ON (hosts.id = host_custom_host_vitals.host_id AND host_custom_host_vitals.custom_host_vital_id = ?)",
		}
		foreignVitalsGroups[&group] = struct{}{}
		*values = append(*values, *criteria.CustomHostVitalID)
	case HostVitalTypeIdpCustomAttribute:
		// Names are stored trimmed.
		var name string
		if criteria.IdpCustomAttribute != nil {
			name = strings.TrimSpace(*criteria.IdpCustomAttribute)
		}
		if name == "" {
			return "", fmt.Errorf("%s criteria must have an idp_custom_attribute", HostVitalEndUserIdpCustomAttribute)
		}
		if utf8.RuneCountInString(name) > 255 {
			return "", errors.New("idp_custom_attribute must be 255 characters or less")
		}
		// Its own join, not the "idp" group, which carries the recursive groups table this doesn't need. As for custom host
		// vitals, the name binds before the criterion value. Inner joins for the reason given on the "idp" group.
		group := HostForeignVitalGroup{
			Name: "idp_custom_attribute",
			Query: "JOIN host_scim_user ON (hosts.id = host_scim_user.host_id) " +
				"JOIN scim_user_custom_attributes ON (host_scim_user.scim_user_id = scim_user_custom_attributes.scim_user_id AND scim_user_custom_attributes.name = ?)",
		}
		foreignVitalsGroups[&group] = struct{}{}
		*values = append(*values, name)
	}
	*values = append(*values, *criteria.Value)

	operator := criteria.Operator
	if operator == nil {
		// Default to equality if no operator is specified.
		op := HostVitalOperatorEqual
		operator = &op
	}
	// TODO - handle different vital data types and operator types.
	// For now, we only support equality checks.
	if *operator != HostVitalOperatorEqual {
		return "", fmt.Errorf("operator %s not supported for vital %s", *operator, *criteria.Vital)
	}
	return fmt.Sprintf("%s = ?", vital.Path), nil
}

type MissingLabelError struct {
	*BadRequestError
	MissingLabelName string
}

// NewMissingLabelError creates a new MissingLabelError, determining which label name was missing
// based on the provided list of labels and the map of found labels.
func NewMissingLabelError[V any](providedLabels []string, foundLabels map[string]V) *MissingLabelError {
	notFoundLabel := ""
	for _, name := range providedLabels {
		if _, ok := foundLabels[name]; !ok {
			notFoundLabel = name
			break
		}
	}
	return &MissingLabelError{
		BadRequestError: &BadRequestError{
			Message:     "some or all the labels provided don't exist",
			InternalErr: fmt.Errorf("names provided: %v", providedLabels),
		},
		MissingLabelName: notFoundLabel,
	}
}
