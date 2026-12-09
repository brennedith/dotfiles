package web

import (
	"bytes"
	"fmt"
	"html"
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

// sidebar renders the commit list; clicking a commit diffs it against its
// parent. A commit greys out once every file in its own diff is reviewed. The
// unstaged and staged pseudo-refs sit at the top, matching the select order;
// their done state is computed against the canonical view (HEAD vs the
// pseudo-ref).
func (a *App) sidebar(rev, rev2 string, width, context int, themeName, syntaxHighlight string) string {
	snap := a.store.Snapshot()
	// resolve rev2 to a commit hash for the current-entry check; pseudo-refs
	// and unresolvable refs match nothing in the commit list
	reviewHash := rev2
	if h, ok := a.repo.CommitHashFor(rev2); ok {
		reviewHash = h
	}
	var items []string
	for _, ps := range []struct {
		value, label string
	}{
		{"worktree", "unstaged"},
		{"index", "staged"},
	} {
		files, _ := a.repo.ChangedFiles("HEAD", ps.value)
		done := len(files) > 0
		for _, f := range files {
			if !snap[ps.value][f.Path] {
				done = false
				break
			}
		}
		var classes []string
		if rev2 == ps.value {
			classes = append(classes, "cur")
		}
		if done {
			classes = append(classes, "done")
		}
		cls := ` class="commit"`
		if len(classes) > 0 {
			cls = ` class="commit ` + strings.Join(classes, " ") + `"`
		}
		q := "rev=HEAD&rev2=" + url.QueryEscape(ps.value) +
			"&width=" + strconv.Itoa(width) + "&theme=" + url.QueryEscape(themeName) +
			"&syntax-highlight=" + url.QueryEscape(syntaxHighlight) + "&context=" + strconv.Itoa(context)
		items = append(items, fmt.Sprintf(
			`<a href="/?%s" data-commit="%s"%s><span class="subj">%s</span></a>`,
			q, ps.value, cls, html.EscapeString(ps.label)))
	}
	for _, c := range a.repo.Commits() {
		var classes []string
		if c.Hash == reviewHash {
			classes = append(classes, "cur")
		}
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
		if done {
			classes = append(classes, "done")
		}
		cls := ` class="commit"`
		if len(classes) > 0 {
			cls = ` class="commit ` + strings.Join(classes, " ") + `"`
		}
		q := "rev=" + url.QueryEscape(c.Parent) + "&rev2=" + url.QueryEscape(c.Hash) +
			"&width=" + strconv.Itoa(width) + "&theme=" + url.QueryEscape(themeName) +
			"&syntax-highlight=" + url.QueryEscape(syntaxHighlight) + "&context=" + strconv.Itoa(context)
		items = append(items, fmt.Sprintf(
			`<a href="/?%s" data-commit="%s"%s><span class="hash">%s</span><span class="subj">%s</span></a>`,
			q, c.Hash, cls, html.EscapeString(c.Hash[:7]), html.EscapeString(c.Subject)))
	}
	return strings.Join(items, "")
}

// sectionHead renders the sticky header bar for one file section.
func sectionHead(i int, f git.File, isDone bool, rev2, back string) string {
	grey := ""
	if isDone {
		grey = " done"
	}
	var cnt string
	if f.Added == nil {
		cnt = `<span class="cnt">Bin</span>`
	} else {
		cnt = fmt.Sprintf(`<span class="cnt"><span class="add">+%d</span>`+
			`<span class="del">&minus;%d</span></span>`, *f.Added, *f.Deleted)
	}
	label := "reviewed"
	if isDone {
		label = "unreview"
	}
	toggle := fmt.Sprintf(`<a class="rev" href="/toggle?rev2=%s`+
		`&amp;path=%s&amp;back=%s">%s</a>`,
		url.QueryEscape(rev2), url.QueryEscape(f.Path), url.QueryEscape(back), label)
	return fmt.Sprintf(`<h2 id="f%d" class="head%s">%s %s %s</h2>`,
		i, grey, html.EscapeString(f.Path), cnt, toggle)
}

// renderWrap renders the diff for one file as the <div class="wrap"> fragment,
// or an error line when difft fails. i keeps the tmpdir subdirectories unique.
func renderWrap(rev, rev2, path string, i int, blobs map[git.BlobKey][]byte, th ansi.Theme, width, context int, syntaxHighlight string, tmpdir string) string {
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
		return fmt.Sprintf(`<div class="error-line">%s</div>`, html.EscapeString(txt))
	}
	return fmt.Sprintf(`<div class="wrap"><div class="wrap-inner"><pre class="term" style="width:%dch">%s</pre></div></div>`,
		width, ansi.ToHTML(stdout.String(), th.Palette))
}

// eagerSections is how many sections render their diff eagerly on page load;
// the rest load as they scroll near the viewport.
const eagerSections = 10

func (a *App) renderBody(rev, rev2 string, width, context int, themeName, syntaxHighlight string, files []git.File, errMsg, back string) string {
	th, _ := ansi.Lookup(themeName)
	if errMsg != "" {
		return fmt.Sprintf(`<div class="error-card">%s</div>`, html.EscapeString(errMsg))
	}
	if len(files) == 0 {
		return fmt.Sprintf(
			`<div class="empty-card"><span class="empty-icon">&#10003;</span><p>No changed files (%s vs %s).</p></div>`,
			html.EscapeString(refLabel(rev)), html.EscapeString(refLabel(rev2)))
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
		return fmt.Sprintf(`<div class="error-card">%s</div>`, html.EscapeString(err.Error()))
	}
	defer os.RemoveAll(tmpdir)
	rules, found := a.codeOwnerRules()
	var items []treeItem
	flattenTree(buildTree(files), 0, &items)
	// reviewed sections never render their diff — headers only
	eager := eagerSections
	for _, item := range items {
		if item.dir {
			out = append(out, fmt.Sprintf(`<div class="dir"%s style="padding-left:%dpx">%s/</div>`,
				dirPrefixAttr(item.prefix, found), 12+item.depth*12, html.EscapeString(strings.TrimSuffix(item.name, "/"))))
			continue
		}
		l := item.leaf
		f := files[l.i]
		isDone := seen[f.Path]
		head := sectionHead(l.i, f, isDone, rev2, back)
		dataDiff := fmt.Sprintf("/diff?rev=%s&rev2=%s&path=%s&theme=%s&width=%d&syntax-highlight=%s&context=%d",
			url.QueryEscape(rev), url.QueryEscape(rev2), url.QueryEscape(f.Path), url.QueryEscape(themeName), width, url.QueryEscape(syntaxHighlight), context)
		attrs := ownerAttrs(rules, found, f.Path)
		if isDone {
			// reviewed sections never render their diff — headers only; the
			// URL is kept so un-reviewing can fetch it
			out = append(out, fmt.Sprintf(`<div class="file-sec" data-diff="%s"%s>%s</div>`,
				html.EscapeString(dataDiff), attrs, head))
			continue
		}
		if eager > 0 {
			eager--
			out = append(out, fmt.Sprintf(`<div class="file-sec" data-diff="%s"%s>%s%s</div>`,
				html.EscapeString(dataDiff), attrs, head, renderWrap(rev, rev2, f.Path, l.i, blobs, th, width, context, syntaxHighlight, tmpdir)))
			continue
		}
		out = append(out, fmt.Sprintf(`<div class="file-sec" data-diff="%s"%s>%s`+
			`<div class="wrap pending"><div class="wrap-inner"><div class="pending-line">Loading diff&hellip;</div></div></div></div>`,
			html.EscapeString(dataDiff), attrs, head))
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
	return fmt.Sprintf(`<div class="stats"><span class="stat-chip">%d changed file(s) &middot; took %.2fs</span>`+
		`<span class="stat-chip add">+%d</span>`+
		`<span class="stat-chip del">&minus;%d</span>%s</div>`,
		len(files), dt, add, dele, a.ownerChips(files)) +
		strings.Join(out, "")
}

func (a *App) messagesHTML(rev, rev2 string) string {
	msgs := a.repo.CommitMessages(rev, rev2)
	if len(msgs) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(`<div class="msgs">`)
	for _, m := range msgs {
		b.WriteString(fmt.Sprintf(`<div class="msg">%s</div>`, html.EscapeString(m)))
	}
	b.WriteString("</div>")
	return b.String()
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

// fileTree renders the nested list of changed files; leaves link to the diff
// anchors and carry an A/M/D badge.
func (a *App) fileTree(files []git.File, rev2 string) string {
	done := a.store.Reviewed(a.repo.ContentKey(rev2))
	rules, found := a.codeOwnerRules()
	return buildTree(files).render(0, done, rules, found)
}

func lowerSort(names []string) {
	sort.SliceStable(names, func(a, b int) bool {
		return strings.ToLower(names[a]) < strings.ToLower(names[b])
	})
}

func (n *treeNode) render(depth int, done map[string]bool, rules []ownerRule, found bool) string {
	var out []string
	pad := fmt.Sprintf("padding-left:%dpx", 12+depth*12)

	dirNames := make([]string, 0, len(n.dirs))
	for name := range n.dirs {
		dirNames = append(dirNames, name)
	}
	lowerSort(dirNames)
	for _, name := range dirNames {
		out = append(out, fmt.Sprintf(`<span class="dir"%s style="%s">%s/</span>`,
			dirPrefixAttr(n.dirs[name].prefix, found), pad, html.EscapeString(name[:len(name)-1])))
		out = append(out, n.dirs[name].render(depth+1, done, rules, found))
	}

	fileNames := make([]string, 0, len(n.files))
	for name := range n.files {
		fileNames = append(fileNames, name)
	}
	lowerSort(fileNames)
	for _, name := range fileNames {
		l := n.files[name]
		cls := ""
		if done[l.path] {
			cls = ` class="done"`
		}
		badge := fmt.Sprintf(`<span class="st st%s">%s</span>`,
			html.EscapeString(l.status), html.EscapeString(l.status))
		var count string
		if l.added == nil && l.deleted == nil {
			count = `<span class="fcount">Bin</span>`
		} else {
			a, d := 0, 0
			if l.added != nil {
				a = *l.added
			}
			if l.deleted != nil {
				d = *l.deleted
			}
			count = fmt.Sprintf(`<span class="fcount"><span class="add">+%d</span> <span class="del">&minus;%d</span></span>`, a, d)
		}
		out = append(out, fmt.Sprintf(`<a href="#f%d"%s%s style="%s" data-tip="%s"><span class="fname">%s</span>%s%s</a>`,
			l.i, cls, ownerAttrs(rules, found, l.path), pad, html.EscapeString(name), html.EscapeString(name), count, badge))
	}
	return strings.Join(out, "")
}

// parseSyntaxHighlight accepts only on/off; anything else means on.
func parseSyntaxHighlight(s string) string {
	if s == "off" {
		return "off"
	}
	return "on"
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

func options(entries []Ref, current string) string {
	var b strings.Builder
	for _, e := range entries {
		sel := ""
		if e.Value == current {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`,
			html.EscapeString(e.Value), sel, html.EscapeString(e.Label))
	}
	return b.String()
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
