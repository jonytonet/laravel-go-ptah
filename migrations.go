package ptah

import (
	"context"

	"go.laravel.com/db"
	"go.laravel.com/schema"
)

// The tables of ptah PHP: a config exported there imports here.
var migrations = []db.Migration{
	{Name: "2026_12_02_000000_create_crud_configs_table", Run: func(ctx context.Context) error {
		return schema.Create(ctx, "crud_configs", func(table *schema.Blueprint) {
			table.ID()
			table.String("model")
			table.String("route").Default("")
			table.JSONB("config")
			table.Timestamps()
			table.Unique("model", "route")
		})
	}},
	{Name: "2026_12_02_100001_create_user_preferences_table", Run: func(ctx context.Context) error {
		if exists, err := schema.HasTable(ctx, "user_preferences"); exists || err != nil {
			return err
		}
		return schema.Create(ctx, "user_preferences", func(table *schema.Blueprint) {
			table.ID()
			table.ForeignID("user_id").Constrained().CascadeOnDelete()
			table.String("key")
			table.JSON("value").Nullable()
			table.String("group").Default("general")
			table.Timestamps()
			table.Unique("user_id", "key")
			table.Index("group")
		})
	}},
}
