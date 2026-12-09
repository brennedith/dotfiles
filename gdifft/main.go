// Serve difftastic's terminal output for git changes over a local HTTP server.
//
// The program starts a server and opens a browser. Every request re-renders
// the diff server-side: query params pick the two sides (rev/rev2), difftastic's
// wrap width, syntax highlighting (syntax-highlight), context lines (context),
// and the theme (dracula/alucard), which drives both difftastic's palette and
// the page theme. Header controls are a plain GET form, so each change is a
// full server-side re-render.
//
// usage:
//
//	gdifft                  # serve the repo in the current directory
//	gdifft [-dir DIR] [-commits N] [REV [REV2]]
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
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
	widthMin   = 40
	widthMax   = 400
	widthDef   = 150
	contextDef = 3
	port       = 8765
)

var (
	root                    string // repo toplevel, set in main()
	defaultRev, defaultRev2 string // CLI-passed diff sides, used as page defaults
	refsList                []refEntry
	commits                 []commitInfo // newest first
	emptyTree               string       // diff base for the first commit, which has no parent

	reviewMu   sync.Mutex
	reviewFile string                     // reviewed-state JSON in the git dir
	reviewed   map[string]map[string]bool // content key -> set of reviewed paths

	keyMu sync.Mutex // guards commits[i].key / keyDone

	// commitsMu guards commits, refsList and emptyTree, which the page
	// handler reloads on every request; hold it across any read of them.
	commitsMu sync.Mutex
	commitCap int        // -commits cap reapplied on every commit-list reload
	extraRefs []refEntry // CLI-passed refs kept in the selects across reloads
)

type refEntry struct{ value, label string }

type commitInfo struct {
	hash, parent, label string
	subject             string
	files               []string
	key                 string // content key: git patch-id of the diff, stable across rebases
	keyDone             bool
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

// commitParent returns the commit's first parent; the empty tree for the
// first commit.
func commitParent(hash string) string {
	out, err := git("rev-parse", hash+"^")
	if err != nil {
		return strings.TrimSpace(string(mustGit("hash-object", "-t", "tree", "/dev/null")))
	}
	return strings.TrimSpace(string(out))
}

// commitContentKey is git patch-id for the commit's diff. It ignores line
// numbers and whitespace, so it is stable across rebases that don't change
// the diff; review state keyed by it survives history rewrites.
func commitContentKey(hash, parent string) string {
	out, err := git("diff", parent, hash)
	if err != nil {
		return ""
	}
	cmd := exec.Command("git", "patch-id", "--stable")
	cmd.Stdin = bytes.NewReader(out)
	stdout, err := cmd.Output()
	if err != nil {
		return ""
	}
	fields := strings.Fields(string(stdout))
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

// commitHashFor resolves rev to a full commit hash; false if it is not one.
func commitHashFor(rev string) (string, bool) {
	out, err := git("rev-parse", "--verify", rev+"^{commit}")
	if err != nil {
		return "", false
	}
	return strings.TrimSpace(string(out)), true
}

// ensureCommitKey computes and caches the content key for commits[i].
func ensureCommitKey(i int) string {
	keyMu.Lock()
	defer keyMu.Unlock()
	if commits[i].keyDone {
		return commits[i].key
	}
	commits[i].key = commitContentKey(commits[i].hash, commits[i].parent)
	commits[i].keyDone = true
	return commits[i].key
}

// ensureAllKeys computes the content key for every loaded commit that has none
// yet, in parallel.
func ensureAllKeys() {
	keyMu.Lock()
	missing := make([]int, 0, len(commits))
	for i := range commits {
		if !commits[i].keyDone {
			missing = append(missing, i)
		}
	}
	keyMu.Unlock()
	if len(missing) == 0 {
		return
	}
	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for _, i := range missing {
		sem <- struct{}{}
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			defer func() { <-sem }()
			key := commitContentKey(commits[i].hash, commits[i].parent)
			keyMu.Lock()
			if !commits[i].keyDone {
				commits[i].key = key
				commits[i].keyDone = true
			}
			keyMu.Unlock()
		}(i)
	}
	wg.Wait()
}

// contentKey resolves a diff side (worktree, index, HEAD, hash, branch) to the
// stable key used for review state. Pseudo-refs keep their raw key; a ref that
// resolves to a commit keys by the commit's content, so review state survives
// rebases; anything else keys by its raw string.
func contentKey(rev string) string {
	hash, ok := commitHashFor(rev)
	if !ok {
		return rev
	}
	for i := range commits {
		if commits[i].hash == hash {
			return ensureCommitKey(i)
		}
	}
	return commitContentKey(hash, commitParent(hash))
}

// loadCommits reads up to maxCommits commits (-1 = all) with their parents
// and files, newest first, replacing the loaded list. The first commit's
// parent is the empty tree: without it, diffing the branch's opening commit
// would fail instead of showing every file added.
func loadCommits(maxCommits int) {
	commitsMu.Lock()
	defer commitsMu.Unlock()
	loadCommitsLocked(maxCommits)
}

// loadCommitsLocked parses a fresh git log into commits and rebuilds
// refsList. Content keys carry over by hash, so a reload does not recompute
// patch-ids for commits it has already seen.
func loadCommitsLocked(maxCommits int) {
	emptyTree = strings.TrimSpace(string(mustGit("hash-object", "-t", "tree", "/dev/null")))
	keys := map[string]string{}
	for i := range commits {
		if commits[i].keyDone {
			keys[commits[i].hash] = commits[i].key
		}
	}
	commits = nil
	if maxCommits > 0 {
		args := []string{"log", "--pretty=format:commit\x1f%H\x1f%P\x1f%s", "--name-only",
			"-" + strconv.Itoa(maxCommits)}
		out := mustGit(args...)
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
					subject: parts[3],
					label:   parts[1][:7] + " " + parts[3],
				})
				cur = &commits[len(commits)-1]
			} else if line != "" && cur != nil {
				cur.files = append(cur.files, line)
			}
		}
	}
	for i := range commits {
		if k, ok := keys[commits[i].hash]; ok {
			commits[i].key, commits[i].keyDone = k, true
		}
	}
	ensureAllKeys()
	refsList = buildRefs()
}

// buildRefs lists the dropdown entries: the pseudo-refs, the commits, then
// any CLI-passed refs the commit window does not cover.
func buildRefs() []refEntry {
	entries := refs()
	for _, e := range extraRefs {
		found := false
		for _, r := range entries {
			if r.value == e.value {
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

// writeReviewFile persists the reviewed state, dropping empty keys.
func writeReviewFile() {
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

func toggleReview(rev2, path string) {
	key := contentKey(rev2)
	reviewMu.Lock()
	defer reviewMu.Unlock()
	if reviewed[key] == nil {
		reviewed[key] = map[string]bool{}
	}
	if reviewed[key][path] {
		delete(reviewed[key], path)
	} else {
		reviewed[key][path] = true
	}
	writeReviewFile()
}

func reviewedCopy(rev2 string) map[string]bool {
	key := contentKey(rev2)
	reviewMu.Lock()
	defer reviewMu.Unlock()
	dst := map[string]bool{}
	for p := range reviewed[key] {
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

// refs lists the dropdown entries: unstaged, staged, HEAD, then the commits.
func refs() []refEntry {
	entries := []refEntry{
		{"worktree", "unstaged"},
		{"index", "staged"},
		{"HEAD", "HEAD"},
	}
	for _, c := range commits {
		entries = append(entries, refEntry{c.hash, c.label})
	}
	return entries
}

// sidebar renders the commit list; clicking a commit diffs it against its
// parent. A commit greys out once every file in its own diff is reviewed. The
// unstaged and staged pseudo-refs sit at the top, matching the select order;
// their done state is computed against the canonical view (HEAD vs the
// pseudo-ref).
func sidebar(rev, rev2 string, width, context int, themeName, syntaxHighlight string) string {
	snap := reviewedSnapshot()
	ensureAllKeys()
	// resolve rev2 to a commit hash for the current-entry check; pseudo-refs
	// and unresolvable refs match nothing in the commit list
	reviewHash := rev2
	if h, ok := commitHashFor(rev2); ok {
		reviewHash = h
	}
	var items []string
	for _, ps := range []struct {
		value, label string
	}{
		{"worktree", "unstaged"},
		{"index", "staged"},
	} {
		files, _ := changedFiles("HEAD", ps.value)
		done := len(files) > 0
		for _, f := range files {
			if !snap[ps.value][f.path] {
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
		q := "rev=HEAD&rev2=" + urlQuote(ps.value, true) +
			"&width=" + strconv.Itoa(width) + "&theme=" + urlQuote(themeName, true) +
			"&syntax-highlight=" + urlQuote(syntaxHighlight, true) + "&context=" + strconv.Itoa(context)
		items = append(items, fmt.Sprintf(
			`<a href="/?%s" data-commit="%s"%s><span class="subj">%s</span></a>`,
			q, ps.value, cls, pyEscape(ps.label)))
	}
	for i, c := range commits {
		var classes []string
		if c.hash == reviewHash {
			classes = append(classes, "cur")
		}
		done := len(c.files) > 0
		if done {
			key := ensureCommitKey(i)
			for _, p := range c.files {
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
		q := "rev=" + urlQuote(c.parent, true) + "&rev2=" + urlQuote(c.hash, true) +
			"&width=" + strconv.Itoa(width) + "&theme=" + urlQuote(themeName, true) +
			"&syntax-highlight=" + urlQuote(syntaxHighlight, true) + "&context=" + strconv.Itoa(context)
		items = append(items, fmt.Sprintf(
			`<a href="/?%s" data-commit="%s"%s><span class="hash">%s</span><span class="subj">%s</span></a>`,
			q, c.hash, cls, pyEscape(c.hash[:7]), pyEscape(c.subject)))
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
		// write refs on a goroutine: a big diff would otherwise fill the
		// stdin pipe and block the write while the child blocks on stdout
		go func() {
			for _, k := range want {
				ref := k.spec + ":" + k.path
				if k.spec == "index" {
					ref = ":" + k.path
				}
				stdin.Write([]byte(ref + "\n"))
			}
			stdin.Close()
		}()
		reader := bufio.NewReader(stdout)
		for _, k := range want {
			header, err := reader.ReadString('\n')
			if err != nil {
				cmd.Process.Kill()
				break
			}
			if strings.Contains(header, "missing") {
				data[k] = nil // mark seen; the disk fallback must not overwrite
				continue
			}
			fields := strings.Fields(header)
			size, err := strconv.Atoi(fields[2])
			if err != nil {
				cmd.Process.Kill()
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
	switch {
	case rev == "worktree" && rev2 == "worktree", rev == "index" && rev2 == "index":
		return nil, ""
	case rev == "worktree" && rev2 == "index", rev == "index" && rev2 == "worktree":
		base = []string{} // working tree vs index
	case rev == "worktree":
		base = []string{rev2}
	case rev == "index":
		base = []string{rev2}
		cached = true
	case rev2 == "worktree":
		base = []string{rev}
	case rev2 == "index":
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
	// git diff skips untracked files; they are worktree content, so they are
	// added to any view that involves the worktree.
	if rev == "worktree" || rev2 == "worktree" {
		out, err := git("ls-files", "-z", "--others", "--exclude-standard")
		if err == nil {
			for _, path := range strings.Split(string(out), "\x00") {
				if path == "" {
					continue
				}
				data, err := os.ReadFile(filepath.Join(root, path))
				if err != nil {
					continue // deleted between ls-files and the read
				}
				if bytes.IndexByte(data[:min(len(data), 8000)], 0) >= 0 {
					files = append(files, fileInfo{path: path, status: "A"})
					continue
				}
				n := bytes.Count(data, []byte("\n"))
				zero := 0
				files = append(files, fileInfo{path: path, status: "A", added: &n, deleted: &zero})
			}
		}
	}
	return files, ""
}

// unownedOwner labels the chip that gathers changed files no CODEOWNERS
// pattern claims an owner for.
const unownedOwner = "unowned"

// codeOwnerCandidates are the places GitHub looks for a CODEOWNERS file, in
// order; the first one found wins.
var codeOwnerCandidates = []string{"CODEOWNERS", "docs/CODEOWNERS", ".github/CODEOWNERS"}

// ownerRule is one CODEOWNERS line. A line without owners is a rule with
// none: GitHub lets such a line claim files and assign nobody, so a file it
// matches last ends up unowned.
type ownerRule struct {
	re     *regexp.Regexp
	owners []string
}

// parseCodeOwners parses CODEOWNERS content into rules, in file order. A
// comment runs from a field starting with # to the end of the line, so
// whole-line and inline comments share one rule; blank lines drop out.
func parseCodeOwners(text string) []ownerRule {
	var rules []ownerRule
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		for i, f := range fields {
			if strings.HasPrefix(f, "#") {
				fields = fields[:i]
				break
			}
		}
		if len(fields) == 0 {
			continue
		}
		re := compileOwnerPattern(fields[0])
		if re == nil {
			continue
		}
		rules = append(rules, ownerRule{re: re, owners: fields[1:]})
	}
	return rules
}

// compileOwnerPattern turns one CODEOWNERS pattern into a matcher. It
// follows GitHub's gitignore-style syntax minus the forms GitHub rejects:
// no "!" negation, no "[...]" character ranges, no "\" escapes.
//
//   - a pattern with no internal "/" matches at any directory depth, one
//     with an internal "/" is relative to the repository root
//   - "**" crosses directories, "*" and "?" stay within one
//   - a trailing "/" or "/**" matches everything inside the directory
//   - a pattern ending in a literal segment also matches everything inside
//     a directory of that name, so "**/logs" owns files under any logs
//     directory
func compileOwnerPattern(pattern string) *regexp.Regexp {
	p := pattern
	contents := false
	for {
		if strings.HasSuffix(p, "/") {
			contents = true
			p = strings.TrimSuffix(p, "/")
			continue
		}
		if strings.HasSuffix(p, "/**") {
			contents = true
			p = strings.TrimSuffix(p, "/**")
			continue
		}
		break
	}
	if p == "" { // "/" or "/**" own every file
		return regexp.MustCompile("^.*$")
	}
	segs := strings.Split(p, "/")
	if segs[0] == "" { // a leading "/" anchors at the root
		segs = segs[1:]
	}
	anchored := strings.Contains(p, "/")
	if last := segs[len(segs)-1]; !strings.ContainsAny(last, "*?") {
		contents = true
	}
	var b strings.Builder
	b.WriteString("^")
	if !anchored {
		b.WriteString("(?:.*/)?")
	}
	prevStar := false
	for i, seg := range segs {
		last := i == len(segs)-1
		if seg == "**" {
			if last {
				if i > 0 && !prevStar {
					b.WriteString("/")
				}
				b.WriteString(".*")
			} else {
				b.WriteString("(?:.*/)?")
			}
			prevStar = !last
			continue
		}
		if i > 0 && !prevStar {
			b.WriteString("/")
		}
		b.WriteString(ownerGlob(seg))
		prevStar = false
	}
	if contents {
		b.WriteString("(?:/.*)?")
	}
	b.WriteString("$")
	re, err := regexp.Compile(b.String())
	if err != nil {
		return nil
	}
	return re
}

// ownerGlob escapes one path segment of a pattern: "*" any run of
// characters within the segment, "?" one character, everything else literal.
func ownerGlob(seg string) string {
	var b, lit strings.Builder
	flush := func() {
		if lit.Len() > 0 {
			b.WriteString(regexp.QuoteMeta(lit.String()))
			lit.Reset()
		}
	}
	for i := 0; i < len(seg); i++ {
		switch seg[i] {
		case '*':
			flush()
			if i+1 < len(seg) && seg[i+1] == '*' {
				for i+1 < len(seg) && seg[i+1] == '*' {
					i++
				}
				b.WriteString(".*")
			} else {
				b.WriteString("[^/]*")
			}
		case '?':
			flush()
			b.WriteString("[^/]")
		default:
			lit.WriteByte(seg[i])
		}
	}
	flush()
	return b.String()
}

// codeOwnersFor returns the owners of a path: the owners of the last rule
// whose pattern matches it (GitHub's last-match-wins), nil when no rule
// matches or that rule names no owners.
func codeOwnersFor(rules []ownerRule, path string) []string {
	for i := len(rules) - 1; i >= 0; i-- {
		if rules[i].re.MatchString(path) {
			return rules[i].owners
		}
	}
	return nil
}

// codeOwnerRules loads and parses the repository's CODEOWNERS file, read
// from the worktree on every call so dropping the file in needs no restart;
// found is false when the repository has none.
func codeOwnerRules() ([]ownerRule, bool) {
	for _, cand := range codeOwnerCandidates {
		data, err := os.ReadFile(filepath.Join(root, cand))
		if err != nil {
			continue
		}
		return parseCodeOwners(string(data)), true
	}
	return nil, false
}

// ownerChips renders the stats-row chips for the served repository's
// CODEOWNERS file; "" when the repository has none. Each chip carries one
// owner, the number of changed files it owns and their summed line counts; a
// line naming several owners counts the file under each. Files no pattern
// claims gather under "unowned". Order: files owned descending, ties
// alphabetically.
func ownerChips(files []fileInfo) string {
	rules, found := codeOwnerRules()
	if !found {
		return ""
	}
	type totals struct{ files, add, del int }
	byOwner := map[string]*totals{}
	for _, f := range files {
		owners := codeOwnersFor(rules, f.path)
		if len(owners) == 0 {
			owners = []string{unownedOwner}
		}
		for _, o := range owners {
			t := byOwner[o]
			if t == nil {
				t = &totals{}
				byOwner[o] = t
			}
			t.files++
			if f.added != nil {
				t.add += *f.added
			}
			if f.deleted != nil {
				t.del += *f.deleted
			}
		}
	}
	names := make([]string, 0, len(byOwner))
	for name := range byOwner {
		names = append(names, name)
	}
	sort.Slice(names, func(i, j int) bool {
		if byOwner[names[i]].files != byOwner[names[j]].files {
			return byOwner[names[i]].files > byOwner[names[j]].files
		}
		return names[i] < names[j]
	})
	var b strings.Builder
	for _, name := range names {
		t := byOwner[name]
		cls := "stat-chip"
		if name == unownedOwner {
			cls += " muted"
		}
		fmt.Fprintf(&b, `<span class="%s" data-owner="%s"><span class="co">%s</span> &middot; %d file(s) &middot; <span class="add">+%d</span> <span class="del">&minus;%d</span></span>`,
			cls, pyEscape(name), pyEscape(name), t.files, t.add, t.del)
	}
	return b.String()
}

// ownerAttrs renders the data-path and data-owners attributes a file element
// carries so the page can filter it to one chip's files; "" when the
// repository has no CODEOWNERS file.
func ownerAttrs(rules []ownerRule, found bool, path string) string {
	if !found {
		return ""
	}
	owners := codeOwnersFor(rules, path)
	if len(owners) == 0 {
		owners = []string{unownedOwner}
	}
	return ` data-path="` + pyEscape(path) + `" data-owners="` + pyEscape(strings.Join(owners, " ")) + `"`
}

// dirPrefixAttr renders the data-prefix attribute a directory label carries
// so the page can hide it when no visible file sits under it.
func dirPrefixAttr(prefix string, found bool) string {
	if !found {
		return ""
	}
	return ` data-prefix="` + pyEscape(prefix) + `"`
}

// sectionHead renders the sticky header bar for one file section.
func sectionHead(i int, f fileInfo, isDone bool, rev, rev2, back string) string {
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
		urlQuote(rev2, false), urlQuote(f.path, false), urlQuote(back, false), label)
	return fmt.Sprintf(`<h2 id="f%d" class="head%s">%s %s %s</h2>`,
		i, grey, pyEscape(f.path), cnt, toggle)
}

// renderWrap renders the diff for one file as the <div class="wrap"> fragment,
// or an error line when difft fails. i keeps the tmpdir subdirectories unique.
func renderWrap(rev, rev2, path string, i int, blobs map[blobKey][]byte, th theme, width, context int, syntaxHighlight string, tmpdir string) string {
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
		"--background", th.difftBg,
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
		return fmt.Sprintf(`<div class="error-line">%s</div>`, pyEscape(txt))
	}
	return fmt.Sprintf(`<div class="wrap"><div class="wrap-inner"><pre class="term" style="width:%dch">%s</pre></div></div>`,
		width, ansiToHtml(stdout.String(), th.palette))
}

// eagerSections is how many sections render their diff eagerly on page load;
// the rest load as they scroll near the viewport.
const eagerSections = 10

func renderBody(rev, rev2 string, width, context int, themeName, syntaxHighlight string, files []fileInfo, errMsg, back string) string {
	var th theme
	for _, t := range themes {
		if t.name == themeName {
			th = t
		}
	}
	if errMsg != "" {
		return fmt.Sprintf(`<div class="error-card">%s</div>`, pyEscape(errMsg))
	}
	if len(files) == 0 {
		return fmt.Sprintf(
			`<div class="empty-card"><span class="empty-icon">&#10003;</span><p>No changed files (%s vs %s).</p></div>`,
			pyEscape(refLabel(rev)), pyEscape(refLabel(rev2)))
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
		return fmt.Sprintf(`<div class="error-card">%s</div>`, pyEscape(err.Error()))
	}
	defer os.RemoveAll(tmpdir)
	rules, found := codeOwnerRules()
	var items []treeItem
	flattenTree(buildTree(files), 0, &items)
	// reviewed sections never render their diff — headers only
	eager := eagerSections
	for _, item := range items {
		if item.dir {
			out = append(out, fmt.Sprintf(`<div class="dir"%s style="padding-left:%dpx">%s/</div>`,
				dirPrefixAttr(item.prefix, found), 12+item.depth*12, pyEscape(strings.TrimSuffix(item.name, "/"))))
			continue
		}
		l := item.leaf
		f := files[l.i]
		isDone := seen[f.path]
		head := sectionHead(l.i, f, isDone, rev, rev2, back)
		dataDiff := fmt.Sprintf("/diff?rev=%s&rev2=%s&path=%s&theme=%s&width=%d&syntax-highlight=%s&context=%d",
			urlQuote(rev, false), urlQuote(rev2, false), urlQuote(f.path, false), urlQuote(themeName, false), width, urlQuote(syntaxHighlight, false), context)
		attrs := ownerAttrs(rules, found, f.path)
		if isDone {
			// reviewed sections never render their diff — headers only; the
			// URL is kept so un-reviewing can fetch it
			out = append(out, fmt.Sprintf(`<div class="file-sec" data-diff="%s"%s>%s</div>`,
				pyEscape(dataDiff), attrs, head))
			continue
		}
		if eager > 0 {
			eager--
			out = append(out, fmt.Sprintf(`<div class="file-sec" data-diff="%s"%s>%s%s</div>`,
				pyEscape(dataDiff), attrs, head, renderWrap(rev, rev2, f.path, l.i, blobs, th, width, context, syntaxHighlight, tmpdir)))
			continue
		}
		out = append(out, fmt.Sprintf(`<div class="file-sec" data-diff="%s"%s>%s`+
			`<div class="wrap pending"><div class="wrap-inner"><div class="pending-line">Loading diff&hellip;</div></div></div></div>`,
			pyEscape(dataDiff), attrs, head))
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
	return fmt.Sprintf(`<div class="stats"><span class="stat-chip">%d changed file(s) &middot; took %.2fs</span>`+
		`<span class="stat-chip add">+%d</span>`+
		`<span class="stat-chip del">&minus;%d</span>%s</div>`,
		len(files), dt, add, dele, ownerChips(files)) +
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
func buildTree(files []fileInfo) *treeNode {
	rootNode := &treeNode{dirs: map[string]*treeNode{}, files: map[string]*leafInfo{}}
	for i, f := range files {
		node := rootNode
		prefix := ""
		parts := strings.Split(f.path, "/")
		for _, part := range parts[:len(parts)-1] {
			key := part + "/"
			if node.dirs[key] == nil {
				node.dirs[key] = &treeNode{prefix: prefix + key, dirs: map[string]*treeNode{}, files: map[string]*leafInfo{}}
			}
			node = node.dirs[key]
			prefix += key
		}
		node.files[parts[len(parts)-1]] = &leafInfo{
			name: parts[len(parts)-1], i: i, path: f.path, status: f.status,
			added: f.added, deleted: f.deleted,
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
func fileTree(files []fileInfo, rev2 string) string {
	done := reviewedCopy(rev2)
	rules, found := codeOwnerRules()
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
			dirPrefixAttr(n.dirs[name].prefix, found), pad, pyEscape(name[:len(name)-1])))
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
			pyEscape(l.status), pyEscape(l.status))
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
			l.i, cls, ownerAttrs(rules, found, l.path), pad, pyEscape(name), pyEscape(name), count, badge))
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

// Positional args are refs. A path that exists on disk is a misuse of -dir:
// it would only surface git's raw error in the error card, so reject it.
// Unknown refs are left as-is.
func validatePositional(arg string) error {
	if _, err := git("rev-parse", "--verify", arg+"^{commit}"); err == nil {
		return nil
	}
	fi, err := os.Stat(arg)
	if err != nil {
		return nil
	}
	if fi.IsDir() {
		return fmt.Errorf("%s is a directory, not a ref; use -dir DIR to serve another repository", arg)
	}
	return fmt.Errorf("%s is a file, not a ref", arg)
}

// resolveRef expands a short hash to its full form; worktree, index and HEAD
// pass through unchanged. An unknown ref is left as-is — the diff will fail
// and the error card says why.
func resolveRef(s string) string {
	if s == "worktree" || s == "index" || s == "HEAD" {
		return s
	}
	out, err := git("rev-parse", "--verify", s)
	if err != nil {
		return s
	}
	return strings.TrimSpace(string(out))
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
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>__TITLE__</title>
<style>
  :root {
    --barh: 57px;
    --radius: 12px;
    --mono: ui-monospace, SFMono-Regular, Menlo, monospace;
    --sans: system-ui, -apple-system, "Segoe UI", sans-serif;
  }
  body.theme-dracula {
    --bg: #13131b; --panel: #1b1b26; --panel2: #17171f; --border: #2b2b3c;
    --fg: #e9e9f5; --muted: #8f92a8;
    --accent: #a78bfa; --accent-dim: rgba(167, 139, 250, .16);
    --add: #4ade80; --del: #fb7185; --mod: #fbbf24; --error: #fb7185;
    --code-bg: #0f0f17;
    --shadow: 0 1px 2px rgba(0,0,0,.4), 0 10px 28px rgba(0,0,0,.28);
    --track: #262633;
  }
  body.theme-alucard {
    --bg: #f6f2e9; --panel: #ffffff; --panel2: #fbf8f1; --border: #e6dfcb;
    --fg: #2b2619; --muted: #6f6a58;
    --accent: #644ac9; --accent-dim: rgba(100, 74, 201, .13);
    --add: #14710a; --del: #cb3a2a; --mod: #846e15; --error: #cb3a2a;
    --code-bg: #fffdf6;
    --shadow: 0 1px 2px rgba(90,70,20,.08), 0 10px 28px rgba(90,70,20,.10);
    --track: #e9e2d0;
  }
  * { box-sizing: border-box; }
  html { scroll-behavior: smooth; }
  body {
    margin: 0; background: var(--bg); color: var(--fg);
    font: 14px/1.5 var(--sans);
  }
  :focus-visible { outline: 2px solid var(--accent); outline-offset: 2px; border-radius: 6px; }

  .bar {
    position: sticky; top: 0; z-index: 20;
    display: flex; align-items: center; gap: 14px; flex-wrap: wrap;
    padding: 10px 18px;
    background: color-mix(in srgb, var(--bg) 82%, transparent);
    backdrop-filter: blur(14px); -webkit-backdrop-filter: blur(14px);
    border-bottom: 1px solid var(--border);
  }
  .brand { display: flex; align-items: center; gap: 9px; font: 700 15px var(--sans); letter-spacing: -.01em; white-space: nowrap; }
  .logo {
    width: 26px; height: 26px; border-radius: 8px; display: grid; place-items: center;
    background: var(--accent); color: #12101c;
    font: 700 12px var(--mono);
    box-shadow: 0 0 0 1px rgba(0,0,0,.15) inset;
  }
  .bar-form { display: flex; align-items: center; gap: 10px; flex-wrap: wrap; }
  .bar label {
    display: flex; align-items: center; gap: 6px; white-space: nowrap;
    color: var(--muted); font-size: 10.5px; font-weight: 700;
    text-transform: uppercase; letter-spacing: .07em;
  }
  .bar select, .bar input {
    appearance: none; -webkit-appearance: none;
    font: 12.5px var(--mono); color: var(--fg);
    background: var(--panel); border: 1px solid var(--border); border-radius: 8px;
    padding: 6px 10px; cursor: pointer;
  }
  .bar select {
    padding-right: 26px;
    background-image: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' width='10' height='6' viewBox='0 0 10 6'%3E%3Cpath d='M1 1l4 4 4-4' fill='none' stroke='%238f92a8' stroke-width='1.6' stroke-linecap='round' stroke-linejoin='round'/%3E%3C/svg%3E");
    background-repeat: no-repeat; background-position: right 9px center;
  }
  .bar select:hover, .bar input:hover { border-color: var(--accent); }
  .bar select:focus, .bar input:focus { outline: none; border-color: var(--accent); box-shadow: 0 0 0 3px var(--accent-dim); }
  .bar select[name="rev"], .bar select[name="rev2"] { max-width: 38ch; }
  .switch-btn {
    align-self: center; width: 28px; height: 28px; flex: 0 0 auto;
    display: grid; place-items: center; cursor: pointer;
    background: var(--panel); border: 1px solid var(--border); border-radius: 8px;
    color: var(--muted); font-size: 15px; line-height: 1;
    transition: all .15s ease;
  }
  .switch-btn:hover { border-color: var(--accent); color: var(--fg); }
  .bar input[name="width"], .bar input[name="context"] { width: 62px; cursor: text; }
  .bar .unit { color: var(--muted); font-size: 11px; font-weight: 600; letter-spacing: 0; text-transform: none; }
  .review-box {
    flex: 0 0 auto;
    padding: 12px 14px 11px; border-bottom: 1px solid var(--border);
    background: var(--panel2);
  }
  .review-head { font-size: 10.5px; font-weight: 700; text-transform: uppercase; letter-spacing: .09em; color: var(--muted); margin-bottom: 8px; }
  .review-row { display: flex; align-items: center; gap: 10px; }
  .progress-text { font-size: 12px; font-weight: 600; color: var(--fg); font-variant-numeric: tabular-nums; white-space: nowrap; }
  .progress-track { flex: 1; height: 6px; border-radius: 999px; background: var(--track); overflow: hidden; }
  .progress-fill { display: block; height: 100%; width: 0; background: var(--add); border-radius: 999px; transition: width .25s ease; }

  .layout { display: grid; grid-template-columns: 272px minmax(0, 1fr); align-items: start; }
  .side {
    position: sticky; top: var(--barh); height: calc(100vh - var(--barh));
    display: flex; flex-direction: column; overflow: hidden;
    border-right: 1px solid var(--border);
    background: var(--panel2);
  }
  .side-sections { flex: 1 1 auto; min-height: 0; display: flex; flex-direction: column; }
  .files-sec { flex: 0 0 65%; min-height: 0; display: flex; flex-direction: column; }
  .commits-sec { flex: 1 1 35%; min-height: 0; display: flex; flex-direction: column; }
  .files, .commits { flex: 1 1 auto; min-height: 0; overflow-y: auto; padding-bottom: 10px; }
  .side.no-files .files-sec { display: none; }
  .side.no-files .commits-sec { flex: 1 1 auto; }
  .side.no-files .commits-head { border-top: none; margin-top: 0; }
  .side-head {
    flex: 0 0 auto;
    padding: 12px 16px 8px; font-size: 10.5px; font-weight: 700;
    text-transform: uppercase; letter-spacing: .09em; color: var(--muted);
  }

  .side a.commit {
    display: flex; align-items: center; gap: 9px; margin: 2px 8px;
    padding: 7px 10px; border-radius: 9px; color: var(--fg); text-decoration: none;
    font-size: 12.5px; transition: background .12s ease;
  }
  .side a.commit:hover { background: var(--accent-dim); }
  .side a.commit.cur { background: var(--accent-dim); font-weight: 600; box-shadow: inset 2px 0 0 var(--accent); }
  .side a.commit.done { opacity: .55; }
  .side a.commit.done::after { content: "\2713"; margin-left: auto; color: var(--add); font-weight: 700; }
  .side a.commit .hash { font: 600 11px var(--mono); color: var(--accent); background: var(--accent-dim); border-radius: 5px; padding: 2px 5px; flex: 0 0 auto; }
  .side a.commit .subj { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }

  .msgs { margin: 0 0 16px; padding-bottom: 16px; border-bottom: 1px solid var(--border); }
  .msgs::before { content: "Messages"; display: block; margin-bottom: 10px; font-size: 10.5px; font-weight: 700; text-transform: uppercase; letter-spacing: .09em; color: var(--muted); }
  .msg { font-size: 13px; line-height: 1.55; overflow-wrap: anywhere; white-space: pre-wrap; margin-bottom: 12px; color: var(--fg); border-left: 3px solid var(--accent); padding-left: 12px; }
  .msg:last-child { margin-bottom: 0; }

  .files .dir { display: block; padding: 8px 16px 3px; color: var(--muted); font-size: 11px; font-weight: 700; letter-spacing: .02em; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
  .files-count { font-size: 10px; font-weight: 700; color: var(--accent); background: var(--accent-dim); border-radius: 999px; padding: 1px 7px; letter-spacing: 0; vertical-align: 1px; }
  .commits-head { border-top: 1px solid var(--border); padding-top: 12px; }
  .files a { display: flex; align-items: center; gap: 8px; margin: 2px 8px; padding: 6px 10px; border-radius: 8px; color: var(--fg); text-decoration: none; font: 12.5px var(--mono); transition: background .12s ease; }
  .files a:hover { background: var(--accent-dim); }
  .files a.done { opacity: .5; }
  .files a.done::after { content: "\2713"; margin-left: auto; color: var(--add); }
  .files a .fname { flex: 1 1 auto; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .files a .fcount { font-size: 11px; color: var(--muted); font-variant-numeric: tabular-nums; white-space: nowrap; flex: 0 0 auto; }
  .files a .fcount .add { color: var(--add); font-weight: 700; }
  .files a .fcount .del { color: var(--del); font-weight: 700; }
  .tip {
    position: fixed; z-index: 100; pointer-events: none; display: none;
    background: var(--panel); border: 1px solid var(--border); border-radius: 6px;
    padding: 5px 10px; font: 12px var(--mono); color: var(--fg);
    box-shadow: var(--shadow); max-width: 70vw; white-space: pre-wrap; overflow-wrap: anywhere;
  }
  .st { font-size: 10px; font-weight: 800; border-radius: 5px; padding: 1px 6px; flex: 0 0 auto; letter-spacing: .03em; }
  .stA { color: var(--add); background: color-mix(in srgb, var(--add) 15%, transparent); }
  .stD { color: var(--del); background: color-mix(in srgb, var(--del) 15%, transparent); }
  .stM { color: var(--mod); background: color-mix(in srgb, var(--mod) 15%, transparent); }
  .stT { color: var(--muted); background: color-mix(in srgb, var(--muted) 15%, transparent); }

  .main { min-width: 0; padding: 0 22px 48px; }
  .main h1 { font: 700 21px/1.25 var(--sans); letter-spacing: -.02em; margin: 22px 0 12px; }

  .stats { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; margin: 0 0 6px; }
  .stat-chip { display: inline-flex; align-items: center; gap: 6px; background: var(--panel); border: 1px solid var(--border); border-radius: 999px; padding: 4px 13px; font-size: 12px; font-weight: 600; color: var(--fg); }
  .stat-chip.add { color: var(--add); }
  .stat-chip.del { color: var(--del); }
  .stat-chip.muted { color: var(--muted); font-weight: 500; }
  .stat-chip .co { color: var(--accent); }
  .stat-chip .add { color: var(--add); }
  .stat-chip .del { color: var(--del); }
  .stat-chip[data-owner] { cursor: pointer; }
  .stat-chip.active { border-color: var(--accent); background: var(--accent-dim); }

  .file-sec {
    margin: 22px 0 10px; border: 1px solid var(--border); border-radius: var(--radius);
    background: var(--code-bg); box-shadow: var(--shadow);
  }
  .file-sec h2 {
    position: sticky; top: var(--barh); z-index: 10;
    display: flex; align-items: center; gap: 12px; flex-wrap: wrap;
    font: 600 13.5px var(--sans); margin: 0; padding: 9px 14px;
    background: var(--panel); border-bottom: 1px solid var(--border);
    border-radius: 11px 11px 0 0;
    scroll-margin-top: calc(var(--barh) + 70px);
  }
  .file-sec h2.stuck { border-radius: 0; }
  .file-sec:has(.wrap.collapsed) h2 { position: static; border-bottom: none; border-radius: calc(var(--radius) - 1px); }
  .file-sec h2 .path { font: 600 13px var(--mono); color: var(--fg); word-break: break-all; }
  .file-sec h2 .cnt { font-size: 12px; color: var(--muted); font-variant-numeric: tabular-nums; }
  .file-sec h2 .cnt .add { color: var(--add); font-weight: 700; }
  .file-sec h2 .cnt .del { color: var(--del); font-weight: 700; }
  .file-sec h2 .cnt .add::after { content: " "; }
  .file-sec h2.done .rev { color: var(--add); border-color: color-mix(in srgb, var(--add) 45%, transparent); background: color-mix(in srgb, var(--add) 12%, transparent); }
  .file-sec h2.done .rev::before { content: "\2713 "; }
  .file-sec h2.done .path, .file-sec h2.done .cnt { opacity: .55; }
  .file-sec .error-line { border-left: none; border-radius: 0; margin: 0; }
  .file-sec:has(> h2:only-child) h2 { position: static; border-bottom: none; border-radius: calc(var(--radius) - 1px); }
  .main .dir { padding: 18px 4px 4px; color: var(--muted); font: 700 11px var(--sans); letter-spacing: .07em; text-transform: uppercase; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
  .pending-line { padding: 20px 16px; color: var(--muted); font: 12px var(--mono); }
  .wrap { display: grid; grid-template-rows: 1fr; transition: grid-template-rows .3s ease, opacity .3s ease; }
  .wrap.collapsed { grid-template-rows: 0fr; opacity: 0; }
  .wrap-inner { min-height: 0; overflow: hidden; }
  .wrap-inner pre.term { overflow-x: auto; }

  .rev { font: 600 11px var(--sans); color: var(--muted); text-decoration: none; background: var(--bg); border: 1px solid var(--border); border-radius: 999px; padding: 4px 13px; margin-left: auto; transition: all .15s ease; }
  .rev:hover { color: var(--fg); border-color: var(--accent); }

  pre.term {
    margin: 0; padding: 14px 16px; max-width: 100%;
    overflow-x: auto; background: transparent;
    font: 12.5px/1.55 var(--mono); color: var(--fg);
  }
  .error-card { margin: 4px 0 12px; border: 1px solid color-mix(in srgb, var(--error) 40%, transparent); background: color-mix(in srgb, var(--error) 10%, transparent); color: var(--error); border-radius: var(--radius); padding: 14px 16px; font-size: 13px; white-space: pre-wrap; overflow-wrap: anywhere; }
  .error-line { border-left: 3px solid var(--error); background: color-mix(in srgb, var(--error) 8%, transparent); color: var(--error); border-radius: 6px; padding: 10px 12px; font-size: 12.5px; white-space: pre-wrap; overflow-wrap: anywhere; margin-bottom: 8px; }
  .empty-card { margin: 10px 0 12px; border: 1px dashed var(--border); border-radius: var(--radius); padding: 52px 24px; text-align: center; color: var(--muted); }
  .empty-card p { margin: 10px 0 0; font-size: 13.5px; }
  .empty-icon { display: block; font-size: 30px; color: var(--add); }

  .files::-webkit-scrollbar, .commits::-webkit-scrollbar, .main::-webkit-scrollbar, pre.term::-webkit-scrollbar { width: 10px; height: 10px; }
  .files::-webkit-scrollbar-thumb, .commits::-webkit-scrollbar-thumb, .main::-webkit-scrollbar-thumb, pre.term::-webkit-scrollbar-thumb { background: var(--border); border-radius: 999px; border: 2px solid transparent; background-clip: content-box; }
  .files::-webkit-scrollbar-track, .commits::-webkit-scrollbar-track, pre.term::-webkit-scrollbar-track { background: transparent; }

  @media (max-width: 980px) {
    .layout { grid-template-columns: 230px minmax(0, 1fr); }
    .side .files-sec { display: none; }
  }
</style>
<body class="theme-__THEME__">
<header class="bar">
  <div class="brand"><span class="logo">&gt;_</span><span>gdifft</span></div>
  <form class="bar-form" method="get">
    <label>from <select name="rev" onchange="this.form.submit()">__REV_OPTS__</select></label>
    <button type="button" class="switch-btn" title="Switch sides">&#8646;</button>
    <label>to <select name="rev2" onchange="this.form.submit()">__REV2_OPTS__</select></label>
    <label>theme <select name="theme" onchange="this.form.submit()">__THEME_OPTS__</select></label>
    <label>syntax <select name="syntax-highlight" onchange="this.form.submit()">__SYNTAX_OPTS__</select></label>
    <label>context <input name="context" type="number" step="1" value="__CONTEXT__" onchange="this.form.submit()"> <span class="unit">ln</span></label>
    <label>width <input name="width" type="number" min="__WMIN__" max="__WMAX__" step="10" value="__WIDTH__" onchange="this.form.submit()"> <span class="unit">ch</span></label>
  </form>
</header>
<div class="layout">
  <nav class="side" aria-label="Files and commits">
    <div class="review-box" id="progress">
      <div class="review-head">Review</div>
      <div class="review-row">
        <span class="progress-text"></span>
        <span class="progress-track"><span class="progress-fill"></span></span>
      </div>
    </div>
    <div class="side-sections">
      <div class="files-sec">
        <div class="side-head files-head">Files <span class="files-count">__FILECOUNT__</span></div>
        <div class="files">__FILETREE__</div>
      </div>
      <div class="commits-sec">
        <div class="side-head commits-head">Commits</div>
        <div class="commits">__SIDEBAR__</div>
      </div>
    </div>
  </nav>
  <main class="main">
    <h1>__TITLE__</h1>
    __MSGS__
    __BODY__
  </main>
</div>
<script>
(function () {
  function setBarH() {
    var bar = document.querySelector(".bar");
    if (bar) {
      document.documentElement.style.setProperty("--barh", bar.offsetHeight + "px");
    }
  }
  setBarH();
  window.addEventListener("resize", setBarH);

  function updateStuck() {
    var barh = parseFloat(getComputedStyle(document.documentElement).getPropertyValue("--barh")) || 90;
    var heads = document.querySelectorAll(".file-sec h2");
    for (var i = 0; i < heads.length; i++) {
      var h = heads[i];
      var r = h.getBoundingClientRect();
      h.classList.toggle("stuck", r.top <= barh + 1 && h.closest(".file-sec").getBoundingClientRect().bottom > barh + 20);
    }
  }
  window.addEventListener("scroll", updateStuck, { passive: true });
  updateStuck();

  var tip = document.createElement("div");
  tip.className = "tip";
  document.body.appendChild(tip);
  var tipTarget = null;
  function showTip(el) {
    tip.textContent = el.getAttribute("data-tip");
    tip.style.display = "block";
    var r = el.getBoundingClientRect();
    var tw = tip.offsetWidth, th = tip.offsetHeight;
    var left = Math.max(8, Math.min(r.left, window.innerWidth - tw - 8));
    var top = r.bottom + 6;
    if (top + th > window.innerHeight - 8) { top = r.top - th - 6; }
    tip.style.left = left + "px";
    tip.style.top = top + "px";
  }
  function hideTip() { tip.style.display = "none"; }
  document.addEventListener("mouseover", function (e) {
    var el = e.target.closest ? e.target.closest("[data-tip]") : null;
    if (el === tipTarget) { return; }
    tipTarget = el;
    if (el) { showTip(el); } else { hideTip(); }
  });
  document.addEventListener("scroll", hideTip, true);

  function updateProgress() {
    var el = document.getElementById("progress");
    if (!el) { return; }
    var links = document.querySelectorAll("a.rev");
    var total = links.length, done = 0;
    for (var i = 0; i < total; i++) {
      if (links[i].textContent.trim() === "unreview") { done++; }
    }
    var side = document.querySelector(".side");
    if (total === 0) {
      el.style.display = "none";
      if (side) { side.classList.add("no-files"); }
      return;
    }
    el.style.display = "";
    if (side) { side.classList.remove("no-files"); }
    el.querySelector(".progress-text").textContent = done + " / " + total + " reviewed";
    el.querySelector(".progress-fill").style.width = (done / total * 100) + "%";
  }

  function loadDiff(wrap) {
    var sec = wrap.closest(".file-sec");
    var url = sec ? sec.getAttribute("data-diff") : null;
    if (!url) { return; }
    fetch(url)
      .then(function (r) { return r.text(); })
      .then(function (html) {
        if (!wrap.isConnected) { return; }
        wrap.outerHTML = html;
      });
  }

  function loadDiffSection(sec) {
    var url = sec.getAttribute("data-diff");
    if (!url) { return; }
    fetch(url)
      .then(function (r) { return r.text(); })
      .then(function (html) {
        if (!sec.isConnected) { return; }
        sec.insertAdjacentHTML("beforeend", html);
      });
  }

  var observer = new IntersectionObserver(function (entries) {
    entries.forEach(function (entry) {
      if (!entry.isIntersecting) { return; }
      var wrap = entry.target;
      observer.unobserve(wrap);
      if (wrap.isConnected) { loadDiff(wrap); }
    });
  }, { rootMargin: "400px" });
  document.querySelectorAll(".wrap.pending").forEach(function (w) { observer.observe(w); });

  document.addEventListener("click", function (e) {
    var btn = e.target.closest(".switch-btn");
    if (btn) {
      var form = btn.closest("form");
      var rev = form.elements["rev"], rev2 = form.elements["rev2"];
      var t = rev.value; rev.value = rev2.value; rev2.value = t;
      form.submit();
      return;
    }
    var a = e.target.closest("a.rev");
    if (!a) { return; }
    e.preventDefault();
    fetch(a.href + "&js=1")
      .then(function (r) { return r.json(); })
      .then(function (j) {
        var head = a.parentElement;
        var done = head.classList.toggle("done");
        var sec = head.closest(".file-sec");
        var wrap = sec ? sec.querySelector(".wrap") : null;
        if (done) {
          // reviewed sections never render their diff
          if (wrap) { wrap.remove(); }
        } else if (wrap && wrap.classList.contains("pending")) {
          loadDiff(wrap);
        } else if (wrap) {
          wrap.classList.remove("collapsed");
        } else {
          loadDiffSection(sec);
        }
        var tree = document.querySelector('.files a[href="#' + head.id + '"]');
        if (tree) { tree.classList.toggle("done", done); }
        a.textContent = done ? "unreview" : "reviewed";
        if (j.commit_done !== null && j.commit) {
          var c = document.querySelector('.side a[data-commit="' + j.commit + '"]');
          if (c) { c.classList.toggle("done", j.commit_done); }
        }
        updateProgress();
      });
  });

  updateProgress();

  // scrollIntoView would also move the page; the list alone scrolls, by the
  // minimum that brings the current entry fully into view
  var curEntry = document.querySelector(".commits a.commit.cur");
  if (curEntry) {
    var list = curEntry.parentElement;
    var lr = list.getBoundingClientRect();
    var cr = curEntry.getBoundingClientRect();
    if (cr.top < lr.top) { list.scrollTop += cr.top - lr.top; }
    else if (cr.bottom > lr.bottom) { list.scrollTop += cr.bottom - lr.bottom; }
  }

  var chips = document.querySelectorAll(".stat-chip[data-owner]");
  if (chips.length) {
    var fileEls = document.querySelectorAll("[data-owners]");
    var dirEls = document.querySelectorAll(".dir[data-prefix]");
    var activeOwner = null;
    function applyOwnerFilter() {
      chips.forEach(function (c) {
        c.classList.toggle("active", c.getAttribute("data-owner") === activeOwner);
      });
      fileEls.forEach(function (el) {
        var show = !activeOwner ||
          (" " + el.getAttribute("data-owners") + " ").indexOf(" " + activeOwner + " ") >= 0;
        el.style.display = show ? "" : "none";
      });
      dirEls.forEach(function (el) {
        var prefix = el.getAttribute("data-prefix");
        var show = !activeOwner;
        if (activeOwner) {
          fileEls.forEach(function (f) {
            if (f.style.display !== "none" &&
                f.getAttribute("data-path").indexOf(prefix) === 0) { show = true; }
          });
        }
        el.style.display = show ? "" : "none";
      });
    }
    chips.forEach(function (c) {
      c.addEventListener("click", function () {
        var owner = c.getAttribute("data-owner");
        activeOwner = activeOwner === owner ? null : owner;
        applyOwnerFilter();
      });
    });
  }
})();
</script>
</body>`

func handler(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	param := func(name, def string) string {
		if vs, ok := q[name]; ok && len(vs) > 0 {
			return vs[0]
		}
		return def
	}

	if r.URL.Path == "/diff" {
		rev := param("rev", defaultRev)
		rev2 := param("rev2", defaultRev2)
		path := param("path", "")
		themeName := param("theme", defaultTheme)
		syntaxHighlight := parseSyntaxHighlight(param("syntax-highlight", "on"))
		context := parseContext(param("context", strconv.Itoa(contextDef)))
		width, _ := strconv.Atoi(param("width", strconv.Itoa(widthDef)))
		width = max(widthMin, min(widthMax, width))
		if path == "" {
			w.WriteHeader(400)
			return
		}
		var th theme
		for _, t := range themes {
			if t.name == themeName {
				th = t
			}
		}
		blobs := loadBlobs(rev, rev2, []string{path})
		tmpdir, err := os.MkdirTemp("", "difft")
		if err != nil {
			w.WriteHeader(500)
			return
		}
		defer os.RemoveAll(tmpdir)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte(renderWrap(rev, rev2, path, 0, blobs, th, width, context, syntaxHighlight, tmpdir)))
		return
	}

	if r.URL.Path == "/toggle" {
		commitsMu.Lock()
		defer commitsMu.Unlock()
		rev2, path := param("rev2", ""), param("path", "")
		if rev2 != "" && path != "" {
			toggleReview(rev2, path)
		}
		if param("js", "") == "1" {
			var commitID interface{}
			commitDone := false
			snap := reviewedSnapshot()
			if hash, ok := commitHashFor(rev2); ok {
				for i, c := range commits {
					if c.hash == hash {
						commitID = hash
						commitDone = len(c.files) > 0
						if commitDone {
							key := ensureCommitKey(i)
							for _, p := range c.files {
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

	rev := param("rev", defaultRev)
	rev2 := param("rev2", defaultRev2)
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
	syntaxHighlight := parseSyntaxHighlight(param("syntax-highlight", "on"))
	context := parseContext(param("context", strconv.Itoa(contextDef)))
	width, err := strconv.Atoi(param("width", strconv.Itoa(widthDef)))
	if err != nil {
		width = widthDef
	}
	width = max(widthMin, min(widthMax, width))

	// the commit list follows the repo: commits made while the server runs
	// appear on the next page load
	commitsMu.Lock()
	loadCommitsLocked(commitCap)
	defer commitsMu.Unlock()

	title := pyEscape("difftastic — " + refLabel(rev) + " vs " + refLabel(rev2))
	files, ferr := changedFiles(rev, rev2)
	themeOpts := make([]refEntry, len(themes))
	for i, t := range themes {
		themeOpts[i] = refEntry{t.name, t.name}
	}
	syntaxOpts := []refEntry{{"on", "on"}, {"off", "off"}}
	p := page
	p = strings.ReplaceAll(p, "__TITLE__", title)
	p = strings.ReplaceAll(p, "__THEME__", themeName)
	p = strings.ReplaceAll(p, "__REV_OPTS__", options(refsList, rev))
	p = strings.ReplaceAll(p, "__REV2_OPTS__", options(refsList, rev2))
	p = strings.ReplaceAll(p, "__THEME_OPTS__", options(themeOpts, themeName))
	p = strings.ReplaceAll(p, "__WMIN__", strconv.Itoa(widthMin))
	p = strings.ReplaceAll(p, "__WMAX__", strconv.Itoa(widthMax))
	p = strings.ReplaceAll(p, "__WIDTH__", strconv.Itoa(width))
	p = strings.ReplaceAll(p, "__CONTEXT__", strconv.Itoa(context))
	p = strings.ReplaceAll(p, "__SYNTAX_OPTS__", options(syntaxOpts, syntaxHighlight))
	p = strings.ReplaceAll(p, "__SIDEBAR__", sidebar(rev, rev2, width, context, themeName, syntaxHighlight))
	p = strings.ReplaceAll(p, "__MSGS__", messagesHTML(rev, rev2))
	p = strings.ReplaceAll(p, "__FILECOUNT__", strconv.Itoa(len(files)))
	p = strings.ReplaceAll(p, "__FILETREE__", fileTree(files, rev2))
	p = strings.ReplaceAll(p, "__BODY__",
		renderBody(rev, rev2, width, context, themeName, syntaxHighlight, files, ferr, r.URL.RequestURI()))

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write([]byte(p))
}

const usage = "gdifft [-dir DIR] [-commits N] [REV [REV2]]"

// errHelp marks a requested help screen.
var errHelp = errors.New("help requested")

// parseFlags splits the CLI args into the -dir flag, the -commits cap (-1 =
// all commits) and the positional REV [REV2] args.
func parseFlags(args []string) (dir string, maxCommits int, positional []string, err error) {
	dir = "."
	maxCommits = 500
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-dir" || a == "--dir":
			if i+1 >= len(args) {
				return "", 0, nil, errors.New("missing -dir value")
			}
			dir = args[i+1]
			i++
		case strings.HasPrefix(a, "-dir="):
			dir = strings.TrimPrefix(a, "-dir=")
		case a == "-commits" || a == "--commits":
			if i+1 >= len(args) {
				return "", 0, nil, errors.New("missing -commits value")
			}
			maxCommits, err = parseCommits(args[i+1])
			if err != nil {
				return "", 0, nil, err
			}
			i++
		case strings.HasPrefix(a, "-commits="):
			maxCommits, err = parseCommits(strings.TrimPrefix(a, "-commits="))
			if err != nil {
				return "", 0, nil, err
			}
		case a == "-h" || a == "--help":
			return "", 0, nil, errHelp
		case strings.HasPrefix(a, "-"):
			return "", 0, nil, fmt.Errorf("unknown flag: %s", a)
		default:
			positional = append(positional, a)
		}
	}
	if len(positional) > 2 {
		return "", 0, nil, errors.New("too many arguments")
	}
	return dir, maxCommits, positional, nil
}

// parseCommits validates a -commits value: -1 means total history, anything
// else is a non-negative count.
func parseCommits(s string) (int, error) {
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, fmt.Errorf("invalid -commits value %q", s)
	}
	if n < -1 {
		return 0, fmt.Errorf("invalid -commits value %q (use -1 for total history)", s)
	}
	return n, nil
}

func main() {
	dir, maxCommits, positional, err := parseFlags(os.Args[1:])
	if err != nil {
		if errors.Is(err, errHelp) {
			fmt.Println("usage: " + usage)
			os.Exit(0)
		}
		fmt.Fprintln(os.Stderr, err)
		fmt.Fprintln(os.Stderr, "usage: "+usage)
		os.Exit(1)
	}
	if err := os.Chdir(dir); err != nil {
		fmt.Fprintf(os.Stderr, "no such directory: %s\n", dir)
		os.Exit(1)
	}
	out, err := git("rev-parse", "--show-toplevel")
	if err != nil {
		fmt.Fprintln(os.Stderr, "not inside a git repository")
		os.Exit(1)
	}
	root = strings.TrimSpace(string(out))

	for _, s := range positional {
		if err := validatePositional(s); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}

	rev, rev2 := "HEAD", "worktree"
	if len(positional) > 0 {
		rev = resolveRef(positional[0])
	}
	if len(positional) > 1 {
		rev2 = resolveRef(positional[1])
	}
	defaultRev, defaultRev2 = rev, rev2

	commitCap = maxCommits
	loadCommits(maxCommits)
	loadReview()
	// keep a CLI-passed ref visible in the selects even when it is outside
	// the commit window or cannot be resolved
	for _, s := range []string{rev, rev2} {
		if s == "worktree" || s == "index" || s == "HEAD" {
			continue
		}
		found := false
		for _, e := range refsList {
			if e.value == s {
				found = true
				break
			}
		}
		if !found {
			extraRefs = append(extraRefs, refEntry{s, shortRef(s)})
		}
	}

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

	opener := "xdg-open"
	if runtime.GOOS == "darwin" {
		opener = "open"
	}
	exec.Command(opener, url).Run()
	http.Serve(ln, http.HandlerFunc(handler))
}
