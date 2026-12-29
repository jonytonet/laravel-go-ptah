package ptah

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

// Screen is a CRUD screen the application registered. Only registered screens
// exist for the API: a client names a key, never a table.
//
//	ptah.NewScreen("products", "products").Page("/products").Icon("bx bx-cube")
type Screen struct {
	key, table  string
	page        string
	label, icon string
	component   string
	panel       *Panel
	// configRoute is nil until ConfigRoute is called: an empty route is the
	// global config, which is not the same as the default.
	configRoute         *string
	hiddenFromMenu      bool
	globalSearch        bool
	history             bool
	attachments         bool
	hidden              []string
	passwordWithoutHash []string
	locked              []lockedFilter
	gate                Gate
	hooks               *Hooks
	// defaults is the JSON of the config of DefaultConfig.
	defaults string
}

// lockedFilter is a column = value in every query and every write. Only the
// engine sets one, for the detail screens of a record.
type lockedFilter struct{ column, value string }

// NewScreen returns a screen of table, which the API and the pages call key.
func NewScreen(key, table string) *Screen { return &Screen{key: key, table: table} }

// Page gives the screen a page at path, and an entry in the menu.
func (s *Screen) Page(path string) *Screen { s.page = path; return s }

// Label sets the text in the menu. The default is the title of the config.
func (s *Screen) Label(label string) *Screen { s.label = label; return s }

// Icon sets the icon in the menu, such as "bx bx-cube".
func (s *Screen) Icon(icon string) *Screen { s.icon = icon; return s }

// HideFromMenu keeps the page and takes it out of the menu.
func (s *Screen) HideFromMenu() *Screen { s.hiddenFromMenu = true; return s }

// GlobalSearch puts the records of the screen in the search of the top bar
// (Ctrl+K), when Config.Menus.GlobalSearch is on. The screen needs a Page.
func (s *Screen) GlobalSearch() *Screen { s.globalSearch = true; return s }

// Component sets the Inertia page that draws the screen, instead of Ptah/Crud.
func (s *Screen) Component(name string) *Screen { s.component = strings.TrimSpace(name); return s }

// ConfigRoute sets which config the screen reads (crud_configs.route), so two
// screens of one table can have different columns. The default is the key.
func (s *Screen) ConfigRoute(route string) *Screen {
	route = strings.Trim(route, "/")
	s.configRoute = &route
	return s
}

// History records who changed what in the table, from any screen.
func (s *Screen) History() *Screen { s.history = true; return s }

// Attachments accepts files attached to the records of the table.
func (s *Screen) Attachments() *Screen { s.attachments = true; return s }

// Hidden names columns that never leave the server, in any screen of the
// table. In a form they open empty, and saving them empty keeps the value.
// Passwords, remember_token, and the two_factor columns are always hidden.
func (s *Screen) Hidden(columns ...string) *Screen { s.hidden = append(s.hidden, columns...); return s }

// PasswordWithoutHash gives the hooks a password field as it was typed. Without
// a hook that encrypts it, the value is stored as it came.
func (s *Screen) PasswordWithoutHash(field string) *Screen {
	s.passwordWithoutHash = append(s.passwordWithoutHash, field)
	return s
}

// Gate sets who may do what in this screen, instead of the gate of the package.
func (s *Screen) Gate(gate Gate) *Screen { s.gate = gate; return s }

// Hooks sets the functions that run around the writes of the screen.
func (s *Screen) Hooks(hooks Hooks) *Screen { s.hooks = &hooks; return s }

// DefaultConfig is the config of the screen while crud_configs has none for it,
// with the keys of the config editor. It is how a plugin brings a screen that is
// ready to use. What somebody saves in the editor replaces it.
func (s *Screen) DefaultConfig(config map[string]any) *Screen {
	s.defaults = string(encodeJSON(config))
	return s
}

// orDefault is the stored config, or the default one.
func (s *Screen) orDefault(stored map[string]any) (map[string]any, error) {
	if stored != nil {
		return stored, nil
	}
	return parsedConfig(s.defaults)
}

// ScreenKeys are the keys of the registered screens.
func ScreenKeys(ctx context.Context) []string {
	list := servicesOf(ctx).screens
	keys := make([]string, 0, len(list))
	for _, s := range list {
		keys = append(keys, s.key)
	}
	return keys
}

func (s *Screen) route() string {
	if s.configRoute != nil {
		return *s.configRoute
	}
	return s.key
}

// screens is the registry of an application.
type screens []*Screen

func (list screens) validate() error {
	seen := map[string]bool{}
	for _, s := range list {
		switch {
		case s == nil:
			return fmt.Errorf("ptah: a registered screen is nil")
		case s.key == "" || strings.Contains(s.key, "/"):
			return fmt.Errorf("ptah: the screen key %q must be a single path segment", s.key)
		case strings.Contains(s.key, ".."):
			// parent..id.index names the detail screen of a record.
			return fmt.Errorf("ptah: the screen key %q cannot contain \"..\"", s.key)
		case !isPlain(s.table):
			return fmt.Errorf("ptah: the screen %q has an invalid table name %q", s.key, s.table)
		case seen[s.key]:
			return fmt.Errorf("ptah: the screen %q is registered twice", s.key)
		}
		if config, err := parsedConfig(s.defaults); err != nil {
			return fmt.Errorf("ptah: the default config of the screen %q: %w", s.key, err)
		} else if problem, _ := checkConfig(config, func(string) (bool, error) { return true, nil }); problem != nil {
			return fmt.Errorf("ptah: the default config of the screen %q: %w", s.key, problem)
		}
		seen[s.key] = true
	}
	return nil
}

func (list screens) first(match func(*Screen) bool) *Screen {
	if i := slices.IndexFunc(list, match); i >= 0 {
		return list[i]
	}
	return nil
}

func (list screens) find(key string) *Screen {
	return list.first(func(s *Screen) bool { return s.key == key })
}

func (list screens) byPage(path string) *Screen {
	return list.first(func(s *Screen) bool { return s.page != "" && s.page == path })
}

func (list screens) byTable(table string) *Screen {
	return list.first(func(s *Screen) bool { return s.table == table })
}

// recordsHistory and hasAttachments hold for the table: one screen that asks
// is enough.
func (list screens) recordsHistory(table string) bool {
	return list.first(func(s *Screen) bool { return s.table == table && s.history }) != nil
}

func (list screens) hasAttachments(table string) bool {
	return list.first(func(s *Screen) bool { return s.table == table && s.attachments }) != nil
}

func (list screens) hiddenColumns(table string) []string {
	var out []string
	for _, s := range list {
		if s.table != table {
			continue
		}
		for _, column := range s.hidden {
			if !slices.Contains(out, column) {
				out = append(out, column)
			}
		}
	}
	return out
}
