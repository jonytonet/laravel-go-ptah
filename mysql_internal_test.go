package ptah

import "testing"

func TestTheTranslationToMySQL(t *testing.T) {
	for query, want := range map[string]string{
		`select "a""b" from "x" where "x"."n" ilike ?`:                              "select `a\"b` from `x` where `x`.`n` like ?",
		`select 'it''s "here"::text' as v`:                                          `select 'it''s "here"::text' as v`,
		`select "d"::date::text as day`:                                             "select cast(cast(`d` as date) as char) collate utf8mb4_unicode_ci as day",
		`select (a + b)::bigint from t`:                                             "select cast((a + b) as signed) from t",
		`update t set v = ?::json where id = ?::bigint`:                             "update t set v = ? where id = ?",
		`select count(*) filter (where a = 1) from t`:                               "select count(case when a = 1 then 1 end) from t",
		`where a is not distinct from ?`:                                            "where a <=> ?",
		`select config ->> 'displayName' from t`:                                    "select config ->> '$.displayName' from t",
		`insert into t default values returning id`:                                 "insert into t () values ()",
		`insert into t (a) values (?) on conflict (a) do update set b = excluded.b`: "insert into t (a) values (?) on duplicate key update b = values(b)",
	} {
		if got := toMySQL(query); got != want {
			t.Errorf("%s\n got: %s\nwant: %s", query, got, want)
		}
	}
}

func TestATableOnMySQL(t *testing.T) {
	got := tableForMySQL("create table x (id bigserial primary key, y_id bigint not null references y (id) on delete cascade, extra json, at timestamp(6))")
	want := "create table x (id bigint unsigned auto_increment primary key, y_id bigint unsigned not null, extra longtext, at datetime(6), foreign key (y_id) references y (id) on delete cascade)"
	if got != want {
		t.Errorf("\n got: %s\nwant: %s", got, want)
	}
}
