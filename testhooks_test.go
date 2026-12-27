package ptah

// The database is migrated once for all the tests, whatever modules each one
// turns on.
func init() { allMigrations = true }
