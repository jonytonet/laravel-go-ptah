package ptah

import (
	"context"
	"regexp"
	"strings"
)

var (
	testStatements = regexp.MustCompile(`;\s+`)
	testNumbers    = regexp.MustCompile(`\$\d+`)
	testInZone     = regexp.MustCompile(`(\d\d:\d\d(?::\d\d)?)\+00'`)
	testAgo        = regexp.MustCompile(`interval '(\d+) (hour|day)s?'`)
)

// OnMySQL is for the few answers that are not the same there.
func OnMySQL(ctx context.Context) bool { return onMySQL(ctx) }

// EndsTransaction reports the statements that end the transaction of a test on
// MySQL.
func EndsTransaction(ctx context.Context, statement string) bool {
	return onMySQL(ctx) && (strings.HasPrefix(statement, "create ") || strings.HasPrefix(statement, "alter "))
}

// ForDatabase splits the SQL of a test, and writes it for the database it runs
// on: PostgreSQL, or MySQL when DATABASE_URL says so.
func ForDatabase(ctx context.Context, sql string) []string {
	if !onMySQL(ctx) {
		return []string{sql}
	}
	var out []string
	for _, statement := range testStatements.Split(sql, -1) {
		statement = strings.TrimSuffix(strings.TrimSpace(statement), ";")
		if statement == "" || strings.HasPrefix(statement, "select setval(") {
			continue
		}
		statement = testAgo.ReplaceAllString(testInZone.ReplaceAllString(testNumbers.ReplaceAllString(statement, "?"), "$1'"), "interval $1 $2")
		statement = strings.ReplaceAll(statement, "lower(name) || '@example.test'", "concat(lower(name), '@example.test')")
		if strings.HasPrefix(statement, "create table") || strings.HasPrefix(statement, "alter table") {
			statement = tableForMySQL(statement)
		} else {
			statement = toMySQL(statement)
		}
		out = append(out, statement)
	}
	return out
}
