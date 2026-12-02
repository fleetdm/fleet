package removednames

func init() { register(detailQueryOverridesEntries...) }

var detailQueryOverridesEntries = []Entry{
	{Kind: KindJSONKey, Scope: ScopeRequest, Old: "detail_query_overrides"},
	yamlEntry("org_settings.features.detail_query_overrides", ""),
	// host_settings is the legacy name of features, still read under org_settings.
	yamlEntry("org_settings.host_settings.detail_query_overrides", ""),
	yamlEntry("settings.features.detail_query_overrides", ""),
}
