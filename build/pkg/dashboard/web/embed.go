// Package web carries the embedded dashboard UI (spec §10): the parsed Go
// templates, the static asset tree served at /static/, and the design
// documents that govern it (DESIGN.md at the package root). All assets are
// embedded — offline clusters are a real deployment target, so no CDN
// requests (spec §10.3 ban).
package web

import (
	"embed"
	"html/template"
	"io/fs"
	"path"
	"strings"
)

//go:embed templates
var templatesFS embed.FS

//go:embed static
var staticFS embed.FS

// pageSets holds one parsed template set per page: layout.html plus that
// page's templates (its "content" define) and every shared fragment file.
// Sets are isolated because {{define}} names must be unique within a set —
// every page defines its own "content", so page files never collide; the
// shared fragment files under templates/fragments/ carry reusable defines
// (table rows, drawers) that fragment endpoints render from any page's set,
// so their define names must be unique across that directory.
// template.Must: a malformed template is a programming error and must fail
// fast (tests panic on load, the binary never starts with a broken UI).
var pageSets map[string]*template.Template

func init() {
	pageSets = make(map[string]*template.Template)
	entries, err := fs.Glob(templatesFS, "templates/*.html")
	if err != nil {
		// Unreachable: //go:embed templates guarantees the "templates" subtree.
		panic("web: embedded templates glob failed: " + err.Error())
	}
	fragments, err := fs.Glob(templatesFS, "templates/fragments/*.html")
	if err != nil {
		panic("web: embedded template fragments glob failed: " + err.Error())
	}
	for _, entry := range entries {
		name := strings.TrimSuffix(path.Base(entry), ".html")
		if name == "layout" {
			continue // layout is parsed as part of every page set, never alone
		}
		files := append([]string{"templates/layout.html", entry}, fragments...)
		pageSets[name] = template.Must(template.ParseFS(templatesFS, files...))
	}
}

// Page returns the parsed template set for a page name (layout.html plus that
// page's content define; render with ExecuteTemplate(w, "layout.html", data)).
// Pages without their own template file yet fall back to the index placeholder
// set, so the shell keeps serving "pages arrive in later tasks" until a task
// adds the file.
func Page(name string) (*template.Template, bool) {
	if t, ok := pageSets[name]; ok {
		return t, true
	}
	t, ok := pageSets["index"]
	return t, ok
}

// Static returns the embedded asset tree served under /static/ (vendored
// htmx/SSE/uPlot, tokens.css, base.css, icon sprite — versions in
// static/VENDORED.md).
func Static() fs.FS {
	sub, err := fs.Sub(staticFS, "static")
	if err != nil {
		// Unreachable: //go:embed static guarantees the "static" subtree.
		panic("web: embedded static subtree missing: " + err.Error())
	}
	return sub
}
