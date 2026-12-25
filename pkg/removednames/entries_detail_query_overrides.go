package removednames

func init() { register(detailQueryOverridesEntries...) }

var detailQueryOverridesEntries = []Entry{
	// One use of overrides was users: null, to stop collecting host users. Setting features.enable_host_users to false
	// does that now (features.enable_software_inventory does the same for software).
	{Kind: KindJSONKey, Scope: ScopeRequest, Old: "detail_query_overrides", New: "enable_host_users"},
	yamlEntry("org_settings.features.detail_query_overrides", ""),
	// host_settings is the legacy name of features, still read under org_settings.
	yamlEntry("org_settings.host_settings.detail_query_overrides", ""),
	yamlEntry("settings.features.detail_query_overrides", ""),
}
