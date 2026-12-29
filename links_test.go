package ptah_test

import (
	"fmt"
	"strings"
	"testing"

	"go.laravel.com/laraveltest"
)

const tagsColumn = `{"colsNomeFisico": "tags", "colsNomeLogico": "Tags", "colsTipo": "manytomany", "colsIsFilterable": true, "colsFilterMultiple": true%s,
	"colsSDModel": "Tag", "colsSDLabel": "name", "colsPivotTable": "order_tag", "colsPivotForeign": "order_id", "colsPivotRelated": "tag_id"}`

func linksApp(t *testing.T, extra string) *laraveltest.Client {
	t.Helper()
	client := featuresApp(t)
	run(t, client, `create table tags (id bigserial primary key, name varchar(80) not null, deleted_at timestamptz)`)
	run(t, client, `create table order_tag (order_id bigint not null, tag_id bigint not null, created_at timestamptz, updated_at timestamptz, unique (order_id, tag_id))`)
	run(t, client, `insert into tags (name) values ('Red'), ('blue'), ('Green'), ('Gray'), ('Pink'), ('Teal'), ('Gold <b>')`)
	configure(t, client, "orders", "", `{"history": {"enabled": true}, "cols": [{"colsNomeFisico": "id", "colsTipo": "number"},
		{"colsNomeFisico": "status", "colsNomeLogico": "Status"}, `+fmt.Sprintf(tagsColumn, extra)+`]}`)
	return client
}

func linked(t *testing.T, client *laraveltest.Client, order int) string {
	t.Helper()
	_, answer := call(t, client, "GET", fmt.Sprintf("orders/%d", order), nil)
	list, _ := dig(answer, "data.tags").([]any)
	out := []string{}
	for _, item := range list {
		out = append(out, fmt.Sprint(dig(item, "value"), "=", dig(item, "label")))
	}
	return strings.Join(out, ",")
}

func tagged(values ...any) map[string]any {
	return map[string]any{"data": map[string]any{"tags": values}}
}

func TestLinks(t *testing.T) {
	client := linksApp(t, "")
	put := func(order int, body any, want int) map[string]any {
		t.Helper()
		status, answer := call(t, client, "PUT", fmt.Sprintf("orders/%d", order), body)
		if status != want {
			t.Fatalf("PUT %d %v: %d %v", order, body, status, answer)
		}
		return answer
	}
	put(1, tagged(1, map[string]any{"value": "2", "label": "<i>forged</i>"}, "2"), 200)
	if got := linked(t, client, 1); got != "2=blue,1=Red" {
		t.Errorf("the links: %s", got)
	}
	client.AssertDatabaseCount("order_tag", 2)

	// A link to a record in the trash is not on the form, and stays.
	run(t, client, `update tags set deleted_at = now() where id = 1`)
	if got := linked(t, client, 1); got != "2=blue" {
		t.Errorf("with one in the trash: %s", got)
	}
	put(1, tagged(3, 7), 200)
	run(t, client, `update tags set deleted_at = null where id = 1`)
	if got := linked(t, client, 1); got != "7=Gold <b>,3=Green,1=Red" {
		t.Errorf("after the change: %s", got)
	}
	expect(t, "unknown", put(1, tagged(1, 999), 422), map[string]any{"errors.tags": "Choose an option from the list."})
	put(1, map[string]any{"data": map[string]any{"status": "paid"}}, 200)
	if got := linked(t, client, 1); got != "7=Gold <b>,3=Green,1=Red" {
		t.Errorf("a field that was not sent: %s", got)
	}
	_, answer := call(t, client, "GET", "orders/1/history", nil)
	expect(t, "history", answer, map[string]any{
		"data.0.changes.0.label": "Status", "data.1.changes.0.label": "Tags", "data.1.changes.0.old": "blue", "data.1.changes.0.new": "Gold <b>, Green",
		"data.2.changes.0.old": "—", "data.2.changes.0.new": "blue, Red",
	})

	status, answer := call(t, client, "POST", "orders/1/duplicate", nil)
	if status != 200 || dig(answer, "data.tags.0.value") != "7" {
		t.Errorf("duplicate: %d %v", status, answer)
	}
	status, answer = call(t, client, "POST", "orders", map[string]any{"data": map[string]any{"status": "open", "tags": []any{4}}})
	if status != 201 {
		t.Fatalf("create: %d %v", status, answer)
	}
	client.AssertDatabaseHas("order_tag", map[string]any{"tag_id": 4, "order_id": dig(answer, "id")})
}

func TestLinksAreStoredWithTheRecord(t *testing.T) {
	client := linksApp(t, `, "colsRequired": true`)
	status, answer := call(t, client, "PUT", "orders/1", tagged())
	if status != 422 || dig(answer, "errors.tags") != "Tags is required." {
		t.Errorf("required: %d %v", status, answer)
	}
	run(t, client, `alter table order_tag add constraint refuse check (tag_id <> 5)`)
	call(t, client, "PUT", "orders/1", map[string]any{"data": map[string]any{"status": "paid", "tags": []any{5}}})
	client.AssertDatabaseHas("orders", map[string]any{"id": 1, "status": "open"})
}

func TestLinksConflict(t *testing.T) {
	client := linksApp(t, "")
	call(t, client, "PUT", "orders/1", tagged(1, 2))
	_, form := call(t, client, "GET", "orders/1", nil)
	data, base := opened(t, form)
	call(t, client, "PUT", "orders/1", tagged(1))

	status, answer := call(t, client, "PUT", "orders/1", map[string]any{"data": with(data, map[string]any{"status": "late"}), "base": base})
	if status != 200 || linked(t, client, 1) != "1=Red" {
		t.Errorf("another field: %d %v", status, answer)
	}
	status, answer = call(t, client, "PUT", "orders/1", map[string]any{"data": map[string]any{"tags": []any{map[string]any{"value": "3", "label": "Green"}}}, "base": base})
	if status != 409 {
		t.Fatalf("the same field: %d %v", status, answer)
	}
	expect(t, "conflict", answer, map[string]any{"conflicts.0.theirs": "Red", "conflicts.0.mine": "Green", "conflicts.0.value.0.value": "1"})
}

func TestLinksInTheListing(t *testing.T) {
	client := linksApp(t, "")
	call(t, client, "PUT", "orders/1", tagged(1, 2, 3, 4, 5, 6))
	call(t, client, "PUT", "orders/2", tagged(1))

	_, schema := call(t, client, "GET", "orders/schema", nil)
	expect(t, "schema", schema, map[string]any{"form.1.type": "manytomany", "form.1.lookup.startList": "bottom", "columns.2.sortBy": nil})
	_, options := call(t, client, "GET", "orders/lookup/tags?q=red", nil)
	expect(t, "lookup", options, map[string]any{"data.0.label": "Red", "data.1": nil})
	run(t, client, `update tags set deleted_at = now() where id = 7`)
	if _, options := call(t, client, "GET", "orders/lookup/tags?q=gold", nil); dig(options, "data.0") != nil {
		t.Errorf("an option in the trash: %v", options)
	}

	_, page := call(t, client, "GET", "orders?sort=id&direction=asc", nil)
	expect(t, "cells", page, map[string]any{
		"data.0.cells.tags.value": "blue, Gray, Green, Pink, Red, Teal", "data.2.cells.tags.value": "", "data.2.cells.tags.html": "",
		"data.0.cells.tags.html": `<span class="ptah-tags"><span class="ptah-tag">blue</span><span class="ptah-tag">Gray</span><span class="ptah-tag">Green</span>` +
			`<span class="ptah-tag">Pink</span><span class="ptah-tag">Red</span><span class="ptah-tag ptah-tag--more" title="Teal">+1</span></span>`,
	})

	for query, want := range map[string]string{
		"filters[tags]=1":                                 "1,2",
		"filters[tags][]=2&filters[tags][]=3":             "1",
		"filters[tags]=abc":                               "",
		"filters[tags]=__ptah_empty__":                    "3,4",
		"filters[tags]=2&operators[tags]=!%3D":            "2,3,4",
		"operators[tags]=IS+NULL":                         "3,4",
		"operators[tags]=IS+NOT+NULL":                     "1,2",
		"f[tags]=2":                                       "1",
		"f[tags][op]=!%3D&f[tags][val]=2&filters[tags]=1": "2,3,4",
	} {
		if status, page := call(t, client, "GET", "orders?sort=id&direction=asc&"+query, nil); status != 200 || ids(page) != want {
			t.Errorf("%s: %d %s, not %s", query, status, ids(page), want)
		}
	}
	if status, page := call(t, client, "GET", "orders?sort=tags", nil); status != 200 || ids(page) == "" {
		t.Errorf("a sort by the links: %d %v", status, page)
	}
}
