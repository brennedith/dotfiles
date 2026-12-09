package web

import "html/template"

// pageData carries everything the page template injects. The fragment fields
// are template.HTML: the engine passes them through untouched, so only markup
// this package's own templates built may be wrapped in them.
type pageData struct {
	Title       string
	RepoDir     string
	Theme       string
	RevOpts     template.HTML
	Rev2Opts    template.HTML
	ThemeOpts   template.HTML
	SyntaxOpts  template.HTML
	DisplayOpts template.HTML
	WidthMin    int
	WidthMax    int
	Width       int
	Context     int
	Sidebar     template.HTML
	Msgs        template.HTML
	FileCount   int
	Reviewed    int
	PendingAdd  int // summed lines of the not-yet-reviewed files
	PendingDel  int
	CommitCount int
	FileTree    template.HTML
	Body        template.HTML
}
