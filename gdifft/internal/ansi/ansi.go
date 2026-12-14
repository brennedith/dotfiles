// Package ansi converts terminal output carrying SGR escape sequences into
// styled HTML.
package ansi

import (
	"embed"
	"fmt"
	"html/template"
	"regexp"
	"strconv"
	"strings"
)

var ansiCSI = regexp.MustCompile("\x1b\\[([0-9;]*)([A-Za-z])")

// Theme holds difftastic's palette for the xterm 16-color codes (30-37/90-97)
// it emits. DifftBg picks difftastic's --background so it emits bright codes
// (90-97) on dark themes, normal codes on light ones.
type Theme struct {
	Name    string
	DifftBg string
	Palette []string
}

// Themes are the palettes the page offers. The system theme's palette names
// CSS custom properties the page defines per appearance, so its dark run
// (bright codes) serves a light page too.
var Themes = []Theme{
	{"system", "dark", []string{
		"var(--c0)", "var(--c1)", "var(--c2)", "var(--c3)",
		"var(--c4)", "var(--c5)", "var(--c6)", "var(--c7)",
		"var(--c8)", "var(--c9)", "var(--c10)", "var(--c11)",
		"var(--c12)", "var(--c13)", "var(--c14)", "var(--c15)"}},
	{"graphite", "dark", []string{
		"#3b4252", "#bf616a", "#a3be8c", "#ebcb8b",
		"#81a1c1", "#b48ead", "#88c0d0", "#e5e9f0",
		"#4c566a", "#bf616a", "#a3be8c", "#ebcb8b",
		"#81a1c1", "#b48ead", "#88c0d0", "#eceff4"}},
	{"paper", "light", []string{
		"#2e3440", "#a4454f", "#4d8a3e", "#8a6d1a",
		"#4a76a8", "#8e5f88", "#44879e", "#5a6372",
		"#2e3440", "#a4454f", "#4d8a3e", "#8a6d1a",
		"#4a76a8", "#8e5f88", "#44879e", "#5a6372"}},
}

// Default is the theme used when none is named.
const Default = "system"

// Lookup finds a theme by name.
func Lookup(name string) (Theme, bool) {
	for _, t := range Themes {
		if t.Name == name {
			return t, true
		}
	}
	return Theme{}, false
}

func color256(n int, palette []string) string {
	if n < 16 {
		return palette[n]
	}
	if n < 232 {
		n -= 16
		levels := [6]int{0, 95, 135, 175, 215, 255}
		return fmt.Sprintf("#%02x%02x%02x", levels[n/36], levels[n%36/6], levels[n%6])
	}
	g := 8 + 10*(n-232)
	return fmt.Sprintf("#%02x%02x%02x", g, g, g)
}

// sgrColor parses a 5;n (256-color) or 2;r;g;b (truecolor) tail after 38/48.
func sgrColor(params []int, i int, palette []string) (string, int) {
	if params[i] == 5 && i+2 < len(params) {
		return color256(params[i+2], palette), i + 2
	}
	if params[i] == 2 && i+4 < len(params) {
		return fmt.Sprintf("#%02x%02x%02x", params[i+2], params[i+3], params[i+4]), i + 4
	}
	return "", i
}

// span is one run of output as the template sees it. Style is built from the
// fixed palette and stays trusted; the engine escapes Text.
type span struct {
	Style template.CSS
	Text  string
}

//go:embed templates/span.html
var templateFS embed.FS

// spanTmpl holds the package's templates, parsed once at init.
var spanTmpl = parseTemplates()

// parseTemplates parses each templates/*.html, keyed by file base name; the
// one trailing newline each file carries is dropped so rendering emits exactly
// the file's markup. A file that fails to parse is a defect in the binary.
func parseTemplates() *template.Template {
	t := template.New("")
	raw, err := templateFS.ReadFile("templates/span.html")
	if err != nil {
		panic(err)
	}
	if _, err := t.New("span.html").Parse(strings.TrimSuffix(string(raw), "\n")); err != nil {
		panic(err)
	}
	return t
}

// render executes the named template over data the caller built; the data is
// built in this package, so an execute error is a template/data mismatch, not
// a runtime condition.
func render(name string, data any) string {
	var b strings.Builder
	if err := spanTmpl.ExecuteTemplate(&b, name, data); err != nil {
		panic(err)
	}
	return b.String()
}

// ToHTML replicates terminal output: every run of chars carries its SGR style.
func ToHTML(text string, palette []string) string {
	var parts []span
	fg, bg := "", ""
	bold, dim, ital, undl := false, false, false, false

	css := func() string {
		var props []string
		if fg != "" {
			props = append(props, "color:"+fg)
		}
		if bg != "" {
			props = append(props, "background-color:"+bg)
		}
		if bold {
			props = append(props, "font-weight:700")
		}
		if dim {
			props = append(props, "opacity:.55")
		}
		if ital {
			props = append(props, "font-style:italic")
		}
		if undl {
			props = append(props, "text-decoration:underline")
		}
		return strings.Join(props, ";")
	}

	flush := func(segment string) {
		if segment == "" {
			return
		}
		parts = append(parts, span{Style: template.CSS(css()), Text: segment})
	}

	pos := 0
	for _, m := range ansiCSI.FindAllStringSubmatchIndex(text, -1) {
		flush(text[pos:m[0]])
		pos = m[1]
		if text[m[4]:m[5]] != "m" {
			continue // non-SGR control sequence: drop it
		}
		var params []int
		for _, p := range strings.Split(text[m[2]:m[3]], ";") {
			if p != "" {
				n, _ := strconv.Atoi(p)
				params = append(params, n)
			}
		}
		if len(params) == 0 {
			params = []int{0}
		}
		for i := 0; i < len(params); i++ {
			p := params[i]
			switch {
			case p == 0:
				fg, bg = "", ""
				bold, dim, ital, undl = false, false, false, false
			case p == 1:
				bold = true
			case p == 2:
				dim = true
			case p == 3:
				ital = true
			case p == 4:
				undl = true
			case p == 22:
				bold, dim = false, false
			case p == 23:
				ital = false
			case p == 24:
				undl = false
			case p >= 30 && p <= 37:
				fg = palette[p-30]
			case p == 39:
				fg = ""
			case p >= 90 && p <= 97:
				fg = palette[p-90+8]
			case p >= 40 && p <= 47:
				bg = palette[p-40]
			case p == 49:
				bg = ""
			case p >= 100 && p <= 107:
				bg = palette[p-100+8]
			case p == 38 && i+1 < len(params):
				fg, i = sgrColor(params, i+1, palette)
			case p == 48 && i+1 < len(params):
				bg, i = sgrColor(params, i+1, palette)
			}
		}
	}
	flush(text[pos:])
	return render("span.html", parts)
}
