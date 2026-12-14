package ansi

import (
	"strconv"
	"testing"
)

func TestToHTML(t *testing.T) {
	th, ok := Lookup("graphite")
	if !ok {
		t.Fatal("graphite theme missing")
	}
	got := ToHTML("\x1b[1;31mred\x1b[0m plain", th.Palette)
	want := `<span style="color:#bf616a;font-weight:700">red</span> plain`
	if got != want {
		t.Errorf("ToHTML = %q, want %q", got, want)
	}
}

func TestToHTMLEscapes(t *testing.T) {
	got := ToHTML(`a<b>&"c'`, nil)
	want := "a&lt;b&gt;&amp;&#34;c&#39;"
	if got != want {
		t.Errorf("ToHTML = %q, want %q", got, want)
	}
}

func TestLookup(t *testing.T) {
	if _, ok := Lookup("paper"); !ok {
		t.Error("paper theme missing")
	}
	if _, ok := Lookup("nope"); ok {
		t.Error("unknown theme should not be found")
	}
}

// TestSystemTheme checks the system theme: the default, listed first so the
// select shows it first, run by difftastic as for graphite, with a palette of
// custom properties the page defines per appearance.
func TestSystemTheme(t *testing.T) {
	if Default != "system" {
		t.Errorf("Default = %q, want system", Default)
	}
	if Themes[0].Name != "system" {
		t.Errorf("first theme = %q, want system", Themes[0].Name)
	}
	th, ok := Lookup("system")
	if !ok {
		t.Fatal("system theme missing")
	}
	if th.DifftBg != "dark" {
		t.Errorf("system DifftBg = %q, want dark", th.DifftBg)
	}
	if len(th.Palette) != 16 {
		t.Fatalf("palette has %d slots, want 16", len(th.Palette))
	}
	for i, c := range th.Palette {
		if want := "var(--c" + strconv.Itoa(i) + ")"; c != want {
			t.Errorf("palette slot %d = %q, want %q", i, c, want)
		}
	}
}
