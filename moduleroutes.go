package ptah

import (
	"go.laravel.com/routing"
	"go.laravel.com/web"
)

func (p *Ptah) guestRoutes(route *routing.Router) {
	route.Get("/login", p.guestPage("Ptah/Login")).Name("login")
	route.Get("/forgot-password", p.guestPage("Ptah/ForgotPassword")).Name("password.request")
	route.Get("/reset-password/{token}", p.guestPage("Ptah/ResetPassword")).Name("password.reset")
	route.Get("/two-factor-challenge", p.guestPage("Ptah/TwoFactor")).Name("two-factor.challenge")
	route.Post("/logout", p.logoutPage).Name("logout")
	route.Prefix("/ptah/api/auth").Group(func(route *routing.Router) {
		route.Get("/config", p.showAuthConfig)
		route.Post("/login", p.login)
		route.Post("/two-factor", p.challenge)
		route.Post("/two-factor/email", p.resendCode)
		route.Post("/forgot-password", p.forgotPassword)
		route.Post("/reset-password", p.resetPassword)
		route.Post("/logout", p.logout)
	})
}

func (p *Ptah) profileRoutes(route *routing.Router) {
	route.Get("/profile", p.profilePage)
	if p.auth.Dashboard == "" {
		route.Get("/dashboard", p.dashboardPage)
	}
	route.Post("/ptah/appearance/theme-mode", p.updateThemeMode)
	route.Prefix("/ptah/api/auth").Group(func(route *routing.Router) {
		route.Get("/profile", p.showProfile)
		route.Put("/profile", p.own(p.updateProfile, nothingElse))
		route.Put("/password", p.own(p.updatePassword, nothingElse))
		route.Post("/photo", p.uploadPhoto)
		route.Delete("/photo", p.removePhoto)
		route.Put("/appearance", p.updateAppearance)
		route.Post("/two-factor/totp", p.own(p.startTOTP, noSetup))
		route.Post("/two-factor/totp/confirm", p.own(p.confirmTOTP, p.setupStarted))
		route.Post("/two-factor/email-method", p.own(p.useEmailCodes, nothingElse))
		route.Post("/two-factor/disable", p.own(p.disableTwoFactor, nothingElse))
		route.Post("/two-factor/recovery-codes", p.own(p.showRecoveryCodes, noCodes))
		route.Get("/sessions", p.listSessions)
		route.Delete("/sessions", p.own(p.endOtherSessions, p.theSessions))
		route.Delete("/sessions/{session}", p.own(p.endSession, p.theSessions))
	})
}

// moduleRoutes are the routes of what is on, all of them behind the login.
func (p *Ptah) moduleRoutes(route *routing.Router) {
	if p.accounts != nil {
		p.profileRoutes(route)
	}
	for _, path := range p.screenPages() {
		route.Get(path, p.screenPage)
	}
	structure := func(r *web.Request) (bool, error) { return p.canManageStructure(r) }
	master := func(r *web.Request) (bool, error) { return p.isMaster(r) }

	route.Get("/ptah/exports", p.exportsPanel)
	route.Get("/ptah/api/me", p.showMe)
	route.Get("/ptah/api/menu", p.showMenu)
	route.Get(globalSearchPath, p.showGlobalSearch)
	route.Put(personalMenuPath, p.updatePersonalMenu)
	route.Get("/ptah/api/dashboard", p.showDashboard)
	if p.hasPanels() {
		route.Get("/ptah/api/panels/{screen}", p.showPanel)
		route.Post("/ptah/api/panels/{screen}/run", p.runPanel)
		route.Get("/ptah/api/panels/{screen}/cards/{card}", p.showPanelCard)
		route.Post("/ptah/api/panels/{screen}/cards/{card}/run", p.runPanelCard)
	}
	route.Get("/ptah/api/notifications", p.showNotifications)
	route.Post("/ptah/api/notifications/read-all", p.readNotifications)
	route.Post("/ptah/api/notifications/{id}/open", p.openNotification)
	route.Post("/ptah/api/notifications/{id}/dismiss", p.dismissNotification)

	route.Get("/ptah-settings", p.adminPage("Settings", "settings_title", structure))
	route.Get("/ptah/api/admin/settings", p.showSettings)
	route.Put("/ptah/api/admin/settings", p.saveSettings)
	route.Post("/ptah/api/admin/settings/{key}/reset", p.resetSetting)

	if p.cfg.companyOn() {
		route.Get("/ptah-companies", p.adminPage("Companies", "navbar_admin_company", structure))
		route.Get("/ptah/api/admin/company-switcher", p.companySwitcher)
		route.Post("/ptah/api/admin/company-switcher", p.switchCompany)
		route.Prefix("/ptah/api/admin/companies").Group(func(route *routing.Router) {
			route.Get("/", p.manages(p.listCompanies))
			route.Post("/", p.manages(p.createCompany))
			route.Get("/{id}", p.manages(p.showCompany))
			route.Put("/{id}", p.manages(p.updateCompany))
			route.Delete("/{id}", p.manages(p.deleteCompany))
			route.Post("/{id}/logo", p.manages(p.uploadLogo))
			route.Delete("/{id}/logo", p.manages(p.removeLogo))
		})
	}
	if p.cfg.AI.Enabled {
		p.aiRoutes(route)
	}
	if p.menuOn() {
		route.Get("/ptah-menu", p.adminPage("Menu", "navbar_admin_menu", structure))
		route.Prefix("/ptah/api/admin/menu").Group(func(route *routing.Router) {
			route.Get("/", p.managesMenu(p.listMenu))
			route.Post("/", p.managesMenu(p.createMenuItem))
			route.Get("/{id}", p.managesMenu(p.showMenuItem))
			route.Put("/{id}", p.managesMenu(p.updateMenuItem))
			route.Delete("/{id}", p.managesMenu(p.deleteMenuItem))
			route.Post("/{id}/toggle", p.managesMenu(p.toggleMenuItem))
		})
	}
	if !p.cfg.Permissions {
		return
	}
	if p.impersonationOn() {
		// Not only for a MASTER: the object opens it too, and the way back runs as
		// the person who was entered.
		route.Post(impersonationPath, p.startImpersonation)
		route.Post(impersonationPath+"/stop", p.stopImpersonation)
	}
	for path, page := range map[string][2]string{
		"/ptah-departments": {"Departments", "navbar_admin_departments"}, "/ptah-roles": {"Roles", "navbar_admin_roles"},
		"/ptah-pages": {"Pages", "navbar_admin_pages"}, "/ptah-permission-guide": {"PermissionGuide", "navbar_admin_guide"},
	} {
		route.Get(path, p.adminPage(page[0], page[1], master))
	}
	route.Prefix("/ptah/api/admin").Middleware(web.MiddlewareFunc(requireMaster)).Group(func(route *routing.Router) {
		route.Get("/departments", p.listDepartments)
		route.Post("/departments", p.createDepartment)
		route.Get("/departments/{id}", p.showDepartment)
		route.Put("/departments/{id}", p.updateDepartment)
		route.Delete("/departments/{id}", p.deleteDepartment)
		route.Get("/roles", p.listRoles)
		route.Post("/roles", p.createRole)
		route.Get("/roles/{id}", p.showRole)
		route.Put("/roles/{id}", p.updateRole)
		route.Delete("/roles/{id}", p.deleteRole)
		route.Get("/roles/{id}/permissions", p.showGrants)
		route.Put("/roles/{id}/permissions", p.saveGrants)
		route.Get("/pages", p.listPages)
		route.Post("/pages", p.createPage)
		route.Put("/pages/{id}", p.updatePage)
		route.Delete("/pages/{id}", p.deletePage)
		route.Get("/pages/{page}/objects", p.listObjects)
		route.Post("/pages/{page}/objects", p.createObject)
		route.Put("/pages/{page}/objects/{object}", p.updateObject)
		route.Delete("/pages/{page}/objects/{object}", p.deleteObject)
		route.Get("/permission-guide", p.permissionGuide)
		if p.accounts == nil {
			return
		}
		route.Get("/access/users", p.listUsers)
		route.Post("/access/users", p.createUser)
		route.Get("/access/users/{id}", p.showUser)
		route.Put("/access/users/{id}", p.updateUser)
		route.Post("/access/users/{id}/password-link", p.emailPasswordLink)
		route.Get("/access/users/{id}/roles", p.showUserRoles)
		route.Post("/access/users/{id}/roles", p.addUserRole)
		route.Delete("/access/users/{id}/roles/{binding}", p.removeUserRole)
		route.Get("/access/audit", p.listAudit)
	})
	if p.accounts != nil {
		route.Get("/ptah-users-acl", p.adminPage("Users", "navbar_admin_users", master))
		route.Get("/ptah-audit", p.adminPage("Audit", "navbar_admin_audit", master))
	}
}
