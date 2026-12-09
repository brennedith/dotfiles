package ansi

import "testing"

func TestToHTML(t *testing.T) {
	th, ok := Lookup("dracula")
	if !ok {
		t.Fatal("dracula theme missing")
	}
	got := ToHTML("\x1b[1;31mred\x1b[0m plain", th.Palette)
	want := `<span style="color:#ff5555;font-weight:700">red</span> plain`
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
	if _, ok := Lookup("alucard"); !ok {
		t.Error("alucard theme missing")
	}
	if _, ok := Lookup("nope"); ok {
		t.Error("unknown theme should not be found")
	}
}
