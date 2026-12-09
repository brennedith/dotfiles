package main

import (
	"errors"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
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

// chdirRepo chdirs into a fresh temp repo and restores the cwd afterwards. The
// git helper runs in the process cwd, so tests must chdir, not just set root.
func chdirRepo(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	oldWd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	oldRoot := root
	root = tmp
	t.Cleanup(func() {
		os.Chdir(oldWd)
		root = oldRoot
	})
	gitIn(t, tmp, "init", "-q")
	gitIn(t, tmp, "config", "user.email", "test@example.com")
	gitIn(t, tmp, "config", "user.name", "Test")
	gitIn(t, tmp, "config", "commit.gpgsign", "false")
	return tmp
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	full := filepath.Join(root, path)
	if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func commitAll(t *testing.T, msg string) {
	t.Helper()
	gitIn(t, root, "add", "-A")
	gitIn(t, root, "commit", "-q", "-m", msg)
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

func TestPyEscape(t *testing.T) {
	got := pyEscape(`a<b>&"'`)
	want := "a&lt;b&gt;&amp;&quot;&#x27;"
	if got != want {
		t.Errorf("pyEscape = %q, want %q", got, want)
	}
}

func TestURLQuote(t *testing.T) {
	if got := urlQuote("a b/c", true); got != "a+b%2Fc" {
		t.Errorf("urlQuote(plus) = %q, want a+b%%2Fc", got)
	}
	if got := urlQuote("a b/c", false); got != "a%20b/c" {
		t.Errorf("urlQuote(raw) = %q, want a%%20b/c", got)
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
	entries := []refEntry{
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
	if !strings.Contains(got, `a&quot;b`) {
		t.Errorf("label should be escaped: %s", got)
	}
}

func TestBuildTreeFlattenTree(t *testing.T) {
	files := []fileInfo{
		{path: "a/b/c.txt"},
		{path: "a/x.txt"},
		{path: "z.txt"},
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
	files := []fileInfo{
		{path: "src/a.txt", status: "M", added: intPtr(2), deleted: intPtr(1)},
		{path: "z.txt", status: "A", added: intPtr(3), deleted: intPtr(0)},
	}
	oldReviewed := reviewed
	reviewed = map[string]map[string]bool{"worktree": {"z.txt": true}}
	t.Cleanup(func() { reviewed = oldReviewed })

	got := fileTree(files, "worktree")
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
	f := fileInfo{path: "a.txt", status: "M", added: intPtr(2), deleted: intPtr(1)}
	got := sectionHead(0, f, false, "HEAD", "worktree", "/")
	if !strings.Contains(got, `id="f0"`) {
		t.Errorf("missing anchor id: %s", got)
	}
	if !strings.Contains(got, "reviewed") {
		t.Errorf("missing reviewed label: %s", got)
	}
	if !strings.Contains(got, "/toggle?rev2=worktree") || !strings.Contains(got, "path=a.txt") {
		t.Errorf("missing toggle link: %s", got)
	}
	if !strings.Contains(got, `class="head"`) {
		t.Errorf("missing head class: %s", got)
	}

	done := sectionHead(0, f, true, "HEAD", "worktree", "/")
	if !strings.Contains(done, "unreview") {
		t.Errorf("done section should offer unreview: %s", done)
	}
	if !strings.Contains(done, `class="head done"`) {
		t.Errorf("done section should carry the done class: %s", done)
	}
}

func TestRefs(t *testing.T) {
	oldCommits := commits
	commits = []commitInfo{
		{hash: "1111111111111111111111111111111111111111", label: "1111111 one"},
		{hash: "2222222222222222222222222222222222222222", label: "2222222 two"},
	}
	t.Cleanup(func() { commits = oldCommits })

	entries := refs()
	if len(entries) != 5 {
		t.Fatalf("got %d entries, want 5", len(entries))
	}
	if entries[0] != (refEntry{"worktree", "unstaged"}) {
		t.Errorf("entry 0 = %+v", entries[0])
	}
	if entries[1] != (refEntry{"index", "staged"}) {
		t.Errorf("entry 1 = %+v", entries[1])
	}
	if entries[2] != (refEntry{"HEAD", "HEAD"}) {
		t.Errorf("entry 2 = %+v", entries[2])
	}
	if entries[3].value != "1111111111111111111111111111111111111111" {
		t.Errorf("entry 3 = %+v", entries[3])
	}
	if entries[4].value != "2222222222222222222222222222222222222222" {
		t.Errorf("entry 4 = %+v", entries[4])
	}
}

func TestToggleReviewLoadReview(t *testing.T) {
	chdirRepo(t)
	oldReviewed := reviewed
	loadReview()
	t.Cleanup(func() { reviewed = oldReviewed })

	toggleReview("worktree", "a.txt")
	loadReview()
	if !reviewed["worktree"]["a.txt"] {
		t.Error("expected a.txt in the worktree bucket after toggle")
	}
	toggleReview("worktree", "a.txt")
	loadReview()
	if reviewed["worktree"]["a.txt"] {
		t.Error("expected a.txt removed after second toggle")
	}
}

// rebaseReview creates a new base branch and rebases the reviewed commit onto
// it, rewriting history below the reviewed commit. It returns the rebased
// hash and its parent. The working tree is left clean on the original branch.
func rebaseReview(t *testing.T) (hash, parent string) {
	t.Helper()
	branch := gitIn(t, root, "branch", "--show-current")
	gitIn(t, root, "branch", "base-point", "HEAD~1")
	gitIn(t, root, "checkout", "-q", "-b", "newbase", "base-point")
	writeFile(t, "b.txt", "base change\n")
	commitAll(t, "new base")
	gitIn(t, root, "checkout", "-q", branch)
	gitIn(t, root, "rebase", "newbase")
	return gitIn(t, root, "rev-parse", "HEAD"), gitIn(t, root, "rev-parse", "HEAD~1")
}

func TestContentKeySurvivesRebase(t *testing.T) {
	chdirRepo(t)
	writeFile(t, "a.txt", "one\n")
	commitAll(t, "base")
	writeFile(t, "a.txt", "one\ntwo\n")
	commitAll(t, "reviewed")
	hashBefore := gitIn(t, root, "rev-parse", "HEAD")
	parentBefore := gitIn(t, root, "rev-parse", "HEAD~1")
	keyBefore := commitContentKey(hashBefore, parentBefore)
	if keyBefore == "" {
		t.Fatal("empty content key for the reviewed commit")
	}

	hashAfter, parentAfter := rebaseReview(t)
	if hashBefore == hashAfter {
		t.Error("rebase should have rewritten the commit hash")
	}
	keyAfter := commitContentKey(hashAfter, parentAfter)
	if keyBefore != keyAfter {
		t.Errorf("content key changed across rebase: %s -> %s", keyBefore, keyAfter)
	}
}

func TestToggleReviewUsesContentKey(t *testing.T) {
	chdirRepo(t)
	writeFile(t, "a.txt", "one\n")
	commitAll(t, "base")
	hash := gitIn(t, root, "rev-parse", "HEAD")
	key := commitContentKey(hash, commitParent(hash))
	if key == "" {
		t.Fatal("empty content key")
	}

	oldReviewed := reviewed
	loadReview()
	t.Cleanup(func() { reviewed = oldReviewed })

	toggleReview(hash, "a.txt")
	if !reviewed[key]["a.txt"] {
		t.Errorf("toggle should key state by content key %s, got %v", key, reviewed)
	}
	if reviewed[hash] != nil {
		t.Errorf("toggle should not key state by commit hash: %v", reviewed)
	}
}

func TestSidebarDoneSurvivesRebase(t *testing.T) {
	chdirRepo(t)
	writeFile(t, "a.txt", "one\n")
	commitAll(t, "base")
	writeFile(t, "a.txt", "one\ntwo\n")
	commitAll(t, "reviewed")
	hashBefore := gitIn(t, root, "rev-parse", "HEAD")
	parentBefore := gitIn(t, root, "rev-parse", "HEAD~1")
	key := commitContentKey(hashBefore, parentBefore)

	oldReviewed := reviewed
	oldCommits := commits
	t.Cleanup(func() {
		reviewed = oldReviewed
		commits = oldCommits
	})

	// mark the change reviewed under its pre-rebase content key, as a prior
	// review session would have
	reviewed = map[string]map[string]bool{key: {"a.txt": true}}

	hashAfter, parentAfter := rebaseReview(t)

	commits = []commitInfo{{hash: hashAfter, parent: parentAfter, subject: "reviewed", label: hashAfter[:7] + " reviewed", files: []string{"a.txt"}}}
	got := sidebar(parentAfter, hashAfter, 150, 3, "dracula", "on")
	if !strings.Contains(got, "done") {
		t.Errorf("rebased commit should show done: %s", got)
	}
}

func TestResolveRef(t *testing.T) {
	chdirRepo(t)
	writeFile(t, "a.txt", "one\n")
	commitAll(t, "add a")
	full := gitIn(t, root, "rev-parse", "HEAD")

	cases := map[string]string{
		full[:7]:      full,
		"worktree":    "worktree",
		"index":       "index",
		"HEAD":        "HEAD",
		"no-such-ref": "no-such-ref",
	}
	for in, want := range cases {
		if got := resolveRef(in); got != want {
			t.Errorf("resolveRef(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestValidatePositional(t *testing.T) {
	chdirRepo(t)
	writeFile(t, "a.txt", "one\n")
	commitAll(t, "add a")

	subdir := filepath.Join(root, "subdir")
	if err := os.MkdirAll(subdir, 0755); err != nil {
		t.Fatal(err)
	}

	for _, in := range []string{"subdir", filepath.Join(root, "subdir"), "a.txt", filepath.Join(root, "a.txt")} {
		if err := validatePositional(in); err == nil {
			t.Errorf("validatePositional(%q) = nil, want error", in)
		}
	}

	for _, in := range []string{"HEAD", "no-such-ref"} {
		if err := validatePositional(in); err != nil {
			t.Errorf("validatePositional(%q) = %v, want nil", in, err)
		}
	}
}

func TestChangedFilesUnstaged(t *testing.T) {
	chdirRepo(t)
	writeFile(t, "a.txt", "one\ntwo\n")
	commitAll(t, "add a")
	writeFile(t, "a.txt", "one\ntwo\nthree\n")
	writeFile(t, "new_test.go", "package x\n\nfunc TestIt(t *testing.T) {}\n")

	files, errMsg := changedFiles("HEAD", "worktree")
	if errMsg != "" {
		t.Fatal(errMsg)
	}
	byPath := map[string]fileInfo{}
	for _, f := range files {
		byPath[f.path] = f
	}
	a, ok := byPath["a.txt"]
	if !ok {
		t.Fatal("a.txt missing from the diff")
	}
	if a.status != "M" {
		t.Errorf("a.txt status = %q, want M", a.status)
	}
	if a.added == nil || *a.added != 1 {
		t.Errorf("a.txt added = %v, want 1", a.added)
	}
	n, ok := byPath["new_test.go"]
	if !ok {
		t.Fatal("untracked file new_test.go missing from the diff")
	}
	if n.status != "A" {
		t.Errorf("new_test.go status = %q, want A", n.status)
	}
	if n.added == nil || *n.added != 3 {
		t.Errorf("new_test.go added = %v, want 3", n.added)
	}
	if n.deleted == nil || *n.deleted != 0 {
		t.Errorf("new_test.go deleted = %v, want 0", n.deleted)
	}
}

func TestChangedFilesStaged(t *testing.T) {
	chdirRepo(t)
	writeFile(t, "a.txt", "one\n")
	commitAll(t, "add a")
	writeFile(t, "a.txt", "one\ntwo\n")
	gitIn(t, root, "add", "a.txt")

	files, errMsg := changedFiles("HEAD", "index")
	if errMsg != "" {
		t.Fatal(errMsg)
	}
	if len(files) != 1 || files[0].path != "a.txt" {
		t.Fatalf("got %+v, want a.txt only", files)
	}
	if files[0].status != "M" {
		t.Errorf("a.txt status = %q, want M", files[0].status)
	}

	// untracked files are not part of the staged diff
	writeFile(t, "untracked.txt", "hello\n")
	files, errMsg = changedFiles("HEAD", "index")
	if errMsg != "" {
		t.Fatal(errMsg)
	}
	for _, f := range files {
		if f.path == "untracked.txt" {
			t.Error("untracked file should not appear in the staged diff")
		}
	}
}

func TestChangedFilesBinaryUntracked(t *testing.T) {
	chdirRepo(t)
	writeFile(t, "a.txt", "one\n")
	commitAll(t, "add a")
	full := filepath.Join(root, "blob.bin")
	if err := os.WriteFile(full, []byte{0x00, 0x01, 0x02}, 0644); err != nil {
		t.Fatal(err)
	}

	files, errMsg := changedFiles("HEAD", "worktree")
	if errMsg != "" {
		t.Fatal(errMsg)
	}
	for _, f := range files {
		if f.path == "blob.bin" {
			if f.status != "A" {
				t.Errorf("blob.bin status = %q, want A", f.status)
			}
			if f.added != nil {
				t.Errorf("binary file should have no line count, got added=%d", *f.added)
			}
			return
		}
	}
	t.Error("blob.bin missing from the diff")
}

func TestChangedFilesSameSide(t *testing.T) {
	chdirRepo(t)
	writeFile(t, "a.txt", "one\n")
	commitAll(t, "add a")
	writeFile(t, "a.txt", "one\ntwo\n")

	files, errMsg := changedFiles("worktree", "worktree")
	if errMsg != "" {
		t.Fatal(errMsg)
	}
	if len(files) != 0 {
		t.Errorf("worktree vs worktree should be empty, got %v", files)
	}
}

func TestHandlerSmoke(t *testing.T) {
	chdirRepo(t)
	writeFile(t, "a.txt", "one\ntwo\n")
	commitAll(t, "add a")
	writeFile(t, "a.txt", "one\ntwo\nthree\n")
	writeFile(t, "new_test.go", "package x\n\nfunc TestIt(t *testing.T) {}\n")

	full := gitIn(t, root, "rev-parse", "HEAD")
	oldCommits, oldRefs, oldReviewed, oldDefaultRev, oldDefaultRev2 := commits, refsList, reviewed, defaultRev, defaultRev2
	oldCap, oldExtra := commitCap, extraRefs
	commitCap = 500
	extraRefs = nil
	commits = []commitInfo{{hash: full, parent: full, subject: "add a", label: full[:7] + " add a", files: []string{"a.txt"}}}
	defaultRev, defaultRev2 = "HEAD", "worktree"
	reviewed = map[string]map[string]bool{}
	refsList = refs()
	t.Cleanup(func() {
		commits, refsList, reviewed, defaultRev, defaultRev2 = oldCommits, oldRefs, oldReviewed, oldDefaultRev, oldDefaultRev2
		commitCap, extraRefs = oldCap, oldExtra
	})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/?rev=HEAD&rev2=worktree&theme=dracula&width=150", nil)
	handler(rec, req)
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

func TestParseFlags(t *testing.T) {
	t.Run("default", func(t *testing.T) {
		dir, n, pos, err := parseFlags(nil)
		if err != nil {
			t.Fatal(err)
		}
		if dir != "." || n != 500 || len(pos) != 0 {
			t.Errorf("got dir=%q n=%d pos=%v", dir, n, pos)
		}
	})
	t.Run("dir", func(t *testing.T) {
		for _, args := range [][]string{
			{"-dir", "/tmp/repo"},
			{"-dir=/tmp/repo"},
			{"--dir", "/tmp/repo"},
		} {
			dir, _, _, err := parseFlags(args)
			if err != nil {
				t.Fatal(err)
			}
			if dir != "/tmp/repo" {
				t.Errorf("dir = %q, want /tmp/repo", dir)
			}
		}
	})
	t.Run("commits", func(t *testing.T) {
		cases := []struct {
			args []string
			n    int
		}{
			{[]string{"-commits", "100"}, 100},
			{[]string{"-commits=100"}, 100},
			{[]string{"-commits", "-1"}, -1},
			{[]string{"-commits=-1"}, -1},
			{[]string{"-commits", "0"}, 0},
		}
		for _, c := range cases {
			_, n, _, err := parseFlags(c.args)
			if err != nil {
				t.Fatal(err)
			}
			if n != c.n {
				t.Errorf("args %v: n = %d, want %d", c.args, n, c.n)
			}
		}
	})
	t.Run("commits invalid", func(t *testing.T) {
		for _, args := range [][]string{
			{"-commits", "abc"},
			{"-commits", "-2"},
			{"-commits"},
		} {
			_, _, _, err := parseFlags(args)
			if err == nil {
				t.Errorf("args %v: want an error", args)
			}
		}
	})
	t.Run("positional", func(t *testing.T) {
		_, _, pos, err := parseFlags([]string{"HEAD", "HEAD~1"})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Join(pos, ",") != "HEAD,HEAD~1" {
			t.Errorf("pos = %v", pos)
		}
	})
	t.Run("too many positional", func(t *testing.T) {
		_, _, _, err := parseFlags([]string{"a", "b", "c"})
		if err == nil {
			t.Error("want an error")
		}
	})
	t.Run("unknown flag", func(t *testing.T) {
		_, _, _, err := parseFlags([]string{"-bogus"})
		if err == nil {
			t.Error("want an error")
		}
	})
	t.Run("help", func(t *testing.T) {
		_, _, _, err := parseFlags([]string{"-h"})
		if !errors.Is(err, errHelp) {
			t.Errorf("err = %v, want errHelp", err)
		}
	})
}

func TestMain(m *testing.M) {
	os.Exit(m.Run())
}

func TestHandlerTopbarOptions(t *testing.T) {
	chdirRepo(t)
	writeFile(t, "a.txt", "one\ntwo\n")
	commitAll(t, "add a")
	writeFile(t, "a.txt", "one\ntwo\nthree\n")

	oldRefs, oldReviewed, oldDefaultRev, oldDefaultRev2 := refsList, reviewed, defaultRev, defaultRev2
	oldCap, oldExtra := commitCap, extraRefs
	commitCap = 500
	extraRefs = nil
	defaultRev, defaultRev2 = "HEAD", "worktree"
	reviewed = map[string]map[string]bool{}
	refsList = refs()
	t.Cleanup(func() {
		refsList, reviewed, defaultRev, defaultRev2 = oldRefs, oldReviewed, oldDefaultRev, oldDefaultRev2
		commitCap, extraRefs = oldCap, oldExtra
	})

	req := httptest.NewRequest("GET", "/?rev=HEAD&rev2=worktree&syntax-highlight=off&context=7", nil)
	rec := httptest.NewRecorder()
	handler(rec, req)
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
	if !strings.Contains(body, "syntax-highlight=off&context=7") {
		t.Error("sidebar links should carry the syntax-highlight and context params")
	}

	rec = httptest.NewRecorder()
	handler(rec, httptest.NewRequest("GET", "/?rev=HEAD&rev2=worktree", nil))
	body = rec.Body.String()
	if !strings.Contains(body, `<option value="on" selected>on</option>`) {
		t.Error("syntax highlighting should default to on")
	}
	if !strings.Contains(body, `value="3"`) {
		t.Error("an omitted context should fall back to the default of 3")
	}

	rec = httptest.NewRecorder()
	handler(rec, httptest.NewRequest("GET", "/?rev=HEAD&rev2=worktree&context=bogus", nil))
	body = rec.Body.String()
	if !strings.Contains(body, `value="3"`) {
		t.Error("an unparsable context should fall back to the default of 3")
	}

	rec = httptest.NewRecorder()
	handler(rec, httptest.NewRequest("GET", "/?rev=HEAD&rev2=worktree&context=100", nil))
	body = rec.Body.String()
	if !strings.Contains(body, `value="100"`) {
		t.Error("a context beyond the old clamp should pass through")
	}
}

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
	chdirRepo(t)
	writeFile(t, "CODEOWNERS", "src/ @org/dev\ndocs/ @org/docs\n")
	files := []fileInfo{
		{path: "src/a.go", status: "M", added: intPtr(3), deleted: intPtr(1)},
		{path: "src/b.go", status: "M", added: intPtr(2), deleted: intPtr(2)},
		{path: "docs/guide.md", status: "A", added: intPtr(4), deleted: intPtr(0)},
		{path: "logo.png", status: "A"}, // binary: counts as a file, no lines
		{path: "README.md", status: "M", added: intPtr(1), deleted: intPtr(0)},
	}
	got := ownerChips(files)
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
	chdirRepo(t)
	writeFile(t, "CODEOWNERS", "* @org/a @org/b\n")
	files := []fileInfo{{path: "x.txt", status: "M", added: intPtr(2), deleted: intPtr(1)}}
	got := ownerChips(files)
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
	chdirRepo(t)
	files := []fileInfo{{path: "a.txt", status: "M", added: intPtr(1), deleted: intPtr(0)}}
	if got := ownerChips(files); got != "" {
		t.Errorf("chips without a CODEOWNERS file = %q, want empty", got)
	}
	// the first location found wins
	writeFile(t, "CODEOWNERS", "* @root\n")
	writeFile(t, "docs/CODEOWNERS", "* @docs\n")
	writeFile(t, ".github/CODEOWNERS", "* @gh\n")
	got := ownerChips(files)
	if !strings.Contains(got, "@root") || strings.Contains(got, "@docs") || strings.Contains(got, "@gh") {
		t.Errorf("the root CODEOWNERS should win: %s", got)
	}
}

func TestHandlerCodeOwnerChips(t *testing.T) {
	chdirRepo(t)
	writeFile(t, "CODEOWNERS", "src/ @org/dev\ndocs/ @org/docs\n")
	writeFile(t, "src/a.go", "package a\n")
	writeFile(t, "docs/guide.md", "guide\n")
	writeFile(t, "root.txt", "root\n")
	commitAll(t, "add all")
	writeFile(t, "src/a.go", "package a\n\nfunc F() {}\n")
	writeFile(t, "docs/guide.md", "guide\nmore\n")
	writeFile(t, "extra.txt", "extra\n")

	oldCommits, oldRefs, oldReviewed, oldDefaultRev, oldDefaultRev2 := commits, refsList, reviewed, defaultRev, defaultRev2
	oldCap, oldExtra := commitCap, extraRefs
	commitCap = 500
	extraRefs = nil
	full := gitIn(t, root, "rev-parse", "HEAD")
	commits = []commitInfo{{hash: full, parent: full, subject: "add all", label: full[:7] + " add all", files: []string{"CODEOWNERS", "src/a.go", "docs/guide.md", "root.txt"}}}
	defaultRev, defaultRev2 = "HEAD", "worktree"
	reviewed = map[string]map[string]bool{}
	refsList = refs()
	t.Cleanup(func() {
		commits, refsList, reviewed, defaultRev, defaultRev2 = oldCommits, oldRefs, oldReviewed, oldDefaultRev, oldDefaultRev2
		commitCap, extraRefs = oldCap, oldExtra
	})

	rec := httptest.NewRecorder()
	handler(rec, httptest.NewRequest("GET", "/?rev=HEAD&rev2=worktree&width=150", nil))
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
	chdirRepo(t)
	writeFile(t, "a.txt", "one\n")
	commitAll(t, "add a")
	writeFile(t, "a.txt", "one\ntwo\n")

	oldCommits, oldRefs, oldReviewed, oldDefaultRev, oldDefaultRev2 := commits, refsList, reviewed, defaultRev, defaultRev2
	oldCap, oldExtra := commitCap, extraRefs
	commitCap = 500
	extraRefs = nil
	full := gitIn(t, root, "rev-parse", "HEAD")
	commits = []commitInfo{{hash: full, parent: full, subject: "add a", label: full[:7] + " add a", files: []string{"a.txt"}}}
	defaultRev, defaultRev2 = "HEAD", "worktree"
	reviewed = map[string]map[string]bool{}
	refsList = refs()
	t.Cleanup(func() {
		commits, refsList, reviewed, defaultRev, defaultRev2 = oldCommits, oldRefs, oldReviewed, oldDefaultRev, oldDefaultRev2
		commitCap, extraRefs = oldCap, oldExtra
	})

	rec := httptest.NewRecorder()
	handler(rec, httptest.NewRequest("GET", "/?rev=HEAD&rev2=worktree&width=150", nil))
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
	if !strings.Contains(body, "changed file(s)") {
		t.Error("the stats row should render as before")
	}
}

func TestOwnerAttrs(t *testing.T) {
	chdirRepo(t)
	writeFile(t, "CODEOWNERS", "* @org/a @org/b\nsrc/ @dev\n")
	rules, found := codeOwnerRules()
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
	chdirRepo(t)
	writeFile(t, "a.txt", "one\n")
	commitAll(t, "add a")
	oldFull := gitIn(t, root, "rev-parse", "HEAD")

	oldCommits, oldRefs, oldReviewed := commits, refsList, reviewed
	oldDefaultRev, oldDefaultRev2, oldCap, oldExtra := defaultRev, defaultRev2, commitCap, extraRefs
	commits, refsList, extraRefs = nil, nil, nil
	commitCap = 500
	loadCommits(500)
	loadReview()
	defaultRev, defaultRev2 = "HEAD", "worktree"
	t.Cleanup(func() {
		commits, refsList, reviewed = oldCommits, oldRefs, oldReviewed
		defaultRev, defaultRev2, commitCap, extraRefs = oldDefaultRev, oldDefaultRev2, oldCap, oldExtra
	})

	rec := httptest.NewRecorder()
	handler(rec, httptest.NewRequest("GET", "/?rev=HEAD&rev2=worktree", nil))
	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), oldFull[:7]) {
		t.Error("the page should carry the commit loaded at startup")
	}

	// a commit made while the server runs
	writeFile(t, "b.txt", "two\n")
	commitAll(t, "add b")
	newFull := gitIn(t, root, "rev-parse", "HEAD")

	rec = httptest.NewRecorder()
	handler(rec, httptest.NewRequest("GET", "/?rev=HEAD&rev2=worktree", nil))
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
	// and is selectable in both rev selects
	if n := strings.Count(body, `<option value="`+newFull+`"`); n != 2 {
		t.Errorf("the new commit should appear in both selects, got %d options", n)
	}
	if !strings.Contains(body, "add b") {
		t.Error("the new commit's subject should render")
	}

	// the -commits cap still applies on reload
	commitCap = 1
	rec = httptest.NewRecorder()
	handler(rec, httptest.NewRequest("GET", "/?rev=HEAD&rev2=worktree", nil))
	body = rec.Body.String()
	if !strings.Contains(body, `data-commit="`+newFull+`"`) {
		t.Error("the capped reload should still carry the newest commit")
	}
	if strings.Contains(body, `data-commit="`+oldFull+`"`) {
		t.Error("the capped reload should drop commits beyond the cap")
	}
}

func TestHandlerOwnerFilterMarkup(t *testing.T) {
	chdirRepo(t)
	writeFile(t, "CODEOWNERS", "src/ @org/dev\ndocs/ @org/docs\n")
	writeFile(t, "src/a.go", "package a\n")
	writeFile(t, "src/sub/b.go", "package b\n")
	writeFile(t, "docs/guide.md", "guide\n")
	writeFile(t, "root.txt", "root\n")
	commitAll(t, "add all")
	writeFile(t, "src/a.go", "package a\n\nfunc F() {}\n")
	writeFile(t, "src/sub/b.go", "package b\n\nfunc G() {}\n")
	writeFile(t, "docs/guide.md", "guide\nmore\n")
	writeFile(t, "extra.txt", "extra\n")

	oldCommits, oldRefs, oldReviewed := commits, refsList, reviewed
	oldDefaultRev, oldDefaultRev2, oldCap, oldExtra := defaultRev, defaultRev2, commitCap, extraRefs
	commitCap = 500
	extraRefs = nil
	defaultRev, defaultRev2 = "HEAD", "worktree"
	reviewed = map[string]map[string]bool{}
	t.Cleanup(func() {
		commits, refsList, reviewed = oldCommits, oldRefs, oldReviewed
		defaultRev, defaultRev2, commitCap, extraRefs = oldDefaultRev, oldDefaultRev2, oldCap, oldExtra
	})

	rec := httptest.NewRecorder()
	handler(rec, httptest.NewRequest("GET", "/?rev=HEAD&rev2=worktree&width=150", nil))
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
	// directory labels carry their path prefix, so the filter can hide the
	// ones left without visible files
	for _, want := range []string{
		`data-prefix="src/"`,
		`data-prefix="src/sub/"`,
		`data-prefix="docs/"`,
	} {
		if n := strings.Count(body, want); n != 2 {
			t.Errorf("%s should appear once per container, got %d", want, n)
		}
	}
}
