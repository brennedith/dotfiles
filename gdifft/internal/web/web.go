// Package web serves the review page: every request re-renders the diff
// server-side. Query params pick the two sides (rev/rev2), difftastic's
// wrap width, display mode (display), syntax highlighting (syntax-highlight),
// context lines (context), and the theme (system/graphite/paper), which
// drives both difftastic's palette and the page theme. Header controls are a
// plain GET form, so each change is a full server-side re-render.
package web

import (
	"encoding/json"
	"html/template"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"

	"gdifft/internal/ansi"
	"gdifft/internal/git"
	"gdifft/internal/review"
)

const (
	widthMin   = 40
	widthMax   = 400
	widthDef   = 150
	contextDef = 3
	displayDef = "side-by-side"
)

// displayModes are difftastic's display modes the page offers; json is left
// out because the page renders difftastic's ANSI output.
var displayModes = []string{"side-by-side", "side-by-side-show-both", "inline"}

// Ref is one ref entry: a diff side value and the label it shows.
type Ref struct{ Value, Label string }

// App renders pages for one repository and its review state.
type App struct {
	repo        *git.Repo
	store       *review.Store
	defaultRev  string // CLI-passed diff sides, used as page defaults
	defaultRev2 string

	mu        sync.Mutex // guards the commit-list reload and refs below
	commitCap int        // -commits cap reapplied on every commit-list reload
	extraRefs []Ref      // CLI-passed refs kept in the pickers across reloads
	refs      []Ref
}

// New builds the app. maxCommits is the -commits cap, reapplied every time
// the page handler reloads the commit list. The refs list feeds the page's
// From/To pickers: the pseudo-refs whose side holds changed files, the
// loaded commits, the local branches, then any CLI-passed side not already
// in the list.
func New(repo *git.Repo, store *review.Store, defaultRev, defaultRev2 string, maxCommits int) *App {
	a := &App{repo: repo, store: store, defaultRev: defaultRev, defaultRev2: defaultRev2, commitCap: maxCommits}
	// keep a CLI-passed ref visible in the pickers even when it is outside
	// the commit window or cannot be resolved
	for _, s := range []string{defaultRev, defaultRev2} {
		if s == "worktree" || s == "index" || s == "HEAD" {
			continue
		}
		a.extraRefs = append(a.extraRefs, Ref{s, shortRef(s)})
	}
	a.refs = a.buildRefs()
	return a
}

// pseudoRefSides are the two pseudo-ref sides in picker order: staged
// first, then unstaged.
var pseudoRefSides = []Ref{{"index", "staged"}, {"worktree", "unstaged"}}

// sideHasFiles reports whether a pseudo-ref side holds changed files. The
// two sides measure against different bases: the staged side against HEAD,
// the unstaged side against the index, so a staged-but-clean worktree
// carries no unstaged entry.
func (a *App) sideHasFiles(value string) bool {
	base := "HEAD"
	if value == "worktree" {
		base = "index"
	}
	files, _ := a.repo.ChangedFiles(base, value)
	return len(files) > 0
}

// buildRefs lists the picker entries: the pseudo-refs whose side holds
// changed files, then the commits newest first, the local branches, and any
// CLI-passed refs the list does not already carry. The branch list refreshes
// on every reload like the commit list. Callers hold a.mu.
func (a *App) buildRefs() []Ref {
	var entries []Ref
	for _, ps := range pseudoRefSides {
		if a.sideHasFiles(ps.Value) {
			entries = append(entries, ps)
		}
	}
	for _, c := range a.repo.Commits() {
		entries = append(entries, Ref{c.Hash, c.Label})
	}
	for _, b := range a.repo.Branches() {
		entries = append(entries, Ref{b, b})
	}
	for _, e := range a.extraRefs {
		found := false
		for _, r := range entries {
			if r.Value == e.Value {
				found = true
				break
			}
		}
		if !found {
			entries = append(entries, e)
		}
	}
	return entries
}

// ServeHTTP renders the page, one diff fragment, or the review toggle.
func (a *App) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	param := func(name, def string) string {
		if vs, ok := q[name]; ok && len(vs) > 0 {
			return vs[0]
		}
		return def
	}

	if r.URL.Path == "/diff" {
		rev := param("rev", a.defaultRev)
		rev2 := param("rev2", a.defaultRev2)
		path := param("path", "")
		themeName := param("theme", ansi.Default)
		display := parseDisplay(param("display", displayDef))
		syntaxHighlight := parseSyntaxHighlight(param("syntax-highlight", "on"))
		context := parseContext(param("context", strconv.Itoa(contextDef)))
		width, _ := strconv.Atoi(param("width", strconv.Itoa(widthDef)))
		width = max(widthMin, min(widthMax, width))
		if path == "" {
			w.WriteHeader(400)
			return
		}
		th, _ := ansi.Lookup(themeName)
		base := a.repo.DiffBase(rev, rev2)
		blobs := a.repo.LoadBlobs(base, rev2, []string{path})
		tmpdir, err := os.MkdirTemp("", "difft")
		if err != nil {
			w.WriteHeader(500)
			return
		}
		defer os.RemoveAll(tmpdir)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte(renderWrap(base, rev2, path, 0, blobs, th, width, context, syntaxHighlight, display, tmpdir)))
		return
	}

	if r.URL.Path == "/toggle" {
		a.mu.Lock()
		defer a.mu.Unlock()
		rev2, path := param("rev2", ""), param("path", "")
		if rev2 != "" && path != "" {
			a.store.Toggle(a.repo.ContentKey(rev2), path)
		}
		if param("js", "") == "1" {
			var commitID interface{}
			commitDone := false
			snap := a.store.Snapshot()
			if hash, ok := a.repo.CommitHashFor(rev2); ok {
				for _, c := range a.repo.Commits() {
					if c.Hash == hash {
						commitID = hash
						commitDone = len(c.Files) > 0
						if commitDone {
							key := a.repo.ContentKeyOf(hash)
							for _, p := range c.Files {
								if !snap[key][p] {
									commitDone = false
									break
								}
							}
						}
					}
				}
			}
			body, _ := json.Marshal(map[string]interface{}{
				"commit": commitID, "commit_done": commitDone})
			w.Header().Set("Content-Type", "application/json")
			w.Write(body)
			return
		}
		back := param("back", "/")
		if !strings.HasPrefix(back, "/") {
			back = "/"
		}
		w.Header().Set("Location", back)
		w.WriteHeader(302)
		return
	}

	rev := param("rev", a.defaultRev)
	rev2 := param("rev2", a.defaultRev2)
	themeName := param("theme", ansi.Default)
	if _, ok := ansi.Lookup(themeName); !ok {
		themeName = ansi.Default
	}
	display := parseDisplay(param("display", displayDef))
	syntaxHighlight := parseSyntaxHighlight(param("syntax-highlight", "on"))
	context := parseContext(param("context", strconv.Itoa(contextDef)))
	width, err := strconv.Atoi(param("width", strconv.Itoa(widthDef)))
	if err != nil {
		width = widthDef
	}
	width = max(widthMin, min(widthMax, width))

	// the commit list follows the repo: commits made while the server runs
	// appear on the next page load
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.repo.LoadCommits(a.commitCap); err != nil {
		w.WriteHeader(500)
		return
	}
	a.refs = a.buildRefs()

	// a pair that runs forward reviews history inclusively: the diff bases
	// at the from commit's parent — a pair whose from side is the to side's
	// direct parent reviews the to commit alone — while the pickers keep
	// the refs picked and the page names them
	base := a.repo.DiffBase(rev, rev2)
	title := "difftastic — " + refLabel(rev) + " vs " + refLabel(rev2)
	files, ferr := a.repo.ChangedFiles(base, rev2)
	seen := a.store.Reviewed(a.repo.ContentKey(rev2))
	reviewed := 0
	pendingAdd, pendingDel := 0, 0
	for _, f := range files {
		if seen[f.Path] {
			reviewed++
			continue
		}
		if f.Added != nil {
			pendingAdd += *f.Added
		}
		if f.Deleted != nil {
			pendingDel += *f.Deleted
		}
	}
	themeOpts := make([]Ref, len(ansi.Themes))
	for i, t := range ansi.Themes {
		themeOpts[i] = Ref{t.Name, t.Name}
	}
	syntaxOpts := []Ref{{"on", "on"}, {"off", "off"}}
	displayOpts := make([]Ref, len(displayModes))
	for i, m := range displayModes {
		displayOpts[i] = Ref{m, m}
	}
	data := pageData{
		Title:       title,
		RepoDir:     a.repo.Dir,
		Theme:       themeName,
		From:        pickerData{Value: rev, Label: refDisplay(a.refs, rev), Entries: pickerEntries(a.refs)},
		To:          pickerData{Value: rev2, Label: refDisplay(a.refs, rev2), Entries: pickerEntries(a.refs)},
		ThemeOpts:   template.HTML(options(themeOpts, themeName)),
		WidthMin:    widthMin,
		WidthMax:    widthMax,
		Width:       width,
		Context:     context,
		SyntaxOpts:  template.HTML(options(syntaxOpts, syntaxHighlight)),
		DisplayOpts: template.HTML(options(displayOpts, display)),
		Sidebar:     template.HTML(a.sidebar(rev, rev2, width, context, themeName, syntaxHighlight, display)),
		Msgs:        template.HTML(a.messagesHTML(base, rev2)),
		FileCount:   len(files),
		Reviewed:    reviewed,
		PendingAdd:  pendingAdd,
		PendingDel:  pendingDel,
		CommitCount: len(a.repo.Commits()),
		FileTree:    template.HTML(a.fileTree(files, rev2)),
		Body:        template.HTML(a.renderBody(rev, rev2, base, width, context, themeName, syntaxHighlight, display, files, ferr, r.URL.RequestURI())),
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write([]byte(render("page.html", data)))
}
