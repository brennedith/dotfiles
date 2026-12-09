package web

import (
	"embed"
	"html/template"
	"io/fs"
	"strings"
)

// html/template strips JS and HTML comments from rendered output; comments in
// these files are for the source reader, not the browser.
//
//go:embed templates/*.html
var templateFS embed.FS

// tmplSet holds every fragment and the page, parsed once at init.
var tmplSet = parseTemplates()

// parseTemplates parses each templates/*.html into the set, keyed by file base
// name. The one trailing newline each file carries is dropped, so rendering
// emits exactly the file's markup. A file that fails to parse is a defect in
// the binary, not a runtime condition.
func parseTemplates() *template.Template {
	t := template.New("")
	entries, err := fs.ReadDir(templateFS, "templates")
	if err != nil {
		panic(err)
	}
	for _, e := range entries {
		raw, err := templateFS.ReadFile("templates/" + e.Name())
		if err != nil {
			panic(err)
		}
		if _, err := t.New(e.Name()).Parse(strings.TrimSuffix(string(raw), "\n")); err != nil {
			panic(err)
		}
	}
	return t
}

// render executes the named embedded template over data the caller built. The
// templates come from files this binary embeds and the data is built in this
// package, so an execute error is a template/data mismatch, not a runtime
// condition.
func render(name string, data any) string {
	var b strings.Builder
	if err := tmplSet.ExecuteTemplate(&b, name, data); err != nil {
		panic(err)
	}
	return b.String()
}
