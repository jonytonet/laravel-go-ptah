package ptah

import (
	"regexp"
	"strings"

	"go.laravel.com/web"
)

// The text of a relation as a link that opens the record in its own screen:
//
//	{"colsNomeFisico": "client_id", "colsRelacao": "client", "colsRelacaoExibe": "name", "colsRelacaoLink": "clients"}
//
// It stays text for whoever may not read that screen, and in the exports.

var (
	localPath    = regexp.MustCompile(`^[A-Za-z0-9._-]+(/[A-Za-z0-9._-]+)*$`)
	relationKey  = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	markupInText = regexp.MustCompile(`<[^>]*>`)
)

// localPage is the path of a page of this application, or empty for any other address.
func localPage(target string) string {
	path := strings.Trim(strings.TrimSpace(target), "/")
	if !localPath.MatchString(path) {
		return ""
	}
	return "/" + path
}

func (e *engine) readRelationPages(r *web.Request) error {
	e.relationPages = map[string]string{}
	for _, c := range e.cfg.cols {
		target := c.text("colsRelacaoLink")
		page := localPage(target)
		if page == "" || e.relationPages[target] != "" {
			continue
		}
		allowed := true
		for _, s := range e.app.screens {
			if s.page != "" && strings.Trim(s.page, "/") == page[1:] {
				var err error
				if allowed, err = e.app.can(r, s, Read); err != nil {
					return err
				}
				break
			}
		}
		if allowed {
			e.relationPages[target] = page
		}
	}
	return nil
}

func (e *engine) relationLink(c *column, key any, html string) string {
	page := e.relationPages[c.text("colsRelacaoLink")]
	if page == "" || c.isLinks() || !isScalar(key) || strings.TrimSpace(markupInText.ReplaceAllString(html, "")) == "" || strings.Contains(strings.ToLower(html), "<a ") {
		return html
	}
	id := scalarText(key)
	if _, isBool := key.(bool); isBool || id == "0" || !relationKey.MatchString(id) {
		return html
	}
	return `<a href="` + page + "?f[id]=" + id + `" class="ptah-rel-link" onclick="event.stopPropagation()">` + html + "</a>"
}
