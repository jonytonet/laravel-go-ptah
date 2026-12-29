package ptah

import (
	"context"
	"slices"
	"strings"
	"time"

	"go.laravel.com/cache"
	"go.laravel.com/config"
	"go.laravel.com/web"
)

// MenuConfig are the settings of the menu.
type MenuConfig struct {
	// Driver is config, for the items the application declares, or database, for
	// the menus table. PTAH_MENU_DRIVER sets it.
	Driver string
	// Cache keeps the menu of the database for CacheTTL. PTAH_MENU_CACHE and
	// PTAH_MENU_CACHE_TTL, in seconds, set them.
	Cache    bool
	CacheTTL time.Duration
	// MaxDepth is how many levels the menu of the database has.
	// PTAH_MENU_MAX_DEPTH sets it.
	MaxDepth int
	// Personal lets each person reorder the menu and keep favorites.
	// PTAH_MENU_PERSONAL sets it.
	Personal bool
	// Jump shows the search of the menu, from JumpMin links on.
	// PTAH_SIDEBAR_JUMP and PTAH_SIDEBAR_JUMP_MIN set them.
	Jump    bool
	JumpMin int
	// GlobalSearch adds the search of the top bar (Ctrl+K): the links of the
	// menu and the records of the screens with GlobalSearch. PTAH_GLOBAL_SEARCH
	// sets it.
	GlobalSearch bool
}

func menuFrom(env *config.Env) MenuConfig {
	return MenuConfig{
		Driver:       env.String("PTAH_MENU_DRIVER", "config"),
		Cache:        env.Bool("PTAH_MENU_CACHE", true),
		CacheTTL:     time.Duration(max(env.Int("PTAH_MENU_CACHE_TTL", 300), 1)) * time.Second,
		MaxDepth:     env.Int("PTAH_MENU_MAX_DEPTH", 4),
		Personal:     env.Bool("PTAH_MENU_PERSONAL", false),
		Jump:         env.Bool("PTAH_SIDEBAR_JUMP", true),
		JumpMin:      env.Int("PTAH_SIDEBAR_JUMP_MIN", 8),
		GlobalSearch: env.Bool("PTAH_GLOBAL_SEARCH", false),
	}
}

func (p *Ptah) menuInDatabase() bool { return p.cfg.Menus.Driver == "database" }

func (p *Ptah) menuOn() bool { return p.cfg.Menu || p.menuInDatabase() }

// MenuItem is an entry of the menu. Without a URL it is a group.
type MenuItem struct {
	Label, URL string
	// Icon is a Boxicons class, such as "bx bx-cube".
	Icon string
	// NewTab opens the link in another tab.
	NewTab bool
	// Match is the path that marks the link as active, when it is not the URL.
	Match    string
	Children []MenuItem
}

func (item MenuItem) node() object {
	node := object{
		"label": item.Label, "text": item.Label, "icon": firstFilled(item.Icon, "bx bx-circle"), "type": "menuGroup", "target": "_self",
	}
	if item.URL != "" {
		node["url"], node["type"] = item.URL, "menuLink"
	}
	if item.NewTab {
		node["target"] = "_blank"
	}
	if item.Match != "" {
		node["match"] = item.Match
	}
	children := []any{}
	for _, child := range item.Children {
		children = append(children, child.node())
	}
	node["children"] = children
	return node
}

// menuTree is the menu a person sees: the declared items, and the screens with
// a page they may read; or the menu of the database.
func (p *Ptah) menuTree(r *web.Request) ([]any, error) {
	if p.menuInDatabase() {
		return p.databaseMenu(r)
	}
	var linked, visible []*Screen
	for _, s := range p.screens {
		if s.page != "" && !s.hiddenFromMenu {
			linked = append(linked, s)
		}
	}
	if p.cfg.enforced() {
		if err := preloadConfigs(r, linked); err != nil {
			return nil, err
		}
	}
	for _, s := range linked {
		allowed, err := p.can(r, s, Read)
		if err != nil {
			return nil, err
		}
		if allowed {
			visible = append(visible, s)
		}
	}
	return p.declaredMenu(r, visible)
}

func (p *Ptah) declaredMenu(ctx context.Context, visible []*Screen) ([]any, error) {
	tree := []any{}
	for _, item := range p.menu {
		tree = append(tree, item.node())
	}
	linked := map[string]bool{}
	var collect func(nodes []any)
	collect = func(nodes []any) {
		for _, node := range nodes {
			linked[strings.TrimRight(textAt(node, "url"), "/")] = true
			collect(childrenOf(node))
		}
	}
	collect(tree)

	titles, err := menuTitles(ctx, visible)
	if err != nil {
		return nil, err
	}
	for _, s := range visible {
		if !linked[strings.TrimRight(s.page, "/")] {
			tree = append(tree, MenuItem{Label: firstFilled(s.label, titles[s.table], s.key), URL: s.page, Icon: s.icon}.node())
		}
	}
	return tree, nil
}

// menuTitles are the titles in the global config of the tables.
func menuTitles(ctx context.Context, list []*Screen) (map[string]string, error) {
	out, tables := map[string]string{}, []any{}
	for _, s := range list {
		if s.label == "" {
			tables = append(tables, s.table)
		}
	}
	if len(tables) == 0 {
		return out, nil
	}
	in := inList("model", "text", tables, false)
	rows, err := selectRecords(ctx, frag("select model, config ->> 'displayName' as title from crud_configs where "+in.sql+" and route = ''", in.args...))
	for _, row := range rows {
		if title := textAt(row, "title"); !isBlank(title) {
			out[textAt(row, "model")] = title
		}
	}
	return out, err
}

const menuCacheKey = "ptah_menu_tree"

// cachedJSON keeps a value as JSON text, so its numbers come back as they were.
func cachedJSON(ctx context.Context, key string, ttl time.Duration, compute func() (any, error)) (any, error) {
	if text, ok, err := cache.Get[string](ctx, key); ok && err == nil {
		if value, err := decodeJSON([]byte(text)); err == nil {
			return value, nil
		}
	}
	value, err := compute()
	if err != nil {
		return nil, err
	}
	return value, cache.Put(ctx, key, string(encodeJSON(value)), ttl)
}

func (p *Ptah) databaseMenu(ctx context.Context) ([]any, error) {
	read := func() (any, error) {
		rows, err := selectRecords(ctx, frag("select * from menus where deleted_at is null and is_active order by link_order, text"))
		return nestMenu(rows, nil, p.cfg.Menus.MaxDepth), err
	}
	if !p.cfg.Menus.Cache {
		tree, err := read()
		return asList(tree), err
	}
	tree, err := cachedJSON(ctx, menuCacheKey, p.cfg.Menus.CacheTTL, read)
	return asList(tree), err
}

// ClearMenuCache makes a change of the menus table show now.
func ClearMenuCache(ctx context.Context) error { return cache.Forget(ctx, menuCacheKey) }

func nestMenu(rows []Record, parent any, depth int) []any {
	out := []any{}
	if depth <= 0 {
		return out
	}
	for _, row := range rows {
		if row["parent_id"] != parent {
			continue
		}
		node := merged(row, object{"children": nestMenu(rows, row["id"], depth-1), "label": row["text"], "match": nil})
		if url := textAt(row, "url"); url != "" {
			node["match"] = strings.Trim(url, "/")
		}
		for _, field := range []string{"deleted_at", "deleted_by", "created_by", "updated_by"} {
			delete(node, field)
		}
		out = append(out, node)
	}
	return out
}

func menuLabel(node any) string {
	return strings.TrimSpace(firstFilled(textAt(node, "label"), textAt(node, "text")))
}

func childrenOf(node any) []any { return asList(asMap(node)["children"]) }

func switchedOff(node any) bool {
	active := asMap(node)["is_active"]
	return active == false || active == int64(0)
}

// isMenuURL refuses a scheme that runs code, such as javascript.
func isMenuURL(link string) bool {
	link = strings.TrimFunc(strings.NewReplacer("\t", "", "\n", "", "\r", "").Replace(link), func(c rune) bool { return c <= ' ' })
	scheme, _, ok := strings.Cut(link, ":")
	letter := func(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
	if !ok || scheme == "" || !letter(scheme[0]) {
		return true
	}
	if strings.ContainsFunc(scheme, func(c rune) bool {
		return !(c < 128 && letter(byte(c)) || c >= '0' && c <= '9' || strings.ContainsRune("+.-", c))
	}) {
		return true
	}
	return slices.Contains([]string{"http", "https", "mailto", "tel"}, strings.ToLower(scheme))
}

// flatMenu is every link with its path, for the search of the menu.
func flatMenu(nodes []any, trail ...string) []any {
	out := []any{}
	for _, node := range nodes {
		label := menuLabel(node)
		if switchedOff(node) || label == "" {
			continue
		}
		link := strings.TrimSpace(textAt(node, "url"))
		here := append(slices.Clone(trail), label)
		if textAt(node, "type") != "menuGroup" && link != "" && link != "#" && isMenuURL(link) {
			out = append(out, object{
				"label": label, "url": link, "icon": orElse(asMap(node)["icon"], "bx bx-circle"), "target": orElse(asMap(node)["target"], "_self"),
				"breadcrumb": listOf(here), "path": strings.Join(here, " > "), "search": foldText(strings.Join(here, " ")),
			})
		}
		out = append(out, flatMenu(childrenOf(node), here...)...)
	}
	return out
}

var accents = func() *strings.Replacer {
	var pairs []string
	for plain, letters := range map[string]string{
		"a": "áàâãäåÁÀÂÃÄÅ", "e": "éèêëÉÈÊË", "i": "íìîïÍÌÎÏ", "o": "óòôõöÓÒÔÕÖ", "u": "úùûüÚÙÛÜ", "c": "çÇ", "n": "ñÑ", "y": "ýÿÝ", "ae": "æÆ", "ss": "ß",
	} {
		for _, letter := range letters {
			pairs = append(pairs, string(letter), plain)
		}
	}
	return strings.NewReplacer(pairs...)
}()

// foldText is lowercase without accents.
func foldText(text string) string { return strings.ToLower(accents.Replace(text)) }

// slugOf is a text for a URL: words of letters and digits with - between them.
func slugOf(text string) string {
	words := strings.FieldsFunc(foldText(text), func(c rune) bool { return !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9') })
	return strings.Join(words, "-")
}

// pathIs matches a path against a pattern, where * is anything.
func pathIs(pattern, path string) bool {
	pattern, path = strings.Trim(pattern, "/"), strings.Trim(path, "/")
	parts := strings.Split(pattern, "*")
	if len(parts) == 1 {
		return pattern == path
	}
	rest, ok := strings.CutPrefix(path, parts[0])
	if !ok {
		return pattern == path
	}
	for _, part := range parts[1 : len(parts)-1] {
		if _, rest, ok = strings.Cut(rest, part); !ok {
			return false
		}
	}
	return strings.HasSuffix(rest, parts[len(parts)-1])
}

func linkMatches(node any, path string) bool {
	pattern, ok := asMap(node)["match"].(string)
	if !ok {
		pattern = textAt(node, "url")
		if _, rest, absolute := strings.Cut(pattern, "://"); absolute {
			_, pattern, _ = strings.Cut(rest, "/")
		}
		if i := strings.IndexAny(pattern, "?#"); i >= 0 {
			pattern = pattern[:i]
		}
	}
	pattern = strings.Trim(pattern, "/")
	return pattern != "" && (pathIs(pattern, path) || pathIs(pattern+"/*", path))
}

// markActive marks the link of a path, and the groups around it.
func markActive(nodes []any, path string) (found bool) {
	for _, node := range nodes {
		active := false
		if children := childrenOf(node); len(children) > 0 {
			active = markActive(children, path)
			for _, child := range children {
				active = active || linkMatches(child, path)
			}
		} else {
			active = linkMatches(node, path)
		}
		if active {
			asMap(node)["active"] = true
			found = true
		}
	}
	return found
}

func (p *Ptah) showsJump(flat []any) bool {
	nested := slices.ContainsFunc(flat, func(link any) bool { return len(asList(asMap(link)["breadcrumb"])) > 1 })
	return p.cfg.Menus.Jump && len(flat) >= 3 && (len(flat) >= max(p.cfg.Menus.JumpMin, 2) || nested)
}
