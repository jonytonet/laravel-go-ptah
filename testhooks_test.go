package ptah

// The database is migrated once for all the tests, whatever modules each one
// turns on.
func init() { allMigrations = true }

// InstallPluginsForTest is installPlugins without an application.
func InstallPluginsForTest(p *Ptah) error { return p.installPlugins(nil) }
