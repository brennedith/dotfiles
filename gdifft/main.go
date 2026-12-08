// Serve difftastic's terminal output for git changes over a local HTTP server.
//
// The program starts a server; -open also opens a browser. Every request re-renders
// the diff server-side: query params pick the two sides (rev/rev2), difftastic's
// wrap width, and the theme (dracula/alucard), which drives both difftastic's
// palette and the page theme. Header controls are a plain GET form, so each
// change is a full server-side re-render.
//
// usage:
//
//	gdifft                  # serve the repo in the current directory
//	gdifft <git-dir>        # serve that repo (relative or absolute)
//	gdifft -open            # open the URL in a browser
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var ansiCSI = regexp.MustCompile("\x1b\\[([0-9;]*)([A-Za-z])")

// theme holds difftastic's palette for the xterm 16-color codes (30-37/90-97)
// it emits. difftBg picks difftastic's --background so it emits bright codes
// (90-97) on dark themes, normal codes on light ones.
type theme struct {
	name    string
	difftBg string
	palette []string
}

var themes = []theme{
	{"dracula", "dark", []string{
		"#000000", "#ff5555", "#50fa7b", "#f1fa8c",
		"#bd93f9", "#ff79c6", "#8be9fd", "#bbbbbb",
		"#555555", "#ff5555", "#50fa7b", "#f1fa8c",
		"#bd93f9", "#ff79c6", "#8be9fd", "#ffffff"}},
	{"alucard", "light", []string{
		"#1f1f1f", "#cb3a2a", "#14710a", "#846e15",
		"#644ac9", "#a3144d", "#036a96", "#6c664b",
		"#1f1f1f", "#cb3a2a", "#14710a", "#846e15",
		"#644ac9", "#a3144d", "#036a96", "#6c664b"}},
}

const defaultTheme = "dracula"

const (
	widthMin = 40
	widthMax = 400
	widthDef = 150
	port     = 8765
)

var (
	root      string // repo toplevel, set in main()
	refsList  []refEntry
	commits   []commitInfo // newest first
	emptyTree string       // diff base for the first commit, which has no parent

	reviewMu   sync.Mutex
	reviewFile string                     // reviewed-state JSON in the git dir
	reviewed   map[string]map[string]bool // rev2 -> set of reviewed paths
)

type refEntry struct{ value, label string }

type commitInfo struct {
	hash, parent, label string
	files               []string
}

type fileInfo struct {
	path, status   string
	added, deleted *int // nil = binary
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

// ansiToHtml replicates terminal output: every run of chars carries its SGR style.
func ansiToHtml(text string, palette []string) string {
	var parts []string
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
		style := css()
		esc := pyEscape(segment)
		if style != "" {
			parts = append(parts, fmt.Sprintf(`<span style="%s">%s</span>`, style, esc))
		} else {
			parts = append(parts, esc)
		}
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
	return strings.Join(parts, "")
}

type gitError struct{ stderr string }

func (e *gitError) Error() string { return e.stderr }

func git(args ...string) ([]byte, error) {
	cmd := exec.Command("git", args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, &gitError{stderr: stderr.String()}
	}
	return stdout.Bytes(), nil
}

func mustGit(args ...string) []byte {
	out, err := git(args...)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	return out
}

// loadCommits reads the 200 last commits with their parents and files, newest
// first. The first commit's parent is the empty tree: without it, diffing the
// branch's opening commit would fail instead of showing every file added.
func loadCommits() {
	emptyTree = strings.TrimSpace(string(mustGit("hash-object", "-t", "tree", "/dev/null")))
	out := mustGit("log", "--pretty=format:commit\x1f%H\x1f%P\x1f%s", "--name-only", "-200")
	var cur *commitInfo
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, "commit\x1f") {
			parts := strings.Split(line, "\x1f")
			// a merge shows only its first parent; that keeps "one by one" linear
			parent := emptyTree
			if parts[2] != "" {
				parent = strings.Split(parts[2], " ")[0]
			}
			commits = append(commits, commitInfo{
				hash: parts[1], parent: parent,
				label: parts[1][:7] + " " + parts[3],
			})
			cur = &commits[len(commits)-1]
		} else if line != "" && cur != nil {
			cur.files = append(cur.files, line)
		}
	}
}

// loadReview reads the reviewed state, which lives in the git dir: it survives
// server restarts and never ends up in the worktree.
func loadReview() {
	gitdir := strings.TrimSpace(string(mustGit("rev-parse", "--absolute-git-dir")))
	reviewFile = filepath.Join(gitdir, "difft-review.json")
	reviewed = map[string]map[string]bool{}
	data, err := os.ReadFile(reviewFile)
	if err != nil {
		return
	}
	var raw map[string][]string
	if json.Unmarshal(data, &raw) != nil {
		return
	}
	for k, v := range raw {
		reviewed[k] = map[string]bool{}
		for _, p := range v {
			reviewed[k][p] = true
		}
	}
}

func toggleReview(rev2, path string) {
	reviewMu.Lock()
	defer reviewMu.Unlock()
	if reviewed[rev2] == nil {
		reviewed[rev2] = map[string]bool{}
	}
	if reviewed[rev2][path] {
		delete(reviewed[rev2], path)
	} else {
		reviewed[rev2][path] = true
	}
	out := map[string][]string{}
	for k, v := range reviewed {
		if len(v) > 0 {
			list := make([]string, 0, len(v))
			for p := range v {
				list = append(list, p)
			}
			sort.Strings(list)
			out[k] = list
		}
	}
	b, _ := json.Marshal(out)
	os.WriteFile(reviewFile, b, 0644)
}

func reviewedCopy(rev2 string) map[string]bool {
	reviewMu.Lock()
	defer reviewMu.Unlock()
	dst := map[string]bool{}
	for p := range reviewed[rev2] {
		dst[p] = true
	}
	return dst
}

func reviewedSnapshot() map[string]map[string]bool {
	reviewMu.Lock()
	defer reviewMu.Unlock()
	snap := map[string]map[string]bool{}
	for k, v := range reviewed {
		snap[k] = map[string]bool{}
		for p := range v {
			snap[k][p] = true
		}
	}
	return snap
}

// refs lists the dropdown entries: HEAD, the 200 last oneline commits, then the refs.
func refs() []refEntry {
	entries := []refEntry{{"HEAD", "HEAD"}}
	for _, c := range commits {
		entries = append(entries, refEntry{c.hash, c.label})
	}
	entries = append(entries, refEntry{"worktree", "working tree"},
		refEntry{"index", "index"})
	return entries
}

// sidebar renders the commit list; clicking a commit diffs it against its
// parent. A commit greys out once every file in its own diff is reviewed.
func sidebar(rev, rev2 string, width int, themeName string) string {
	snap := reviewedSnapshot()
	var items []string
	for _, c := range commits {
		var classes []string
		if c.hash == rev2 {
			classes = append(classes, "cur")
		}
		done := len(c.files) > 0
		for _, p := range c.files {
			if !snap[c.hash][p] {
				done = false
				break
			}
		}
		if done {
			classes = append(classes, "done")
		}
		cls := ""
		if len(classes) > 0 {
			cls = ` class="` + strings.Join(classes, " ") + `"`
		}
		q := "rev=" + urlQuote(c.parent, true) + "&rev2=" + urlQuote(c.hash, true) +
			"&width=" + strconv.Itoa(width) + "&theme=" + urlQuote(themeName, true)
		items = append(items, fmt.Sprintf(`<a href="/?%s" data-commit="%s"%s>%s</a>`,
			q, c.hash, cls, pyEscape(c.label)))
	}
	return strings.Join(items, "")
}

type blobKey struct{ spec, path string }

// loadBlobs reads every side's bytes in one git process. Per-file `git show`
// spawns cost ~50ms each in a large repo; cat-file --batch pays repo setup
// once. Worktree reads stay in-process.
func loadBlobs(rev, rev2 string, paths []string) map[blobKey][]byte {
	data := map[blobKey][]byte{}
	var want []blobKey
	for _, path := range paths {
		for _, spec := range []string{rev, rev2} {
			if spec != "worktree" {
				want = append(want, blobKey{spec, path})
			}
		}
	}
	if len(want) > 0 {
		cmd := exec.Command("git", "cat-file", "--batch")
		cmd.Dir = root
		stdin, _ := cmd.StdinPipe()
		stdout, _ := cmd.StdoutPipe()
		cmd.Start()
		for _, k := range want {
			ref := k.spec + ":" + k.path
			if k.spec == "index" {
				ref = ":" + k.path
			}
			stdin.Write([]byte(ref + "\n"))
		}
		stdin.Close()
		reader := bufio.NewReader(stdout)
		for _, k := range want {
			header, err := reader.ReadString('\n')
			if err != nil {
				break
			}
			if strings.Contains(header, "missing") {
				data[k] = nil // mark seen; the disk fallback must not overwrite
				continue
			}
			fields := strings.Fields(header)
			size, err := strconv.Atoi(fields[2])
			if err != nil {
				break
			}
			buf := make([]byte, size)
			io.ReadFull(reader, buf)
			reader.ReadByte() // trailing newline
			data[k] = buf
		}
		cmd.Wait()
	}
	for _, path := range paths {
		for _, spec := range []string{rev, rev2} {
			k := blobKey{spec, path}
			if _, ok := data[k]; !ok {
				b, err := os.ReadFile(filepath.Join(root, path))
				if err == nil {
					data[k] = b
				} else {
					data[k] = nil
				}
			}
		}
	}
	return data
}

// changedFiles lists changed files with their status letter (A/M/D) and line counts.
func changedFiles(rev, rev2 string) ([]fileInfo, string) {
	var base []string
	cached := false
	switch rev2 {
	case "worktree":
		base = []string{rev}
	case "index":
		base = []string{rev}
		cached = true
	default:
		base = []string{rev, rev2}
	}
	flags := []string{"--no-renames"}
	if cached {
		flags = append(flags, "--cached")
	}
	diffArgs := func(kind string) []string {
		return append([]string{"diff", kind}, append(append([]string{}, flags...), base...)...)
	}
	statusOut, err := git(diffArgs("--name-status")...)
	if err != nil {
		return nil, strings.TrimSpace(err.Error())
	}
	statOut, err := git(diffArgs("--numstat")...)
	if err != nil {
		return nil, strings.TrimSpace(err.Error())
	}
	status := map[string]string{}
	for _, line := range strings.Split(string(statusOut), "\n") {
		if line != "" {
			st, path, _ := strings.Cut(line, "\t")
			status[path] = st[:1]
		}
	}
	var files []fileInfo
	for _, line := range strings.Split(string(statOut), "\n") {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 3)
		if len(parts) < 3 {
			continue
		}
		fi := fileInfo{path: parts[2], status: "M"}
		if s, ok := status[parts[2]]; ok {
			fi.status = s
		}
		if parts[0] != "-" {
			n, _ := strconv.Atoi(parts[0])
			fi.added = &n
		}
		if parts[1] != "-" {
			n, _ := strconv.Atoi(parts[1])
			fi.deleted = &n
		}
		files = append(files, fi)
	}
	return files, ""
}

func renderBody(rev, rev2 string, width int, themeName string, files []fileInfo, errMsg, back string) string {
	var th theme
	for _, t := range themes {
		if t.name == themeName {
			th = t
		}
	}
	if errMsg != "" {
		return fmt.Sprintf(`<p class="error">%s</p>`, pyEscape(errMsg))
	}
	if len(files) == 0 {
		return fmt.Sprintf("<p>No changed files (%s vs %s).</p>",
			pyEscape(rev), pyEscape(rev2))
	}
	seen := reviewedCopy(rev2)
	paths := make([]string, len(files))
	for i, f := range files {
		paths[i] = f.path
	}
	blobs := loadBlobs(rev, rev2, paths)
	t0 := time.Now()
	var out []string
	tmpdir, err := os.MkdirTemp("", "difft")
	if err != nil {
		return fmt.Sprintf(`<p class="error">%s</p>`, pyEscape(err.Error()))
	}
	defer os.RemoveAll(tmpdir)
	for i, f := range files {
		path := f.path
		base := filepath.Base(path)
		oldp := filepath.Join(tmpdir, "old", strconv.Itoa(i), base)
		newp := filepath.Join(tmpdir, "new", strconv.Itoa(i), base)
		for _, pd := range []struct {
			p    string
			data []byte
		}{{oldp, blobs[blobKey{rev, path}]}, {newp, blobs[blobKey{rev2, path}]}} {
			os.MkdirAll(filepath.Dir(pd.p), 0755)
			os.WriteFile(pd.p, pd.data, 0644)
		}
		// run from the new file's dir so difftastic's header shows the
		// bare basename instead of the temp path
		cwd := filepath.Dir(newp)
		relOld, _ := filepath.Rel(cwd, oldp)
		cmd := exec.Command("difft", "--color=always", "--width", strconv.Itoa(width),
			"--background", th.difftBg, relOld, base)
		cmd.Dir = cwd
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		runErr := cmd.Run()

		isDone := seen[path]
		grey := ""
		if isDone {
			grey = " done"
		}
		var cnt string
		if f.added == nil {
			cnt = `<span class="cnt">Bin</span>`
		} else {
			cnt = fmt.Sprintf(`<span class="cnt"><span class="add">+%d</span>`+
				`<span class="del">&minus;%d</span></span>`, *f.added, *f.deleted)
		}
		label := "reviewed"
		if isDone {
			label = "unreview"
		}
		toggle := fmt.Sprintf(`<a class="rev" href="/toggle?rev2=%s`+
			`&amp;path=%s&amp;back=%s">%s</a>`,
			urlQuote(rev2, false), urlQuote(path, false), urlQuote(back, false), label)
		head := fmt.Sprintf(`<h2 id="f%d" class="head%s">%s %s %s</h2>`,
			i, grey, pyEscape(path), cnt, toggle)
		if runErr != nil {
			txt := strings.TrimSpace(stderr.String())
			if txt == "" {
				txt = strings.TrimSpace(stdout.String())
			}
			out = append(out, head+fmt.Sprintf(`<p class="error">%s</p>`, pyEscape(txt)))
		} else {
			out = append(out, head+fmt.Sprintf(
				`<pre class="term%s" style="width:%dch">%s</pre>`,
				grey, width, ansiToHtml(stdout.String(), th.palette)))
		}
	}
	dt := time.Since(t0).Seconds()
	add, dele := 0, 0
	for _, f := range files {
		if f.added != nil {
			add += *f.added
		}
		if f.deleted != nil {
			dele += *f.deleted
		}
	}
	return fmt.Sprintf("<p>%d changed file(s) &mdash; %s vs %s &mdash; difftastic took %.2fs</p>",
		len(files), pyEscape(rev), pyEscape(rev2), dt) +
		fmt.Sprintf(`<p class="sum"><span class="add">+%d</span> `+
			`<span class="del">&minus;%d</span></p>`, add, dele) +
		strings.Join(out, "")
}

// commitMessages returns the full messages of the commits in the rev..rev2
// range; empty for worktree/index diffs.
func commitMessages(rev, rev2 string) []string {
	if rev == "worktree" || rev == "index" || rev2 == "worktree" || rev2 == "index" {
		return nil
	}
	out, err := git("log", "--pretty=format:rec\x1f%h %s%n%B", "--reverse", rev+".."+rev2)
	if err != nil {
		return nil
	}
	var msgs []string
	for _, m := range strings.Split(string(out), "rec\x1f") {
		if strings.TrimSpace(m) != "" {
			msgs = append(msgs, strings.TrimSpace(m))
		}
	}
	return msgs
}

func messagesHTML(rev, rev2 string) string {
	msgs := commitMessages(rev, rev2)
	if len(msgs) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(`<div class="msgs">`)
	for _, m := range msgs {
		b.WriteString(fmt.Sprintf(`<div class="msg">%s</div>`, pyEscape(m)))
	}
	b.WriteString("</div>")
	return b.String()
}

type leafInfo struct {
	name         string
	i            int
	path, status string
}

type treeNode struct {
	dirs  map[string]*treeNode
	files map[string]*leafInfo
}

// fileTree renders the nested list of changed files; leaves link to the diff
// anchors and carry an A/M/D badge.
func fileTree(files []fileInfo, rev2 string) string {
	rootNode := &treeNode{dirs: map[string]*treeNode{}, files: map[string]*leafInfo{}}
	for i, f := range files {
		node := rootNode
		parts := strings.Split(f.path, "/")
		for _, part := range parts[:len(parts)-1] {
			key := part + "/"
			if node.dirs[key] == nil {
				node.dirs[key] = &treeNode{dirs: map[string]*treeNode{}, files: map[string]*leafInfo{}}
			}
			node = node.dirs[key]
		}
		node.files[parts[len(parts)-1]] = &leafInfo{
			name: parts[len(parts)-1], i: i, path: f.path, status: f.status,
		}
	}
	done := reviewedCopy(rev2)
	return rootNode.render(0, done)
}

func lowerSort(names []string) {
	sort.SliceStable(names, func(a, b int) bool {
		return strings.ToLower(names[a]) < strings.ToLower(names[b])
	})
}

func (n *treeNode) render(depth int, done map[string]bool) string {
	var out []string
	pad := fmt.Sprintf("padding-left:%dpx", 12+depth*12)

	dirNames := make([]string, 0, len(n.dirs))
	for name := range n.dirs {
		dirNames = append(dirNames, name)
	}
	lowerSort(dirNames)
	for _, name := range dirNames {
		out = append(out, fmt.Sprintf(`<span class="dir" style="%s">%s/</span>`,
			pad, pyEscape(name[:len(name)-1])))
		out = append(out, n.dirs[name].render(depth+1, done))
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
			pyEscape(l.status), pyEscape(l.status))
		out = append(out, fmt.Sprintf(`<a href="#f%d"%s style="%s">%s %s</a>`,
			l.i, cls, pad, pyEscape(name), badge))
	}
	return strings.Join(out, "")
}

func options(entries []refEntry, current string) string {
	var b strings.Builder
	for _, e := range entries {
		sel := ""
		if e.value == current {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`,
			pyEscape(e.value), sel, pyEscape(e.label))
	}
	return b.String()
}

// pyEscape matches Python's html.escape(s, quote=True) byte for byte.
func pyEscape(s string) string {
	return strings.NewReplacer(
		"&", "&amp;", "<", "&lt;", ">", "&gt;",
		`"`, "&quot;", "'", "&#x27;").Replace(s)
}

// urlQuote mirrors urllib.parse: plus=true is quote_plus (space becomes +),
// plus=false is quote with safe="/".
func urlQuote(s string, plus bool) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9',
			c == '_', c == '.', c == '-', c == '~',
			c == '/' && !plus:
			b.WriteByte(c)
		case c == ' ' && plus:
			b.WriteByte('+')
		default:
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

const page = `<!doctype html>
<meta charset="utf-8">
<title>__TITLE__</title>
<style>
  body { margin: 0; font: 13px/1.5 ui-monospace, SFMono-Regular, Menlo, monospace; }
  body.theme-dracula { --bg:#282a36; --fg:#f8f8f2; --muted:#6272a4;
                       --border:#44475a; --error:#ff5555;
                       --add:#50fa7b; --del:#ff5555; --mod:#ffb86c; }
  body.theme-alucard { --bg:#fffbeb; --fg:#1f1f1f; --muted:#6c664b;
                       --border:#cfcfde; --error:#cb3a2a;
                       --add:#14710a; --del:#cb3a2a; --mod:#846e15; }
  body { background: var(--bg); color: var(--fg); }
  .bar { position: sticky; top: 0; z-index: 1; display: flex; flex-wrap: wrap;
         gap: 14px; align-items: center; padding: 10px 16px; background: var(--bg);
         border-bottom: 1px solid var(--border); font: 12px system-ui; }
  .bar label { color: var(--muted); display: flex; gap: 6px; align-items: center; }
  .bar select, .bar input { font: 12px ui-monospace, Menlo, monospace; color: var(--fg);
         background: var(--bg); border: 1px solid var(--border); border-radius: 6px;
         padding: 2px 6px; }
  .bar select[name="rev"], .bar select[name="rev2"] { max-width: 36ch; }
  h1 { font: 600 15px system-ui; margin: 16px 16px 4px; }
  h2 { font: 600 14px system-ui; margin: 22px 16px 6px;
       scroll-margin-top: calc(var(--barh, 44px) + 44px); }
  h2.head { position: sticky; top: var(--barh, 44px); z-index: 1;
            background: var(--bg); padding: 6px 0 4px; }
  p { margin: 8px 16px; }
  .error { color: var(--error); }
  .layout { display: flex; min-height: 100vh; }
  .side { flex: 0 0 260px; position: sticky; top: 0; height: 100vh;
          overflow-y: auto; border-right: 1px solid var(--border);
          padding: 10px 0; }
  .side a { display: block; padding: 3px 14px; color: var(--fg);
            text-decoration: none; white-space: nowrap; overflow: hidden;
            text-overflow: ellipsis; font-size: 12px; }
  .side a:hover { background: var(--border); }
  .side a.cur { background: var(--border); font-weight: 600; }
  .done { opacity: .4; }
  .rev { font: 11px system-ui; color: var(--muted); text-decoration: none;
         border: 1px solid var(--border); border-radius: 6px; padding: 1px 7px; }
  .rev:hover { color: var(--fg); }
  .files { flex: 0 0 220px; border-right: 1px solid var(--border); }
  .msgs { padding: 10px 12px; border-bottom: 1px solid var(--border);
          max-height: 40vh; overflow-y: auto; }
  .msg { font-size: 12px; overflow-wrap: anywhere; white-space: pre-wrap;
         margin-bottom: 8px; }
  .msg:last-child { margin-bottom: 0; }
  .st { font-size: 10px; font-weight: 600; }
  .stA { color: var(--add); }
  .stD { color: var(--del); }
  .stM { color: var(--mod); }
  .stT { color: var(--muted); }
  .cnt { font-size: 11px; font-weight: 400; }
  .cnt .add { color: var(--add); }
  .cnt .del { color: var(--del); }
  .cnt .add::after { content: " "; }
  p.sum { margin: 0 16px 8px; font-size: 12px; }
  p.sum .add { color: var(--add); }
  p.sum .del { color: var(--del); }
  .files .dir { display: block; padding: 3px 12px; color: var(--muted);
                white-space: nowrap; overflow: hidden; text-overflow: ellipsis;
                font-size: 12px; }
  .files a { padding-right: 8px; }
  .main { flex: 1; min-width: 0; }
  pre.term { margin: 0 16px 10px; padding: 12px; border: 1px solid var(--border);
             border-radius: 8px; overflow-x: auto;
             max-width: calc(100% - 32px); box-sizing: border-box;
             background: var(--bg); color: var(--fg);
             font: 12px/1.45 ui-monospace, SFMono-Regular, Menlo, monospace; }
</style>
<body class="theme-__THEME__">
<div class="layout">
<nav class="side">__SIDEBAR__</nav>
<nav class="side files">__MSGS____FILETREE__</nav>
<div class="main">
<form class="bar" method="get">
  <label>from <select name="rev" onchange="this.form.submit()">__REV_OPTS__</select></label>
  <label>to <select name="rev2" onchange="this.form.submit()">__REV2_OPTS__</select></label>
  <label>theme <select name="theme" onchange="this.form.submit()">__THEME_OPTS__</select></label>
  <label>width <input name="width" type="number" min="__WMIN__" max="__WMAX__"
         step="10" value="__WIDTH__" onchange="this.form.submit()"> ch</label>
</form>
<h1>__TITLE__</h1>
__BODY__
</div>
</div>
<script>
(function () {
  function setBarH() {
    var bar = document.querySelector(".bar");
    if (bar) {
      document.documentElement.style.setProperty("--barh",
                                                  bar.offsetHeight + "px");
    }
  }
  setBarH();
  window.addEventListener("resize", setBarH);

  document.addEventListener("click", function (e) {
    var a = e.target.closest("a.rev");
    if (!a) { return; }
    e.preventDefault();
    fetch(a.href + "&js=1")
      .then(function (r) { return r.json(); })
      .then(function (j) {
        var head = a.parentElement;
        var done = head.classList.toggle("done");
        var panel = head.nextElementSibling;
        if (panel) { panel.classList.toggle("done", done); }
        var tree = document.querySelector('.files a[href="#' + head.id + '"]');
        if (tree) { tree.classList.toggle("done", done); }
        a.textContent = done ? "unreview" : "reviewed";
        if (j.commit_done !== null && j.commit) {
          var c = document.querySelector(
            '.side a[data-commit="' + j.commit + '"]');
          if (c) { c.classList.toggle("done", j.commit_done); }
        }
      });
  });
})();
</script>
</body>
`

func handler(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	param := func(name, def string) string {
		if vs, ok := q[name]; ok && len(vs) > 0 {
			return vs[0]
		}
		return def
	}

	if r.URL.Path == "/toggle" {
		rev2, path := param("rev2", ""), param("path", "")
		if rev2 != "" && path != "" {
			toggleReview(rev2, path)
		}
		if param("js", "") == "1" {
			var commitID interface{}
			commitDone := false
			snap := reviewedSnapshot()
			for _, c := range commits {
				if c.hash == rev2 {
					commitID = rev2
					commitDone = len(c.files) > 0
					for _, p := range c.files {
						if !snap[c.hash][p] {
							commitDone = false
							break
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

	rev := param("rev", "HEAD")
	rev2 := param("rev2", "worktree")
	themeName := param("theme", defaultTheme)
	known := false
	for _, t := range themes {
		if t.name == themeName {
			known = true
		}
	}
	if !known {
		themeName = defaultTheme
	}
	width, err := strconv.Atoi(param("width", strconv.Itoa(widthDef)))
	if err != nil {
		width = widthDef
	}
	width = max(widthMin, min(widthMax, width))

	title := pyEscape("difftastic — " + rev + " vs " + rev2)
	files, ferr := changedFiles(rev, rev2)
	themeOpts := make([]refEntry, len(themes))
	for i, t := range themes {
		themeOpts[i] = refEntry{t.name, t.name}
	}
	p := page
	p = strings.ReplaceAll(p, "__TITLE__", title)
	p = strings.ReplaceAll(p, "__THEME__", themeName)
	p = strings.ReplaceAll(p, "__REV_OPTS__", options(refsList, rev))
	p = strings.ReplaceAll(p, "__REV2_OPTS__", options(refsList, rev2))
	p = strings.ReplaceAll(p, "__THEME_OPTS__", options(themeOpts, themeName))
	p = strings.ReplaceAll(p, "__WMIN__", strconv.Itoa(widthMin))
	p = strings.ReplaceAll(p, "__WMAX__", strconv.Itoa(widthMax))
	p = strings.ReplaceAll(p, "__WIDTH__", strconv.Itoa(width))
	p = strings.ReplaceAll(p, "__SIDEBAR__", sidebar(rev, rev2, width, themeName))
	p = strings.ReplaceAll(p, "__MSGS__", messagesHTML(rev, rev2))
	p = strings.ReplaceAll(p, "__FILETREE__", fileTree(files, rev2))
	p = strings.ReplaceAll(p, "__BODY__",
		renderBody(rev, rev2, width, themeName, files, ferr, r.URL.RequestURI()))

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write([]byte(p))
}

func main() {
	open := flag.Bool("open", false, "open the URL in a browser")
	flag.Parse()
	if flag.NArg() > 0 {
		if err := os.Chdir(flag.Arg(0)); err != nil {
			fmt.Fprintf(os.Stderr, "no such directory: %s\n", flag.Arg(0))
			os.Exit(1)
		}
	}
	out, err := git("rev-parse", "--show-toplevel")
	if err != nil {
		fmt.Fprintln(os.Stderr, "not inside a git repository")
		os.Exit(1)
	}
	root = strings.TrimSpace(string(out))
	loadCommits()
	loadReview()
	refsList = refs()

	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		ln, err = net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	url := fmt.Sprintf("http://127.0.0.1:%d/", ln.Addr().(*net.TCPAddr).Port)
	fmt.Printf("difftastic serving %s in %s (Ctrl-C to stop)\n", url, root)

	if *open {
		opener := "xdg-open"
		if runtime.GOOS == "darwin" {
			opener = "open"
		}
		exec.Command(opener, url).Run()
	}
	http.Serve(ln, http.HandlerFunc(handler))
}
