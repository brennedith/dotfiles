package web

import (
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"gdifft/internal/ansi"
	"gdifft/internal/git"
	"gdifft/internal/review"
)

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %s", strings.Join(args, " "), out)
	}
	return strings.TrimSpace(string(out))
}

// chdirRepo chdirs into a fresh temp repo and opens it. Git runs in the
// process cwd, so tests must chdir, not just build a Repo value.
func chdirRepo(t *testing.T) *git.Repo {
	t.Helper()
	tmp := t.TempDir()
	t.Chdir(tmp)
	gitIn(t, tmp, "init", "-q")
	gitIn(t, tmp, "config", "user.email", "test@example.com")
	gitIn(t, tmp, "config", "user.name", "Test")
	gitIn(t, tmp, "config", "commit.gpgsign", "false")
	repo, err := git.Open()
	if err != nil {
		t.Fatal(err)
	}
	return repo
}

func writeFile(t *testing.T, repo *git.Repo, path, content string) {
	t.Helper()
	full := filepath.Join(repo.Dir, path)
	if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func commitAll(t *testing.T, repo *git.Repo, msg string) {
	t.Helper()
	gitIn(t, repo.Dir, "add", "-A")
	gitIn(t, repo.Dir, "commit", "-q", "-m", msg)
}

func gitDir(t *testing.T) string {
	t.Helper()
	d, err := git.GitDir()
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// seedReview writes review state into the git dir before the store reads it.
func seedReview(t *testing.T, json string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(gitDir(t), "difft-review.json"), []byte(json), 0644); err != nil {
		t.Fatal(err)
	}
}

func intPtr(n int) *int { return &n }

func TestShortRef(t *testing.T) {
	cases := map[string]string{
		"1234567890abcdef1234567890abcdef12345678": "1234567",
		"HEAD":        "HEAD",
		"worktree":    "worktree",
		"1a2b3c":      "1a2b3c",
		"deadbeef":    "deadbee",
		"branch-name": "branch-name",
	}
	for in, want := range cases {
		if got := shortRef(in); got != want {
			t.Errorf("shortRef(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRefLabel(t *testing.T) {
	if got := refLabel("worktree"); got != "unstaged" {
		t.Errorf("refLabel(worktree) = %q, want unstaged", got)
	}
	if got := refLabel("index"); got != "staged" {
		t.Errorf("refLabel(index) = %q, want staged", got)
	}
	if got := refLabel("HEAD"); got != "HEAD" {
		t.Errorf("refLabel(HEAD) = %q, want HEAD", got)
	}
	if got := refLabel("1234567890abcdef1234567890abcdef12345678"); got != "1234567" {
		t.Errorf("refLabel(hash) = %q, want 1234567", got)
	}
}

func TestLowerSort(t *testing.T) {
	names := []string{"Bravo", "alpha", "Charlie"}
	lowerSort(names)
	want := []string{"alpha", "Bravo", "Charlie"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Errorf("lowerSort = %v, want %v", names, want)
	}
}

func TestOptions(t *testing.T) {
	entries := []Ref{
		{"HEAD", "HEAD"},
		{"abc123", `a"b`},
	}
	got := options(entries, "abc123")
	if !strings.Contains(got, `value="abc123" selected`) {
		t.Errorf("selected option missing: %s", got)
	}
	if strings.Contains(got, `value="HEAD" selected`) {
		t.Errorf("HEAD should not be selected: %s", got)
	}
	if !strings.Contains(got, `a&#34;b`) {
		t.Errorf("label should be escaped: %s", got)
	}
}

func TestBuildTreeFlattenTree(t *testing.T) {
	files := []git.File{
		{Path: "a/b/c.txt"},
		{Path: "a/x.txt"},
		{Path: "z.txt"},
	}
	var items []treeItem
	flattenTree(buildTree(files), 0, &items)
	if len(items) != 5 {
		t.Fatalf("got %d items, want 5", len(items))
	}
	if !items[0].dir || items[0].name != "a/" {
		t.Errorf("item 0 = %+v, want dir a/", items[0])
	}
	if items[0].prefix != "a/" {
		t.Errorf("item 0 prefix = %q, want a/", items[0].prefix)
	}
	if !items[1].dir || items[1].name != "b/" {
		t.Errorf("item 1 = %+v, want dir b/", items[1])
	}
	if items[1].prefix != "a/b/" {
		t.Errorf("item 1 prefix = %q, want a/b/", items[1].prefix)
	}
	if items[2].dir || items[2].leaf.name != "c.txt" || items[2].depth != 2 {
		t.Errorf("item 2 = %+v, want file c.txt at depth 2", items[2])
	}
	if items[3].dir || items[3].leaf.name != "x.txt" || items[3].depth != 1 {
		t.Errorf("item 3 = %+v, want file x.txt at depth 1", items[3])
	}
	if items[4].dir || items[4].leaf.name != "z.txt" || items[4].depth != 0 {
		t.Errorf("item 4 = %+v, want file z.txt at depth 0", items[4])
	}
}

func TestFileTree(t *testing.T) {
	repo := chdirRepo(t)
	seedReview(t, `{"worktree":["z.txt"]}`)
	files := []git.File{
		{Path: "src/a.txt", Status: "M", Added: intPtr(2), Deleted: intPtr(1)},
		{Path: "z.txt", Status: "A", Added: intPtr(3), Deleted: intPtr(0)},
	}
	app := New(repo, review.Open(gitDir(t)), "HEAD", "worktree", 500)

	got := app.fileTree(files, "worktree")
	if !strings.Contains(got, `<a href="#f0"`) {
		t.Errorf("missing f0 link: %s", got)
	}
	if !strings.Contains(got, `<a href="#f1"`) {
		t.Errorf("missing f1 link: %s", got)
	}
	if !strings.Contains(got, `st stA`) {
		t.Errorf("missing A badge: %s", got)
	}
	if !strings.Contains(got, `class="done"`) {
		t.Errorf("reviewed file should be marked done: %s", got)
	}
	if !strings.Contains(got, `+3`) {
		t.Errorf("missing count: %s", got)
	}
}

func TestSectionHead(t *testing.T) {
	f := git.File{Path: "a.txt", Status: "M", Added: intPtr(2), Deleted: intPtr(1)}
	got := sectionHead(0, f, false, "worktree", "/")
	if !strings.Contains(got, `id="f0"`) {
		t.Errorf("missing anchor id: %s", got)
	}
	if !strings.Contains(got, "Mark reviewed") {
		t.Errorf("missing reviewed label: %s", got)
	}
	if !strings.Contains(got, "/toggle?rev2=worktree") || !strings.Contains(got, "path=a.txt") {
		t.Errorf("missing toggle link: %s", got)
	}
	if !strings.Contains(got, `class="head"`) {
		t.Errorf("missing head class: %s", got)
	}
	if !strings.Contains(got, `class="chev"`) || !strings.Contains(got, `aria-expanded="true"`) {
		t.Errorf("missing the expand chevron: %s", got)
	}
	if !strings.Contains(got, `st stM`) {
		t.Errorf("missing the status badge: %s", got)
	}
	// the badge sits before the path, whose directory part renders muted
	// and whose filename renders bold, as the example's rows do
	badge := strings.Index(got, `class="st stM"`)
	path := strings.Index(got, `class="path"`)
	if badge < 0 || path < 0 || badge > path {
		t.Errorf("the status badge should precede the path: %s", got)
	}
	nested := sectionHead(0, git.File{Path: "src/sub/a.txt", Status: "A", Added: intPtr(1), Deleted: intPtr(0)}, false, "worktree", "/")
	if !strings.Contains(nested, `<span class="pdir">src/sub/</span><span class="pfile">a.txt</span>`) {
		t.Errorf("the path should split into a muted dir and a bold file: %s", nested)
	}
	if !strings.Contains(nested, `class="copy" data-copy="src/sub/a.txt"`) {
		t.Errorf("the copy button should carry the full repo-relative path: %s", nested)
	}

	done := sectionHead(0, f, true, "worktree", "/")
	if !strings.Contains(done, "\u2713 Reviewed") {
		t.Errorf("done section should carry the reviewed pill: %s", done)
	}
	if !strings.Contains(done, `class="head done"`) {
		t.Errorf("done section should carry the done class: %s", done)
	}
	if !strings.Contains(done, `aria-expanded="false"`) {
		t.Errorf("done section should start collapsed: %s", done)
	}
	if !strings.Contains(done, `class="copy" data-copy="a.txt"`) {
		t.Errorf("the reviewed header should still carry the copy button: %s", done)
	}

	spaced := git.File{Path: "a b&c.txt", Status: "M", Added: intPtr(1), Deleted: intPtr(0)}
	q := sectionHead(0, spaced, false, "worktree", "/")
	if !strings.Contains(q, `path=a&#43;b%26c.txt`) {
		t.Errorf("path should be quoted for the query: %s", q)
	}
	if !strings.Contains(q, `a b&amp;c.txt`) {
		t.Errorf("path should be escaped in the heading: %s", q)
	}
}

func TestNewRefs(t *testing.T) {
	repo := chdirRepo(t)
	writeFile(t, repo, "a.txt", "one\n")
	commitAll(t, repo, "one")
	writeFile(t, repo, "b.txt", "two\n")
	commitAll(t, repo, "two")
	if err := repo.LoadCommits(500); err != nil {
		t.Fatal(err)
	}
	commits := repo.Commits()
	branch := gitIn(t, repo.Dir, "branch", "--show-current")

	// a clean worktree holds neither side: the commits lead, newest first,
	// then the branches
	app := New(repo, nil, "HEAD", "worktree", 500)
	if len(app.refs) != 3 {
		t.Fatalf("got %d entries, want 3", len(app.refs))
	}
	if app.refs[0].Value != commits[0].Hash {
		t.Errorf("entry 0 = %+v", app.refs[0])
	}
	if app.refs[1].Value != commits[1].Hash {
		t.Errorf("entry 1 = %+v", app.refs[1])
	}
	if app.refs[2] != (Ref{branch, branch}) {
		t.Errorf("entry 2 = %+v, want the local branch %+v", app.refs[2], Ref{branch, branch})
	}
	for _, r := range app.refs {
		if r.Value == "HEAD" {
			t.Error("HEAD should not be a picker entry")
		}
	}

	// a staged file lists staged ahead of the commits, and no unstaged entry
	// while the worktree matches the index
	writeFile(t, repo, "a.txt", "one\ntwo\n")
	gitIn(t, repo.Dir, "add", "a.txt")
	app = New(repo, nil, "HEAD", "worktree", 500)
	if len(app.refs) != 4 {
		t.Fatalf("got %d entries, want 4", len(app.refs))
	}
	if app.refs[0] != (Ref{"index", "staged"}) {
		t.Errorf("entry 0 = %+v", app.refs[0])
	}
	if app.refs[1].Value != commits[0].Hash {
		t.Errorf("entry 1 = %+v", app.refs[1])
	}

	// the worktree change brings unstaged in behind staged
	writeFile(t, repo, "a.txt", "one\ntwo\nthree\n")
	app = New(repo, nil, "HEAD", "worktree", 500)
	if len(app.refs) != 5 {
		t.Fatalf("got %d entries, want 5", len(app.refs))
	}
	if app.refs[0] != (Ref{"index", "staged"}) || app.refs[1] != (Ref{"worktree", "unstaged"}) {
		t.Errorf("entries 0-1 = %+v %+v, want staged then unstaged", app.refs[0], app.refs[1])
	}
	if app.refs[2].Value != commits[0].Hash {
		t.Errorf("entry 2 = %+v", app.refs[2])
	}
	if app.refs[4] != (Ref{branch, branch}) {
		t.Errorf("entry 4 = %+v, want the local branch %+v", app.refs[4], Ref{branch, branch})
	}

	// a CLI-passed ref outside the commit window stays visible in the pickers
	extra := New(repo, nil, "no-such-ref", "worktree", 500)
	last := extra.refs[len(extra.refs)-1]
	if last != (Ref{"no-such-ref", "no-such-ref"}) {
		t.Errorf("extra entry = %+v", last)
	}
}

// rebaseReview creates a new base branch and rebases the reviewed commit onto
// it, rewriting history below the reviewed commit. It returns the rebased
// hash and its parent. The working tree is left clean on the original branch.
func rebaseReview(t *testing.T, dir string) (hash, parent string) {
	t.Helper()
	branch := gitIn(t, dir, "branch", "--show-current")
	gitIn(t, dir, "branch", "base-point", "HEAD~1")
	gitIn(t, dir, "checkout", "-q", "-b", "newbase", "base-point")
	writeFile(t, &git.Repo{Dir: dir}, "b.txt", "base change\n")
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-q", "-m", "new base")
	gitIn(t, dir, "checkout", "-q", branch)
	gitIn(t, dir, "rebase", "newbase")
	return gitIn(t, dir, "rev-parse", "HEAD"), gitIn(t, dir, "rev-parse", "HEAD~1")
}

func TestSidebarDoneSurvivesRebase(t *testing.T) {
	repo := chdirRepo(t)
	writeFile(t, repo, "a.txt", "one\n")
	commitAll(t, repo, "base")
	writeFile(t, repo, "a.txt", "one\ntwo\n")
	commitAll(t, repo, "reviewed")
	hashBefore := gitIn(t, repo.Dir, "rev-parse", "HEAD")
	parentBefore := gitIn(t, repo.Dir, "rev-parse", "HEAD~1")
	key := repo.CommitContentKey(hashBefore, parentBefore)

	// mark the change reviewed under its pre-rebase content key, as a prior
	// review session would have
	seedReview(t, `{"`+key+`":["a.txt"]}`)

	hashAfter, parentAfter := rebaseReview(t, repo.Dir)

	fresh, err := git.Open()
	if err != nil {
		t.Fatal(err)
	}
	if err := fresh.LoadCommits(500); err != nil {
		t.Fatal(err)
	}
	app := New(fresh, review.Open(gitDir(t)), parentAfter, hashAfter, 500)
	got := app.sidebar(parentAfter, hashAfter, 150, 3, "graphite", "on", "side-by-side")
	if !strings.Contains(got, "done") {
		t.Errorf("rebased commit should show done: %s", got)
	}
}

func TestHandlerSmoke(t *testing.T) {
	repo := chdirRepo(t)
	writeFile(t, repo, "a.txt", "one\ntwo\n")
	commitAll(t, repo, "add a")
	writeFile(t, repo, "a.txt", "one\ntwo\nthree\n")
	writeFile(t, repo, "new_test.go", "package x\n\nfunc TestIt(t *testing.T) {}\n")
	if err := repo.LoadCommits(500); err != nil {
		t.Fatal(err)
	}
	app := New(repo, review.Open(gitDir(t)), "HEAD", "worktree", 500)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/?rev=HEAD&rev2=worktree&theme=graphite&width=150", nil)
	app.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "HEAD vs unstaged") {
		t.Error("page should name the two sides")
	}
	if !strings.Contains(body, "new_test.go") {
		t.Error("page should list the untracked file")
	}
	if !strings.Contains(body, `data-commit="worktree"`) {
		t.Error("sidebar should carry the unstaged entry")
	}
	if !strings.Contains(body, `class="commit cur"`) {
		t.Error("unstaged entry should be marked current")
	}
	if !strings.Contains(body, "add a") {
		t.Error("sidebar should list the commit")
	}
}

// TestHandlerRepoToplevel serves the page with two different side pairs and
// checks each render shows the repo toplevel, resolved at startup, as the
// first line of the main pane; the page carries no heading of its own.
func TestHandlerRepoToplevel(t *testing.T) {
	repo := chdirRepo(t)
	writeFile(t, repo, "a.txt", "one\n")
	commitAll(t, repo, "add a")
	writeFile(t, repo, "a.txt", "one\ntwo\n")
	if err := repo.LoadCommits(500); err != nil {
		t.Fatal(err)
	}
	app := New(repo, review.Open(gitDir(t)), "HEAD", "worktree", 500)

	for _, qs := range []string{"?rev=HEAD&rev2=worktree", "?rev=HEAD&rev2=index"} {
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, httptest.NewRequest("GET", "/"+qs, nil))
		if rec.Code != 200 {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		body := rec.Body.String()
		want := `<p class="repo-dir">` + repo.Dir + `</p>`
		at := strings.Index(body, want)
		if at < 0 {
			t.Errorf("%s: page should show the toplevel %q: %s", qs, repo.Dir, body)
			continue
		}
		mainOpen := `<main class="main">`
		mainAt := strings.Index(body, mainOpen)
		if mainAt < 0 || mainAt > at {
			t.Errorf("%s: the toplevel line should sit inside the main pane", qs)
			continue
		}
		if gap := strings.TrimSpace(body[mainAt+len(mainOpen) : at]); gap != "" {
			t.Errorf("%s: the toplevel line should open the main pane, found %q first", qs, gap)
		}
		if strings.Contains(body, "<h1>") {
			t.Errorf("%s: the page should carry no heading", qs)
		}
	}
}

// TestHandlerFilesCounter checks the FILES header carries the live reviewed
// counter with the pending line sums for the current view and the COMMITS
// header the number of commits listed, with the old Review box and progress
// bar gone. Binary files count as files but contribute no lines.
func TestHandlerFilesCounter(t *testing.T) {
	repo := chdirRepo(t)
	writeFile(t, repo, "a.txt", "one\n")
	commitAll(t, repo, "add a")
	writeFile(t, repo, "a.txt", "one\ntwo\n")
	writeFile(t, repo, "b.txt", "new\n")
	if err := os.WriteFile(filepath.Join(repo.Dir, "blob.bin"), []byte{0x00, 0x01, 0x02}, 0644); err != nil {
		t.Fatal(err)
	}
	seedReview(t, `{"worktree":["a.txt"]}`)
	if err := repo.LoadCommits(500); err != nil {
		t.Fatal(err)
	}
	app := New(repo, review.Open(gitDir(t)), "HEAD", "worktree", 500)

	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, httptest.NewRequest("GET", "/?rev=HEAD&rev2=worktree", nil))
	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	// a.txt (+1) is reviewed; b.txt (+1) and the binary file are pending
	if !strings.Contains(body, `Files <span class="files-count" id="filesCount">1/3 reviewed &middot; +1 &minus;0 left</span>`) {
		t.Error("the FILES header should carry the reviewed counter and the pending line sums")
	}
	if !strings.Contains(body, `Commits <span class="files-count">1</span>`) {
		t.Error("the COMMITS header should carry the commit count")
	}
	if strings.Contains(body, "progress") || strings.Contains(body, "review-box") {
		t.Error("the Review box and progress bar should be gone")
	}
	// every section header carries its line counts for the live counter to
	// sum; the binary section carries none
	if !strings.Contains(body, `<h2 id="f1" class="head" data-add="1" data-del="0">`) {
		t.Error("the pending section should carry its data-add/data-del")
	}
	binAt := strings.Index(body, `<h2 id="f2"`)
	if binAt < 0 {
		t.Fatal("the binary file should render as a section")
	}
	if tagEnd := strings.Index(body[binAt:], ">"); strings.Contains(body[binAt:binAt+tagEnd], "data-add") {
		t.Error("the binary section should carry no data-add/data-del")
	}
}

// TestHandlerCommitHoverStats checks every commit-list entry carries its own
// diff's +/− totals as the hover payload, including the pseudo-refs, whose
// counts come from the HEAD-vs-pseudo diffs.
func TestHandlerCommitHoverStats(t *testing.T) {
	repo := chdirRepo(t)
	writeFile(t, repo, "a.txt", "one\n")
	commitAll(t, repo, "add a")
	first := gitIn(t, repo.Dir, "rev-parse", "HEAD")
	writeFile(t, repo, "a.txt", "one\ntwo\n")
	commitAll(t, repo, "extend a")
	second := gitIn(t, repo.Dir, "rev-parse", "HEAD")
	// an unstaged change removing one line
	writeFile(t, repo, "a.txt", "one\n")
	if err := repo.LoadCommits(500); err != nil {
		t.Fatal(err)
	}
	app := New(repo, review.Open(gitDir(t)), "HEAD", "worktree", 500)

	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, httptest.NewRequest("GET", "/?rev=HEAD&rev2=worktree", nil))
	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`data-commit="` + second + `" data-tip="+1 &minus;0"`,
		`data-commit="` + first + `" data-tip="+1 &minus;0"`,
		`data-commit="worktree" data-tip="+0 &minus;1"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing hover payload %q", want)
		}
	}
	if entry := sidebarEntry(body, "index"); entry != "" {
		t.Errorf("an empty staged side should carry no entry: %s", entry)
	}

	// staging the change moves the totals to the staged entry, which the
	// now-empty unstaged side leaves out
	gitIn(t, repo.Dir, "add", "a.txt")
	rec = httptest.NewRecorder()
	app.ServeHTTP(rec, httptest.NewRequest("GET", "/?rev=HEAD&rev2=worktree", nil))
	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body = rec.Body.String()
	if !strings.Contains(body, `data-commit="index" data-tip="+0 &minus;1"`) {
		t.Error("missing the staged hover payload")
	}
	if entry := sidebarEntry(body, "worktree"); entry != "" {
		t.Errorf("an empty unstaged side should carry no entry: %s", entry)
	}
}

// sidebarEntry returns the markup of the commit-list entry for a commit, or
// the empty string when the entry is absent.
func sidebarEntry(body, commit string) string {
	i := strings.Index(body, `data-commit="`+commit+`"`)
	if i < 0 {
		return ""
	}
	start := strings.LastIndex(body[:i], "<a ")
	end := strings.Index(body[i:], ">")
	if start < 0 || end < 0 {
		return ""
	}
	return body[start : i+end]
}

// TestHandlerSidebarPseudoOrder checks the sidebar's pseudo-refs follow the
// picker order — staged before unstaged — and each appears only while its
// side holds changed files.
func TestHandlerSidebarPseudoOrder(t *testing.T) {
	repo := chdirRepo(t)
	writeFile(t, repo, "a.txt", "one\n")
	commitAll(t, repo, "add a")
	writeFile(t, repo, "a.txt", "one\ntwo\n")
	gitIn(t, repo.Dir, "add", "a.txt")
	if err := repo.LoadCommits(500); err != nil {
		t.Fatal(err)
	}
	app := New(repo, review.Open(gitDir(t)), "HEAD", "index", 500)

	serve := func() string {
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, httptest.NewRequest("GET", "/?rev=HEAD&rev2=index", nil))
		if rec.Code != 200 {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		return rec.Body.String()
	}

	// staged files but no unstaged: the staged entry leads and the empty
	// unstaged side carries none
	body := serve()
	if sidebarEntry(body, "index") == "" {
		t.Error("the staged side should carry an entry")
	}
	if entry := sidebarEntry(body, "worktree"); entry != "" {
		t.Errorf("the empty unstaged side should carry no entry: %s", entry)
	}

	// the worktree change brings unstaged in behind staged
	writeFile(t, repo, "a.txt", "one\ntwo\nthree\n")
	body = serve()
	staged, unstaged := sidebarEntry(body, "index"), sidebarEntry(body, "worktree")
	if staged == "" || unstaged == "" {
		t.Fatalf("both pseudo-refs should carry entries: %s", body)
	}
	if strings.Index(body, staged) >= strings.Index(body, unstaged) {
		t.Error("staged should precede unstaged, matching the pickers")
	}
}

// TestHandlerEmptySide checks a side with no changed files still diffs: its
// entry is absent from both pickers and the sidebar, yet the picker's current
// value keeps its label and the empty state renders.
func TestHandlerEmptySide(t *testing.T) {
	repo := chdirRepo(t)
	writeFile(t, repo, "a.txt", "one\n")
	commitAll(t, repo, "add a")
	if err := repo.LoadCommits(500); err != nil {
		t.Fatal(err)
	}
	app := New(repo, review.Open(gitDir(t)), "HEAD", "worktree", 500)

	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if strings.Contains(body, `data-value="worktree"`) {
		t.Error("the empty worktree side should carry no picker entry")
	}
	if entry := sidebarEntry(body, "worktree"); entry != "" {
		t.Errorf("the empty worktree side should carry no sidebar entry: %s", entry)
	}
	if !strings.Contains(body, `<input class="picker-input" type="text" value="unstaged"`) {
		t.Error("the to picker should keep the unstaged label")
	}
	if !strings.Contains(body, "No changed files (HEAD vs unstaged)") {
		t.Error("the empty state should name both sides")
	}
}

// TestHandlerSidebarCoveredCommits checks the commit list marks every commit
// the current diff covers: a range view reviews inclusively and highlights
// both endpoints and the commits between, a reversed pair highlights the rev
// side, and a pseudo-ref view marks only the current entry.
func TestHandlerSidebarCoveredCommits(t *testing.T) {
	repo := chdirRepo(t)
	var hashes []string
	for _, name := range []string{"one", "two", "three"} {
		writeFile(t, repo, "a.txt", name+"\n")
		commitAll(t, repo, name)
		hashes = append(hashes, gitIn(t, repo.Dir, "rev-parse", "HEAD"))
	}
	app := New(repo, review.Open(gitDir(t)), "HEAD", "worktree", 500)

	serve := func(query string) string {
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, httptest.NewRequest("GET", "/"+query, nil))
		if rec.Code != 200 {
			t.Fatalf("%s: status = %d, want 200", query, rec.Code)
		}
		return rec.Body.String()
	}
	isCur := func(body, commit string) bool {
		return strings.Contains(sidebarEntry(body, commit), `class="commit cur`)
	}

	// HEAD~2..HEAD reviews inclusively: all three commits are covered and
	// marked, the from commit (the oldest) included
	body := serve("?rev=HEAD~2&rev2=HEAD")
	for _, h := range hashes {
		if !isCur(body, h) {
			t.Errorf("commit %s is covered by the inclusive range but unmarked", h[:7])
		}
	}
	if n := strings.Count(body, `class="commit cur`); n != 3 {
		t.Errorf("the inclusive range should mark 3 entries, got %d", n)
	}

	// a reversed pair highlights the rev side, not the rev2 side
	body = serve("?rev=HEAD&rev2=HEAD~1")
	if !isCur(body, hashes[2]) {
		t.Error("HEAD~1..HEAD covers HEAD, which should be marked")
	}
	if isCur(body, hashes[1]) {
		t.Error("HEAD~1 lies outside the reversed range and should not be marked")
	}

	// a pseudo-ref view marks only the current entry; the worktree change
	// gives the unstaged side its entry
	writeFile(t, repo, "a.txt", "dirty\n")
	body = serve("?rev=HEAD&rev2=worktree")
	if !isCur(body, "worktree") {
		t.Error("the unstaged entry should be marked current")
	}
	if n := strings.Count(body, `class="commit cur`); n != 1 {
		t.Errorf("the pseudo-ref view should mark 1 entry, got %d", n)
	}
}

// TestHandlerInclusivePair checks a from/to pair of commits reviews history
// inclusively: the older commit picked as from has its own changes in the
// diff, both endpoints are marked, the messages name the from commit, and the
// page still names and the pickers still carry the refs picked. A pair whose
// sides sit side by side is the exception: it reviews the to commit alone.
func TestHandlerInclusivePair(t *testing.T) {
	repo := chdirRepo(t)
	writeFile(t, repo, "a.txt", "one\n")
	commitAll(t, repo, "add a")
	first := gitIn(t, repo.Dir, "rev-parse", "HEAD")
	writeFile(t, repo, "b.txt", "two\n")
	commitAll(t, repo, "add b")
	second := gitIn(t, repo.Dir, "rev-parse", "HEAD")
	writeFile(t, repo, "c.txt", "three\n")
	commitAll(t, repo, "add c")
	third := gitIn(t, repo.Dir, "rev-parse", "HEAD")
	if err := repo.LoadCommits(500); err != nil {
		t.Fatal(err)
	}
	app := New(repo, review.Open(gitDir(t)), "HEAD", "HEAD", 500)

	serve := func(query string) string {
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, httptest.NewRequest("GET", "/"+query, nil))
		if rec.Code != 200 {
			t.Fatalf("%s: status = %d, want 200", query, rec.Code)
		}
		return rec.Body.String()
	}
	isCur := func(body, commit string) bool {
		return strings.Contains(sidebarEntry(body, commit), `class="commit cur`)
	}

	// from the first commit to the tip: the first commit's parent is the
	// empty tree, so the diff carries all three files and all three commits
	// are marked
	body := serve("?rev=" + first + "&rev2=" + third)
	for _, want := range []string{"a.txt", "b.txt", "c.txt"} {
		if !strings.Contains(body, want) {
			t.Errorf("the inclusive diff should show %s", want)
		}
	}
	for _, h := range []string{first, second, third} {
		if !isCur(body, h) {
			t.Errorf("commit %s joins the inclusive review but is unmarked", h[:7])
		}
	}
	// the page still names the refs picked and the pickers still carry them
	if !strings.Contains(body, "difftastic — "+first[:7]+" vs "+third[:7]) {
		t.Error("the page should name the picked refs")
	}
	for _, h := range []string{first, third} {
		if n := strings.Count(body, `data-value="`+h+`"`); n != 2 {
			t.Errorf("the pickers should carry %s on both sides, got %d", h[:7], n)
		}
	}

	// from the middle commit to the tip: the two sit side by side, so the
	// review carries the tip alone — its file only, it marked and the
	// messages naming it alone, the commits below left out
	body = serve("?rev=" + second + "&rev2=" + third)
	if !strings.Contains(body, "c.txt") {
		t.Error("the review should carry the to commit's file")
	}
	if strings.Contains(body, "b.txt") {
		t.Error("the from commit's file should stay out when the sides sit side by side")
	}
	if !isCur(body, third) {
		t.Error("the to commit should be marked")
	}
	if isCur(body, second) || isCur(body, first) {
		t.Error("the commits below the to side should not be marked")
	}
	if !strings.Contains(body, `<span class="msg-subj">add c</span>`) {
		t.Error("the messages should name the to commit")
	}
	if strings.Contains(body, `<span class="msg-subj">add b</span>`) {
		t.Error("the messages should not reach past the to commit")
	}
}

// TestHandlerCommitEntryReviewsAlone is the regression for a click on a
// sidebar commit entry: the entry pairs the commit with its first parent, and
// the pair must review the commit alone — one file list, one message card,
// one highlighted commit — not the commit together with its parent.
func TestHandlerCommitEntryReviewsAlone(t *testing.T) {
	repo := chdirRepo(t)
	writeFile(t, repo, "a.txt", "one\n")
	commitAll(t, repo, "add a")
	writeFile(t, repo, "b.txt", "two\n")
	commitAll(t, repo, "add b")
	parent := gitIn(t, repo.Dir, "rev-parse", "HEAD")
	writeFile(t, repo, "c.txt", "three\n")
	commitAll(t, repo, "add c")
	tip := gitIn(t, repo.Dir, "rev-parse", "HEAD")
	if err := repo.LoadCommits(500); err != nil {
		t.Fatal(err)
	}
	app := New(repo, review.Open(gitDir(t)), "HEAD", "HEAD", 500)

	// the click serves the pair the entry links: the commit and its parent
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, httptest.NewRequest("GET", "/?rev="+parent+"&rev2="+tip, nil))
	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	// one file list: the commit's own file, the parent's file left out
	if !strings.Contains(body, `data-copy="c.txt"`) {
		t.Error("the review should carry the commit's file")
	}
	if strings.Contains(body, "b.txt") {
		t.Error("the parent's file should stay out of the review")
	}
	if n := strings.Count(body, `<h2 id="f`); n != 1 {
		t.Errorf("the review should carry one file section, got %d", n)
	}
	// one message card: the commit's own
	if n := strings.Count(body, `<details class="msg-card"`); n != 1 {
		t.Errorf("the review should carry one message card, got %d", n)
	}
	if !strings.Contains(body, `<span class="msg-subj">add c</span>`) {
		t.Error("the message card should be the commit's")
	}
	// one highlighted commit: the commit alone, the parent left out
	if n := strings.Count(body, `class="commit cur`); n != 1 {
		t.Errorf("the sidebar should mark one commit, got %d", n)
	}
	if !strings.Contains(sidebarEntry(body, tip), `class="commit cur`) {
		t.Error("the clicked commit should be the marked one")
	}
	if strings.Contains(sidebarEntry(body, parent), `class="commit cur`) {
		t.Error("the parent should not be marked")
	}
}

// TestHandlerMessageCards checks each commit of a range renders as one card
// with its short hash and subject in the header and the full message in the
// monospace body, and that worktree views show no cards.
func TestHandlerMessageCards(t *testing.T) {
	repo := chdirRepo(t)
	writeFile(t, repo, "a.txt", "one\n")
	commitAll(t, repo, "add a")
	writeFile(t, repo, "b.txt", "two\n")
	commitAll(t, repo, "add b\n\nthe body line")
	if err := repo.LoadCommits(500); err != nil {
		t.Fatal(err)
	}
	hash := gitIn(t, repo.Dir, "rev-parse", "HEAD")
	parent := gitIn(t, repo.Dir, "rev-parse", "HEAD~1")
	app := New(repo, review.Open(gitDir(t)), "HEAD", "worktree", 500)

	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, httptest.NewRequest("GET", "/?rev="+parent+"&rev2="+hash, nil))
	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	// the pair sits side by side, so the cards carry the newer commit alone
	if n := strings.Count(body, `<details class="msg-card"`); n != 1 {
		t.Errorf("a commit and its parent should carry one message card, got %d", n)
	}
	if !strings.Contains(body, `<details class="msg-card" open>`) {
		t.Error("each commit should render as an open card")
	}
	if !strings.Contains(body, `<span class="msg-hash">`+hash[:7]+`</span>`) {
		t.Error("the card header should carry the short hash")
	}
	if !strings.Contains(body, `<span class="msg-subj">add b</span>`) {
		t.Error("the card header should carry the subject")
	}
	if !strings.Contains(body, "the body line") {
		t.Error("the card body should carry the full message")
	}

	rec = httptest.NewRecorder()
	app.ServeHTTP(rec, httptest.NewRequest("GET", "/?rev=HEAD&rev2=worktree", nil))
	if strings.Contains(rec.Body.String(), `<details class="msg-card"`) {
		t.Error("worktree views should show no message cards")
	}
}

// TestHandlerExpandCollapse checks every file section carries a chevron, the
// reviewed section starts collapsed behind its pill and the unreviewed one
// starts expanded, and the stats row carries the Expand all and Collapse all
// buttons plus the sidebar toggle and Fit in the topbar.
func TestHandlerExpandCollapse(t *testing.T) {
	repo := chdirRepo(t)
	writeFile(t, repo, "a.txt", "one\n")
	commitAll(t, repo, "add a")
	writeFile(t, repo, "a.txt", "one\ntwo\n")
	writeFile(t, repo, "b.txt", "new\n")
	seedReview(t, `{"worktree":["a.txt"]}`)
	if err := repo.LoadCommits(500); err != nil {
		t.Fatal(err)
	}
	app := New(repo, review.Open(gitDir(t)), "HEAD", "worktree", 500)

	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, httptest.NewRequest("GET", "/?rev=HEAD&rev2=worktree", nil))
	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if n := strings.Count(body, `class="chev"`); n != 2 {
		t.Errorf("every section should carry a chevron, got %d", n)
	}
	if n := strings.Count(body, `<div class="file-sec collapsed"`); n != 1 {
		t.Errorf("the reviewed section should start collapsed, got %d", n)
	}
	if n := strings.Count(body, `>Mark reviewed</a>`); n != 1 {
		t.Errorf("the unreviewed section should offer Mark reviewed, got %d", n)
	}
	if n := strings.Count(body, ">\u2713 Reviewed</a>"); n != 1 {
		t.Errorf("the reviewed section should show the reviewed pill, got %d", n)
	}
	for _, want := range []string{
		`id="expandAll">Expand all</button>`,
		`id="collapseAll">Collapse all</button>`,
		`id="sideToggle"`,
		`id="fitBtn"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %s", want)
		}
	}
}

// TestHandlerCopyButtons checks every file section's header carries one copy
// button holding the file's full repo-relative path — the reviewed section
// included, whose header is all that remains — and the page's script rides
// the async clipboard API, with no legacy fallback.
func TestHandlerCopyButtons(t *testing.T) {
	repo := chdirRepo(t)
	writeFile(t, repo, "a.txt", "one\n")
	commitAll(t, repo, "add a")
	writeFile(t, repo, "a.txt", "one\ntwo\n")
	writeFile(t, repo, "src/deep/nested/file.go", "package deep\n")
	seedReview(t, `{"worktree":["a.txt"]}`)
	if err := repo.LoadCommits(500); err != nil {
		t.Fatal(err)
	}
	app := New(repo, review.Open(gitDir(t)), "HEAD", "worktree", 500)

	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, httptest.NewRequest("GET", "/?rev=HEAD&rev2=worktree", nil))
	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`class="copy" data-copy="a.txt"`,
		`class="copy" data-copy="src/deep/nested/file.go"`,
		`navigator.clipboard.writeText`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %s", want)
		}
	}
	if n := strings.Count(body, `class="copy"`); n != 2 {
		t.Errorf("every section should carry one copy button, got %d", n)
	}
}

func TestHandlerTopbarOptions(t *testing.T) {
	repo := chdirRepo(t)
	writeFile(t, repo, "a.txt", "one\ntwo\n")
	commitAll(t, repo, "add a")
	writeFile(t, repo, "a.txt", "one\ntwo\nthree\n")
	if err := repo.LoadCommits(500); err != nil {
		t.Fatal(err)
	}
	app := New(repo, review.Open(gitDir(t)), "HEAD", "worktree", 500)

	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, httptest.NewRequest("GET", "/?rev=HEAD&rev2=worktree&syntax-highlight=off&context=7", nil))
	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `name="syntax-highlight"`) {
		t.Error("page should carry the syntax-highlight control")
	}
	if !strings.Contains(body, `<option value="off" selected>off</option>`) {
		t.Error("off should be the selected syntax-highlight value")
	}
	if !strings.Contains(body, `name="context"`) {
		t.Error("page should carry the context control")
	}
	if !strings.Contains(body, `value="7"`) {
		t.Error("page should carry context=7")
	}
	if !strings.Contains(body, `name="display"`) {
		t.Error("page should carry the display control")
	}
	if !strings.Contains(body, `<option value="side-by-side" selected>side-by-side</option>`) {
		t.Error("side-by-side should be the selected display value")
	}
	if !strings.Contains(body, "syntax-highlight=off&display=side-by-side&context=7") {
		t.Error("sidebar links should carry the syntax-highlight, display and context params")
	}

	rec = httptest.NewRecorder()
	app.ServeHTTP(rec, httptest.NewRequest("GET", "/?rev=HEAD&rev2=worktree", nil))
	body = rec.Body.String()
	if !strings.Contains(body, `<option value="on" selected>on</option>`) {
		t.Error("syntax highlighting should default to on")
	}
	if !strings.Contains(body, `value="3"`) {
		t.Error("an omitted context should fall back to the default of 3")
	}

	rec = httptest.NewRecorder()
	app.ServeHTTP(rec, httptest.NewRequest("GET", "/?rev=HEAD&rev2=worktree&context=bogus", nil))
	body = rec.Body.String()
	if !strings.Contains(body, `value="3"`) {
		t.Error("an unparsable context should fall back to the default of 3")
	}

	rec = httptest.NewRecorder()
	app.ServeHTTP(rec, httptest.NewRequest("GET", "/?rev=HEAD&rev2=worktree&context=100", nil))
	body = rec.Body.String()
	if !strings.Contains(body, `value="100"`) {
		t.Error("a context beyond the old clamp should pass through")
	}
}

// TestRenderWrapDisplay checks the display mode drives difftastic: the two
// column modes keep a changed line's old and new text on one terminal line,
// inline splits them across lines, and every valid mode renders.
func TestRenderWrapDisplay(t *testing.T) {
	repo := chdirRepo(t)
	writeFile(t, repo, "a.txt", "alpha\nbeta\ngamma\n")
	commitAll(t, repo, "one")
	writeFile(t, repo, "a.txt", "alpha\nBETA\ngamma\ndelta\n")
	blobs := repo.LoadBlobs("HEAD", "worktree", []string{"a.txt"})
	th, _ := ansi.Lookup(ansi.Default)
	tmp := t.TempDir()
	render := func(display string, i int) string {
		return renderWrap("HEAD", "worktree", "a.txt", i, blobs, th, 150, 3, "on", display, tmp)
	}

	side := render("side-by-side", 0)
	if strings.Contains(side, `class="error-line"`) {
		t.Fatalf("side-by-side should render the diff: %s", side)
	}
	oneLine := false
	for _, line := range strings.Split(side, "\n") {
		if strings.Contains(line, "beta") && strings.Contains(line, "BETA") {
			oneLine = true
		}
	}
	if !oneLine {
		t.Errorf("side-by-side should keep beta and BETA on one line: %s", side)
	}

	both := render("side-by-side-show-both", 1)
	if strings.Contains(both, `class="error-line"`) {
		t.Errorf("side-by-side-show-both should render the diff: %s", both)
	}

	inline := render("inline", 2)
	if strings.Contains(inline, `class="error-line"`) {
		t.Fatalf("inline should render the diff: %s", inline)
	}
	for _, line := range strings.Split(inline, "\n") {
		if strings.Contains(line, "beta") && strings.Contains(line, "BETA") {
			t.Errorf("inline should split the changed line across lines, found %q", line)
		}
	}
	if !strings.Contains(inline, "beta") || !strings.Contains(inline, "BETA") {
		t.Errorf("inline should carry both sides of the change: %s", inline)
	}
}

// TestHandlerDisplayMode checks the display param reaches difftastic on both
// render paths: the eager sections on page load and the lazy /diff fetch. An
// omitted or unknown mode means side-by-side.
func TestHandlerDisplayMode(t *testing.T) {
	repo := chdirRepo(t)
	writeFile(t, repo, "a.txt", "alpha\nbeta\ngamma\n")
	commitAll(t, repo, "one")
	writeFile(t, repo, "a.txt", "alpha\nBETA\ngamma\ndelta\n")
	if err := repo.LoadCommits(500); err != nil {
		t.Fatal(err)
	}
	app := New(repo, review.Open(gitDir(t)), "HEAD", "worktree", 500)

	cases := []struct{ param, want string }{
		{"", "side-by-side"},
		{"&display=bogus", "side-by-side"},
		{"&display=side-by-side", "side-by-side"},
		{"&display=inline", "inline"},
	}
	for _, c := range cases {
		for _, path := range []string{
			"/?rev=HEAD&rev2=worktree" + c.param,
			"/diff?rev=HEAD&rev2=worktree&path=a.txt" + c.param,
		} {
			rec := httptest.NewRecorder()
			app.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
			if rec.Code != 200 {
				t.Fatalf("%s: status = %d, want 200", path, rec.Code)
			}
			body := rec.Body.String()
			if strings.Contains(body, `class="error-line"`) {
				t.Errorf("%s: difft should render: %s", path, body)
			}
			oneLine := false
			for _, line := range strings.Split(body, "\n") {
				if strings.Contains(line, "beta") && strings.Contains(line, "BETA") {
					oneLine = true
				}
			}
			if c.want == "inline" && oneLine {
				t.Errorf("%s: inline should split the changed line across lines", path)
			}
			if c.want == "side-by-side" && !oneLine {
				t.Errorf("%s with %s: beta and BETA should sit on one line", path, c.want)
			}
		}
	}

	// the topbar select reflects the requested mode
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, httptest.NewRequest("GET", "/?rev=HEAD&rev2=worktree&display=inline", nil))
	if !strings.Contains(rec.Body.String(), `<option value="inline" selected>inline</option>`) {
		t.Error("the display select should select the requested mode")
	}
}

// TestHandlerSystemTheme checks the theme select and rendering: system is
// the default and leads the select, system-mode diffs reference the page's
// custom properties instead of baked hex, and explicit themes render exactly
// as before.
func TestHandlerSystemTheme(t *testing.T) {
	repo := chdirRepo(t)
	writeFile(t, repo, "src/a.go", "package a\n\nfunc F() {}\n")
	commitAll(t, repo, "add a")
	writeFile(t, repo, "src/a.go", "package a\n\nfunc F() {}\nfunc G() {}\n")
	if err := repo.LoadCommits(500); err != nil {
		t.Fatal(err)
	}
	app := New(repo, review.Open(gitDir(t)), "HEAD", "worktree", 500)

	serve := func(query string) string {
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, httptest.NewRequest("GET", query, nil))
		if rec.Code != 200 {
			t.Fatalf("%s: status = %d, want 200", query, rec.Code)
		}
		return rec.Body.String()
	}

	// no theme param: the page is system, the select selects it first, and
	// the page carries the light-scheme override the browser applies live
	body := serve("/?rev=HEAD&rev2=worktree")
	if !strings.Contains(body, `<body class="theme-system">`) {
		t.Error("the page should default to the system theme")
	}
	sys := strings.Index(body, `<option value="system" selected>`)
	graphite := strings.Index(body, `<option value="graphite">`)
	if sys < 0 || graphite < 0 || sys > graphite {
		t.Errorf("system should lead the select and be selected: %s", body)
	}
	if !strings.Contains(body, "@media (prefers-color-scheme: light)") {
		t.Error("the page should carry the light-scheme override")
	}
	if !varColor.MatchString(body) {
		t.Error("system diffs should reference CSS custom properties")
	}

	// an explicit theme pins: graphite keeps its baked hex and no variables
	body = serve("/?rev=HEAD&rev2=worktree&theme=graphite")
	if !strings.Contains(body, `<body class="theme-graphite">`) {
		t.Error("graphite should pin the graphite theme")
	}
	if varColor.MatchString(body) {
		t.Error("graphite diffs should carry baked hex, not variables")
	}
	body = serve("/?rev=HEAD&rev2=worktree&theme=paper")
	if !strings.Contains(body, `<body class="theme-paper">`) {
		t.Error("paper should pin the paper theme")
	}
	if varColor.MatchString(body) {
		t.Error("paper diffs should carry baked hex, not variables")
	}

	// the lazy /diff path follows the same theme
	for query, want := range map[string]bool{
		"/diff?rev=HEAD&rev2=worktree&path=src/a.go&theme=system":   true,
		"/diff?rev=HEAD&rev2=worktree&path=src/a.go&theme=graphite": false,
	} {
		body = serve(query)
		if got := varColor.MatchString(body); got != want {
			t.Errorf("%s: variable colors = %v, want %v", query, got, want)
		}
	}
}

// varColor matches a diff span colored through the page's custom properties;
// the stylesheet's own var(--code-bg) must not match it.
var varColor = regexp.MustCompile(`var\(--c\d`)

func TestCompileOwnerPattern(t *testing.T) {
	cases := []struct {
		pattern string
		path    string
		match   bool
	}{
		// "*" owns every file, at any depth
		{"*", "a.txt", true},
		{"*", "src/deep/a.txt", true},
		// a pattern without "/" matches at any depth
		{"*.js", "app.js", true},
		{"*.js", "src/app.js", true},
		{"*.js", "src/app.jsx", false},
		{"Makefile", "Makefile", true},
		{"Makefile", "build/Makefile", true},
		{"Makefile", "builder", false},
		// "?" is one character
		{"?.txt", "a.txt", true},
		{"?.txt", "ab.txt", false},
		// a pattern with an internal "/" is relative to the root, and "*"
		// stays within one segment
		{"src/*.go", "src/main.go", true},
		{"src/*.go", "lib/src/main.go", false},
		{"src/*.go", "src/sub/main.go", false},
		// a trailing "/" owns everything inside the directory, which itself
		// matches at any depth unless anchored
		{"apps/", "apps/web/index.html", true},
		{"apps/", "mobile/apps/x/y.go", true},
		{"/apps/", "apps/x.go", true},
		{"/apps/", "mobile/apps/x.go", false},
		// "docs/*" owns direct children only
		{"docs/*", "docs/guide.md", true},
		{"docs/*", "docs/build/trouble.md", false},
		// "**" crosses directories
		{"projects/**/*", "projects/a/b/c.txt", true},
		{"**/logs", "build/logs/run.txt", true},
		{"**/logs", "logs/run.txt", true},
		{"**/logs", "src/main.go", false},
		// a trailing "/" or a literal tail owns the directory's contents
		{"/build/logs/", "build/logs/x.txt", true},
		{"/build/logs/", "src/build/logs/x.txt", false},
		{"/apps/github", "apps/github/x.go", true},
		{"/apps/github", "apps/other/x.go", false},
		// "/" owns everything
		{"/", "any/where/x.txt", true},
	}
	for _, c := range cases {
		re := compileOwnerPattern(c.pattern)
		if re == nil {
			t.Errorf("compileOwnerPattern(%q) = nil", c.pattern)
			continue
		}
		if got := re.MatchString(c.path); got != c.match {
			t.Errorf("pattern %q vs %q: match = %v, want %v", c.pattern, c.path, got, c.match)
		}
	}
}

func TestParseCodeOwners(t *testing.T) {
	rules := parseCodeOwners("# comment line\n\n   \n*.go @go-owner # inline comment\nsrc/ @dev\n")
	if len(rules) != 2 {
		t.Fatalf("got %d rules, want 2", len(rules))
	}
	if got := strings.Join(rules[0].owners, ","); got != "@go-owner" {
		t.Errorf("rule 0 owners = %q, want @go-owner (inline comment dropped)", got)
	}
	if got := strings.Join(rules[1].owners, ","); got != "@dev" {
		t.Errorf("rule 1 owners = %q, want @dev", got)
	}
}

func TestCodeOwnersFor(t *testing.T) {
	rules := parseCodeOwners("* @global\nsrc/ @dev\nsrc/main.go @lead\n")
	cases := []struct {
		path, want string
	}{
		{"README.md", "@global"},
		{"src/app.go", "@dev"},
		{"src/main.go", "@lead"}, // the last matching line wins
		{"src/deep/x.go", "@dev"},
	}
	for _, c := range cases {
		if got := strings.Join(codeOwnersFor(rules, c.path), " "); got != c.want {
			t.Errorf("codeOwnersFor(%q) = %q, want %q", c.path, got, c.want)
		}
	}
}

func TestCodeOwnersOwnerlessLine(t *testing.T) {
	rules := parseCodeOwners("/apps/ @octocat\n/apps/github\n")
	if got := codeOwnersFor(rules, "apps/web/x.go"); len(got) != 1 || got[0] != "@octocat" {
		t.Errorf("apps/web/x.go owners = %v, want [@octocat]", got)
	}
	// the owner-less line claims the files and assigns nobody
	if got := codeOwnersFor(rules, "apps/github/x.go"); len(got) != 0 {
		t.Errorf("apps/github/x.go owners = %v, want none", got)
	}
}

func TestOwnerChips(t *testing.T) {
	repo := chdirRepo(t)
	writeFile(t, repo, "CODEOWNERS", "src/ @org/dev\ndocs/ @org/docs\n")
	app := New(repo, nil, "HEAD", "worktree", 500)
	files := []git.File{
		{Path: "src/a.go", Status: "M", Added: intPtr(3), Deleted: intPtr(1)},
		{Path: "src/b.go", Status: "M", Added: intPtr(2), Deleted: intPtr(2)},
		{Path: "docs/guide.md", Status: "A", Added: intPtr(4), Deleted: intPtr(0)},
		{Path: "logo.png", Status: "A"}, // binary: counts as a file, no lines
		{Path: "README.md", Status: "M", Added: intPtr(1), Deleted: intPtr(0)},
	}
	got := app.ownerChips(files)
	dev, unowned, docs := strings.Index(got, "@org/dev"), strings.Index(got, "unowned"), strings.Index(got, "@org/docs")
	if dev < 0 || unowned < 0 || docs < 0 {
		t.Fatalf("missing chips: %s", got)
	}
	// files owned descending, ties alphabetically: dev and unowned hold 2
	// files each, docs 1
	if !(dev < unowned && unowned < docs) {
		t.Errorf("chips should order by files owned then name: %s", got)
	}
	if !strings.Contains(got, `<span class="stat-chip" data-owner="@org/dev"><span class="co">@org/dev</span> &middot; 2 file(s) &middot; <span class="add">+5</span> <span class="del">&minus;3</span></span>`) {
		t.Errorf("dev chip wrong: %s", got)
	}
	if !strings.Contains(got, `<span class="stat-chip muted" data-owner="unowned"><span class="co">unowned</span> &middot; 2 file(s) &middot; <span class="add">+1</span> <span class="del">&minus;0</span></span>`) {
		t.Errorf("unowned chip wrong: %s", got)
	}
	if !strings.Contains(got, `<span class="stat-chip" data-owner="@org/docs"><span class="co">@org/docs</span> &middot; 1 file(s) &middot; <span class="add">+4</span> <span class="del">&minus;0</span></span>`) {
		t.Errorf("docs chip wrong: %s", got)
	}
}

func TestOwnerChipsMultipleOwners(t *testing.T) {
	repo := chdirRepo(t)
	writeFile(t, repo, "CODEOWNERS", "* @org/a @org/b\n")
	app := New(repo, nil, "HEAD", "worktree", 500)
	files := []git.File{{Path: "x.txt", Status: "M", Added: intPtr(2), Deleted: intPtr(1)}}
	got := app.ownerChips(files)
	if strings.Index(got, "@org/a") > strings.Index(got, "@org/b") {
		t.Errorf("tied chips should order alphabetically: %s", got)
	}
	// a file on a line with several owners counts under each
	if n := strings.Count(got, "1 file(s)"); n != 2 {
		t.Errorf("each owner should carry the file: %s", got)
	}
	if n := strings.Count(got, "+2"); n != 2 {
		t.Errorf("each owner should carry the lines: %s", got)
	}
}

func TestOwnerChipsNoFile(t *testing.T) {
	repo := chdirRepo(t)
	app := New(repo, nil, "HEAD", "worktree", 500)
	files := []git.File{{Path: "a.txt", Status: "M", Added: intPtr(1), Deleted: intPtr(0)}}
	if got := app.ownerChips(files); got != "" {
		t.Errorf("chips without a CODEOWNERS file = %q, want empty", got)
	}
	// the first location found wins
	writeFile(t, repo, "CODEOWNERS", "* @root\n")
	writeFile(t, repo, "docs/CODEOWNERS", "* @docs\n")
	writeFile(t, repo, ".github/CODEOWNERS", "* @gh\n")
	got := app.ownerChips(files)
	if !strings.Contains(got, "@root") || strings.Contains(got, "@docs") || strings.Contains(got, "@gh") {
		t.Errorf("the root CODEOWNERS should win: %s", got)
	}
}

func TestHandlerCodeOwnerChips(t *testing.T) {
	repo := chdirRepo(t)
	writeFile(t, repo, "CODEOWNERS", "src/ @org/dev\ndocs/ @org/docs\n")
	writeFile(t, repo, "src/a.go", "package a\n")
	writeFile(t, repo, "docs/guide.md", "guide\n")
	writeFile(t, repo, "root.txt", "root\n")
	commitAll(t, repo, "add all")
	writeFile(t, repo, "src/a.go", "package a\n\nfunc F() {}\n")
	writeFile(t, repo, "docs/guide.md", "guide\nmore\n")
	writeFile(t, repo, "extra.txt", "extra\n")
	if err := repo.LoadCommits(500); err != nil {
		t.Fatal(err)
	}
	app := New(repo, review.Open(gitDir(t)), "HEAD", "worktree", 500)

	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, httptest.NewRequest("GET", "/?rev=HEAD&rev2=worktree&width=150", nil))
	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`<span class="co">@org/dev</span> &middot; 1 file(s) &middot; <span class="add">+2</span> <span class="del">&minus;0</span>`,
		`<span class="co">@org/docs</span> &middot; 1 file(s) &middot; <span class="add">+1</span> <span class="del">&minus;0</span>`,
		`<span class="co">unowned</span> &middot; 1 file(s) &middot; <span class="add">+1</span> <span class="del">&minus;0</span>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing chip %q in the stats row", want)
		}
	}
}

func TestHandlerNoCodeOwnerChips(t *testing.T) {
	repo := chdirRepo(t)
	writeFile(t, repo, "a.txt", "one\n")
	commitAll(t, repo, "add a")
	writeFile(t, repo, "a.txt", "one\ntwo\n")
	if err := repo.LoadCommits(500); err != nil {
		t.Fatal(err)
	}
	app := New(repo, review.Open(gitDir(t)), "HEAD", "worktree", 500)

	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, httptest.NewRequest("GET", "/?rev=HEAD&rev2=worktree&width=150", nil))
	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if strings.Contains(body, `class="co"`) || strings.Contains(body, "unowned") {
		t.Error("no owner chips without a CODEOWNERS file")
	}
	for _, attr := range []string{"data-owner=", "data-owners=", "data-prefix=", "data-path="} {
		if strings.Contains(body, attr) {
			t.Errorf("markup should be unchanged without a CODEOWNERS file, found %s", attr)
		}
	}
	if !strings.Contains(body, "files changed") {
		t.Error("the stats row should name the changed file count")
	}
}

func TestOwnerAttrs(t *testing.T) {
	repo := chdirRepo(t)
	writeFile(t, repo, "CODEOWNERS", "* @org/a @org/b\nsrc/ @dev\n")
	app := New(repo, nil, "HEAD", "worktree", 500)
	rules, found := app.codeOwnerRules()
	if !found {
		t.Fatal("CODEOWNERS file should be found")
	}
	if got := ownerAttrs(rules, found, "src/x.go"); got != ` data-path="src/x.go" data-owners="@dev"` {
		t.Errorf("ownerAttrs = %q", got)
	}
	// a file on a line with several owners lists each chip that counts it
	if got := ownerAttrs(rules, found, "other.txt"); got != ` data-path="other.txt" data-owners="@org/a @org/b"` {
		t.Errorf("ownerAttrs = %q", got)
	}
	if got := ownerAttrs(nil, false, "src/x.go"); got != "" {
		t.Errorf("ownerAttrs without a CODEOWNERS file = %q, want empty", got)
	}
}

// TestHandlerCommitListRefreshed serves the page after loading the commit
// list once, as main() does at startup, then commits something new and
// serves it again: the new commit must appear without a restart.
func TestHandlerCommitListRefreshed(t *testing.T) {
	repo := chdirRepo(t)
	writeFile(t, repo, "a.txt", "one\n")
	commitAll(t, repo, "add a")
	oldFull := gitIn(t, repo.Dir, "rev-parse", "HEAD")
	app := New(repo, review.Open(gitDir(t)), "HEAD", "worktree", 500)

	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, httptest.NewRequest("GET", "/?rev=HEAD&rev2=worktree", nil))
	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), oldFull[:7]) {
		t.Error("the page should carry the commit loaded at startup")
	}

	// a commit made while the server runs
	writeFile(t, repo, "b.txt", "two\n")
	commitAll(t, repo, "add b")
	newFull := gitIn(t, repo.Dir, "rev-parse", "HEAD")

	rec = httptest.NewRecorder()
	app.ServeHTTP(rec, httptest.NewRequest("GET", "/?rev=HEAD&rev2=worktree", nil))
	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	// the new commit sits at the top of the sidebar list, above the older one
	newIdx := strings.Index(body, `data-commit="`+newFull+`"`)
	oldIdx := strings.Index(body, `data-commit="`+oldFull+`"`)
	if newIdx < 0 || oldIdx < 0 || newIdx >= oldIdx {
		t.Errorf("the new commit should lead the sidebar list: new=%d old=%d", newIdx, oldIdx)
	}
	// and is selectable in both ref pickers
	if n := strings.Count(body, `data-value="`+newFull+`"`); n != 2 {
		t.Errorf("the new commit should appear in both pickers, got %d entries", n)
	}
	if !strings.Contains(body, "add b") {
		t.Error("the new commit's subject should render")
	}

	// the -commits cap still applies on reload
	app.commitCap = 1
	rec = httptest.NewRecorder()
	app.ServeHTTP(rec, httptest.NewRequest("GET", "/?rev=HEAD&rev2=worktree", nil))
	body = rec.Body.String()
	if !strings.Contains(body, `data-commit="`+newFull+`"`) {
		t.Error("the capped reload should still carry the newest commit")
	}
	if strings.Contains(body, `data-commit="`+oldFull+`"`) {
		t.Error("the capped reload should drop commits beyond the cap")
	}
}

// TestHandlerDefaultsHEADHEAD serves the page with no query params: both
// sides open at HEAD, the empty state names HEAD on both, and both pickers
// carry HEAD as their current value — HEAD is no longer an entry in either.
func TestHandlerDefaultsHEADHEAD(t *testing.T) {
	repo := chdirRepo(t)
	writeFile(t, repo, "a.txt", "one\n")
	commitAll(t, repo, "add a")
	app := New(repo, review.Open(gitDir(t)), "HEAD", "HEAD", 500)

	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `<title>difftastic — HEAD vs HEAD</title>`) {
		t.Error("the page should open at HEAD vs HEAD")
	}
	if !strings.Contains(body, "No changed files (HEAD vs HEAD)") {
		t.Error("the empty state should name both sides as HEAD")
	}
	if n := strings.Count(body, `name="rev" value="HEAD"`); n != 1 {
		t.Errorf("the from side should carry HEAD, got %d", n)
	}
	if n := strings.Count(body, `name="rev2" value="HEAD"`); n != 1 {
		t.Errorf("the to side should carry HEAD, got %d", n)
	}
	if n := strings.Count(body, `data-value="HEAD"`); n != 0 {
		t.Errorf("HEAD should not be an entry in either picker, got %d", n)
	}
	if entry := sidebarEntry(body, "HEAD"); entry != "" {
		t.Errorf("HEAD should not be a commit-list entry: %s", entry)
	}
}

// TestHandlerBranchCompare compares the default branch against a feature
// branch holding commits the loaded log does not: those commits lead the
// commit list, newest first, highlighted and clickable to review the commit
// alone, with the reviewed state honoured and the branch selectable in both
// pickers.
func TestHandlerBranchCompare(t *testing.T) {
	repo := chdirRepo(t)
	writeFile(t, repo, "a.txt", "one\n")
	commitAll(t, repo, "base")
	base := gitIn(t, repo.Dir, "rev-parse", "HEAD")
	mainBranch := gitIn(t, repo.Dir, "branch", "--show-current")
	gitIn(t, repo.Dir, "checkout", "-q", "-b", "feature")
	writeFile(t, repo, "b.txt", "two\n")
	commitAll(t, repo, "feat one")
	feat1 := gitIn(t, repo.Dir, "rev-parse", "HEAD")
	writeFile(t, repo, "c.txt", "three\n")
	commitAll(t, repo, "feat two")
	feat2 := gitIn(t, repo.Dir, "rev-parse", "HEAD")
	gitIn(t, repo.Dir, "checkout", "-q", mainBranch)
	// an unstaged change gives the sidebar its unstaged entry
	writeFile(t, repo, "a.txt", "one\ndirty\n")

	// the newest branch commit's change is already reviewed
	key := repo.CommitContentKey(feat2, feat1)
	seedReview(t, `{"`+key+`":["c.txt"]}`)

	app := New(repo, review.Open(gitDir(t)), mainBranch, "feature", 500)
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, httptest.NewRequest("GET", "/?rev="+mainBranch+"&rev2=feature", nil))
	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()

	f2, f1 := sidebarEntry(body, feat2), sidebarEntry(body, feat1)
	if f2 == "" || f1 == "" {
		t.Fatalf("the branch commits should lead the commit list: %s", body)
	}
	// newest first, above the pseudo-refs
	if strings.Index(body, f2) >= strings.Index(body, f1) {
		t.Error("the delta should list the newest commit first")
	}
	if strings.Index(body, f1) >= strings.Index(body, `data-commit="worktree"`) {
		t.Error("the delta should sit above the unstaged entry")
	}
	// highlighted and clickable
	if !strings.Contains(f2, `class="commit cur done"`) {
		t.Errorf("the reviewed branch commit should be current and done: %s", f2)
	}
	if !strings.Contains(f1, `class="commit cur"`) {
		t.Errorf("the pending branch commit should be current: %s", f1)
	}
	if !strings.Contains(f2, `href="/?rev=`+feat1+`&rev2=`+feat2+`&`) {
		t.Errorf("the entry should open the pair that reviews the commit alone: %s", f2)
	}
	if !strings.Contains(f2, `data-tip="+1 &minus;0"`) {
		t.Errorf("the entry should carry its own diff totals: %s", f2)
	}
	// the inclusive pair reaches back to the from side: base is the older
	// commit the review starts from, so it is listed and marked current
	if baseEntry := sidebarEntry(body, base); baseEntry == "" || !strings.Contains(baseEntry, "cur") {
		t.Errorf("the base commit should be the marked from side of the review: %s", baseEntry)
	}
	// the branch is selectable in both pickers
	if n := strings.Count(body, `data-value="feature"`); n != 2 {
		t.Errorf("the branch should be an entry in both pickers, got %d", n)
	}

	// clicking the delta entry reviews the commit alone: the pair of the
	// commit and its parent carries the commit's change only, with the
	// commit marked and the commit below it left out
	rec = httptest.NewRecorder()
	app.ServeHTTP(rec, httptest.NewRequest("GET", "/?rev="+feat1+"&rev2="+feat2, nil))
	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	click := rec.Body.String()
	if !strings.Contains(click, "c.txt") {
		t.Error("the click should carry the commit's file")
	}
	if strings.Contains(click, "b.txt") {
		t.Error("the click should carry the commit's file alone")
	}
	if n := strings.Count(click, `class="commit cur`); n != 1 {
		t.Errorf("the click should mark one commit, got %d", n)
	}
	if !strings.Contains(sidebarEntry(click, feat2), `class="commit cur`) {
		t.Error("the clicked commit should be the marked one")
	}
}

func TestHandlerOwnerFilterMarkup(t *testing.T) {
	repo := chdirRepo(t)
	writeFile(t, repo, "CODEOWNERS", "src/ @org/dev\ndocs/ @org/docs\n")
	writeFile(t, repo, "src/a.go", "package a\n")
	writeFile(t, repo, "src/sub/b.go", "package b\n")
	writeFile(t, repo, "docs/guide.md", "guide\n")
	writeFile(t, repo, "root.txt", "root\n")
	commitAll(t, repo, "add all")
	writeFile(t, repo, "src/a.go", "package a\n\nfunc F() {}\n")
	writeFile(t, repo, "src/sub/b.go", "package b\n\nfunc G() {}\n")
	writeFile(t, repo, "docs/guide.md", "guide\nmore\n")
	writeFile(t, repo, "extra.txt", "extra\n")
	app := New(repo, review.Open(gitDir(t)), "HEAD", "worktree", 500)

	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, httptest.NewRequest("GET", "/?rev=HEAD&rev2=worktree&width=150", nil))
	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	// each chip carries the owner its click filters by
	for _, want := range []string{
		`data-owner="@org/dev"`,
		`data-owner="@org/docs"`,
		`data-owner="unowned"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing chip attribute %s", want)
		}
	}
	// every file carries its path and the chips that count it, once in the
	// sidebar tree and once in the diff sections
	for _, want := range []string{
		`data-path="src/a.go" data-owners="@org/dev"`,
		`data-path="src/sub/b.go" data-owners="@org/dev"`,
		`data-path="docs/guide.md" data-owners="@org/docs"`,
		`data-path="extra.txt" data-owners="unowned"`,
	} {
		if n := strings.Count(body, want); n != 2 {
			t.Errorf("%s should appear once per container, got %d", want, n)
		}
	}
	// directory labels exist only in the sidebar tree and carry their path
	// prefix, so the filter can hide the ones left without visible files;
	// the main pane lists flat sections, so no div-based label renders
	if strings.Contains(body, `<div class="dir"`) {
		t.Error("the main pane should not repeat the file tree's directory labels")
	}
	for _, want := range []string{
		`data-prefix="src/"`,
		`data-prefix="src/sub/"`,
		`data-prefix="docs/"`,
	} {
		if n := strings.Count(body, want); n != 1 {
			t.Errorf("%s should appear once, in the sidebar tree, got %d", want, n)
		}
	}
}

// mergeScenario builds a repo whose feature branch has merged main in, then
// moves on: main carries a base and a main change, feature carries a base, a
// feature commit and the merge, and a tip after it. It returns the repo, the
// tip (HEAD), the merge commit, the merge's first parent, and main's change,
// which feature's own history does not hold.
func mergeScenario(t *testing.T) (repo *git.Repo, tip, merge, mergeParent, mainChange string) {
	t.Helper()
	repo = chdirRepo(t)
	writeFile(t, repo, "a.txt", "one\n")
	commitAll(t, repo, "base")
	mainBranch := gitIn(t, repo.Dir, "branch", "--show-current")
	gitIn(t, repo.Dir, "checkout", "-q", "-b", "feature")
	writeFile(t, repo, "b.txt", "one\n")
	commitAll(t, repo, "feat one")
	gitIn(t, repo.Dir, "checkout", "-q", mainBranch)
	writeFile(t, repo, "m.txt", "main\n")
	commitAll(t, repo, "main change")
	mainChange = gitIn(t, repo.Dir, "rev-parse", "HEAD")
	gitIn(t, repo.Dir, "checkout", "-q", "feature")
	gitIn(t, repo.Dir, "merge", "-q", "--no-ff", mainBranch, "-m", "merge main")
	merge = gitIn(t, repo.Dir, "rev-parse", "HEAD")
	mergeParent = gitIn(t, repo.Dir, "rev-parse", "HEAD^")
	writeFile(t, repo, "c.txt", "tip\n")
	commitAll(t, repo, "tip")
	tip = gitIn(t, repo.Dir, "rev-parse", "HEAD")
	return repo, tip, merge, mergeParent, mainChange
}

// TestHandlerSidebarHeadCommitEntry checks the sidebar carries no standalone
// HEAD entry — the head commit's own entry is the HEAD side, marked current
// in the HEAD vs HEAD view and reviewing HEAD alone — and that the commit
// list is the first-parent chain: the merge stands as a single entry carrying
// its own totals, none of main's commits appear, and the pickers offer the
// same chain without HEAD.
func TestHandlerSidebarHeadCommitEntry(t *testing.T) {
	repo, tip, merge, _, mainChange := mergeScenario(t)
	// an unstaged change gives the sidebar its unstaged entry, so the head
	// commit can be seen to sit after the pseudo-refs
	writeFile(t, repo, "a.txt", "one\ndirty\n")
	if err := repo.LoadCommits(500); err != nil {
		t.Fatal(err)
	}
	app := New(repo, review.Open(gitDir(t)), "HEAD", "HEAD", 500)

	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, httptest.NewRequest("GET", "/?rev=HEAD&rev2=HEAD", nil))
	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()

	// the sidebar carries no standalone HEAD entry
	if entry := sidebarEntry(body, "HEAD"); entry != "" {
		t.Errorf("the sidebar should carry no HEAD entry: %s", entry)
	}
	// the head commit's entry is the HEAD side: it opens the pair of HEAD
	// and its parent, the merge, which reviews HEAD alone, and wears the
	// current mark
	tipEntry := sidebarEntry(body, tip)
	if tipEntry == "" {
		t.Fatal("the head commit should carry an entry")
	}
	if !strings.Contains(tipEntry, `href="/?rev=`+merge+`&rev2=`+tip+`&`) {
		t.Errorf("the head commit should open the pair that reviews HEAD alone: %s", tipEntry)
	}
	if !strings.Contains(tipEntry, `class="commit cur`) {
		t.Errorf("the head commit should be the current side: %s", tipEntry)
	}
	// it sits after the unstaged pseudo-ref
	unstaged := sidebarEntry(body, "worktree")
	if unstaged == "" {
		t.Fatal("the dirty worktree should carry an unstaged entry")
	}
	if strings.Index(body, unstaged) > strings.Index(body, tipEntry) {
		t.Error("the head commit should sit after the pseudo-refs")
	}

	// the merge stands as a single entry carrying the totals of the changes
	// it made itself: it only auto-merged, so it reads +0 −0
	mergeEntry := sidebarEntry(body, merge)
	if mergeEntry == "" {
		t.Fatal("the merge should carry an entry")
	}
	if !strings.Contains(mergeEntry, `data-tip="+0 &minus;0"`) {
		t.Errorf("the clean merge should read +0 −0: %s", mergeEntry)
	}
	// none of main's commits appear in the sidebar
	if entry := sidebarEntry(body, mainChange); entry != "" {
		t.Errorf("main's commit should not appear in the sidebar: %s", entry)
	}
	// the pickers offer the same chain: the commits, not main's, and no HEAD
	for _, want := range []string{tip, merge} {
		if n := strings.Count(body, `data-value="`+want+`"`); n != 2 {
			t.Errorf("picker should carry %s on both sides, got %d", want[:7], n)
		}
	}
	if strings.Contains(body, `data-value="HEAD"`) {
		t.Error("HEAD should not be a picker entry")
	}
	if strings.Contains(body, `data-value="`+mainChange+`"`) {
		t.Error("main's commit should not appear in the pickers")
	}
}

// TestHandlerMergeMessages checks the messages above a merge's own review
// list the merge alone, not its parent and not the commits it brought in.
func TestHandlerMergeMessages(t *testing.T) {
	repo, _, merge, mergeParent, _ := mergeScenario(t)
	if err := repo.LoadCommits(500); err != nil {
		t.Fatal(err)
	}
	app := New(repo, review.Open(gitDir(t)), mergeParent, merge, 500)

	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, httptest.NewRequest("GET", "/?rev="+mergeParent+"&rev2="+merge, nil))
	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	// the pair sits side by side, so the review carries the merge alone: one
	// card, the merge's, and none of the work it brought in
	if n := strings.Count(body, `<details class="msg-card"`); n != 1 {
		t.Errorf("the merge's view should carry one message card, got %d", n)
	}
	if !strings.Contains(body, `<span class="msg-subj">merge main</span>`) {
		t.Error("the message card should be the merge's")
	}
	if strings.Contains(body, `<span class="msg-subj">feat one</span>`) {
		t.Error("the merge's view should not list its parent's message")
	}
	if strings.Contains(body, `<span class="msg-subj">main change</span>`) {
		t.Error("the merge's messages should not list what it brought in")
	}
}

// TestHandlerCleanMergeReview checks a merge that only auto-merged: both
// orders of the pair with its parent review the changes the merge made
// itself, which is none, so the review opens empty either way — none of the
// commits the merge sits on and none of the work it brought in join it.
func TestHandlerCleanMergeReview(t *testing.T) {
	repo, _, merge, mergeParent, _ := mergeScenario(t)
	if err := repo.LoadCommits(500); err != nil {
		t.Fatal(err)
	}
	app := New(repo, review.Open(gitDir(t)), mergeParent, merge, 500)

	serve := func(rev, rev2 string) string {
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, httptest.NewRequest("GET", "/?rev="+rev+"&rev2="+rev2, nil))
		if rec.Code != 200 {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		return rec.Body.String()
	}

	// the reversed pair reviews the merge's own changes: it only auto-merged,
	// so the review opens empty and none of the work it brought in appears
	body := serve(merge, mergeParent)
	if !strings.Contains(body, "No changed files (") {
		t.Errorf("the reversed pair should open empty: %s", body)
	}
	if strings.Contains(body, "m.txt") {
		t.Error("none of the work the merge brought in should appear")
	}
	if strings.Contains(body, "files changed") {
		t.Error("an empty review should carry no stats row")
	}

	// the forward pair is the merge and its parent, so it reviews the merge
	// alone: the merge only auto-merged, so the review opens empty and none
	// of the work it brought in appears
	body = serve(mergeParent, merge)
	if !strings.Contains(body, "No changed files (") {
		t.Errorf("the merge's own review should open empty: %s", body)
	}
	if strings.Contains(body, "m.txt") {
		t.Error("none of the work the merge brought in should appear")
	}
}

// TestHandlerMergeReview checks a merge that resolved conflicts: either
// order of the pair with its first parent reviews the changes the merge made
// itself — the resolved file against the first parent — and none of the work
// it brought in.
func TestHandlerMergeReview(t *testing.T) {
	repo := chdirRepo(t)
	writeFile(t, repo, "a.txt", "one\n")
	commitAll(t, repo, "base")
	mainBranch := gitIn(t, repo.Dir, "branch", "--show-current")
	gitIn(t, repo.Dir, "checkout", "-q", "-b", "feature")
	writeFile(t, repo, "a.txt", "branch change\n")
	writeFile(t, repo, "b.txt", "branch\n")
	commitAll(t, repo, "branch one")
	gitIn(t, repo.Dir, "checkout", "-q", mainBranch)
	writeFile(t, repo, "a.txt", "main change\n")
	writeFile(t, repo, "m.txt", "main\n")
	commitAll(t, repo, "main one")
	gitIn(t, repo.Dir, "checkout", "-q", "feature")
	// a.txt conflicts; the resolution keeps main's line and adds one of the
	// merge's own
	cmd := exec.Command("git", "merge", "--no-ff", mainBranch, "-m", "merge main")
	cmd.Dir = repo.Dir
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("the merge should conflict on a.txt: %s", out)
	}
	writeFile(t, repo, "a.txt", "main change\nresolved line\n")
	commitAll(t, repo, "merge resolved")
	merge := gitIn(t, repo.Dir, "rev-parse", "HEAD")
	mergeParent := gitIn(t, repo.Dir, "rev-parse", "HEAD^")
	if err := repo.LoadCommits(500); err != nil {
		t.Fatal(err)
	}
	app := New(repo, review.Open(gitDir(t)), mergeParent, merge, 500)

	serve := func(rev, rev2 string) string {
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, httptest.NewRequest("GET", "/?rev="+rev+"&rev2="+rev2, nil))
		if rec.Code != 200 {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		return rec.Body.String()
	}

	// the reversed pair reviews the merge's own change: the resolved a.txt
	// against the first parent, and none of the m.txt it brought in
	body := serve(merge, mergeParent)
	if !strings.Contains(body, `data-copy="a.txt"`) {
		t.Errorf("the review should carry the resolved a.txt: %s", body)
	}
	if strings.Contains(body, "m.txt") {
		t.Error("the review should not carry the work the merge brought in")
	}
	if n := strings.Count(body, `<h2 id="f`); n != 1 {
		t.Errorf("the review should carry one file section, got %d", n)
	}

	// the forward pair is the merge and its parent, so it reviews the merge
	// alone: the resolved a.txt the merge made itself, and neither the b.txt
	// the parent wrote nor the m.txt the merge brought in
	body = serve(mergeParent, merge)
	if !strings.Contains(body, `data-copy="a.txt"`) {
		t.Errorf("the review should carry the resolved a.txt: %s", body)
	}
	if strings.Contains(body, "b.txt") || strings.Contains(body, "m.txt") {
		t.Error("the review should carry the merge's own change alone")
	}
	if n := strings.Count(body, `<h2 id="f`); n != 1 {
		t.Errorf("the merge's own review should carry one file section, got %d", n)
	}
}
