package ptah

import (
	"context"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.laravel.com/auth"
	"go.laravel.com/cache"
	"go.laravel.com/web"
)

// The menu of each person: the order of the items, the favorites, and folders
// of favorites. It is a layer over the menu, so an item that leaves the menu
// leaves the layer too.

const (
	personalMenuPath = "/ptah/menu/personal"
	personalMenuKey  = "menu.personal"
	menuRoot         = "_root"
	maxFavorites     = 40
	maxFolders       = 12
)

type menuFolder struct {
	name  string
	items []string
}

type personalMenu struct {
	order     map[string][]string
	favorites []string
	folders   map[string]menuFolder
}

func (m personalMenu) empty() bool {
	return len(m.order) == 0 && len(m.favorites) == 0 && len(m.folders) == 0
}

func (m personalMenu) payload() object {
	order, folders := object{}, object{}
	for parent, keys := range m.order {
		order[parent] = listOf(keys)
	}
	for id, folder := range m.folders {
		folders[id] = object{"name": folder.name, "items": listOf(folder.items)}
	}
	return object{"order": order, "favorites": listOf(m.favorites), "folders": folders}
}

func textsIn(list any) []string {
	var out []string
	for _, item := range asList(list) {
		if text, ok := item.(string); ok {
			out = append(out, text)
		}
	}
	return out
}

func personalMenuOf(raw any) personalMenu {
	m := personalMenu{order: map[string][]string{}, folders: map[string]menuFolder{}, favorites: textsIn(at(raw, "favorites"))}
	for parent, keys := range asMap(at(raw, "order")) {
		if asList(keys) != nil {
			m.order[parent] = textsIn(keys)
		}
	}
	for id, folder := range asMap(at(raw, "folders")) {
		if asMap(folder) != nil {
			m.folders[id] = menuFolder{plainText(asMap(folder), "name"), textsIn(at(folder, "items"))}
		}
	}
	return m
}

func menuKey(node any) string {
	if id := scalarText(asMap(node)["id"]); id != "" {
		return "m" + id
	}
	if link := strings.TrimSpace(textAt(node, "url")); link != "" && link != "#" {
		return "u:" + link
	}
	return "g:" + menuLabel(node)
}

// keyedMenu is a copy of the tree with the key of each item.
func keyedMenu(nodes []any) []any {
	out := []any{}
	for _, node := range nodes {
		if asMap(node) != nil {
			out = append(out, merged(asMap(node), object{"ptah_key": menuKey(node), "children": keyedMenu(childrenOf(node))}))
		}
	}
	return out
}

func menuLinks(nodes []any) map[string]any {
	out := map[string]any{}
	var collect func(nodes []any)
	collect = func(nodes []any) {
		for _, node := range nodes {
			if switchedOff(node) {
				continue
			}
			if children := childrenOf(node); len(children) > 0 {
				collect(children)
				continue
			}
			link, key := strings.TrimSpace(textAt(node, "url")), textAt(node, "ptah_key")
			if _, known := out[key]; !known && link != "" && link != "#" {
				out[key] = node
			}
		}
	}
	collect(nodes)
	return out
}

func (m personalMenu) reorder(nodes []any, parent string) []any {
	for _, node := range nodes {
		if children := childrenOf(node); len(children) > 0 {
			asMap(node)["children"] = m.reorder(children, textAt(node, "ptah_key"))
		}
	}
	mine := m.order[parent]
	rank := func(node any) int {
		if i := slices.Index(mine, textAt(node, "ptah_key")); i >= 0 {
			return i
		}
		return len(mine)
	}
	slices.SortStableFunc(nodes, func(a, b any) int { return rank(a) - rank(b) })
	return nodes
}

// apply returns the menu as the person ordered it, and their favorites.
func (m personalMenu) apply(tree []any) (nodes, favorites []any) {
	nodes, favorites = m.reorder(keyedMenu(tree), menuRoot), []any{}
	links := menuLinks(nodes)
	for _, entry := range m.favorites {
		if key, ok := strings.CutPrefix(entry, "l:"); ok {
			if node := links[key]; node != nil {
				favorites = append(favorites, object{"type": "link", "key": key, "node": node})
			}
			continue
		}
		id := entry[min(len(entry), 2):]
		folder, ok := m.folders[id]
		if !ok {
			continue
		}
		items := []any{}
		for _, key := range folder.items {
			if node := links[key]; node != nil {
				items = append(items, node)
			}
		}
		favorites = append(favorites, object{"type": "folder", "key": id, "name": folder.name, "items": items})
	}
	return nodes, favorites
}

var (
	folderID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,24}$`)
	htmlTag  = regexp.MustCompile(`<[^>]*>?`)
)

func unique(list []string, keep func(text string) bool) []string {
	var out []string
	for _, text := range list {
		if keep(text) && !slices.Contains(out, text) {
			out = append(out, text)
		}
	}
	return out
}

// cleanPersonalMenu keeps of a request only what exists in the menu.
func cleanPersonalMenu(raw map[string]any, tree []any) personalMenu {
	tree = keyedMenu(tree)
	siblings := map[string][]string{}
	var collect func(nodes []any, parent string)
	collect = func(nodes []any, parent string) {
		for _, node := range nodes {
			key := textAt(node, "ptah_key")
			siblings[parent] = append(siblings[parent], key)
			collect(childrenOf(node), key)
		}
	}
	collect(tree, menuRoot)
	links := menuLinks(tree)
	isLink := func(key string) bool { return links[key] != nil }

	given, out := personalMenuOf(raw), personalMenu{order: map[string][]string{}, folders: map[string]menuFolder{}}
	for parent, keys := range given.order {
		known := siblings[parent]
		keys = unique(keys, func(key string) bool { return slices.Contains(known, key) })
		// The order the menu already has is not a choice.
		if len(keys) > 0 && !slices.Equal(keys, known[:len(keys)]) {
			out.order[parent] = keys
		}
	}
	inFolder := map[string]bool{}
	for _, id := range storedKeys(given.folders) {
		folder := given.folders[id]
		// A folder exists while it is a favorite.
		if len(out.folders) >= maxFolders || !folderID.MatchString(id) || !slices.Contains(given.favorites, "f:"+id) {
			continue
		}
		name := []rune(firstFilled(strings.TrimSpace(htmlTag.ReplaceAllString(folder.name, "")), "Pasta"))
		items := unique(folder.items, isLink)
		items = items[:min(len(items), maxFavorites)]
		for _, key := range items {
			inFolder[key] = true
		}
		out.folders[id] = menuFolder{string(name[:min(len(name), 40)]), items}
	}
	out.favorites = unique(given.favorites, func(entry string) bool {
		if key, ok := strings.CutPrefix(entry, "l:"); ok {
			return isLink(key) && !inFolder[key]
		}
		id, ok := strings.CutPrefix(entry, "f:")
		_, known := out.folders[id]
		return ok && known
	})
	out.favorites = out.favorites[:min(len(out.favorites), maxFavorites+maxFolders)]
	return out
}

func personalMenuCache(user int64) string {
	return "ptah_menu_personal_" + strconv.FormatInt(user, 10)
}

func loadPersonalMenu(ctx context.Context, user int64) (personalMenu, error) {
	raw, err := cachedJSON(ctx, personalMenuCache(user), time.Hour, func() (any, error) { return preference(ctx, user, personalMenuKey) })
	return personalMenuOf(raw), err
}

// preference is a value of user_preferences.
func preference(ctx context.Context, user int64, key string) (any, error) {
	row, err := firstRecord(ctx, frag("select value from user_preferences where user_id = ? and key = ?", user, key))
	if err != nil {
		return nil, err
	}
	if text, ok := row["value"].(string); ok {
		value, _ := decodeJSON([]byte(text))
		return value, nil
	}
	return row["value"], nil
}

func savePreference(ctx context.Context, user int64, key, group string, value any) error {
	_, err := execute(ctx, frag(`insert into user_preferences (user_id, key, value, "group", created_at, updated_at)
		values (?, ?, ?::json, ?, current_timestamp, current_timestamp)
		on conflict (user_id, key) do update set value = excluded.value, "group" = excluded."group", updated_at = excluded.updated_at`,
		user, key, string(encodeJSON(value)), group))
	return err
}

func (p *Ptah) updatePersonalMenu(r *web.Request) *web.Response {
	user, known := userKey(auth.ID(r))
	if !p.cfg.Menus.Personal || !known {
		return web.Fail(notFound())
	}
	tree, err := p.menuTree(r)
	if err != nil {
		return web.Fail(err)
	}
	mine := cleanPersonalMenu(requestBody(r), tree)
	if err := savePreference(r, user, personalMenuKey, "menu", mine.payload()); err != nil {
		return web.Fail(err)
	}
	if err := cache.Forget(r, personalMenuCache(user)); err != nil {
		return web.Fail(err)
	}
	return respond(object{"data": mine.payload()})
}
