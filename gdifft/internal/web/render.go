package web

import (
	"bytes"
	"fmt"
	"html/template"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"gdifft/internal/ansi"
	"gdifft/internal/git"
)

// urlQ marks a URL-quoted value trusted for a URL attribute: the engine
// applies only HTML escaping in URL position.
func urlQ(s string) template.URL { return template.URL(url.QueryEscape(s)) }

// pickerData is one From/To picker as the template sees it: the current
// value the hidden input carries, the label the text input shows, and the
// rendered entry list.
type pickerData struct {
	Value   string
	Label   string
	Entries template.HTML
}

func pickerEntries(entries []Ref) template.HTML {
	return template.HTML(render("picker-entries.html", entries))
}

// refDisplay is the label for a picker's current value: the matching entry's
// label, or refLabel's shortening for a value no entry carries.
func refDisplay(refs []Ref, value string) string {
	for _, e := range refs {
		if e.Value == value {
			return e.Label
		}
	}
	return refLabel(value)
}

// sidebarItem is one sidebar entry as the template sees it.
type sidebarItem struct {
	Rev, Rev2 template.URL
	Width     int
	Theme     template.URL
	Syntax    template.URL
	Display   template.URL
	Context   int
	Commit    string
	Cur       bool
	Done      bool
	Hash      string // short hash; the pseudo-refs carry none
	Label     string
	Add       int // the entry's own change line sums, shown on hover
	Del       int
}

// sidebar renders the commit list; clicking a commit diffs it against its
// parent. Every commit the current diff covers wears the current highlight;
// a commit greys out once every file it changed is reviewed. Commits a
// branch comparison covers that the loaded log does not hold lead the list,
// highlighted; the staged and unstaged pseudo-refs follow — only the sides
// that hold changed files — matching the picker order, with their done state
// computed against the canonical view (HEAD vs the pseudo-ref). HEAD follows
// the pseudo-refs as its own entry, the way the pickers order it: the same
// mark and done state as the commit it names, opening the diff of HEAD
// against its parent. The commit entries are the loaded first-parent chain —
// a merge stands as a single entry carrying the totals of the changes it
// made itself — and the commits a merge brought in are left out.
func (a *App) sidebar(rev, rev2 string, width, context int, themeName, syntaxHighlight, display string) string {
	snap := a.store.Snapshot()
	covered := map[string]bool{}
	for _, h := range a.repo.CoveredCommits(rev, rev2) {
		covered[h] = true
	}
	// resolve rev2 to a commit hash for the single-current-entry check used
	// when the covered set is empty; pseudo-refs and unresolvable refs match
	// nothing in the commit list
	reviewHash := rev2
	if h, ok := a.repo.CommitHashFor(rev2); ok {
		reviewHash = h
	}
	item := func(c git.Commit, cur bool) sidebarItem {
		done := len(c.Files) > 0
		if done {
			key := a.repo.ContentKeyOf(c.Hash)
			for _, p := range c.Files {
				if !snap[key][p] {
					done = false
					break
				}
			}
		}
		return sidebarItem{
			Rev:     urlQ(c.Parent),
			Rev2:    urlQ(c.Hash),
			Width:   width,
			Theme:   urlQ(themeName),
			Syntax:  urlQ(syntaxHighlight),
			Display: urlQ(display),
			Context: context,
			Commit:  c.Hash,
			Cur:     cur,
			Done:    done,
			Hash:    c.Hash[:7],
			Label:   c.Subject,
			Add:     c.Add,
			Del:     c.Del,
		}
	}
	var items []sidebarItem
	for _, c := range a.repo.DeltaCommits(rev, rev2) {
		items = append(items, item(c, true))
	}
	for _, ps := range pseudoRefSides {
		if !a.sideHasFiles(ps.Value) {
			continue
		}
		files, _ := a.repo.ChangedFiles("HEAD", ps.Value)
		done := len(files) > 0
		add, del := 0, 0
		for _, f := range files {
			if f.Added != nil {
				add += *f.Added
			}
			if f.Deleted != nil {
				del += *f.Deleted
			}
			if !snap[ps.Value][f.Path] {
				done = false
			}
		}
		items = append(items, sidebarItem{
			Rev:     urlQ("HEAD"),
			Rev2:    urlQ(ps.Value),
			Width:   width,
			Theme:   urlQ(themeName),
			Syntax:  urlQ(syntaxHighlight),
			Display: urlQ(display),
			Context: context,
			Commit:  ps.Value,
			Cur:     rev2 == ps.Value,
			Done:    done,
			Label:   ps.Label,
			Add:     add,
			Del:     del,
		})
	}
	// HEAD leads the commits as its own entry, the way the pickers order it:
	// the same diff as the commit it names, labeled HEAD and carrying no hash
	if commits := a.repo.Commits(); len(commits) > 0 {
		c := commits[0]
		head := item(c, covered[c.Hash] || (len(covered) == 0 && c.Hash == reviewHash))
		head.Commit, head.Hash, head.Label, head.Rev2 = "HEAD", "", "HEAD", urlQ("HEAD")
		items = append(items, head)
	}
	for _, c := range a.repo.Commits() {
		items = append(items, item(c, covered[c.Hash] || (len(covered) == 0 && c.Hash == reviewHash)))
	}
	return render("sidebar.html", items)
}

// headData is one section header as the template sees it.
type headData struct {
	I      int
	Dir    string
	File   string
	Path   string
	Status string
	Done   bool
	Bin    bool
	Add    int
	Del    int
	Rev2   template.URL
	PathQ  template.URL
	Back   template.URL
	Label  string
}

// sectionHead renders the header bar for one file section: the chevron, the
// status badge, the path with its directory muted, the copy button, the line
// counts and the review pill.
func sectionHead(i int, f git.File, isDone bool, rev2, back string) string {
	d := headData{
		I:      i,
		File:   f.Path,
		Path:   f.Path,
		Status: f.Status,
		Done:   isDone,
		Rev2:   urlQ(rev2),
		PathQ:  urlQ(f.Path),
		Back:   urlQ(back),
		Label:  "Mark reviewed",
	}
	if slash := strings.LastIndex(f.Path, "/"); slash >= 0 {
		d.Dir, d.File = f.Path[:slash+1], f.Path[slash+1:]
	}
	if isDone {
		d.Label = "\u2713 Reviewed"
	}
	if f.Added == nil {
		d.Bin = true
	} else {
		d.Add, d.Del = *f.Added, *f.Deleted
	}
	return render("head.html", d)
}

type wrapData struct {
	Width int
	Diff  template.HTML
}

type wrapErrData struct{ Err string }

// renderWrap renders the diff for one file as the <div class="wrap"> fragment,
// or an error line when difft fails. i keeps the tmpdir subdirectories unique.
func renderWrap(rev, rev2, path string, i int, blobs map[git.BlobKey][]byte, th ansi.Theme, width, context int, syntaxHighlight, display, tmpdir string) string {
	base := filepath.Base(path)
	oldp := filepath.Join(tmpdir, "old", strconv.Itoa(i), base)
	newp := filepath.Join(tmpdir, "new", strconv.Itoa(i), base)
	for _, pd := range []struct {
		p    string
		data []byte
	}{{oldp, blobs[git.BlobKey{Spec: rev, Path: path}]}, {newp, blobs[git.BlobKey{Spec: rev2, Path: path}]}} {
		os.MkdirAll(filepath.Dir(pd.p), 0755)
		os.WriteFile(pd.p, pd.data, 0644)
	}
	// run from the new file's dir so difftastic's header shows the
	// bare basename instead of the temp path
	cwd := filepath.Dir(newp)
	relOld, _ := filepath.Rel(cwd, oldp)
	cmd := exec.Command("difft", "--color=always", "--width", strconv.Itoa(width),
		"--background", th.DifftBg,
		"--syntax-highlight", syntaxHighlight,
		"--display", display,
		"--context", strconv.Itoa(context), relOld, base)
	cmd.Dir = cwd
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	runErr := cmd.Run()
	if runErr != nil {
		txt := strings.TrimSpace(stderr.String())
		if txt == "" {
			txt = strings.TrimSpace(stdout.String())
		}
		return render("wrap-error.html", wrapErrData{Err: txt})
	}
	return render("wrap.html", wrapData{
		Width: width,
		Diff:  template.HTML(ansi.ToHTML(stdout.String(), th.Palette)),
	})
}

// eagerSections is how many sections render their diff eagerly on page load;
// the rest load as they scroll near the viewport.
const eagerSections = 10

type statsData struct {
	N     int
	Dt    float64
	Add   int
	Del   int
	Rev   string
	Rev2  string
	Chips template.HTML
}

type bodyErrData struct{ Err string }

type emptyData struct{ Rev, Rev2 string }

// secData is one file section as the template sees it. Done sections keep
// their data-diff URL so un-reviewing can still fetch the diff; Wrap is empty
// for the done and pending variants.
type secData struct {
	Diff  string
	Attrs template.HTMLAttr
	Head  template.HTML
	Done  bool
	Wrap  template.HTML
}

func (a *App) renderBody(rev, rev2 string, width, context int, themeName, syntaxHighlight, display string, files []git.File, errMsg, back string) string {
	th, _ := ansi.Lookup(themeName)
	if errMsg != "" {
		return render("body-error.html", bodyErrData{Err: errMsg})
	}
	if len(files) == 0 {
		return render("empty.html", emptyData{Rev: refLabel(rev), Rev2: refLabel(rev2)})
	}
	seen := a.store.Reviewed(a.repo.ContentKey(rev2))
	paths := make([]string, len(files))
	for i, f := range files {
		paths[i] = f.Path
	}
	blobs := a.repo.LoadBlobs(rev, rev2, paths)
	t0 := time.Now()
	var out []string
	tmpdir, err := os.MkdirTemp("", "difft")
	if err != nil {
		return render("body-error.html", bodyErrData{Err: err.Error()})
	}
	defer os.RemoveAll(tmpdir)
	rules, found := a.codeOwnerRules()
	var items []treeItem
	flattenTree(buildTree(files), 0, &items)
	// reviewed sections never render their diff — headers only
	eager := eagerSections
	for _, item := range items {
		if item.dir {
			continue
		}
		l := item.leaf
		f := files[l.i]
		isDone := seen[f.Path]
		head := sectionHead(l.i, f, isDone, rev2, back)
		dataDiff := fmt.Sprintf("/diff?rev=%s&rev2=%s&path=%s&theme=%s&width=%d&syntax-highlight=%s&display=%s&context=%d",
			url.QueryEscape(rev), url.QueryEscape(rev2), url.QueryEscape(f.Path), url.QueryEscape(themeName), width, url.QueryEscape(syntaxHighlight), url.QueryEscape(display), context)
		s := secData{
			Diff:  dataDiff,
			Attrs: template.HTMLAttr(ownerAttrs(rules, found, f.Path)),
			Head:  template.HTML(head),
			Done:  isDone,
		}
		if !isDone && eager > 0 {
			eager--
			s.Wrap = template.HTML(renderWrap(rev, rev2, f.Path, l.i, blobs, th, width, context, syntaxHighlight, display, tmpdir))
		}
		out = append(out, render("file-section.html", s))
	}
	dt := time.Since(t0).Seconds()
	add, dele := 0, 0
	for _, f := range files {
		if f.Added != nil {
			add += *f.Added
		}
		if f.Deleted != nil {
			dele += *f.Deleted
		}
	}
	return render("stats.html", statsData{
		N:     len(files),
		Dt:    dt,
		Add:   add,
		Del:   dele,
		Rev:   refLabel(rev),
		Rev2:  refLabel(rev2),
		Chips: template.HTML(a.ownerChips(files)),
	}) + strings.Join(out, "")
}

// msgCard is one commit message as the card template sees it: the short hash
// and subject in the header, the full message in the monospace body.
type msgCard struct {
	Hash    string
	Subject string
	Body    string
}

// messagesHTML renders one collapsible card per commit in the range; the
// first line of each git message carries the short hash and subject, the
// card's header, and the rest is the full message.
func (a *App) messagesHTML(rev, rev2 string) string {
	msgs := a.repo.CommitMessages(rev, rev2)
	if len(msgs) == 0 {
		return ""
	}
	cards := make([]msgCard, 0, len(msgs))
	for _, m := range msgs {
		head, body, _ := strings.Cut(m, "\n")
		hash, subject, _ := strings.Cut(head, " ")
		cards = append(cards, msgCard{Hash: hash, Subject: subject, Body: body})
	}
	return render("messages.html", cards)
}

type leafInfo struct {
	name           string
	i              int
	path, status   string
	added, deleted *int
}

type treeNode struct {
	prefix string
	dirs   map[string]*treeNode
	files  map[string]*leafInfo
}

// buildTree groups the changed files into a directory tree, sorted like the
// sidebar.
func buildTree(files []git.File) *treeNode {
	rootNode := &treeNode{dirs: map[string]*treeNode{}, files: map[string]*leafInfo{}}
	for i, f := range files {
		node := rootNode
		prefix := ""
		parts := strings.Split(f.Path, "/")
		for _, part := range parts[:len(parts)-1] {
			key := part + "/"
			if node.dirs[key] == nil {
				node.dirs[key] = &treeNode{prefix: prefix + key, dirs: map[string]*treeNode{}, files: map[string]*leafInfo{}}
			}
			node = node.dirs[key]
			prefix += key
		}
		node.files[parts[len(parts)-1]] = &leafInfo{
			name: parts[len(parts)-1], i: i, path: f.Path, status: f.Status,
			added: f.Added, deleted: f.Deleted,
		}
	}
	return rootNode
}

// treeItem is one entry in the tree order: either a directory label or a file.
type treeItem struct {
	depth  int
	dir    bool
	name   string
	prefix string
	leaf   *leafInfo
}

func flattenTree(n *treeNode, depth int, items *[]treeItem) {
	dirNames := make([]string, 0, len(n.dirs))
	for name := range n.dirs {
		dirNames = append(dirNames, name)
	}
	lowerSort(dirNames)
	for _, name := range dirNames {
		*items = append(*items, treeItem{depth: depth, dir: true, name: name, prefix: n.dirs[name].prefix})
		flattenTree(n.dirs[name], depth+1, items)
	}
	fileNames := make([]string, 0, len(n.files))
	for name := range n.files {
		fileNames = append(fileNames, name)
	}
	lowerSort(fileNames)
	for _, name := range fileNames {
		*items = append(*items, treeItem{depth: depth, leaf: n.files[name]})
	}
}

// treeViewItem is one entry of the file tree as the template sees it: either
// a directory label or a file.
type treeViewItem struct {
	IsDir  bool
	Name   string
	Pad    int
	Attr   template.HTMLAttr
	I      int
	Done   bool
	Status string
	Bin    bool
	Add    int
	Del    int
}

// fileTree renders the nested list of changed files; leaves link to the diff
// anchors and carry an A/M/D badge.
func (a *App) fileTree(files []git.File, rev2 string) string {
	done := a.store.Reviewed(a.repo.ContentKey(rev2))
	rules, found := a.codeOwnerRules()
	var items []treeItem
	flattenTree(buildTree(files), 0, &items)
	views := make([]treeViewItem, 0, len(items))
	for _, item := range items {
		v := treeViewItem{Pad: 12 + item.depth*12}
		if item.dir {
			v.IsDir = true
			v.Name = strings.TrimSuffix(item.name, "/")
			v.Attr = template.HTMLAttr(dirPrefixAttr(item.prefix, found))
		} else {
			l := item.leaf
			v.I = l.i
			v.Name = l.name
			v.Done = done[l.path]
			v.Status = l.status
			v.Attr = template.HTMLAttr(ownerAttrs(rules, found, l.path))
			if l.added == nil && l.deleted == nil {
				v.Bin = true
			} else {
				if l.added != nil {
					v.Add = *l.added
				}
				if l.deleted != nil {
					v.Del = *l.deleted
				}
			}
		}
		views = append(views, v)
	}
	return render("file-tree.html", views)
}

func lowerSort(names []string) {
	sort.SliceStable(names, func(a, b int) bool {
		return strings.ToLower(names[a]) < strings.ToLower(names[b])
	})
}

// parseSyntaxHighlight accepts only on/off; anything else means on.
func parseSyntaxHighlight(s string) string {
	if s == "off" {
		return "off"
	}
	return "on"
}

// parseDisplay accepts only difftastic's display modes; anything else means
// side-by-side.
func parseDisplay(s string) string {
	for _, m := range displayModes {
		if s == m {
			return s
		}
	}
	return displayDef
}

// parseContext reads the context param; anything unparsable falls back to
// the default.
func parseContext(s string) int {
	n, err := strconv.Atoi(s)
	if err != nil {
		return contextDef
	}
	return n
}

type optionsData struct {
	Entries []Ref
	Current string
}

func options(entries []Ref, current string) string {
	return render("options.html", optionsData{Entries: entries, Current: current})
}

// shortRef trims a full git hash to its short form; anything else (worktree,
// index, branch names) is returned unchanged.
func shortRef(s string) string {
	if len(s) < 7 {
		return s
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return s
		}
	}
	return s[:7]
}

// refLabel renders a diff side as a short label for the title and empty state.
func refLabel(s string) string {
	switch s {
	case "worktree":
		return "unstaged"
	case "index":
		return "staged"
	}
	return shortRef(s)
}
