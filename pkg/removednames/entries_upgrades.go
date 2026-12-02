package removednames

func init() { register(upgradesEntries...) }

var upgradesEntries = []Entry{
	serverConfigEntry("upgrades.allow_missing_migrations", ""),
}
