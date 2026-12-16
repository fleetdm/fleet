package removednames

func init() { register(upgradesEntries...) }

var upgradesEntries = []Entry{
	serverConfigBoolEntry("upgrades.allow_missing_migrations"),
}
