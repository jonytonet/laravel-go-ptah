package ptah

import (
	"context"
	"html"
	"strings"

	"go.laravel.com/config"
	"go.laravel.com/mail"
)

const mailFont = `font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,Helvetica,Arial,sans-serif;`

const codeMail = `<!DOCTYPE html><html lang="{lang}"><head><meta charset="utf-8"><title>{title} — {app}</title></head>` +
	`<body style="` + mailFont + `background:#f4f4f5;margin:0;padding:0">` +
	`<div style="max-width:560px;margin:40px auto;padding:0 16px"><div style="background:#fff;border-radius:12px;overflow:hidden">` +
	`<div style="background:#2563eb;padding:32px 40px;text-align:center"><h1 style="color:#fff;font-size:22px;margin:0">{app}</h1></div>` +
	`<div style="padding:36px 40px;color:#52525b;font-size:15px;line-height:1.6"><p>{hello}</p><p>{intro}</p>` +
	`<div style="background:#f4f4f5;border-radius:10px;text-align:center;padding:20px;margin:24px 0">` +
	`<div style="font-size:38px;font-weight:800;letter-spacing:12px;color:#3f3f46;font-family:'Courier New',monospace">{code}</div></div>` +
	`<p>{expires}</p><p style="font-size:13px;color:#a1a1aa">{never}</p></div>` +
	`<div style="padding:20px 40px;border-top:1px solid #f0f0f0;text-align:center;font-size:12px;color:#a1a1aa">{footer}</div></div></div></body></html>`

const resetMail = `<!DOCTYPE html><html lang="{lang}"><head><meta charset="utf-8"></head><body style="` + mailFont + `color:#52525b">` +
	`<h1 style="font-size:20px">{app}</h1><p>{intro}</p>` +
	`<p><a href="{url}" style="display:inline-block;background:#2563eb;color:#fff;padding:10px 18px;border-radius:6px;text-decoration:none">{button}</a></p>` +
	`<p>{expires}</p><p>{ignore}</p><p style="font-size:12px;color:#a1a1aa">{fallback}</p></body></html>`

// fillMail replaces the {names} of a template; the texts are escaped by the
// caller.
func fillMail(template string, pairs ...string) string {
	for i := 0; i < len(pairs); i += 2 {
		pairs[i] = "{" + pairs[i] + "}"
	}
	return strings.NewReplacer(pairs...).Replace(template)
}

func (p *Ptah) mailCode(ctx context.Context, to, code string) error {
	app, esc := config.From(ctx).App.Name, html.EscapeString
	return mail.To(mail.Addr(to)).Send(ctx, mail.Message{
		Subject: p.t("mail_two_factor_subject", "app", app),
		HTML: fillMail(codeMail, "lang", p.htmlLang(), "title", esc(p.t("mail_two_factor_title")), "app", esc(app), "hello", esc(p.t("mail_hello")),
			"intro", esc(p.t("mail_two_factor_intro")), "code", esc(code), "expires", p.t("mail_two_factor_expires_html"),
			"never", esc(p.t("mail_two_factor_never_share")), "footer", esc(p.t("mail_footer", "app", app))),
		Text: p.t("mail_hello") + "\n\n" + p.t("mail_two_factor_text_code", "code", code) + "\n\n" + p.t("mail_two_factor_text_expires") + "\n\n" +
			p.t("mail_two_factor_never_share") + "\n— " + app + "\n",
	})
}

func (p *Ptah) mailResetLink(ctx context.Context, to, link string) error {
	app, esc := config.From(ctx).App.Name, html.EscapeString
	return mail.To(mail.Addr(to)).Send(ctx, mail.Message{
		Subject: p.t("mail_reset_subject", "app", app),
		HTML: fillMail(resetMail, "lang", p.htmlLang(), "app", esc(app), "intro", esc(p.t("mail_reset_intro")), "url", esc(link),
			"button", esc(p.t("mail_reset_button")), "expires", esc(p.t("mail_reset_expires")), "ignore", esc(p.t("mail_reset_ignore")),
			"fallback", esc(p.t("mail_reset_fallback", "url", link))),
		Text: p.t("mail_reset_intro") + "\n\n" + p.t("mail_reset_button") + ": " + link + "\n\n" + p.t("mail_reset_expires") + " " +
			p.t("mail_reset_ignore") + "\n— " + app + "\n",
	})
}
