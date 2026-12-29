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
			orderedJSON(ctx, table, "value").Nullable()
			table.String("group").Default("general")
			table.Timestamps()
			table.Unique("user_id", "key")
			table.Index("group")
		})
	}},
	{Name: "2026_12_04_000000_create_ptah_exports_table", Run: func(ctx context.Context) error {
		if exists, err := schema.HasTable(ctx, "ptah_exports"); exists || err != nil {
			return err
		}
		return schema.Create(ctx, "ptah_exports", func(table *schema.Blueprint) {
			table.ID()
			table.BigInteger("user_id").Index()
			table.BigInteger("company_id").Nullable()
			table.String("model")
			table.String("route").Default("")
			table.String("format")
			table.String("status").Default("queued")
			table.String("file_disk").Nullable()
			table.String("file_path").Nullable()
			table.Integer("rows").Nullable()
			orderedJSON(ctx, table, "payload")
			table.Text("error").Nullable()
			table.Timestamp("expires_at").Nullable().Index()
			table.Timestamps()
			table.Index("user_id", "status")
		})
	}},
	{Name: "2026_12_05_000001_create_ptah_record_history_table", Run: func(ctx context.Context) error {
		if exists, err := schema.HasTable(ctx, "ptah_record_history"); exists || err != nil {
			return err
		}
		return schema.Create(ctx, "ptah_record_history", func(table *schema.Blueprint) {
			table.ID()
			table.String("subject_type").Length(191)
			table.String("subject_id").Length(64)
			table.String("event").Length(20)
			orderedJSON(ctx, table, "changes").Nullable()
			table.BigInteger("user_id").Nullable()
			table.String("user_guard").Length(40).Nullable()
			table.BigInteger("company_id").Nullable()
			table.Timestamp("created_at").Nullable()
			table.Index("subject_type", "subject_id", "id")
		})
	}},
	{Name: "2026_12_05_000002_create_ptah_attachments_table", Run: func(ctx context.Context) error {
		if exists, err := schema.HasTable(ctx, "ptah_attachments"); exists || err != nil {
			return err
		}
		return schema.Create(ctx, "ptah_attachments", func(table *schema.Blueprint) {
			table.ID()
			table.String("subject_type").Length(191)
			table.String("subject_id").Length(64)
			table.String("disk").Length(40)
			table.String("path").Length(500)
			table.String("original_name")
			table.String("mime").Length(150).Nullable()
			table.BigInteger("size").Default(0)
			table.BigInteger("user_id").Nullable()
			table.String("user_guard").Length(40).Nullable()
			table.BigInteger("company_id").Nullable()
			table.Timestamps()
			table.SoftDeletes()
			table.Index("subject_type", "subject_id")
		})
	}},
}

// orderedJSON is a column with a JSON whose keys have an order. See
// tableForMySQL.
func orderedJSON(ctx context.Context, table *schema.Blueprint, name string) *db.Column {
	if onMySQL(ctx) {
		return table.LongText(name)
	}
	return table.JSON(name)
}
