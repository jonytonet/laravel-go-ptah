package ptah

import (
	"strings"
	"testing"
)

func TestFieldsBecomeColumnsAndModelFields(t *testing.T) {
	for spec, want := range map[string][2]string{
		"name:string(120)":                  {`table.String("name").Length(120)`, "Name string `json:\"name\"`"},
		"name":                              {`table.String("name")`, "Name string `json:\"name\"`"},
		"price:decimal(12,3):nullable":      {`table.Decimal("price", 12, 3).Nullable()`, "Price *numeric.Decimal `json:\"price\"`"},
		"qty:unsignedInteger:default(0)":    {`table.Integer("qty").Default(0)`, "Qty int32 `json:\"qty\"`"},
		"qty:int:default=5":                 {`table.Integer("qty").Default(5)`, "Qty *int32 `json:\"qty\" db:\",default\"`"},
		"code:string:default('007'):unique": {`table.String("code").Default("007").Unique()`, "Code string `json:\"code\" db:\",default\"`"},
		"status:enum(draft|sent)":           {`table.Enum("status", "draft", "sent")`, "Status string `json:\"status\"`"},
		"customer_id:foreignId":             {`table.ForeignID("customer_id").References("customers").CascadeOnDelete()`, "CustomerID int64 `json:\"customer_id\"`"},
		"company_id:foreignId:nullable":     {`table.ForeignID("company_id").Nullable().References("ptah_companies").NullOnDelete()`, "CompanyID *int64 `json:\"company_id\"`"},
		"group_id:unsignedBigInteger":       {`table.BigInteger("group_id").Index()`, "GroupID int64 `json:\"group_id\"`"},
		"model:string(40)":                  {`table.String("model").Length(40)`, "FieldModel string `json:\"model\" db:\"model\"`"},
		"address_2:text":                    {`table.Text("address_2")`, "Address2 string `json:\"address_2\" db:\"address_2\"`"},
		"meta:jsonb:nullable":               {`table.JSONB("meta").Nullable()`, "Meta *db.JSON[any] `json:\"meta\"`"},
		"is_active:boolean:default(true)":   {`table.Boolean("is_active").Default(true)`, "IsActive *bool `json:\"is_active\" db:\",default\"`"},
		"starts_at:timestamp:label=Starts":  {`table.TimestampTZ("starts_at")`, "StartsAt time.Time `json:\"starts_at\"`"},
	} {
		fields, err := parseFields(spec)
		if err != nil {
			t.Errorf("%s: %v", spec, err)
			continue
		}
		if got := fields[0].columnLine(); got != want[0] {
			t.Errorf("%s: column %s, want %s", spec, got, want[0])
		}
		if got := fields[0].modelLine(); got != want[1] {
			t.Errorf("%s: model %s, want %s", spec, got, want[1])
		}
	}
}

func TestFieldsWithMistakesAreRefused(t *testing.T) {
	for spec, want := range map[string]string{
		"":                       "at least one field",
		"Name:string":            "snake_case",
		"id:integer":             "by itself",
		"a:string,a:text":        "twice",
		"a:money":                "unknown type",
		"a:enum":                 "needs its values",
		"a:string:nullabel":      "unknown modifier",
		"a:string:default(x":     "unknown modifier",
		"a:decimal(10,2):b,c::x": "unknown modifier",
	} {
		if _, err := parseFields(spec); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v, want %q", spec, err, want)
		}
	}
}

func TestDefaultsOfTheDatabase(t *testing.T) {
	for raw, want := range map[string]string{
		"'open'::character varying": "open", "'it''s'::text": "it's", "0": "0", "true": "true",
		"nextval('x_id_seq'::regclass)": "-", "NULL::character varying": "-", "": "-",
	} {
		got := "-"
		if value := defaultOf(raw); value != nil {
			got = *value
		}
		if got != want {
			t.Errorf("%q: got %q, want %q", raw, got, want)
		}
	}
}

func TestBlueprintOrdersTheEntities(t *testing.T) {
	steps, err := blueprintSteps([]byte(`{"module": "Catalog", "role": "Seller", "grant": "read", "seed": true, "entities": {
		"Product": {"fields": ["name:string", "category_id:foreignId"], "api": true, "columns": ["name:text:label=Product name"]},
		"Brand": {"fields": "name:string", "menu": false, "factory": false},
		"Category": {"fields": "name:string", "depends": ["Brand"], "soft_deletes": false}}}`), true)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for i := range steps {
		got = append(got, steps[i].describe())
	}
	want := []string{
		"laravel ptah:forge Brand --fields=name:string --no-menu",
		"laravel ptah:forge Category --fields=name:string --factory --no-soft-deletes",
		"laravel ptah:forge Product --fields=name:string,category_id:foreignId --api --factory",
		"screens/menu.go: the group Catalog, with Category, Product",
		"build the application, which then has the new screens",
		"laravel migrate",
		`laravel ptah:config products "--column=name:text:label=Product name"`,
		"laravel ptah:menu-sync",
		"laravel ptah:permission:sync --role=Seller --grant=read",
		"laravel db:seed categories",
		"laravel db:seed products",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	for document, message := range map[string]string{
		`{"entities": {"A": {"fields": "b_id:foreignId"}, "B": {"fields": "a_id:foreignId"}}}`: "A -> B -> A",
		`{"entities": {"a": {"fields": "x"}}}`:                                                 "PascalCase",
		`{"entities": {"A": {}}}`:                                                              "no fields",
		`{"entities": {}}`:                                                                     "list of entities",
		`{`:                                                                                    "not valid JSON",
	} {
		if _, err := blueprintSteps([]byte(document), true); err == nil || !strings.Contains(err.Error(), message) {
			t.Errorf("%s: got %v, want %q", document, err, message)
		}
	}
}

func TestDependenciesStayInOrder(t *testing.T) {
	const before = "{\n    \"dependencies\": {\n        \"@inertiajs/react\": \"^3\",\n        \"react\": \"^19\"\n    },\n    \"devDependencies\": {}\n}\n"
	const want = "{\n    \"dependencies\": {\n        \"@inertiajs/react\": \"^3\",\n        \"@ptah-ui/kit\": \"^0.2.0\",\n        \"react\": \"^19\"\n    },\n    \"devDependencies\": {}\n}\n"
	got, err := withDependency(before, kitPackage, "^0.2.0")
	if err != nil || got != want {
		t.Fatalf("%v\n%s", err, got)
	}
	if again, _ := withDependency(got, kitPackage, "^0.3.0"); again != want {
		t.Errorf("changed the version that was there:\n%s", again)
	}
	if empty, _ := withDependency(`{"dependencies": {}}`, "vue", "^3"); !strings.Contains(empty, "{\n        \"vue\": \"^3\"\n    }") {
		t.Errorf("empty list: %s", empty)
	}
	if _, err := withDependency("{}", "vue", "^3"); err == nil {
		t.Error("accepted a package.json without dependencies")
	}
}
