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
)

//go:embed templates
var templatesFS embed.FS

//go:embed static
var staticFS embed.FS

// Templates parses the embedded UI templates once at package init.
// template.Must: a malformed template is a programming error and must fail
// fast (tests panic on load, the binary never starts with a broken UI).
var Templates = template.Must(template.ParseFS(templatesFS, "templates/*.html"))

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
