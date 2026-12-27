package ptah

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	laravel "go.laravel.com"
	"go.laravel.com/console"
)

// configFile is a config in a file: alone, or as ptah:config:export-all writes
// it, with its model, route, and table.
type configFile struct {
	model, table, route string
	config              map[string]any
	// exported reports the second form.
	exported bool
}

var errNotAConfig = errors.New("The file does not hold a configuration object.")

func readConfigFile(text []byte) (*configFile, error) {
	text = []byte(strings.TrimPrefix(string(text), "\ufeff"))
	decoded, err := decodeJSON(text)
	if err != nil {
		return nil, fmt.Errorf("Invalid JSON: %w", err)
	}
	whole := asMap(decoded)
	if whole == nil {
		return nil, errNotAConfig
	}
	inner := asMap(whole["config"])
	if _, alone := whole["cols"]; inner == nil || alone {
		orderFromFile(whole, text)
		return &configFile{config: whole}, nil
	}
	orderFromFile(inner, text, "config")
	return &configFile{textAt(whole, "model"), textAt(whole, "table"), textAt(whole, "route"), inner, true}, nil
}

// orderFromFile keeps the order the file has the options of each select in,
// which decoding loses.
func orderFromFile(config map[string]any, text []byte, path ...string) {
	for _, section := range []string{"cols", "customFilters"} {
		entries := rawAt(text, append(slices.Clone(path), section)...)
		var raws []json.RawMessage
		if json.Unmarshal(entries, &raws) != nil {
			continue
		}
		for i, item := range asList(config[section]) {
			entry := asMap(item)
			options := asMap(entry["colsSelect"])
			if len(options) < 2 || entry["colsSelectOrder"] != nil {
				continue
			}
			order := []any{}
			for _, label := range keysAt(raws[i], "colsSelect") {
				if isScalar(options[label]) {
					order = append(order, scalarText(options[label]))
				}
			}
			entry["colsSelectOrder"] = order
		}
	}
}

func rawAt(data []byte, path ...string) []byte {
	for _, key := range path {
		var object map[string]json.RawMessage
		if json.Unmarshal(data, &object) != nil {
			return nil
		}
		data = object[key]
	}
	return data
}

// prettyJSON is JSON for a person, indented as PHP does it.
func prettyJSON(v any) []byte {
	var out bytes.Buffer
	// encodeJSON never writes invalid JSON.
	_ = json.Indent(&out, encodeJSON(v), "", "    ")
	return out.Bytes()
}

const defaultConfigDir = "database/ptah/crud-configs"

// configDir is the directory argument of the two commands below.
func configDir(c *console.Console) string {
	if len(c.Args) > 0 {
		return c.Args[0]
	}
	return defaultConfigDir
}

func configDirArgument() []laravel.Argument {
	return []laravel.Argument{{Name: "path", Description: "The directory of the files (default " + defaultConfigDir + ")"}}
}

// exportedModel is the name ptah PHP knows a config by: Catalog/Product.
func exportedModel(stored storedConfig) string {
	crud := strings.TrimLeft(strings.TrimSpace(plainText(stored.config, "crud")), `\/`)
	return cmp.Or(strings.TrimPrefix(strings.ReplaceAll(crud, `\`, "/"), "App/Models/"), modelOfTable(stored.table))
}

func exportedName(model, route string) string {
	if route != "" {
		model += "__" + route
	}
	return strings.ReplaceAll(model, "/", ".") + ".json"
}

type exportConfigs struct{}

func (*exportConfigs) Name() string                  { return "ptah:config:export-all" }
func (*exportConfigs) Description() string           { return "Write the config of every screen to a file" }
func (*exportConfigs) Arguments() []laravel.Argument { return configDirArgument() }

func (*exportConfigs) Run(ctx context.Context, c *console.Console) error {
	dir := configDir(c)
	configs, err := storedConfigs(ctx)
	if err != nil {
		return err
	}
	if len(configs) == 0 {
		c.Info("No config to export.")
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return failed("creating the directory of the configs", err)
	}
	for _, stored := range configs {
		model := exportedModel(stored)
		config := merged(stored.config, nil)
		text := prettyJSON(orderedOf("model", model, "route", stored.route, "config", config, "table", stored.table))
		if err := os.WriteFile(filepath.Join(dir, exportedName(model, stored.route)), append(text, '\n'), 0o644); err != nil {
			return failed("writing a config", err)
		}
		c.Line("  exported " + stored.label())
	}
	c.Successf("Exported %d config(s) to %s", len(configs), dir)
	return nil
}

type importConfigs struct{}

func (*importConfigs) Name() string                  { return "ptah:config:import-all" }
func (*importConfigs) Description() string           { return "Read the files ptah:config:export-all wrote" }
func (*importConfigs) Arguments() []laravel.Argument { return configDirArgument() }

func (*importConfigs) Run(ctx context.Context, c *console.Console) error {
	dir := configDir(c)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		c.Errorf("Directory not found: %s", dir)
		return console.Exit(1)
	} else if err != nil {
		return failed("reading the directory of the configs", err)
	}
	entries = slices.DeleteFunc(entries, func(e os.DirEntry) bool { return e.IsDir() || filepath.Ext(e.Name()) != ".json" })
	if len(entries) == 0 {
		c.Infof("No .json config found in %s", dir)
		return nil
	}
	tables := newCatalog("", nil)
	imported, skipped := 0, 0
	var refused []string
	for _, entry := range entries {
		text, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			return failed("reading a config", err)
		}
		file, err := readConfigFile(text)
		if err != nil || !file.exported || file.model == "" {
			c.Linef("  skipped %s: not an exported config", entry.Name())
			skipped++
			continue
		}
		table, err := file.tableName(ctx, tables)
		if err != nil {
			return err
		}
		if err := saveConfig(ctx, table, file.route, file.config); err != nil {
			problem, ok := errors.AsType[*configError](err)
			if !ok {
				return err
			}
			c.Linef("  refused %s: %s", entry.Name(), problem.message)
			refused = append(refused, entry.Name())
			continue
		}
		c.Line("  imported " + (&storedConfig{table: table, route: file.route}).label())
		imported++
	}
	summary := fmt.Sprintf("Imported %d config(s)", imported)
	if skipped > 0 {
		summary += fmt.Sprintf(", skipped %d", skipped)
	}
	c.Infof("%s from %s", summary, dir)
	if len(refused) > 0 {
		c.Errorf("Refused %d config(s) that failed validation: %s", len(refused), strings.Join(refused, ", "))
		return console.Exit(1)
	}
	return nil
}

// tableName is the table of an exported config. One from ptah PHP names only
// the model.
func (f *configFile) tableName(ctx context.Context, tables *catalog) (string, error) {
	if f.table != "" {
		return f.table, nil
	}
	table, err := servicesOf(ctx).resolveTable(ctx, tables, f.model)
	return cmp.Or(table, tableOfModel(f.model)), err
}
