package ptah

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.laravel.com/console"
)

const kitPackage = "@ptah-ui/kit"

// installCommand prepares a new application, or updates the files of an old
// one. Running it again changes nothing.
type installCommand struct {
	stack, uiPath          string
	noAuth, skipNPM, force bool
}

func (*installCommand) Name() string        { return "ptah:install" }
func (*installCommand) Description() string { return "Prepare the application for ptah" }

func (i *installCommand) Flags(flags *flag.FlagSet) {
	flags.StringVar(&i.stack, "stack", "", "react or vue; the default is what the application uses")
	flags.StringVar(&i.uiPath, "ui-path", "", "Use "+kitPackage+" from a local `folder`, instead of npm")
	flags.BoolVar(&i.noAuth, "no-auth", false, "Leave the login of ptah out")
	flags.BoolVar(&i.skipNPM, "skip-npm", false, "Only change package.json, without running npm")
	flags.BoolVar(&i.force, "force", false, "Replace the pages the developer changed")
}

func (i *installCommand) Run(ctx context.Context, c *console.Console) error {
	p, err := projectOf(ctx, c, i.force)
	if err != nil {
		return err
	}
	stack := strings.ToLower(firstFilled(i.stack, p.stack()))
	if stack != "react" && stack != "vue" {
		return console.Usagef("the stack %q does not exist: use react or vue", stack)
	}
	withAuth := !i.noAuth && p.hasUsers()
	if !i.noAuth && !withAuth {
		c.Warn("There is no type User in models/user.go: the login of ptah stays off. Turn it on with ptah.Auth[YourUser](...).")
	}

	steps := []func() error{
		func() error { return p.registerPackage(withAuth) },
		p.wireErrors,
		p.rootView,
		p.errorViews,
	}
	if stack == "vue" {
		steps = append(steps, p.vueFrontend)
	}
	steps = append(steps,
		func() error { return p.installPages(stack, withAuth) },
		p.environment,
		func() error { return p.dependencies(ctx, stack, i.uiPath, i.skipNPM) },
	)
	for _, step := range steps {
		if err := step(); err != nil {
			return err
		}
	}

	next := "laravel migrate\nlaravel ptah:forge Product --fields=\"name:string,price:decimal(10,2)\"\nlaravel migrate\nnpm run build\n\nThen start the server and open /products."
	if withAuth {
		next += " The login is in /login, and the profile in /profile."
		next += "\n\nThe first user, an administrator, comes with the permissions module:\nlaravel ptah:module permissions\nlaravel migrate\nlaravel ptah:seed-defaults"
	} else {
		next += " The screens need a login: the application must have its own."
	}
	c.Note("Next steps", next)
	return nil
}

// registerPackage writes the package that registers ptah, and lists it in
// bootstrap/app.go.
func (p *project) registerPackage(withAuth bool) error {
	if p.exists(screensFile) {
		p.console.Infof("%s exists.", screensFile)
	} else {
		source, err := p.screenList(withAuth)
		if err != nil {
			return err
		}
		if err := p.write(screensFile, source); err != nil {
			return err
		}
		p.console.Successf("Created %s.", screensFile)
	}
	return p.wirePackage()
}

const (
	bootstrapFile = "bootstrap/app.go"
	packageCall   = "screens.Package()"
)

func literalKey(list *ast.CompositeLit, name string) *ast.KeyValueExpr {
	for _, item := range list.Elts {
		if pair, ok := item.(*ast.KeyValueExpr); ok {
			if key, ok := pair.Key.(*ast.Ident); ok && key.Name == name {
				return pair
			}
		}
	}
	return nil
}

// wirePackage lists screens.Package() in Options.Packages, in place of the
// ptah.New() that made this command available.
func (p *project) wirePackage() error {
	f, err := p.open(bootstrapFile)
	if err != nil {
		return err
	}
	if strings.Contains(f.source, packageCall) {
		p.console.Infof("%s lists the screens.", bootstrapFile)
		return nil
	}
	options := f.literalOf(f.tree, "laravel.Options")
	if options == nil {
		p.console.Warnf("There is no laravel.Options in %s. Add %s to its Packages.", bootstrapFile, packageCall)
		return nil
	}
	var list *ast.CompositeLit
	if packages := literalKey(options, "Packages"); packages != nil {
		if list, _ = packages.Value.(*ast.CompositeLit); list == nil {
			p.console.Warnf("%s does not list its Packages there. Add %s to them.", bootstrapFile, packageCall)
			return nil
		}
	}
	uses := func(root ast.Node) (n int) {
		ast.Inspect(root, func(node ast.Node) bool {
			if selector, ok := node.(*ast.SelectorExpr); ok {
				if name, ok := selector.X.(*ast.Ident); ok && name.Name == "ptah" {
					n++
				}
			}
			return true
		})
		return n
	}
	switch {
	case list == nil:
		f.addToLiteral(options, "Packages: []laravel.Package{"+packageCall+"}")
	default:
		at := slices.IndexFunc(list.Elts, func(item ast.Expr) bool { return uses(item) > 0 })
		if at < 0 {
			f.addToLiteral(list, packageCall)
			break
		}
		if f.text(list.Elts[at]) != "ptah.New()" {
			p.console.Warnf("%s configures ptah itself. Move that to Package in %s, and list %s in its place.", bootstrapFile, screensFile, packageCall)
			return nil
		}
		f.replace(list.Elts[at].Pos(), list.Elts[at].End(), packageCall)
		if uses(f.tree) == 1 {
			for _, spec := range f.tree.Imports {
				if importPath(spec) == packagePath {
					f.removeLine(spec)
				}
			}
		}
	}
	f.addImport(p.module + "/screens")
	if err := f.save(); err != nil {
		return err
	}
	p.console.Successf("%s: added %s to Packages.", bootstrapFile, packageCall)
	return nil
}

// wireErrors leaves the errors to the views, which follow the theme and the
// language of ptah, and not to the Inertia page of the skeleton.
func (p *project) wireErrors() error {
	f, err := p.open(bootstrapFile)
	if err != nil {
		return err
	}
	middleware := f.literalOf(f.tree, "inertia.Middleware")
	if middleware == nil {
		p.console.Warnf("There is no inertia.Middleware in %s: the pages of ptah need it, after auth.Session.", bootstrapFile)
		return nil
	}
	page := literalKey(middleware, "ErrorPage")
	if page == nil {
		p.console.Infof("%s leaves the errors to resources/views/errors.", bootstrapFile)
		return nil
	}
	if f.text(page.Value) != `"Error"` {
		p.console.Warnf("%s has an ErrorPage of its own: the views in resources/views/errors only show without it.", bootstrapFile)
		return nil
	}
	f.removeLine(page)
	if err := f.save(); err != nil {
		return err
	}
	p.console.Successf("%s: removed ErrorPage, so the errors use resources/views/errors.", bootstrapFile)
	return nil
}

const (
	rootViewFile = "resources/views/app.html"
	boxicons     = `<link href="https://unpkg.com/boxicons@2.1.4/css/boxicons.min.css" rel="stylesheet">`
)

var (
	rootTag     = regexp.MustCompile(`<html([^>]*)>`)
	langOfHTML  = regexp.MustCompile(`\s*\blang="[^"]*"`)
	viewportTag = regexp.MustCompile(`(?m)^([ \t]*)<meta name="viewport"[^>]*>`)
	endOfHead   = regexp.MustCompile(`(?m)^([ \t]*)</head>`)
)

// rootView adds what the kit needs to the root view: the language and the
// theme on <html>, the CSRF token, the icons, and the colors of the brand.
func (p *project) rootView() error {
	if !p.exists(rootViewFile) {
		p.console.Warnf("There is no %s. The root view needs {{ptahAttributes}} on <html>, and {{ptahHead}}, %s, and the csrf-token meta in <head>.", rootViewFile, boxicons)
		return nil
	}
	return p.change(rootViewFile, "what ptah needs in the head", func(html string) string {
		if !strings.Contains(html, "ptahAttributes") {
			if at := rootTag.FindStringSubmatchIndex(html); at != nil {
				attributes := langOfHTML.ReplaceAllString(html[at[2]:at[3]], "")
				html = html[:at[2]] + strings.TrimRight(attributes, " ") + " {{ptahAttributes}}" + html[at[3]:]
			}
		}
		if !strings.Contains(html, `name="csrf-token"`) {
			html = viewportTag.ReplaceAllString(html, "$0\n$1<meta name=\"csrf-token\" content=\"{{csrfToken}}\">")
		}
		for _, line := range []struct{ marker, text string }{{"boxicons", boxicons}, {"ptahHead", "{{ptahHead}}"}} {
			if !strings.Contains(html, line.marker) {
				html = endOfHead.ReplaceAllString(html, "$1    "+line.text+"\n$1</head>")
			}
		}
		return html
	})
}

func (p *project) errorViews() error {
	for _, status := range []string{"403", "404", "419", "429", "500", "503"} {
		if err := p.place("resources/views/errors/"+status+".html", "{{template \"ptah::errors.layout\" .}}\n"); err != nil {
			return err
		}
	}
	return nil
}

// The pages that only exist with the login of ptah.
var authPages = []string{"Login", "ForgotPassword", "ResetPassword", "TwoFactor", "Profile", "Dashboard"}

func (p *project) installPages(stack string, withAuth bool) error {
	names, err := stubPages(stack)
	if err != nil {
		return err
	}
	for _, name := range names {
		page, _, _ := strings.Cut(strings.TrimPrefix(name, "pages/Ptah/"), ".")
		if !withAuth && slices.Contains(authPages, page) {
			continue
		}
		if err := p.place("resources/js/"+name, stubPage(stack, name)); err != nil {
			return err
		}
	}
	return nil
}

// ptah speaks the language of the application.
var portugueseApp = regexp.MustCompile(`(?mi)^\s*APP_LOCALE=["']?pt`)

// The keys a new application is likely to change.
var installKeys = []string{
	"PTAH_LOCALE=en", "PTAH_MODULE_COMPANY=false", "PTAH_MODULE_PERMISSIONS=false", "PTAH_MODULE_MENU=false",
	"PTAH_MODULE_NOTIFICATIONS=false", "PTAH_MODULE_AI_AGENT=false",
}

func (p *project) environment() error {
	for _, name := range []string{".env", ".env.example"} {
		if !p.exists(name) {
			continue
		}
		err := p.change(name, "the PTAH_ keys", func(text string) string {
			var missing []string
			for _, line := range installKeys {
				key, _, _ := strings.Cut(line, "=")
				if key == "PTAH_LOCALE" && portugueseApp.MatchString(text) {
					line = "PTAH_LOCALE=pt_BR"
				}
				if !regexp.MustCompile(`(?m)^\s*#?\s*` + key + `=`).MatchString(text) {
					missing = append(missing, line)
				}
			}
			if len(missing) == 0 {
				return text
			}
			return strings.TrimRight(text, "\n") + "\n\n" + strings.Join(missing, "\n") + "\n"
		})
		if err != nil {
			return err
		}
	}
	return nil
}

var dependencyBlock = regexp.MustCompile(`("dependencies":\s*\{)([^{}]*?)(\s*\})`)

// withDependency adds a package to package.json, in alphabetical order. It
// keeps the version that is there.
func withDependency(text, name, version string) (string, error) {
	if regexp.MustCompile(regexp.QuoteMeta(strconv.Quote(name)) + `\s*:`).MatchString(text) {
		return text, nil
	}
	block := dependencyBlock.FindStringSubmatchIndex(text)
	if block == nil {
		return "", errors.New("package.json has no dependencies: is this the root of the application?")
	}
	lines := []string{}
	for line := range strings.SplitSeq(text[block[4]:block[5]], "\n") {
		if line = strings.Trim(line, " \t,"); line != "" {
			lines = append(lines, line)
		}
	}
	entry := strconv.Quote(name) + ": " + strconv.Quote(version)
	at := slices.IndexFunc(lines, func(line string) bool { return line > entry })
	if at < 0 {
		at = len(lines)
	}
	lines = slices.Insert(lines, at, entry)
	return text[:block[4]] + "\n        " + strings.Join(lines, ",\n        ") + "\n    }" + text[block[7]:], nil
}

func (p *project) dependencies(ctx context.Context, stack, uiPath string, skipNPM bool) error {
	wanted := [][2]string{{kitPackage, "^0.3.0"}}
	if uiPath != "" {
		wanted[0][1] = "file:" + strings.ReplaceAll(uiPath, `\`, "/")
	}
	if stack == "vue" {
		wanted = append(wanted, vueDependencies...)
	}
	before := p.read("package.json")
	text := before
	for _, one := range wanted {
		var err error
		if text, err = withDependency(text, one[0], one[1]); err != nil {
			return err
		}
	}
	if text == before {
		p.console.Info("package.json already has the packages.")
	} else {
		if err := p.write("package.json", text); err != nil {
			return err
		}
		p.console.Successf("package.json: added %s.", kitPackage)
	}
	if uiPath != "" {
		shared := "'react', 'react-dom'"
		if stack == "vue" {
			shared = "'vue'"
		}
		p.console.Warnf("Vite must read outside of the application, and use one copy of the framework. In vite.config.ts add server: { fs: { allow: ['.', '%s'] } } and resolve: { dedupe: [%s] }.",
			strings.ReplaceAll(uiPath, `\`, "/"), shared)
	}
	if skipNPM {
		p.console.Info("Run npm install.")
		return nil
	}
	p.console.Info("Running npm install...")
	npm := exec.CommandContext(ctx, "npm", "install", "--no-audit", "--no-fund")
	npm.Dir, npm.Stdout, npm.Stderr = p.root, p.console.Stdout(), p.console.Stdout()
	if err := npm.Run(); err != nil {
		p.console.Warnf("npm install failed (%v): run it yourself.", err)
	}
	return nil
}

// settingsInstallCommand writes the file where the settings are declared. The
// tables of the settings, the history, and the attachments come with the
// migrations of the package.
type settingsInstallCommand struct{}

func (*settingsInstallCommand) Name() string { return "ptah:settings:install" }
func (*settingsInstallCommand) Description() string {
	return "Declare the settings an administrator may change"
}

const settingsFile = "screens/settings.go"

func (*settingsInstallCommand) Run(ctx context.Context, c *console.Console) error {
	p, err := projectOf(ctx, c, false)
	if err != nil {
		return err
	}
	if !p.exists(screensFile) {
		return fmt.Errorf("there is no %s: run `laravel ptah:install` first", screensFile)
	}
	if p.exists(settingsFile) {
		c.Infof("%s exists.", settingsFile)
	} else {
		source, err := formatGo(settingsFile, "package screens\n\n"+p.importBlock([]string{packagePath})+`

// Settings are edited in /ptah-settings, and read with ptah.Setting. Types:
// text, textarea, integer, decimal, boolean, email, url, date, and select.
var Settings = []ptah.SettingDef{
	{Key: "invoice_due_days", Type: "integer", Label: "Days to pay an invoice", Group: "Finance", Default: 30, Rules: "min:0|max:365"},
}
`)
		if err != nil {
			return err
		}
		if err := p.place(settingsFile, source); err != nil {
			return err
		}
	}
	if err := p.chain("Settings", "Settings..."); err != nil {
		return err
	}
	c.Note("Next steps", "Declare the settings in "+settingsFile+", run `laravel migrate`, and open /ptah-settings as an administrator.")
	return nil
}

// chain adds a call to Package, such as .Menu(Menu...), before .Screens.
func (p *project) chain(method, arguments string) error {
	f, err := p.open(screensFile)
	if err != nil {
		return err
	}
	call := fmt.Sprintf(".%s(%s)", method, arguments)
	calls := func(name string) *ast.SelectorExpr {
		return findNode(f.tree, func(n *ast.SelectorExpr) bool { return n.Sel.Name == name })
	}
	if strings.Contains(f.source, "."+method+"(") || strings.Contains(f.source, method+"("+arguments+")") {
		p.console.Infof("%s has %s.", screensFile, call[1:])
		return nil
	}
	screens := calls("Screens")
	if screens == nil {
		p.console.Warnf("There is no Screens call in %s: add %s to the ptah it returns.", screensFile, call)
		return nil
	}
	f.insert(screens.X.End(), "."+"\n"+call[1:])
	if err := f.save(); err != nil {
		return err
	}
	p.console.Successf("%s: added %s.", screensFile, call[1:])
	return nil
}
