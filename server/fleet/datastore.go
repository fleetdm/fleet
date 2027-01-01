package fleet

import (
	"context"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"time"

	"github.com/fleetdm/fleet/v4/ee/pkg/hostidentity/types"
	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/health"
	"github.com/fleetdm/fleet/v4/server/mdm/android"
	"github.com/fleetdm/fleet/v4/server/mdm/apple/mobileconfig"
	"github.com/fleetdm/fleet/v4/server/mdm/nanodep/godep"
	"github.com/fleetdm/fleet/v4/server/mdm/nanomdm/mdm"
	"github.com/fleetdm/fleet/v4/server/mdm/nanomdm/storage"
	platform_errors "github.com/fleetdm/fleet/v4/server/platform/errors"
	platform_http "github.com/fleetdm/fleet/v4/server/platform/http"
	"github.com/fleetdm/fleet/v4/server/platform/tracing"
	"github.com/jmoiron/sqlx"
)

type CarveStore interface {
	NewCarve(ctx context.Context, metadata *CarveMetadata) (*CarveMetadata, error)
	UpdateCarve(ctx context.Context, metadata *CarveMetadata) error
	// ExpireCarves marks the given carves as expired in a single batched
	// operation. It is a no-op when ids is empty.
	ExpireCarves(ctx context.Context, ids []int64) error
	Carve(ctx context.Context, carveId int64) (*CarveMetadata, error)
	CarveBySessionId(ctx context.Context, sessionId string) (*CarveMetadata, error)
	CarveByName(ctx context.Context, name string) (*CarveMetadata, error)
	ListCarves(ctx context.Context, opt CarveListOptions) ([]*CarveMetadata, error)
	NewBlock(ctx context.Context, metadata *CarveMetadata, blockId int64, data []byte) error
	GetBlock(ctx context.Context, metadata *CarveMetadata, blockId int64) ([]byte, error)
	// CleanupCarves will mark carves older than 24 hours expired, and delete the associated data blocks. This behaves
	// differently for carves stored in S3 (check the implementation godoc comment for more details)
	CleanupCarves(ctx context.Context, now time.Time) (expired int, err error)
}

type CarveBySessionIder interface {
	CarveBySessionId(ctx context.Context, sessionId string) (*CarveMetadata, error)
}

// InstallerStore is used to communicate to a blob storage containing pre-built
// fleet-osquery installers. This was originally implemented to support the
// Fleet Sandbox and is not expected to be used outside of this:
// https://fleetdm.com/docs/configuration/fleet-server-configuration#packaging
type InstallerStore interface {
	Get(ctx context.Context, installer Installer) (io.ReadCloser, int64, error)
	Put(ctx context.Context, installer Installer) (string, error)
	Exists(ctx context.Context, installer Installer) (bool, error)
}

// CleanupExcessQueryResultRowsOptions configures the behavior of CleanupExcessQueryResultRows.
type CleanupExcessQueryResultRowsOptions struct {
	// BatchSize is the number of rows to delete per batch. Defaults to 500 if not set.
	BatchSize int
}

// Datastore combines all the interfaces in the Fleet DAL
type Datastore interface {
	GetsAppConfig
	AccessesMDMConfigAssets
	health.Checker

	CarveStore

	///////////////////////////////////////////////////////////////////////////////
	// UserStore contains methods for managing users in a datastore

	NewUser(ctx context.Context, user *User) (*User, error)
	// NewInitialUser creates the user only if no other user exists, atomically.
	NewInitialUser(ctx context.Context, user *User) (*User, error)
	// HasUsers returns whether Fleet has any users registered
	HasUsers(ctx context.Context) (bool, error)
	ListUsers(ctx context.Context, opt UserListOptions) ([]*User, error)
	// UsersByIDs returns minimal user info matching the provided IDs.
	UsersByIDs(ctx context.Context, ids []uint) ([]*UserSummary, error)
	UserByEmail(ctx context.Context, email string) (*User, error)
	UserByID(ctx context.Context, id uint) (*User, error)
	UserOrDeletedUserByID(ctx context.Context, id uint) (*User, error)
	SaveUser(ctx context.Context, user *User) error
	SetUserAdminForcedPasswordReset(ctx context.Context, userID uint, required bool) error
	// DeleteUser permanently deletes the user identified by the provided ID.
	DeleteUser(ctx context.Context, id uint) error
	// DeleteUserIfNotLastAdmin atomically checks that the user being deleted
	// is not the last global admin before deleting. Returns ErrLastGlobalAdmin
	// if the user is the last global admin.
	DeleteUserIfNotLastAdmin(ctx context.Context, id uint) error
	// SaveUserIfNotLastAdmin atomically checks that there's more than one admin
	// before saving the user. Returns ErrLastGlobalAdmin if there's only one last global admin.
	SaveUserIfNotLastAdmin(ctx context.Context, user *User) error
	// PendingEmailChange creates a record with a pending email change for a user identified by uid. The change record
	// is keyed by a unique token. The token is emailed to the user with a link that they can use to confirm the change.
	// It replaces any change the user had pending.
	PendingEmailChange(ctx context.Context, userID uint, newEmail, token string) error
	// ConfirmPendingEmailChange will confirm new email address identified by token is valid. The new email will be
	// written to user record. userID is the ID of the user whose e-mail is being changed. Expired changes can't be
	// confirmed.
	ConfirmPendingEmailChange(ctx context.Context, userID uint, token string) (string, error)
	DeletePendingEmailChanges(ctx context.Context, userID uint) error

	UserSettings(ctx context.Context, userID uint) (*UserSettings, error)

	///////////////////////////////////////////////////////////////////////////////
	// QueryStore

	// ApplyQueries applies a list of queries (likely from a yaml file) to the datastore. Existing queries are updated,
	// and new queries are created.
	ApplyQueries(ctx context.Context, authorID uint, queries []*Query, queriesToDiscardResults map[uint]struct{}) error
	// NewQuery creates a new query object in thie datastore. The returned query should have the ID updated.
	NewQuery(ctx context.Context, query *Query, opts ...OptionalArg) (*Query, error)
	// SaveQuery saves changes to an existing query object.
	SaveQuery(ctx context.Context, query *Query, shouldDiscardResults bool, shouldDeleteStats bool) error
	// DeleteQuery deletes an existing query object on a team. If teamID is nil, then the query is
	// looked up in the 'global' team.
	DeleteQuery(ctx context.Context, teamID *uint, name string) error
	// DeleteQueries deletes the existing query objects with the provided IDs. The number of deleted queries is returned
	// along with any error.
	DeleteQueries(ctx context.Context, ids []uint) (uint, error)
	// Query returns the query associated with the provided ID.
	Query(ctx context.Context, id uint) (*Query, error)
	// ListQueries returns a list of queries filtered with the provided sorting and pagination
	// options, a count of total queries on all pages, a count of inherited (global) queries, and
	// pagination metadata.
	// The inherited count is only computed when TeamID is set and MergeInherited is true; otherwise it is 0.
	ListQueries(ctx context.Context, opt ListQueryOptions) ([]*Query, int, int, *PaginationMetadata, error)
	// ListScheduledQueriesForAgents returns a list of scheduled queries (without stats) for the
	// given teamID and hostID. If teamID is nil, then scheduled queries for the 'global' team are returned.
	ListScheduledQueriesForAgents(ctx context.Context, teamID *uint, hostID *uint, queryReportsDisabled bool) ([]*Query, error)
	// HasLabelScopedScheduledQueries returns true if any active scheduled queries
	// for the given scope have label targeting (entries in query_labels).
	// If teamID is non-nil, checks both global (team_id IS NULL) and the specified team's queries,
	// since both appear in a team host's pack config.
	// If teamID is nil, checks only global queries.
	HasLabelScopedScheduledQueries(ctx context.Context, teamID *uint, queryReportsDisabled bool) (bool, error)
	// ScheduledQueriesDigest returns a digest of the scheduled queries
	// (reports) of the given team (the global ones if teamID is nil): every
	// field that can reach an agent's osquery config, label scoping included.
	// It changes when such a field changes, letting callers tell whether a
	// write changed the reports agents run.
	ScheduledQueriesDigest(ctx context.Context, teamID *uint) (string, error)
	// LabelScopedScheduledQueryScopes returns the report scopes that contain
	// saved, scheduled queries (reports) scoped to labels (query_labels
	// rows): whether the GLOBAL scope has any, and the team IDs whose scope
	// has any. Label-scoped reports make the osquery config HOST-specific
	// rather than team-shared (see ListScheduledQueriesForAgents' per-host
	// label filtering), and their effective targeting drifts with label
	// membership changes, which fire no datastore write. Used by the config
	// ETag short circuit's cache-mode selection (see
	// fleet.ConfigETagStore.LabelScopes).
	LabelScopedScheduledQueryScopes(ctx context.Context) (ConfigETagLabelScopes, error)
	// QueryByName looks up a query by name on a team. If teamID is nil, then the query is looked up in
	// the 'global' team.
	QueryByName(ctx context.Context, teamID *uint, name string) (*Query, error)
	// QueriesByName resolves multiple (team, name) pairs in a single lookup. The
	// returned map is keyed by TeamScopedQueryName.Key() and contains only the
	// pairs that exist; absent pairs are simply not in the map.
	QueriesByName(ctx context.Context, names []TeamScopedQueryName) (map[string]*Query, error)
	// QueriesPerHost returns the IDs of the saved queries that are scheduled for the given host,
	// applying the same scoping ListScheduledQueriesForAgents uses to build the host's schedule.
	// Both global and team queries are returned; teamID is the host's team, nil if it has none.
	QueriesPerHost(ctx context.Context, hostID uint, teamID *uint) ([]uint, error)
	// CleanupGlobalDiscardQueryResults deletes all cached query results. Used in cleanups_then_aggregation cron.
	CleanupGlobalDiscardQueryResults(ctx context.Context) error
	// IsSavedQuery returns true if the given query is a saved query.
	IsSavedQuery(ctx context.Context, queryID uint) (bool, error)
	// GetLiveQueryStats returns the live query stats for the given query and hosts.
	GetLiveQueryStats(ctx context.Context, queryID uint, hostIDs []uint) ([]*LiveQueryStats, error)
	// UpdateLiveQueryStats writes new live query stats as a single operation.
	UpdateLiveQueryStats(ctx context.Context, queryID uint, stats []*LiveQueryStats) error
	// CalculateAggregatedPerfStatsPercentiles calculates the aggregated user/system time performance statistics for the given query.
	CalculateAggregatedPerfStatsPercentiles(ctx context.Context, aggregate AggregatedStatsType, queryID uint) error

	///////////////////////////////////////////////////////////////////////////////
	// CampaignStore defines the distributed query campaign related datastore methods

	// NewDistributedQueryCampaign creates a new distributed query campaign
	NewDistributedQueryCampaign(ctx context.Context, camp *DistributedQueryCampaign) (*DistributedQueryCampaign, error)
	// DistributedQueryCampaign loads a distributed query campaign by ID
	DistributedQueryCampaign(ctx context.Context, id uint) (*DistributedQueryCampaign, error)
	// SaveDistributedQueryCampaign updates an existing distributed query campaign
	SaveDistributedQueryCampaign(ctx context.Context, camp *DistributedQueryCampaign) error
	// DistributedQueryCampaignTargetIDs gets the IDs of the targets for the query campaign of the provided ID
	DistributedQueryCampaignTargetIDs(ctx context.Context, id uint) (targets *HostTargets, err error)

	// NewDistributedQueryCampaignTarget adds a new target to an existing distributed query campaign
	NewDistributedQueryCampaignTarget(ctx context.Context, target *DistributedQueryCampaignTarget) (*DistributedQueryCampaignTarget, error)

	// CleanupDistributedQueryCampaigns will clean and trim metadata for old
	// distributed query campaigns. Any campaign in the QueryWaiting state will
	// be moved to QueryComplete after one minute. Any campaign in the
	// QueryRunning state will be moved to QueryComplete after one day. Times are
	// from creation time. The now parameter makes this method easier to test.
	// The return values indicate how many campaigns were expired and any error.
	CleanupDistributedQueryCampaigns(ctx context.Context, now time.Time) (expired uint, err error)

	// CleanupCompletedCampaignTargets removes campaign targets for campaigns that have been
	// completed for more than the specified duration. This helps reduce database size by
	// cleaning up historical data that is no longer needed. Returns the number of
	// targets deleted.
	CleanupCompletedCampaignTargets(ctx context.Context, olderThan time.Time) (deleted uint, err error)

	// GetCompletedCampaigns returns the IDs of the campaigns that are in the fleet.QueryComplete state and that are in the
	// provided list of IDs. The return value is a slice of the IDs of the completed campaigns and any error.
	GetCompletedCampaigns(ctx context.Context, filter []uint) ([]uint, error)

	DistributedQueryCampaignsForQuery(ctx context.Context, queryID uint) ([]*DistributedQueryCampaign, error)

	///////////////////////////////////////////////////////////////////////////////
	// LabelStore

	// ApplyLabelSpecs applies a list of LabelSpecs to the datastore, creating and updating labels as necessary.
	ApplyLabelSpecs(ctx context.Context, specs []*LabelSpec) error
	// ApplyLabelSpecs does the same as ApplyLabelSpecs, additionally allowing an author ID to be set for the labels.
	ApplyLabelSpecsWithAuthor(ctx context.Context, specs []*LabelSpec, authorId *uint) error
	// SetAsideLabels moves a set of labels out of the way if those labels *aren't* on the specified team and *are*
	// writable by the specified user. When notOnTeamID is nil, a fleet label with one of the names on a fleet that isn't
	// listed as moving it is a conflict instead.
	SetAsideLabels(ctx context.Context, notOnTeamID *uint, labels []LabelToMove, user User) error
	// GetLabelSpecs returns all of the stored LabelSpecs that the user can see, optionally filtered to
	// a specific team (or global-only); in this case the team filter does *not* include global
	// labels if the user asks for a specific team
	GetLabelSpecs(ctx context.Context, filter TeamFilter) ([]*LabelSpec, error)
	// GetLabelSpec returns the spec for the named label, filtered by the provided team filter.
	GetLabelSpec(ctx context.Context, filter TeamFilter, name string) (*LabelSpec, error)

	// AddLabelsToHost adds the given label IDs membership to the host, with the assumption that the label
	// is available for the host (visibility checks are assumed to have been done prior to this call).
	// If a host is already a member of the label then this will update the row's updated_at.
	AddLabelsToHost(ctx context.Context, hostID uint, labelIDs []uint) error
	// RemoveLabelsFromHost removes the given label IDs membership from the host.
	// If a host is already not a member of a label then such label will be ignored.
	RemoveLabelsFromHost(ctx context.Context, hostID uint, labelIDs []uint) error

	// UpdateLabelMembershipByHostCriteria updates the label membership for the given label.
	// It returns the IDs of hosts whose membership actually changed (added or
	// removed), computed inside the update transaction, so callers (the
	// config ETag invalidation decorator) can invalidate exactly the affected
	// hosts — this method runs from a 5-minute cron for every host-vitals
	// label, so neither deployment-wide invalidation nor all-members
	// invalidation is acceptable.
	// based on its host vitals criteria.
	UpdateLabelMembershipByHostCriteria(ctx context.Context, hvl HostVitalsLabel) (*Label, []uint, error)

	NewLabel(ctx context.Context, label *Label, opts ...OptionalArg) (*Label, error)
	// NewManualLabel creates a manual label with the given hosts as members, or fails without creating the label.
	// It returns the label and the host IDs of its members.
	NewManualLabel(ctx context.Context, label *Label, hostIDs []uint, teamFilter TeamFilter) (*Label, []uint, error)
	// SaveLabel updates the label and returns the label and an array of host IDs
	// members of this label, or an error. When hostIDs is non-nil, the label's
	// manual membership is replaced with exactly those hosts.
	SaveLabel(ctx context.Context, label *Label, hostIDs []uint, teamFilter TeamFilter) (*LabelWithTeamName, []uint, error)
	DeleteLabel(ctx context.Context, id uint) error
	// CleanupOrphanedLabelMembership deletes label_membership rows of labels that no longer exist: the ones an
	// interrupted label deletion left behind, and the ones hosts reported after the label was deleted.
	CleanupOrphanedLabelMembership(ctx context.Context) error
	// Label returns the label and an array of host IDs members of this label, or an error.
	Label(ctx context.Context, lid uint, teamFilter TeamFilter) (*LabelWithTeamName, []uint, error)
	// LabelMembershipHostIDs returns every host_id row in label_membership for
	// the given label ID, with no team-based filtering. Intended for internal
	// activity tracking where the unfiltered membership is needed.
	LabelMembershipHostIDs(ctx context.Context, labelID uint) ([]uint, error)
	ListLabels(ctx context.Context, filter TeamFilter, opt ListOptions, includeHostCounts bool) ([]*Label, error)
	LabelsSummary(ctx context.Context, filter TeamFilter) ([]*LabelSummary, error)

	GetEnrollmentIDsWithPendingMDMAppleCommands(ctx context.Context) ([]string, error)

	// ListNanoEnrollmentIDsForAPNsSweep walks enabled nano_enrollments in
	// primary key order, one bounded page per call. It returns the enrollment
	// IDs in the page that are sweep-eligible (silent for longer than
	// silentFor and belonging to a host with MDM on), the cursor for the next
	// page, and whether the underlying page was full (pageFull == false means
	// the pass is complete).
	ListNanoEnrollmentIDsForAPNsSweep(ctx context.Context, afterID string, batchSize int, silentFor time.Duration) (eligibleIDs []string, nextCursor string, pageFull bool, err error)

	// CountEnabledNanoEnrollments returns the number of nano_enrollments rows
	// with enabled = 1, used to size sweep batches at the start of each pass.
	CountEnabledNanoEnrollments(ctx context.Context) (int, error)

	// LabelQueriesForHost returns the (dynamic) label queries that should be executed for the given host.
	// Results are returned in a map of label id -> query
	LabelQueriesForHost(ctx context.Context, host *Host) (map[string]string, error)

	// ListLabelsForHost returns the labels that the given host is in.
	ListLabelsForHost(ctx context.Context, hid uint) ([]*Label, error)

	// ListHostsInLabel returns a slice of hosts in the label with the given ID.
	ListHostsInLabel(ctx context.Context, filter TeamFilter, lid uint, opt HostListOptions) ([]*Host, error)

	SearchLabels(ctx context.Context, filter TeamFilter, query string, omit ...uint) ([]*Label, error)

	// LabelIDsByName retrieves the IDs associated with the given label names. It returns a conflict error when a name
	// matches labels on several fleets; use AllLabelIDsByName when that's expected.
	LabelIDsByName(ctx context.Context, labels []string, filter TeamFilter) (map[string]uint, error)
	// AllLabelIDsByName is like LabelIDsByName, but a name used by labels on several fleets maps to all their IDs.
	AllLabelIDsByName(ctx context.Context, names []string, filter TeamFilter) (map[string][]uint, error)
	// LabelsByName retrieves the labels associated with the given label names
	LabelsByName(ctx context.Context, names []string, filter TeamFilter) (map[string]*Label, error)

	///////////////////////////////////////////////////////////////////////////////
	// HostStore

	// NewHost is deprecated and will be removed. Hosts should always be enrolled via EnrollHost.
	NewHost(ctx context.Context, host *Host) (*Host, error)
	DeleteHost(ctx context.Context, hid uint) error
	Host(ctx context.Context, id uint) (*Host, error)
	GetHostHealth(ctx context.Context, id uint) (*HostHealth, error)
	ListHosts(ctx context.Context, filter TeamFilter, opt HostListOptions) ([]*Host, error)
	ListBatchScriptHosts(ctx context.Context, batchScriptExecutionID string, batchScriptExecutionStatus BatchScriptExecutionStatus, opt ListOptions) ([]BatchScriptHost, *PaginationMetadata, uint, error)

	// ListHostsLiteByUUIDs returns the "lite" version of hosts corresponding to
	// the provided uuids and filtered according to the provided team filters. It
	// does include the MDMInfo information (unlike HostLite and
	// ListHostsLiteByIDs) because listing hosts by UUIDs is commonly used to
	// support MDM-related operations, where the UUID is often the only available
	// identifier. The "lite" version is a subset of the fields related to the
	// host. See the implementation for the exact list.
	ListHostsLiteByUUIDs(ctx context.Context, filter TeamFilter, uuids []string) ([]*Host, error)

	// ListHostsLiteByIDs returns the "lite" version of hosts corresponding to
	// the provided ids. The "lite" version is a subset of the fields related to
	// the host. See documentation of Datastore.HostLite for more information, or
	// the implementation for the exact list.
	ListHostsLiteByIDs(ctx context.Context, ids []uint) ([]*Host, error)

	// ListHostUsers returns a list of users that are currently on the host
	ListHostUsers(ctx context.Context, hostID uint) ([]HostUser, error)

	MarkHostsSeen(ctx context.Context, hostIDs []uint, t time.Time) error
	SearchHosts(ctx context.Context, filter TeamFilter, query string, excludeMobile bool, omit ...uint) ([]*Host, error)
	// EnrolledHostIDs returns the full list of enrolled host IDs.
	EnrolledHostIDs(ctx context.Context) ([]uint, error)
	CountAllHosts(ctx context.Context) (int, error)

	// TODO(sarah): Reconcile pending mdm hosts feature with original motivation to cleanup "dead incoming host"

	// CleanupIncomingHosts deletes hosts that have enrolled but never updated their status details. This clears dead
	// "incoming hosts" that never complete their registration.
	// A host is considered incoming if each of the hostname and osquery_version and hardware_serial
	// fields are empty. This means that multiple different osquery queries failed to populate details.
	CleanupIncomingHosts(ctx context.Context, now time.Time) ([]uint, error)
	// GenerateHostStatusStatistics retrieves the count of online, offline, MIA and new hosts.
	GenerateHostStatusStatistics(ctx context.Context, filter TeamFilter, now time.Time, platform *string, lowDiskSpace *int) (*HostSummary, error)
	// HostIDsByIdentifier retrieves the IDs associated with the given hostnames, UUIDs or hardware serials.
	// Empty and whitespace-only identifiers are ignored.
	HostIDsByIdentifier(ctx context.Context, filter TeamFilter, hostnames []string) ([]uint, error)
	// HostIDsByLabelIdentifier retrieves the IDs of hosts matching a manual label's host identifiers: UUIDs or hardware serials.
	// Empty and whitespace-only identifiers are ignored.
	HostIDsByLabelIdentifier(ctx context.Context, filter TeamFilter, hostIdentifiers []string) ([]uint, error)

	// HostMembershipForLabels returns the set of label names (from the provided list) that the host is a member of.
	// Labels that do not exist are not included in the result. The returned map is keyed by the
	// requested label names (preserving the caller's casing), not the DB-stored names.
	HostMembershipForLabels(ctx context.Context, hostID uint, labelNames []string) (map[string]struct{}, error)

	// TODO JUAN: Refactor this to use the Operating System type instead.
	// HostIDsByOSVersion retrieves the IDs of all host matching osVersion
	HostIDsByOSVersion(ctx context.Context, osVersion OSVersion, offset int, limit int) ([]uint, error)
	// HostByIdentifier returns one host matching the provided identifier. Possible matches are, in priority order,
	// hardware_serial, UUID and hostname. The lowest host ID wins among hosts matching on the same column.
	HostByIdentifier(ctx context.Context, identifier string) (*Host, error)
	// HostIDByIdentifier returns the ID of the host matching identifier. Possible matches are, in priority order, the host ID (with
	// opts.MatchID and a numeric identifier), hardware_serial, UUID and hostname. The newest host wins among hosts matching on the same
	// column.
	HostIDByIdentifier(ctx context.Context, identifier string, opts HostIDByIdentifierOptions) (uint, error)
	// HostByUUID returns one host whose uuid column matches exactly. Unlike
	// HostByIdentifier, it does not fall back to other identifier columns.
	HostByUUID(ctx context.Context, uuid string) (*Host, error)
	// HostLiteByIdentifier returns a host and a subset of its fields using an
	// "identifier" string. The identifier string will be matched against the
	// hostname, uuid and hardware_serial columns.
	HostLiteByIdentifier(ctx context.Context, identifier string) (*HostLite, error)
	// HostLiteByIdentifier returns a host and a subset of its fields from its id.
	HostLiteByID(ctx context.Context, id uint) (*HostLite, error)
	// AddHostsToTeam adds hosts to an existing team, clearing their team settings if params.TeamID is nil.
	AddHostsToTeam(ctx context.Context, params *AddHostsToTeamParams) error
	// UpdateHostIssuesFailingPoliciesForSingleHost updates the failing policies count in host_issues table for a single host.
	UpdateHostIssuesFailingPoliciesForSingleHost(ctx context.Context, hostID uint) error
	// GetHostIssuesLastUpdated gets the last time the host's row in `host_issues` was updated, or the zero time if it has none. It returns
	// a not found error if the host doesn't exist.
	GetHostIssuesLastUpdated(ctx context.Context, hostId uint) (time.Time, error)
	// UpdateHostIssuesVulnerabilities updates the critical vulnerabilities counts in host_issues.
	UpdateHostIssuesVulnerabilities(ctx context.Context) error
	// CleanupHostIssues deletes host issues that no longer belong to a host.
	CleanupHostIssues(ctx context.Context) error

	TotalAndUnseenHostsSince(ctx context.Context, teamID *uint, daysCount int) (total int, unseen []uint, err error)

	// DeleteHosts deletes associated tables for multiple hosts.
	//
	// It atomically deletes each host but if it returns an error, some of the hosts may be
	// deleted and others not. Mobile hosts' Google conditional access names are queued for
	// unmarking.
	DeleteHosts(ctx context.Context, ids []uint) error

	CountHosts(ctx context.Context, filter TeamFilter, opt HostListOptions) (int, error)
	CountHostsInLabel(ctx context.Context, filter TeamFilter, lid uint, opt HostListOptions) (int, error)
	ListHostDeviceMapping(ctx context.Context, id uint) ([]*HostDeviceMapping, error)
	// SetOrUpdateCustomHostDeviceMapping replaces the custom email address
	// associated with the host with the provided one.
	SetOrUpdateCustomHostDeviceMapping(ctx context.Context, hostID uint, email, source string) ([]*HostDeviceMapping, error)
	// SetOrUpdateIDPHostDeviceMapping creates or updates an IDP device mapping for a host.
	// When the host has no SCIM user, it resends the profiles that use the IdP username.
	// Returns any resent certificate activities that need to be created.
	SetOrUpdateIDPHostDeviceMapping(ctx context.Context, hostID uint, email string) ([]ActivityTypeResentCertificate, error)
	// DeleteHostIDP deletes an existing host IDP device mapping.
	DeleteHostIDP(ctx context.Context, id uint) error
	// SetOrUpdateEntraJoinHostDeviceMapping records the UPN from the device's Entra
	// join record as the host's IdP username and links the matching SCIM user. Only
	// SCIM-provisioned UPNs on hosts without a Fleet MDM enrollment are mapped;
	// anything else removes a previous Entra join mapping. Manual ("idp") and
	// authenticated ("mdm_idp_accounts") mappings win and make this a no-op.
	// Returns true when the mapping was created, changed or removed.
	SetOrUpdateEntraJoinHostDeviceMapping(ctx context.Context, hostID uint, upn string) (bool, error)
	// SetOrUpdateHostSCIMUserMapping associates a host with a SCIM user. If a
	// mapping already exists, it will be updated to the new SCIM user.
	// Returns any resent certificate activities that need to be created.
	SetOrUpdateHostSCIMUserMapping(ctx context.Context, hostID uint, scimUserID uint) ([]ActivityTypeResentCertificate, error)
	// DeleteHostSCIMUserMapping removes the association between a host and a SCIM user.
	// Returns any resent certificate activities that need to be created.
	DeleteHostSCIMUserMapping(ctx context.Context, hostID uint) ([]ActivityTypeResentCertificate, error)
	// ListHostBatteries returns the list of batteries for the given host ID.
	ListHostBatteries(ctx context.Context, id uint) ([]*HostBattery, error)
	ListUpcomingHostMaintenanceWindows(ctx context.Context, hid uint) ([]*HostMaintenanceWindow, error)

	// LoadHostByDeviceAuthToken loads the host identified by the device auth token.
	// If the token is invalid or expired it returns a NotFoundError.
	LoadHostByDeviceAuthToken(ctx context.Context, authToken string, tokenTTL time.Duration) (*Host, error)
	// SetOrUpdateDeviceAuthToken inserts or updates the auth token for a host.
	SetOrUpdateDeviceAuthToken(ctx context.Context, hostID uint, authToken string) error
	// GetDeviceAuthToken returns the current auth token for a given host
	GetDeviceAuthToken(ctx context.Context, hostID uint) (string, error)
	// GetDeviceAuthTokenIfFresh returns the host's current device auth token
	// only if it is still within the TTL window (i.e., it would resolve
	// successfully via LoadHostByDeviceAuthToken). Returns a NotFoundError
	// if the host has no token row or the existing token is expired.
	GetDeviceAuthTokenIfFresh(ctx context.Context, hostID uint, tokenTTL time.Duration) (string, error)
	// HostIDByDeviceAuthToken returns the host_id that owns the given device
	// auth token, with no TTL filter. Used to defend against random-token
	// collisions when minting a new token — unlike LoadHostByDeviceAuthToken
	// this matches rows whose token is expired but still in the table, since
	// expired rows still cause UNIQUE-key conflicts on the host_device_auth
	// upsert. Returns a NotFoundError if no row owns the token.
	HostIDByDeviceAuthToken(ctx context.Context, authToken string) (uint, error)

	// FailingPoliciesCount returns the number of failing policies for 'host', in total and
	// excluding hidden policies.
	FailingPoliciesCount(ctx context.Context, host *Host) (total uint, unhidden uint, err error)

	// ListPoliciesForHost lists the policies that a host will check and whether they are passing
	ListPoliciesForHost(ctx context.Context, host *Host) ([]*HostPolicy, error)

	GetHostMunkiVersion(ctx context.Context, hostID uint) (string, error)
	GetHostMunkiIssues(ctx context.Context, hostID uint) ([]*HostMunkiIssue, error)
	GetHostMDM(ctx context.Context, hostID uint) (*HostMDM, error)
	GetHostMDMCheckinInfo(ctx context.Context, hostUUID string) (*HostMDMCheckinInfo, error)
	// GetHostManagedAppleID returns the Managed Apple ID stored on host_mdm
	// for the given host. Returns an empty string when a host_mdm row exists
	// with a NULL managed_apple_id, and a NotFound error (see fleet.IsNotFound)
	// when there is no host_mdm row at all.
	GetHostManagedAppleID(ctx context.Context, hostID uint) (string, error)
	// SetHostManagedAppleID sets the Managed Apple ID on host_mdm for the
	// given host. Returns a NotFound error if the host has no host_mdm row.
	SetHostManagedAppleID(ctx context.Context, hostID uint, managedAppleID string) error
	// GetHostMDMIdentifiers searches for hosts with identifiers matching the provided identifier.
	// It is intended as an optimization over existing host-by-identifier methods (e.g.,
	// HostLiteByIdentifier) that are prone to full-table scans. See the implementation for more details.
	GetHostMDMIdentifiers(ctx context.Context, identifer string, teamFilter TeamFilter) ([]*HostMDMIdentifiers, error)

	// ListIOSAndIPadOSToRefetch returns up to limit iPhones/iPads that should be refetched (their details haven't been
	// updated in the given `interval`), longest-waiting first.
	ListIOSAndIPadOSToRefetch(ctx context.Context, refetchInterval time.Duration, limit int) (devices []AppleDevicesToRefetch, err error)
	// AddHostMDMCommands adds the provided MDM commands to the host to track which commands have been sent.
	AddHostMDMCommands(ctx context.Context, commands []HostMDMCommand) error
	// GetHostMDMCommands returns the MDM commands that have been sent to the host.
	GetHostMDMCommands(ctx context.Context, hostID uint) (commands []HostMDMCommand, err error)
	// RemoveHostMDMCommand removes the provided MDM command from the host, indicating that it has been processed.
	RemoveHostMDMCommand(ctx context.Context, command HostMDMCommand) error
	// RemoveHostMDMCommands removes the MDM command of the given type from all the provided hosts.
	// RemoveHostMDMCommands removes the tracking rows for the given hosts and
	// command type. An empty commandUUID removes them unconditionally; with a
	// UUID, only rows tracking that command (or pre-UUID rows) are removed.
	RemoveHostMDMCommands(ctx context.Context, hostIDs []uint, commandType, commandUUID string) error
	// RemoveHostMDMCommandByHostUUID is RemoveHostMDMCommand for callers that hold a host UUID
	// rather than an ID, such as an MDM command results handler that returns before resolving one.
	RemoveHostMDMCommandByHostUUID(ctx context.Context, hostUUID, commandType string) error
	// CleanupHostMDMCommands removes invalid and stale MDM commands sent to hosts.
	CleanupHostMDMCommands(ctx context.Context) error
	// CleanupHostMDMAppleProfiles removes abandoned host MDM Apple profiles entries.
	CleanupHostMDMAppleProfiles(ctx context.Context) error
	// CleanupWindowsMDMCommandQueue removes ACKed entries from the Windows MDM command queue
	// whose corresponding result is older than 1 hour.
	CleanupWindowsMDMCommandQueue(ctx context.Context) error
	// CleanupStaleMDMWindowsEnrollments deletes Windows MDM enrollments not
	// updated since olderThan that are orphaned (no matching host) or
	// superseded by a newer enrollment for the same host. Child command queue,
	// results and responses rows cascade. Returns the number deleted, which
	// on error is the count deleted before the failure.
	CleanupStaleMDMWindowsEnrollments(ctx context.Context, olderThan time.Time) (int64, error)
	// CleanupMDMWindowsCommandHistory deletes Windows MDM responses, command
	// results and commands recorded before olderThan and not updated since,
	// except queued commands and the wipe behind a host's wipe_ref. Counts are
	// what was deleted before any failure.
	CleanupMDMWindowsCommandHistory(ctx context.Context, olderThan time.Time) (MDMWindowsCommandHistoryCleanupCounts, error)
	// CleanupWindowsMDMProfilePriorContent garbage-collects retained prior Windows profile content (used to build <Delete> commands for
	// deleted and edited profiles) once no host still has the prior version installed.
	CleanupWindowsMDMProfilePriorContent(ctx context.Context) error
	// CleanupAllHostMDMProfilesForPlatform deletes every row from the host MDM profile tables for the given platform
	// (not just pending rows) and, for Apple, also soft-disables nano_enrollments. Used when MDM is toggled off globally
	// so the profile reconciler does not recreate pending rows after MDM is turned back on. The Windows reconciler still
	// gates on host_mdm.enrolled = 1, which osquery and the SOAP enrollment path maintain organically. The platform
	// argument is a platform family: passing any of "darwin", "ios", or "ipados" cleans up all three Apple platforms.
	CleanupAllHostMDMProfilesForPlatform(ctx context.Context, platform string) error

	// CleanupStaleNanoRefetchCommands deletes up to 3 nano_enrollment_queue and
	// their corresponding nano_command_results entries for the given enrollment ID
	// and REFETCH command prefix type that were sent and acknowledged/errored
	// more than olderThan ago. The current command UUID is excluded from deletion.
	CleanupStaleNanoRefetchCommands(ctx context.Context, enrollmentID string, commandUUIDPrefix string, currentCommandUUID string, olderThan time.Duration) error

	// IsHostConnectedToFleetMDM verifies if the host has an active Fleet MDM enrollment with this server
	IsHostConnectedToFleetMDM(ctx context.Context, host *Host) (bool, error)

	ListHostCertificates(ctx context.Context, hostID uint, opts ListOptions) ([]*HostCertificateRecord, *PaginationMetadata, error)
	// UpdateHostCertificates ingests certs reported by `origin`. Each call only soft-deletes existing rows whose origin
	// matches, so osquery and MDM ingestion don't clobber each other's view. observedScopes further limits
	// reconciliation to the (source, username) scopes the agent could authoritatively enumerate this run; a nil slice
	// means every scope was observed (macOS keychains and the MDM path), while a non-nil slice (Windows) preserves
	// certificates for scopes it could not see, e.g. a logged-off user.
	UpdateHostCertificates(ctx context.Context, hostID uint, hostUUID string, certs []*HostCertificateRecord, origin HostCertificateOrigin, observedScopes []HostCertificateScope) error

	// SoftDeleteMDMHostCertificatesForUnenrolledHosts soft-deletes MDM-origin
	// cert rows for hosts reporting host_mdm.enrolled=0 — the cron complement to
	// the MDMTurnOff hook for hosts unenrolled without a CheckOut. Returns the
	// count soft-deleted.
	SoftDeleteMDMHostCertificatesForUnenrolledHosts(ctx context.Context) (int64, error)

	// CleanupSoftDeletedHostCertificates hard-deletes host_certificates rows soft-deleted before olderThan, along with their
	// host_certificate_sources rows. Returns the count deleted.
	CleanupSoftDeletedHostCertificates(ctx context.Context, olderThan time.Time) (int64, error)

	// UpsertHostAISessions stores the host's AI agent sessions by (agent, agent session ID), writing only new and
	// changed ones. Stored sessions missing from sessions are kept.
	UpsertHostAISessions(ctx context.Context, hostID uint, sessions []*HostAISession) error
	// ListHostAISessionsNeedingEvents returns up to limit of the host's stored sessions that still need events, latest
	// ended first: those with tool calls after their stored events, and those caught up but with recent undecided
	// events that may have had their decision recorded since they were read (except Cursor sessions, which never
	// record decisions). Sessions whose last few reads returned no events are left out until they are active again.
	// A session with maxEvents events stored is caught up, however many tool calls it has, and calls from maxEvents on
	// aren't read again.
	ListHostAISessionsNeedingEvents(ctx context.Context, hostID uint, limit int, maxEvents uint) ([]*HostAISessionEventsCursor, error)
	// UpsertHostAISessionEvents stores tool calls of the host's stored sessions by (session, tool call index),
	// updating the decision of those already stored, and updates their sessions' event summary. Events of sessions
	// that aren't stored are ignored. requested are the sessions the events were asked for: those with none in events
	// count an empty read.
	UpsertHostAISessionEvents(ctx context.Context, hostID uint, requested []*HostAISessionEventsCursor, events []*HostAISessionEvent) error
	// CleanupHostAISessions deletes the sessions, and their events, of hosts that were deleted, then those last active
	// before before, or, when their end is unknown or in the future, that Fleet last saw change before it. It stops
	// after maxRunTime, leaving the rest for the next run. Returns the count of sessions deleted.
	CleanupHostAISessions(ctx context.Context, before time.Time, maxRunTime time.Duration) (int64, error)
	// ListHostAISessions lists the host's stored AI agent sessions.
	ListHostAISessions(ctx context.Context, hostID uint, opts HostAISessionListOptions) ([]*HostAISession, *PaginationMetadata, error)
	// GetHostAISession returns the host's stored AI agent session with that id, or a not found error if the host has
	// none.
	GetHostAISession(ctx context.Context, hostID, id uint) (*HostAISession, error)
	// ListHostAISessionEvents lists the stored events of an AI agent session, in the order they ran.
	ListHostAISessionEvents(ctx context.Context, aiSessionID uint, opts HostAISessionEventListOptions) ([]*HostAISessionEvent, *PaginationMetadata, error)

	// ProfileHasACMEPayloadForCommand returns the host/profile gating data
	// needed to decide whether an InstallProfile ack should trigger a
	// CertificateList refetch: host platform, profile UUID, whether the
	// delivered profile contains a com.apple.security.acme payload, and
	// whether a refetch is already pending. All gates are computed
	// server-side in a single indexed lookup so the per-ack hot path stays
	// cheap. Substring-matched on the mobileconfig blob; bounded false-
	// positive risk (one redundant CertificateList per false match).
	ProfileHasACMEPayloadForCommand(ctx context.Context, hostUUID, commandUUID string) (ProfileACMECommandResult, error)

	// OktaCACleanupTargetForInstallCommand returns the host ID and target
	// macOS short name needed to schedule the Okta conditional access
	// keychain-cleanup script after a successful InstallProfile ack. The
	// ok return is false when the command's profile is not the Okta CA
	// profile, the host's platform is not darwin, or the host has no
	// per-user MDM enrollment short name on record.
	OktaCACleanupTargetForInstallCommand(ctx context.Context, hostUUID, commandUUID string) (OktaCACleanupTarget, bool, error)

	// AreHostsConnectedToFleetMDM checks each host MDM enrollment with
	// this server and returns a map indexed by the host uuid and a boolean
	// indicating if the enrollment is active.
	//
	// This function exists to prevent n+1 queries when we need to check
	// the MDM status of a list of hosts.
	AreHostsConnectedToFleetMDM(ctx context.Context, hosts []*Host) (map[string]bool, error)

	AggregatedMunkiVersion(ctx context.Context, teamID *uint) ([]AggregatedMunkiVersion, time.Time, error)
	AggregatedMunkiIssues(ctx context.Context, teamID *uint) ([]AggregatedMunkiIssue, time.Time, error)
	AggregatedMDMStatus(ctx context.Context, teamID *uint, platform string) (AggregatedMDMStatus, time.Time, error)
	AggregatedMDMSolutions(ctx context.Context, teamID *uint, platform string) ([]AggregatedMDMSolutions, time.Time, error)
	GenerateAggregatedMunkiAndMDM(ctx context.Context) error

	GetMunkiIssue(ctx context.Context, munkiIssueID uint) (*MunkiIssue, error)
	GetMDMSolution(ctx context.Context, mdmID uint) (*MDMSolution, error)

	OSVersions(ctx context.Context, teamFilter *TeamFilter, platform *string, name *string, version *string) (*OSVersions, error)
	OSVersionsByCVE(ctx context.Context, cve string, teamID *uint) ([]*VulnerableOS, time.Time, error)
	SoftwareByCVE(ctx context.Context, cve string, teamID *uint) ([]*VulnerableSoftware, time.Time, error)
	// OSVersion returns the OSVersion with the provided ID. If teamFilter is not nil, then the OSVersion is filtered.
	// The returned OSVersion is accompanied by the time it was last updated.
	OSVersion(ctx context.Context, osVersionID uint, teamFilter *TeamFilter) (*OSVersion, *time.Time, error)
	UpdateOSVersions(ctx context.Context) error

	///////////////////////////////////////////////////////////////////////////////
	// TargetStore

	// CountHostsInTargets returns the metrics of the hosts in the provided labels, teams, and explicit host IDs.
	CountHostsInTargets(ctx context.Context, filter TeamFilter, targets HostTargets, now time.Time) (TargetMetrics, error)
	// HostIDsInTargets returns the host IDs of the hosts in the provided labels, teams, and explicit host IDs. The
	// returned host IDs should be sorted in ascending order.
	HostIDsInTargets(ctx context.Context, filter TeamFilter, targets HostTargets) ([]uint, error)

	///////////////////////////////////////////////////////////////////////////////
	// PasswordResetStore manages password resets in the Datastore

	NewPasswordResetRequest(ctx context.Context, req *PasswordResetRequest) (*PasswordResetRequest, error)
	DeletePasswordResetRequestsForUser(ctx context.Context, userID uint) error
	FindPasswordResetByToken(ctx context.Context, token string) (*PasswordResetRequest, error)
	// ResetPassword consumes the password reset request matching the given token and
	// applies the new (already-hashed) password to the user, invalidating the user's
	// other outstanding reset requests and all active sessions. A not-found error is
	// returned when the token is unknown, expired, or already consumed.
	ResetPassword(ctx context.Context, token string, user *User) error
	// CleanupExpiredPasswordResetRequests deletes any password reset requests that have expired.
	CleanupExpiredPasswordResetRequests(ctx context.Context) error
	CleanupExpiredEmailChanges(ctx context.Context) error

	///////////////////////////////////////////////////////////////////////////////
	// SessionStore is the abstract interface that all session backends must conform to.

	// SessionByKey returns, given a session key, a session object or an error if one could not be found for the given
	// key
	SessionByKey(ctx context.Context, key string) (*Session, error)

	// SessionByID returns, given a session id, find and return a session object or an error if one could not be found
	// for the given id
	SessionByID(ctx context.Context, id uint) (*Session, error)

	// ListSessionsForUser finds all the active sessions for a given user
	ListSessionsForUser(ctx context.Context, id uint) ([]*Session, error)

	// NewSession creates a new session for the given user and stores it
	NewSession(ctx context.Context, userID uint, sessionKeySize int) (*Session, error)

	// DestroySession destroys the currently tracked session
	DestroySession(ctx context.Context, session *Session) error

	// DestroyAllSessionsForUser destroys all of the sessions for a given user
	DestroyAllSessionsForUser(ctx context.Context, id uint) error

	// MarkSessionAccessed marks the currently tracked session as access to extend expiration
	MarkSessionAccessed(ctx context.Context, session *Session) error

	// SessionByMFAToken redeems an MFA token for a session, and returns the associated user, if that MFA token is valid
	SessionByMFAToken(ctx context.Context, token string, sessionKeySize int) (*Session, *User, error)

	// NewMFAToken creates a new MFA token for a given user and stores it
	NewMFAToken(ctx context.Context, userID uint) (string, error)

	///////////////////////////////////////////////////////////////////////////////
	// AppConfigStore contains method for saving and retrieving application configuration

	NewAppConfig(ctx context.Context, info *AppConfig) (*AppConfig, error)
	SaveAppConfig(ctx context.Context, info *AppConfig) error

	// GetEnrollSecrets gets the enroll secrets for a team (or global if teamID is nil).
	GetEnrollSecrets(ctx context.Context, teamID *uint) ([]*EnrollSecret, error)
	// ApplyEnrollSecrets replaces the current enroll secrets for a team with the provided secrets.
	ApplyEnrollSecrets(ctx context.Context, teamID *uint, secrets []*EnrollSecret) error

	// AggregateEnrollSecretPerTeam returns a slice containing one
	// EnrollSecret per team, plus an EnrollSecret for "no team"
	//
	// If any of the teams doesn't have any enroll secrets, then the
	// corresponcing EnrollSecret.Secret entry will have an empty string
	// value.
	AggregateEnrollSecretPerTeam(ctx context.Context) ([]*EnrollSecret, error)

	// Methods for getting and applying the stored yara rules.
	GetYaraRules(ctx context.Context) ([]YaraRule, error)
	ApplyYaraRules(ctx context.Context, rules []YaraRule) error
	YaraRuleByName(ctx context.Context, name string) (*YaraRule, error)

	///////////////////////////////////////////////////////////////////////////////
	// InviteStore contains the methods for managing user invites in a datastore.

	// NewInvite creates and stores a new invitation in a DB.
	NewInvite(ctx context.Context, i *Invite) (*Invite, error)

	// ListInvites lists all invites in the datastore.
	ListInvites(ctx context.Context, opt ListOptions) ([]*Invite, error)

	// Invite retrieves an invite by its ID.
	Invite(ctx context.Context, id uint) (*Invite, error)

	// InviteByEmail retrieves an invite for a specific email address.
	InviteByEmail(ctx context.Context, email string) (*Invite, error)

	// InviteByToken retrieves and invite using the token string.
	InviteByToken(ctx context.Context, token string) (*Invite, error)

	// DeleteInvite deletes an invitation.
	DeleteInvite(ctx context.Context, id uint) error

	UpdateInvite(ctx context.Context, id uint, i *Invite) (*Invite, error)

	///////////////////////////////////////////////////////////////////////////////
	// ScheduledQueryStore

	// CleanupExpiredHostsBatch deletes up to batchSize hosts that exceeded their expiry window and
	// returns the details of the hosts it deleted. Callers loop until it returns no hosts.
	CleanupExpiredHostsBatch(ctx context.Context, batchSize int) ([]DeletedHostDetails, error)

	///////////////////////////////////////////////////////////////////////////////
	// QueryResultsStore

	// QueryResultRows returns stored results of a query along with the total count of rows matching
	// the filter. opts.OrderKey may be "last_fetched", "host_name", "host_id" or the name of a result
	// column (built-in keys win over a result column with the same name; values sort as strings);
	// opts.MatchQuery matches the host display name and any result column value.
	// Pagination metadata is returned only when opts.IncludeMetadata is set.
	QueryResultRows(ctx context.Context, queryID uint, filter TeamFilter, opts ListOptions) ([]*ScheduledQueryResultRow, int, *PaginationMetadata, error)
	QueryResultRowsForHost(ctx context.Context, queryID, hostID uint) ([]*ScheduledQueryResultRow, error)
	// QueryResultRowsForHostByQuery returns a host's stored rows (including rows with null data) for
	// each of the given queries, read from the replica. Queries with no rows are absent from the result.
	QueryResultRowsForHostByQuery(ctx context.Context, hostID uint, queryIDs []uint) (map[uint][]*StoredQueryResultRow, error)
	// UpdateQueryResultsLastFetched sets last_fetched of the query_results rows with the given IDs to
	// lastFetched, unless it is already more recent. IDs that no longer exist are ignored.
	UpdateQueryResultsLastFetched(ctx context.Context, ids []uint, lastFetched time.Time) error
	// ResultCountsForQueries returns the number of stored rows with data per query. Queries with
	// no rows are absent from the result.
	ResultCountsForQueries(ctx context.Context, queryIDs []uint) (map[uint]int, error)
	// OverwriteQueryResultRows replaces the stored rows of a host for a query. currentCount is the
	// (approximate) number of rows stored for the query across all hosts; if the replacement would
	// push it above maxQueryReportRows nothing is changed and the result is marked rejected.
	OverwriteQueryResultRows(ctx context.Context, rows []*ScheduledQueryResultRow, maxQueryReportRows, currentCount int) (QueryReportWriteResult, error)
	// CleanupDiscardedQueryResults deletes all query results for queries with DiscardData enabled.
	// Used in cleanups_then_aggregation cron to cleanup rows that were inserted immediately
	// after DiscardData was set to true due to query caching.
	CleanupDiscardedQueryResults(ctx context.Context) error
	// CleanupStaleQueryResults deletes query results that an edit hid from reads (see
	// results_valid_from_id) and results of deleted queries.
	CleanupStaleQueryResults(ctx context.Context) error
	// CleanupExcessQueryResultRows deletes query result rows that exceed the maximum allowed per query.
	// It keeps the most recent rows (by id, which correlates with insert order) up to the limit.
	// Deletes are batched to avoid large binlogs and long lock times. This runs as a cron job.
	// Returns a map of query IDs to their current row count after cleanup (for syncing Redis counters).
	CleanupExcessQueryResultRows(ctx context.Context, maxQueryReportRows int, opts ...CleanupExcessQueryResultRowsOptions) (map[uint]int, error)
	// ListHostReports returns the queries/reports associated with the given host, applying
	// the provided options for filtering, sorting, and pagination. teamID is the team of the
	// host (nil for global). ReportClipped is left unset for the service layer to fill in. It
	// returns the list of reports, the total count (without pagination), optional pagination
	// metadata, and any error.
	ListHostReports(ctx context.Context, hostID uint, teamID *uint, hostPlatform string, opts ListHostReportsOptions) ([]*HostReport, int, *PaginationMetadata, error)

	///////////////////////////////////////////////////////////////////////////////
	// TeamStore

	// NewTeam creates a new Team object in the store.
	NewTeam(ctx context.Context, team *Team) (*Team, error)
	// SaveTeam saves any changes to the team.
	SaveTeam(ctx context.Context, team *Team) (*Team, error)
	// UpdateTeamUsers sets the role of each user in set and removes the users in removeIDs from the team, in one
	// transaction. It returns the identity and roles from before the change of each named user that exists, by ID, read
	// under a lock on each user.
	UpdateTeamUsers(ctx context.Context, teamID uint, set []TeamUser, removeIDs []uint) (map[uint]User, error)
	// TeamWithExtras retrieves the Team by ID, including extra fields.
	TeamWithExtras(ctx context.Context, tid uint) (*Team, error)
	// TeamLite retrieves a Team by ID, including only id, created_at, name, filename, description, config fields.
	TeamLite(ctx context.Context, tid uint) (*TeamLite, error)
	// TeamLitesByIDs retrieves the TeamLite of every existing team among ids in
	// one query; deleted IDs are absent from the result. ID 0 ("Unassigned") is
	// synthesized from the default team config.
	TeamLitesByIDs(ctx context.Context, ids []uint) ([]*TeamLite, error)
	// DeleteTeam deletes the Team by ID.
	DeleteTeam(ctx context.Context, tid uint) error
	// HostIDsByTeamID returns the IDs of all hosts in the given team.
	HostIDsByTeamID(ctx context.Context, teamID uint) ([]uint, error)
	// TeamByName retrieves the Team by Name (including extras).
	TeamByName(ctx context.Context, name string) (*Team, error)
	// TeamByFilename retrieves the Team by GitOps filename.
	TeamByFilename(ctx context.Context, filename string) (*Team, error)
	// TeamConflictsWithName returns a team whose id != excludeID and whose name
	// conflicts with the provided name, either because the names are equal
	// under the teams.name collation or because they have the same
	// TeamNameKey. It returns (nil, nil) when no such team exists. Pass
	// excludeID=0 to check against all teams.
	TeamConflictsWithName(ctx context.Context, name string, excludeID uint) (*Team, error)
	// ListTeams lists teams with the ordering and filters in the provided options.
	ListTeams(ctx context.Context, filter TeamFilter, opt ListOptions) ([]*Team, error)
	// TeamsSummary lists id, name and description for all teams.
	TeamsSummary(ctx context.Context) ([]*TeamSummary, error)
	// SearchTeams searches teams using the provided query and ommitting the provided existing selection.
	SearchTeams(ctx context.Context, filter TeamFilter, matchQuery string, omit ...uint) ([]*Team, error)
	// TeamEnrollSecrets lists the enroll secrets for the team.
	TeamEnrollSecrets(ctx context.Context, teamID uint) ([]*EnrollSecret, error)
	// DeleteIntegrationsFromTeams deletes integrations used by teams, as they
	// are being deleted from the global configuration.
	DeleteIntegrationsFromTeams(ctx context.Context, deletedIntgs Integrations) error
	// DefaultTeamConfig returns the configuration for "No Team" hosts.
	DefaultTeamConfig(ctx context.Context) (*TeamConfig, error)
	// SaveDefaultTeamConfig saves the configuration for "No Team" hosts.
	SaveDefaultTeamConfig(ctx context.Context, config *TeamConfig) error
	// TeamExists returns true if a team with the given id exists.
	TeamExists(ctx context.Context, teamID uint) (bool, error)

	///////////////////////////////////////////////////////////////////////////////
	// Software Titles

	ListSoftwareTitles(ctx context.Context, opt SoftwareTitleListOptions, tmFilter TeamFilter) ([]SoftwareTitleListResult, int, *PaginationMetadata, error)
	SoftwareTitleByID(ctx context.Context, id uint, teamID *uint, tmFilter TeamFilter) (*SoftwareTitle, error)
	SoftwareTitleNameForHostFilter(ctx context.Context, id uint, teamID *uint, tmFilter TeamFilter) (name, displayName string, err error)
	// GetSoftwareTitleDisplayName returns the per-team "Software name" override for
	// a software title, or nil if none is set. Used to stamp the override onto
	// install/uninstall/cancel activity records at creation time so later renames
	// don't retroactively change past activities.
	GetSoftwareTitleDisplayName(ctx context.Context, teamID *uint, titleID uint) (*string, error)
	UpdateSoftwareTitleName(ctx context.Context, id uint, name string) error
	ListSoftwareAutoUpdateSchedules(ctx context.Context, teamID uint, source string, optionalFilter ...SoftwareAutoUpdateScheduleFilter) ([]SoftwareAutoUpdateSchedule, error)

	// InsertSoftwareInstallRequest tracks a new request to install the provided
	// software installer in the host. It returns the auto-generated installation
	// uuid.
	InsertSoftwareInstallRequest(ctx context.Context, hostID uint, softwareInstallerID uint, opts HostSoftwareInstallOptions) (string, error)
	// InsertSoftwareUninstallRequest tracks a new request to uninstall the provided
	// software installer on the host. executionID is the script execution ID corresponding to uninstall script
	InsertSoftwareUninstallRequest(ctx context.Context, executionID string, hostID uint, softwareInstallerID uint, selfService bool) error
	// InsertMicrosoftStoreAppInstallRequest queues an install of a Windows App Store app version and returns its install UUID.
	InsertMicrosoftStoreAppInstallRequest(ctx context.Context, hostID, vppAppTeamID uint, opts HostSoftwareInstallOptions) (string, error)
	// InsertMicrosoftStoreAppUninstallRequest queues an uninstall of a Windows App Store app version; executionID is the script's.
	InsertMicrosoftStoreAppUninstallRequest(ctx context.Context, executionID string, hostID, vppAppTeamID uint, selfService bool) error
	// HostHasActiveStoreAppInstall gates fleetd's placeholder download on an activated, unfinished Microsoft Store install.
	HostHasActiveStoreAppInstall(ctx context.Context, hostID uint) (bool, error)
	// MapStoreAppTitlesPending returns title IDs with a queued or activated Microsoft Store install or uninstall on the host.
	MapStoreAppTitlesPending(ctx context.Context, hostID uint) (map[uint]struct{}, error)
	// MapStoreAppTitlesRecentlyInstalled returns title IDs whose Microsoft Store install succeeded in the last seconds.
	MapStoreAppTitlesRecentlyInstalled(ctx context.Context, hostID uint, seconds int) (map[uint]struct{}, error)
	CountHostStoreAppInstallAttempts(ctx context.Context, hostID, vppAppTeamID, policyID uint) (int, error)
	// CountRecentPolicyStoreAppInstallAttempts returns how many policy-triggered installs of a Microsoft Store app version
	// ran on the host in the last window, across retry sequences.
	CountRecentPolicyStoreAppInstallAttempts(ctx context.Context, hostID, vppAppTeamID uint, window time.Duration) (int, error)
	ResetNonPolicyStoreAppInstallAttempts(ctx context.Context, hostID, vppAppTeamID uint) error
	// GetDetailsForUninstallFromExecutionID returns details from a software uninstall execution needed to create the corresponding activity.
	// Non-error returns are: software title name, per-team display name override (nil when none is set), whether the uninstall was self-service,
	// the Microsoft Store ID (nil unless it's a Microsoft Store uninstall, empty when the app version was deleted),
	// and the app version name (empty unless it's a Microsoft Store uninstall whose version still exists).
	GetDetailsForUninstallFromExecutionID(ctx context.Context, executionID string) (string, *string, bool, *string, string, error)

	///////////////////////////////////////////////////////////////////////////////
	// Patch notifications

	// PatchNotificationExistsForApp reports whether a patch notification on this
	// host still has this app to install.
	PatchNotificationExistsForApp(ctx context.Context, hostID uint, softwareTitleID uint) (bool, error)
	// GetHostPatchDeadlineAt returns when the host's earliest open patch deadline notification
	// forces its install, or nil if the host has none.
	GetHostPatchDeadlineAt(ctx context.Context, hostID uint) (*time.Time, error)
	// DisplayedPatchNotificationExistsForApp reports whether this app is on a patch
	// notification the end user has seen that has not queued its install yet.
	DisplayedPatchNotificationExistsForApp(ctx context.Context, hostID uint, softwareTitleID uint) (bool, error)
	// NewPatchNotification adds the patch_notifications row for a notification
	// the notifications context has already created.
	NewPatchNotification(ctx context.Context, notificationUUID string) error
	// AddPatchNotificationApp adds an app, ignoring one already listed.
	AddPatchNotificationApp(ctx context.Context, notificationUUID string, app PatchNotificationApp) error
	// SetPatchNotificationAppsQueued records that this notification put the apps on
	// the host's queue, so a later attempt doesn't queue them again.
	SetPatchNotificationAppsQueued(ctx context.Context, notificationUUID string, softwareTitleIDs []uint) error
	// SetPatchNotificationAppsUpdatedInInventory records that the host's software inventory showed the apps
	// on the installer's version, so the toast shows them as updated.
	SetPatchNotificationAppsUpdatedInInventory(ctx context.Context, notificationUUID string, softwareTitleIDs []uint) error
	// ListPatchNotificationApps returns a notification's apps, with names and icons
	// for the host's fleet.
	ListPatchNotificationApps(ctx context.Context, notificationUUID string) ([]PatchNotificationAppDetail, error)
	// ListPatchNotificationAppInstallStatuses returns the status of the install each
	// app got after it joined the notification, keyed by software title id. An app
	// with no entry has no finished install to report.
	ListPatchNotificationAppInstallStatuses(ctx context.Context, notificationUUID string) (map[uint]SoftwareInstallerStatus, error)
	// ListPatchNotificationAppsForNotifications returns the apps of several
	// notifications at once, keyed by notification uuid, without the names and
	// icons the toast is displayed with.
	ListPatchNotificationAppsForNotifications(ctx context.Context, notificationUUIDs []string) (map[string][]PatchNotificationAppDetail, error)
	// DeletePatchNotificationApps drops apps from a notification, so the reminder
	// stops naming an app the end user already updated.
	DeletePatchNotificationApps(ctx context.Context, notificationUUID string, softwareTitleIDs []uint) error
	// FailPatchNotificationWithNoApps fails a pending or dispatched notification as nothing_to_show
	// unless it has an app to show. It also replaces url_unresolved on one that already failed.
	FailPatchNotificationWithNoApps(ctx context.Context, notificationUUID string) error
	// GetPatchNotification returns a notification's patch row, or nil when it has none.
	GetPatchNotification(ctx context.Context, notificationUUID string) (*PatchNotification, error)
	// SetPatchNotificationInstallAt moves when the patch is forced out to installAt,
	// never earlier, and returns the deadline in effect.
	SetPatchNotificationInstallAt(ctx context.Context, notificationUUID string, installAt time.Time) (time.Time, error)
	// ListPatchNotificationsDue returns the notifications still being delivered
	// whose install_at is at or before the cutoff and that the caller can act on:
	// past install_at, or displayed and waiting on their reminder.
	ListPatchNotificationsDue(ctx context.Context, cutoff time.Time, limit int) ([]PatchNotificationDue, error)

	///////////////////////////////////////////////////////////////////////////////
	// SoftwareStore

	// ListSoftwareForVulnDetection returns all software for the given hostID with only the fields
	// used for vulnerability detection populated (id, name, version, cpe_id, cpe)
	ListSoftwareForVulnDetection(ctx context.Context, filter VulnSoftwareFilter) ([]Software, error)
	// ListSoftwareForVulnDetectionByOSVersion returns all distinct software installed on hosts
	// matching the given OS version, restricted to the given software sources.
	ListSoftwareForVulnDetectionByOSVersion(ctx context.Context, osVer OSVersion, sources []string) ([]Software, error)
	ListSoftwareVulnerabilitiesByHostIDsSource(ctx context.Context, hostIDs []uint, source VulnerabilitySource) (map[uint][]SoftwareVulnerability, error)
	// ListSoftwareVulnerabilitiesBySoftwareIDs returns vulnerabilities for the given software IDs
	// filtered by source. Queries software_cve directly without joining through host_software.
	ListSoftwareVulnerabilitiesBySoftwareIDs(ctx context.Context, softwareIDs []uint, source VulnerabilitySource) ([]SoftwareVulnerability, error)
	LoadHostSoftware(ctx context.Context, host *Host, includeCVEScores bool) error

	AllSoftwareIterator(ctx context.Context, query SoftwareIterQueryOptions) (SoftwareIterator, error)
	// UpsertSoftwareCPEs either inserts new 'software_cpe' entries, or if a now with the same CPE
	// already exists, performs an update operation. Returns the number of rows affected.
	UpsertSoftwareCPEs(ctx context.Context, cpes []SoftwareCPE) (int64, error)
	// DeleteSoftwareCPEs removes entries from 'software_cpe' by matching the software_id in the
	// provided cpes. Returns the number of rows affected.
	DeleteSoftwareCPEs(ctx context.Context, cpes []SoftwareCPE) (int64, error)
	ListSoftwareCPEs(ctx context.Context) ([]SoftwareCPE, error)
	// InsertSoftwareVulnerability will either insert a new vulnerability in the datastore (in which
	// case it will return true) or if a matching record already exists it will update its
	// updated_at timestamp (in which case it will return false).
	InsertSoftwareVulnerability(ctx context.Context, vuln SoftwareVulnerability, source VulnerabilitySource) (bool, error)
	// InsertSoftwareVulnerabilities inserts a batch of vulnerabilities into the datastore.
	// It checks which vulnerabilities are new (not already present) before inserting, and
	// returns only the newly inserted vulnerabilities.
	InsertSoftwareVulnerabilities(ctx context.Context, vulns []SoftwareVulnerability, source VulnerabilitySource) ([]SoftwareVulnerability, error)
	SoftwareByID(ctx context.Context, id uint, teamID *uint, includeCVEScores bool, tmFilter *TeamFilter) (*Software, error)
	// SoftwareLiteByID returns the name and version
	// of a software entry by ID without applying fleet(team)-scoped filtering.
	// Intentionally allows callers to discover the software name and version
	// even if the software is not present on their team.
	//
	// Only use for use cases where exposing the existence of a software version is acceptable.
	SoftwareLiteByID(ctx context.Context, id uint) (SoftwareLite, error)
	// ListSoftwareByHostIDShort lists software by host ID, but does not include CPEs or vulnerabilites.
	// It is meant to be used when only minimal software fields are required eg when updating host software.
	ListSoftwareByHostIDShort(ctx context.Context, hostID uint) ([]Software, error)
	// SyncHostsSoftware calculates the number of hosts having each
	// software installed and stores that information in the software_host_counts
	// table.
	//
	// After aggregation, it cleans up unused software (e.g. software installed
	// on removed hosts, software uninstalled on hosts, etc.)
	SyncHostsSoftware(ctx context.Context, updatedAt time.Time) error

	// CleanupSoftwareTitles cleans up any software titles (software_titles table)
	// that are no longer associated with any software version (software table).
	//
	// It is intended to be run after SyncHostsSoftware.
	CleanupSoftwareTitles(ctx context.Context) error

	// SyncHostsSoftwareTitles calculates the number of hosts having each
	// software_title installed and stores that information in the
	// software_titles_host_counts table.
	SyncHostsSoftwareTitles(ctx context.Context, updatedAt time.Time) error

	// HostVulnSummariesBySoftwareIDs returns a list of all hosts that have at least one of the
	// specified Software installed. Includes the path were the software was installed.
	HostVulnSummariesBySoftwareIDs(ctx context.Context, softwareIDs []uint) ([]HostVulnerabilitySummary, error)
	// *DEPRECATED use HostVulnSummariesBySoftwareIDs instead* HostsByCVE
	// returns a list of all hosts that have at least one software suceptible to the provided CVE.
	// Includes the path were the software was installed.
	HostsByCVE(ctx context.Context, cve string) ([]HostVulnerabilitySummary, error)
	InsertCVEMeta(ctx context.Context, cveMeta []CVEMeta) error
	ListCVEs(ctx context.Context, maxAge time.Duration) ([]CVEMeta, error)
	// ListPublishedCVEs returns the CVE and published date of each of cves that NVD has published.
	ListPublishedCVEs(ctx context.Context, cves []string) ([]CVEMeta, error)

	ListHostSoftware(ctx context.Context, host *Host, opts HostSoftwareTitleListOptions) ([]*HostSoftwareWithInstaller, *PaginationMetadata, error)

	// IsSoftwareInstallerLabelScoped returns whether or not the given installerID is scoped to the
	// given host ID by labels.
	IsSoftwareInstallerLabelScoped(ctx context.Context, installerID, hostID uint) (bool, error)

	// IsInHouseAppLabelScoped returns whether or not the given inHouseAppID is scoped to the given hostID by labels.
	IsInHouseAppLabelScoped(ctx context.Context, inHouseAppID, hostID uint) (bool, error)

	GetUnverifiedInHouseAppInstallsForHost(ctx context.Context, hostUUID string) ([]*HostVPPSoftwareInstall, error)
	SetInHouseAppInstallAsVerified(ctx context.Context, hostID uint, installUUID, verificationUUID string) error
	SetInHouseAppInstallAsFailed(ctx context.Context, hostID uint, installUUID, verificationUUID string) error
	ReplaceInHouseAppInstallVerificationUUID(ctx context.Context, oldVerifyUUID, verifyCommandUUID string) error
	GetPastActivityDataForInHouseAppInstall(ctx context.Context, commandResults *mdm.CommandResults) (*User, *ActivityTypeInstalledSoftware, error)

	// SetHostSoftwareInstallResult records the result of a software installation
	SetHostSoftwareInstallResult(ctx context.Context, result *HostSoftwareInstallResultPayload, attemptNumber *int) (wasCanceled bool, err error)

	// IncrementHostPolicyAutomationRunCount adds one finished run of a policy automation on a host to
	// host_policy_automation_run_counts, under the type of the activity written for the run.
	IncrementHostPolicyAutomationRunCount(ctx context.Context, policyID uint, hostID uint, activity ActivityDetails, succeeded bool) error

	// CreateIntermediateInstallFailureRecord creates a completed failure record for an
	// installation attempt that will be retried, while keeping the original pending.
	// It returns a deterministic execution ID for the failure record (unique per base
	// install UUID and retry ordinal) to support idempotency, and the original install it
	// copied from. This method is for persistence/bookkeeping only and must not be used to
	// trigger user-visible side effects.
	CreateIntermediateInstallFailureRecord(ctx context.Context, result *HostSoftwareInstallResultPayload) (string, *HostSoftwareInstallerResult, error)

	// Software categories — per-fleet, user-managed categories used to group
	// software (e.g. for the self-service UI).
	ListSoftwareCategories(ctx context.Context, teamID uint) ([]SoftwareCategory, error)
	SoftwareCategory(ctx context.Context, id uint) (*SoftwareCategory, error)
	// NewSoftwareCategory creates a new category for software.
	NewSoftwareCategory(ctx context.Context, teamID uint, name string) (*SoftwareCategory, error)
	// BatchNewSoftwareCategories inserts multiple categories for a fleet.
	BatchNewSoftwareCategories(ctx context.Context, teamID uint, names []string) error
	UpdateSoftwareCategory(ctx context.Context, id uint, name string) (*SoftwareCategory, error)
	DeleteSoftwareCategory(ctx context.Context, id uint) error
	// GetSoftwareCategoryNameToIDMap returns a map of software category names to their IDs for the given names on a team.
	// Only categories that exist in the database are included in the map.
	GetSoftwareCategoryNameToIDMap(ctx context.Context, teamID uint, names []string) (map[string]uint, error)
	// GetCategoriesForSoftwareTitles takes a set of software title IDs and returns a map
	// from the title IDs to the categories assigned to the installers for those titles.
	GetCategoriesForSoftwareTitles(ctx context.Context, softwareTitleIDs []uint, team_id *uint) (map[uint][]string, error)

	// GetCategoriesForSoftwareInstallers returns categories keyed by installer ID,
	// unmerged (unlike GetCategoriesForSoftwareTitles) so packages keep their own.
	GetCategoriesForSoftwareInstallers(ctx context.Context, installerIDs []uint) (map[uint][]string, error)

	// GetPatchDeadlineSettings returns the fleet's settings, or the default when none are stored.
	GetPatchDeadlineSettings(ctx context.Context, teamID uint) (*PatchDeadlineSettings, error)
	// SetPatchDeadlineSettings inserts or replaces the fleet's settings.
	SetPatchDeadlineSettings(ctx context.Context, settings PatchDeadlineSettings) error

	// GetSoftwareTitlesForInstallAll returns the self-service software titles available
	// to queue for the host's "install all" action, in alphabetical order, optionally
	// scoped to a category and/or a name-match query (same semantics as the self-service
	// list endpoint).
	GetSoftwareTitlesForInstallAll(ctx context.Context, host *Host, categoryID *uint, matchQuery string) ([]*HostSoftwareWithInstaller, *string, error)

	// AssociateMDMInstallToVerificationUUID updates the verification command UUID associated with the
	// given install attempt (InstallApplication command).
	// It will attempt to update both VPP and in-house app installs (only one will succeed since the command UUIDs are unique).
	AssociateMDMInstallToVerificationUUID(ctx context.Context, installUUID, verifyCommandUUID, hostUUID string) error
	// SetVPPInstallAsVerified marks the VPP app install attempt as "verified" (Fleet has validated
	// that it's installed on the device).
	SetVPPInstallAsVerified(ctx context.Context, hostID uint, installUUID, verificationUUID string) error
	// ReplaceVPPInstallVerificationUUID replaces the verification command UUID for all
	// VPP app install attempts were related to oldVerifyUUID.
	ReplaceVPPInstallVerificationUUID(ctx context.Context, oldVerifyUUID, verifyCommandUUID string) error
	// IsHostPendingMDMInstallVerification checks if a host has a pending VPP or in-house install verification command.
	IsHostPendingMDMInstallVerification(ctx context.Context, hostUUID string) (bool, error)
	// GetUnverifiedVPPInstallsForHost gets unverified HostVPPSoftwareInstalls by host UUID.
	GetUnverifiedVPPInstallsForHost(ctx context.Context, verificationUUID string) ([]*HostVPPSoftwareInstall, error)
	// SetVPPInstallAsFailed marks a VPP app install attempt as failed (Fleet couldn't validate that
	// it was installed on the host).
	SetVPPInstallAsFailed(ctx context.Context, hostID uint, installUUID, verificationUUID string) error
	MarkAllPendingAppleVPPAndInHouseInstallsAsFailed(ctx context.Context, jobName string) error

	CheckConflictingInstallerExists(ctx context.Context, teamID *uint, bundleIdentifier, platform string) (bool, error)
	CheckConflictingInHouseAppExists(ctx context.Context, teamID *uint, bundleIdentifier, platform string) (bool, error)

	// CheckAndroidWebAppNameExistsOnTeam checks if a different Android web app
	// with the given name already exists on the specified team (via vpp_apps_teams + vpp_apps).
	// The excludeAdamID param excludes the app being added/updated from the check.
	CheckAndroidWebAppNameExistsOnTeam(ctx context.Context, teamID *uint, name string, excludeAdamID string) (bool, error)

	///////////////////////////////////////////////////////////////////////////////
	// OperatingSystemsStore

	// GetHostOperatingSystem returns the operating system information
	// for a given host.
	GetHostOperatingSystem(ctx context.Context, hostID uint) (*OperatingSystem, error)
	// ListOperationsSystems returns all operating systems (id, name, version)
	ListOperatingSystems(ctx context.Context) ([]OperatingSystem, error)
	// ListOperatingSystemsForPlatform returns all operating systems for the given platform.
	// Supported values for platform are: "darwin" and "windows"
	ListOperatingSystemsForPlatform(ctx context.Context, platform string) ([]OperatingSystem, error)
	// UpdateHostOperatingSystem updates the `host_operating_system` table
	// for the given host ID with the ID of the operating system associated
	// with the given name, version, arch, and kernel version in the
	// `operating_systems` table.
	//
	// If the `operating_systems` table does not already include a record
	// associated with the given name, version, arch, and kernel version,
	// a new record is also created.
	UpdateHostOperatingSystem(ctx context.Context, hostID uint, hostOS OperatingSystem) error
	// CleanupHostOperatingSystems removes records from the host_operating_system table that are
	// associated with any non-existent host (e.g., expired hosts) and removes records from the
	// operating_systems table that no longer associated with any host (e.g., all hosts have
	// upgraded from a prior version).
	CleanupHostOperatingSystems(ctx context.Context) error

	// MDMTurnOff updates Fleet host information related to MDM when a host turns
	// off MDM. Anything related to the protocol itself is managed separately. It
	// returns the users and corresponding activities that may need to be created
	// as a result of turning off MDM. The host's Google conditional access names are
	// queued for unmarking.
	MDMTurnOff(ctx context.Context, uuid string) (users []*User, activities []ActivityDetails, err error)

	///////////////////////////////////////////////////////////////////////////////
	// ActivitiesStore

	ListHostUpcomingActivities(ctx context.Context, hostID uint, opt ListOptions) ([]*UpcomingActivity, *PaginationMetadata, error)
	CancelHostUpcomingActivity(ctx context.Context, hostID uint, executionID string) (ActivityDetails, error)
	BatchCancelAllHostUpcomingActivities(ctx context.Context, hostID uint) ([]ActivityDetails, error)
	IsExecutionPendingForHost(ctx context.Context, hostID uint, scriptID uint) (bool, error)
	GetHostUpcomingActivityMeta(ctx context.Context, hostID uint, executionID string) (*UpcomingActivityMeta, error)
	// UnblockHostsUpcomingActivityQueue activates the queue of up to maxHosts
	// hosts that have pending activities but none activated. When
	// skipFleetInitiated is true, hosts waiting solely on deferred
	// fleet-initiated activities are left for ReleaseFleetInitiatedUpcomingActivities
	// so its per-minute budget isn't bypassed.
	UnblockHostsUpcomingActivityQueue(ctx context.Context, maxHosts int, skipFleetInitiated bool) (int, error)
	// ReleaseFleetInitiatedUpcomingActivities activates the queue of up to
	// maxHosts hosts whose pending fleet-initiated activities were enqueued
	// with deferred activation (policy automations), oldest first. It is the
	// release valve for the activity.fleet_initiated_release_per_minute budget.
	ReleaseFleetInitiatedUpcomingActivities(ctx context.Context, maxHosts int) (int, error)
	// ReapStuckActivatedMDMInstalls fails App Store and in-house app installs that have been
	// activated longer than olderThan and can no longer make progress, releasing the activity
	// queue each one is holding. See ReapStuckMDMInstalls for why such an install blocks a queue
	// that UnblockHostsUpcomingActivityQueue cannot rescue.
	//
	// It returns one entry per install it failed. Emitting the activities and updating any setup
	// experience step is left to the caller.
	ReapStuckActivatedMDMInstalls(ctx context.Context, olderThan time.Duration, maxHosts int) ([]ReapedMDMInstall, error)
	// ActivateNextUpcomingActivityForHost activates the next upcoming activity for the given host.
	// fromCompletedExecID is the execution ID of the activity that just completed (if any).
	ActivateNextUpcomingActivityForHost(ctx context.Context, hostID uint, fromCompletedExecID string) error

	///////////////////////////////////////////////////////////////////////////////
	// StatisticsStore

	ShouldSendStatistics(ctx context.Context, frequency time.Duration, config config.FleetConfig) (StatisticsPayload, bool, error)
	RecordStatisticsSent(ctx context.Context) error
	// CleanupStatistics executes cleanup tasks to be performed upon successful transmission of
	// statistics.
	CleanupStatistics(ctx context.Context) error
	// GetTableRowCounts returns approximate DB row counts for all tables in a map indexed by table name
	GetTableRowCounts(ctx context.Context) (map[string]uint, error)

	///////////////////////////////////////////////////////////////////////////////
	// GlobalPoliciesStore

	// ApplyPolicySpecs applies a list of policies (likely from a yaml file) to the datastore. Existing policies are updated,
	// and new policies are created.
	ApplyPolicySpecs(ctx context.Context, authorID uint, specs []*PolicySpec) error

	NewGlobalPolicy(ctx context.Context, authorID *uint, args PolicyPayload) (*Policy, error)
	Policy(ctx context.Context, id uint) (*Policy, error)
	PolicyLite(ctx context.Context, id uint) (*PolicyLite, error)
	ListPolicyAutomationActivities(ctx context.Context, policyID uint, filter TeamFilter, opts ListOptions, status string, hostID *uint) ([]*PolicyAutomationActivity, *PaginationMetadata, error)

	// SavePolicy updates some fields of the given policy on the datastore.
	//
	// It is also used to update team policies.
	SavePolicy(ctx context.Context, p *Policy, shouldRemoveAllPolicyMemberships bool, removePolicyStats bool) error
	// ResetPolicy clears pass/fail results: deletes policy_stats, resets automation retry attempts, and requests the
	// removal of all policy_membership rows, which the policy_membership_cleanup schedule does. Identical to a
	// query-change side-effect.
	ResetPolicy(ctx context.Context, policyID uint) error
	// ResetPolicyForHost clears a single host's pass/fail result for the policy and
	// resets its automation retry attempts atomically, then refreshes the policy's counts
	// on a best-effort basis (a failed refresh is logged, not returned).
	ResetPolicyForHost(ctx context.Context, hostID, policyID uint) error

	ListGlobalPolicies(ctx context.Context, opts ListOptions, platform string) ([]*Policy, error)
	PoliciesByID(ctx context.Context, ids []uint) (map[uint]*Policy, error)
	// DeleteGlobalPolicies deletes the policies from every read at once; CleanupPendingPolicyMembership removes their
	// rows later.
	DeleteGlobalPolicies(ctx context.Context, ids []uint) ([]uint, error)
	UpdateHostPolicyCounts(ctx context.Context) error

	PolicyQueriesForHost(ctx context.Context, host *Host) (map[string]string, error)

	// PolicyQueriesForHostFiltered is PolicyQueriesForHost restricted to the given policy IDs. It is used to un-skip only the
	// setup-experience-gating policies for a host in setup experience, rather than the host's entire team policy set.
	PolicyQueriesForHostFiltered(ctx context.Context, host *Host, policyIDs []uint) (map[string]string, error)

	// GetSetupExperiencePolicyResult returns the host's fresh (recorded at or after `since`) pass/fail result for the given
	// gating policy, or nil if there is no fresh definitive result yet. Used by setup experience to gate an install.
	GetSetupExperiencePolicyResult(ctx context.Context, hostID, policyID uint, since time.Time) (*bool, error)

	// ClearHostPolicyMembershipForPolicies deletes the host's policy_membership rows for the given policies, so the next report
	// writes a fresh row and advances updated_at. Used at setup-experience enqueue time for the gating policies.
	ClearHostPolicyMembershipForPolicies(ctx context.Context, hostID uint, policyIDs []uint) error

	// ClearHostPolicyUpdatedAt resets the host's policy_updated_at to a stale sentinel so its full policy set re-runs promptly.
	// Used after a setup-experience gating policy result is consumed (setup reports only the gated subset).
	ClearHostPolicyUpdatedAt(ctx context.Context, hostID uint) error

	// GetTeamHostsPolicyMemberships returns the hosts that belong to the given team and their pass/fail statuses
	// around the provided policyIDs.
	// 	- Returns hosts of the team that are failing one or more of the provided policies.
	//	- Returns hosts of the team that are passing all the policies (or are not running any of the provided policies)
	//	  and have a calendar event scheduled.
	GetTeamHostsPolicyMemberships(ctx context.Context, domain string, teamID uint, policyIDs []uint,
		hostID *uint) ([]HostPolicyMembershipData, error)
	// GetPoliciesWithAssociatedInstaller returns team policies that have an associated installer.
	GetPoliciesWithAssociatedInstaller(ctx context.Context, teamID uint, policyIDs []uint) ([]PolicySoftwareInstallerData, error)
	// GetPoliciesWithAssociatedVPP returns team policies that have an associated VPP app
	GetPoliciesWithAssociatedVPP(ctx context.Context, teamID uint, policyIDs []uint) ([]PolicyVPPData, error)
	GetPoliciesWithAssociatedScript(ctx context.Context, teamID uint, policyIDs []uint) ([]PolicyScriptData, error)
	GetPoliciesWithAssociatedProfile(ctx context.Context, teamID uint, policyIDs []uint) ([]PolicyProfileData, error)
	// ResetPolicyAutomationRetryAttemptsForHost marks all prior policy automation
	// script/install attempts on this host as "old sequence" (attempt_number=0)
	// for the given policies. Used when continuous_automations_enabled triggers
	// a new automation run while the policy is still failing, so that the new
	// attempt restarts the retry sequence at 1 instead of inheriting the cap
	// from the previous sequence.
	ResetPolicyAutomationRetryAttemptsForHost(ctx context.Context, hostID uint, policyIDs []uint) error
	GetCalendarPolicies(ctx context.Context, teamID uint) ([]PolicyCalendarData, error)
	// GetPoliciesForConditionalAccess returns the team policies that are configured for "Conditional access".
	GetPoliciesForConditionalAccess(ctx context.Context, teamID uint, platform string) ([]uint, error)
	// GetPatchPolicy returns the patch policy associated with the title id
	GetPatchPolicy(ctx context.Context, teamID *uint, titleID uint) (*PatchPolicyData, error)
	// SyncPatchPolicyQueries regenerates each patch policy's query from its title's
	// active Fleet-maintained app installer, clearing the results of any policy whose
	// query changed. A failure on one policy doesn't stop the others.
	SyncPatchPolicyQueries(ctx context.Context) error

	// ConditionalAccessBypassDevice lets the host skip the conditional access check next time it fails
	ConditionalAccessBypassDevice(ctx context.Context, hostID uint) error
	// ConditionalAccessConsumeBypass consumes the bypass checks and consumes any conditional access
	// bypass a device has. If a bypass is present, it will return the time the bypass was enabled.
	// If a bypass is not present, it will return nil.
	ConditionalAccessConsumeBypass(ctx context.Context, hostID uint) (*time.Time, error)
	// ConditionalAccessClearBypasses clears all conditional access bypasses from the database
	ConditionalAccessClearBypasses(ctx context.Context) error
	// ConditionalAccessBypassedAt returns the time the bypass was enabled for a host, or nil if no bypass exists
	ConditionalAccessBypassedAt(ctx context.Context, hostID uint) (*time.Time, error)

	// SetHostGoogleDeviceID binds the host to its device ID in Google for the customer, stores the
	// device's DeviceUser names as pending, and reports whether the stored value changed. A change also
	// clears the host's registration token, so a sign-in started before it can't finish. Setting the
	// stored value again is a no-op, a different value returns a *HostGoogleDeviceIDConflictError, a
	// value bound to another host returns a 409 error, and a name stored on another host returns a
	// *GoogleConditionalAccessDeviceUserConflictError. Nothing is written on an error. An empty
	// customerID matches every customer, so a row keeps the one it has. Names need a customer:
	// passing some without one is an error.
	SetHostGoogleDeviceID(ctx context.Context, hostUUID, customerID, googleDeviceID string, names []string) (bool, error)
	// GetHostGoogleDeviceID returns the host's device ID in Google, or "" if it is not set or it was
	// set for a customer other than customerID. An empty customerID matches every customer.
	GetHostGoogleDeviceID(ctx context.Context, hostUUID, customerID string) (string, error)
	// DeleteHostGoogleDeviceID removes the host's device ID in Google if it's still googleDeviceID,
	// queues the host's names for the UNMANAGED write, and reports whether it did.
	DeleteHostGoogleDeviceID(ctx context.Context, hostUUID, googleDeviceID string) (bool, error)

	// MigrateTables creates and migrates the table schemas
	MigrateTables(ctx context.Context) error
	// MigrationStatus returns nil if migrations are complete, and an error if migrations need to be run.
	MigrationStatus(ctx context.Context) (*MigrationStatus, error)

	ListSoftware(ctx context.Context, opt SoftwareListOptions) ([]Software, *PaginationMetadata, error)
	CountSoftware(ctx context.Context, opt SoftwareListOptions) (int, error)
	// DeleteSoftwareVulnerabilities deletes the given list of vulnerabilities identified by CPE+CVE.
	DeleteSoftwareVulnerabilities(ctx context.Context, vulnerabilities []SoftwareVulnerability) error
	// DeleteOutOfDateVulnerabilities deletes 'software_cve' entries from the provided source where
	// the updated_at timestamp is older than the provided timestamp
	DeleteOutOfDateVulnerabilities(ctx context.Context, source VulnerabilitySource, olderThan time.Time) error
	// DeleteOrphanedSoftwareVulnerabilities deletes 'software_cve' entries where the software_id
	// no longer has any associated hosts in 'host_software'.
	DeleteOrphanedSoftwareVulnerabilities(ctx context.Context) error

	///////////////////////////////////////////////////////////////////////////////
	// Calendar events

	CreateOrUpdateCalendarEvent(ctx context.Context, uuid string, email string, startTime time.Time, endTime time.Time, data []byte,
		timeZone *string, hostID uint, webhookStatus CalendarWebhookStatus) (*CalendarEvent, error)
	GetCalendarEvent(ctx context.Context, email string) (*CalendarEvent, error)
	GetCalendarEventDetailsByUUID(ctx context.Context, uuid string) (*CalendarEventDetails, error)
	DeleteCalendarEvent(ctx context.Context, calendarEventID uint) error
	UpdateCalendarEvent(ctx context.Context, calendarEventID uint, uuid string, startTime time.Time, endTime time.Time, data []byte,
		timeZone *string) error
	GetHostCalendarEvent(ctx context.Context, hostID uint) (*HostCalendarEvent, *CalendarEvent, error)
	GetHostCalendarEventByEmail(ctx context.Context, email string) (*HostCalendarEvent, *CalendarEvent, error)
	UpdateHostCalendarWebhookStatus(ctx context.Context, hostID uint, status CalendarWebhookStatus) error
	ListCalendarEvents(ctx context.Context, teamID *uint) ([]*CalendarEvent, error)
	ListOutOfDateCalendarEvents(ctx context.Context, t time.Time) ([]*CalendarEvent, error)

	///////////////////////////////////////////////////////////////////////////////
	// Team Policies

	NewTeamPolicy(ctx context.Context, teamID uint, authorID *uint, args PolicyPayload) (*Policy, error)
	ListTeamPolicies(ctx context.Context, teamID uint, opts ListOptions, iopts ListOptions, automationType PolicyAutomationType, platform string) (teamPolicies, inheritedPolicies []*Policy, err error)
	ListMergedTeamPolicies(ctx context.Context, teamID uint, opts ListOptions, automationType PolicyAutomationType, platform string) ([]*Policy, error)
	// ListPoliciesInScope lists the policies of a scope (nil teamID is "All fleets", 0 is "Unassigned"). With
	// mergeInherited, a fleet's list also has the "All fleets" policies, with the host counts of the fleet's hosts.
	ListPoliciesInScope(ctx context.Context, teamID *uint, mergeInherited bool, opts ListOptions, filter PolicyListFilter) ([]*Policy, error)
	// CountPoliciesInScope counts the policies ListPoliciesInScope returns.
	CountPoliciesInScope(ctx context.Context, teamID *uint, mergeInherited bool, matchQuery string, filter PolicyListFilter) (int, error)

	// DeleteTeamPolicies deletes the fleet's policies from every read at once; CleanupPendingPolicyMembership removes
	// their rows later.
	DeleteTeamPolicies(ctx context.Context, teamID uint, ids []uint) ([]uint, error)
	TeamPolicy(ctx context.Context, teamID uint, policyID uint) (*Policy, error)

	// CleanupPolicyMembership removes the results of hosts that policies updated in the last 24 hours no longer target.
	CleanupPolicyMembership(ctx context.Context, now time.Time) error
	// CleanupPendingPolicyMembership removes deleted policies and runs the policy result cleanups that policy changes
	// requested.
	CleanupPendingPolicyMembership(ctx context.Context) error
	// IsPolicyFailing checks if a policy is currently failing for a given host.
	IsPolicyFailing(ctx context.Context, policyID, hostID uint) (bool, error)
	// CountHostSoftwareInstallAttempts counts how many install attempts exist for a specific
	// host, software installer, and policy combination. Used to calculate attempt_number.
	CountHostSoftwareInstallAttempts(ctx context.Context, hostID, softwareInstallerID, policyID uint) (int, error)
	// ResetNonPolicyInstallAttempts resets the attempt_number for all non-policy install attempts
	// for a given host and software installer so that a new install starts fresh.
	ResetNonPolicyInstallAttempts(ctx context.Context, hostID, softwareInstallerID uint) error
	// CountHostScriptAttempts counts how many script execution attempts exist for a specific
	// host, script, and policy combination. Used to calculate attempt_number.
	CountHostScriptAttempts(ctx context.Context, hostID, scriptID, policyID uint) (int, error)
	// IncrementPolicyViolationDays increments the aggregate count of policy violation days. One
	// policy violation day is added for each policy that a host is failing as of the time the count
	// is incremented. The count only increments once per 24-hour interval. If the interval has not
	// elapsed, IncrementPolicyViolationDays returns nil without incrementing the count.
	IncrementPolicyViolationDays(ctx context.Context) error
	// InitializePolicyViolationDays sets the aggregated count of policy violation days to zero. If
	// a record of the count already exists, its `created_at` timestamp is updated to the current timestamp.
	InitializePolicyViolationDays(ctx context.Context) error

	// IncrementAIGeneratedProfileCount adds one to the cumulative count of configuration profiles generated
	// for platform ("apple" or "windows") that is reported in usage statistics.
	IncrementAIGeneratedProfileCount(ctx context.Context, platform string) error

	///////////////////////////////////////////////////////////////////////////////
	// Locking

	// Lock tries to get an atomic lock on an instance named with `name`
	// and an `owner` identified by a random string per instance.
	// Subsequently locking the same resource name for the same owner
	// renews the lock expiration.
	// It returns true, nil if it managed to obtain a lock on the instance.
	// false and potentially an error otherwise.
	// This must not be blocking.
	Lock(ctx context.Context, name string, owner string, expiration time.Duration) (bool, error)
	// Unlock tries to unlock the lock by that `name` for the specified
	// `owner`. Unlocking when not holding the lock shouldn't error
	Unlock(ctx context.Context, name string, owner string) error
	// DBLocks returns the current database transaction lock waits information.
	DBLocks(ctx context.Context) ([]*DBLock, error)

	///////////////////////////////////////////////////////////////////////////////
	// Cron Stats

	// GetLatestCronStats returns a slice of no more than two cron stats records, where index 0 (if
	// present) is the most recently created scheduled run, and index 1 (if present) represents a
	// triggered run that is currently pending.
	GetLatestCronStats(ctx context.Context, name string) ([]CronStats, error)
	// InsertCronStats inserts cron stats for the named cron schedule.
	InsertCronStats(ctx context.Context, statsType CronStatsType, name string, instance string, status CronStatsStatus) (int, error)
	// UpdateCronStats updates the status of the identified cron stats record.
	UpdateCronStats(ctx context.Context, id int, status CronStatsStatus, cronErrors *CronScheduleErrors) error
	// ClaimCronStats transitions a queued cron stats record to the given status
	// and updates the instance to the worker that claimed it.
	ClaimCronStats(ctx context.Context, id int, instance string, status CronStatsStatus) error
	// UpdateAllCronStatsForInstance updates all records for the identified instance with the
	// specified statuses
	UpdateAllCronStatsForInstance(ctx context.Context, instance string, fromStatus CronStatsStatus, toStatus CronStatsStatus) error
	// CleanupCronStats cleans up expired cron stats.
	CleanupCronStats(ctx context.Context) error

	///////////////////////////////////////////////////////////////////////////////
	// Aggregated Stats

	UpdateQueryAggregatedStats(ctx context.Context) error

	// DeleteOrphanedQueryStats deletes the stats of reports that no longer exist.
	DeleteOrphanedQueryStats(ctx context.Context) error

	///////////////////////////////////////////////////////////////////////////////
	// Following are the set of APIs used by osquery hosts:
	// TODO(lucas): Move them to a separate datastore or abstraction, to avoid
	// future developers trying to use user-datastore APIs on the host requests.
	// The user-datastore APIs (all the above) are generally more expensive and
	// load data that is not necessary for osquery hosts.
	///////////////////////////////////////////////////////////////////////////////

	// LoadHostByNodeKey loads the whole host identified by the node key.
	// If the node key is invalid it returns a NotFoundError.
	LoadHostByNodeKey(ctx context.Context, nodeKey string) (*Host, error)

	// LoadHostByOrbitNodeKey loads the whole host identified by the node key.
	// If the node key is invalid it returns a NotFoundError.
	LoadHostByOrbitNodeKey(ctx context.Context, nodeKey string) (*Host, error)

	// HostLite will load the primary data of the host with the given id.
	// We define "primary data" as all host information except the
	// details (like cpu, memory, gigs_disk_space_available, etc.).
	//
	// If the host doesn't exist, a NotFoundError is returned.
	HostLite(ctx context.Context, hostID uint) (*Host, error)

	// UpdateHostOsqueryIntervals updates the osquery intervals of a host.
	UpdateHostOsqueryIntervals(ctx context.Context, hostID uint, intervals HostOsqueryIntervals) error

	// TeamAgentOptions loads the agents options of a team.
	TeamAgentOptions(ctx context.Context, teamID uint) (*json.RawMessage, error)

	// TeamFeatures loads the features enabled for a team.
	TeamFeatures(ctx context.Context, teamID uint) (*Features, error)

	// TeamMDMConfig loads the MDM config for a team.
	TeamMDMConfig(ctx context.Context, teamID uint) (*TeamMDM, error)

	// SaveHostPackStats stores (and updates) the pack's scheduled queries stats of a host.
	SaveHostPackStats(ctx context.Context, teamID *uint, hostID uint, stats []PackStats) error

	// UpdateHostSoftware updates the software list of a host.
	// The update consists of deleting existing entries that are not in the given `software`
	// slice, updating existing entries and inserting new entries.
	// Returns a struct with the current installed software on the host (pre-mutations) plus all
	// mutations performed: what was inserted and what was removed.
	UpdateHostSoftware(ctx context.Context, hostID uint, software []Software, opts ...UpdateHostSoftwareOption) (*UpdateHostSoftwareDBResult, error)

	// MarkSoftwareAsAITool flags the stored software rows matching the given software (by
	// checksum) as AI tools. It never clears the flag.
	MarkSoftwareAsAITool(ctx context.Context, software []Software) error

	// UpdateHostSoftwareInstalledPaths looks at all software for 'hostID' and based on the contents of
	// 'reported', either inserts, updates or deletes the corresponding entries in the
	// 'host_software_installed_paths' table. 'reported' is keyed by
	// 'installed_path\0team_identifier\0cdhash_sha256\0executable_sha256\0executable_path\0software.ToUniqueStr()',
	// see HostSoftwareInstalledPathKey. Its value is the executables a Homebrew keg installs, and
	// is nil for every other software. 'mutationResults' contains the software inventory of
	// the host (pre-mutations) and the mutations performed after calling 'UpdateHostSoftware',
	// it is used as DB optimization.
	//
	// TODO(lucas): We should amend UpdateHostSoftwareInstalledPaths to just accept raw information
	// otherwise the caller has to assemble the reported set the same way in all places where it's used.
	UpdateHostSoftwareInstalledPaths(ctx context.Context, hostID uint, reported map[string]ExecutableHashes, mutationResults *UpdateHostSoftwareDBResult) error

	// UpdateHost updates a host.
	UpdateHost(ctx context.Context, host *Host) error

	// UpdateHostRefetchRequested updates a host's refetch requested field.
	UpdateHostRefetchRequested(ctx context.Context, hostID uint, value bool) error

	// UpdateHostRefetchCriticalQueriesUntil updates a host's refetch critical queries until field.
	UpdateHostRefetchCriticalQueriesUntil(ctx context.Context, hostID uint, until *time.Time) error

	// ExtendHostOrbitDebugUntil writes `until` only when it is later than the
	// current value (or NULL): idempotent, never shortens an existing override.
	ExtendHostOrbitDebugUntil(ctx context.Context, hostID uint, until time.Time) error

	// FlippingPoliciesForHost fetches the policies with incoming results and returns:
	//	- a list of "new" failing policies; "new" here means those that fail on their first
	//	run, and those that were passing on the previous run and are failing on the incoming execution.
	//	- a list of "new" passing policies; "new" here means those that failed on a previous
	//	run and are passing now.
	//
	// "Failure" here means the policy query executed successfully but didn't return any rows,
	// so policies that did not execute (incomingResults with nil bool) are ignored.
	FlippingPoliciesForHost(ctx context.Context, hostID uint, incomingResults map[uint]*bool) (newFailing []uint, newPassing []uint, err error)

	// RecordPolicyQueryExecutions records the execution results of the policies for the given host.
	// Even if `results` is empty, the host's `policy_updated_at` will be updated.
	// If newlyPassingPolicyIDs is non-nil, it contains the IDs of policies that flipped from failing to passing
	// and is used directly instead of calling FlippingPoliciesForHost internally. This allows callers that have
	// already computed flipping policies to avoid a redundant database query.
	//
	// It returns the host's stale policy IDs: policies with a stored policy_membership row but
	// no incoming result. It does NOT delete those rows; whether they can be deleted is the
	// caller's decision, since only the caller knows whether `results` is the host's complete
	// set of in-scope policy results (e.g. hosts in setup experience are sent a filtered
	// subset of policy queries).
	RecordPolicyQueryExecutions(ctx context.Context, host *Host, results map[uint]*bool, updated time.Time, deferredSaveHost bool, newlyPassingPolicyIDs []uint) (stalePolicyIDs []uint, err error)

	// RecordLabelQueryExecutions saves the results of label queries. The results map is a map of label id -> whether or
	// not the label matches. The time parameter is the timestamp to save with the query execution.
	RecordLabelQueryExecutions(ctx context.Context, host *Host, results map[uint]*bool, t time.Time, deferredSaveHost bool) error

	// RecordLabelQueryExecutionsWithChanges is RecordLabelQueryExecutions, also reporting whether any label membership
	// row was added or removed.
	RecordLabelQueryExecutionsWithChanges(ctx context.Context, host *Host, results map[uint]*bool, t time.Time, deferredSaveHost bool) (membershipChanged bool, err error)

	// SaveHostUsers updates the user list of a host.
	// The update consists of deleting existing entries that are not in the given `users`
	// slice, updating existing entries and inserting new entries.
	SaveHostUsers(ctx context.Context, hostID uint, users []HostUser) error

	// SaveHostAdditional updates the additional queries results of a host.
	SaveHostAdditional(ctx context.Context, hostID uint, additional *json.RawMessage) error

	SetOrUpdateMunkiInfo(ctx context.Context, hostID uint, version string, errors, warnings []string) error
	SetOrUpdateMDMData(ctx context.Context, hostID uint, isServer, enrolled bool, serverURL string, installedFromDep bool, name string, fleetEnrollRef string, personalType PersonalEnrollmentType) error
	// UpdateMDMData updates the `enrolled` field of the host with the given ID.
	UpdateMDMData(ctx context.Context, hostID uint, enrolled bool) error
	// UpdateMDMInstalledFromDEP updates the `installed_from_dep` field of the host with the given ID.
	UpdateMDMInstalledFromDEP(ctx context.Context, hostID uint, installedFromDep bool) error
	// GetHostEmails returns the emails associated with the provided host for a given source, such as "google_chrome_profiles"
	GetHostEmails(ctx context.Context, hostUUID string, source string) ([]string, error)
	// SetOrUpdateHostDisksSpace sets or updates the gigs_total_disk_space and gigs_all_disk_space
	// fields for a host. gigs_all_disk_space should should only be non-nil for Linux hosts
	SetOrUpdateHostDisksSpace(ctx context.Context, hostID uint, gigsAvailable, percentAvailable, gigsTotal float64, gigsAll *float64) error

	// SetOrUpdateHostMDMAppleDeviceVitals persists the iOS/iPadOS vitals parsed
	// from a DeviceInformation command ack into host_mdm_apple_device_vitals
	// and host_mdm_apple_service_subscriptions.
	SetOrUpdateHostMDMAppleDeviceVitals(ctx context.Context, hostUUID string, vitals MDMAppleDeviceVitals) error
	// LoadHostMDMAppleDeviceVitals populates host's HostMDMAppleDeviceVitals
	// fields from host_mdm_apple_device_vitals and
	// host_mdm_apple_service_subscriptions. Callers are responsible for only
	// calling this for iOS/iPadOS hosts.
	LoadHostMDMAppleDeviceVitals(ctx context.Context, host *Host) error

	// SetOrUpdateHostMDMAndroidDeviceVitals persists the Android vitals
	// extracted from an AMAPI status report into
	// host_mdm_android_device_vitals.
	SetOrUpdateHostMDMAndroidDeviceVitals(ctx context.Context, hostUUID string, vitals MDMAndroidDeviceVitals) error
	// SetHostAndroidAgentVitals records the vitals the Fleet Android agent
	// reported into host_android_agent_vitals. Only the vitals present in
	// vitals are written; the others keep their previous value.
	SetHostAndroidAgentVitals(ctx context.Context, hostUUID string, vitals AndroidAgentVitals) error
	// SetAndroidHostIPs sets the public and private IP addresses of an Android
	// host, which AMAPI doesn't report and the Fleet Android agent does. An
	// empty IP keeps the host's current one. It reports whether either IP
	// changed.
	SetAndroidHostIPs(ctx context.Context, hostID uint, publicIP, primaryIP string) (changed bool, err error)
	// LoadHostMDMAndroidDeviceVitals populates host's
	// HostMDMAndroidDeviceVitals fields from host_mdm_android_device_vitals
	// and its HostAndroidAgentVitals fields from host_android_agent_vitals.
	// Callers are responsible for only calling this for Android hosts.
	LoadHostMDMAndroidDeviceVitals(ctx context.Context, host *Host) error

	GetConfigEnableDiskEncryption(ctx context.Context, teamID *uint) (DiskEncryptionConfig, error)
	// SetOrUpdateHostDiskBitLockerProtectors records whether the volume has a key protector able to release the volume master key
	// at boot, and whether it has a TPM PIN protector.
	SetOrUpdateHostDiskBitLockerProtectors(ctx context.Context, hostID uint, bootProtectorSet, tpmPINSet bool) error
	SetOrUpdateHostDisksEncryption(ctx context.Context, hostID uint, encrypted bool, bitlockerProtectionStatus *int) error
	// SetOrUpdateHostDiskEncryptionKey sets the base64, encrypted key for
	// a host, returns whether the current key was archived or not due to the current one being updated/replaced.
	SetOrUpdateHostDiskEncryptionKey(ctx context.Context, host *Host, encryptedBase64Key, clientError string, decryptable *bool) (bool, error)
	// SaveLUKSData sets base64'd encrypted LUKS passphrase (or TPM-backed FDE
	// recovery key), key slot, and salt data for a host that has successfully
	// escrowed disk encryption data, returns whether the current key was
	// archived or not due to the current one being updated/replaced. keySlot
	// and salt are empty/nil for recovery-key escrow, where snapd owns the LUKS
	// key slots.
	SaveLUKSData(ctx context.Context, host *Host, encryptedBase64Passphrase string, encryptedBase64Salt string, keySlot *uint) (bool, error)
	// DeleteLUKSData deletes the LUKS encryption key associated with the provided host ID and key slot.
	DeleteLUKSData(ctx context.Context, hostID, keySlot uint) error

	// SetOrUpdateHostBitLockerProtectionOutcome records what the agent did about a volume that was encrypted but
	// unprotected, and why.
	SetOrUpdateHostBitLockerProtectionOutcome(
		ctx context.Context, hostID uint, outcome DiskEncryptionProtectionOutcome, protectionError string,
	) error

	// GetUnverifiedDiskEncryptionKeys returns all the encryption keys that
	// are collected but their decryptable status is not known yet (ie:
	// we're able to decrypt the key using a private key in the server)
	GetUnverifiedDiskEncryptionKeys(ctx context.Context) ([]HostDiskEncryptionKey, error)
	// SetHostsDiskEncryptionKeyStatus sets the encryptable status for the set
	// of encription keys provided
	SetHostsDiskEncryptionKeyStatus(ctx context.Context, hostIDs []uint, decryptable bool, threshold time.Time) error
	// GetHostDiskEncryptionKey returns the encryption key information for a given host
	GetHostDiskEncryptionKey(ctx context.Context, hostID uint) (*HostDiskEncryptionKey, error)
	// GetHostArchivedDiskEncryptionKey returns the archived disk encryption key for the given host ID.
	// It accepts the allowArchivedSerialLookup flag to indicate whether to allow falling back to using the host's serial number when checking the archived disk encryption key.
	GetHostArchivedDiskEncryptionKey(ctx context.Context, host *Host, allowArchivedSerialLookup bool) (*HostArchivedDiskEncryptionKey, error)
	// IsHostDiskEncryptionKeyArchived returns true if there is a disk encryption key archived
	// for the given host ID.
	IsHostDiskEncryptionKeyArchived(ctx context.Context, hostID uint) (bool, error)
	// SetHostDiskEncryptionKeyRotationCommand records cmdUUID as the host's pending FileVault key rotation. It
	// returns false without writing when a rotation is already pending, so the in-progress check is atomic with
	// the write.
	SetHostDiskEncryptionKeyRotationCommand(ctx context.Context, hostID uint, cmdUUID string) (bool, error)
	// ClearHostDiskEncryptionKeyRotationCommand clears the pending rotation only if it still points at cmdUUID, so
	// a late result for a superseded command is a no-op.
	ClearHostDiskEncryptionKeyRotationCommand(ctx context.Context, hostID uint, cmdUUID string) error
	// ClearStaleHostDiskEncryptionKeyRotationCommand clears the pending rotation cmdUUID only if it was requested
	// more than olderThan ago. It returns false when nothing was cleared.
	ClearStaleHostDiskEncryptionKeyRotationCommand(ctx context.Context, hostID uint, cmdUUID string, olderThan time.Duration) (bool, error)
	// FailHostDiskEncryptionKeyRotation clears the pending rotation cmdUUID and marks the stored key as not
	// decryptable, which prompts the end user to regenerate it through Escrow Buddy. It returns false when cmdUUID
	// is not the host's pending rotation.
	FailHostDiskEncryptionKeyRotation(ctx context.Context, hostID uint, cmdUUID string) (bool, error)
	// GetHostByDiskEncryptionKeyRotationCommand returns the host whose pending FileVault key rotation is cmdUUID,
	// or a not found error.
	GetHostByDiskEncryptionKeyRotationCommand(ctx context.Context, cmdUUID string) (*Host, error)
	// ReplaceHostDiskEncryptionKeyBlob swaps the stored ciphertext for another encryption of the same key, only if
	// the stored ciphertext is still currentBase64Encrypted. It leaves decryptable and updated_at unchanged, clears the
	// legacy WSTEP marker, does not archive the blob, and returns false when nothing matched.
	ReplaceHostDiskEncryptionKeyBlob(ctx context.Context, hostID uint, currentBase64Encrypted, newBase64Encrypted string) (bool, error)
	// ListWSTEPEncryptedDiskEncryptionKeys returns up to limit Windows keys still encrypted to the WSTEP certificate by
	// an older release and not yet marked undecryptable, ordered by host ID after afterHostID.
	ListWSTEPEncryptedDiskEncryptionKeys(ctx context.Context, afterHostID uint, limit int) ([]HostDiskEncryptionKey, error)
	// ListWSTEPEncryptedArchivedDiskEncryptionKeys is the archive counterpart, ordered by row ID after afterID.
	ListWSTEPEncryptedArchivedDiskEncryptionKeys(ctx context.Context, afterID uint, limit int) ([]HostArchivedDiskEncryptionKey, error)
	// ReplaceWSTEPEncryptedArchivedDiskEncryptionKey swaps an archived key for its server private key encryption and
	// clears the marker, only if the stored ciphertext is still currentBase64Encrypted. Passing the same ciphertext
	// clears the marker alone. It returns false when nothing matched.
	ReplaceWSTEPEncryptedArchivedDiskEncryptionKey(ctx context.Context, id uint, currentBase64Encrypted, newBase64Encrypted string) (bool, error)
	// MarkWindowsDiskEncryptionKeysUndecryptable sets decryptable to false on the given keys, matched by host and
	// stored ciphertext, which makes the server ask those hosts to escrow a new key. It also takes them out of the
	// legacy queue. updated_at is unchanged.
	MarkWindowsDiskEncryptionKeysUndecryptable(ctx context.Context, keys []HostDiskEncryptionKey) error
	// IsHostDiskEncryptionKeyRotationInProgress reports whether the host's pending FileVault key rotation cmdUUID
	// is still queued with no terminal result, or was requested less than staleAfter ago.
	IsHostDiskEncryptionKeyRotationInProgress(ctx context.Context, hostID uint, hostUUID, cmdUUID string, staleAfter time.Duration) (bool, error)
	// GetHostEscrowState reports whether a LUKS escrow request is queued and how long ago the agent
	// last showed activity on one in flight. No row means the zero state.
	GetHostEscrowState(ctx context.Context, hostID uint) (*HostEscrowState, error)
	// MarkEscrowSentToAgent moves the queued escrow request to in flight: it clears the pending
	// flag so the notification is delivered once, and stamps when the agent took it.
	MarkEscrowSentToAgent(ctx context.Context, hostID uint) error
	// SetEscrowInFlight refreshes the in-flight state (true, only for a host still in flight) or ends
	// it without recording a key or an error (false, for a dismissed or timed-out prompt).
	SetEscrowInFlight(ctx context.Context, hostID uint, inFlight bool) error
	ReportEscrowError(ctx context.Context, hostID uint, err string) error
	QueueEscrow(ctx context.Context, hostID uint) error
	AssertHasNoEncryptionKeyStored(ctx context.Context, hostID uint) error

	// QueueBitLockerPINRequest stores an end user's BitLocker startup PIN. Replaces any earlier submission for the host, and raises
	// the pending flag on the host's Windows MDM enrollment row in the same transaction so the orbit config poll sees it.
	QueueBitLockerPINRequest(ctx context.Context, host *Host, encryptedPIN string) error
	// GetBitLockerPINRequest returns where a host's PIN submission stands, for the My device page to poll. It never
	// returns the PIN, and reports notFound when the host has no submission.
	GetBitLockerPINRequest(ctx context.Context, hostID uint) (*HostBitLockerPINRequest, error)
	// TakeBitLockerPINRequest returns the encrypted PIN exactly once and clears it.
	TakeBitLockerPINRequest(ctx context.Context, host *Host) (encryptedPIN string, requestUUID string, err error)
	// SetBitLockerPINRequestOutcome records what the agent did with the PIN.
	SetBitLockerPINRequestOutcome(ctx context.Context, host *Host, requestUUID string, outcome BitLockerPINRequestStatus, clientError string) error
	// DeleteBitLockerPINRequest drops a host's PIN submission.
	DeleteBitLockerPINRequest(ctx context.Context, host *Host) error
	// CleanupExpiredBitLockerPINRequests discards the ciphertext of submissions the agent never collected and marks
	// them timed out, so an offline or re-enrolled host does not leave a PIN sitting in the database indefinitely.
	CleanupExpiredBitLockerPINRequests(ctx context.Context) error

	// GetHostCertAssociationsToExpire retrieves host certificate
	// associations that are close to expire and don't have a renewal in
	// progress based on the provided arguments.
	GetHostCertAssociationsToExpire(ctx context.Context, expiryDays, limit int) ([]SCEPIdentityAssociation, error)
	// ExcludeHostCertAssociationsFromRenewal, marks each assocs row with renewal_excluded_at to avoid them being picked up and occupying the renew window.
	ExcludeHostCertAssociationsFromRenewal(ctx context.Context, assocs []SCEPIdentityAssociation) error

	// ClearCertRenewalExclusions clears all certificate renewal exclusions currently set in nano_cert_auth_associations,
	// so they are picked up on the next run.
	ClearCertRenewalExclusions(ctx context.Context) error
	// ResetPendingCertRenewals actively cancels any in-flight certificate renewals.
	ResetPendingCertRenewals(ctx context.Context) error

	// GetDeviceInfoForACMERenewal retrieves the device information for ACMERenewal based on the provided host UUIDs.
	GetDeviceInfoForACMERenewal(ctx context.Context, hostUUIDs []string) ([]DeviceInfoForACMERenewal, error)

	// SetCommandForPendingSCEPRenewal tracks the command used to renew a scep certificate
	SetCommandForPendingSCEPRenewal(ctx context.Context, assocs []SCEPIdentityAssociation, cmdUUID string) error

	// CleanSCEPRenewRefs cleans all references after a successful SCEP renewal.
	CleanSCEPRenewRefs(ctx context.Context, hostUUID string) error

	// UpdateVerificationHostMacOSProfiles updates status of macOS profiles installed on a given
	// host. The toVerify, toFail, and toRetry slices contain the identifiers of the profiles that
	// should be verified, failed, and retried, respectively. For each profile in the toRetry slice,
	// the retries count is incremented by 1 and the status is set to null so that an install
	// profile command is enqueued the next time the profile manager cron runs.
	UpdateHostMDMProfilesVerification(ctx context.Context, host *Host, toVerify, toFail, toRetry []string) error
	// GetHostMDMProfilesExpected returns the expected MDM profiles for a given host. The map is
	// keyed by the profile identifier.
	GetHostMDMProfilesExpectedForVerification(ctx context.Context, host *Host) (map[string]*ExpectedMDMProfile, error)
	// GetHostMDMProfilesRetryCounts returns a list of MDM profile retry counts for a given host.
	GetHostMDMProfilesRetryCounts(ctx context.Context, host *Host) ([]HostMDMProfileRetryCount, error)
	// GetHostMDMProfileRetryCountByCommandUUID returns the retry count for the specified
	// host UUID and command UUID.
	GetHostMDMProfileRetryCountByCommandUUID(ctx context.Context, host *Host, cmdUUID string) (HostMDMProfileRetryCount, error)

	// SetOrUpdateHostOrbitInfo inserts of updates the orbit info for a host
	SetOrUpdateHostOrbitInfo(
		ctx context.Context, hostID uint, version string, desktopVersion sql.NullString, scriptsEnabled sql.NullBool,
	) error

	GetHostOrbitInfo(ctx context.Context, hostID uint) (*HostOrbitInfo, error)

	ReplaceHostDeviceMapping(ctx context.Context, id uint, mappings []*HostDeviceMapping, source string) error

	// ReplaceHostBatteries creates or updates the battery mappings of a host.
	ReplaceHostBatteries(ctx context.Context, id uint, mappings []*HostBattery) error

	// VerifyEnrollSecret checks that the provided secret matches an active enroll secret. If it is successfully
	// matched, that secret is returned. Otherwise, a NotFoundError is returned.
	VerifyEnrollSecret(ctx context.Context, secret string) (*EnrollSecret, error)

	// IsEnrollSecretAvailable checks if the provided secret is available for enrollment.
	IsEnrollSecretAvailable(ctx context.Context, secret string, isNew bool, teamID *uint) (bool, error)

	// GetHostOneTimeEnrollSecret returns the one-time enroll secret row matching
	// the given secret value, or a NotFoundError. It reads from the primary
	// because secrets are minted moments before they are presented.
	GetHostOneTimeEnrollSecret(ctx context.Context, secret string) (*HostOneTimeEnrollSecret, error)
	// CleanupHostOneTimeEnrollSecrets removes spent secrets that have been
	// superseded by a newer secret for the same host, and secrets whose host no
	// longer exists. It returns the number of rows deleted.
	CleanupHostOneTimeEnrollSecrets(ctx context.Context) (int64, error)
	// MintAndroidOneTimeEnrollSecret returns the one-time enroll secret for the given Android host's Fleet agent, reusing the
	// host's unconsumed secret if there is one and minting a new one otherwise.
	MintAndroidOneTimeEnrollSecret(ctx context.Context, hostID uint) (string, error)

	// EnrollOsquery will enroll a new host with the given identifier, setting the node key, and team. Implementations of
	// this method should respect the provided host enrollment cooldown, by returning an error if the host has enrolled
	// within the cooldown period.
	EnrollOsquery(ctx context.Context, opts ...DatastoreEnrollOsqueryOption) (*Host, error)

	// EnrollOrbit will enroll a new orbit instance.
	//	- If an entry for the host exists (osquery enrolled first) then it will update the host's orbit node key and team.
	//	- If an entry for the host doesn't exist (osquery enrolls later) then it will create a new entry in the hosts table.
	EnrollOrbit(ctx context.Context, opts ...DatastoreEnrollOrbitOption) (*Host, error)

	// HostPreviouslyOrbitEnrolled reports whether a host matching the given orbit enrollment identifiers already exists in
	// Fleet and was previously orbit-enrolled (i.e. it has an orbit node key).
	HostPreviouslyOrbitEnrolled(ctx context.Context, hostInfo OrbitHostInfo, isMDMEnabled bool) (bool, error)

	// WindowsZeroTouchHoldAllowed reports whether an orbit enrollment that asks for Windows zero-touch setup may be held: the
	// matching host is a Windows host that Autopilot didn't register, and is still in zero-touch setup, or no other host has its
	// UUID and it's back from a reset (which the caller decides) or new or never reported osquery with no work started. If not,
	// refusal is one of the WindowsZeroTouchRefused reasons.
	WindowsZeroTouchHoldAllowed(ctx context.Context, hostInfo OrbitHostInfo, isMDMEnabled, afterReset bool) (allowed bool, refusal string,
		err error)

	// HostAgentEnrolled reports whether orbit or osquery has enrolled as the host, which then holds a node key on either plane.
	// Security checks must pass a ctxdb.RequirePrimary context, since a replica can lag an enrollment.
	HostAgentEnrolled(ctx context.Context, hostID uint) (bool, error)

	// OtherMDMHostIDWithUUID returns the ID of a host other than excludeHostID that has the given UUID and an Apple or Windows
	// MDM enrollment, or 0 if there is none.
	OtherMDMHostIDWithUUID(ctx context.Context, uuid string, excludeHostID uint) (uint, error)

	SerialUpdateHost(ctx context.Context, host *Host) error

	///////////////////////////////////////////////////////////////////////////////
	// JobStore

	// NewJob inserts a new job into the jobs table (queue).
	NewJob(ctx context.Context, job *Job) (*Job, error)

	// GetQueuedJobs gets queued jobs from the jobs table (queue) ready to be
	// processed. If now is the zero time, the current time will be used.
	GetQueuedJobs(ctx context.Context, maxNumJobs int, now time.Time) ([]*Job, error)

	// GetFilteredQueuedJobs gets queued jobs from the jobs table (queue) ready to be
	// processed, filtered by job names.
	GetFilteredQueuedJobs(ctx context.Context, maxNumJobs int, now time.Time, jobNames []string) ([]*Job, error)

	// UpdateJobs updates an existing job. Call this after processing a job.
	UpdateJob(ctx context.Context, id uint, job *Job) (*Job, error)

	// CleanupWorkerJobs deletes jobs in a final state that are older than the
	// provided durations. It returns the number of jobs deleted and an error.
	CleanupWorkerJobs(ctx context.Context, failedSince, completedSince time.Duration) (int64, error)

	// GetJob returns a job from the database
	GetJob(ctx context.Context, jobID uint) (*Job, error)

	// HasQueuedJobWithArgs reports whether a job with the given name and
	// args (compared as JSON values) currently exists in the jobs table in
	// state JobStateQueued. Used by callers that need at-most-one pending
	// job per (name, args) tuple — e.g. dedup of historical-data scrub
	// enqueues across rapid disable/enable toggles.
	HasQueuedJobWithArgs(ctx context.Context, name string, args json.RawMessage) (bool, error)

	///////////////////////////////////////////////////////////////////////////////
	// Debug

	InnoDBStatus(ctx context.Context) (string, error)
	ProcessList(ctx context.Context) ([]MySQLProcess, error)

	///////////////////////////////////////////////////////////////////////////////
	// OperatingSystemVulnerabilities Store
	ListOSVulnerabilitiesByOS(ctx context.Context, osID uint) ([]OSVulnerability, error)
	// ListVulnsByOsNameAndVersion fetches vulnerabilities for a single OS version. If maxVulnerabilities is provided,
	// limits the number of vulnerabilities returned while still providing the total count.
	ListVulnsByOsNameAndVersion(ctx context.Context, name, version string, includeCVSS bool, teamID *uint, maxVulnerabilities *int) (OSVulnerabilitiesWithCount, error)
	// ListVulnsByMultipleOSVersions is an optimized batch query that fetches vulnerabilities for multiple OS versions
	// in a single efficient operation. If maxVulnerabilities is provided, limits the number of vulnerabilities returned
	// per OS version while still providing the total count.
	ListVulnsByMultipleOSVersions(ctx context.Context, osVersions []OSVersion, includeCVSS bool, teamID *uint, maxVulnerabilities *int) (map[string]OSVulnerabilitiesWithCount, error)
	InsertOSVulnerabilities(ctx context.Context, vulnerabilities []OSVulnerability, source VulnerabilitySource) (int64, error)
	DeleteOSVulnerabilities(ctx context.Context, vulnerabilities []OSVulnerability) error
	// InsertOSVulnerability will either insert a new vulnerability in the datastore (in which
	// case it will return true) or if a matching record already exists it will update its
	// updated_at timestamp (in which case it will return false).
	InsertOSVulnerability(ctx context.Context, vuln OSVulnerability, source VulnerabilitySource) (bool, error)
	// DeleteOutOfDateOSVulnerabilities deletes 'operating_system_vulnerabilities' entries from the provided source where
	// the updated_at timestamp is older than the supplied timestamp
	DeleteOutOfDateOSVulnerabilities(ctx context.Context, source VulnerabilitySource, olderThan time.Time) error
	// DeleteOrphanedOSVulnerabilities deletes 'operating_system_vulnerabilities' entries where the operating_system_id
	// no longer has any associated hosts in 'host_operating_system'.
	DeleteOrphanedOSVulnerabilities(ctx context.Context) error

	ListKernelsByOS(ctx context.Context, osID uint, teamID *uint) ([]*Kernel, error)

	InsertKernelSoftwareMapping(ctx context.Context) error

	///////////////////////////////////////////////////////////////////////////////
	// Vulnerabilities

	// ListVulnerabilities returns a list of unique vulnerabilities based on the provided options.
	ListVulnerabilities(ctx context.Context, opt VulnListOptions) ([]VulnerabilityWithMetadata, *PaginationMetadata, error)
	// Vulnerability returns the vulnerability corresponding to the specified CVE ID
	Vulnerability(ctx context.Context, cve string, teamID *uint, includeCVEScores bool) (*VulnerabilityWithMetadata, error)
	// CountVulnerabilities returns the number of unique vulnerabilities based on the provided
	// options.
	CountVulnerabilities(ctx context.Context, opt VulnListOptions) (uint, error)
	// UpdateVulnerabilityHostCounts updates hosts counts for all vulnerabilities.  maxRoutines signifies the number of
	// goroutines to use for processing parallel database queries.
	UpdateVulnerabilityHostCounts(ctx context.Context, maxRoutines int) error
	// IsCVEKnownToFleet checks if the provided CVE is known to Fleet.
	IsCVEKnownToFleet(ctx context.Context, cve string) (bool, error)

	///////////////////////////////////////////////////////////////////////////////
	// Apple MDM

	// NewMDMAppleConfigProfile creates and returns a new configuration profile.
	NewMDMAppleConfigProfile(ctx context.Context, p MDMAppleConfigProfile, usesFleetVars []FleetVarName) (*MDMAppleConfigProfile, error)

	// UpdateMDMAppleConfigProfile updates an existing profile's contents (if
	// p.Mobileconfig is non-empty) and/or label targeting in place.
	// p.Identifier must match the existing profile's; p.Name may change along
	// with the content, matching GitOps's identifier-keyed upsert convention.
	UpdateMDMAppleConfigProfile(ctx context.Context, p MDMAppleConfigProfile, usesFleetVars []FleetVarName) (*MDMAppleConfigProfile, error)

	// BulkUpsertMDMAppleConfigProfiles inserts or updates a configuration
	// profiles in bulk with the current payload.
	//
	// Be careful when using this for user actions, you generally want to
	// use NewMDMAppleConfigProfile/DeleteMDMAppleConfigProfile or the
	// batch insert/delete counterparts. With the current product vision,
	// this is mainly aimed to internal usage within the Fleet server.
	BulkUpsertMDMAppleConfigProfiles(ctx context.Context, payload []*MDMAppleConfigProfile) error

	// GetMDMAppleConfigProfile returns the mdm config profile corresponding to the specified
	// profile uuid.
	GetMDMAppleConfigProfile(ctx context.Context, profileUUID string) (*MDMAppleConfigProfile, error)
	// GetMDMAppleConfigProfileByTeamAndIdentifier returns the profile with the
	// given payload identifier for the team (nil for "no team"), or a
	// NotFoundError.
	GetMDMAppleConfigProfileByTeamAndIdentifier(ctx context.Context, teamID *uint, profileIdentifier string) (*MDMAppleConfigProfile, error)

	// GetMDMAppleDeclaration returns the declaration corresponding to the specified uuid.
	GetMDMAppleDeclaration(ctx context.Context, declUUID string) (*MDMAppleDeclaration, error)

	// ListMDMAppleConfigProfiles lists mdm config profiles associated with the specified team id.
	// For global config profiles, specify nil as the team id.
	ListMDMAppleConfigProfiles(ctx context.Context, teamID *uint) ([]*MDMAppleConfigProfile, error)

	// DeleteMDMAppleConfigProfile deletes the mdm config profile corresponding
	// to the specified profile uuid.
	DeleteMDMAppleConfigProfile(ctx context.Context, profileUUID string) error
	// DeleteMDMAppleDeclaration deletes the mdm declaration corresponding
	// to the specified declaration uuid.
	DeleteMDMAppleDeclaration(ctx context.Context, declUUID string) error

	// DeleteMDMAppleDeclartionByName deletes a DDM profile by its name for the
	// specified team (or no team).
	//
	// Returns nil, nil if the declaration with name on teamID doesn't exist.
	DeleteMDMAppleDeclarationByName(ctx context.Context, teamID *uint, name string) error

	// BulkDeleteMDMAppleHostsConfigProfiles deletes the given host profile
	// rows. Rows with AdoptedByProfileUUID set first hand their managed
	// certificate rows to that profile.
	BulkDeleteMDMAppleHostsConfigProfiles(ctx context.Context, payload []*MDMAppleProfilePayload) error

	// DeleteMDMAppleConfigProfileByTeamAndIdentifier deletes a configuration
	// profile using the unique key defined by `team_id` and `identifier`
	DeleteMDMAppleConfigProfileByTeamAndIdentifier(ctx context.Context, teamID *uint, profileIdentifier string) error

	// UpsertMDMAppleFleetConfigProfile inserts or updates a Fleet-controlled
	// configuration profile by its `team_id` and `identifier`, keeping the
	// existing `profile_uuid` so hosts see a changed payload rather than a
	// different profile. Re-writing identical bytes leaves the row untouched, so
	// profile reconciliation stays a no-op.
	UpsertMDMAppleFleetConfigProfile(ctx context.Context, p MDMAppleConfigProfile) error

	// GetHostMDMAppleProfiles returns the MDM profile information for the specified host UUID.
	GetHostMDMAppleProfiles(ctx context.Context, hostUUID string) ([]HostMDMAppleProfile, error)

	CleanupDiskEncryptionKeysOnTeamChange(ctx context.Context, hostIDs []uint, newTeamID *uint) error

	// NewMDMAppleEnrollmentProfile creates and returns new enrollment profile.
	// Such enrollment profiles allow devices to enroll to Fleet MDM.
	NewMDMAppleEnrollmentProfile(ctx context.Context, enrollmentPayload MDMAppleEnrollmentProfilePayload) (*MDMAppleEnrollmentProfile, error)

	// GetMDMAppleEnrollmentProfileByToken loads the enrollment profile from its secret token, or
	// from its previous token until that expires.
	GetMDMAppleEnrollmentProfileByToken(ctx context.Context, token string) (*MDMAppleEnrollmentProfile, error)

	// RotateMDMAppleAutomaticEnrollmentToken replaces the automatic enrollment profile's token with
	// newToken. The current token becomes the previous token, valid for gracePeriod, or is
	// discarded if gracePeriod is 0. profileUpdateJob is queued in the same transaction. It returns
	// when the previous token expires, or nil if it was discarded, and a not found error if there is
	// no automatic enrollment profile with a token.
	RotateMDMAppleAutomaticEnrollmentToken(ctx context.Context, newToken string, gracePeriod time.Duration, profileUpdateJob *Job) (previousTokenExpiresAt *time.Time, err error)

	// GetMDMAppleEnrollmentProfileByType loads the enrollment profile from its type (e.g. manual, automatic).
	GetMDMAppleEnrollmentProfileByType(ctx context.Context, typ MDMAppleEnrollmentType) (*MDMAppleEnrollmentProfile, error)

	// GetMDMAppleCommandResults returns the execution results of a command identified by a
	// CommandUUID. If a hostUUID is provided, it filters the results for that host.
	GetMDMAppleCommandResults(ctx context.Context, commandUUID string, hostUUID string) ([]*MDMCommandResult, error)

	// GetVPPCommandResults returns the execution results of a command identified by a CommandUUID,
	// only if the command corresponds to a VPP software (un)install for the specified host (else error notFound)
	GetVPPCommandResults(ctx context.Context, commandUUID string, hostUUID string) ([]*MDMCommandResult, error)

	// UpsertMDMAppleHostDEPAssignments ensures there's an entry in
	// `host_dep_assignments` for all the provided hosts. mdmMigrationDeadlinesByHostID
	// should include migration deadlines from the DEP API for any hosts that had one set
	UpsertMDMAppleHostDEPAssignments(ctx context.Context, hosts []Host, abmTokenID uint, mdmMigrationDeadlinesByHostID map[uint]time.Time) error

	// IngestMDMAppleDevicesFromDEPSync creates new Fleet host records for MDM-enrolled devices that are
	// not already enrolled in Fleet. It returns the number of hosts created, and an error.
	IngestMDMAppleDevicesFromDEPSync(ctx context.Context, devices []godep.Device, abmTokenID uint, defaultTeams ABDefaultTeams) (int64, error)

	// SetHostMDMMigrationCompleted sets a host's DEP record's migration as having completed by setting the
	// completed migration timestamp equal to the migration deadline timestamp. Once set, the host is no
	// longer considered to be migrating, even if ABM later reports a different deadline.
	SetHostMDMMigrationCompleted(ctx context.Context, hostID uint) error

	// IngestMDMAppleDeviceFromOTAEnrollment creates new host records for
	// MDM-enrolled devices via OTA that are not already enrolled in Fleet. It
	// returns the IdP account the host was linked to before, empty if none.
	IngestMDMAppleDeviceFromOTAEnrollment(ctx context.Context, teamID *uint, idpUUID string, deviceInfo MDMAppleMachineInfo, personalType PersonalEnrollmentType, opts ...MDMAppleIngestOption) (previousAcctUUID string, err error)

	// MDMAppleUpsertHost creates or matches a Fleet host record for an
	// MDM-enrolled device.
	MDMAppleUpsertHost(ctx context.Context, mdmHost *Host, personalType PersonalEnrollmentType, opts ...MDMAppleIngestOption) error

	// RejectAppleMDMCheckin returns a ConflictError when an Apple MDM Authenticate may not land on the host it matches,
	// the same refusal MDMAppleUpsertHost makes. uuid is the device's UDID, or its enrollment ID when accountDriven.
	RejectAppleMDMCheckin(ctx context.Context, uuid, serial string, accountDriven, serialAttested bool) error

	// GetHostMDMAppleEnrollmentPermissions returns the stored AccessRights for an
	// Apple host. Returns a NotFound error when no row exists; callers that
	// need a default should treat NotFound as AccessRights=8191 (all rights).
	GetHostMDMAppleEnrollmentPermissions(ctx context.Context, hostUUID string) (*HostMDMApplePermissions, error)

	// SetHostMDMAppleEnrollmentPermissions upserts the AccessRights record for an
	// Apple host. It must be called whenever a new enrollment profile is delivered
	// so SCEP/ACME renewal can honour the monotonic-narrowing invariant.
	SetHostMDMAppleEnrollmentPermissions(ctx context.Context, hostUUID string, accessRights int) error

	// RestoreMDMApplePendingDEPHost restores a host that was previously deleted from Fleet.
	RestoreMDMApplePendingDEPHost(ctx context.Context, host *Host) error

	// MDMResetEnrollment resets all tables with enrollment-related
	// information if a matching row for the host exists.
	MDMResetEnrollment(ctx context.Context, hostUUID string, scepRenewalInProgress bool) error

	// ClearHostEnrolledFromMigration clears the enrolled from migration status of a host
	ClearHostEnrolledFromMigration(ctx context.Context, hostUUID string) error

	// ListMDMAppleDEPSerialsInTeam returns a list of serial numbers of hosts
	// that are enrolled or pending enrollment in Fleet's MDM via DEP for the
	// specified team (or no team if teamID is nil).
	ListMDMAppleDEPSerialsInTeam(ctx context.Context, teamID *uint) ([]string, error)

	// ListMDMAppleDEPSerialsInHostIDs returns a list of serial numbers of hosts
	// that are enrolled or pending enrollment in Fleet's MDM via DEP in the
	// specified list of host IDs.
	ListMDMAppleDEPSerialsInHostIDs(ctx context.Context, hostIDs []uint) ([]string, error)

	// GetHostDEPAssignment returns the DEP assignment for the host.
	GetHostDEPAssignment(ctx context.Context, hostID uint) (*HostDEPAssignment, error)

	// GetHostDEPAssignmentsBySerial returns the DEP assignment for the host with the specified serial number.
	GetHostDEPAssignmentsBySerial(ctx context.Context, serial string) ([]*HostDEPAssignment, error)

	// SetHostDEPAssignmentsDeviceFamily records the device_family Apple Business reported for the serials assigned
	// through the Apple Business token.
	SetHostDEPAssignmentsDeviceFamily(ctx context.Context, abmTokenID uint, deviceFamily string, serials []string) error

	// ListDEPSerialsWithDeviceFamily returns the serials, among the ones provided, that Apple Business reported with
	// the device family.
	ListDEPSerialsWithDeviceFamily(ctx context.Context, deviceFamily string, serials []string) ([]string, error)

	// GetHostDEPAssignmentsByHostIDs returns the DEP assignments for the hosts with the specified host IDs,
	// and deleted_at IS NULL.
	GetHostDEPAssignmentsByHostIDs(ctx context.Context, hostIDs []uint) ([]*HostDEPAssignment, error)

	// ReconcileDuplicateDEPHostOnDelete handles the DEP assignment of a host
	// being deleted when one or more duplicate hosts (same serial and platform,
	// excluding deletedHostID) still exist. It returns true if such a duplicate
	// exists, in which case the caller must NOT restore a pending "ghost" host.
	// When a surviving duplicate has no DEP assignment of its own, the deleted
	// host's assignment is transferred to it so the ABM relationship is
	// preserved.
	ReconcileDuplicateDEPHostOnDelete(ctx context.Context, serial, platform string, deletedHostID uint) (duplicateExists bool, err error)

	// GetNanoMDMEnrollment returns the nano enrollment information for the device id.
	GetNanoMDMEnrollment(ctx context.Context, id string) (*NanoEnrollment, error)

	// GetAppleStoredAuthenticate returns the enrollment type and serial number of the Authenticate last stored for id,
	// or zero values if there's none.
	GetAppleStoredAuthenticate(ctx context.Context, id string) (enrollType mdm.EnrollType, serial string, err error)

	// GetNanoMDMUserEnrollment returns the active nano user channel enrollment information for the device
	// id. Right now only one user channel enrollment is supported per device
	GetNanoMDMUserEnrollment(ctx context.Context, id string) (*NanoEnrollment, error)

	// GetNanoMDMUserEnrollmentUsernameAndUUID returns the short username and UUID of the user
	// channel enrollment for the device id. Right now only one user channel enrollment is
	// supported per device.
	GetNanoMDMUserEnrollmentUsernameAndUUID(ctx context.Context, deviceID string) (string, string, error)

	// UpdateNanoMDMUserEnrollmentUsername updates the username of the user channel with the given
	// userUUID for the specified deviceID. The actual ID of the nano_user to be updated will be
	// deviceID + ":" + userUUID because of the workings of nano. Note that this data can be
	// overriden by a TokenUpdate but that should provide the latest username
	UpdateNanoMDMUserEnrollmentUsername(ctx context.Context, deviceID string, userUUID string, username string) error

	// GetNanoMDMEnrollmentDetails returns the time of the most recent enrollment, the most recent
	// MDM protocol seen time, and whether the enrollment is hardware attested for the host with the given UUID
	GetNanoMDMEnrollmentDetails(ctx context.Context, hostUUID string) (*NanoMDMEnrollmentDetails, error)

	// FilterWebhooksAndTicketsPolicies returns the policies among policyIDs that have the webhook or ticket automation on.
	FilterWebhooksAndTicketsPolicies(ctx context.Context, policyIDs []uint) ([]PolicyIDAndTeam, error)
	// WebhooksAndTicketsByPolicyName returns whether each named policy of the scope has the webhook or ticket automation
	// on. Names without a policy are left out.
	WebhooksAndTicketsByPolicyName(ctx context.Context, teamID *uint, names []string) (map[string]bool, error)
	// WebhooksAndTicketsByPatchPolicySlug returns whether the fleet's patch policy for each Fleet-maintained app slug has
	// the webhook or ticket automation on. Spec apply matches patch policies by app rather than by name. Slugs without a
	// patch policy are left out.
	WebhooksAndTicketsByPatchPolicySlug(ctx context.Context, teamID uint, slugs []string) (map[string]bool, error)

	// IncreasePolicyAutomationIteration marks the policy to fire automation again.
	IncreasePolicyAutomationIteration(ctx context.Context, policyID uint) error

	// OutdatedAutomationBatch returns a batch of hosts that had a failing policy.
	OutdatedAutomationBatch(ctx context.Context) ([]PolicyFailure, error)

	// BulkUpsertMDMAppleHostProfiles bulk-adds/updates records to track the
	// status of a profile in a host.
	BulkUpsertMDMAppleHostProfiles(ctx context.Context, payload []*MDMAppleBulkUpsertHostProfilePayload) error

	// BulkSetPendingMDMHostProfiles sets the status of profiles to install or to
	// remove for each affected host to pending for the provided criteria, which
	// may be either a list of hostIDs, teamIDs, profileUUIDs or hostUUIDs (only
	// one of those ID types can be provided).
	//
	// This reconciles Android profiles synchronously.
	// Apple profile, Apple declaration, and Windows profile reconciliation is deferred: the
	// profile manager crons processes bounded host-window batches
	// using a persisted cursor (see ReconcileWindowsProfiles or ReconcileAppleProfilesBatched), so large host
	// populations may require multiple 30s ticks to converge.
	BulkSetPendingMDMHostProfiles(ctx context.Context, hostIDs, teamIDs []uint,
		profileUUIDs, hostUUIDs []string) (updates MDMProfilesUpdates,
		err error)

	// GetMDMAppleProfilesContents retrieves the XML contents of the
	// profiles requested.
	GetMDMAppleProfilesContents(ctx context.Context, profileUUIDs []string) (map[string]mobileconfig.Mobileconfig, error)

	// UpdateOrDeleteHostMDMAppleProfile updates information about a single
	// profile status. It deletes the row if the profile operation is "remove"
	// and the status is "verifying" (i.e. successfully removed).
	UpdateOrDeleteHostMDMAppleProfile(ctx context.Context, profile *HostMDMAppleProfile) error

	// GetMDMAppleCommandRequest type returns the request type for the given command
	GetMDMAppleCommandRequestType(ctx context.Context, commandUUID string) (string, error)

	// IsMDMAppleCommandQueuedForEnrollment returns true if the command is queued
	// for the given nano enrollment ID, mirroring the check nanomdm does when
	// storing a command report.
	IsMDMAppleCommandQueuedForEnrollment(ctx context.Context, enrollmentID, commandUUID string) (bool, error)

	// GetMDMAppleProfilesSummary summarizes the current state of MDM configuration profiles on
	// each host in the specified team (or, if no team is specified, each host that is not assigned
	// to any team).
	GetMDMAppleProfilesSummary(ctx context.Context, teamID *uint) (*MDMProfilesSummary, error)

	// InsertMDMIdPAccount inserts a new MDM IdP account
	InsertMDMIdPAccount(ctx context.Context, account *MDMIdPAccount) error

	// AssociateHostMDMIdPAccountFromSSO associates a host with an MDM IdP account
	// on behalf of an MDM SSO callback, and reports the account UUID the host was
	// bound to beforehand (empty when it had no binding). When replaceExisting is
	// false an existing binding is kept and the call is a no-op.
	AssociateHostMDMIdPAccountFromSSO(ctx context.Context, hostUUID string, acctUUID string, replaceExisting bool) (previousAcctUUID string, err error)

	// GetMDMIdPAccountByUUID returns MDM IdP account that matches the given token.
	GetMDMIdPAccountByUUID(ctx context.Context, uuid string) (*MDMIdPAccount, error)

	// GetMDMIdPAccountByEmail returns MDM IdP account that matches the given email.
	GetMDMIdPAccountByEmail(ctx context.Context, email string) (*MDMIdPAccount, error)

	GetMDMIdPAccountsByHostUUIDs(ctx context.Context, hostUUIDs []string) (map[string]*MDMIdPAccount, error)

	// GetMDMAppleFileVaultSummary summarizes the current state of Apple disk encryption profiles on
	// each macOS host in the specified team (or, if no team is specified, each host that is not assigned
	// to any team).
	GetMDMAppleFileVaultSummary(ctx context.Context, teamID *uint) (*MDMAppleFileVaultSummary, error)

	///////////////////////////////////////////////////////////////////////////////
	// Apple MDM Recovery Lock Password

	// SetHostsRecoveryLockPasswords encrypts and stores recovery lock passwords for the given hosts.
	SetHostsRecoveryLockPasswords(ctx context.Context, passwords []HostRecoveryLockPasswordPayload) error

	// GetHostRecoveryLockPassword retrieves and decrypts the recovery lock password
	// for the given host UUID.
	GetHostRecoveryLockPassword(ctx context.Context, hostUUID string) (*HostRecoveryLockPassword, error)

	// GetHostRecoveryLockPasswordStatus returns the recovery lock password status for a given host.
	GetHostRecoveryLockPasswordStatus(ctx context.Context, hostUUID string) (*HostMDMRecoveryLockPassword, error)

	// GetHostsForRecoveryLockAction returns host UUIDs that need recovery lock password action mapped to a bool if a password is already saved:
	// - Teams with macos_recovery_lock_password_enabled = true
	// - macOS Apple Silicon hosts that are MDM enrolled
	// - No password saved or status is NULL (ready for command)
	GetHostsForRecoveryLockAction(ctx context.Context) (map[string]bool, error)

	// RestoreRecoveryLockForReenabledHosts transitions hosts from "pending remove" back to
	// "verified install" when the recovery lock feature is re-enabled. This preserves the
	// existing password instead of trying to set a new one (which would fail).
	// Returns the number of hosts restored.
	RestoreRecoveryLockForReenabledHosts(ctx context.Context) (int64, error)

	// SetRecoveryLockVerified marks the recovery lock as verified, and promotes the pending password
	// to active. With no pending password (see SetRecoveryLockVerifyingLastKnownPassword) the active
	// password is what was verified, so it is kept. Also prunes the archive: a device that confirms
	// which password it holds rules out every password generated before that one.
	SetRecoveryLockVerified(ctx context.Context, hostUUID string, verifyCommandUUID string) error

	SetRecoveryLockVerifying(ctx context.Context, hostUUID, commandUUID, pendingVerifyCommandUUID string) error

	// SetRecoveryLockVerifyingLastKnownPassword is SetRecoveryLockVerifying for the fallback taken
	// when a SetRecoveryLock is rejected for a password mismatch: the device kept a lock Fleet may
	// already know, so the verify goes out with the active password instead. It drops the pending
	// password, which the device rejected and must not be promoted.
	SetRecoveryLockVerifyingLastKnownPassword(ctx context.Context, hostUUID, commandUUID, pendingVerifyCommandUUID string) error

	// SetRecoveryLockFailed marks the recovery lock as failed with the given error message, and does not retry.
	// Matches on hostUUID and either pending_verify_command_uuid = commandUUID OR pending_set_command_uuid = commandUUID
	SetRecoveryLockFailed(ctx context.Context, hostUUID, commandUUID, errorMsg string) error
	// Retry from either SET or VERIFY. We do not retry on CLEAR failures.
	RetryRecoveryLock(ctx context.Context, hostUUID, commandUUID string) error

	// RetryRecoveryLockVerify re-arms the verify step under newVerifyCommandUUID, keeping the
	// row in 'verifying' with its pending password. Used instead of RetryRecoveryLock when the
	// SetRecoveryLock was already acknowledged: the device holds the pending password by then,
	// so re-running the set would carry a stale CurrentPassword and always fail.
	RetryRecoveryLockVerify(ctx context.Context, hostUUID, verifyCommandUUID, newVerifyCommandUUID string) error

	// ClearRecoveryLockPendingStatus resets the recovery lock status to NULL for hosts
	// that failed to have their SetRecoveryLock commands enqueued. This allows them to
	// be picked up again on the next cron run.
	ClearRecoveryLockPendingStatus(ctx context.Context, hostUUIDs []string) error

	// ClaimHostsForRecoveryLockClear returns host UUIDs that need their recovery lock
	// cleared and marks them as pending. Returns hosts where the team/appconfig has
	// macos_recovery_lock_password_enabled=false and either:
	// - operation_type='install' and status='verified' (new clears), or
	// - operation_type='remove' and status=NULL (retries after failed enqueue)
	ClaimHostsForRecoveryLockClear(ctx context.Context, clearCommandUUID string) ([]string, error)

	// ClaimHostsForRecoveryLockVerify returns hosts whose acknowledged SetRecoveryLock still needs
	// its verify sent, each with a newly recorded verify command UUID to send it under.
	ClaimHostsForRecoveryLockVerify(ctx context.Context) ([]HostRecoveryLockVerifyClaim, error)

	// UnclaimHostForRecoveryLockVerify releases a claim from ClaimHostsForRecoveryLockVerify whose
	// verify couldn't be enqueued, so the next cron run claims the host again.
	UnclaimHostForRecoveryLockVerify(ctx context.Context, hostUUID, verifyCommandUUID string) error

	// DeleteHostRecoveryLockPassword hard deletes the recovery lock password record for the given host.
	DeleteHostRecoveryLockPassword(ctx context.Context, hostUUID string, verifyCommandUUID string) error

	// InitiateRecoveryLockRotation stores a new pending password for rotation.
	// Validates: has verified/failed install password, no pending rotation, not in remove operation.
	InitiateRecoveryLockRotation(ctx context.Context, hostUUID string, setCommandUUID string, newPassword string) error

	// ClearRecoveryLockRotation removes pending rotation (e.g., if command enqueue fails).
	ClearRecoveryLockRotation(ctx context.Context, hostUUID string) error

	// GetRecoveryLockRotationStatus returns current rotation state for API validation.
	GetRecoveryLockRotationStatus(ctx context.Context, hostUUID string) (*HostRecoveryLockRotationStatus, error)

	GetPendingRecoveryLock(ctx context.Context, hostUUID string) (*HostRecoveryLockPending, error)

	// MarkRecoveryLockPasswordViewed sets auto_rotate_at to 1 hour from now on
	// the host's install-state recovery lock row and returns the scheduled
	// rotation time. If the row is missing or in a state where rotation does
	// not apply (e.g., operation_type='remove'), returns a zero time and no
	// error so callers that have already retrieved the password do not 404.
	MarkRecoveryLockPasswordViewed(ctx context.Context, hostUUID string) (time.Time, error)

	// GetHostsForAutoRotation returns hosts where auto_rotate_at <= now
	// and are eligible for rotation (verified status, no pending rotation).
	// Returns host info needed for rotation and activity logging.
	// Limited to 100 hosts per batch.
	GetHostsForAutoRotation(ctx context.Context) ([]HostAutoRotationInfo, error)

	// SoftDeleteRecoveryLockPasswordsForUnenrolledHosts soft-deletes any live
	// recovery lock password rows whose host currently reports host_mdm.enrolled=0.
	// Apple wipes the device-side recovery lock whenever the MDM profile is removed,
	// so a row remaining for an unenrolled host is stale. Nulls rotation/view state
	// to prevent leakage into the re-animated row on re-enroll. Returns the number
	// of rows soft-deleted.
	SoftDeleteRecoveryLockPasswordsForUnenrolledHosts(ctx context.Context) (int64, error)

	///////////////////////////////////////////////////////////////////////////////
	// Apple host name enforcement

	// BulkUpsertHostDeviceNameEnforcement creates (or resets to queued) host-name
	// enforcement rows for every host in the given scope that is eligible for the
	// host-name template (Apple platform, enrolled in Fleet's MDM, not a personal
	// BYOD enrollment). A nil (or 0) teamID scopes to "No team" (team_id IS NULL);
	// a non-nil teamID scopes to that fleet. Existing rows are reset to a NULL
	// status so the cron re-enqueues the command. Called when a template is set or
	// changed.
	BulkUpsertHostDeviceNameEnforcement(ctx context.Context, teamID *uint) error

	// DeleteHostDeviceNameEnforcementForTeam removes all host-name enforcement
	// rows for hosts in the given scope (nil/0 teamID = "No team"). Called when a
	// template is cleared; no rename command is sent.
	DeleteHostDeviceNameEnforcementForTeam(ctx context.Context, teamID *uint) error

	// ListHostsPendingDeviceNameCommand returns up to limit hosts whose
	// enforcement row is queued (status IS NULL), joined with the host details the
	// cron needs to resolve the template and enqueue a Settings/DeviceName command.
	ListHostsPendingDeviceNameCommand(ctx context.Context, limit int) ([]HostDeviceNamePending, error)

	// DeactivateHostDeviceNameCommands marks any still-active DeviceName command
	// previously enqueued for the given hosts as inactive in the MDM command queue.
	// The cron calls this before enqueuing fresh rename commands for re-queued rows
	// so a stale, never-executed command (device offline or replying NotNow) can't
	// be run out of order after the new one and leave the device on the old name.
	DeactivateHostDeviceNameCommands(ctx context.Context, hostUUIDs []string) error

	// SetHostDeviceNameStatus records the outcome of processing a host's queued
	// enforcement row, keyed by host UUID. It sets the row's status, expected
	// device name, and detail, and sets command_uuid to commandUUID (nil clears
	// it). The cron uses it two ways:
	//   - a command was sent: status=pending, commandUUID=<the enqueued command>,
	//     expectedName=<resolved name>, detail="";
	//   - no command was sent (resolve outcome): status=verified when the host
	//     already matches the resolved name, or failed when it can't be applied
	//     (e.g. exceeds Apple's 63-byte limit), commandUUID=nil so a stale prior
	//     command result can't overwrite the outcome.
	SetHostDeviceNameStatus(ctx context.Context, hostUUID string, status MDMDeliveryStatus, commandUUID *string, expectedName, detail string) error

	// UpdateHostDeviceNameStatusFromCommand updates the enforcement row matching
	// the given command UUID based on the command result: acknowledged=true (the
	// device applied the rename) moves the row to verifying and also renames the
	// host in Fleet in the same transaction — setting the host's computer name and
	// hostname to the row's expected name and updating its display name — so the
	// row transition and the Fleet-side rename are atomic; acknowledged=false (the
	// device returned an error) records detail and, when retryable, re-queues the
	// row while fewer than mdm.MaxAppleDeviceNameRetries retries were used;
	// otherwise it moves the row to failed. The returned outcome says which applied.
	//
	// A host holds only its most recently sent command UUID (one row per host),
	// so a result for a superseded command (e.g. the template was re-saved or the
	// admin clicked Resend before an earlier command acked) will not match and a
	// not-found error is returned. Callers MUST treat that not-found as "stale
	// command, ignore" (check fleet.IsNotFound) rather than a failure: the device
	// processes commands FIFO and ends on the latest name, which the matching
	// (newest) command's result records.
	UpdateHostDeviceNameStatusFromCommand(ctx context.Context, commandUUID string, acknowledged bool, detail string, retryable bool) (DeviceNameRetryOutcome, error)

	// UpdateHostDeviceNameStatusFromReport reconciles the enforcement row for a
	// host against the name reported by the device (mutating). reportedName is the
	// host's current name as observed at a name-ingestion site: the DeviceName in
	// the iOS/iPadOS refetch result, or computer_name from macOS osquery
	// system_info. It only acts on rows in the verifying or verified state: a
	// match moves the row to verified; a mismatch (drift) re-queues the row, like
	// ResendHostDeviceName, so the template is re-enforced, until
	// mdm.MaxAppleDeviceNameRetries retries were used, after which it moves to
	// failed. The returned outcome says which applied. Rows in any other state, or
	// hosts with no row, are left untouched.
	//
	// A mismatch on a row that entered verifying only recently is ignored (the
	// row stays verifying): a report generated before the device applied the
	// rename can arrive after the acknowledgment and still carry the old name,
	// and treating it as drift would send a needless rename. The stale window is
	// the agent's collect-to-submit latency, so a small fixed grace covers it.
	UpdateHostDeviceNameStatusFromReport(ctx context.Context, hostUUID, reportedName string) (DeviceNameRetryOutcome, error)

	// GetHostDeviceNameEnforcement returns the host-name enforcement row for the
	// given host, or a not-found error if the host has no row.
	GetHostDeviceNameEnforcement(ctx context.Context, hostUUID string) (*HostDeviceNameEnforcement, error)

	// ResendHostDeviceName resets a host's enforcement row to a NULL status so the
	// cron re-enqueues the Settings/DeviceName command on its next run.
	ResendHostDeviceName(ctx context.Context, hostUUID string) error

	// ReconcileHostDeviceNamesForHosts upserts or deletes enforcement rows for the
	// given hosts based on each host's current team template: eligible hosts whose
	// team has a non-empty template get a queued row; all others have their row
	// removed. Called after host transfer or enrollment.
	ReconcileHostDeviceNamesForHosts(ctx context.Context, hostIDs []uint) error

	///////////////////////////////////////////////////////////////////////////////
	// Managed local account

	// SaveHostManagedLocalAccount encrypts and stores the managed local account password
	// for a host. Uses INSERT ... ON DUPLICATE KEY UPDATE. Clears the existing account_uuid
	// if any since this is called on reenrollments
	SaveHostManagedLocalAccount(ctx context.Context, hostUUID, plaintextPassword, commandUUID string) error

	// SaveHostManagedLocalAccountFromEscrow encrypts and stores a device-generated managed local account password (Windows).
	SaveHostManagedLocalAccountFromEscrow(ctx context.Context, hostUUID, plaintextPassword string) error

	// ReportManagedLocalAccountEscrowError records a device-reported failure to create the managed local account
	// (Windows), marking the row failed and storing the error. Any previously stored password is preserved.
	ReportManagedLocalAccountEscrowError(ctx context.Context, hostUUID, clientError string) error

	// GetHostManagedLocalAccountPassword retrieves and decrypts the managed local account
	// password for the given host UUID. Returns notFoundError if no record exists.
	GetHostManagedLocalAccountPassword(ctx context.Context, hostUUID string) (*HostManagedLocalAccountPassword, error)

	// GetHostManagedLocalAccountStatus returns the managed local account status for a host.
	// Translates DB NULL status to "pending". Returns notFoundError if no record exists.
	GetHostManagedLocalAccountStatus(ctx context.Context, hostUUID string) (*HostMDMManagedLocalAccount, error)

	// SetHostManagedLocalAccountStatus updates the status of the managed local account for a host.
	SetHostManagedLocalAccountStatus(ctx context.Context, hostUUID string, status MDMDeliveryStatus) error

	// GetManagedLocalAccountByCommandUUID looks up the host UUID associated with a managed
	// local account command UUID. Returns notFoundError if no matching record (i.e. SSO-only
	// AccountConfiguration).
	GetManagedLocalAccountByCommandUUID(ctx context.Context, commandUUID string) (host *Host, err error)

	// GetManagedLocalAccountUUID returns the account UUID captured from osquery for the
	// managed local account on the given host. Returns a NotFound error when no
	// managed_local_account row exists. A nil *string means the row exists but
	// account_uuid has not yet been captured. Reads from the read replica.
	GetManagedLocalAccountUUID(ctx context.Context, hostUUID string) (accountUUID *string, err error)

	// SetManagedLocalAccountUUID captures the osquery-reported account UUID on an existing
	// managed_local_account row. No-op if the row doesn't exist or account_uuid is already set
	// to the specified UUID.
	SetManagedLocalAccountUUID(ctx context.Context, hostUUID, accountUUID string) error

	// MarkManagedLocalAccountPasswordViewed records that the managed local account password
	// was viewed by a user (UI or API). On first view it sets status='pending',
	// auto_rotate_at = NOW(6) + 65 minutes, and initiated_by_fleet=1. Subsequent views
	// inside the window do NOT extend auto_rotate_at; the existing value is returned.
	// Returns notFound if the row doesn't exist, encrypted_password IS NULL, status='failed',
	// or a rotation is already pending.
	MarkManagedLocalAccountPasswordViewed(ctx context.Context, hostUUID string) (rotateAt time.Time, err error)

	// InitiateManagedLocalAccountRotation stores the (datastore-encrypted) pending
	// password and pending_command_uuid for an in-flight SetAutoAdminPassword command.
	// Eligibility: row exists, encrypted_password IS NOT NULL, status != 'failed',
	// account_uuid IS NOT NULL, pending_encrypted_password IS NULL. Does NOT modify
	// initiated_by_fleet — that flag is owned by the view path (sets to 1) and the
	// deferred-manual path (sets to 0). Returns ErrManagedLocalAccountRotationPending
	// or ErrManagedLocalAccountNotEligible when ineligible, or notFound when the row
	// is missing.
	InitiateManagedLocalAccountRotation(ctx context.Context, hostUUID, pendingPlaintextPassword, cmdUUID string) error

	// MarkManagedLocalAccountRotationDeferred records a manual rotation that the service
	// could not enqueue immediately because account_uuid is missing. Sets status='pending',
	// auto_rotate_at=NOW(6) (so the cron picks it up as soon as the UUID lands), and
	// initiated_by_fleet=0 so the cron skips re-logging the activity. Idempotent.
	MarkManagedLocalAccountRotationDeferred(ctx context.Context, hostUUID string) error

	// ClearManagedLocalAccountRotation unwinds pending rotation columns (used when the
	// commander returned a non-APNs persistence error after InitiateManagedLocalAccountRotation
	// already populated them).
	ClearManagedLocalAccountRotation(ctx context.Context, hostUUID string) error

	// CompleteManagedLocalAccountRotation finalizes a successful rotation acknowledgment.
	// Validates pending_command_uuid matches the acked command, swaps pending password into
	// encrypted_password, clears pending_*/auto_rotate_at, sets status='verified', and
	// resets initiated_by_fleet=0. Returns notFound when the command UUID does not match
	// the row's pending one.
	CompleteManagedLocalAccountRotation(ctx context.Context, hostUUID, cmdUUID string) error

	// FailManagedLocalAccountRotation marks the row's status='failed' and clears pending
	// columns; encrypted_password (the previous-known-good password) is left intact so
	// the password remains usable.
	FailManagedLocalAccountRotation(ctx context.Context, hostUUID, cmdUUID, errorMessage string) error

	// GetManagedLocalAccountsForAutoRotation returns up to 100 rows whose auto_rotate_at
	// has elapsed and which are eligible for an enqueue: account_uuid IS NOT NULL,
	// encrypted_password IS NOT NULL, pending_encrypted_password IS NULL, status != 'failed'.
	// status='pending' is intentionally allowed (a viewed row sits in pending while waiting).
	GetManagedLocalAccountsForAutoRotation(ctx context.Context) ([]HostManagedLocalAccountAutoRotationInfo, error)

	// GetManagedLocalAccountByPendingCommandUUID resolves a SetAutoAdminPassword ack back
	// to its host via pending_command_uuid. Returns notFound when no row matches.
	GetManagedLocalAccountByPendingCommandUUID(ctx context.Context, commandUUID string) (host *Host, err error)

	// InitiateWindowsManagedLocalAccountRotation records a rotation request on the host's current Windows MDM
	// enrollment and clears auto_rotate_at in one transaction. A failed row may be rotated again. Returns
	// ErrManagedLocalAccountRotationPending when a rotation is already outstanding, ErrManagedLocalAccountNotEligible
	// when the row has no password, and notFound when the host has no managed local account row or no enrollment.
	InitiateWindowsManagedLocalAccountRotation(ctx context.Context, hostUUID string) error

	// InitiateWindowsManagedLocalAccountAutoRotation is the cron's variant of InitiateWindowsManagedLocalAccountRotation.
	// It also returns ErrManagedLocalAccountNotEligible when the row is failed or its auto_rotate_at is not due, checked
	// on the writer, so a row selected from a lagging replica is not retried.
	InitiateWindowsManagedLocalAccountAutoRotation(ctx context.Context, hostUUID string) error

	// GetWindowsManagedLocalAccountsForAutoRotation returns up to 100 Windows rows whose auto_rotate_at has elapsed,
	// that have a password and a current enrollment with no request outstanding, and that are not failed.
	GetWindowsManagedLocalAccountsForAutoRotation(ctx context.Context) ([]HostManagedLocalAccountWindowsRotationInfo, error)

	// InsertMDMAppleBootstrapPackage insterts a new bootstrap package in the
	// database (or S3 if configured).
	InsertMDMAppleBootstrapPackage(ctx context.Context, bp *MDMAppleBootstrapPackage, pkgStore MDMBootstrapPackageStore) error
	// DeleteMDMAppleBootstrapPackage deletes the bootstrap package for the given team id.
	DeleteMDMAppleBootstrapPackage(ctx context.Context, teamID uint) error
	// GetMDMAppleBootstrapPackageMeta returns metadata about the bootstrap
	// package for a team.
	GetMDMAppleBootstrapPackageMeta(ctx context.Context, teamID uint) (*MDMAppleBootstrapPackage, error)
	// GetMDMAppleBootstrapPackageBytes returns the bytes of a bootstrap package
	// with the given token.
	GetMDMAppleBootstrapPackageBytes(ctx context.Context, token string, pkgStore MDMBootstrapPackageStore) (*MDMAppleBootstrapPackage, error)
	// GetMDMAppleBootstrapPackageSummary returns an aggregated summary of the
	// status of the bootstrap package for hosts in a team.
	GetMDMAppleBootstrapPackageSummary(ctx context.Context, teamID uint) (*MDMAppleBootstrapPackageSummary, error)

	// RecordHostBootstrapPackage records a command used to install a
	// bootstrap package in a host.
	RecordHostBootstrapPackage(ctx context.Context, commandUUID string, hostUUID string) error
	// RecordSkippedHostBootstrapPackage records that a host skipped the
	// installation of a bootstrap package.
	RecordSkippedHostBootstrapPackage(ctx context.Context, hostUUID string) error
	// GetHostBootstrapPackageCommand returns the MDM command uuid used to
	// install a bootstrap package in a host.
	GetHostBootstrapPackageCommand(ctx context.Context, hostUUID string) (string, error)

	// CleanupUnusedBootstrapPackages will remove bootstrap packages that have no
	// references to them from the mdm_apple_bootstrap_packages table.
	CleanupUnusedBootstrapPackages(ctx context.Context, pkgStore MDMBootstrapPackageStore, removeCreatedBefore time.Time) error

	// GetHostMDMMacOSSetup returns the MDM macOS setup information for the specified host id.
	GetHostMDMMacOSSetup(ctx context.Context, hostID uint) (*HostMDMMacOSSetup, error)

	// MDMGetEULAMetadata returns metadata information about the EULA
	// file stored in the database for the given platform.
	MDMGetEULAMetadata(ctx context.Context, platform MDMEULAPlatform) (*MDMEULA, error)
	// MDMGetEULABytes returns the bytes of the platform's EULA file stored in
	// the database. A token is required since the file is publicly accessible
	// by anyone with the token.
	MDMGetEULABytes(ctx context.Context, platform MDMEULAPlatform, token string) (*MDMEULA, error)
	// MDMGetEULAPlatform returns the platform of the EULA with the given token.
	MDMGetEULAPlatform(ctx context.Context, token string) (MDMEULAPlatform, error)
	// MDMInsertEULA inserts a new EULA in the database for eula.Platform.
	MDMInsertEULA(ctx context.Context, eula *MDMEULA) error
	// MDMDeleteEULA deletes the platform's EULA file from the database.
	MDMDeleteEULA(ctx context.Context, platform MDMEULAPlatform, token string) error

	// Create or update the MDM Apple Setup Assistant for a team or no team.
	SetOrUpdateMDMAppleSetupAssistant(ctx context.Context, asst *MDMAppleSetupAssistant) (*MDMAppleSetupAssistant, error)
	// Get the MDM Apple Setup Assistant for the provided team or no team.
	GetMDMAppleSetupAssistant(ctx context.Context, teamID *uint) (*MDMAppleSetupAssistant, error)
	// Get the MDM Apple Setup Assistant profile uuid and timestamp for the
	// specified ABM token identified by organization name.
	GetMDMAppleSetupAssistantProfileForABMToken(ctx context.Context, teamID *uint, abmTokenOrgName string) (string, time.Time, error)
	// Delete the MDM Apple Setup Assistant for the provided team or no team.
	DeleteMDMAppleSetupAssistant(ctx context.Context, teamID *uint) error
	// Set the profile UUID generated by the call to Apple's DefineProfile API of
	// the setup assistant for a team or no team.
	//
	// With multi-ABM token support, this profileUUID is stored along with the
	// ABM token used to register it. The token is identified by its organization
	// name.
	SetMDMAppleSetupAssistantProfileUUID(ctx context.Context, teamID *uint, profileUUID, abmTokenOrgName string) error

	// Set the profile UUID generated by the call to Apple's DefineProfile API
	// of the default setup assistant for a team or no team. The default
	// profile is the same regardless of the team, except for the enabling of
	// the end-user authentication which may be configured per-team and affects
	// the JSON registered with Apple's API, possibly resulting in different
	// profile UUIDs for the same profile depending on the team.
	//
	// With multi-ABM token support, this profileUUID is stored along with the
	// ABM token used to register it. The token is identified by its organization
	// name.
	SetMDMAppleDefaultSetupAssistantProfileUUID(ctx context.Context, teamID *uint, profileUUID, abmTokenOrgName string) error

	// Get the profile UUID and last update timestamp for the default setup
	// assistant for a team or no team, as registered with the ABM token
	// represented by the organization name.
	GetMDMAppleDefaultSetupAssistant(ctx context.Context, teamID *uint, abmTokenOrgName string) (profileUUID string, updatedAt time.Time, err error)

	// GetMDMAppleSetupAssistantTvOSProfileUUID returns the profile UUID Apple TVs are assigned in place of the
	// team's custom (or default) setup assistant profile registered with the Apple Business token. It returns nil if it hasn't
	// been worked out since that profile was last registered, and an empty string if Apple TVs use the same profile.
	GetMDMAppleSetupAssistantTvOSProfileUUID(ctx context.Context, teamID *uint, custom bool, abmTokenOrgName string) (*string, error)

	// SetMDMAppleSetupAssistantTvOSProfileUUID stores the profile UUID Apple TVs are assigned in place of
	// mainProfileUUID, the team's custom (or default) setup assistant profile registered with the Apple Business token. It
	// stores nothing if that profile has been registered again since, because the value was worked out from the
	// one it replaced.
	SetMDMAppleSetupAssistantTvOSProfileUUID(ctx context.Context, teamID *uint, custom bool, mainProfileUUID, tvOSProfileUUID, abmTokenOrgName string) error

	// GetMatchingHostSerials receives a list of serial numbers and returns
	// a map that only contains the serials that have a matching row in the `hosts` table.
	GetMatchingHostSerials(ctx context.Context, serials []string) (map[string]*Host, error)

	// GetMatchingHostSerialsMarkedDeleted takes a list of device serial numbers and returns a map
	// of only the ones that were found in the `hosts` table AND have a row in
	// `host_dep_assignments` that is marked as deleted.
	GetMatchingHostSerialsMarkedDeleted(ctx context.Context, serials []string) (map[string]struct{}, error)

	// DeleteHostDEPAssignmentsFromAnotherABM makes as deleted any DEP entry that matches one of the provided serials only if the entry is NOT associated to the provided ABM token.
	DeleteHostDEPAssignmentsFromAnotherABM(ctx context.Context, abmTokenID uint, serials []string) error

	// DeleteHostDEPAssignments marks as deleted entries in
	// host_dep_assignments for host with matching serials only if the entry is associated to the provided ABM token.
	DeleteHostDEPAssignments(ctx context.Context, abmTokenID uint, serials []string) error

	// MarkHostDEPAssignmentDeleted marks as deleted the host_dep_assignments entry for the provided host ID.
	//
	// Prefer `DeleteHostDEPAssignments` when the host row still exists AND the pending-host
	// cleanup it performs is wanted: that one also deletes pending host rows matching the
	// serial, since a pending host no longer in ABM will never enroll. Callers that are
	// deleting the host themselves, or that only have a host ID (an assignment whose ABM
	// token was removed has no token to match on), want this one.
	MarkHostDEPAssignmentDeleted(ctx context.Context, hostID uint) error

	// MarkHostDEPAssignmentsDeleted is the batched form of MarkHostDEPAssignmentDeleted.
	MarkHostDEPAssignmentsDeleted(ctx context.Context, hostIDs []uint) error

	// UpdateHostDEPAssignProfileResponses receives a profile UUID and threes lists of serials, each representing
	// one of the three possible responses, and updates the host_dep_assignments table with the corresponding responses. For each response, it also sets the ABM token id in the table to the provided value.
	UpdateHostDEPAssignProfileResponses(ctx context.Context, resp *godep.ProfileResponse, abmTokenID uint) error

	// UpdateHostDEPAssignProfileResponsesSameABM receives a profile UUID and threes lists of serials, each representing
	// one of the three possible responses, and updates the host_dep_assignments table with the corresponding responses.
	// The ABM token ID remains unchanged.
	UpdateHostDEPAssignProfileResponsesSameABM(ctx context.Context, resp *godep.ProfileResponse) error

	// ScreenDEPAssignProfileSerialsForCooldown returns the serials that are still in cooldown and the
	// ones that are ready to be assigned a profile. If `screenRetryJobs` is true, it will also skip
	// any serials that have a non-zero `retry_job_id`.
	ScreenDEPAssignProfileSerialsForCooldown(ctx context.Context, serials []string) (skipSerialsByOrgName map[string][]string, serialsByOrgName map[string][]string, err error)
	// GetDEPAssignProfileExpiredCooldowns returns the serials of the hosts that have expired
	// cooldowns limited to the amount we sync in a single run, grouped by team.
	GetDEPAssignProfileExpiredCooldowns(ctx context.Context) (map[uint][]string, error)
	// UpdateDEPAssignProfileRetryPending sets the retry_pending flag for the hosts with the given
	// serials.
	UpdateDEPAssignProfileRetryPending(ctx context.Context, jobID uint, serials []string) error

	// InsertMDMAppleDDMRequest inserts a DDM request.
	InsertMDMAppleDDMRequest(ctx context.Context, hostUUID, messageType string, rawJSON json.RawMessage) error

	// MDMAppleDDMDeclarationsToken returns the token used to synchronize declarations for the
	// specified host UUID on the given channel (scope). Each channel computes its
	// token over only its own declarations.
	MDMAppleDDMDeclarationsToken(ctx context.Context, hostUUID string, scope PayloadScope) (*MDMAppleDDMDeclarationsToken, error)
	// MDMAppleDDMDeclarationItems returns the declaration items for the specified host UUID
	// on the given channel (scope).
	MDMAppleDDMDeclarationItems(ctx context.Context, hostUUID string, scope PayloadScope) ([]MDMAppleDDMDeclarationItem, error)

	// ListCustomActivationsForDeclarations returns the custom activations
	// attached to the given declarations. Declarations without one are absent
	// from the result.
	ListCustomActivationsForDeclarations(ctx context.Context, declUUIDs []string) ([]*MDMAppleDDMActivationItem, error)
	// MDMAppleDDMDeclarationPayload returns the declaration payload for the specified identifier and team.
	MDMAppleDDMDeclarationsResponse(ctx context.Context, identifier string, hostUUID string, scope PayloadScope) (*MDMAppleDeclaration, error)
	MDMAppleDDMActivationResponse(ctx context.Context, identifier string, hostUUID string, scope PayloadScope) (*MDMAppleDDMActivationForDelivery, error)

	// MDMAppleHostDeclarationsGetAndClearResync finds any hosts that requested a resync,
	// partitioned by channel (device vs user) so the reconciler only pokes the
	// channel that needs to re-sync. This is used to cover special cases where
	// we're not 100% certain of the declarations on the device.
	MDMAppleHostDeclarationsGetAndClearResync(ctx context.Context) (deviceHostUUIDs []string, userHostUUIDs []string, err error)
	// MDMAppleStoreDDMStatusReport receives a host.uuid and a slice
	// of declarations, and updates the tracked host declaration status for
	// matching declarations.
	//
	// It also takes care of cleaning up all host declarations that are
	// pending removal.
	MDMAppleStoreDDMStatusReport(ctx context.Context, hostUUID string, scope PayloadScope, updates []*MDMAppleHostDeclaration) error
	// BulkDeleteMDMAppleHostDeclarations removes the given host declaration rows
	// by (host_uuid, declaration_uuid). Used to clean up user-scoped declarations
	// that can't be delivered because the host has no user channel, so they don't
	// linger as permanent "pending" rows.
	BulkDeleteMDMAppleHostDeclarations(ctx context.Context, rows []*MDMAppleHostDeclaration) error
	// SetHostMDMAppleDeclarationStatus updates the status and detail of a
	// single declaration for a host. If variablesUpdatedAt is non-nil, it also
	// sets the variables_updated_at timestamp.
	SetHostMDMAppleDeclarationStatus(ctx context.Context, hostUUID string, declarationUUID string, status *MDMDeliveryStatus, detail string, variablesUpdatedAt *time.Time) error
	// MDMAppleSetPendingDeclarationsAs updates all ("pending", "install")
	// declarations for a host on the given channel (scope) to be
	// ("verifying", status), where status is the provided value. The scope
	// filter ensures a DeclarativeManagement ack on one channel doesn't
	// transition the other channel's pending declarations.
	MDMAppleSetPendingDeclarationsAs(ctx context.Context, hostUUID string, scope PayloadScope, status *MDMDeliveryStatus, detail string) error
	MDMAppleSetRemoveDeclarationsAsPending(ctx context.Context, hostUUID string, declarationUUIDs []string) error
	// GetMDMAppleOSUpdatesSettingsByHostSerial returns applicable Apple OS update settings (if any)
	// for the host with the given serial number alongside the host's platform. The host must be DEP assigned to Fleet.
	GetMDMAppleOSUpdatesSettingsByHostSerial(ctx context.Context, hostSerial string) (string, *AppleOSUpdateSettings, error)

	// GetABMTokenByOrgName retrieves the Apple Business token identified by
	// its unique name (the organization name).
	GetABMTokenByOrgName(ctx context.Context, orgName string) (*ABMToken, error)

	// GetABMTokenByUniqueToken retrieves the ABM token by its enrollment_url_token value.
	GetABMTokenByUniqueToken(ctx context.Context, uniqueToken string) (*ABMToken, error)

	// SaveABMToken updates the ABM token using the provided struct.
	SaveABMToken(ctx context.Context, tok *ABMToken) error

	InsertVPPToken(ctx context.Context, tok *VPPTokenData) (*VPPTokenDB, error)
	ListVPPTokens(ctx context.Context) ([]*VPPTokenDB, error)
	GetVPPToken(ctx context.Context, tokenID uint) (*VPPTokenDB, error)
	GetVPPTokenByTeamID(ctx context.Context, teamID *uint) (*VPPTokenDB, error)
	// UpdateVPPTokenTeams sets the teams associated with this token.
	// Note that updating the token's associations removes all
	// apps-team associations using this token
	UpdateVPPTokenTeams(ctx context.Context, id uint, teams []uint) (*VPPTokenDB, error)
	UpdateVPPToken(ctx context.Context, id uint, tok *VPPTokenData) (*VPPTokenDB, error)
	// UpdateVPPTokenCountryCode persists the lowercase ISO country code for a
	// VPP token. Used to lazy-backfill the column for tokens uploaded before
	// the country_code column existed.
	UpdateVPPTokenCountryCode(ctx context.Context, tokenID uint, countryCode string) error
	// UpdateVPPAppCountryCode persists the anchored storefront country for a
	// (adam_id, platform) row in vpp_apps. Used by the re-anchor self-heal
	// path when the original anchored country has no Fleet-known token left.
	UpdateVPPAppCountryCode(ctx context.Context, adamID string, platform InstallableDevicePlatform, countryCode string) error
	// BackfillVPPAppCountriesFromTokens populates `vpp_apps.country_code` for
	// any rows that are still NULL, by joining through `vpp_apps_teams` to
	// the `vpp_tokens` row whose `country_code` is set. Returns the number of
	// rows updated. Used by the one-shot legacy backfill that runs at server
	// startup. Becomes a no-op once all rows are populated.
	BackfillVPPAppCountriesFromTokens(ctx context.Context) (int64, error)
	// GetVPPAppByAdamIDPlatform returns the vpp_apps row for the given
	// (adam_id, platform), or a NotFound error if no row exists. Used by the
	// anchoring logic to decide whether the next add is a first-add or a
	// subsequent add.
	GetVPPAppByAdamIDPlatform(ctx context.Context, adamID string, platform InstallableDevicePlatform) (*VPPApp, error)
	// GetVPPTokenOwningAppInCountry returns a VPP token whose country_code
	// matches the given country and which owns the (adam_id, platform) app
	// via vpp_apps_teams. Returns NotFound when no eligible token exists —
	// callers may treat this as a re-anchor signal.
	GetVPPTokenOwningAppInCountry(ctx context.Context, adamID string, platform InstallableDevicePlatform, country string) (*VPPTokenDB, error)
	DeleteVPPToken(ctx context.Context, tokenID uint) error

	// GetVPPClientUser returns the vpp_client_users row for the given
	// (vpp_token_id, managed_apple_id) pair, or a NotFound error if absent.
	GetVPPClientUser(ctx context.Context, tokenID uint, managedAppleID string) (*VPPClientUser, error)
	// InsertVPPClientUser upserts a vpp_client_users row keyed by
	// (vpp_token_id, managed_apple_id). On a key conflict it updates the
	// client_user_id, apple_user_id, and status from the input row, so callers
	// can re-call after a partial-failure response from Apple without having
	// to read first.
	InsertVPPClientUser(ctx context.Context, row *VPPClientUser) error

	// SetABMTokenTermsExpiredForOrgName is a specialized method to set only the
	// terms_expired flag of the ABM token identified by the organization name.
	// It returns whether that flag was previously set for this token.
	SetABMTokenTermsExpiredForOrgName(ctx context.Context, orgName string, expired bool) (wasSet bool, err error)

	// CountABMTokensWithTermsExpired returns a count of ABM tokens that are
	// flagged with the Apple BM terms expired.
	CountABMTokensWithTermsExpired(ctx context.Context) (int, error)

	// SetABMTokenInvalidForOrgName is a specialized method to set only the
	// token_invalid flag of the ABM token identified by the organization name.
	// It returns whether that flag was previously set for this token.
	SetABMTokenInvalidForOrgName(ctx context.Context, orgName string, invalid bool) (wasSet bool, err error)

	// IsABMTokenInvalidForOrgName returns the current value of the
	// token_invalid flag for the ABM token identified by the organization
	// name, read from a replica. Used to avoid an unnecessary write via
	// SetABMTokenInvalidForOrgName when the flag already has the desired
	// value.
	IsABMTokenInvalidForOrgName(ctx context.Context, orgName string) (bool, error)

	// InsertABMToken inserts a new ABM token into the datastore.
	InsertABMToken(ctx context.Context, tok *ABMToken) (*ABMToken, error)

	// ListABMTokens lists all of the ABM tokens.
	ListABMTokens(ctx context.Context) ([]*ABMToken, error)

	// DeleteABMToken deletes the given ABM token from the datastore.
	DeleteABMToken(ctx context.Context, tokenID uint) error

	// GetABMTokenByID retrieves the ABM token with the given ID.
	GetABMTokenByID(ctx context.Context, tokenID uint) (*ABMToken, error)

	// GetABMTokenCount returns the number of ABM tokens in the DB.
	GetABMTokenCount(ctx context.Context) (int, error)

	// GetABMTokenOrgNamesAssociatedWithTeam returns the set of ABM organization
	// names that correspond to the union of
	// - the tokens used to create each of the DEP hosts in that team.
	// - the tokens targeting that team as default for any platform.
	GetABMTokenOrgNamesAssociatedWithTeam(ctx context.Context, teamID *uint) ([]string, error)

	// GetABMTokensAssociatedWithTeam returns the ABM organization names
	// where one of the default_team_ids matches the given teamID.
	GetABMTokenOrgNamesAssociatedByDefaultTeams(ctx context.Context, teamID *uint) ([]string, error)

	// ClearMDMUpcomingActivitiesDB clears the upcoming activities of the host that
	// require MDM to be processed, for when MDM is turned off for the host (or
	// when it turns on again, e.g. after removing the enrollment profile - it may
	// not necessarily report as "turned off" in that scenario).
	ClearMDMUpcomingActivitiesDB(ctx context.Context, tx sqlx.ExtContext, hostUUID string) error

	// GetMDMAppleEnrolledDeviceDeletedFromFleet returns the information of a
	// device that is still enrolled in Fleet MDM but the corresponding host has
	// been deleted from Fleet.
	GetMDMAppleEnrolledDeviceDeletedFromFleet(ctx context.Context, hostUUID string) (*MDMAppleEnrolledDeviceInfo, error)

	// GetMDMAppleHostMDMEnrollRef returns the host mdm enrollment reference for
	// the given host ID.
	GetMDMAppleHostMDMEnrollRef(ctx context.Context, hostID uint) (string, error)
	// UpdateMDMAppleHostMDMEnrollRef updates the host mdm enrollment reference for
	// the given host ID. It returns a boolean indicating whether any row was
	// affected.
	UpdateMDMAppleHostMDMEnrollRef(ctx context.Context, hostID uint, enrollRef string) (bool, error)
	// DeactivateMDMAppleHostSCEPRenewCommands deactivates any pending SCEP renew
	// commands for the given host UUID in the nano_enrollment_queue. It also clears all renew
	// command uuid associated in nano_cert_auth_assocations for that host.
	DeactivateMDMAppleHostSCEPRenewCommands(ctx context.Context, hostUUID string) error

	// ListMDMAppleEnrolledIphoneIpadDeletedFromFleet returns a list of nano
	// device IDs (host UUIDs) of iPhone and iPad that are enrolled in Fleet MDM
	// but deleted from Fleet.
	ListMDMAppleEnrolledIPhoneIpadDeletedFromFleet(ctx context.Context, limit int) ([]string, error)

	// ReconcileMDMAppleEnrollRef returns the legacy enrollment reference for a
	// device with the given host UUID, and the IdP account the host was linked
	// to before, empty if none. With an empty enrollRef the link is removed in
	// its own transaction, so the previous account is returned even with an error.
	ReconcileMDMAppleEnrollRef(ctx context.Context, enrollRef string, machineInfo *MDMAppleMachineInfo) (legacyRef string, previousAcctUUID string, err error)
	// GetMDMIdPAccountByHostUUID returns the MDM IdP account that associated with the given host UUID.
	GetMDMIdPAccountByHostUUID(ctx context.Context, hostUUID string) (*MDMIdPAccount, error)
	// AssociateHostMDMIdPAccount associates the given host UUID with the MDM IdP account UUID
	// and returns the account it was linked to before, empty if none.
	AssociateHostMDMIdPAccount(ctx context.Context, hostUUID string, accountUUID string) (previousAcctUUID string, err error)

	///////////////////////////////////////////////////////////////////////////////
	// Microsoft MDM

	// WSTEPStoreCertificate stores a certificate in the database.
	WSTEPStoreCertificate(ctx context.Context, name string, crt *x509.Certificate) error
	// WSTEPNewSerial returns a new serial number for a certificate.
	WSTEPNewSerial(ctx context.Context) (*big.Int, error)
	// WSTEPAssociateCertHash associates a certificate hash with a device.
	WSTEPAssociateCertHash(ctx context.Context, deviceUUID string, hash string) error

	// MDMWindowsInsertEnrolledDevice inserts a new MDMWindowsEnrolledDevice in the database. When HostUUID is set, LinkedHostID must
	// name the enrolling host, which claims the Windows MDM ownership of the UUID in the same transaction. It returns a
	// *WindowsMDMUUIDOwnedByOtherHostError if another host owns it.
	MDMWindowsInsertEnrolledDevice(ctx context.Context, device *MDMWindowsEnrolledDevice) error

	// MDMWindowsDeleteEnrolledDeviceOnReenrollment deletes a given windows device enrollment entry from the database using the HW
	// device id. It returns the host uuid the deleted enrollment was linked to, which is empty when it was not linked to a host yet.
	MDMWindowsDeleteEnrolledDeviceOnReenrollment(ctx context.Context, mdmDeviceHWID string) (string, error)

	// MDMWindowsGetEnrolledDeviceWithDeviceID receives a Windows MDM device id and returns the device information
	MDMWindowsGetEnrolledDeviceWithDeviceID(ctx context.Context, mdmDeviceID string) (*MDMWindowsEnrolledDevice, error)

	// MDMWindowsGetEnrolledDeviceWithHardwareID returns the enrollment held by a Windows MDM hardware ID (HWDevID)
	MDMWindowsGetEnrolledDeviceWithHardwareID(ctx context.Context, mdmHardwareID string) (*MDMWindowsEnrolledDevice, error)

	// MDMWindowsEnqueuePollScheduleCommand enqueues the DMClient poll-schedule Replace command and records the intended relaxed state for the
	// enrollment.
	MDMWindowsEnqueuePollScheduleCommand(ctx context.Context, enrollmentID uint, cmd *MDMWindowsCommand, relaxed bool) error

	// SetMDMWindowsEnrollmentLoginStatus records the com.microsoft/MDM/LoginStatus value the device reported for this enrollment.
	SetMDMWindowsEnrollmentLoginStatus(ctx context.Context, enrollmentID uint, status *WindowsMDMLoginStatus) error

	// SetMDMWindowsEnrollmentAccountSID records the account that fleetd moved a Windows MDM enrollment to. A later enrollment starts
	// without one. It returns a not found error if the enrollment is gone or its enrolled user changed.
	SetMDMWindowsEnrollmentAccountSID(ctx context.Context, enrollmentID uint, enrollUserID, accountSID string) error

	// GetWindowsZeroTouchHost returns the host's Windows zero-touch setup, or a not found error.
	GetWindowsZeroTouchHost(ctx context.Context, hostID uint) (*WindowsZeroTouchHost, error)

	// GetWindowsZeroTouchHostByHostUUID is GetWindowsZeroTouchHost for a host UUID. When hosts share the UUID, a held one decides.
	GetWindowsZeroTouchHostByHostUUID(ctx context.Context, hostUUID string) (*WindowsZeroTouchHost, error)

	// SetWindowsZeroTouchHostStatus moves a zero-touch host to completed or failed if WindowsZeroTouchTransitionFrom allows it,
	// starts the host's queued work and tells fleetd. It reports whether the status changed.
	SetWindowsZeroTouchHostStatus(ctx context.Context, hostID uint, status WindowsZeroTouchStatus) (bool, error)

	// SignInWindowsZeroTouchHost ends the hold after the end user's IdP sign-in, if signInToken is the held host's token: it records
	// the IdP account as the host's end user, starts the host's queued work and tells fleetd, in one transaction. It reports whether
	// the hold ended, and the account the host was linked to before, empty if none.
	SignInWindowsZeroTouchHost(ctx context.Context, hostID uint, signInToken, idpAcctUUID string) (signedIn bool, previousAcctUUID string,
		err error)

	// CleanupWindowsZeroTouchDeletedHosts forgets hosts deleted during Windows zero-touch setup that fleetd didn't enroll again in time.
	CleanupWindowsZeroTouchDeletedHosts(ctx context.Context) error

	// GetMDMWindowsUserContextByHostUUID returns the enrollment facts the user-scoped profile gate needs, keyed by host UUID.
	GetMDMWindowsUserContextByHostUUID(ctx context.Context, hostUUIDs []string) (map[string]WindowsEnrollmentUserContext, error)

	// SetMDMWindowsEnrollmentFleetdSyncCapable persists the last-observed CapabilityWindowsMDMSync value for the host's most recent Windows MDM
	// enrollment. Written on-change by the orbit-config endpoint so the OMA-DM management session (no capability header) can gate poll relaxation.
	SetMDMWindowsEnrollmentFleetdSyncCapable(ctx context.Context, hostUUID string, capable bool) error

	// SetMDMWindowsEnrollmentFleetdBitLockerPINCapable persists the last-observed CapabilityWindowsBitLockerPIN value for the host's most
	// recent Windows MDM enrollment.
	SetMDMWindowsEnrollmentFleetdBitLockerPINCapable(ctx context.Context, hostUUID string, capable bool) error

	// SetMDMWindowsManagedLocalAccountEscrowed records whether the host has escrowed a managed local account password for its current Windows
	// MDM enrollment, which is what stops the server asking it to create the account. Reports whether the value changed, so the caller logs the
	// created activity only when an account was really created. The flag is per-enrollment: re-enrolling deletes the row and so resets it.
	SetMDMWindowsManagedLocalAccountEscrowed(ctx context.Context, hostUUID string, escrowed bool) (changed bool, err error)

	// ClearMDMWindowsManagedLocalAccountRotationRequest retires an outstanding rotation request on the host's current
	// Windows MDM enrollment and reports whether there was one.
	ClearMDMWindowsManagedLocalAccountRotationRequest(ctx context.Context, hostUUID string) (cleared bool, err error)

	// MDMWindowsGetEnrolledDeviceWithHostUUID returns the MDMWindowsEnrolledDevice information for a given HostUUID
	MDMWindowsGetEnrolledDeviceWithHostUUID(ctx context.Context, hostUUID string) (*MDMWindowsEnrolledDevice, error)

	// MDMWindowsGetEnrolledDeviceByID returns the Windows MDM enrollment with the given row id, for resolving the enrollment
	// a one-time enroll secret was minted for.
	MDMWindowsGetEnrolledDeviceByID(ctx context.Context, enrollmentID uint) (*MDMWindowsEnrolledDevice, error)

	// MDMWindowsGetUnlinkedEnrolledDeviceWithDeviceName returns the most recent MDMWindowsEnrolledDevice whose host_uuid
	// has not yet been populated (i.e. osquery's directIngestMDMDeviceIDWindows has not run since enrollment) and whose
	// device_name matches the given computer name. Used as a fallback when MDMWindowsGetEnrolledDeviceWithHostUUID can't
	// find a row because the host->enrollment link has not been resolved yet.
	MDMWindowsGetUnlinkedEnrolledDeviceWithDeviceName(ctx context.Context, deviceName string) (*MDMWindowsEnrolledDevice, error)

	// WindowsHostLiteByHardwareSerial returns a HostLite for the Windows host whose hardware_serial matches the given serial.
	WindowsHostLiteByHardwareSerial(ctx context.Context, hardwareSerial string) (*HostLite, error)

	// WindowsHostLiteByUUID returns a HostLite for the Windows host with the given UUID, the lowest id if several share it.
	WindowsHostLiteByUUID(ctx context.Context, hostUUID string) (*HostLite, error)

	// MDMWindowsSaveUnlinkedEnrollmentHardwareSerial stores the SMBIOS serial reported over OMA-DM (DevDetail) on a still-unlinked
	// Windows MDM enrollment, so a one-time enroll secret minted for the enrollment captures it.
	MDMWindowsSaveUnlinkedEnrollmentHardwareSerial(ctx context.Context, mdmDeviceID string, hardwareSerial string) error

	// MDMWindowsConflictingEnrollmentHardwareID returns the mdm_hardware_id of an enrollment already linked to hostUUID
	// that belongs to hardware other than mdmHardwareID, or "" when the host is unclaimed or claimed by this same
	// hardware.
	MDMWindowsConflictingEnrollmentHardwareID(ctx context.Context, hostUUID string, mdmHardwareID string) (conflicted bool, conflictingHardwareID string, err error)

	// MDMWindowsClaimEnrolledActivity claims the right to record the mdm_enrolled activity for the given Windows MDM
	// enrollment, returning true for the first caller only.
	MDMWindowsClaimEnrolledActivity(ctx context.Context, mdmHardwareID string, claimedAt time.Time) (bool, error)

	// MDMWindowsSetEnrollmentFleetdPresent records that fleetd was seen present for the given Windows MDM enrollment, if it is still
	// linked to hostUUID and that host still exists.
	MDMWindowsSetEnrollmentFleetdPresent(ctx context.Context, enrollmentID uint, hostUUID string) error

	// MDMWindowsReleaseEnrolledActivityClaim releases a claim taken with the given timestamp, so an enrollment whose
	// activity could not be recorded is retried on a later session rather than left silently unannounced.
	MDMWindowsReleaseEnrolledActivityClaim(ctx context.Context, mdmHardwareID string, claimedAt time.Time) error

	// GetWindowsEnrollmentDefaultFleet returns the configured default fleet for new user-driven Windows MDM enrollments: nil fleet
	// id and empty name when unset.
	GetWindowsEnrollmentDefaultFleet(ctx context.Context) (fleetID *uint, fleetName string, err error)

	// SetWindowsEnrollmentDefaultFleet sets (or clears, with nil) the default fleet for new user-driven Windows MDM enrollments.
	SetWindowsEnrollmentDefaultFleet(ctx context.Context, fleetID *uint) error

	// MDMWindowsDeleteEnrolledDeviceWithDeviceID deletes a give MDMWindowsEnrolledDevice entry from the database using the device id
	MDMWindowsDeleteEnrolledDeviceWithDeviceID(ctx context.Context, mdmDeviceID string) error

	// MDMWindowsInsertCommandForHosts inserts a single command that may
	// target multiple hosts identified by their UUID, enqueuing one command
	// for each device.
	MDMWindowsInsertCommandForHosts(ctx context.Context, hostUUIDs []string, cmd *MDMWindowsCommand) error

	// MDMWindowsInsertCommandForHostUUIDs is a fire-and-forget enqueue of a single command to multiple hosts identified by UUID.
	MDMWindowsInsertCommandForHostUUIDs(ctx context.Context, hostUUIDs []string, cmd *MDMWindowsCommand) error

	// MDMWindowsInsertCommandsForEnrollment atomically inserts a batch of Windows MDM commands for one enrollment. All commands succeed
	// or none do, in one transaction, so a partial-insert + fresh-UUID retry can't leave orphan rows in the queue.
	MDMWindowsInsertCommandsForEnrollment(ctx context.Context, enrollmentID uint, cmds []*MDMWindowsCommand) error

	MDMWindowsBulkInsertCommands(ctx context.Context, cmds []*MDMWindowsCommand) error

	// MDMWindowsInsertCommandAndUpsertHostProfilesForHosts inserts a command, enqueues it for hosts and upserts their profile
	// tracking rows. It does not refresh the per-host profile status rollup: callers must call
	// RefreshMDMWindowsProfilesStatusRollup once they have enqueued everything for the hosts.
	MDMWindowsInsertCommandAndUpsertHostProfilesForHosts(ctx context.Context, hostUUIDs []string, cmd *MDMWindowsCommand, profilePayloads []*MDMWindowsBulkUpsertHostProfilePayload) error

	// MDMWindowsEnqueueCommandAndUpsertHostProfiles enqueues a pre-inserted
	// command for hosts and upserts their profile tracking rows. The command
	// must already exist in windows_mdm_commands. Like
	// MDMWindowsInsertCommandAndUpsertHostProfilesForHosts, it leaves the rollup refresh to the caller.
	MDMWindowsEnqueueCommandAndUpsertHostProfiles(ctx context.Context, hostUUIDs []string, cmd *MDMWindowsCommand, profilePayloads []*MDMWindowsBulkUpsertHostProfilePayload) error

	// RefreshMDMWindowsProfilesStatusRollup recomputes the per-host Windows profile status rollup for the given hosts. If it is
	// skipped or fails, the hourly ReconcileWindowsProfilesStatus heals the drift.
	RefreshMDMWindowsProfilesStatusRollup(ctx context.Context, hostUUIDs []string) error

	// MDMWindowsGetPendingCommands returns all pending commands for the given enrollment.
	MDMWindowsGetPendingCommands(ctx context.Context, enrollmentID uint) ([]*MDMWindowsCommand, error)

	// MDMWindowsGetESPReleaseAckStatus summarizes the delivery state of ESP release commands targeting the given LocURI
	// for the enrollment: whether any attempt was queued, whether any acked 200, whether one is still in flight, and the
	// most recent acked status.
	MDMWindowsGetESPReleaseAckStatus(ctx context.Context, enrollmentID uint, targetLocURI, cmdUUIDPrefix string) (*MDMWindowsESPReleaseAckStatus, error)

	// MDMWindowsRefreshHasPendingCommands recomputes the denormalized has_pending_commands flag for the enrollment.
	// Called at most once per OMA-DM session, when the pending-commands fetch comes back empty (the session has drained
	// the queue and the flag may flip to 0); mid-session messages skip it since the flag provably stays 1.
	MDMWindowsRefreshHasPendingCommands(ctx context.Context, enrollmentID uint) error

	// MDMWindowsSaveResponse saves a full response for the given enrollment.
	MDMWindowsSaveResponse(ctx context.Context, enrolledDevice *MDMWindowsEnrolledDevice, enrichedSyncML EnrichedSyncML, commandIDsBeingResent []string) (*MDMWindowsSaveResponseResult, error)

	// MDMWindowsFailUndeliverableCommand records a failed result, with reason as its response, for a pending command Fleet can't
	// deliver to the enrollment, so it leaves the queue. A profile behind the command is failed or retried as if the device had
	// rejected it.
	MDMWindowsFailUndeliverableCommand(ctx context.Context, enrolledDevice *MDMWindowsEnrolledDevice, commandUUID, reason string) error

	// GetMDMWindowsCommands returns the results of command
	GetMDMWindowsCommandResults(ctx context.Context, commandUUID string, hostUUID string) ([]*MDMCommandResult, error)

	// UpdateMDMWindowsEnrollmentsHostUUID links the enrollment with the MDM device ID to the host, which claims the Windows MDM
	// ownership of its UUID in the same transaction. It returns true when the host UUID changed, or when the enrollment's host was
	// deleted and this is its first link since. When the enrollment is already linked to a different host that still exists, the
	// link is refused (returns false, nil). It returns a *WindowsMDMUUIDOwnedByOtherHostError, and links nothing, if another host
	// owns the UUID.
	UpdateMDMWindowsEnrollmentsHostUUID(ctx context.Context, hostID uint, hostUUID string, mdmDeviceID string) (bool, error)

	// GetWindowsMDMUUIDOwner returns the ID of the host that owns the Windows MDM state of the hardware UUID, or 0 if none does.
	GetWindowsMDMUUIDOwner(ctx context.Context, hostUUID string) (uint, error)

	// GetWindowsMDMUUIDOwnerHardwareID returns the MDM hardware ID of the enrollment last linked to the host, if the host owns the
	// Windows MDM state of hostUUID, or "" otherwise. It survives that enrollment being replaced or deleted, as after a wipe.
	GetWindowsMDMUUIDOwnerHardwareID(ctx context.Context, hostID uint, hostUUID string) (string, error)

	// MDMWindowsClearDeletedHostTeam clears the deleted host marker of the device's enrollments.
	MDMWindowsClearDeletedHostTeam(ctx context.Context, mdmDeviceID string) error

	// SetMDMWindowsAwaitingConfiguration performs a compare-and-swap update on the
	// awaiting_configuration status for a Windows MDM enrollment identified by
	// device ID. The update only applies if the current status matches expectFrom,
	// preventing races between concurrent management checkins. Returns true if the
	// transition occurred.
	SetMDMWindowsAwaitingConfiguration(ctx context.Context, mdmDeviceID string, expectFrom, to WindowsMDMAwaitingConfiguration) (bool, error)

	// GetMDMWindowsHostConfigState returns the Windows MDM per-host state: the awaiting-configuration value and whether
	// the host's most recent enrollment has queued, unacknowledged commands (the denormalized has_pending_commands
	// flag). Returns NotFound if the host has no Windows MDM enrollment.
	GetMDMWindowsHostConfigState(ctx context.Context, hostUUID string) (*MDMWindowsHostConfigState, error)

	// HasWindowsSetupExperienceItemsForTeam returns true if any active Windows setup-experience software
	// installers (with install_during_setup) are configured for the given team. teamID=0 means "no team /
	// global". Used by the ESP release gate to disambiguate between "no setup configured" (safe to release)
	// and "setup configured but orbit hasn't initialized yet" (must wait) when
	// setup_experience_status_results is empty.
	HasWindowsSetupExperienceItemsForTeam(ctx context.Context, teamID uint) (bool, error)

	// GetMDMWindowsConfigProfile returns the Windows MDM profile corresponding
	// to the specified profile uuid.
	GetMDMWindowsConfigProfile(ctx context.Context, profileUUID string) (*MDMWindowsConfigProfile, error)

	// DeleteMDMWindowsConfigProfile deletes the Windows MDM profile corresponding to
	// the specified profile uuid.
	DeleteMDMWindowsConfigProfile(ctx context.Context, profileUUID string) error

	// DeleteMDMWindowsConfigProfileByTeamAndName deletes the Windows MDM profile corresponding to
	// the specified team ID (or no team if nil) and profile name.
	DeleteMDMWindowsConfigProfileByTeamAndName(ctx context.Context, teamID *uint, profileName string) error

	// ListMDMWindowsConfigProfilesByName returns the Windows MDM profile with this name in every team, with a nil TeamID for no
	// team. Only the UUID, team, and name are loaded.
	ListMDMWindowsConfigProfilesByName(ctx context.Context, name string) ([]*MDMWindowsConfigProfile, error)

	// GetHostMDMWindowsProfiles returns the MDM profile information for the specified Windows host UUID.
	GetHostMDMWindowsProfiles(ctx context.Context, hostUUID string) ([]HostMDMWindowsProfile, error)

	// ListMDMConfigProfiles returns a paginated list of configuration profiles
	// corresponding to the criteria.
	ListMDMConfigProfiles(ctx context.Context, teamID *uint, labelFilter MDMConfigProfileLabelFilter, opt ListOptions) ([]*MDMConfigProfilePayload, *PaginationMetadata, error)

	// ResendHostMDMProfile updates the host's profile status to NULL thereby triggering the profile
	// to be resent upon the next cron run.
	ResendHostMDMProfile(ctx context.Context, hostUUID string, profileUUID string) error

	// SetMDMWindowsHostProfileFailedOrRetry records a Fleet-observed failure for the install row of the given (hostUUID,
	// profileUUID) Windows profile. While the profile has retries left it goes back to "pending." With onlyIfVerifying,
	// only a delivery the host acknowledged and is still verifying is charged. changed reports whether the row was updated.
	SetMDMWindowsHostProfileFailedOrRetry(ctx context.Context, hostUUID string, profileUUID string, detail string, onlyIfVerifying bool) (changed bool, retried bool, err error)

	// BatchResendMDMProfileToHosts updates the profile status to NULL for the
	// matching hosts that satisfy the filter, thereby triggering the profile to
	// be resent upon the next cron run.
	BatchResendMDMProfileToHosts(ctx context.Context, profileUUID string, filters BatchResendMDMProfileFilters) (int64, error)

	// GetMDMConfigProfileStatus returns the number of hosts per status for the
	// specified profile UUID.
	GetMDMConfigProfileStatus(ctx context.Context, profileUUID string) (MDMConfigProfileStatus, error)

	// GetHostMDMProfileInstallStatus returns the status of the profile for the host.
	GetHostMDMProfileInstallStatus(ctx context.Context, hostUUID string, profileUUID string) (MDMDeliveryStatus, error)

	///////////////////////////////////////////////////////////////////////////////
	// Microsoft Graph credentials and Windows Autopilot devices

	// ListMicrosoftGraphCredentials returns every stored Microsoft Graph credential with its client secret decrypted.
	ListMicrosoftGraphCredentials(ctx context.Context) ([]*MicrosoftGraphCredential, error)

	// ListMicrosoftGraphCredentialMetadata returns the stored credentials without their client secrets, decrypting
	// nothing.
	ListMicrosoftGraphCredentialMetadata(ctx context.Context) ([]*MicrosoftGraphCredentialMetadata, error)

	// ReplaceMicrosoftGraphCredentials reconciles the stored credentials.
	ReplaceMicrosoftGraphCredentials(ctx context.Context, upsert []*MicrosoftGraphCredential, deleteTenantIDs []string) error

	// SetMicrosoftGraphCredentialInvalid sets the credential_invalid flag for a tenant.
	SetMicrosoftGraphCredentialInvalid(ctx context.Context, tenantID string, invalid bool) error

	// RecordMicrosoftGraphSyncResult stamps the outcome of a sync pass. A nil syncErr records a success and clears any previous error.
	RecordMicrosoftGraphSyncResult(ctx context.Context, tenantID string, syncErr *string) error

	// UpdateMicrosoftGraphCredentialInvalidAggregate recomputes MDM.MicrosoftGraphCredentialInvalid from the
	// credentials table, saving the app config only when it changed.
	UpdateMicrosoftGraphCredentialInvalidAggregate(ctx context.Context) error

	// MoveWindowsAutopilotRecordToHost moves an Autopilot record from the never-checked-in pending host carrying it to hostID,
	// whose newly linked Windows MDM enrollment carries the record's Autopilot device ID, and deletes the pending host. It
	// reports whether the record moved.
	MoveWindowsAutopilotRecordToHost(ctx context.Context, hostID uint, autopilotDeviceID, entraDeviceID string) (bool, error)

	// HostIDByAutopilotDeviceID resolves a host from the Autopilot device ID (the ZTDID), which the device supplies at
	// Windows MDM enrollment and which Microsoft Graph returns as windowsAutopilotDeviceIdentity.id.
	HostIDByAutopilotDeviceID(ctx context.Context, autopilotDeviceID string) (uint, error)

	// IngestWindowsAutopilotDevices creates a pending Windows host for every Autopilot device that has no host yet,
	// and stores the Autopilot metadata for every device passed in.
	IngestWindowsAutopilotDevices(ctx context.Context, devices []*HostAutopilotDevice) error

	// RemoveWindowsAutopilotHosts handles devices that left the Autopilot registry: hosts still pending are deleted,
	// hosts that already enrolled keep their host row and only lose the Autopilot metadata.
	RemoveWindowsAutopilotHosts(ctx context.Context, hostIDs []uint) error

	// BatchSoftDeleteHostAutopilotDevices tombstones the Autopilot records for the given hosts, for devices that are no
	// longer present in the tenant's Autopilot registry. The host rows themselves are untouched.
	BatchSoftDeleteHostAutopilotDevices(ctx context.Context, hostIDs []uint) error

	// ListHostAutopilotDevices returns the live Autopilot records for an Entra tenant.
	ListHostAutopilotDevices(ctx context.Context, tenantID string) ([]*HostAutopilotDevice, error)

	// GetHostAutopilotDevice returns the live Autopilot record for a host, or a not-found error.
	GetHostAutopilotDevice(ctx context.Context, hostID uint) (*HostAutopilotDevice, error)

	///////////////////////////////////////////////////////////////////////////////
	// Linux MDM

	// GetLinuxDiskEncryptionSummary summarizes the current state of Linux disk encryption on
	// each Linux host in the specified team (or, if no team is specified, each host that is not assigned
	// to any team).
	GetLinuxDiskEncryptionSummary(ctx context.Context, teamID *uint) (MDMLinuxDiskEncryptionSummary, error)

	///////////////////////////////////////////////////////////////////////////////
	// MDM Commands

	// GetMDMCommandPlatform returns the platform (i.e. "darwin" or "windows") for the given command.
	GetMDMCommandPlatform(ctx context.Context, commandUUID string) (string, error)

	// ListMDMCommands returns a list of MDM Apple commands that have been
	// executed, based on the provided options.
	// returns a non-nil count if filtering by command_status = pending
	// It returns a NotFoundError when filtering by a host identifier that matches no host visible to tmFilter.
	ListMDMCommands(ctx context.Context, tmFilter TeamFilter, listOpts *MDMCommandListOptions) ([]*MDMCommand, *int64, *PaginationMetadata, error)

	// GetMDMWindowsBitLockerSummary summarizes the current state of Windows disk encryption on
	// each Windows host in the specified team (or, if no team is specified, each host that is not assigned
	// to any team).
	GetMDMWindowsBitLockerSummary(ctx context.Context, teamID *uint) (*MDMWindowsBitLockerSummary, error)
	// GetMDMWindowsBitLockerStatus returns the disk encryption status for a given host
	//
	// Note that the returned status will be nil if the host is reported to be a Windows
	// server, if disk encryption is disabled for the host's team (or no team, as applicable), or if
	// the host has no Fleet MDM enrollment.
	GetMDMWindowsBitLockerStatus(ctx context.Context, host *Host) (*HostMDMDiskEncryption, error)

	// GetMDMWindowsProfilesSummary summarizes the current state of Windows profiles on
	// each Windows host in the specified team (or, if no team is specified, each host that is not
	// assigned to any team).
	GetMDMWindowsProfilesSummary(ctx context.Context, teamID *uint) (*MDMProfilesSummary, error)

	// ReconcileWindowsProfilesStatus recomputes the per-host Windows profile status rollup and drops rollup rows for hosts with no
	// profiles.
	ReconcileWindowsProfilesStatus(ctx context.Context) error

	// ReconcileAppleMDMStatusRollups recomputes the per-host Apple profile and declaration status rollups and drops rollup rows
	// for hosts with no profiles or declarations.
	ReconcileAppleMDMStatusRollups(ctx context.Context) error

	///////////////////////////////////////////////////////////////////////////////
	// Windows MDM Profiles

	// GetWindowsMDMHostForReconcile returns reconcile info for an eligible MDM-enrolled Windows host, selecting the same host row
	// as the batched reconciler's host listing when several hosts share the UUID. Returns (nil, nil) when the host doesn't exist or
	// isn't eligible.
	GetWindowsMDMHostForReconcile(ctx context.Context, hostUUID string) (*WindowsHostReconcileInfo, error)

	// ListWindowsProfilesForReconcileByTeam is the per-host variant of the reconcile snapshot's profile loader: it loads only
	// profiles for the host's team (team_id=0 is its own "no team" scope).
	ListWindowsProfilesForReconcileByTeam(ctx context.Context, teamID uint) ([]*WindowsProfileForReconcile, error)

	// BulkGetHostMDMWindowsProfilesByUUIDs returns the current host_mdm_windows_profiles rows for the given host UUIDs, keyed by
	// each UUID as given, whatever letter case the rows were stored with.
	BulkGetHostMDMWindowsProfilesByUUIDs(ctx context.Context, hostUUIDs []string) (map[string][]*MDMWindowsProfilePayload, error)

	// GetWindowsMDMProfilePriorContents returns the retained syncml for the given (profile_uuid, checksum) version keys.
	GetWindowsMDMProfilePriorContents(ctx context.Context, keys []MDMWindowsProfileVersionKey) ([]MDMWindowsProfilePriorContent, error)

	// GetMDMWindowsReconcileCursor returns the persisted host_uuid cursor
	// used by the Windows MDM reconciliation cron to bound per-tick work.
	// Returns "" if no cursor is set or if the implementation does not
	// support cursor persistence (the bare mysql.Datastore returns "" here;
	// the mysqlredis wrapper backs it with Redis). See
	// ReconcileWindowsProfiles.
	GetMDMWindowsReconcileCursor(ctx context.Context) (string, error)

	// SetMDMWindowsReconcileCursor persists the host_uuid cursor used by
	// the Windows MDM reconciliation cron. See GetMDMWindowsReconcileCursor.
	SetMDMWindowsReconcileCursor(ctx context.Context, cursor string) error

	// GetWindowsProfileReconcileSnapshot returns a consistent snapshot of the state needed by the batched Windows profile reconciler:
	// the bounded host window (afterHostUUID, batchSize), every Windows profile with its label assignments, host↔label memberships
	// for labels referenced by those profiles, and current host_mdm_windows_profiles rows for the host window. All reads run inside a
	// single read-only MySQL transaction so they observe one snapshot. If the host window is empty the remaining slices and maps are
	// nil. See ReconcileWindowsProfiles.
	GetWindowsProfileReconcileSnapshot(ctx context.Context, afterHostUUID string, batchSize int) (
		hosts []*WindowsHostReconcileInfo,
		allProfiles []*WindowsProfileForReconcile,
		hostLabels map[uint]map[uint]struct{},
		currentByHost map[string][]*MDMWindowsProfilePayload,
		err error,
	)

	// GetAppleMDMHostForReconcile returns reconcile info for a single Apple
	// MDM-enrolled host UUID, or (nil, nil) if the host is not enrolled or
	// not an Apple platform. Used by ReconcileAppleProfilesForEnrollingHost (the
	// per-host enrollment path that reuses the same in-memory logic as the
	// batched cron).
	GetAppleMDMHostForReconcile(ctx context.Context, hostUUID string) (*AppleHostReconcileInfo, error)

	// ListAppleProfilesForReconcileByTeam is the per-host variant: it
	// returns only profiles whose team_id equals the given teamID.
	// team_id=0 is its own team (the "no team" scope), so this
	// intentionally does NOT also include global profiles for a teamed
	// host — equality is the correct match. Used by
	// ReconcileProfilesForEnrollingHost so the worker doesn't scan every
	// profile on every enrollment.
	ListAppleProfilesForReconcileByTeam(ctx context.Context, teamID uint) ([]*AppleProfileForReconcile, error)

	GetAppleProfileForReconcile(ctx context.Context, teamID uint, profileUUID string) (*AppleProfileForReconcile, error)

	// BulkGetHostLabelMemberships returns the subset of (hostID, labelID)
	// pairs from label_membership that are present, restricted to the
	// provided host IDs and label IDs. The outer map is keyed by host ID and
	// the inner set holds the label IDs the host is a member of.
	BulkGetHostLabelMemberships(ctx context.Context, hostIDs []uint, labelIDs []uint) (map[uint]map[uint]struct{}, error)

	// BulkGetHostMDMAppleProfilesByUUIDs returns the current host_mdm_apple_profiles
	// rows for the given host UUIDs, grouped by host UUID. Used by the
	// batched reconciler to compute install/remove deltas against the
	// in-memory desired state.
	BulkGetHostMDMAppleProfilesByUUIDs(ctx context.Context, hostUUIDs []string) (map[string][]*MDMAppleProfilePayload, error)

	// GetAppleProfileReconcileSnapshot returns a consistent snapshot of the
	// state needed by the batched Apple profile reconciler: the bounded host
	// window (afterHostUUID, batchSize), every Apple profile with its label
	// assignments, host↔label memberships for labels referenced by those
	// profiles, current host_mdm_apple_profiles rows and profile opt-ins for
	// the host window. All reads run inside a single read-only MySQL transaction so they
	// observe one snapshot. If the host window is empty the remaining slices
	// and maps are nil. pageFull reports whether the underlying host page hit
	// batchSize before same-UUID rows were deduplicated; cursor-paginating
	// callers must use it (not len(hosts)) to decide whether more hosts may
	// remain past this window.
	GetAppleProfileReconcileSnapshot(
		ctx context.Context,
		afterHostUUID string,
		batchSize int,
	) (
		hosts []*AppleHostReconcileInfo,
		allProfiles []*AppleProfileForReconcile,
		hostLabels map[uint]map[uint]struct{},
		currentByHost map[string][]*MDMAppleProfilePayload,
		optInsByHost map[string]map[string]struct{},
		pageFull bool,
		err error,
	)

	// GetMDMAppleReconcileCursor returns the persisted host_uuid cursor
	// used by the batched Apple MDM reconciliation cron to bound per-tick
	// work. Returns "" if no cursor is set or if the implementation does
	// not support cursor persistence (the bare mysql.Datastore returns ""
	// here; the mysqlredis wrapper backs it with Redis).
	GetMDMAppleReconcileCursor(ctx context.Context) (string, error)

	// SetMDMAppleReconcileCursor persists the host_uuid cursor used by the
	// batched Apple MDM reconciliation cron.
	SetMDMAppleReconcileCursor(ctx context.Context, cursor string) error

	// GetMDMAppleAPNsSweepState returns the APNs sweep cron's persisted pass
	// state, or nil when no pass is in progress. The bare mysql.Datastore
	// always returns nil; the mysqlredis wrapper backs it with Redis.
	GetMDMAppleAPNsSweepState(ctx context.Context) (*MDMAppleAPNsSweepState, error)

	// SetMDMAppleAPNsSweepState persists the APNs sweep cron's pass state.
	// A nil state resets it (pass complete).
	SetMDMAppleAPNsSweepState(ctx context.Context, state *MDMAppleAPNsSweepState) error

	// CleanupNanoCommands runs the Apple MDM command cleanup sweeps: it deletes
	// inactive queue rows (and their results) older than the short retention
	// window, then completed command pairs older than their class's window,
	// then the nano_commands rows that no longer have any reference, within
	// the per-run deletion caps. state carries the retention scans' cursors
	// between runs (nil starts every scan from the oldest rows); the returned
	// state is what the caller should persist.
	CleanupNanoCommands(ctx context.Context, opts MDMAppleCommandCleanupOptions, state *MDMAppleCommandCleanupState) (*MDMAppleCommandCleanupState, MDMAppleCommandCleanupStats, error)

	// GetAppleDeclarationReconcileSnapshot is the DDM counterpart of
	// GetAppleProfileReconcileSnapshot. It returns a consistent snapshot
	// of the bounded host window, every Apple declaration with its label
	// assignments, host↔label memberships for labels referenced by those
	// declarations, and current host_mdm_apple_declarations rows for the
	// host window. All reads run inside a single read-only MySQL
	// transaction. If the host window is empty the remaining slices and
	// maps are nil. pageFull has the same semantics as on
	// GetAppleProfileReconcileSnapshot.
	GetAppleDeclarationReconcileSnapshot(
		ctx context.Context,
		afterHostUUID string,
		batchSize int,
	) (
		hosts []*AppleHostReconcileInfo,
		allDecls []*AppleDeclarationForReconcile,
		hostLabels map[uint]map[uint]struct{},
		currentByHost map[string][]*MDMAppleHostDeclaration,
		pageFull bool,
		err error,
	)

	// BulkUpsertMDMAppleHostDeclarations writes the given host declaration
	// rows directly (per-row Status / OperationType / Token honored),
	// used by ReconcileAppleDeclarationsBatched.
	BulkUpsertMDMAppleHostDeclarations(ctx context.Context, rows []*MDMAppleHostDeclaration) error

	// GetMDMAppleDeclarationReconcileCursor / SetMDMAppleDeclarationReconcileCursor
	// persist the host_uuid cursor used by the batched DDM reconciliation
	// cron. The bare mysql.Datastore returns "" / no-op; the mysqlredis
	// wrapper backs them with Redis under a distinct key so the profile
	// and declaration passes advance independently.
	GetMDMAppleDeclarationReconcileCursor(ctx context.Context) (string, error)
	SetMDMAppleDeclarationReconcileCursor(ctx context.Context, cursor string) error

	// BulkUpsertMDMWindowsHostProfiles bulk-adds/updates records to track the
	// status of a profile in a host.
	BulkUpsertMDMWindowsHostProfiles(ctx context.Context, payload []*MDMWindowsBulkUpsertHostProfilePayload) error

	// GetMDMWindowsProfilesContents retrieves the XML contents of the
	// profiles requested.
	GetMDMWindowsProfilesContents(ctx context.Context, profileUUIDs []string) (map[string]MDMWindowsProfileContents, error)

	// GetExistingMDMWindowsProfileUUIDs returns the subset of the given
	// profile UUIDs that still exist in mdm_windows_configuration_profiles.
	// Callers use this to detect profiles deleted by a concurrent admin
	// action between listing and a downstream upsert (e.g. the
	// mdm_windows_profile_manager cron's reconciliation loop); installing a
	// profile that has since been deleted would create an unremovable zombie
	// row because the <Delete> builder needs the now-missing SyncML.
	GetExistingMDMWindowsProfileUUIDs(ctx context.Context, profileUUIDs []string) (map[string]struct{}, error)

	// BulkDeleteMDMWindowsHostsConfigProfiles deletes entries from
	// host_mdm_windows_profiles that match the given payload.
	BulkDeleteMDMWindowsHostsConfigProfiles(ctx context.Context, payload []*MDMWindowsProfilePayload) error

	// NewMDMWindowsConfigProfile creates and returns a new configuration profile.
	// An OS-update (software update) profile is tracked as the team's OS-update
	// profile within the same transaction, failing if one already exists.
	NewMDMWindowsConfigProfile(ctx context.Context, cp MDMWindowsConfigProfile, usesFleetVars []FleetVarName) (*MDMWindowsConfigProfile, error)

	// UpdateMDMWindowsConfigProfile updates an existing profile's contents (if
	// p.SyncML is non-empty) and/or label targeting in place. p.Name must
	// match the existing profile's -- name is a Windows profile's only
	// identity and cannot change on this path.
	UpdateMDMWindowsConfigProfile(ctx context.Context, p MDMWindowsConfigProfile, usesFleetVars []FleetVarName) (*MDMWindowsConfigProfile, error)

	// SetOrUpdateMDMWindowsConfigProfile creates or replaces a Windows profile.
	// The profile gets replaced if it already exists for the same team and name
	// combination.
	SetOrUpdateMDMWindowsConfigProfile(ctx context.Context, cp MDMWindowsConfigProfile) error

	// BatchSetMDMProfiles sets the MDM Apple or Windows profiles for the given team or
	// no team in a single transaction.
	BatchSetMDMProfiles(ctx context.Context, tmID *uint, macProfiles []*MDMAppleConfigProfile, winProfiles []*MDMWindowsConfigProfile,
		macDeclarations []*MDMAppleDeclaration, androidProfiles []*MDMAndroidConfigProfile, profilesVariables []MDMProfileIdentifierFleetVariables) (updates MDMProfilesUpdates, err error)

	// GetMDMProfileChecksums returns the MD5 of each Apple profile, declaration,
	// and Windows profile stored for the team (0 for no team), keyed (lowercased)
	// the way BatchSetMDMProfiles matches incoming profiles.
	GetMDMProfileChecksums(ctx context.Context, teamID uint) (*MDMProfileChecksums, error)

	// NewMDMAppleDeclaration creates and returns a new MDM Apple declaration.
	// An OS-update (software update) declaration is tracked as the team's OS-update
	// profile within the same transaction, failing if one already exists.
	NewMDMAppleDeclaration(ctx context.Context, declaration *MDMAppleDeclaration, usesFleetVars []FleetVarName) (*MDMAppleDeclaration, error)

	// SetOrUpdateMDMAppleDeclaration upserts the MDM Apple declaration.
	SetOrUpdateMDMAppleDeclaration(ctx context.Context, declaration *MDMAppleDeclaration, usesFleetVars []FleetVarName, activationAction MDMAppleActivationAction) (*MDMAppleDeclaration, error)

	///////////////////////////////////////////////////////////////////////////////
	// Host Script Results

	// NewHostScriptExecutionRequest creates a new host script result entry with
	// just the script to run information (result is not yet available).
	NewHostScriptExecutionRequest(ctx context.Context, request *HostScriptRequestPayload) (*HostScriptResult, error)
	// NewInternalHostScriptExecutionRequest is like NewHostScriptExecutionRequest
	// but marks the request as internal (fleet-initiated), so it does not appear
	// in the user-facing host activity feed. Use for server-driven follow-up
	// actions (e.g. cleanup scripts after MDM events).
	NewInternalHostScriptExecutionRequest(ctx context.Context, request *HostScriptRequestPayload) (*HostScriptResult, error)
	// BatchNewInternalHostScriptExecutionRequests queues the same script as an
	// internal run on each of the given hosts, and returns the execution ID it
	// queued for each one. For server-driven sweeps that would otherwise do a
	// round trip per host.
	BatchNewInternalHostScriptExecutionRequests(ctx context.Context, hostIDs []uint, contents string) (map[uint]string, error)
	// SetHostScriptExecutionResult stores the result of a host script execution
	// return nil, "", nil. action is populated if this script was an MDM action (lock/unlock/wipe/uninstall).
	SetHostScriptExecutionResult(ctx context.Context, result *HostScriptResultPayload, attemptNumber *int) (hsr *HostScriptResult, action string, err error)
	// GetHostScriptExecutionResult returns the result of a host script
	// execution. It returns the host script results even if no results have been
	// received, it is the caller's responsibility to check if that was the case
	// (with ExitCode being null).
	GetHostScriptExecutionResult(ctx context.Context, execID string) (*HostScriptResult, error)
	// GetSelfServiceUninstallScriptExecutionResult returns the result of a host script
	// execution if it was for the specified host and the script was for a self-service uninstall.
	// It returns the host script results if no results have been received as long as the script
	// has been activated in the unified queue (will return Not Found if the execution is still in
	// upcoming_activities). It is the caller's responsibility to check if ExitCode is null.
	GetSelfServiceUninstallScriptExecutionResult(ctx context.Context, execID string, hostID uint) (*HostScriptResult, error)
	// ListPendingHostScriptExecutions returns all the pending host script executions, which are those that have yet
	// to record a result.
	ListPendingHostScriptExecutions(ctx context.Context, hostID uint) ([]*HostScriptResult, error)
	// ListReadyToExecuteScriptsForHost is like ListPendingHostScriptExecutions
	// except that it only returns those that are ready to execute ("activated" in
	// the upcoming activities queue, available for orbit to process).
	ListReadyToExecuteScriptsForHost(ctx context.Context, hostID uint) ([]*HostScriptResult, error)

	// NewScript creates a new saved script.
	NewScript(ctx context.Context, script *Script) (*Script, error)

	// UpdateScriptContents replaces the script contents of a script
	UpdateScriptContents(ctx context.Context, scriptID uint, scriptContents string) (*Script, error)

	// Script returns the saved script corresponding to id.
	Script(ctx context.Context, id uint) (*Script, error)

	// GetScriptContents returns the raw script contents of the corresponding
	// script.
	GetScriptContents(ctx context.Context, id uint) ([]byte, error)

	// GetAnyScriptContents returns the raw script contents of the corresponding
	// script, regardless whether it is present in the scripts table.
	GetAnyScriptContents(ctx context.Context, id uint) ([]byte, error)

	// DeleteScript deletes the script identified by its id.
	DeleteScript(ctx context.Context, id uint) error

	// ListScripts returns a paginated list of scripts corresponding to the
	// criteria.
	ListScripts(ctx context.Context, teamID *uint, opt ListOptions) ([]*Script, *PaginationMetadata, error)

	// GetScriptIDByName returns the id of the script with the given name and team id.
	GetScriptIDByName(ctx context.Context, name string, teamID *uint) (uint, error)

	// GetHostScriptDetails returns the list of host script details for saved scripts applicable to
	// a given host.
	GetHostScriptDetails(ctx context.Context, hostID uint, teamID *uint, opts ListOptions, hostPlatform string) ([]*HostScriptDetail, *PaginationMetadata, error)

	// BatchSetScripts sets the scripts for the given team or no team.
	BatchSetScripts(ctx context.Context, tmID *uint, scripts []*Script) ([]ScriptResponse, error)

	// BatchExecuteScript queued a script to run on a set of hosts after notBefore and returns the
	// batch execution ID.
	BatchScheduleScript(ctx context.Context, userID *uint, scriptID uint, hostIDs []uint, notBefore time.Time) (string, error)

	// NewBatchScriptExecution creates a batch script execution for a set of hosts without running
	// it and returns the batch execution ID. Run it with RunScheduledBatchActivity.
	NewBatchScriptExecution(ctx context.Context, userID *uint, scriptID uint, hostIDs []uint) (string, error)

	// GetBatchActivity returns a batch activity with executionID
	GetBatchActivity(ctx context.Context, executionID string) (*BatchActivity, error)

	// GetBatchActivityHostResults returns all host results associated with batch executionID
	GetBatchActivityHostResults(ctx context.Context, executionID string) ([]*BatchActivityHostResult, error)

	// RunScheduledBatchActivity takes a scheduled batch script avtivity and executes it, queueing
	// the script on the hosts. Note that it does not know about the `not_before` column on the jobs
	// table and assumes it is being executed at the right time.
	RunScheduledBatchActivity(ctx context.Context, executionID string) error

	// CancelBatchScript cancels the execution of a batch script execution
	CancelBatchScript(ctx context.Context, executionID string) error

	// ListBatchScriptExecutions returns a filtered list of batch script executions, with summaries.
	ListBatchScriptExecutions(ctx context.Context, filter BatchExecutionStatusFilter) ([]BatchActivity, error)

	// CountBatchScriptExecutions returns the number of batch script executions matching the filter.
	CountBatchScriptExecutions(ctx context.Context, filter BatchExecutionStatusFilter) (int64, error)

	// MarkActivitiesAsCompleted updates the status of the specified activities to "completed".
	MarkActivitiesAsCompleted(ctx context.Context) error

	// GetHostLockWipeStatus gets the lock/unlock and wipe status for the host.
	GetHostLockWipeStatus(ctx context.Context, host *Host) (*HostLockWipeStatus, error)

	// GetHostsLockWipeStatusBatch gets the lock/unlock and wipe status for multiple hosts in a single operation.
	// Returns a map of host ID to HostLockWipeStatus.
	GetHostsLockWipeStatusBatch(ctx context.Context, hosts []*Host) (map[uint]*HostLockWipeStatus, error)

	// LockHostViaScript sends a script to lock a host and updates the
	// states in host_mdm_actions
	LockHostViaScript(ctx context.Context, request *HostScriptRequestPayload, hostFleetPlatform string) error

	// UnlockHostViaScript sends a script to unlock a host and updates the
	// states in host_mdm_actions
	UnlockHostViaScript(ctx context.Context, request *HostScriptRequestPayload, hostFleetPlatform string) error

	// UnlockHostmanually records a request to unlock a host that requires manual
	// intervention (such as for macOS). It indicates the an unlock request is
	// pending.
	UnlockHostManually(ctx context.Context, hostID uint, hostFleetPlatform string, ts time.Time) error

	// CleanAppleMDMLock cleans the lock status and pin for a macOS device
	// after it has been unlocked. 	CleanAppleMDMLock will be a no-op when
	// unlock_ref was set within the value configured for MDMLockCleanupMinutes, to prevent the trailing
	// Idle (sent right after the device acknowledges the lock command)
	// from prematurely clearing the lock state.
	CleanAppleMDMLock(ctx context.Context, hostUUID string) error

	// CancelHostMDMCommand cancels a pending Apple MDM command for the host by
	// deactivating its queue row so it is never delivered, and clears the
	// matching host_mdm_actions reference (lock/wipe) if any. It returns the
	// command's request type. It returns a not-found error if the command
	// doesn't exist for that host or was already canceled, and a bad-request
	// error if the command's type is not cancelable or the command has already
	// run on the host.
	CancelHostMDMCommand(ctx context.Context, host *Host, commandUUID string) (requestType string, err error)

	InsertHostLocationData(ctx context.Context, locData HostLocationData) error
	// GetHostLocationData gets the given host's location data from the Fleet database, if it exists.
	GetHostLocationData(ctx context.Context, hostID uint) (*HostLocationData, error)
	DeleteHostLocationData(ctx context.Context, hostID uint) error

	// CleanupUnusedScriptContents will remove script contents that have no references to them from
	// the scripts or host_script_results tables.
	CleanupUnusedScriptContents(ctx context.Context) error
	// CleanupHostScriptResults deletes script runs whose result was recorded
	// before olderThan, except those a host lock, wipe, unlock, setup
	// experience, software uninstall or batch run still refers to. The count is
	// what was deleted before any failure.
	CleanupHostScriptResults(ctx context.Context, olderThan time.Time) (int64, error)
	// CleanupExpiredLiveQueries cleans up unsaved queries older than the given expiration window (in days),
	// orphaned distributed query campaigns that reference non-existing queries, and orphaned campaign targets that reference non-existing campaigns.
	CleanupExpiredLiveQueries(ctx context.Context, expiryWindowDays int) error
	// WipeHostViaScript sends a script to wipe a host and updates the
	// states in host_mdm_actions.
	WipeHostViaScript(ctx context.Context, request *HostScriptRequestPayload, hostFleetPlatform string) error

	// WipeHostViaWindowsMDM sends a Windows MDM command to wipe or reset a host and
	// updates the states in host_mdm_actions. A wipe replaces a reset the host
	// hasn't picked up, and waits behind one it acknowledged.
	WipeHostViaWindowsMDM(ctx context.Context, host *Host, cmd *MDMWindowsCommand) error

	// MDMWindowsFailInterruptedReset runs when an MDM session starts. If the enrollment acknowledged the host's reset
	// more than WindowsResetRestartWindow ago, the reset was rolled back: it clears the reset status (handing it to a
	// wipe queued behind the reset, if any) and returns true.
	MDMWindowsFailInterruptedReset(ctx context.Context, enrollmentID, hostID uint) (bool, error)

	// MDMWindowsRemoteWipeInProgress reports whether the enrollment's device acknowledged a RemoteWipe it may still be acting
	// on: within WindowsResetRestartWindow, or a reset that MDMWindowsFailInterruptedReset hasn't cleared yet.
	MDMWindowsRemoteWipeInProgress(ctx context.Context, enrollmentID, hostID uint) (bool, error)

	// ClearEndUserAfterWindowsReset removes the end user mappings that a Windows host had before it acknowledged a reset, if
	// EnrollOrbit would accept an enrollment with these options over that host. It returns whether it did.
	ClearEndUserAfterWindowsReset(ctx context.Context, opts ...DatastoreEnrollOrbitOption) (bool, error)

	// UpdateHostLockWipeStatusFromAppleMDMResult updates the host_mdm_actions
	// table to reflect the result of the corresponding lock/wipe MDM command for
	// Apple hosts. It is optimized to update using only the information
	// available in the Apple MDM protocol. It also records in the device vitals
	// whether Lost Mode is on when a command that changes it succeeds.
	UpdateHostLockWipeStatusFromAppleMDMResult(ctx context.Context, hostUUID, cmdUUID, requestType string, succeeded bool) error

	///////////////////////////////////////////////////////////////////////////////
	// Software installers
	//

	// GetIncludedHostIDMapForSoftwareInstaller gets the set of hosts that are targeted/in scope for the
	// given software installer, based on label membership.
	GetIncludedHostIDMapForSoftwareInstaller(ctx context.Context, installerID uint) (map[uint]struct{}, error)

	// GetExcludedHostIDMapForSoftwareInstaller gets the set of hosts that are NOT targeted/in scope for the
	// given software installer, based on label membership.
	GetExcludedHostIDMapForSoftwareInstaller(ctx context.Context, installerID uint) (map[uint]struct{}, error)

	// ClearSoftwareInstallerAutoInstallPolicyStatusForHosts clears out the status of the policy related to the given
	// software installer for all the given hosts.
	ClearSoftwareInstallerAutoInstallPolicyStatusForHosts(ctx context.Context, installerID uint, hostIDs []uint) error

	// GetSoftwareInstallDetails returns details required to fetch and
	// run software installers
	GetSoftwareInstallDetails(ctx context.Context, executionId string) (*SoftwareInstallDetails, error)
	// GetMicrosoftStoreAppForExecution returns the Microsoft Store ID and package family name of the Microsoft Store
	// install or uninstall with this execution ID. Both are empty when its app version was deleted. It returns a not
	// found error when the execution isn't a Microsoft Store one.
	GetMicrosoftStoreAppForExecution(ctx context.Context, executionID string) (storeID, packageFamilyName string, err error)
	// ListReadyToExecuteSoftwareInstalls returns the execution IDs of the host's software installs
	// that are ready to execute ("activated" in the upcoming activities queue, available for orbit
	// to process).
	ListReadyToExecuteSoftwareInstalls(ctx context.Context, hostID uint) ([]string, error)

	// GetHostLastInstallData returns the data for the last installation of a package on a host.
	GetHostLastInstallData(ctx context.Context, hostID, installerID uint) (*HostLastInstallData, error)
	// ListLastTitleInstallDataForHosts is GetHostLastInstallData for many hosts and software
	// titles at once, grouped by title so an install that went through an installer
	// since replaced still counts. Same precedence: an upcoming install wins over a past one.
	ListLastTitleInstallDataForHosts(ctx context.Context, hostIDs []uint, softwareTitleIDs []uint) (map[HostSoftwareTitleKey][]*HostLastInstallData, error)
	// ListSoftwareTitleVersionsForHosts reports what the given hosts have installed
	// for the given software titles.
	ListSoftwareTitleVersionsForHosts(ctx context.Context, hostIDs []uint, softwareTitleIDs []uint) ([]HostSoftwareTitleVersion, error)

	// MatchOrCreateSoftwareInstaller matches or creates a new software installer.
	MatchOrCreateSoftwareInstaller(ctx context.Context, payload *UploadSoftwareInstallerPayload) (installerID, titleID uint, err error)
	// GetExistingSoftwareInstallerTitleID resolves the software title an installer payload identifies
	// (by bundle_identifier / upgrade_code / name+source). Returns a NotFound error if none matches.
	GetExistingSoftwareInstallerTitleID(ctx context.Context, payload *UploadSoftwareInstallerPayload) (uint, error)

	// GetSoftwareInstallerMetadataByID returns the software installer corresponding to the installer id.
	GetSoftwareInstallerMetadataByID(ctx context.Context, id uint) (*SoftwareInstaller, error)

	// ValidateSoftwareInstallerAccess checks if a host has access to
	// an installer. Access is granted if there is currently an unfinished
	// install request present in host_software_installs
	ValidateOrbitSoftwareInstallerAccess(ctx context.Context, hostID uint, installerID uint) (bool, error)

	// GetSoftwareInstallerMetadataByTeamAndTitleID returns the software
	// installer corresponding to the specified team and title ids. If
	// withScriptContents is true, also returns the contents of the install and
	// (if set) post-install scripts, otherwise those fields are left empty.
	GetSoftwareInstallerMetadataByTeamAndTitleID(ctx context.Context, teamID *uint, titleID uint, withScriptContents bool) (*SoftwareInstaller, error)

	// GetSoftwareInstallerMetadataByTeamTitleAndInstallerID is like
	// GetSoftwareInstallerMetadataByTeamAndTitleID but returns a specific installer
	// (not the first-added), so add/edit responses can echo the affected package.
	GetSoftwareInstallerMetadataByTeamTitleAndInstallerID(ctx context.Context, teamID *uint, titleID uint, installerID uint, withScriptContents bool) (*SoftwareInstaller, error)

	// GetSoftwarePackagesByTeamAndTitleID returns every active package for the given
	// title and team, ordered first-added first, each with its label scope and
	// script contents.
	GetSoftwarePackagesByTeamAndTitleID(ctx context.Context, teamID *uint, titleID uint) ([]*SoftwareInstaller, error)

	// GetSoftwarePackagesForTitles returns trimmed per-package info for the titles'
	// active packages, keyed by title id, first-added first; backs the list packages[].
	GetSoftwarePackagesForTitles(ctx context.Context, teamID *uint, titleIDs []uint) (map[uint][]SoftwarePackageListItem, error)

	// GetFleetMaintainedVersionsByTitleID returns all cached versions of a
	// fleet-maintained app for the given title and team, most recently
	// downloaded first.
	GetFleetMaintainedVersionsByTitleID(ctx context.Context, teamID *uint, titleID uint) ([]FleetMaintainedVersion, error)

	// MarkFleetMaintainedAppVersionCurrent moves a cached version's uploaded_at to now.
	// GetFleetMaintainedVersionsByTitleID then returns it first.
	MarkFleetMaintainedAppVersionCurrent(ctx context.Context, installerID uint) error

	// ListFleetMaintainedAppActiveInstallers returns the active installer for
	// every (team, title) backed by a Fleet-maintained app, across all teams.
	// Used by the auto-update cron to decide whether to advance versions.
	ListFleetMaintainedAppActiveInstallers(ctx context.Context) ([]FMAAutoUpdateCandidate, error)

	// GetSoftwareInstallerMetadataByStorageID describes any cached installer (active
	// or inactive) with the given storage_id. Used by the auto-update cron to recover
	// what it would otherwise have taken off the downloaded file, on the byte-dedup
	// path. Returns a zero value (no error) when nothing matches.
	GetSoftwareInstallerMetadataByStorageID(ctx context.Context, storageID string) (CachedInstallerMetadata, error)

	// InsertFleetMaintainedAppVersion caches a newly downloaded version of an
	// already-installed Fleet-maintained app, cloning the active installer's
	// per-team config (self-service, labels, categories, pre-install query) and
	// overriding only version-specific fields from the payload. The row is
	// inserted inactive; the caller promotes it separately. The pin is never
	// written. Versions beyond the cap are evicted, protecting activeInstallerID.
	// Idempotent: returns the existing installer ID if the version is already cached.
	InsertFleetMaintainedAppVersion(ctx context.Context, activeInstallerID uint, payload *UploadSoftwareInstallerPayload) (installerID uint, err error)

	// SetFleetMaintainedAppActiveInstaller sets the active installer, sets other installers of the title
	// to inactive, and repoints policies. A non-nil payload.PinnedVersion records ("" clears it to Latest)
	// or upserts the pin; a nil payload.PinnedVersion leaves the pin row untouched.
	SetFleetMaintainedAppActiveInstaller(ctx context.Context, payload *UpdateSoftwareInstallerPayload, activeInstallerID uint) error

	// ResolveActiveInstallerForRetry returns the currently-active installer id for
	// the title of the given installer, so a retried install targets the version
	// Fleet currently displays. It returns the input id unchanged when that
	// installer is already active, has no active sibling, or no longer exists.
	ResolveActiveInstallerForRetry(ctx context.Context, installerID uint) (uint, error)

	// GetPinnedVersion returns the pinned version for a team and software title.
	GetPinnedVersion(ctx context.Context, teamID *uint, titleID uint) (*string, error)

	// DeletePinnedVersion removes the pin for the given team and title.
	DeletePinnedVersion(ctx context.Context, teamID *uint, titleID uint) error

	// HasFMAInstallerVersion returns true if the given FMA version is already
	// cached as a software installer for the given team, and its storage hash.
	HasFMAInstallerVersion(ctx context.Context, teamID *uint, fmaID uint, version string) (versionExists bool, storageID string, err error)

	// UpdateInstallerScriptsAndQueries writes the scripts and queries onto an
	// installer still on the given version, cancelling pending installs as an edit
	// does. The version can't be cached as a second row, being the dedup token.
	// The title's patch policy query is then regenerated, as SyncPatchPolicyQueries
	// does.
	UpdateInstallerScriptsAndQueries(ctx context.Context, installerID uint, version string, installScript string, uninstallScript string, patchQuery string, appOpenQuery string) error

	// GetCachedFMAInstallerMetadata returns the cached metadata for a specific
	// FMA installer version, including install/uninstall scripts, URL, SHA256,
	// etc. Returns a NotFoundError if no cached installer exists for the given
	// version.
	GetCachedFMAInstallerMetadata(ctx context.Context, teamID *uint, fmaID uint, version string) (*MaintainedApp, error)

	InsertHostInHouseAppInstall(ctx context.Context, hostID uint, inHouseAppID, softwareTitleID uint, commandUUID string, opts HostSoftwareInstallOptions) error

	// GetSoftwareInstallersPendingUninstallScriptPopulation returns a map of software installers to storage IDs that:
	// 1. need uninstall scripts populated
	// 2. can have uninstall scripts auto-generated by Fleet
	GetSoftwareInstallersPendingUninstallScriptPopulation(ctx context.Context) (map[uint]string, error)

	// GetMSIInstallersWithoutUpgradeCode returns a map of MSI software installers to storage ids that do not have an upgrade code set.
	GetMSIInstallersWithoutUpgradeCode(ctx context.Context) (map[uint]string, error)

	// UpdateSoftwareInstallerWithoutPackageIDs updates the software installer corresponding to the id. Used to add uninstall scripts.
	UpdateSoftwareInstallerWithoutPackageIDs(ctx context.Context, id uint, payload UploadSoftwareInstallerPayload) error

	// UpdateInstallerUpgradeCode updates the software installer corresponding to the id. Used to add upgrade codes.
	UpdateInstallerUpgradeCode(ctx context.Context, id uint, upgradeCode string) error

	// ProcessInstallerUpdateSideEffects handles, in a transaction, the following based on whether metadata
	// or package are dirty:
	// 1. If metadata or package were updated, removes host_software_installer and queued script records for
	// pending non-VPP installs and uninstalls for an installer by its ID. See implementation for caveats.
	// 2. If package was updated, marks host software installer rows for the supplied installer
	// as removed, hiding them from stats calculations (note that this will null out installer statuses due
	// to how the virtual column works).
	ProcessInstallerUpdateSideEffects(ctx context.Context, installerID uint, wasMetadataUpdated bool, wasPackageUpdated bool) error

	// ClearPreInstallQueryForTitle blanks the pre-install query on a title's active Fleet-maintained
	// installer and cancels its pending installs. No-op when the query is already empty.
	ClearPreInstallQueryForTitle(ctx context.Context, teamID uint, titleID uint) error

	// SaveInstallerUpdates persists new values to an existing installer. See comments in the payload struct
	// for which fields must be set.
	SaveInstallerUpdates(ctx context.Context, payload *UpdateSoftwareInstallerPayload) error

	// UpdateInstallerSelfServiceFlag sets an installer's self-service flag without modifying anything else
	UpdateInstallerSelfServiceFlag(ctx context.Context, selfService bool, id uint) error

	// GetVPPAppByTeamAndTitleID returns the version with id vppAppTeamID of the VPP app for the specified team and title ids.
	GetVPPAppByTeamAndTitleID(ctx context.Context, teamID *uint, titleID uint, vppAppTeamID uint) (*VPPApp, error)
	// GetVPPAppMetadataByTeamAndTitleID returns the VPP app corresponding to the
	// specified team and title ids. With more than one version on the team it returns the first-added one.
	GetVPPAppMetadataByTeamAndTitleID(ctx context.Context, teamID *uint, titleID uint) (*VPPAppStoreApp, error)
	// GetAppStoreAppVersionsByTeamAndTitleID returns every version of the VPP app for the specified team and title ids, first-added first.
	GetAppStoreAppVersionsByTeamAndTitleID(ctx context.Context, teamID uint, titleID uint) ([]*VPPAppStoreApp, error)

	// MapAdamIDsPendingInstall gets App Store IDs of VPP apps pending install for a host
	MapAdamIDsPendingInstall(ctx context.Context, hostID uint) (map[string]struct{}, error)

	// MapAdamIDsRecentlyVerifiedInstalls gets App Store IDs of VPP apps that were
	// successfully installed (verified) on the host within the provided number of
	// seconds. It is used to throttle continuous policy automation re-installs (see
	// the continuousAutomationOnCooldown service helper): only a successful install
	// requests a host refetch, so only successful installs can drive the loop the
	// throttle prevents.
	MapAdamIDsRecentlyVerifiedInstalls(ctx context.Context, hostID uint, seconds int) (adamIDs map[string]struct{}, err error)

	// MapAdamIDsPendingInstallVerification gets Apps Store IDs of VPP apps pending verifications
	// on VPP installations for a host
	//
	// By pending verification it means that the installation command is not acknowledged, OR that the installation
	// is acknowledged but not yet verified (installation is still ongoing on the device and/or Fleet hasn't verified
	// the installation via InstalledApplicationList).
	MapAdamIDsPendingInstallVerification(ctx context.Context, hostID uint) (adamIDs map[string]struct{}, err error)

	// MapAdamIDsRecentInstalls returns a set of Adam IDs for the host that have been installed within the provided seconds.
	MapAdamIDsRecentInstalls(ctx context.Context, hostID uint, seconds int) (adamIDs map[string]struct{}, err error)

	// MapAdamIDsQueuedInstalls gets App Store IDs of VPP apps with an install in the host's
	// upcoming activity queue, activated or not. Apple only, since an Android VPP install never
	// enters upcoming_activities.
	//
	// This is the lookup that answers "is an install in flight at all", so it is the one a new caller
	// wants. It is keyed on adam_id alone, matching the InstallApplication command, which identifies
	// the app by store id and nothing else. The MapAdamIDsPendingInstall,
	// MapAdamIDsPendingInstallVerification, MapAdamIDsRecentInstalls and
	// MapAdamIDsRecentlyVerifiedInstalls lookups read host_vpp_software_installs, which is only
	// written once an install activates, so none of them sees a queued install; they narrow this one
	// by delivery state or by a time window and only make sense in addition to it.
	MapAdamIDsQueuedInstalls(ctx context.Context, hostID uint) (adamIDs map[string]struct{}, err error)

	// GetTitleInfoFromVPPAppsTeamsID returns title ID and VPP app name corresponding to the supplied team VPP app PK
	GetTitleInfoFromVPPAppsTeamsID(ctx context.Context, vppAppsTeamsID uint) (*PolicySoftwareTitle, error)

	// GetVPPAppMetadataByAdamIDPlatformTeamID returns the VPP app correspoding to the specified
	// ADAM ID, platform within the context of the specified team. It includes the vpp_app_team_id value.
	GetVPPAppMetadataByAdamIDPlatformTeamID(ctx context.Context, adamID string, platform InstallableDevicePlatform, teamID *uint) (*VPPApp, error)

	// DeleteSoftwareInstaller deletes the software installer corresponding to the id.
	DeleteSoftwareInstaller(ctx context.Context, id uint) error

	// DeleteVPPAppFromTeam deletes the VPP app corresponding to the adamID from
	// the provided team. A non-nil vppAppTeamID deletes only that version, nil deletes every version.
	DeleteVPPAppFromTeam(ctx context.Context, teamID *uint, appID VPPAppID, vppAppTeamID *uint) error

	// GetAndroidAppsInScopeForHost returns the Android apps the host is in label scope for, each with AdamID and the
	// AppTeamID of the first-added version the host is in scope for.
	GetAndroidAppsInScopeForHost(ctx context.Context, hostID uint) ([]VPPAppTeam, error)

	// ListHostAppStoreAppVersions returns the App Store app version the host gets for every App Store app on its fleet,
	// indexed by software title id.
	ListHostAppStoreAppVersions(ctx context.Context, host *Host) (map[uint]*HostAppStoreAppVersion, error)

	// GetAppStoreAppVersionIDsFromSpecificVersion returns the ids of every version of the app that the version with vppAppTeamID
	// belongs to, on the same fleet and platform, first-added first.
	GetAppStoreAppVersionIDsFromSpecificVersion(ctx context.Context, vppAppTeamID uint) ([]uint, error)

	// GetAppStoreAppVersionsByFleetAndTitle returns every App Store app version of the platforms on every fleet, first-added first and
	// indexed by fleet id and then software title id, with only their app id, version id, whether they have labels, configuration and
	// configuration change time.
	GetAppStoreAppVersionsByFleetAndTitle(ctx context.Context, platforms []InstallableDevicePlatform) (AppStoreAppVersionsByFleetAndTitleID, error)

	// ListHostAppStoreAppInstallVersions returns, for each App Store app a host has in inventory, the host's latest install that didn't
	// fail and its upcoming install in upcoming_activities if there is one, indexed by software title id and then host id.
	ListHostAppStoreAppInstallVersions(ctx context.Context, fleetID uint, hostIDs []uint, platforms []InstallableDevicePlatform) (map[uint]map[uint]HostVPPInstallWithUpcoming, error)

	// ListIOSAndIPadOSMDMHostsAfterID returns up to limit iOS and iPadOS hosts with MDM on whose id is after afterHostID,
	// ordered by id, with only their id, uuid, serial number, platform and fleet.
	ListIOSAndIPadOSMDMHostsAfterID(ctx context.Context, afterHostID uint, limit int) ([]*Host, error)

	// GetAppStoreAppConfigurationReconcileCursor returns the id of the last host the App Store app configuration reconciler
	// cron checked, or 0 to start from the first host.
	GetAppStoreAppConfigurationReconcileCursor(ctx context.Context) (uint, error)

	// SetAppStoreAppConfigurationReconcileCursor sets the id of the last host the App Store app configuration reconciler cron
	// checked. 0 starts the next run from the first host.
	SetAppStoreAppConfigurationReconcileCursor(ctx context.Context, cursor uint) error

	// ListAndroidHostsOnHostPolicy returns the enrolled Android hosts whose device is on its host policy,
	// ordered by id, with only their id, uuid, serial number and platform.
	ListAndroidHostsOnHostPolicy(ctx context.Context) ([]*Host, error)

	// ListAndroidAppsInScopeForHosts returns each host's Android apps by host id, with the first-added
	// version of each app in the host's fleet that the host is in label scope for.
	ListAndroidAppsInScopeForHosts(ctx context.Context, hostIDs []uint) (map[uint][]VPPAppTeam, error)

	// ListHostMDMAndroidVPPAppsFromSetupExperience returns each host's pending and verified setup experience
	// installs since its last enrollment by host id, only of app versions in the host's current fleet.
	ListHostMDMAndroidVPPAppsFromSetupExperience(ctx context.Context, hostIDs []uint) (map[uint][]*HostAndroidVPPSoftwareInstall, error)

	// ListHostAndroidSoftwareInstalls returns the hosts' host_android_software_installs rows by host and app id.
	ListHostAndroidSoftwareInstalls(ctx context.Context, hostIDs []uint) (map[uint]map[string]*HostAndroidSoftwareInstall, error)

	// GetAndroidAppStoreAppVersionsByID returns every Android App Store app version by its id, with only its
	// id, configuration and configuration change time.
	GetAndroidAppStoreAppVersionsByID(ctx context.Context) (map[uint]*VPPAppStoreApp, error)

	// BulkUpsertHostAndroidSoftwareInstalls deletes removedInstalls and upserts installs by host and app. An
	// upsert keeps a resend flag that was set after the install's policy was built.
	BulkUpsertHostAndroidSoftwareInstalls(ctx context.Context, installs []HostAndroidSoftwareInstall, removedInstalls []HostAndroidSoftwareInstall) error

	// ReplaceHostAndroidSoftwareInstalls deletes the host's host_android_software_installs rows of apps that
	// aren't in installs, and upserts installs.
	ReplaceHostAndroidSoftwareInstalls(ctx context.Context, hostID uint, installs []HostAndroidSoftwareInstall) error

	// SetHostAndroidSoftwareInstallsNeedsResend flags the hosts' host_android_software_installs rows for resend.
	// Set builtAfter to flag only rows whose policy was built after it, and adamID to flag only that app's rows.
	SetHostAndroidSoftwareInstallsNeedsResend(ctx context.Context, hostIDs []uint, builtAfter *time.Time, adamID *string) error

	// SetHostAndroidSoftwareInstallsVerified sets the host's pending host_android_software_installs rows to
	// verified when they were sent in appliedPolicyVersion or an earlier version.
	SetHostAndroidSoftwareInstallsVerified(ctx context.Context, hostID uint, appliedPolicyVersion int64) error

	// GetHostIDsWithRecentFailedVPPAppInstall returns the hosts among hostIDs that have a failed install of the App Store
	// app version created at or after since.
	GetHostIDsWithRecentFailedVPPAppInstall(ctx context.Context, vppAppTeamID uint, since time.Time, hostIDs []uint) (map[uint]struct{}, error)

	// GetSummaryHostSoftwareInstalls returns the software install summary for
	// the given software installer id.
	GetSummaryHostSoftwareInstalls(ctx context.Context, installerID uint) (*SoftwareInstallerStatusSummary, error)

	// GetSummaryHostVPPAppInstalls returns the VPP app install summary of the given versions of an app in a fleet,
	// keyed by vpp_apps_teams id. Pass all versions of the app, a host counts once per status across them.
	GetSummaryHostVPPAppInstalls(ctx context.Context, versions []*VPPAppStoreApp) (map[uint]*VPPAppStatusSummary, error)

	GetSoftwareInstallResults(ctx context.Context, resultsUUID string) (*HostSoftwareInstallerResult, error)

	// CleanupUnusedSoftwareInstallers will remove software installers that have
	// no references to them from the software_installers table.
	CleanupUnusedSoftwareInstallers(ctx context.Context, softwareInstallStore SoftwareInstallerStore, removeCreatedBefore time.Time) error
	// CleanupHostSoftwareInstalls deletes installs and uninstalls that finished
	// before olderThan, except those a host is still working on, those setup
	// experience refers to, and the newest one per host and installer in each
	// direction. The count is what was deleted before any failure.
	CleanupHostSoftwareInstalls(ctx context.Context, olderThan time.Time) (int64, error)

	// SaveInHouseAppUpdates persists new values to an existing in house app.
	SaveInHouseAppUpdates(ctx context.Context, payload *UpdateSoftwareInstallerPayload) error

	// GetInHouseAppMetadataByTeamAndTitleID returns the in house app corresponding to the specific team and title ids.
	GetInHouseAppMetadataByTeamAndTitleID(ctx context.Context, teamID *uint, titleID uint) (*SoftwareInstaller, error)

	// Remove host inhouseapp installs and upcoming inhouseapp install activities
	RemovePendingInHouseAppInstalls(ctx context.Context, inHouseAppID uint) error

	// GetSummaryHostSoftwareInstalls returns the software install summary for the in house app ID
	GetSummaryHostInHouseAppInstalls(ctx context.Context, teamID *uint, inHouseAppID uint) (*VPPAppStatusSummary, error)

	// DeleteInHouseApp deletes an in house app and removes pending installs for it
	DeleteInHouseApp(ctx context.Context, id uint) error

	// CreateInHouseAppInstallToken inserts a per-install download token. The
	// caller supplies the executor so the insert commits atomically with the
	// nano_commands row that embeds the token in its ManifestURL.
	CreateInHouseAppInstallToken(ctx context.Context, ex sqlx.ExtContext, token string, softwareTitleID, teamID, hostID uint) error

	// GetInHouseAppInstallTokenMetadata returns the binding for the token, or
	// NotFound if the token is unknown or expired (both cases collapse — the
	// caller must not surface the distinction).
	GetInHouseAppInstallTokenMetadata(ctx context.Context, token string) (*InHouseAppInstallTokenMetadata, error)

	DeleteExpiredInHouseAppInstallTokens(ctx context.Context) (int64, error)

	// CleanupUnusedSoftwareTitleIcons will remove software title icons that have
	// no references to them from the software_title_icons table.
	CleanupUnusedSoftwareTitleIcons(ctx context.Context, softwareTitleIconStore SoftwareTitleIconStore, removeCreatedBefore time.Time) error

	// BatchSetSoftwareInstallers sets the software installers for the given team or no team, and returns installer ids that were modified.
	BatchSetSoftwareInstallers(ctx context.Context, tmID *uint, installers []*UploadSoftwareInstallerPayload) ([]uint, error)
	// BatchSetInHouseAppsInstallers sets the in-house apps installers for the given team or no team.
	BatchSetInHouseAppsInstallers(ctx context.Context, tmID *uint, installers []*UploadSoftwareInstallerPayload) error
	GetSoftwareInstallers(ctx context.Context, tmID uint) ([]SoftwarePackageResponse, error)
	// GetSoftwareInstallersPendingDeletion returns the software installers on the given team
	// whose title matches none of the incoming (unique_identifier, source) title identifiers.
	// BatchSetSoftwareInstallers also keeps a title a payload attaches to by name, so the
	// caller filters those out. An empty incoming list returns all installers on the team.
	GetSoftwareInstallersPendingDeletion(ctx context.Context, tmID *uint, incoming []SoftwareTitleIdentifier) ([]DeletedSoftwarePackage, error)

	// HasSelfServiceSoftwareInstallers returns true if self-service software installers are available for the team or globally.
	HasSelfServiceSoftwareInstallers(ctx context.Context, platform string, teamID *uint) (bool, error)

	CreateOrUpdateSoftwareTitleIcon(ctx context.Context, payload *UploadSoftwareTitleIconPayload) (*SoftwareTitleIcon, error)
	GetSoftwareTitleIcon(ctx context.Context, teamID uint, titleID uint) (*SoftwareTitleIcon, error)
	GetTeamIdsForIconStorageId(ctx context.Context, storageID string) ([]uint, error)
	GetSoftwareIconsByTeamAndTitleIds(ctx context.Context, teamID uint, titleIDs []uint) (map[uint]SoftwareTitleIcon, error)
	DeleteSoftwareTitleIcon(ctx context.Context, teamID, titleID uint) error
	DeleteIconsAssociatedWithTitlesWithoutInstallers(ctx context.Context, teamID uint) error
	ActivityDetailsForSoftwareTitleIcon(ctx context.Context, teamID uint, titleID uint) (DetailsForSoftwareIconActivity, error)

	BatchInsertVPPApps(ctx context.Context, apps []*VPPApp) error
	GetAssignedVPPApps(ctx context.Context, teamID *uint) (map[VPPAppID]VPPAppTeam, error)
	// GetVPPApps returns every version of every VPP app on the team.
	GetVPPApps(ctx context.Context, teamID *uint) ([]VPPAppResponse, error)
	SetTeamVPPApps(ctx context.Context, teamID *uint, appIDs []VPPAppTeam, appStoreAppIDsToTitleIDs map[string]uint) (bool, error)
	// InsertVPPAppWithTeam writes the VPP app version to the team. A non-nil existingVPPAppTeamID updates that version by id,
	// nil inserts the version or updates the one with the same name.
	InsertVPPAppWithTeam(ctx context.Context, app *VPPApp, teamID *uint, existingVPPAppTeamID *uint) (*VPPApp, error)
	// GetAppStoreAppVersionCount returns how many versions of the VPP app are on the team, and whether one of them is named versionName.
	GetAppStoreAppVersionCount(ctx context.Context, teamID *uint, appID VPPAppID, versionName string) (versionCount uint, versionNameExists bool, err error)
	// GetDuplicateStringGroupsUnderCollation returns groups of strings from values that are duplicates under the utf8mb4_unicode_ci collation,
	// as the indices of the strings in values, one group per set of duplicates.
	GetDuplicateStringGroupsUnderCollation(ctx context.Context, values []string) ([]DuplicateStringGroup, error)
	GetVPPAppsToInstallDuringSetupExperience(ctx context.Context, teamID *uint, platform string) ([]VPPAppTeam, error)

	// GetAllVPPApps returns all the VPP apps in Fleet, across all teams.
	GetAllVPPApps(ctx context.Context) ([]*VPPApp, error)
	// InsertVPPApps inserts the given VPP apps in the database.
	InsertVPPApps(ctx context.Context, apps []*VPPApp) error

	// InsertHostVPPSoftwareInstall(ctx context.Context, hostID uint, appID VPPAppID, commandUUID, associatedEventID string, selfService bool, policyID *uint) error
	InsertHostVPPSoftwareInstall(ctx context.Context, hostID uint, appID VPPAppID, commandUUID, associatedEventID string, opts HostSoftwareInstallOptions) error
	GetPastActivityDataForVPPAppInstall(ctx context.Context, commandResults *mdm.CommandResults) (*User, *ActivityInstalledAppStoreApp, error)
	// RecordFailedVPPAppInstall records a VPP app install that Fleet failed
	// before sending it to the device (e.g. the managed app configuration
	// referenced a Fleet variable that can't be resolved for this host). It
	// writes a failed host_vpp_software_installs row without enqueuing an MDM
	// command or reserving a license, and returns the user + failed-install
	// activity to emit.
	RecordFailedVPPAppInstall(ctx context.Context, hostID uint, appID VPPAppID, commandUUID, failureReason string, opts HostSoftwareInstallOptions) (*User, *ActivityInstalledAppStoreApp, error)
	// RecordFailedInHouseAppInstall is the in-house (.ipa) counterpart of
	// RecordFailedVPPAppInstall.
	RecordFailedInHouseAppInstall(ctx context.Context, hostID, inHouseAppID uint, commandUUID, failureReason string, opts HostSoftwareInstallOptions) (*User, *ActivityTypeInstalledSoftware, error)
	// GetVPPInstallReleaseInfoForCancel looks up the canceled VPP install row
	// to decide whether (and how) to release a reserved VPP license seat.
	// Returns NotFound if no matching row exists.
	GetVPPInstallReleaseInfoForCancel(ctx context.Context, hostID uint, executionID string) (*VPPInstallReleaseInfo, error)
	// GetVPPAppInstallStatusByCommandUUID returns whether the VPP app from the given install command
	// is currently installed. Returns false if the command doesn't exist or app is not installed.
	GetVPPAppInstallStatusByCommandUUID(ctx context.Context, commandUUID string) (bool, error)
	// GetVPPInstallAutomationReasons returns whether a VPP install command was triggered by auto-update config, and
	// whether it re-sends an App Store app configuration.
	GetVPPInstallAutomationReasons(ctx context.Context, commandUUID string) (fromAutoUpdate bool, fromConfigurationResend bool, err error)
	GetVPPTokenByLocation(ctx context.Context, loc string) (*VPPTokenDB, error)

	// GetIncludedHostIDMapForVPPApp gets the set of hosts that are targeted/in scope for the
	// given VPP app, based on label membership.
	GetIncludedHostIDMapForVPPApp(ctx context.Context, vppAppTeamID uint) (map[uint]struct{}, error)
	// GetIncludedHostIDMapForVPPAppHosts returns the hosts among hostIDs that are in scope for the given VPP app, based
	// on label membership.
	GetIncludedHostIDMapForVPPAppHosts(ctx context.Context, vppAppTeamID uint, hostIDs []uint) (map[uint]struct{}, error)

	// GetExcludedHostIDMapForVPPApp gets the set of hosts that are NOT targeted/in scope for the
	// given VPP app, based on label membership.
	GetExcludedHostIDMapForVPPApp(ctx context.Context, vppAppTeamID uint) (map[uint]struct{}, error)

	// ClearVPPAppAutoInstallPolicyStatusForHosts clears out the status of the policy related to the given
	// VPP app for all the given hosts.
	ClearVPPAppAutoInstallPolicyStatusForHosts(ctx context.Context, vppAppTeamID uint, hostIDs []uint) error

	////////////////////////////////////////////////////////////////////////////////////
	// Setup Experience
	//

	SetSetupExperienceSoftwareTitles(ctx context.Context, platform string, teamID uint, titleIDs []uint) error
	// SetSetupExperienceCrossInstallersForInstaller replaces the
	// setup_experience_software_installers rows for a single installer on a
	// team with rows for the given platforms. Callers reconciling multiple
	// installers should invoke this once per installer.
	SetSetupExperienceCrossInstallersForInstaller(ctx context.Context, installerID uint, teamID uint, platforms []string) error
	// GetSoftwareInstallerIDsByTeamAndFilenamePlatform resolves installer IDs
	// from zipped (filename, platform) pairs on the given team.
	GetSoftwareInstallerIDsByTeamAndFilenamePlatform(ctx context.Context, teamID uint, filenames []string, platforms []string) ([]SoftwareInstallerLookupRow, error)
	ListSetupExperienceSoftwareTitles(ctx context.Context, platform string, teamID uint, opts ListOptions) ([]SoftwareTitleListResult, int, *PaginationMetadata, error)

	// SetHostAwaitingConfiguration sets a boolean indicating whether or not the given host is
	// in the setup experience flow (which runs during macOS Setup Assistant).
	SetHostAwaitingConfiguration(ctx context.Context, hostUUID string, inSetupExperience bool) error
	// GetHostAwaitingConfiguration returns a boolean indicating whether or not the given host is
	// in the setup experience flow (which runs during macOS Setup Assistant).
	GetHostAwaitingConfiguration(ctx context.Context, hostUUID string) (bool, error)

	// GetTeamsWithInstallerByHash gets a map of teamIDs (0 for No team) to software installers
	// metadata by the installer's hash.
	GetTeamsWithInstallerByHash(ctx context.Context, sha256, url string) (map[uint][]*ExistingSoftwareInstaller, error)

	// GetInstallerByTeamAndURL looks up an existing software installer by URL.
	// When teamID is non-nil, filters to that team. When nil, searches all teams
	// (cross-team fallback). Returns the most recently inserted active installer
	// matching the URL, including its storage_id and http_etag for conditional
	// downloads.
	GetInstallerByTeamAndURL(ctx context.Context, teamID *uint, url string) (*ExistingSoftwareInstaller, error)

	// TeamIDsWithSetupExperienceIdPEnabled returns the list of team IDs that
	// have the setup experience IdP (End user authentication) enabled. It uses
	// id 0 to represent "No team", should IdP be enabled for that team.
	TeamIDsWithSetupExperienceIdPEnabled(ctx context.Context) ([]uint, error)

	// ListSetupExperienceResultsByHostUUID lists the setup experience results for a host by its UUID.
	ListSetupExperienceResultsByHostUUID(ctx context.Context, hostUUID string, teamID uint) ([]*SetupExperienceStatusResult, error)

	// GetSetupExperiencePolicyIDsForHost returns the distinct policy IDs gating the host's non-terminal setup-experience
	// software items, i.e. the only policies setup experience should run during setup. An item is gated by every policy whose
	// install-software automation points at its installer, so this returns all of them, not just one per item.
	GetSetupExperiencePolicyIDsForHost(ctx context.Context, hostUUID string) ([]uint, error)

	// GetSetupExperiencePolicyIDsForInstaller returns the IDs of all policies whose install-software automation points at the
	// given software installer (scoped to the installer's team). The setup-experience gate skips the install only if every
	// in-scope policy passes, and installs if any fails.
	GetSetupExperiencePolicyIDsForInstaller(ctx context.Context, softwareInstallerID uint) ([]uint, error)

	// UpdateSetupExperienceStatusResult updates the given setup experience status result.
	UpdateSetupExperienceStatusResult(ctx context.Context, status *SetupExperienceStatusResult) error

	// EnqueueSetupExperienceItems enqueues the relevant setup experience items (software and
	// script) for a given host. It first clears out any pre-existing setup experience items that
	// were previously enqueued for the host (since the setup experience only happens once during
	// the initial device setup). It then adds any software and script that have been configured for
	// this team to the host's queue and sets their status to pending. If any items were enqueued,
	// it returns true, otherwise it returns false.
	//
	// It uses hostPlatformLike to cover scenarios where software items are not compatible with the target
	// platform. E.g. "deb" packages can only be queued for hosts with platform_like = "debian" (Ubuntu, Debian, etc.).
	// MacOS hosts have hosts.platform_like = 'darwin', Ubuntu and Debian hosts have hosts.platform_like = 'debian'
	// Fedora hosts have hosts.platform_like = 'rhel'. The hostPlatform argument (e.g. "darwin", "arch", "ubuntu", etc.)
	// is used for some validations, and to backfill hostPlatformLike if empty.
	EnqueueSetupExperienceItems(ctx context.Context, hostPlatform, hostPlatformLike, hostUUID string, teamID uint) (bool, error)

	// ResetSetupExperienceItemsAfterFailure resets any setup experience items that were canceled after
	// a software item failed to install on a host whose team was configured to stop setup experience on failure.
	ResetSetupExperienceItemsAfterFailure(ctx context.Context, hostPlatform, hostPlatformLike, hostUUID string, teamID uint) (bool, error)

	// CancelPendingSetupExperienceSteps cancels any setup experience items for the given host that aren't already completed.
	CancelPendingSetupExperienceSteps(ctx context.Context, hostUUID string) error
	// HostIDBySetupExperienceUUID returns the ID of the host that fleet.HostUUIDForSetupExperience gives hostUUID for: its osquery host ID
	// on Windows and Linux, and its UUID on the other platforms.
	HostIDBySetupExperienceUUID(ctx context.Context, hostUUID string) (uint, error)

	// GetSetupExperienceScript gets the setup experience script for a team. There can only be 1
	// setup experience script per team.
	GetSetupExperienceScript(ctx context.Context, teamID *uint) (*Script, error)

	// GetSetupExperienceScriptByID gets the setup experience script by its ID.
	GetSetupExperienceScriptByID(ctx context.Context, scriptID uint) (*Script, error)

	// SetSetupExperienceScript sets the setup experience script to the given script. It reports
	// whether the stored script actually changed (false when the same content is re-submitted).
	SetSetupExperienceScript(ctx context.Context, script *Script) (changed bool, err error)

	// DeleteSetupExperienceScript deletes the setup experience script for the given team.
	DeleteSetupExperienceScript(ctx context.Context, teamID *uint) error

	// MaybeUpdateSetupExperienceScriptStatus updates the status of the setup experience script for
	// the given host if the script result row exists. If there was an update, it returns true.
	// Otherwise, it returns false.
	MaybeUpdateSetupExperienceScriptStatus(ctx context.Context, hostUUID string, executionID string, status SetupExperienceStatusResultStatus) (bool, error)

	// MaybeUpdateSetupExperienceSoftwareInstallStatus updates the status of the setup experience
	// software installer for the given host if the software installer result row exists. If there
	// was an update, it returns true. Otherwise, it returns false.
	MaybeUpdateSetupExperienceSoftwareInstallStatus(ctx context.Context, hostUUID string, executionID string, status SetupExperienceStatusResultStatus) (bool, error)

	// MaybeUpdateSetupExperienceVPPStatus updates the status of the setup experience
	// VPP app for the given host if the VPP app installer row exists. If there was an update, it
	// returns true. Otherwise, it returns false.
	MaybeUpdateSetupExperienceVPPStatus(ctx context.Context, hostUUID string, commandUUID string, status SetupExperienceStatusResultStatus) (bool, error)

	// Fleet-maintained apps
	//

	// ListAvailableFleetMaintainedApps returns a list of Fleet-maintained apps, including software title ID if
	// either the maintained app or a custom package/VPP app for the same app is installed on the specified team,
	// if a team is specified.
	ListAvailableFleetMaintainedApps(ctx context.Context, teamID *uint, opt MaintainedAppListOptions) ([]MaintainedApp, *PaginationMetadata, error)

	// ClearRemovedFleetMaintainedApps deletes all Fleet-maintained apps that are not in the given
	// set of slugs.
	ClearRemovedFleetMaintainedApps(ctx context.Context, slugsToKeep []string) error

	// GetSetupExperienceCount returns the number of installers, vpp apps, and scritps available for
	// a team and platform
	GetSetupExperienceCount(ctx context.Context, platform string, teamID *uint) (*SetupExperienceCount, error)

	// GetMaintainedAppByID gets a Fleet-maintained app by its ID, including software title ID if
	// either the maintained app or a custom package/VPP app for the same app is installed on the specified team,
	// if a team is specified.
	GetMaintainedAppByID(ctx context.Context, appID uint, teamID *uint) (*MaintainedApp, error)

	// GetMaintainedAppBySlug gets a Fleet-maintained app by its slug
	GetMaintainedAppBySlug(ctx context.Context, slug string, teamID *uint) (*MaintainedApp, error)

	// UpsertMaintainedApp inserts or updates a maintained app using the updated
	// metadata provided via app.
	UpsertMaintainedApp(ctx context.Context, app *MaintainedApp) (*MaintainedApp, error)

	// ReconcileMaintainedAppSoftwareNames renames macOS software titles and software
	// rows to the canonical Fleet-maintained app name, since inventory and the installer
	// already share a title via bundle_identifier and only the name is wrong. Belongs to
	// the catalog sync, which is where those canonical names come from. Idempotent, and
	// ambiguity-aware for apps that share a bundle identifier.
	ReconcileMaintainedAppSoftwareNames(ctx context.Context) error

	// ReconcileWindowsMaintainedAppSoftwareTitles merges Windows software titles whose
	// reported name embeds the version (e.g. "Granola 7.373.2") into the title owned by
	// the Fleet-maintained app's installer, re-pointing every reference and deleting the
	// emptied title. Idempotent.
	//
	// Separate from the macOS pass because it reads only local installer and title state,
	// never the catalog: it must not be gated on a successful catalog fetch, and it wants
	// to run whenever those links change rather than when the catalog refreshes.
	ReconcileWindowsMaintainedAppSoftwareTitles(ctx context.Context) error

	// GetFMANamesByIdentifier returns unique_identifier -> canonical name for macOS
	// FMAs, used during software ingestion. Identifiers shared by differently-named
	// FMAs (e.g. Firefox and Firefox ESR) are omitted.
	GetFMANamesByIdentifier(ctx context.Context) (map[string]string, error)

	// GetWindowsFMAMatches returns the Windows Fleet-maintained apps that have been
	// added as an installer, populated with just what name matching needs: the catalog
	// name, unique identifier, platform, and the id and name of the software title the
	// installer owns. Used during software ingestion to collapse versioned program names
	// (e.g. "Granola 7.373.2") onto that title. See MaintainedApp.WinMatchPrefixes for how a
	// reported name is matched against them.
	GetWindowsFMAMatches(ctx context.Context) ([]MaintainedApp, error)

	// /////////////////////////////////////////////////////////////////////////////
	// Certificate management

	// BulkUpsertMDMManagedCertificates updates metadata regarding certificates on the host.
	BulkUpsertMDMManagedCertificates(ctx context.Context, payload []*MDMManagedCertificate) error

	// GetAppleHostMDMCertificateProfile returns the MDM profile information for the specified host UUID and profile UUID.
	// nil is returned if the profile is not found.
	GetAppleHostMDMCertificateProfile(ctx context.Context, hostUUID string, profileUUID string, caName string) (*HostMDMCertificateProfile, error)
	// GetWindowsHostMDMCertificateProfile returns the MDM profile information for the specified host UUID and profile UUID.
	// nil is returned if the profile is not found.
	GetWindowsHostMDMCertificateProfile(ctx context.Context, hostUUID string, profileUUID string, caName string) (*HostMDMCertificateProfile, error)

	// CleanUpMDMManagedCertificates removes all managed certificates that are not associated with any host+profile.
	CleanUpMDMManagedCertificates(ctx context.Context) error

	// RenewMDMManagedCertificates marks managed certificate profiles for resend when renewal is required
	RenewMDMManagedCertificates(ctx context.Context) error

	// ListHostMDMManagedCertificates returns the managed certificates for the given host UUID
	ListHostMDMManagedCertificates(ctx context.Context, hostUUID string) ([]*MDMManagedCertificate, error)

	// ListMDMManagedCertificatesForHostProfiles returns the managed certificates of the given host and profile pairs.
	ListMDMManagedCertificatesForHostProfiles(ctx context.Context, hostProfiles []HostProfileUUID) ([]*MDMManagedCertificate, error)

	// ResendHostCertificateProfile marks the given profile UUID to be resent to the host with the given UUID. It
	// also deactivates prior nano commands and resets the retry counter for the profile UUID and host UUID.
	ResendHostCertificateProfile(ctx context.Context, hostUUID string, profUUID string) error

	// ResendWindowsHostCertificateProfile marks the given Windows profile to be resent to the given host after Fleet
	// turned a SCEP request away (an expired or rejected challenge).
	ResendWindowsHostCertificateProfile(ctx context.Context, hostUUID string, profUUID string) error

	// /////////////////////////////////////////////////////////////////////////////
	// Secret variables

	// UpsertSecretVariables inserts or updates secret variables in the database.
	// It returns the names of the variables that were created and the names of
	// those that were updated, so callers can emit the corresponding activities.
	UpsertSecretVariables(ctx context.Context, secretVariables []SecretVariable) (created []string, updated []string, err error)

	// CreateSecretVariable inserts a secret variable (value encrypted) and returns its ID.
	// Returns an AlreadyExistsError error if there's already a secret variable with the same name.
	CreateSecretVariable(ctx context.Context, name string, value string) (id uint, err error)
	// ListSecretVariables returns a list of secret variable identifiers filtered with the provided sorting and pagination options.
	// Returns a count of total secret variable identifiers on all (filtered) pages, and pagination metadata if opt.IncludeMetadata is true.
	ListSecretVariables(ctx context.Context, opt ListOptions) (secretVariables []SecretVariableIdentifier, meta *PaginationMetadata, count int, err error)
	// DeleteSecretVariable deletes a secret variable by ID and returns the name of the deleted variable.
	// Returns a NotFoundError error if there's no secret variable with such ID.
	DeleteSecretVariable(ctx context.Context, id uint) (name string, err error)

	// GetSecretVariables retrieves secret variables from the database that match the given names.
	GetSecretVariables(ctx context.Context, names []string) ([]SecretVariable, error)

	// ValidateEmbeddedSecrets parses fleet secrets from a list of
	// documents and checks that they exist in the database.
	ValidateEmbeddedSecrets(ctx context.Context, documents []string) error

	// ExpandEmbeddedSecrets expands the fleet secrets in a
	// document using the secrets stored in the datastore.
	ExpandEmbeddedSecrets(ctx context.Context, document string) (string, error)

	// ExpandEmbeddedSecretsAndUpdatedAt is like ExpandEmbeddedSecrets but also
	// returns the latest updated_at time of the secrets used in the expansion.
	ExpandEmbeddedSecretsAndUpdatedAt(ctx context.Context, document string) (string, *time.Time, error)

	// ExpandHostSecrets expands host-scoped secrets ($FLEET_HOST_SECRET_*) in the document. enrollmentID is the
	// enrollment's device channel ID: the UDID, or the EnrollmentID for ADUE.
	ExpandHostSecrets(ctx context.Context, document string, enrollmentID string) (string, error)

	// GetLiveWindowsMDMOneTimeEnrollSecret returns the unconsumed one-time enroll secret minted for the Windows MDM enrollment,
	// or "" when there is none, which is the normal state for a host that already runs fleetd. Windows identifies its subject by
	// enrollment rather than by host UUID, because the host may not exist yet when the secret is minted.
	GetLiveWindowsMDMOneTimeEnrollSecret(ctx context.Context, enrollmentID uint) (string, error)

	// WindowsMDMEnrollSecretUsedByOrbit reports whether orbit has enrolled with a one-time enroll secret minted for the Windows MDM
	// enrollment, which means fleetd is installed on the device.
	WindowsMDMEnrollSecretUsedByOrbit(ctx context.Context, enrollmentID uint) (bool, error)

	// MintWindowsMDMOneTimeEnrollSecret makes sure the Windows MDM enrollment has a live one-time enroll secret, reusing an
	// unconsumed one. Called when Fleet is about to install fleetd on the device. Returns a NotFound error for an unknown enrollment.
	MintWindowsMDMOneTimeEnrollSecret(ctx context.Context, enrollmentID uint) error

	// QueueWindowsMDMEnrollSecretPush makes sure the Windows MDM enrollment has a live one-time enroll secret, reusing an unconsumed
	// one, and queues pushCmd, which delivers it, plus installCmd when not nil, in one transaction. It does nothing and returns false
	// when WindowsMDMEnrollSecretPushed reports the live secret as pushed.
	QueueWindowsMDMEnrollSecretPush(ctx context.Context, enrollmentID uint, pushCmd, installCmd *MDMWindowsCommand) (bool, error)

	// DeleteUnusedWindowsMDMOneTimeEnrollSecrets deletes the unused one-time enroll secrets not bound to a host that were minted for
	// the Windows MDM enrollment.
	DeleteUnusedWindowsMDMOneTimeEnrollSecrets(ctx context.Context, enrollmentID uint) error

	// WindowsMDMEnrollSecretPushed reports whether a push of the Windows MDM enrollment's live one-time enroll secret, a command
	// targeting pushLocURI queued since the secret was minted, is still pending or was delivered successfully. It is false when the
	// enrollment has no live secret, or when the last push failed on the device.
	WindowsMDMEnrollSecretPushed(ctx context.Context, enrollmentID uint, pushLocURI string) (bool, error)

	// MDMWindowsEnrollSecretPolicySentSinceDelete reports whether a command targeting installLocURI that carries policyLocURI (a
	// fleetd install that sent the enroll secret through the registry) is queued for the Windows MDM enrollment or was accepted by its
	// device, and is newer than the enrollment's last command targeting policyLocURI.
	MDMWindowsEnrollSecretPolicySentSinceDelete(ctx context.Context, enrollmentID uint, installLocURI, policyLocURI string) (bool, error)

	// MDMWindowsGetCommandAttempts summarizes the commands targeting targetLocURI, pending or answered, of the Windows MDM enrollment.
	MDMWindowsGetCommandAttempts(ctx context.Context, enrollmentID uint, targetLocURI string) (*MDMWindowsCommandAttempts, error)

	// /////////////////////////////////////////////////////////////////////////////
	// Custom host vitals
	CreateCustomHostVital(ctx context.Context, name string) (CustomHostVital, error)
	ListCustomHostVitals(ctx context.Context, opt ListOptions) (customHostVitals []CustomHostVital, meta *PaginationMetadata, count int, err error)
	UpdateCustomHostVital(ctx context.Context, id uint, name string) (CustomHostVital, error)
	DeleteCustomHostVital(ctx context.Context, id uint) (name string, err error)
	SetHostCustomHostVitalValue(ctx context.Context, hostID uint, vitalID uint, value string) error
	GetHostCustomHostVitals(ctx context.Context, hostID uint) ([]HostCustomHostVital, error)
	GetCustomHostVitals(ctx context.Context, ids []uint) ([]CustomHostVital, error)
	// ValidateReferencedCustomHostVitals parses $FLEET_HOST_VITAL_<id> tokens from
	// the given documents and checks that every referenced id exists. Returns a
	// MissingCustomHostVitalsError if any referenced id is unknown.
	ValidateReferencedCustomHostVitals(ctx context.Context, documents []string) error

	// ExpandCustomHostVitals substitutes $FLEET_HOST_VITAL_<id> tokens in the
	// document with the given host's stored values (format-aware escaping).
	// Returns a MissingCustomHostVitalValueError if a referenced vital has no value
	// for the host.
	ExpandCustomHostVitals(ctx context.Context, hostID uint, document string) (string, error)

	UpsertCustomHostVitals(ctx context.Context, vitals []CustomHostVital) (created []CustomHostVital, deleted []CustomHostVital, err error)

	// /////////////////////////////////////////////////////////////////////////////
	// Android

	AndroidDatastore

	// NewMDMAndroidConfigProfile creates a new Android MDM config profile.
	NewMDMAndroidConfigProfile(ctx context.Context, cp MDMAndroidConfigProfile, usesFleetVars []FleetVarName) (*MDMAndroidConfigProfile, error)

	// GetMDMAndroidConfigProfile returns the Android MDM profile corresponding
	// to the specified profile uuid.
	GetMDMAndroidConfigProfile(ctx context.Context, profileUUID string) (*MDMAndroidConfigProfile, error)

	// UpdateMDMAndroidConfigProfile updates an existing profile's contents (if
	// cp.RawJSON is non-empty) and/or label targeting in place. cp.Name must
	// match the existing profile's -- name is an Android profile's only
	// identity and cannot change on this path.
	UpdateMDMAndroidConfigProfile(ctx context.Context, cp MDMAndroidConfigProfile, usesFleetVars []FleetVarName) (*MDMAndroidConfigProfile, error)

	// DeleteMDMAndroidConfigProfile deletes the Android MDM profile corresponding to
	// the specified profile uuid.
	DeleteMDMAndroidConfigProfile(ctx context.Context, profileUUID string) error

	// GetMDMAndroidProfilesSummary summarizes the current state of Android profiles on each
	// Android host in the specified team (or, if no team is specified, each host that is not
	// assigned to any team).
	GetMDMAndroidProfilesSummary(ctx context.Context, teamID *uint) (*MDMProfilesSummary, error)

	// GetHostCertificateTemplates returns what certificate templates are currently associated with the specified host.
	GetHostCertificateTemplates(ctx context.Context, hostUUID string) ([]HostCertificateTemplate, error)

	// CreatePendingCertificateTemplatesForExistingHosts creates pending certificate template records
	// for all enrolled Android hosts in the team when a new certificate template is added.
	CreatePendingCertificateTemplatesForExistingHosts(ctx context.Context, certificateTemplateID uint, teamID uint) (int64, error)

	// CreatePendingCertificateTemplatesForNewHost creates pending certificate template records
	// for a newly enrolled Android host based on their team's certificate templates.
	CreatePendingCertificateTemplatesForNewHost(ctx context.Context, hostUUID string, teamID uint) (int64, error)

	// RevertStaleCertificateTemplates reverts certificate templates stuck in 'delivering' status
	// for longer than the specified duration back to 'pending'.
	RevertStaleCertificateTemplates(ctx context.Context, staleDuration time.Duration) (int64, error)

	// GetHostMDMAndroidProfiles retrieves the Android MDM profiles for a specific host.
	GetHostMDMAndroidProfiles(ctx context.Context, hostUUID string) ([]HostMDMAndroidProfile, error)

	// NewAndroidPolicyRequest saves details about a new Android AMAPI request.
	NewAndroidPolicyRequest(ctx context.Context, req *android.MDMAndroidPolicyRequest) error

	// GetAndroidPolicyRequestByUUID retrieves an Android policy request by ID.
	GetAndroidPolicyRequestByUUID(ctx context.Context, requestUUID string) (*android.MDMAndroidPolicyRequest, error)

	// ListMDMAndroidProfilesToSend lists the Android hosts that need to have
	// their configuration profiles (Android policy) sent. It returns two lists,
	// the list of profiles to apply and the list of profiles to remove.
	// When cursor is non-empty, only hosts with host_uuid > cursor are
	// considered. When batchSize > 0, at most batchSize distinct hosts are
	// returned.
	ListMDMAndroidProfilesToSend(ctx context.Context, cursor string, batchSize int) ([]*MDMAndroidProfilePayload, []*MDMAndroidProfilePayload, error)

	// GetMDMAndroidReconcileCursor returns the persisted host_uuid cursor
	// used by the Android MDM reconciliation cron to bound per-tick work.
	GetMDMAndroidReconcileCursor(ctx context.Context) (string, error)

	// SetMDMAndroidReconcileCursor persists the host_uuid cursor used by
	// the Android MDM reconciliation cron. See GetMDMAndroidReconcileCursor.
	SetMDMAndroidReconcileCursor(ctx context.Context, cursor string) error

	// ListAndroidFleetDefaultPolicyProfiles returns the label-less Android profiles that set a passcode key or
	// policyEnforcementRules, which are the profiles a fleet's default policy is built from. A nil teamID lists
	// every fleet's; otherwise only that fleet's (0 is Unassigned).
	ListAndroidFleetDefaultPolicyProfiles(ctx context.Context, teamID *uint) ([]*MDMAndroidConfigProfile, error)

	// GetAndroidFleetDefaultPolicyChecksums returns, keyed by team ID (0 is Unassigned), the checksum of the
	// default policy last sent to AMAPI for each fleet.
	GetAndroidFleetDefaultPolicyChecksums(ctx context.Context) (map[uint][]byte, error)

	// ListAndroidFleetDefaultPolicyDeletedFleets returns the IDs of deleted fleets that still have a default
	// policy. Zero-touch tokens can't be deleted, so their policies are kept in line with Unassigned's.
	ListAndroidFleetDefaultPolicyDeletedFleets(ctx context.Context) ([]uint, error)

	// SetAndroidFleetDefaultPolicyChecksum records the checksum of the default policy last sent for a fleet,
	// only if the stored checksum is still previous (nil: only if there's none), so a concurrent writer's
	// record isn't overwritten.
	SetAndroidFleetDefaultPolicyChecksum(ctx context.Context, teamID uint, checksum, previous []byte) error

	// MarkAndroidFleetDefaultPolicyUnverified records that a fleet's default policy exists without vouching
	// for its content, so the next reconcile sends it again.
	MarkAndroidFleetDefaultPolicyUnverified(ctx context.Context, teamID uint) error

	// GetMDMAndroidProfilesContents retrieves the contents of the Android
	// profiles with the specified UUIDs.
	GetMDMAndroidProfilesContents(ctx context.Context, uuids []string) (map[string]json.RawMessage, error)

	// ListAndroidEnrolledDevicesForReconcile returns the list of Android devices
	// that are currently marked as enrolled in Fleet (host_mdm.enrolled=1).
	// It returns a minimal device struct with host and device identifiers.
	ListAndroidEnrolledDevicesForReconcile(ctx context.Context) ([]*android.Device, error)

	// InsertAndroidSetupExperienceSoftwareInstall inserts a new Android
	// VPP app install record for the setup experience flow.
	InsertAndroidSetupExperienceSoftwareInstall(ctx context.Context, payload *HostAndroidVPPSoftwareInstall) error

	// HasAndroidAppConfigurationChanged compares newConfig with the configuration of the version with vppAppTeamID, or of the first-added version when vppAppTeamID is nil.
	HasAndroidAppConfigurationChanged(ctx context.Context, applicationID string, teamID uint, vppAppTeamID *uint, newConfig []byte) (bool, error)

	SetAndroidAppInstallPendingApplyConfig(ctx context.Context, hostUUID, applicationID string, policyVersion int64) error

	// BulkGetAndroidAppConfigurations retrieves the Android app configurations of the
	// versions with the given ids and returns them indexed by the app id.
	BulkGetAndroidAppConfigurations(ctx context.Context, vppAppTeamIDs []uint) (map[string][]byte, error)

	ListMDMAndroidUUIDsToHostIDs(ctx context.Context, hostIDs []uint) (map[string]uint, error)

	// VPP App Configuration (iOS/iPadOS)
	GetVPPAppConfiguration(ctx context.Context, vppAppTeamID uint) ([]byte, error)
	// HasVPPAppConfigurationChanged compares newConfig with the configuration of the version with vppAppTeamID, or of the first-added version when vppAppTeamID is nil.
	HasVPPAppConfigurationChanged(ctx context.Context, platform InstallableDevicePlatform, adamID string, teamID uint, vppAppTeamID *uint, newConfig []byte) (bool, error)
	// BulkGetVPPAppConfigurations returns the configurations of the versions with the given ids, indexed by version id.
	BulkGetVPPAppConfigurations(ctx context.Context, vppAppTeamIDs []uint) (map[uint][]byte, error)

	// In-House App Configuration (iOS/iPadOS).
	GetInHouseAppConfiguration(ctx context.Context, inHouseAppID uint) ([]byte, error)

	// /////////////////////////////////////////////////////////////////////////////
	// SCIM

	// CreateScimUser creates a new SCIM user in the database
	CreateScimUser(ctx context.Context, user *ScimUser) (uint, error)
	// SetScimUserFleetUserID sets the durable link from a SCIM user to its
	// matching Fleet user. Set-once: a no-op when a link is already set, so an
	// established link can never be re-pointed (it is only cleared by the FK
	// when the linked Fleet user is deleted).
	SetScimUserFleetUserID(ctx context.Context, scimUserID uint, fleetUserID uint) error
	// ScimUserByID retrieves a SCIM user by ID
	ScimUserByID(ctx context.Context, id uint) (*ScimUser, error)
	// ScimUserByUserName retrieves a SCIM user by username
	ScimUserByUserName(ctx context.Context, userName string) (*ScimUser, error)
	// ScimUserByUserNameOrEmail finds a SCIM user by username. If it cannot find one, then it tries email, if set.
	// If multiple users are found with the same email, we log an error and return nil.
	// Emails and groups are NOT populated in this method.
	ScimUserByUserNameOrEmail(ctx context.Context, userName string, email string) (*ScimUser, error)
	// ScimUserByHostID retrieves a SCIM user associated with a host ID
	ScimUserByHostID(ctx context.Context, hostID uint) (*HostScimUser, error)
	// ExistingScimUserIDs returns the subset of the provided SCIM user IDs that exist.
	ExistingScimUserIDs(ctx context.Context, ids []uint) (map[uint]struct{}, error)
	// ExistingScimGroupIDs returns the subset of the provided SCIM group IDs that exist.
	ExistingScimGroupIDs(ctx context.Context, ids []uint) (map[uint]struct{}, error)
	// ReplaceScimUser replaces an existing SCIM user in the database
	ReplaceScimUser(ctx context.Context, user *ScimUser) ([]ActivityTypeResentCertificate, error)
	// DeleteScimUser deletes a SCIM user from the database
	DeleteScimUser(ctx context.Context, id uint) ([]ActivityTypeResentCertificate, error)
	// ListScimUsers retrieves a list of SCIM users with optional filtering
	ListScimUsers(ctx context.Context, opts ScimUsersListOptions) (users []ScimUser, totalResults uint, err error)
	// CreateScimGroup creates a new SCIM group in the database
	CreateScimGroup(ctx context.Context, group *ScimGroup) (uint, error)
	// ScimGroupByID retrieves a SCIM group by ID
	// If excludeUsers is true, the group's users will not be fetched
	ScimGroupByID(ctx context.Context, id uint, excludeUsers bool) (*ScimGroup, error)
	// ScimGroupByDisplayName retrieves a SCIM group by display name
	ScimGroupByDisplayName(ctx context.Context, displayName string) (*ScimGroup, error)
	// ReplaceScimGroup replaces an existing SCIM group in the database
	ReplaceScimGroup(ctx context.Context, group *ScimGroup) error
	// ApplyScimGroupPatch updates an existing SCIM group's attributes and applies
	// only the membership changes described by deltas, leaving every other member
	// of the group untouched.
	ApplyScimGroupPatch(ctx context.Context, group *ScimGroup, deltas ScimGroupMemberDeltas) error
	// DeleteScimGroup deletes a SCIM group from the database
	DeleteScimGroup(ctx context.Context, id uint) error
	// ListScimGroups retrieves a list of SCIM groups with pagination
	ListScimGroups(ctx context.Context, opts ScimGroupsListOptions) (groups []ScimGroup, totalResults uint, err error)
	// ScimLastRequest retrieves the last SCIM request info
	ScimLastRequest(ctx context.Context) (*ScimLastRequest, error)
	// UpdateScimLastRequest updates the last SCIM request info
	UpdateScimLastRequest(ctx context.Context, lastRequest *ScimLastRequest) error
	// MaybeAssociateHostWithScimUser links a host with a SCIM user based on MDM IdP and IdP user ID
	MaybeAssociateHostWithScimUser(ctx context.Context, hostID uint) error

	// /////////////////////////////////////////////////////////////////////////////
	// Challenges

	// NewChallenge generates a random, base64-encoded challenge for the given scope and inserts it into the challenges
	// table.
	NewChallenge(ctx context.Context, scope ChallengeScope) (string, error)
	// ConsumeChallenge checks if a valid challenge exists in the challenges table for the given scope and deletes it if
	// it does. The error will include sql.ErrNoRows if the challenge is not found, is expired, or was created for a
	// different scope; in the last case the challenge is left in place.
	ConsumeChallenge(ctx context.Context, challenge string, scope ChallengeScope) error
	// CleanupExpiredChallenges removes expired challenges from the challenges table,
	// intended to be run as a cron job.
	CleanupExpiredChallenges(ctx context.Context) (int64, error)

	// /////////////////////////////////////////////////////////////////////////////
	// Microsoft Compliance Partner

	// ConditionalAccessMicrosoftCreateIntegration creates the Conditional Access integration on the datastore.
	// The integration is created as "not done".
	// Currently only one integration can be configured, so this method replaces any existing integration.
	ConditionalAccessMicrosoftCreateIntegration(ctx context.Context, tenantID, proxyServerSecret string) error
	// ConditionalAccessMicrosoftGet returns the current Conditional Access integration.
	// Returns a NotFoundError error if there's none.
	ConditionalAccessMicrosoftGet(ctx context.Context) (*ConditionalAccessMicrosoftIntegration, error)
	// ConditionalAccessMicrosoftMarkSetupDone marks the configuration as done on the datastore.
	ConditionalAccessMicrosoftMarkSetupDone(ctx context.Context) error
	// ConditionalAccessMicrosoftDelete deletes the integration from the datastore.
	// It will also cleanup all recorded compliance status of all hosts from the datastore.
	ConditionalAccessMicrosoftDelete(ctx context.Context) error
	// GetGoogleConditionalAccessIntegration returns the Google conditional access integration.
	// Returns a NotFoundError error if there's none.
	GetGoogleConditionalAccessIntegration(ctx context.Context) (*ConditionalAccessGoogleIntegration, error)
	// SaveGoogleConditionalAccessIntegration creates or replaces the single Google
	// conditional access integration.
	SaveGoogleConditionalAccessIntegration(ctx context.Context, integration *ConditionalAccessGoogleIntegration) error
	// DeleteGoogleConditionalAccessDevicesExcept deletes up to limit device rows, with
	// their DeviceUser rows, that belong to a customer other than customerID, and returns
	// how many device rows it deleted. Rows with no customer yet are kept, so an empty
	// customer ID deletes every row that has one.
	DeleteGoogleConditionalAccessDevicesExcept(ctx context.Context, customerID string, limit int) (int, error)
	// PurgeDeletedGoogleConditionalAccessIntegration deletes up to limit device rows of an
	// integration deleted before deletedBefore, and the integration row once none are left.
	// Rows with no customer, migrated from the bookmark flow, are kept.
	// It does nothing for an integration that isn't deleted, and reports whether rows remain.
	PurgeDeletedGoogleConditionalAccessIntegration(ctx context.Context, deletedBefore time.Time, limit int) (bool, error)
	// SetGoogleConditionalAccessIntegrationState sets the integration's state and error
	// message if it still has the registration whose secret is given and is in one of
	// fromStates, and reports whether it did.
	SetGoogleConditionalAccessIntegrationState(ctx context.Context, secret string, fromStates []ConditionalAccessGoogleState, toState ConditionalAccessGoogleState, errorMessage *string) (bool, error)
	// ClearGoogleConditionalAccessIntegrationSecret is SetGoogleConditionalAccessIntegrationState
	// for a secret fleetdm.com no longer holds: the same update clears the secret.
	ClearGoogleConditionalAccessIntegrationSecret(ctx context.Context, secret string, fromStates []ConditionalAccessGoogleState, toState ConditionalAccessGoogleState, errorMessage *string) (bool, error)
	// GetGoogleConditionalAccessDevice returns the host's registration row for the
	// customer with its DeviceUsers, or a NotFoundError.
	GetGoogleConditionalAccessDevice(ctx context.Context, hostUUID, customerID string) (*GoogleConditionalAccessDevice, error)
	// StartGoogleConditionalAccessRegistration counts a registration attempt and stores
	// the hash of the host's single-use token, which expires after tokenTTL. It creates the row, or
	// takes over another customer's row and drops its names. It returns false and changes
	// nothing when the host already made GoogleConditionalAccessMaxRegistrationAttempts
	// within GoogleConditionalAccessRegistrationWindow.
	StartGoogleConditionalAccessRegistration(ctx context.Context, hostUUID, customerID string, tokenHash []byte, tokenTTL time.Duration) (bool, error)
	// ConsumeGoogleConditionalAccessRegistrationToken clears the token and the attempt
	// counter of the row holding it and returns the host UUID. It returns a
	// NotFoundError for an unknown or expired token, or one of another customer.
	ConsumeGoogleConditionalAccessRegistrationToken(ctx context.Context, customerID string, tokenHash []byte) (string, error)
	// RecordGoogleConditionalAccessRegistration stores the names on the host as pending,
	// clearing a queued unmark of any of them, and resets the token and the attempt
	// counter. The host's other names are queued for unmark, or deleted when stale. The
	// host's Google device ID becomes the device of the first name, unless one of the
	// names is under the ID it already has. A name stored on another host of the
	// customer, or a device ID bound to another host, fails with a
	// *GoogleConditionalAccessDeviceUserConflictError and nothing is written.
	RecordGoogleConditionalAccessRegistration(ctx context.Context, hostUUID, customerID string, names []string) error
	// UpdateGoogleConditionalAccessDeviceUserState sets a name's state and error message
	// if it is still in fromState, and reports whether it did.
	UpdateGoogleConditionalAccessDeviceUserState(ctx context.Context, name string, fromState, toState GoogleConditionalAccessDeviceUserState, errorMessage *string) (bool, error)
	// QueueGoogleConditionalAccessUnmarkOfUnenrolledHosts queues, for up to limit of the
	// customer's hosts that have a name marked or waiting to be and are deleted or no
	// longer MDM-enrolled, the names for the UNMANAGED write, and clears their Google
	// device IDs. It returns how many hosts it queued. Deleting and unenrolling a host
	// queue the same in their own transaction; this catches a registration that commits
	// after it.
	QueueGoogleConditionalAccessUnmarkOfUnenrolledHosts(ctx context.Context, customerID string, limit int) (int, error)
	// ListGoogleConditionalAccessDeviceUsers lists names in name order.
	ListGoogleConditionalAccessDeviceUsers(ctx context.Context, filter GoogleConditionalAccessDeviceUserFilter) ([]GoogleConditionalAccessDeviceUser, error)
	// DeleteGoogleConditionalAccessUnmarkedDeviceUser deletes a name queued for unmark once
	// it is unmarked, and the host's row when that was its last name and the row has no
	// device ID. It reports whether it deleted the name, which it doesn't once the host
	// registered the name again.
	DeleteGoogleConditionalAccessUnmarkedDeviceUser(ctx context.Context, name string) (bool, error)
	// ListGoogleConditionalAccessBookmarkHosts lists, in host ID order after afterHostID,
	// company-owned MDM-enrolled hosts with a Google device ID and no DeviceUsers stored,
	// whose row belongs to the customer or to none yet.
	ListGoogleConditionalAccessBookmarkHosts(ctx context.Context, customerID string, afterHostID uint, limit int) ([]GoogleConditionalAccessBookmarkHost, error)
	// ListGoogleConditionalAccessUnresolvedAndroidHosts lists company-owned MDM-enrolled
	// Android hosts with no DeviceUser marked or waiting to be for the customer, fewest
	// resolution attempts first, among those with at least minAttempts attempts and, when
	// maxAttempts is above 0, fewer than maxAttempts.
	ListGoogleConditionalAccessUnresolvedAndroidHosts(ctx context.Context, customerID string, minAttempts, maxAttempts, limit int) ([]GoogleConditionalAccessAndroidHost, error)
	// CountGoogleConditionalAccessResolutionAttempt counts a resolution of an Android host
	// that found no DeviceUser. Recording a registration resets the count.
	CountGoogleConditionalAccessResolutionAttempt(ctx context.Context, hostUUID, customerID string) error

	// ListAppleMobileConditionalAccessHosts returns verified iPhones and iPads
	// with MDM evidence and the last confirmed report, ordered by host ID. It includes
	// hosts deleted while compliant or with no confirmed report until a report that they are no longer managed is confirmed.
	ListAppleMobileConditionalAccessHosts(ctx context.Context, afterHostID uint, limit int) ([]AppleMobileConditionalAccessHost, error)
	// ClearAppleMobileConditionalAccessReport forgets the last confirmed report before another is sent, so
	// that one that is never confirmed is sent again. It returns false if the registration has changed.
	ClearAppleMobileConditionalAccessReport(ctx context.Context, status *HostConditionalAccessStatus) (bool, error)
	// GetAppleMobileConditionalAccessState returns whether an iOS or iPadOS host is
	// enrolled, by the sync's check, whether it has a verified Entra device ID from its
	// current enrollment, and whether it was last reported as non-compliant.
	GetAppleMobileConditionalAccessState(ctx context.Context, hostID uint) (*AppleMobileConditionalAccessState, error)
	// VerifyEntraSignInSecret reports whether secret is the one in the host's current web clip link.
	VerifyEntraSignInSecret(ctx context.Context, hostUUID, secret string) (bool, error)
	// StartMicrosoftConditionalAccessRegistration counts a web clip sign-in attempt and
	// stores the hash of its one-time token, which expires after tokenTTL. It stores
	// nothing and returns false when the host already made
	// MicrosoftConditionalAccessMaxRegistrationAttempts within
	// MicrosoftConditionalAccessRegistrationWindow.
	StartMicrosoftConditionalAccessRegistration(ctx context.Context, hostUUID, tenantID string, tokenHash []byte, tokenTTL time.Duration) (bool, error)
	// ConsumeMicrosoftConditionalAccessRegistrationToken clears the token with this hash
	// and the host's attempt counter, and returns the host's UUID. The token is cleared
	// even when it has expired or belongs to another tenant, and then a not found error
	// is returned, as it is for an unknown token.
	ConsumeMicrosoftConditionalAccessRegistrationToken(ctx context.Context, tenantID string, tokenHash []byte) (string, error)
	// ConfirmAppleMobileConditionalAccess records a completed upload only for the registration that was sent.
	// It removes the registration of a deleted host reported as neither managed nor compliant.
	ConfirmAppleMobileConditionalAccess(ctx context.Context, status *HostConditionalAccessStatus, managed, compliant bool) error
	// LoadHostConditionalAccessStatus will load the current "Conditional Access" status of a host.
	// The status holds Entra's "Device ID", "User Principal Name", and last reported "managed" and "compliant" status.
	// Returns a NotFoundError error if there's no entry for the host, or its device ID isn't verified.
	LoadHostConditionalAccessStatus(ctx context.Context, hostID uint) (*HostConditionalAccessStatus, error)
	// CreateHostConditionalAccessStatus creates the entry for the host on the datastore.
	// This does not set the "managed" or "compliant" status yet, this just creates the entry needed with Entra information.
	// If the host already has a different deviceID/userPrincipalName it will override them. The entry of an
	// iPhone or iPad that enrolled again since is renewed even when they're the same.
	// It returns whether the entry was created, changed or renewed, and a ConflictError if another host has deviceID.
	// A verified deviceID (from an Entra-signed token) replaces unverified claims from other hosts.
	// It returns a NotFoundError error if the host no longer exists.
	CreateHostConditionalAccessStatus(ctx context.Context, hostID uint, deviceID string, userPrincipalName string, verified bool) (bool, error)
	// SetHostConditionalAccessStatus sets the "managed" and "compliant" statuses last reported to Entra,
	// including a report Entra rejected because the user wasn't found.
	// It does nothing if the host doesn't have a status entry created with CreateHostConditionalAccessStatus yet.
	SetHostConditionalAccessStatus(ctx context.Context, hostID uint, managed, compliant bool) error

	// /////////////////////////////////////////////////////////////////////////////
	// Host identity certificates

	// GetHostIdentityCertBySerialNumber gets the unrevoked valid cert corresponding to the provided serial number.
	GetHostIdentityCertBySerialNumber(ctx context.Context, serialNumber uint64) (*types.HostIdentityCertificate, error)
	// GetHostIdentityCertByName gets the unrevoked valid cert corresponding to the provided name (CN).
	GetHostIdentityCertByName(ctx context.Context, name string) (*types.HostIdentityCertificate, error)
	// UpdateHostIdentityCertHostIDBySerial updates the host ID associated with a certificate using its serial number.
	UpdateHostIdentityCertHostIDBySerial(ctx context.Context, serialNumber uint64, hostID uint) error

	// /////////////////////////////////////////////////////////////////////////////
	// Conditional access certificates

	// GetConditionalAccessCertHostIDBySerialNumber retrieves the host_id for a valid certificate by serial number.
	GetConditionalAccessCertHostIDBySerialNumber(ctx context.Context, serial uint64) (uint, error)
	// GetConditionalAccessCertCreatedAtByHostID retrieves the created_at timestamp of the most recent certificate for a host.
	GetConditionalAccessCertCreatedAtByHostID(ctx context.Context, hostID uint) (*time.Time, error)
	// RevokeOldConditionalAccessCerts revokes old certificates for hosts that have a newer certificate.
	// Returns the number of certificates revoked.
	RevokeOldConditionalAccessCerts(ctx context.Context, gracePeriod time.Duration) (int64, error)

	// /////////////////////////////////////////////////////////////////////////////
	// Certificate Authorities
	// NewCertificateAuthority creates a new certificate authority.
	NewCertificateAuthority(ctx context.Context, ca *CertificateAuthority) (*CertificateAuthority, error)
	// GetCertificateAuthorityByID gets a certificate authority by its ID.
	GetCertificateAuthorityByID(ctx context.Context, id uint, includeSecrets bool) (*CertificateAuthority, error)
	// GetAllCertificateAuthorities returns all certificate authorities.
	GetAllCertificateAuthorities(ctx context.Context, includeSecrets bool) ([]*CertificateAuthority, error)
	// GetGroupedCertificateAuthorities returns all certificate authorities grouped by type
	GetGroupedCertificateAuthorities(ctx context.Context, includeSecrets bool) (*GroupedCertificateAuthorities, error)
	// ListCertificateAuthorities returns a summary of all certificate authorities.
	ListCertificateAuthorities(ctx context.Context) ([]*CertificateAuthoritySummary, error)
	// DeleteCertificateAuthority deletes the certificate authority of the provided ID, returns not found if it does not exist
	DeleteCertificateAuthority(ctx context.Context, certificateAuthorityID uint) (*CertificateAuthoritySummary, error)
	// UpdateCertificateAuthorityByID updates the certificate authority of the provided ID, returns not found if it does not exist
	UpdateCertificateAuthorityByID(ctx context.Context, id uint, certificateAuthority *CertificateAuthority) error
	// BatchApplyCertificateAuthorities applies a batch of certificate authority changes (add,
	// update, delete) in one transaction. Adds and updates are upserted first, using INSERT...ON
	// DUPLICATE KEY UPDATE. Then the deletes run by name and type, along with the certificate
	// templates that use them when DeleteCertificateTemplates is set. It returns the IDs of the
	// fleets whose certificate templates were deleted.
	BatchApplyCertificateAuthorities(ctx context.Context, ops CertificateAuthoritiesBatchOperations) (templateFleetIDs []uint, err error)
	// UpsertCertificateStatus allows a host to update the installation status of a certificate given its template.
	UpsertCertificateStatus(ctx context.Context, update *CertificateStatusUpdate) error

	// BatchUpsertCertificateTemplates upserts a batch of certificates.
	// Returns a map of team IDs that had certificates inserted or updated.
	BatchUpsertCertificateTemplates(ctx context.Context, certificates []*CertificateTemplate) ([]uint, error)
	// BatchDeleteCertificateTemplates deletes a batch of certificates.
	// Returns true if any rows were deleted.
	BatchDeleteCertificateTemplates(ctx context.Context, certificateTemplateIDs []uint) (bool, error)
	// CreateCertificateTemplate creates a new certificate template.
	CreateCertificateTemplate(ctx context.Context, certificateTemplate *CertificateTemplate) (*CertificateTemplateResponse, error)
	// SetCertificateTemplateVariables replaces the variable associations for a certificate template.
	SetCertificateTemplateVariables(ctx context.Context, certTemplateID uint, fleetVars []FleetVarName) error
	// DeleteCertificateTemplate deletes a certificate template by its ID.
	DeleteCertificateTemplate(ctx context.Context, id uint) error
	// GetCertificateTemplateById gets a certificate template by its ID (without host-specific data).
	GetCertificateTemplateById(ctx context.Context, id uint) (*CertificateTemplateResponse, error)
	// GetCertificateTemplateByIdForHost gets a certificate template by ID with host-specific status and challenge.
	GetCertificateTemplateByIdForHost(ctx context.Context, id uint, hostUUID string) (*CertificateTemplateResponseForHost, error)
	// GetCertificateTemplatesByTeamID gets all certificate templates for a team.
	GetCertificateTemplatesByTeamID(ctx context.Context, teamID uint, opts ListOptions) ([]*CertificateTemplateResponseSummary, *PaginationMetadata, error)
	// GetCertificateTemplatesByIdsAndTeam gets certificate templates by team ID and a list of certificate template IDs.
	GetCertificateTemplatesByIdsAndTeam(ctx context.Context, ids []uint, teamID uint) ([]*CertificateTemplateResponse, error)
	// GetCertificateTemplateByTeamIDAndName gets a certificate template by team ID and name.
	GetCertificateTemplateByTeamIDAndName(ctx context.Context, teamID uint, name string) (*CertificateTemplateResponse, error)
	// ListCertificateTemplatesForHosts returns ALL certificate templates for the given host UUIDs.
	ListCertificateTemplatesForHosts(ctx context.Context, hostUUIDs []string) ([]CertificateTemplateForHost, error)
	// GetCertificateTemplateForHost returns a certificate template for the given host UUID and certificate template ID.
	GetCertificateTemplateForHost(ctx context.Context, hostUUID string, certificateTemplateID uint) (*CertificateTemplateForHost, error)
	// GetHostCertificateTemplateRecord returns the host_certificate_templates record directly without
	// requiring the parent certificate_template to exist. Used for status updates on orphaned records.
	GetHostCertificateTemplateRecord(ctx context.Context, hostUUID string, certificateTemplateID uint) (*HostCertificateTemplate, error)
	// RetryHostCertificateTemplate resets a failed certificate to pending for automatic retry, increments
	// retry_count, preserves the error detail, and clears challenge/cert fields.
	RetryHostCertificateTemplate(ctx context.Context, hostUUID string, certificateTemplateID uint, detail string) error
	// GetCertificateTemplateStatusesByNameForHosts returns cert template statuses
	// keyed by host UUID and template name for all given hosts in a single query.
	// Only install records are considered; pending-remove rows are excluded.
	GetCertificateTemplateStatusesByNameForHosts(ctx context.Context, hostUUIDs []string) (map[string]map[string]CertificateTemplateStatus, error)
	// BulkInsertHostCertificateTemplates inserts multiple host_certificate_templates records.
	BulkInsertHostCertificateTemplates(ctx context.Context, hostCertTemplates []HostCertificateTemplate) error
	// DeleteHostCertificateTemplates deletes specific host_certificate_templates records
	// identified by (host_uuid, certificate_template_id) pairs.
	DeleteHostCertificateTemplates(ctx context.Context, hostCertTemplates []HostCertificateTemplate) error
	// DeleteHostCertificateTemplate deletes a single host_certificate_template record
	// identified by host_uuid and certificate_template_id.
	DeleteHostCertificateTemplate(ctx context.Context, hostUUID string, certificateTemplateID uint) error
	// DeleteAllHostCertificateTemplates deletes all host_certificate_templates records for a host.
	// Used during re-enrollment to clear stale cert records (including those from previous teams)
	// before creating fresh pending records for the host's current team.
	DeleteAllHostCertificateTemplates(ctx context.Context, hostUUID string) error
	// ResendHostCertificateTemplate queues a certificate template to be resent to a device
	ResendHostCertificateTemplate(ctx context.Context, hostID uint, templateID uint) error

	// ListAndroidHostUUIDsWithPendingCertificateTemplates returns hosts that have
	// certificate templates in 'pending' status ready for delivery, limited to hosts
	// whose device has applied its host-specific policy. Results are ordered by host UUID
	// and start after afterHostUUID (empty for the first page).
	ListAndroidHostUUIDsWithPendingCertificateTemplates(ctx context.Context, afterHostUUID string, limit int) ([]string, error)

	// GetAndTransitionCertificateTemplatesToDelivering retrieves all certificate templates
	// with operation_type='install' for a host, transitions any pending ones to 'delivering' status.
	// If there are no pending certificate templates, then nothing is returned.
	GetAndTransitionCertificateTemplatesToDelivering(ctx context.Context, hostUUID string) (*HostCertificateTemplatesForDelivery, error)

	// TransitionCertificateTemplatesToDelivered transitions the specified templates from 'delivering' to 'delivered'.
	TransitionCertificateTemplatesToDelivered(ctx context.Context, hostUUID string, templateIDs []uint) error

	// RevertHostCertificateTemplatesToPending reverts specific host certificate templates from 'delivering' back to 'pending'.
	RevertHostCertificateTemplatesToPending(ctx context.Context, hostUUID string, certificateTemplateIDs []uint) error

	// SetHostCertificateTemplatesToPendingRemove prepares certificate templates for removal.
	// For a given certificate template ID, it deletes any rows with status=pending and
	// updates all other rows to status=pending, operation_type=remove.
	SetHostCertificateTemplatesToPendingRemove(ctx context.Context, certificateTemplateID uint) error

	// SetHostCertificateTemplatesToPendingRemoveForHost prepares all certificate templates
	// for a specific host for removal.
	SetHostCertificateTemplatesToPendingRemoveForHost(ctx context.Context, hostUUID string) error

	// GetAndroidCertificateTemplatesForRenewal returns certificate templates that are approaching
	// expiration and need to be renewed. Uses the same threshold logic as Apple/Windows:
	// - If validity period > 30 days: renew within 30 days of expiration
	// - If validity period <= 30 days: renew within half the validity period of expiration
	// Only returns certificates with status 'delivered' or 'verified' and operation_type 'install'.
	GetAndroidCertificateTemplatesForRenewal(ctx context.Context, now time.Time, limit int) ([]HostCertificateTemplateForRenewal, error)

	// SetAndroidCertificateTemplatesForRenewal marks the specified certificate templates for renewal
	// by setting status to 'pending', clearing validity fields, and generating a new UUID.
	// The new UUID signals to the Android agent that the certificate needs renewal.
	SetAndroidCertificateTemplatesForRenewal(ctx context.Context, templates []HostCertificateTemplateForRenewal) error

	// GetOrCreateFleetChallengeForCertificateTemplate ensures a fleet challenge exists for the given
	// host and certificate template. If a challenge already exists, it returns it. If not, it creates
	// a new one atomically. Only works for templates in 'delivered' status and with operation_type 'install'.
	GetOrCreateFleetChallengeForCertificateTemplate(ctx context.Context, hostUUID string, certificateTemplateID uint) (string, error)

	// GetCurrentTime gets the current time from the database
	GetCurrentTime(ctx context.Context) (time.Time, error)

	// GetWindowsMDMCommandsForResending retrieves Windows MDM commands that failed to be delivered
	// and need to be resent based on their command IDs, from the given enrollment's queue.
	//
	// Returns a slice of MDMWindowsCommand pointers containing the commands to be resent.
	GetWindowsMDMCommandsForResending(ctx context.Context, enrollmentID uint, failedCommandIds []string) ([]*MDMWindowsCommand, error)

	// ResendWindowsMDMCommand marks the specified Windows MDM command for resend on the given enrollment
	// by inserting a new command entry, command queue, but also updates the host profile reference.
	ResendWindowsMDMCommand(ctx context.Context, enrolledDevice *MDMWindowsEnrolledDevice, newCmd *MDMWindowsCommand, oldCmd *MDMWindowsCommand) error

	// GetHostVPPInstallByCommandUUID retrieves the Apple VPP app install record
	// for the given command UUID.
	GetHostVPPInstallByCommandUUID(ctx context.Context, commandUUID string) (*HostVPPSoftwareInstallLite, error)

	// RetryVPPInstall retries a single VPP install that failed for the host.
	// It makes sure to queue a new nano command and update the command_uuid in the host_vpp_software_installs table, as well as the execution ID for the activity.
	RetryVPPInstall(ctx context.Context, vppInstall *HostVPPSoftwareInstallLite) error

	// MDMWindowsUpdateEnrolledDeviceCredentials updates the credentials hash for the enrolled Windows device.
	MDMWindowsUpdateEnrolledDeviceCredentials(ctx context.Context, deviceId string, credentialsHash []byte) error
	// MDMWindowsAcknowledgeEnrolledDeviceCredentials marks the enrolled Windows device credentials as acknowledged.
	MDMWindowsAcknowledgeEnrolledDeviceCredentials(ctx context.Context, deviceId string) error

	// IsAppleEnrollmentRenewalCommand checks if the given command UUID corresponds to an Apple enrollment renewal command (SCEP/ACME) for the host with the given UUID.
	IsAppleEnrollmentRenewalCommand(ctx context.Context, commandUUID, hostUUID string) (bool, error)

	// MDMAppleResetOnReenrollment performs necessary datastore operations to reset the state of a host that is re-enrolling in MDM,
	// resetting label membership, other host data, and optionally host activities (activities and mdm command queue).
	// Host activities will not be cleared if preserveHostActivities is true
	MDMAppleResetOnReenrollment(ctx context.Context, hostUUID string, preserveHostActivities bool) error

	// VerifyAppleConfigProfileScopesDoNotConflict checks scopes against existing profiles across the entire DB
	// to ensure there are no conflicts where an existing profile with the same identifier
	// has a different scope than the incoming profile. If we don't do this we must implement some sort of "move" semantics
	// to allow for scope changes when a host switches teams or when a profile is updated.
	VerifyAppleConfigProfileScopesDoNotConflict(ctx context.Context, cps []*MDMAppleConfigProfile) error

	///////////////////////////////////////////////////////////////////////////////
	// Apple Platform SSO (PSSO)

	// SetOrUpdatePSSODevice persists a Mac's PSSO registration: the device row
	// plus the given key rows in a single transaction. Keys are upserted by
	// kid; existing keys for the host are left in place so they keep working
	// after a re-registration.
	SetOrUpdatePSSODevice(ctx context.Context, hostUUID string, keys []PSSOKey) error

	// GetPSSODevice returns the PSSO registration record for the given host
	// UUID, or a notFound error if the host isn't registered.
	GetPSSODevice(ctx context.Context, hostUUID string) (*PSSODevice, error)

	// GetPSSOKey looks up a registered device key by its kid.
	GetPSSOKey(ctx context.Context, kid string) (*PSSOKey, error)

	// ListPSSOKeys returns all keys registered for the given host UUID.
	ListPSSOKeys(ctx context.Context, hostUUID string) ([]*PSSOKey, error)

	// DeletePSSODevice removes a host's PSSO registration and, via cascade,
	// all of its registered keys. Deleting an unregistered host is a no-op.
	DeletePSSODevice(ctx context.Context, hostUUID string) error

	// HasAppleUpdateConfigProfileConfigured checks if a declaration profile for the team already exists in the update_settings table.
	HasAppleUpdateConfigProfileConfigured(ctx context.Context, teamID uint) (bool, error)

	// HasWindowsUpdateConfigProfileConfigured checks if a profile for the team already exists in the update_settings table.
	HasWindowsUpdateConfigProfileConfigured(ctx context.Context, teamID uint) (bool, error)

	// GetCustomDiskEncryptionProfiles returns the disk encryption flags of the user profiles of a fleet, or Unassigned
	// (fleetID 0), with the SyncML of its Windows profiles that target the BitLocker CSP.
	GetCustomDiskEncryptionProfiles(ctx context.Context, fleetID uint) (*CustomDiskEncryptionProfiles, error)

	///////////////////////////////////////////////////////////////////////////////
	// TraceSamplerStore

	// GetTraceSamplerSettings returns the singleton trace_sampler_settings row.
	GetTraceSamplerSettings(ctx context.Context) (*tracing.Settings, error)

	// SetTraceSamplerSettings updates the singleton trace_sampler_settings row. The caller is responsible for validating that
	// ratios are in [0, 1]. The DB CHECK constraints reject out of range writes as a backstop.
	SetTraceSamplerSettings(ctx context.Context, settings *tracing.Settings) error

	// InsertADUEEnrollmentChallenge generates and inserts a new challenge for Apple Device User Enrollment (ADUE) enrollment,
	// associated with the given ABM token ID (if nil = unassigned) and MDM IdP account UUID, and with the specified expiration duration.
	// Returns the generated challenge string.
	InsertADUEEnrollmentChallenge(ctx context.Context, abmTokenID *uint, idpAccountUUID string, expiration time.Duration) (challenge string, err error)
	// GetADUEEnrollmentChallenge retrieves the ADUE enrollment challenge by its challenge value.
	GetADUEEnrollmentChallenge(ctx context.Context, challenge string) (*ADUEEnrollmentChallenge, error)
	// ConsumeADUEEnrollmentChallenge, consumes (used_at=NOW()) the challenge row, so it can't be re-used.
	ConsumeADUEEnrollmentChallenge(ctx context.Context, challenge string) (*ADUEEnrollmentChallenge, error)
	// CleanupExpiredADUEEnrollmentChallenges deletes enrollment challenges expired more than 1 day ago.
	CleanupExpiredADUEEnrollmentChallenges(ctx context.Context) error

	// InsertMDMAppleDEPEnrollmentChallenge generates and inserts a one-time automatic enrollment
	// challenge bound to the MDM IdP account and to the device's hardware serial and UDID, valid
	// for the given duration. Returns the generated challenge string.
	InsertMDMAppleDEPEnrollmentChallenge(ctx context.Context, idpAccountUUID, hardwareSerial, hostUUID string, expiration time.Duration) (challenge string, err error)
	// GetMDMAppleDEPEnrollmentChallenge returns the automatic enrollment challenge, whether or not
	// it's used or expired.
	GetMDMAppleDEPEnrollmentChallenge(ctx context.Context, challenge string) (*MDMAppleDEPEnrollmentChallenge, error)
	// ConsumeMDMAppleDEPEnrollmentChallenge marks the automatic enrollment challenge as used and
	// returns it. It returns a not found error if the challenge doesn't exist, was already used, or
	// is expired.
	ConsumeMDMAppleDEPEnrollmentChallenge(ctx context.Context, challenge string) (*MDMAppleDEPEnrollmentChallenge, error)
	// CleanupExpiredMDMAppleDEPEnrollmentChallenges deletes automatic enrollment challenges expired
	// more than 1 day ago.
	CleanupExpiredMDMAppleDEPEnrollmentChallenges(ctx context.Context) error

	ListAppleDDMAssets(ctx context.Context, teamID *uint) ([]*DDMAsset, error)
	GetAppleDDMAsset(ctx context.Context, assetUUID string) (*DDMAsset, error)
	GetAppleDDMAssetForDelivery(ctx context.Context, identifier string, hostUUID string) (*DownloadableDDMAsset, error)
	GetAppleDDMAssetForDownload(ctx context.Context, assetUUID string) (*DownloadableDDMAsset, error)
	CreateAppleDDMAsset(ctx context.Context, name, identifier string, data []byte, teamID *uint) (string, error)
	DeleteAppleDDMAsset(ctx context.Context, assetUUID string) error
	GetAppleDDMAssetsReferencedByDeclarations(ctx context.Context, declarationUUIDs []string) ([]*DDMAsset, error)
	// BatchSetAppleDDMAssets sets the complete desired set of Apple DDM assets
	// for a team: it upserts the given assets (matched by identifier) and
	// deletes any existing assets not in the set. It returns a ConflictError if
	// an incoming asset changes the type of an existing asset with the same
	// identifier, or if a to-be-deleted asset is still referenced by a
	// declaration. It returns the names of the assets it created, edited, and
	// deleted so the caller can log the corresponding activities.
	BatchSetAppleDDMAssets(ctx context.Context, teamID *uint, assets []*MDMAppleDDMAssetToSet) (*MDMAppleDDMAssetsBatchChanges, error)

	// InsertAppleSoftwareUpdateDeviceID inserts a new Apple software update device ID for the given host UUID for per-host os update tracking.
	InsertAppleSoftwareUpdateDeviceID(ctx context.Context, hostUUID string, updateDeviceID string) error
	// GetLastAppleOSUpdatesUpdate retrieves the timestamp of the last Apple OS updates update in the datastore.
	GetLastAppleOSUpdatesUpdate(ctx context.Context) (*time.Time, error)
	// UpsertAppleOSUpdates inserts or updates the given Apple OS update assets in the datastore. updates map is grouped by platform
	UpsertAppleOSUpdates(ctx context.Context, updates map[string][]OSUpdateAsset) error
	// DeleteStaleAppleOSUpdates deletes the cached Apple OS update assets that are no longer
	// reported by Apple. The updates map is grouped by platform and holds the assets Apple
	// currently reports. No values for the platform or less than 1 entry for a platform does a no-op to avoid deleting on an incomplete view.
	DeleteStaleAppleOSUpdates(ctx context.Context, updates map[string][]OSUpdateAsset) (int64, error)
	// ListAppleOSUpdateAssets retrieves all Apple OS update assets from the datastore, grouped by platform.
	ListAppleOSUpdateAssets(ctx context.Context) (map[string][]AppleSoftwareUpdateAsset, error)
	// ListAppleOSUpdateHostsForReconcile retrieves a batch of Apple software update hosts for OS update reconciliation
	ListAppleOSUpdateHostsForReconcile(ctx context.Context, cursor string, batchSize int, teamsWithLatest map[string]map[uint]int) ([]*AppleSoftwareUpdateHost, error)
	// SetAppleOSUpdateTargetsAndResend sets the targets for Apple OS updates and triggers a resend for needed hosts.
	SetAppleOSUpdateTargetsAndResend(ctx context.Context, targets []*ComputedAppleSoftwareUpdateHost) error
	// GetAppleOSUpdateHostByUUID retrieves stored Apple software update configuration for a given host by its UUID.
	GetAppleOSUpdateHostByUUID(ctx context.Context, hostUUID string) (*AppleSoftwareUpdateHost, error)
	// SetABMTokenDefault marks tokenID as the default ABM token and clears the
	// flag on every other token. Returns a not-found error if tokenID doesn't exist.
	SetABMTokenDefault(ctx context.Context, tokenID uint) error
	// ClearABMTokenDefault clears the default flag. No-op when exactly one token
	// exists, because a sole token is always default.
	ClearABMTokenDefault(ctx context.Context) error
	// SetABMTokenServerUUID stores Apple's server_uuid for the token.
	SetABMTokenServerUUID(ctx context.Context, tokenID uint, serverUUID string) error
	// ApplyHostMDMProfileOptInChanges runs Add then Purge in one transaction.
	ApplyHostMDMProfileOptInChanges(ctx context.Context, changes *MDMProfileOptInChanges) error

	// BulkGetHostMDMProfileOptIns returns opt-ins for the given hosts, keyed
	// host UUID -> profile UUID set.
	BulkGetHostMDMProfileOptIns(ctx context.Context, hostUUIDs []string) (map[string]map[string]struct{}, error)
	// HasHostMDMProfileOptIn checks if a given host has opted in to a specific MDM profile.
	HasHostMDMProfileOptIn(ctx context.Context, hostUUID string, profileUUID string) (bool, error)
	// QueueHostMDMAppleProfileInstall upserts the host's profile row as a pending install (NULL status) for the
	// reconciler to deliver.
	QueueHostMDMAppleProfileInstall(ctx context.Context, hostUUID string, profile *AppleProfileForReconcile) error
	// QueueHostMDMAppleProfileRemoval marks the host's profile row as a pending removal (NULL status), or deletes it
	// if the install was never sent. It is a no-op if the host has no row for the profile.
	QueueHostMDMAppleProfileRemoval(ctx context.Context, hostUUID, profileUUID string) error
	// NewAppleSCEPChallenge creates a single-use SCEP challenge bound to info that expires after ttl, and returns it.
	NewAppleSCEPChallenge(ctx context.Context, info AppleSCEPChallengeInfo, ttl time.Duration) (string, error)
	// ConsumeAppleSCEPChallenge marks the given SCEP challenge as consumed and returns its associated info if found.
	ConsumeAppleSCEPChallenge(ctx context.Context, challenge string) (*AppleSCEPChallengeInfo, error)
	// FindOrCreateWindowsConditionalAccessSCEPChallenge returns the unconsumed, unexpired single-use challenge for
	// Fleet's conditional access SCEP server bound to the Windows MDM enrollment's host, creating one valid for
	// ConditionalAccessSCEPChallengeTTL if there's none. Apple hosts get theirs through ExpandHostSecrets.
	FindOrCreateWindowsConditionalAccessSCEPChallenge(ctx context.Context, enrollmentID uint) (string, error)
	// ConsumeConditionalAccessSCEPChallenge marks the host's conditional access SCEP challenge as consumed. It returns a
	// not found error, and leaves the challenge untouched, if it doesn't exist, is expired or consumed, or belongs to
	// another host.
	ConsumeConditionalAccessSCEPChallenge(ctx context.Context, challenge, hostUUID string) error
	// SetAppleSCEPChallengeIssuedCert records the issued certificate serial number for the given SCEP challenge.
	// It will only have an effect on rows without a cert serial and for challenges that is already consumed.
	SetAppleSCEPChallengeIssuedCert(ctx context.Context, challenge string, certSerial int64) error
	// CleanupAppleSCEPChallenges deletes SCEP challenges consumed more than 7 days ago, and unconsumed ones expired more than 7 days ago.
	CleanupAppleSCEPChallenges(ctx context.Context) error
}

type AndroidDatastore interface {
	android.Datastore
	UpdateTeamIDOnAndroidDevices(ctx context.Context, hostUUIDs []string, teamID *uint) error
	AndroidHostLite(ctx context.Context, enterpriseSpecificID string) (*AndroidHost, error)
	AndroidHostLiteByHostUUID(ctx context.Context, hostUUID string) (*AndroidHost, error)
	// AndroidDeviceExistsByDeviceID reports whether an android_devices row exists for the given AMAPI device_id (the `Y` in
	// `enterprises/X/devices/Y`).
	AndroidDeviceExistsByDeviceID(ctx context.Context, deviceID string) (bool, error)
	AppConfig(ctx context.Context) (*AppConfig, error)
	// BulkSetAndroidHostsUnenrolled marks every Android host unenrolled and queues their
	// Google conditional access names for unmarking.
	BulkSetAndroidHostsUnenrolled(ctx context.Context) error
	// SetAndroidHostUnenrolled marks an enrolled Android host unenrolled and queues its
	// Google conditional access names for unmarking. It reports whether the host was enrolled.
	SetAndroidHostUnenrolled(ctx context.Context, hostID uint) (bool, error)
	// SetAndroidHostEnrolled flips host_mdm back to enrolled for an Android host
	// that is currently marked unenrolled, recovering a host wrongly unenrolled by
	// an out-of-order Pub/Sub DELETED delivery. Returns false (no-op) when the host
	// is already enrolled or has no host_mdm row. It preserves the existing
	// is_personal_enrollment classification.
	SetAndroidHostEnrolled(ctx context.Context, hostID uint) (bool, error)
	// GetAndroidPubSubDedupState returns the last-processed Google Pub/Sub messageId
	// and AMAPI event timestamp recorded for the host, for dropping duplicate and
	// stale AMAPI notification deliveries.
	GetAndroidPubSubDedupState(ctx context.Context, hostID uint) (messageID string, eventTime *time.Time, err error)
	// SetAndroidPubSubDedupState records the last-processed Google Pub/Sub messageId
	// and AMAPI event timestamp for the host after a notification is handled.
	SetAndroidPubSubDedupState(ctx context.Context, hostID uint, messageID string, eventTime *time.Time) error
	DeleteMDMConfigAssetsByName(ctx context.Context, assetNames []MDMAssetName) error
	GetAllMDMConfigAssetsByName(ctx context.Context, assetNames []MDMAssetName,
		queryerContext sqlx.QueryerContext) (map[MDMAssetName]MDMConfigAsset, error)
	InsertOrReplaceMDMConfigAsset(ctx context.Context, asset MDMConfigAsset) error
	NewAndroidHost(ctx context.Context, host *AndroidHost, companyOwned bool) (*AndroidHost, error)
	SetAndroidEnabledAndConfigured(ctx context.Context, configured bool) error
	UpdateAndroidHost(ctx context.Context, host *AndroidHost, fromEnroll, companyOwned bool) error
	// SetOrUpdateHostMDMAndroidDeviceVitals persists the Android vitals
	// extracted from an AMAPI status report into
	// host_mdm_android_device_vitals.
	SetOrUpdateHostMDMAndroidDeviceVitals(ctx context.Context, hostUUID string, vitals MDMAndroidDeviceVitals) error
	// AndroidResetOnReenrollment clears the stale state of a re-enrolling Android host:
	// dynamic label membership, pending MDM commands and pending software installs.
	// Manual, host-vitals and builtin label membership is preserved, as are the host's
	// vitals (the enrollment overwrites those itself), and past host activities are
	// preserved when preserveHostActivities is true.
	// Pending installs are marked failed, so the caller must emit the returned
	// activities (users and activities are index-aligned).
	AndroidResetOnReenrollment(ctx context.Context, hostID uint, hostUUID string, preserveHostActivities bool) ([]*User, []ActivityDetails, error)
	UserOrDeletedUserByID(ctx context.Context, id uint) (*User, error)
	VerifyEnrollSecret(ctx context.Context, secret string) (*EnrollSecret, error)
	GetMDMIdPAccountByUUID(ctx context.Context, uuid string) (*MDMIdPAccount, error)
	AssociateHostMDMIdPAccount(ctx context.Context, hostUUID, idpAcctUUID string) (previousAcctUUID string, err error)
	TeamIDsWithSetupExperienceIdPEnabled(ctx context.Context) ([]uint, error)
	// TeamLite retrieves a Team by ID, including only id, created_at, name, filename, description, config fields.
	TeamLite(ctx context.Context, tid uint) (*TeamLite, error)
	// BulkUpsertMDMAndroidHostProfiles bulk-adds/updates records to track the
	// status of a profile in a host.
	BulkUpsertMDMAndroidHostProfiles(ctx context.Context, payload []*MDMAndroidProfilePayload) error
	// GetMDMAndroidProfilesWriteTime returns the primary's current time, comparable to the
	// update times of host MDM Android profile rows.
	GetMDMAndroidProfilesWriteTime(ctx context.Context) (time.Time, error)
	// BulkUpsertMDMAndroidHostProfilesUnlessResetSince is like BulkUpsertMDMAndroidHostProfiles but
	// leaves existing rows alone that were reset for redelivery (status NULL) at or after since.
	BulkUpsertMDMAndroidHostProfilesUnlessResetSince(ctx context.Context, payload []*MDMAndroidProfilePayload, since time.Time) error
	// ResetMDMAndroidHostProfilesForRedelivery marks every profile install of the host as needing
	// to be sent again, creating rows for applicable profiles the host has none for, and deletes
	// its pending profile removals.
	ResetMDMAndroidHostProfilesForRedelivery(ctx context.Context, hostUUID string) error
	// BulkDeleteMDMAndroidHostProfiles bulk removes records from the host's profile, that is pending or failed remove and less than or equals to the policy version.
	BulkDeleteMDMAndroidHostProfiles(ctx context.Context, hostUUID string, policyVersionID int64) error
	// ListHostMDMAndroidProfilesPendingOrFailedInstallWithVersion returns a list of all android profiles that are pending or failed install, and where version is less than or equals to the policyVersion.
	ListHostMDMAndroidProfilesPendingOrFailedInstallWithVersion(ctx context.Context, hostUUID string, policyVersion int64) ([]*MDMAndroidProfilePayload, error)
	GetAndroidPolicyRequestByUUID(ctx context.Context, requestUUID string) (*android.MDMAndroidPolicyRequest, error)

	// NewMDMAndroidCommand inserts a row into mdm_android_commands at the moment Fleet issues an AMAPI command (Lock, Wipe,
	// Clear passcode) via EnterprisesDevicesService.IssueCommand. The caller must populate cmd.CommandUUID before invoking.
	NewMDMAndroidCommand(ctx context.Context, cmd *android.MDMAndroidCommand) error

	// GetMDMAndroidCommandByUUID looks up a row by its Fleet-generated command_uuid. This is the identifier
	// host_mdm_actions.{lock_ref, wipe_ref} points to for Android hosts.
	GetMDMAndroidCommandByUUID(ctx context.Context, commandUUID string) (*android.MDMAndroidCommand, error)

	// GetMDMAndroidCommandByOperationName looks up a row by its AMAPI operation name
	// (enterprises/X/devices/Y/operations/Z). Used by the Pub/Sub COMMAND handler to correlate an incoming notification
	// back to the originating Fleet command.
	GetMDMAndroidCommandByOperationName(ctx context.Context, operationName string) (*android.MDMAndroidCommand, error)

	// UpdateMDMAndroidCommandStatus updates the status (and optional error_code/error_message/raw_result) of
	// a previously-issued command. Called by the Pub/Sub COMMAND handler on ack/error.
	UpdateMDMAndroidCommandStatus(ctx context.Context, commandUUID, status string, errorCode, errorMessage, rawResult *string) error

	// ListPendingMDMAndroidCommands returns commands still in the pending status whose operation_name
	// starts with operationNamePrefix and that were created before createdBefore, oldest first, capped
	// at limit rows. Used by the command reconciler cron to find commands whose Pub/Sub COMMAND
	// notification never arrived.
	ListPendingMDMAndroidCommands(ctx context.Context, operationNamePrefix string, createdBefore time.Time, limit int) ([]*android.MDMAndroidCommand, error)

	// FailPendingMDMAndroidCommandsOutsidePrefix marks as error up to limit pending commands whose
	// operation_name does not start with operationNamePrefix and that were created before
	// createdBefore, oldest first, and returns how many it updated. Used by the command reconciler
	// cron to retire commands issued under an enterprise Fleet is no longer connected to.
	FailPendingMDMAndroidCommandsOutsidePrefix(ctx context.Context, operationNamePrefix string, createdBefore time.Time, errorMessage string, limit int) (int64, error)

	// LockHostViaAndroidMDM inserts the lock's RESET_PASSWORD row into mdm_android_commands and writes lock_ref and
	// unlock_pin on host_mdm_actions in a single transaction, mirroring WipeHostViaWindowsMDM. The caller must populate
	// cmd.CommandUUID and cmd.OperationName (returned by EnterprisesDevicesIssueCommand) before invoking.
	LockHostViaAndroidMDM(ctx context.Context, host *Host, cmd *android.MDMAndroidCommand, unlockPIN string) error

	// WipeHostViaAndroidMDM inserts the WIPE row into mdm_android_commands and writes the wipe_ref on host_mdm_actions in a
	// single transaction. Used by COBO Wipe (which surfaces as PendingAction=wipe -> DeviceStatus=wiped) and by BYO Unenroll
	// (which sends an AMAPI WIPE work-profile-only; the wipe_ref is what HostLockWipeStatus.IsPendingWipe reads). For BYO Android
	// the resulting transient wipe status is reported as a pending unenroll (see suppressAndroidBYODWipeStatus). The caller
	// must populate cmd.CommandUUID and cmd.OperationName before invoking.
	WipeHostViaAndroidMDM(ctx context.Context, host *Host, cmd *android.MDMAndroidCommand) error

	// ClearPasscodeHostViaAndroidMDM inserts the RESET_PASSWORD row into mdm_android_commands and writes the
	// clear_passcode_ref on host_mdm_actions in a single transaction. The ref is what
	// HostLockWipeStatus.IsPendingClearPasscode reads to flip device_status to "clearing passcode" while the AMAPI
	// command is in flight. The caller must populate cmd.CommandUUID and cmd.OperationName before invoking.
	ClearPasscodeHostViaAndroidMDM(ctx context.Context, host *Host, cmd *android.MDMAndroidCommand) error

	// InsertMDMAndroidCommand inserts a row into mdm_android_commands without updating host_mdm_actions.
	// Used for custom commands that have no corresponding UI state (lock/wipe/passcode refs).
	InsertMDMAndroidCommand(ctx context.Context, cmd *android.MDMAndroidCommand) error

	// GetMDMAndroidCommandResults returns the results for an Android command identified by commandUUID.
	// If hostUUID is non-empty, results are filtered to that host.
	GetMDMAndroidCommandResults(ctx context.Context, commandUUID string, hostUUID string) ([]*MDMCommandResult, error)

	// ClearHostMDMActions deletes the host_mdm_actions row for the given host. Called on re-enrollment so stale
	// lock/wipe/clear-passcode state from a previous enrollment cycle does not bleed into the new one.
	ClearHostMDMActions(ctx context.Context, hostID uint) error

	// UpdateHostSoftware updates the software list of a host.
	// The update consists of deleting existing entries that are not in the given `software`
	// slice, updating existing entries and inserting new entries.
	// Returns a struct with the current installed software on the host (pre-mutations) plus all
	// mutations performed: what was inserted and what was removed.
	UpdateHostSoftware(ctx context.Context, hostID uint, software []Software, opts ...UpdateHostSoftwareOption) (*UpdateHostSoftwareDBResult, error)

	// GetLatestAppleMDMCommandOfType retrieves the latest command of the given type for the host with the given UUID.
	// If no such command exists, not found error is returned
	//
	// Returns a subset of fields in the MDMCommand struct.
	GetLatestAppleMDMCommandOfType(ctx context.Context, hostUUID string, commandType string) (*MDMCommand, error)

	// SetLockCommandForLostModeCheckin sets the lock reference for a lost mode check-in.
	// This is used when an iphone or ipados checks in after being deleted, with lost mode enabled.
	SetLockCommandForLostModeCheckin(ctx context.Context, hostID uint, commandUUID string) error

	// ListHostMDMAndroidVPPAppsPendingInstallWithVersion lists the Android
	// VPP apps pending install for a host that were requested in a policy
	// version <= the provided policy version.
	ListHostMDMAndroidVPPAppsPendingInstallWithVersion(ctx context.Context, hostUUID string, policyVersion int64) ([]*HostAndroidVPPSoftwareInstall, error)

	// ListHostMDMAndroidVPPAppsLatestFailedInstall lists the Android VPP apps
	// whose most recent install on the host failed.
	ListHostMDMAndroidVPPAppsLatestFailedInstall(ctx context.Context, hostID uint) ([]*HostAndroidVPPSoftwareInstall, error)

	// BulkSetVPPInstallsAsVerified marks all VPP apps identified by the command UUIDs
	// as verified, clearing any earlier failure. This is for Android hosts, where the
	// verification uuid is not important, so the implementation generates a random one.
	BulkSetVPPInstallsAsVerified(ctx context.Context, hostID uint, commandUUIDs []string) error

	// BulkSetVPPInstallsAsFailed marks all VPP apps identified by the command UUIDs
	// as failed. This is for Android hosts, where the verification uuid is not important,
	// so the implementation generates a random one.
	BulkSetVPPInstallsAsFailed(ctx context.Context, hostID uint, commandUUIDs []string) error

	// GetPastActivityDataForAndroidVPPAppInstall is like GetPastActivityDataForVPPAppInstall
	// but available to the android datastore and without the Apple-based args.
	GetPastActivityDataForAndroidVPPAppInstall(ctx context.Context, cmdUUID string, status SoftwareInstallerStatus) (*User, *ActivityInstalledAppStoreApp, error)

	MarkAllPendingAndroidVPPInstallsAsFailed(ctx context.Context) error
	MarkAllPendingVPPInstallsAsFailedForAndroidHost(ctx context.Context, hostID uint) (users []*User, activities []ActivityDetails, err error)
}

// MDMAppleStore wraps nanomdm's storage and adds methods to deal with
// Fleet-specific use cases.
type MDMAppleStore interface {
	storage.AllStorage
	MDMAssetRetriever
	GetPendingLockCommand(ctx context.Context, hostUUID string) (*mdm.Command, string, error)
	EnqueueDeviceLockCommand(ctx context.Context, host *Host, cmd *mdm.Command, pin string) error
	EnqueueDeviceUnlockCommand(ctx context.Context, host *Host, cmd *mdm.Command) error
	EnqueueDeviceWipeCommand(ctx context.Context, host *Host, cmd *mdm.Command) error
}

type MDMAssetRetriever interface {
	GetAllMDMConfigAssetsByName(ctx context.Context, assetNames []MDMAssetName,
		queryerContext sqlx.QueryerContext) (map[MDMAssetName]MDMConfigAsset, error)
	GetABMTokenByOrgName(ctx context.Context, orgName string) (*ABMToken, error)
}

// Cloner represents any type that can clone itself. Used for the cached_mysql
// caching layer.
type Cloner interface {
	Clone() (Cloner, error)
}

const (
	// Default batch size for loading IDs of or inserting new munki issues.
	DefaultMunkiIssuesBatchSize = 100
)

// ProfileVerificationStore is the minimal interface required to get and update the verification
// status of a host's MDM profiles. The Fleet Datastore satisfies this interface.
type ProfileVerificationStore interface {
	// GetHostMDMProfilesExpectedForVerification returns the expected MDM profiles for a given host. The map is
	// keyed by the profile identifier.
	GetHostMDMProfilesExpectedForVerification(ctx context.Context, host *Host) (map[string]*ExpectedMDMProfile, error)
	// GetHostMDMProfilesRetryCounts returns the retry counts for the specified host.
	GetHostMDMProfilesRetryCounts(ctx context.Context, host *Host) ([]HostMDMProfileRetryCount, error)
	// GetHostMDMProfileRetryCountByCommandUUID returns the retry count for the specified
	// host UUID and command UUID.
	GetHostMDMProfileRetryCountByCommandUUID(ctx context.Context, host *Host, commandUUID string) (HostMDMProfileRetryCount, error)
	// UpdateHostMDMProfilesVerification updates status of macOS profiles installed on a given
	// host. The toVerify, toFail, and toRetry slices contain the identifiers of the profiles that
	// should be verified, failed, and retried, respectively. For each profile in the toRetry slice,
	// the retries count is incremented by 1 and the status is set to null so that an install
	// profile command is enqueued the next time the profile manager cron runs.
	UpdateHostMDMProfilesVerification(ctx context.Context, host *Host, toVerify, toFail, toRetry []string) error
	// UpdateOrDeleteHostMDMAppleProfile updates information about a single
	// profile status. It deletes the row if the profile operation is "remove"
	// and the status is "verifying" (i.e. successfully removed).
	UpdateOrDeleteHostMDMAppleProfile(ctx context.Context, profile *HostMDMAppleProfile) error
	// ExpandEmbeddedSecrets expands the fleet secrets in a
	// document using the secrets stored in the datastore.
	ExpandEmbeddedSecrets(ctx context.Context, document string) (string, error)
	// GetHostMDMWindowsProfiles returns the current MDM profile status for the given
	// Windows host
	GetHostMDMWindowsProfiles(ctx context.Context, hostUUID string) ([]HostMDMWindowsProfile, error)

	HostLiteByIdentifier(ctx context.Context, identifier string) (*HostLite, error)
	// IsAppleEnrollmentRenewalCommand checks if the given command UUID corresponds to an Apple enrollment renewal command (SCEP/ACME) for the host with the given UUID.
	IsAppleEnrollmentRenewalCommand(ctx context.Context, commandUUID, hostUUID string) (bool, error)
}

var _ ProfileVerificationStore = Datastore(nil)

type PolicyFailure struct {
	PolicyID uint
	Host     PolicySetHost
}

type MySQLProcess struct {
	Id      int     `json:"id" db:"Id"`
	User    string  `json:"user" db:"User"`
	Host    string  `json:"host" db:"Host"`
	DB      *string `json:"db" db:"db"`
	Command string  `json:"command" db:"Command"`
	Time    int     `json:"time" db:"Time"`
	State   *string `json:"state" db:"State"`
	Info    *string `json:"info" db:"Info"`
}

// HostOsqueryIntervals holds an osquery host's osquery interval configurations.
type HostOsqueryIntervals struct {
	DistributedInterval uint `json:"distributed_interval" db:"distributed_interval"`
	ConfigTLSRefresh    uint `json:"config_tls_refresh" db:"config_tls_refresh"`
	LoggerTLSPeriod     uint `json:"logger_tls_period" db:"logger_tls_period"`
}

type MigrationStatus struct {
	// StatusCode holds the code for the migration status.
	//
	// If StatusCode is NoMigrationsCompleted or AllMigrationsCompleted
	// then all other fields are empty.
	//
	// If StatusCode is SomeMigrationsCompleted, then missing migrations
	// are available in MissingTable.
	//
	// If StatusCode is UnknownMigrations, then unknown migrations
	// are available in UnknownTable.
	StatusCode MigrationStatusCode `json:"status_code"`
	// MissingTable holds the missing table migrations.
	MissingTable []int64 `json:"missing_table"`
	// UnknownTable holds unknown applied table migrations.
	UnknownTable []int64 `json:"unknown_table"`
}

type MigrationStatusCode int

const (
	// NoMigrationsCompleted indicates the database has no migrations installed.
	NoMigrationsCompleted MigrationStatusCode = iota
	// SomeMigrationsCompleted indicates some (not all) migrations are missing.
	SomeMigrationsCompleted
	// AllMigrationsCompleted means all migrations have been installed successfully.
	AllMigrationsCompleted
	// UnknownMigrations means some unidentified migrations were detected on the database.
	UnknownMigrations
)

// TODO: we have a similar but different interface in the service package,
// service.NotFoundErr - at the very least, the IsNotFound method should be the
// same in both (the other is currently NotFound), and ideally we'd just have
// one of those interfaces.

// NotFoundError is an alias for platform_errors.NotFoundError.
type NotFoundError = platform_errors.NotFoundError

// IsNotFound is an alias for platform_errors.IsNotFound.
var IsNotFound = platform_errors.IsNotFound

// AlreadyExistsError is an alias for platform_http.AlreadyExistsError.
type AlreadyExistsError = platform_http.AlreadyExistsError

// ForeignKeyError is an alias for platform_http.ForeignKeyError.
type ForeignKeyError = platform_http.ForeignKeyError

// IsForeignKey is an alias for platform_http.IsForeignKey.
var IsForeignKey = platform_http.IsForeignKey

type OptionalArg func() interface{}

// SecretUsedError is returned when attempting to delete a variable that is in use in scripts or profiles.
type SecretUsedError struct {
	SecretName string
	Entity     EntityUsingSecret
}

// Error implements the error interface.
func (c *SecretUsedError) Error() string {
	if c.Entity.Type == "script" {
		return fmt.Sprintf(
			"%s is used by the %q script in the %q fleet. Please edit or delete the script and try again.",
			c.SecretName, c.Entity.Name, c.Entity.TeamName,
		)
	}
	if c.Entity.Type == "host_name_template" {
		return fmt.Sprintf(
			"%s is used by the host name template in the %q fleet. Please edit or clear the host name template and try again.",
			c.SecretName, c.Entity.TeamName,
		)
	}
	if c.Entity.Type == "software_package" {
		return fmt.Sprintf(
			"%s is used by the %q software in the %q fleet. Please edit or delete the software and try again.",
			c.SecretName, c.Entity.Name, c.Entity.TeamName,
		)
	}
	if c.Entity.Type == "setup_experience_script" {
		return fmt.Sprintf(
			"%s is used by the %q setup experience script in the %q fleet. Please edit or delete the setup experience script and try again.",
			c.SecretName, c.Entity.Name, c.Entity.TeamName,
		)
	}
	return fmt.Sprintf(
		"%s is used by the %q configuration profile in the %q fleet. Please delete the configuration profile and try again.",
		c.SecretName, c.Entity.Name, c.Entity.TeamName,
	)
}

// EntityUsingSecret describes the entity using a secret variable.
type EntityUsingSecret struct {
	// Type is the entity type, "script", "apple_profile", "apple_declaration",
	// "windows_profile", "software_package", "setup_experience_script", or
	// "host_name_template".
	Type string
	// Name is the name of the entity.
	Name string
	// TeamName is the name of the team the entity belongs to.
	TeamName string
}

type AccessesMDMConfigAssets interface {
	// InsertMDMConfigAssets inserts MDM-related config assets, such as SCEP and APNS certs and keys.
	// tx is used to pass an existing transaction; if nil, a new transaction will be created inside the call
	InsertMDMConfigAssets(ctx context.Context, assets []MDMConfigAsset, tx sqlx.ExtContext) error
	// InsertOrReplaceMDMConfigAsset inserts or updates an encrypted asset.
	InsertOrReplaceMDMConfigAsset(ctx context.Context, asset MDMConfigAsset) error
	// GetAllMDMConfigAssetsByName returns the requested config assets.
	//
	// If it doesn't find all the assets requested, it returns a `mysql.ErrPartialResult` error.
	// The queryerContext is optional and can be used to pass a transaction.
	GetAllMDMConfigAssetsByName(ctx context.Context, assetNames []MDMAssetName,
		queryerContext sqlx.QueryerContext) (map[MDMAssetName]MDMConfigAsset, error)
	// GetAllMDMConfigAssetsByNameIncludingDeleted behaves like
	// GetAllMDMConfigAssetsByName but also returns soft-deleted rows, newest
	// first. It returns a slice rather than a map because a single name can have
	// multiple historical rows (e.g. the previous CA certificates kept after a
	// rollover). Used to decrypt CMS payloads escrowed against a prior CA cert.
	GetAllMDMConfigAssetsByNameIncludingDeleted(ctx context.Context, assetNames []MDMAssetName) ([]MDMConfigAsset, error)
	// GetAllMDMConfigAssetsHashes behaves like
	// GetAllMDMConfigAssetsByName, but only returns a sha256 checksum of
	// each asset
	//
	// If it doesn't find all the assets requested, it returns a `mysql.ErrPartialResult`
	GetAllMDMConfigAssetsHashes(ctx context.Context, assetNames []MDMAssetName) (map[MDMAssetName]string, error)
	// DeleteMDMConfigAssetsByName soft deletes the given MDM config assets.
	DeleteMDMConfigAssetsByName(ctx context.Context, assetNames []MDMAssetName) error
	// HardDeleteMDMConfigAsset permanently deletes the given MDM config asset.
	HardDeleteMDMConfigAsset(ctx context.Context, assetName MDMAssetName) error
	// ReplaceMDMConfigAssets replaces (soft delete if they exist + insert) `MDMConfigAsset`s in a
	// single transaction. Useful for "renew" flows where users are updating the assets with newly
	// generated ones.
	// tx parameter is optional and can be used to pass an existing transaction.
	ReplaceMDMConfigAssets(ctx context.Context, assets []MDMConfigAsset, tx sqlx.ExtContext) error
}
type GetsAppConfig interface {
	AppConfig(ctx context.Context) (*AppConfig, error)
	AppConfigUrls(ctx context.Context) (*AppConfigUrls, error)
}
