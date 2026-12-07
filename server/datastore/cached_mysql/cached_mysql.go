package cached_mysql

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxdb"
	"github.com/fleetdm/fleet/v4/server/fleet"
	common_mysql "github.com/fleetdm/fleet/v4/server/platform/mysql"
	"github.com/jmoiron/sqlx"
	"github.com/patrickmn/go-cache"
)

// NOTE: To add a new cached item, make sure you know how/when to invalidate it
// and how long it can safely be cached. Consider the case where it is read to
// be updated - those cases need to bypass the cache and read directly from the
// DB to always use fresh data (see the ctxdb.BypassCachedMysql method). Follow
// all of these steps:
//
//  1. Add a unique key name and a default expiration duration, which will be
//     used in production.
//  2. Define an expiration duration field in the cachedMysql struct,
//     initialize it with the default expiration duration in New, and add a
//     WithXXXExpiration option to customize it.
//  3. Implement the cloner interface for the type of the cached item. If the
//     type is a slice, you will need to define a type for the slice (see
//     queryIDList in this package for an example).
//  4. Add the cached item to fleet/tools/cloner-check/main.go (in the
//     cacheableItems slice variable) to ensure it gets properly checked in CI
//     when fields are added/modified. Run the tool to update the generated files
//     once you're confident that the Clone implementation covers all fields that
//     need special care (usually pointers, slices, maps).
//  5. Add the required Datastore methods to get the cached item and to set it,
//     and add tests in cached_mysql_test.go to ensure it works as expected.
const (
	appConfigKey                       = "AppConfig:%s"
	defaultAppConfigExpiration         = 1 * time.Second
	windowsEnrollmentDefaultFleetKey   = "WindowsEnrollmentDefaultFleet"
	teamAgentOptionsKey                = "TeamAgentOptions:team:%d"
	defaultTeamAgentOptionsExpiration  = 1 * time.Minute
	teamFeaturesKey                    = "TeamFeatures:team:%d"
	defaultTeamFeaturesExpiration      = 1 * time.Minute
	teamMDMConfigKey                   = "TeamMDMConfig:team:%d"
	defaultTeamMDMConfigExpiration     = 1 * time.Minute
	defaultTeamConfigKey               = "DefaultTeamConfig"
	defaultDefaultTeamConfigExpiration = 1 * time.Minute
	queryByNameKey                     = "QueryByName:team:%d:%s"
	defaultQueryByNameExpiration       = 1 * time.Second
	// The host's team is part of the key so that a transferred host never reads the
	// schedule of its previous team.
	queriesPerHostKey               = "QueriesPerHost:host:%d:team:%d"
	defaultQueriesPerHostExpiration = 1 * time.Minute
	yaraRuleCachePrefix             = "YaraRuleByName:"
	yaraRuleByNameKey               = yaraRuleCachePrefix + "%s"
	defaultYaraRuleByNameExpiration = 1 * time.Minute
	// NOTE: MDM assets are cached using their checksum as well, as it's
	// important for them to always be fresh if they changed (see cachedi
	// mplementation below for details)
	mdmConfigAssetKey = "MDMConfigAsset:%s:%s"
	// NOTE: given how mdmConfigAssetKey works, it means that once an asset
	// changes, it'll linger for this amount of time. The curent
	// implementation assumes infrequent asset changes.
	defaultMDMConfigAssetExpiration = 15 * time.Minute

	// FMA names cache stores a map of unique_identifier -> canonical name
	// for Fleet-maintained apps. Used during software ingestion to override
	// osquery-reported names with the FMA canonical name.
	fmaNamesByIdentifierKey               = "FMANamesByIdentifier"
	defaultFMANamesByIdentifierExpiration = 5 * time.Minute

	// The Windows terms page reads this on every request, unauthenticated. It
	// is kept as short as the app config so a replaced agreement shows on other
	// instances almost immediately.
	eulaMetadataKey               = "EULAMetadata:%s"
	defaultEULAMetadataExpiration = 1 * time.Second

	// Every macOS and Windows orbit config fetch reads the integration, and most servers have none.
	conditionalAccessMicrosoftKey               = "ConditionalAccessMicrosoft"
	defaultConditionalAccessMicrosoftExpiration = 1 * time.Second
)

// MaxConfigInputTTL is the longest default expiration among the cached items
// that feed the osquery config build: app config and team agent options. The
// osquery config ETag write fence must outlive it, so that a config assembled
// from a stale in-memory read can never be published as the current
// validator. See redis_config_etag.DefaultFenceTTL.
func MaxConfigInputTTL() time.Duration {
	return max(
		defaultAppConfigExpiration,
		defaultTeamAgentOptionsExpiration,
	)
}

// MaxOrbitConfigInputTTL is the longest default expiration among the cached
// fleet-wide and global items that GetOrbitConfig reads. A notification
// telling agents to fetch their orbit config after such an item changed must
// be delayed by at least this long, or instances may still serve the stale
// cached item.
func MaxOrbitConfigInputTTL() time.Duration {
	return max(
		defaultAppConfigExpiration,
		defaultTeamAgentOptionsExpiration,
		defaultTeamMDMConfigExpiration,
		defaultConditionalAccessMicrosoftExpiration,
	)
}

// cloneCache wraps the in memory cache with one that clones items before returning them.
type cloneCache struct {
	*cache.Cache
}

func (c *cloneCache) Get(ctx context.Context, k string) (fleet.Cloner, bool) {
	if ctxdb.IsCachedMysqlBypassed(ctx) {
		// cache miss if the caller explicitly asked to bypass the cache
		return nil, false
	}

	x, found := c.Cache.Get(k)
	if !found {
		return nil, false
	}
	xc, ok := x.(fleet.Cloner)
	if !ok {
		// should never happen, cached item is not a cloner
		return nil, false
	}

	clone, err := xc.Clone()
	if err != nil {
		// Unfortunely, we can't return an error here. Return a cache miss instead of panic'ing.
		return nil, false
	}
	return clone, true
}

func (c *cloneCache) Set(ctx context.Context, k string, x fleet.Cloner, d time.Duration) {
	clone, err := x.Clone()
	if err != nil {
		// Unfortunately, we can't return an error here. Skip caching it if clone
		// fails, but ensure that we clear any existing cached item for this key,
		// as the call to Set indicates the cache is now stale.
		c.Cache.Delete(k)
		return
	}

	c.Cache.Set(k, clone, d)
}

type cachedMysql struct {
	fleet.Datastore

	c *cloneCache

	appConfigExp            time.Duration
	teamAgentOptionsExp     time.Duration
	teamFeaturesExp         time.Duration
	teamMDMConfigExp        time.Duration
	defaultTeamConfigExp    time.Duration
	queryByNameExp          time.Duration
	queriesPerHostExp       time.Duration
	yaraRuleByNameExp       time.Duration
	mdmConfigAssetExp       time.Duration
	fmaNamesByIdentifierExp time.Duration
	eulaMetadataExp         time.Duration

	conditionalAccessMicrosoftExp time.Duration
}

type Option func(*cachedMysql)

func WithAppConfigExpiration(d time.Duration) Option {
	return func(o *cachedMysql) {
		o.appConfigExp = d
	}
}

func WithTeamAgentOptionsExpiration(d time.Duration) Option {
	return func(o *cachedMysql) {
		o.teamAgentOptionsExp = d
	}
}

func WithTeamFeaturesExpiration(d time.Duration) Option {
	return func(o *cachedMysql) {
		o.teamFeaturesExp = d
	}
}

func WithTeamMDMConfigExpiration(d time.Duration) Option {
	return func(o *cachedMysql) {
		o.teamMDMConfigExp = d
	}
}

func WithQueryByNameExpiration(d time.Duration) Option {
	return func(o *cachedMysql) {
		o.queryByNameExp = d
	}
}

func WithQueriesPerHostExpiration(d time.Duration) Option {
	return func(o *cachedMysql) {
		o.queriesPerHostExp = d
	}
}

func WithYaraRuleByNameExpiration(d time.Duration) Option {
	return func(o *cachedMysql) {
		o.yaraRuleByNameExp = d
	}
}

func WithMDMConfigAssetExpiration(d time.Duration) Option {
	return func(o *cachedMysql) {
		o.mdmConfigAssetExp = d
	}
}

func WithDefaultTeamConfigExpiration(d time.Duration) Option {
	return func(o *cachedMysql) {
		o.defaultTeamConfigExp = d
	}
}

func WithFMANamesByIdentifierExpiration(d time.Duration) Option {
	return func(o *cachedMysql) {
		o.fmaNamesByIdentifierExp = d
	}
}

func WithConditionalAccessMicrosoftExpiration(d time.Duration) Option {
	return func(o *cachedMysql) {
		o.conditionalAccessMicrosoftExp = d
	}
}

func WithEULAMetadataExpiration(d time.Duration) Option {
	return func(o *cachedMysql) {
		o.eulaMetadataExp = d
	}
}

func New(ds fleet.Datastore, opts ...Option) fleet.Datastore {
	c := &cachedMysql{
		Datastore:               ds,
		c:                       &cloneCache{cache.New(5*time.Minute, 10*time.Minute)},
		appConfigExp:            defaultAppConfigExpiration,
		teamAgentOptionsExp:     defaultTeamAgentOptionsExpiration,
		teamFeaturesExp:         defaultTeamFeaturesExpiration,
		teamMDMConfigExp:        defaultTeamMDMConfigExpiration,
		defaultTeamConfigExp:    defaultDefaultTeamConfigExpiration,
		queryByNameExp:          defaultQueryByNameExpiration,
		queriesPerHostExp:       defaultQueriesPerHostExpiration,
		yaraRuleByNameExp:       defaultYaraRuleByNameExpiration,
		mdmConfigAssetExp:       defaultMDMConfigAssetExpiration,
		fmaNamesByIdentifierExp: defaultFMANamesByIdentifierExpiration,
		eulaMetadataExp:         defaultEULAMetadataExpiration,

		conditionalAccessMicrosoftExp: defaultConditionalAccessMicrosoftExpiration,
	}
	for _, fn := range opts {
		fn(c)
	}
	return c
}

func (ds *cachedMysql) NewAppConfig(ctx context.Context, info *fleet.AppConfig) (*fleet.AppConfig, error) {
	ac, err := ds.Datastore.NewAppConfig(ctx, info)
	if err != nil {
		return nil, err
	}

	ds.c.Set(ctx, appConfigKey, ac, ds.appConfigExp)

	return ac, nil
}

func (ds *cachedMysql) AppConfig(ctx context.Context) (*fleet.AppConfig, error) {
	if x, found := ds.c.Get(ctx, appConfigKey); found {
		ac, ok := x.(*fleet.AppConfig)
		if ok {
			return ac, nil
		}
	}

	ac, err := ds.Datastore.AppConfig(ctx)
	if err != nil {
		return nil, err
	}

	ds.c.Set(ctx, appConfigKey, ac, ds.appConfigExp)

	return ac, nil
}

func (ds *cachedMysql) SaveAppConfig(ctx context.Context, info *fleet.AppConfig) error {
	err := ds.Datastore.SaveAppConfig(ctx, info)
	if err != nil {
		return err
	}

	ds.c.Set(ctx, appConfigKey, info, ds.appConfigExp)

	return nil
}

func (ds *cachedMysql) GetWindowsEnrollmentDefaultFleet(ctx context.Context) (*uint, string, error) {
	if x, found := ds.c.Get(ctx, windowsEnrollmentDefaultFleetKey); found {
		if v, ok := x.(*fleet.WindowsEnrollmentDefaultFleet); ok {
			return v.FleetID, v.FleetName, nil
		}
	}

	fleetID, fleetName, err := ds.Datastore.GetWindowsEnrollmentDefaultFleet(ctx)
	if err != nil {
		return nil, "", err
	}

	ds.c.Set(ctx, windowsEnrollmentDefaultFleetKey, &fleet.WindowsEnrollmentDefaultFleet{FleetID: fleetID, FleetName: fleetName}, ds.appConfigExp)

	return fleetID, fleetName, nil
}

func (ds *cachedMysql) SetWindowsEnrollmentDefaultFleet(ctx context.Context, fleetID *uint) error {
	if err := ds.Datastore.SetWindowsEnrollmentDefaultFleet(ctx, fleetID); err != nil {
		return err
	}
	ds.c.Delete(windowsEnrollmentDefaultFleetKey)
	return nil
}

func (ds *cachedMysql) TeamAgentOptions(ctx context.Context, teamID uint) (*json.RawMessage, error) {
	key := fmt.Sprintf(teamAgentOptionsKey, teamID)
	if x, found := ds.c.Get(ctx, key); found {
		if agentOptions, ok := x.(*rawJSONMessage); ok {
			return (*json.RawMessage)(agentOptions), nil
		}
	}

	agentOptions, err := ds.Datastore.TeamAgentOptions(ctx, teamID)
	if err != nil {
		return nil, err
	}

	ds.c.Set(ctx, key, (*rawJSONMessage)(agentOptions), ds.teamAgentOptionsExp)

	return agentOptions, nil
}

func (ds *cachedMysql) TeamFeatures(ctx context.Context, teamID uint) (*fleet.Features, error) {
	key := fmt.Sprintf(teamFeaturesKey, teamID)
	if x, found := ds.c.Get(ctx, key); found {
		if features, ok := x.(*fleet.Features); ok {
			return features, nil
		}
	}

	features, err := ds.Datastore.TeamFeatures(ctx, teamID)
	if err != nil {
		return nil, err
	}

	ds.c.Set(ctx, key, features, ds.teamFeaturesExp)

	return features, nil
}

func (ds *cachedMysql) TeamMDMConfig(ctx context.Context, teamID uint) (*fleet.TeamMDM, error) {
	key := fmt.Sprintf(teamMDMConfigKey, teamID)
	if x, found := ds.c.Get(ctx, key); found {
		if cfg, ok := x.(*fleet.TeamMDM); ok {
			return cfg, nil
		}
	}

	cfg, err := ds.Datastore.TeamMDMConfig(ctx, teamID)
	if err != nil {
		return nil, err
	}

	ds.c.Set(ctx, key, cfg, ds.teamMDMConfigExp)

	return cfg, nil
}

func (ds *cachedMysql) SaveTeam(ctx context.Context, team *fleet.Team) (*fleet.Team, error) {
	team, err := ds.Datastore.SaveTeam(ctx, team)
	if err != nil {
		return nil, err
	}

	agentOptionsKey := fmt.Sprintf(teamAgentOptionsKey, team.ID)
	featuresKey := fmt.Sprintf(teamFeaturesKey, team.ID)
	mdmConfigKey := fmt.Sprintf(teamMDMConfigKey, team.ID)

	ds.c.Set(ctx, agentOptionsKey, (*rawJSONMessage)(team.Config.AgentOptions), ds.teamAgentOptionsExp)
	ds.c.Set(ctx, featuresKey, &team.Config.Features, ds.teamFeaturesExp)
	ds.c.Set(ctx, mdmConfigKey, &team.Config.MDM, ds.teamMDMConfigExp)

	return team, nil
}

func (ds *cachedMysql) DeleteTeam(ctx context.Context, teamID uint) error {
	err := ds.Datastore.DeleteTeam(ctx, teamID)
	if err != nil {
		return err
	}

	agentOptionsKey := fmt.Sprintf(teamAgentOptionsKey, teamID)
	featuresKey := fmt.Sprintf(teamFeaturesKey, teamID)
	mdmConfigKey := fmt.Sprintf(teamMDMConfigKey, teamID)

	ds.c.Delete(agentOptionsKey)
	ds.c.Delete(featuresKey)
	ds.c.Delete(mdmConfigKey)

	return nil
}

// TODO: should we handle DeleteQuery/DeleteQueries/SaveQuery to invalidate that cache?
func (ds *cachedMysql) QueryByName(ctx context.Context, teamID *uint, name string) (*fleet.Query, error) {
	teamID_ := uint(0) // global team is 0
	if teamID != nil {
		teamID_ = *teamID
	}
	key := fmt.Sprintf(queryByNameKey, teamID_, name)

	if x, found := ds.c.Get(ctx, key); found {
		if query, ok := x.(*fleet.Query); ok {
			return query, nil
		}
	}

	query, err := ds.Datastore.QueryByName(ctx, teamID, name)
	if err != nil {
		return nil, err
	}

	ds.c.Set(ctx, key, query, ds.queryByNameExp)

	return query, nil
}

// QueriesByName delegates straight to the underlying store: a batch lookup is
// already a single round-trip, so there is nothing for the per-name cache to add.
func (ds *cachedMysql) QueriesByName(ctx context.Context, names []fleet.TeamScopedQueryName) (map[string]*fleet.Query, error) {
	return ds.Datastore.QueriesByName(ctx, names)
}

func (ds *cachedMysql) QueriesPerHost(ctx context.Context, hostID uint, teamID *uint) ([]uint, error) {
	teamID_ := uint(0) // global team is 0
	if teamID != nil {
		teamID_ = *teamID
	}
	key := fmt.Sprintf(queriesPerHostKey, hostID, teamID_)

	if x, found := ds.c.Get(ctx, key); found {
		if queryIDs, ok := x.(queryIDList); ok {
			return queryIDs, nil
		}
	}

	queryIDs, err := ds.Datastore.QueriesPerHost(ctx, hostID, teamID)
	if err != nil {
		return nil, err
	}

	ds.c.Set(ctx, key, queryIDList(queryIDs), ds.queriesPerHostExp)

	return queryIDs, nil
}

func (ds *cachedMysql) GetAllMDMConfigAssetsByName(ctx context.Context, assetNames []fleet.MDMAssetName,
	queryerContext sqlx.QueryerContext) (map[fleet.MDMAssetName]fleet.MDMConfigAsset, error) {
	// always reach the database to get the latest hashes
	latestHashes, hashErr := ds.Datastore.GetAllMDMConfigAssetsHashes(ctx, assetNames)
	// Continue even with partial results - we'll return the error at the end
	if hashErr != nil && len(latestHashes) == 0 {
		return nil, hashErr
	}

	cachedAssets := make(map[fleet.MDMAssetName]fleet.MDMConfigAsset)
	var missingAssets []fleet.MDMAssetName

	for _, name := range assetNames {
		key := fmt.Sprintf(mdmConfigAssetKey, name, latestHashes[name])

		if x, found := ds.c.Get(ctx, key); found {
			asset, ok := x.(fleet.MDMConfigAsset)
			if ok {
				cachedAssets[name] = asset
				continue
			}
		}

		missingAssets = append(missingAssets, name)
	}

	if len(missingAssets) == 0 {
		// All requested assets that exist are cached
		// Return hashErr if we had partial hashes (some assets don't exist)
		return cachedAssets, hashErr
	}

	// fetch missing assets from the database
	assetMap, err := ds.Datastore.GetAllMDMConfigAssetsByName(ctx, missingAssets, queryerContext)

	// update the cache with the fetched assets and their hashes
	for name, asset := range assetMap {
		key := fmt.Sprintf(mdmConfigAssetKey, name, latestHashes[name])
		ds.c.Set(ctx, key, asset, ds.mdmConfigAssetExp)
		cachedAssets[name] = asset
	}

	// Return the combined results (cached + fetched), preserving any error (e.g., ErrPartialResult)
	// If we had partial hashes, prioritize that error over the fetch error
	if hashErr != nil {
		return cachedAssets, hashErr
	}
	return cachedAssets, err
}

func (ds *cachedMysql) DefaultTeamConfig(ctx context.Context) (*fleet.TeamConfig, error) {
	if x, found := ds.c.Get(ctx, defaultTeamConfigKey); found {
		if cfg, ok := x.(*fleet.TeamConfig); ok {
			return cfg, nil
		}
	}

	cfg, err := ds.Datastore.DefaultTeamConfig(ctx)
	if err != nil {
		return nil, err
	}

	ds.c.Set(ctx, defaultTeamConfigKey, cfg, ds.defaultTeamConfigExp)

	return cfg, nil
}

func (ds *cachedMysql) SaveDefaultTeamConfig(ctx context.Context, config *fleet.TeamConfig) error {
	err := ds.Datastore.SaveDefaultTeamConfig(ctx, config)
	if err != nil {
		return err
	}

	// Invalidate the cache
	ds.c.Delete(defaultTeamConfigKey)

	return nil
}

func (ds *cachedMysql) YaraRuleByName(ctx context.Context, name string) (*fleet.YaraRule, error) {
	key := fmt.Sprintf(yaraRuleByNameKey, name)

	if x, found := ds.c.Get(ctx, key); found {
		if rule, ok := x.(*fleet.YaraRule); ok {
			return rule, nil
		}
	}

	rule, err := ds.Datastore.YaraRuleByName(ctx, name)
	if err != nil {
		return nil, err
	}

	ds.c.Set(ctx, key, rule, ds.yaraRuleByNameExp)

	return rule, nil
}

func (ds *cachedMysql) ApplyYaraRules(ctx context.Context, rules []fleet.YaraRule) error {
	err := ds.Datastore.ApplyYaraRules(ctx, rules)
	if err != nil {
		return err
	}

	// Invalidate all cached YARA rules
	// We need to flush all because we don't know which rules were added/removed/modified
	items := ds.c.Items()
	for k := range items {
		if strings.HasPrefix(k, yaraRuleCachePrefix) {
			ds.c.Delete(k)
		}
	}

	return nil
}

func (ds *cachedMysql) GetFMANamesByIdentifier(ctx context.Context) (map[string]string, error) {
	if x, found := ds.c.Get(ctx, fmaNamesByIdentifierKey); found {
		if names, ok := x.(fmaNameMap); ok {
			return names, nil
		}
	}

	names, err := ds.Datastore.GetFMANamesByIdentifier(ctx)
	if err != nil {
		return nil, err
	}

	ds.c.Set(ctx, fmaNamesByIdentifierKey, fmaNameMap(names), ds.fmaNamesByIdentifierExp)

	return names, nil
}

func (ds *cachedMysql) UpsertMaintainedApp(ctx context.Context, app *fleet.MaintainedApp) (*fleet.MaintainedApp, error) {
	result, err := ds.Datastore.UpsertMaintainedApp(ctx, app)
	if err != nil {
		return nil, err
	}

	// Invalidate the FMA names cache since an app was added/updated
	ds.c.Delete(fmaNamesByIdentifierKey)

	return result, nil
}

func (ds *cachedMysql) ClearRemovedFleetMaintainedApps(ctx context.Context, slugsToKeep []string) error {
	err := ds.Datastore.ClearRemovedFleetMaintainedApps(ctx, slugsToKeep)
	if err != nil {
		return err
	}

	// Invalidate the FMA names cache since apps may have been removed
	ds.c.Delete(fmaNamesByIdentifierKey)

	return nil
}

func (ds *cachedMysql) ConditionalAccessMicrosoftGet(ctx context.Context) (*fleet.ConditionalAccessMicrosoftIntegration, error) {
	if x, found := ds.c.Get(ctx, conditionalAccessMicrosoftKey); found {
		if lookup, ok := x.(*fleet.ConditionalAccessMicrosoftIntegrationLookup); ok {
			if lookup.Integration == nil {
				return nil, common_mysql.NotFound("ConditionalAccessMicrosoftIntegration")
			}
			return lookup.Integration, nil
		}
	}

	integration, err := ds.Datastore.ConditionalAccessMicrosoftGet(ctx)
	switch {
	case fleet.IsNotFound(err):
		ds.c.Set(ctx, conditionalAccessMicrosoftKey, &fleet.ConditionalAccessMicrosoftIntegrationLookup{}, ds.conditionalAccessMicrosoftExp)
		return nil, err
	case err != nil:
		return nil, err
	}

	ds.c.Set(ctx, conditionalAccessMicrosoftKey, &fleet.ConditionalAccessMicrosoftIntegrationLookup{Integration: integration},
		ds.conditionalAccessMicrosoftExp)
	return integration, nil
}

func (ds *cachedMysql) ConditionalAccessMicrosoftCreateIntegration(ctx context.Context, tenantID, proxyServerSecret string) error {
	err := ds.Datastore.ConditionalAccessMicrosoftCreateIntegration(ctx, tenantID, proxyServerSecret)
	ds.c.Delete(conditionalAccessMicrosoftKey)
	return err
}

func (ds *cachedMysql) ConditionalAccessMicrosoftMarkSetupDone(ctx context.Context) error {
	err := ds.Datastore.ConditionalAccessMicrosoftMarkSetupDone(ctx)
	ds.c.Delete(conditionalAccessMicrosoftKey)
	return err
}

func (ds *cachedMysql) ConditionalAccessMicrosoftDelete(ctx context.Context) error {
	err := ds.Datastore.ConditionalAccessMicrosoftDelete(ctx)
	ds.c.Delete(conditionalAccessMicrosoftKey)
	return err
}

func (ds *cachedMysql) MDMGetEULAMetadata(ctx context.Context, platform fleet.MDMEULAPlatform) (*fleet.MDMEULA, error) {
	key := fmt.Sprintf(eulaMetadataKey, platform)
	if x, found := ds.c.Get(ctx, key); found {
		if lookup, ok := x.(*fleet.MDMEULAMetadataLookup); ok {
			if lookup.EULA == nil {
				return nil, common_mysql.NotFound("MDMEULA")
			}
			return lookup.EULA, nil
		}
	}

	eula, err := ds.Datastore.MDMGetEULAMetadata(ctx, platform)
	switch {
	case fleet.IsNotFound(err):
		ds.c.Set(ctx, key, &fleet.MDMEULAMetadataLookup{}, ds.eulaMetadataExp)
		return nil, err
	case err != nil:
		return nil, err
	}

	ds.c.Set(ctx, key, &fleet.MDMEULAMetadataLookup{EULA: eula}, ds.eulaMetadataExp)
	return eula, nil
}

func (ds *cachedMysql) MDMInsertEULA(ctx context.Context, eula *fleet.MDMEULA) error {
	err := ds.Datastore.MDMInsertEULA(ctx, eula)
	// Invalidate even on failure: a duplicate means another instance wrote one
	// that this cache may not know about yet.
	ds.c.Delete(fmt.Sprintf(eulaMetadataKey, eula.Platform))
	return err
}

func (ds *cachedMysql) MDMDeleteEULA(ctx context.Context, platform fleet.MDMEULAPlatform, token string) error {
	err := ds.Datastore.MDMDeleteEULA(ctx, platform, token)
	ds.c.Delete(fmt.Sprintf(eulaMetadataKey, platform))
	return err
}
