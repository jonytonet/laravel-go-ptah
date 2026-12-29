package ptah

import (
	"slices"

	"go.laravel.com/auth"
	"go.laravel.com/config"
	"go.laravel.com/inertia"
	"go.laravel.com/web"
)

// What is around the pages: the menu, who is logged in, and the top bar. A page
// receives all of it as the ptah prop, so nothing blinks while it loads.

func (p *Ptah) menuPayload(r *web.Request, path string) (object, error) {
	tree, err := p.menuTree(r)
	if err != nil {
		return nil, err
	}
	user, known := userKey(auth.ID(r))
	personal := object{"enabled": false, "url": nil, "favorites": []any{}, "layer": nil}
	flat := flatMenu(tree)
	var mine personalMenu
	if p.cfg.Menus.Personal && known {
		if mine, err = loadPersonalMenu(r, user); err != nil {
			return nil, err
		}
		personal["enabled"], personal["url"], personal["layer"] = true, personalMenuPath, mine.payload()
	}
	data, favorites := mine.apply(tree)
	personal["favorites"] = favorites
	if path != "" {
		markActive(data, path)
	}
	extras, err := p.shellExtras(r, known)
	logo, dark := p.cfg.Brand.logos()
	out := object{
		"data": data, "flat": flat, "personal": personal, "jump": p.showsJump(flat),
		"brand": object{"name": config.From(r).App.Name, "logo": logo, "logo_dark": dark}, "shell": extras,
	}
	if p.cfg.Menus.GlobalSearch && known {
		out["search"] = object{"url": globalSearchPath}
	}
	return out, err
}

// shellExtras says what else the bars show to this person.
func (p *Ptah) shellExtras(r *web.Request, logged bool) (object, error) {
	manages, err := p.canManageStructure(r)
	if err != nil {
		return nil, err
	}
	master, err := p.isMaster(r)
	if err != nil {
		return nil, err
	}
	manages, master = manages && logged, master && logged
	aiAdmin := false
	if logged && p.cfg.AI.Enabled {
		if aiAdmin, err = p.canManageAI(r); err != nil {
			return nil, err
		}
	}
	admin := []any{}
	for _, link := range []struct {
		url, label, icon string
		allowed          bool
	}{
		{"/ptah-companies", "navbar_admin_company", "bx bx-buildings", manages && p.cfg.companyOn()},
		{"/ptah-departments", "navbar_admin_departments", "bx bx-sitemap", master},
		{"/ptah-roles", "navbar_admin_roles", "bx bx-shield-quarter", master},
		{"/ptah-pages", "navbar_admin_pages", "bx bx-layer", master},
		{"/ptah-users-acl", "navbar_admin_users", "bx bx-group", master && p.accounts != nil},
		{"/ptah-audit", "navbar_admin_audit", "bx bx-history", master && p.accounts != nil},
		{"/ptah-permission-guide", "navbar_admin_guide", "bx bx-book-open", master},
		{"/ptah-menu", "navbar_admin_menu", "bx bx-menu", manages && p.menuOn()},
		{"/ptah-settings", "settings_title", "bx bx-cog", manages && len(p.settings) > 0},
		{"/ptah-ai/models", "navbar_admin_ai_models", "bx bx-bot", aiAdmin},
	} {
		if link.allowed {
			admin = append(admin, object{"label": p.t(link.label), "url": link.url, "icon": link.icon})
		}
	}
	bell := p.cfg.Notifications
	live := logged && bell.Enabled && !bell.bellHidden()
	return object{
		"company_switcher": logged && p.cfg.companyOn(), "notifications": live, "static_bell": logged && !live && bell.Bell == "",
		"ai_chat": logged && p.cfg.AI.Enabled, "admin": admin,
	}, nil
}

func (p *Ptah) mePayload(r *web.Request) (object, error) {
	keys := []any{}
	for _, s := range p.screens {
		keys = append(keys, s.key)
	}
	out := object{"user": nil, "company_id": nil, "locale": p.locale, "screens": keys}
	user, known := userKey(auth.ID(r))
	if !known {
		return out, nil
	}
	company, err := p.currentCompany(r)
	if err != nil {
		return nil, err
	}
	if company > 0 {
		out["company_id"] = company
	}
	if by := ImpersonatorOf(r); by != nil {
		out["impersonation"] = object{"by": by.Name, "url": impersonationPath + "/stop"}
	}
	row, err := firstRecord(r, frag("select * from users where id = ?", user))
	out["user"] = object{"id": user, "name": textAt(row, "name"), "email": textAt(row, "email"), "photo_url": p.photoURL(r, row)}
	return out, err
}

func (p *Ptah) showMenu(r *web.Request) *web.Response { return sendAdmin(p.menuPayload(r, "")) }

func (p *Ptah) showMe(r *web.Request) *web.Response { return sendAdmin(p.mePayload(r)) }

func (p *Ptah) home() string { return p.auth.Home }

// LayoutProps is the ptah prop of a page of the application that uses the
// layout of the package:
//
//	return inertia.Render("Reports", inertia.Props{"ptah": props})
func LayoutProps(r *web.Request) (any, error) { return servicesOf(r).layoutProps(r) }

func (p *Ptah) layoutProps(r *web.Request) (object, error) {
	out := object{
		"boot": nil, "api": "/ptah/api", "brand": config.From(r).App.Name, "locale": p.locale, "home": p.home(),
		"profile": nil, "logout": p.accounts != nil, "theme_mode": nil,
	}
	if p.accounts != nil {
		out["profile"], out["theme_mode"] = "/profile", "/ptah/appearance/theme-mode"
	}
	// A visit of Inertia keeps the layout, which already has the rest.
	if r.Header.Get("X-Inertia") != "" {
		return out, nil
	}
	boot := object{"switcher": nil}
	if auth.ID(r) != "" && p.cfg.companyOn() {
		if _, err := p.chooseCompany(r); err != nil {
			return nil, err
		}
		switcher, err := p.switcherPayload(r)
		if err != nil {
			return nil, err
		}
		boot["switcher"] = switcher
	}
	menu, err := p.menuPayload(r, r.URL.Path)
	if err != nil {
		return nil, err
	}
	me, err := p.mePayload(r)
	boot["menu"], boot["me"], out["boot"] = menu, me, boot
	return out, err
}

// page draws an Inertia page inside the layout.
func (p *Ptah) page(r *web.Request, component string, props object) *web.Response {
	layout, err := p.layoutProps(r)
	if err != nil {
		return web.Fail(err)
	}
	return p.barePage(component, merged(props, object{"ptah": layout}))
}

func (p *Ptah) barePage(component string, props object) *web.Response {
	out := inertia.Props{"locale": p.locale}
	for key, value := range props {
		out[key] = sentAsIs{value}
	}
	return inertia.Render(component, out)
}

// sentAsIs is a prop in the JSON of the API, which has types of its own.
type sentAsIs struct{ value any }

func (s sentAsIs) MarshalJSON() ([]byte, error) { return encodeJSON(s.value), nil }

func (p *Ptah) screenPage(r *web.Request) *web.Response {
	s := p.screens.byPage(r.URL.Path)
	if s == nil {
		return web.Fail(notFound())
	}
	if err := p.authorize(r, s, Read); err != nil {
		return web.Fail(err)
	}
	cfg, err := loadConfig(r, p.screens, s)
	if err != nil {
		return web.Fail(err)
	}
	title := s.key
	if cfg != nil {
		title = cfg.title
	}
	return p.page(r, firstFilled(s.component, "Ptah/Crud"), object{"screen": s.key, "title": title})
}

func (p *Ptah) exportsPanel(r *web.Request) *web.Response {
	return p.page(r, "Ptah/Exports", object{"title": p.t("exports_panel_title")})
}

// adminPage is a page of the modules, for who may use it.
func (p *Ptah) adminPage(component, title string, allowed func(r *web.Request) (bool, error)) web.Handler {
	return func(r *web.Request) *web.Response {
		ok, err := allowed(r)
		if err == nil && !ok {
			err = denied()
		}
		if err != nil {
			return web.Fail(err)
		}
		return p.page(r, "Ptah/Admin/"+component, object{"title": p.t(title)})
	}
}

// screenPages are the pages of the screens, each path once.
func (p *Ptah) screenPages() []string {
	var out []string
	for _, s := range p.screens {
		if s.page != "" && !slices.Contains(out, s.page) {
			out = append(out, s.page)
		}
	}
	return out
}
