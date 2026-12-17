package git

import (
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

// chdirRepo chdirs into a fresh temp repo and opens it. Git runs in the
// process cwd, so tests must chdir, not just build a Repo value.
func chdirRepo(t *testing.T) *Repo {
	t.Helper()
	tmp := t.TempDir()
	t.Chdir(tmp)
	gitIn(t, tmp, "init", "-q")
	gitIn(t, tmp, "config", "user.email", "test@example.com")
	gitIn(t, tmp, "config", "user.name", "Test")
	gitIn(t, tmp, "config", "commit.gpgsign", "false")
	repo, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	return repo
}

func writeFile(t *testing.T, repo *Repo, path, content string) {
	t.Helper()
	full := filepath.Join(repo.Dir, path)
	if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func commitAll(t *testing.T, repo *Repo, msg string) {
	t.Helper()
	gitIn(t, repo.Dir, "add", "-A")
	gitIn(t, repo.Dir, "commit", "-q", "-m", msg)
}

func TestResolveRef(t *testing.T) {
	repo := chdirRepo(t)
	writeFile(t, repo, "a.txt", "one\n")
	commitAll(t, repo, "add a")
	full := gitIn(t, repo.Dir, "rev-parse", "HEAD")

	cases := map[string]string{
		full[:7]:      full,
		"worktree":    "worktree",
		"index":       "index",
		"HEAD":        "HEAD",
		"no-such-ref": "no-such-ref",
	}
	for in, want := range cases {
		if got := repo.ResolveRef(in); got != want {
			t.Errorf("resolveRef(%q) = %q, want %q", in, got, want)
		}
	}

	// a branch name passes through as its name, so the page shows it as typed
	gitIn(t, repo.Dir, "branch", "topic")
	if got := repo.ResolveRef("topic"); got != "topic" {
		t.Errorf("resolveRef(topic) = %q, want topic", got)
	}
	// a tag still expands to its commit
	gitIn(t, repo.Dir, "tag", "v1")
	if got := repo.ResolveRef("v1"); got != full {
		t.Errorf("resolveRef(v1) = %q, want %q", got, full)
	}
}

func TestValidatePositional(t *testing.T) {
	repo := chdirRepo(t)
	writeFile(t, repo, "a.txt", "one\n")
	commitAll(t, repo, "add a")

	subdir := filepath.Join(repo.Dir, "subdir")
	if err := os.MkdirAll(subdir, 0755); err != nil {
		t.Fatal(err)
	}

	for _, in := range []string{"subdir", filepath.Join(repo.Dir, "subdir"), "a.txt", filepath.Join(repo.Dir, "a.txt")} {
		if err := ValidatePositional(in); err == nil {
			t.Errorf("validatePositional(%q) = nil, want error", in)
		}
	}

	for _, in := range []string{"HEAD", "no-such-ref"} {
		if err := ValidatePositional(in); err != nil {
			t.Errorf("validatePositional(%q) = %v, want nil", in, err)
		}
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
	if err := os.WriteFile(filepath.Join(dir, "b.txt"), []byte("base change\n"), 0644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-q", "-m", "new base")
	gitIn(t, dir, "checkout", "-q", branch)
	gitIn(t, dir, "rebase", "newbase")
	return gitIn(t, dir, "rev-parse", "HEAD"), gitIn(t, dir, "rev-parse", "HEAD~1")
}

func TestContentKeySurvivesRebase(t *testing.T) {
	repo := chdirRepo(t)
	writeFile(t, repo, "a.txt", "one\n")
	commitAll(t, repo, "base")
	writeFile(t, repo, "a.txt", "one\ntwo\n")
	commitAll(t, repo, "reviewed")
	hashBefore := gitIn(t, repo.Dir, "rev-parse", "HEAD")
	parentBefore := gitIn(t, repo.Dir, "rev-parse", "HEAD~1")
	keyBefore := repo.CommitContentKey(hashBefore, parentBefore)
	if keyBefore == "" {
		t.Fatal("empty content key for the reviewed commit")
	}

	hashAfter, parentAfter := rebaseReview(t, repo.Dir)
	if hashBefore == hashAfter {
		t.Error("rebase should have rewritten the commit hash")
	}
	keyAfter := repo.CommitContentKey(hashAfter, parentAfter)
	if keyBefore != keyAfter {
		t.Errorf("content key changed across rebase: %s -> %s", keyBefore, keyAfter)
	}
}

func TestChangedFilesUnstaged(t *testing.T) {
	repo := chdirRepo(t)
	writeFile(t, repo, "a.txt", "one\ntwo\n")
	commitAll(t, repo, "add a")
	writeFile(t, repo, "a.txt", "one\ntwo\nthree\n")
	writeFile(t, repo, "new_test.go", "package x\n\nfunc TestIt(t *testing.T) {}\n")

	files, errMsg := repo.ChangedFiles("HEAD", "worktree")
	if errMsg != "" {
		t.Fatal(errMsg)
	}
	byPath := map[string]File{}
	for _, f := range files {
		byPath[f.Path] = f
	}
	a, ok := byPath["a.txt"]
	if !ok {
		t.Fatal("a.txt missing from the diff")
	}
	if a.Status != "M" {
		t.Errorf("a.txt status = %q, want M", a.Status)
	}
	if a.Added == nil || *a.Added != 1 {
		t.Errorf("a.txt added = %v, want 1", a.Added)
	}
	n, ok := byPath["new_test.go"]
	if !ok {
		t.Fatal("untracked file new_test.go missing from the diff")
	}
	if n.Status != "A" {
		t.Errorf("new_test.go status = %q, want A", n.Status)
	}
	if n.Added == nil || *n.Added != 3 {
		t.Errorf("new_test.go added = %v, want 3", n.Added)
	}
	if n.Deleted == nil || *n.Deleted != 0 {
		t.Errorf("new_test.go deleted = %v, want 0", n.Deleted)
	}
}

func TestChangedFilesStaged(t *testing.T) {
	repo := chdirRepo(t)
	writeFile(t, repo, "a.txt", "one\n")
	commitAll(t, repo, "add a")
	writeFile(t, repo, "a.txt", "one\ntwo\n")
	gitIn(t, repo.Dir, "add", "a.txt")

	files, errMsg := repo.ChangedFiles("HEAD", "index")
	if errMsg != "" {
		t.Fatal(errMsg)
	}
	if len(files) != 1 || files[0].Path != "a.txt" {
		t.Fatalf("got %+v, want a.txt only", files)
	}
	if files[0].Status != "M" {
		t.Errorf("a.txt status = %q, want M", files[0].Status)
	}

	// untracked files are not part of the staged diff
	writeFile(t, repo, "untracked.txt", "hello\n")
	files, errMsg = repo.ChangedFiles("HEAD", "index")
	if errMsg != "" {
		t.Fatal(errMsg)
	}
	for _, f := range files {
		if f.Path == "untracked.txt" {
			t.Error("untracked file should not appear in the staged diff")
		}
	}
}

func TestChangedFilesBinaryUntracked(t *testing.T) {
	repo := chdirRepo(t)
	writeFile(t, repo, "a.txt", "one\n")
	commitAll(t, repo, "add a")
	full := filepath.Join(repo.Dir, "blob.bin")
	if err := os.WriteFile(full, []byte{0x00, 0x01, 0x02}, 0644); err != nil {
		t.Fatal(err)
	}

	files, errMsg := repo.ChangedFiles("HEAD", "worktree")
	if errMsg != "" {
		t.Fatal(errMsg)
	}
	for _, f := range files {
		if f.Path == "blob.bin" {
			if f.Status != "A" {
				t.Errorf("blob.bin status = %q, want A", f.Status)
			}
			if f.Added != nil {
				t.Errorf("binary file should have no line count, got added=%d", *f.Added)
			}
			return
		}
	}
	t.Error("blob.bin missing from the diff")
}

func TestChangedFilesSameSide(t *testing.T) {
	repo := chdirRepo(t)
	writeFile(t, repo, "a.txt", "one\n")
	commitAll(t, repo, "add a")
	writeFile(t, repo, "a.txt", "one\ntwo\n")

	files, errMsg := repo.ChangedFiles("worktree", "worktree")
	if errMsg != "" {
		t.Fatal(errMsg)
	}
	if len(files) != 0 {
		t.Errorf("worktree vs worktree should be empty, got %v", files)
	}
}

// TestCoveredCommits checks the covered set of a diff pair: rev..rev2 when
// it holds commits, otherwise rev2..rev so a reversed pair still names its
// commit, and nothing when a side is a pseudo-ref, unresolvable or the same
// commit on both sides. A pair that runs forward reviews inclusively, so the
// from commit joins the set, oldest last — unless the from side is the to
// side's direct first parent, which covers the to commit alone.
func TestCoveredCommits(t *testing.T) {
	repo := chdirRepo(t)
	var hashes []string
	for _, name := range []string{"one", "two", "three"} {
		writeFile(t, repo, "a.txt", name+"\n")
		commitAll(t, repo, name)
		hashes = append(hashes, gitIn(t, repo.Dir, "rev-parse", "HEAD"))
	}

	// the normal direction: HEAD~2..HEAD reviews inclusively, so it holds all
	// three commits, newest first with the from commit (HEAD~2) oldest last
	got := repo.CoveredCommits("HEAD~2", "HEAD")
	if len(got) != 3 || got[0] != hashes[2] || got[1] != hashes[1] || got[2] != hashes[0] {
		t.Errorf("CoveredCommits(HEAD~2, HEAD) = %v, want all three newest first", got)
	}
	// the from side is the to side's direct parent, so the pair covers the to
	// commit alone and the from side stays out
	got = repo.CoveredCommits("HEAD~1", "HEAD")
	if len(got) != 1 || got[0] != hashes[2] {
		t.Errorf("CoveredCommits(HEAD~1, HEAD) = %v, want the newest alone", got)
	}
	// a reversed pair falls back to the other range and names the rev side,
	// without widening: the to side is the older one
	got = repo.CoveredCommits("HEAD", "HEAD~1")
	if len(got) != 1 || got[0] != hashes[2] {
		t.Errorf("CoveredCommits(HEAD, HEAD~1) = %v, want HEAD", got)
	}
	// the same commit on both sides covers nothing
	if got := repo.CoveredCommits("HEAD", "HEAD"); got != nil {
		t.Errorf("CoveredCommits(HEAD, HEAD) = %v, want nil", got)
	}
	// a pseudo-ref side covers nothing
	for _, pair := range [][2]string{{"HEAD", "worktree"}, {"index", "HEAD"}} {
		if got := repo.CoveredCommits(pair[0], pair[1]); got != nil {
			t.Errorf("CoveredCommits(%s, %s) = %v, want nil", pair[0], pair[1], got)
		}
	}
	// an unresolvable side covers nothing
	if got := repo.CoveredCommits("no-such-ref", "HEAD"); got != nil {
		t.Errorf("CoveredCommits(no-such-ref, HEAD) = %v, want nil", got)
	}
}

// TestDiffBase checks the base a pair diffs from: a pair that runs forward
// bases at the from commit's parent, so the review is inclusive, a pair whose
// from side is the to side's direct parent bases at the from side itself, so
// the review carries the to commit alone, and any other pair — reversed, same
// commit, a pseudo-ref, unresolvable — bases at rev itself. The first commit's
// parent is the empty tree.
func TestDiffBase(t *testing.T) {
	repo := chdirRepo(t)
	var hashes []string
	for _, name := range []string{"one", "two", "three"} {
		writeFile(t, repo, "a.txt", name+"\n")
		commitAll(t, repo, name)
		hashes = append(hashes, gitIn(t, repo.Dir, "rev-parse", "HEAD"))
	}
	empty := gitIn(t, repo.Dir, "hash-object", "-t", "tree", "/dev/null")

	// the from side is the to side's direct parent, so the base stays at the
	// from side and the review carries the to commit alone
	if got := repo.DiffBase(hashes[1], "HEAD"); got != hashes[1] {
		t.Errorf("DiffBase(second, HEAD) = %s, want the from side %s", got, hashes[1])
	}
	// a forward pair with a commit between the sides bases at the from
	// commit's parent, and the first commit's parent is the empty tree
	if got := repo.DiffBase("HEAD~2", "HEAD"); got != empty {
		t.Errorf("DiffBase(HEAD~2, HEAD) = %s, want the empty tree %s", got, empty)
	}
	if got := repo.DiffBase(hashes[0], "HEAD"); got != empty {
		t.Errorf("DiffBase(first, HEAD) = %s, want the empty tree %s", got, empty)
	}
	// the sides that do not run forward leave the base alone
	for _, pair := range [][2]string{
		{"HEAD", "HEAD~1"},      // reversed
		{"HEAD", "HEAD"},        // the same commit
		{"worktree", "HEAD"},    // a pseudo-ref
		{"no-such-ref", "HEAD"}, // unresolvable
		{"HEAD", "no-such-ref"},
	} {
		if got := repo.DiffBase(pair[0], pair[1]); got != pair[0] {
			t.Errorf("DiffBase(%s, %s) = %s, want %s", pair[0], pair[1], got, pair[0])
		}
	}
}

// TestLoadCommitsLineStats checks each loaded commit carries the summed +/−
// lines of its own diff, with binary files contributing nothing.
func TestLoadCommitsLineStats(t *testing.T) {
	repo := chdirRepo(t)
	writeFile(t, repo, "a.txt", "one\n")
	commitAll(t, repo, "add a")
	writeFile(t, repo, "a.txt", "one\ntwo\nthree\n")
	if err := os.WriteFile(filepath.Join(repo.Dir, "blob.bin"), []byte{0x00, 0x01, 0x02}, 0644); err != nil {
		t.Fatal(err)
	}
	commitAll(t, repo, "extend a, add blob")
	writeFile(t, repo, "a.txt", "one\n")
	commitAll(t, repo, "trim a")

	if err := repo.LoadCommits(500); err != nil {
		t.Fatal(err)
	}
	commits := repo.Commits()
	if len(commits) != 3 {
		t.Fatalf("got %d commits, want 3", len(commits))
	}
	trim, extend, add := commits[0], commits[1], commits[2]
	if trim.Subject != "trim a" || trim.Add != 0 || trim.Del != 2 {
		t.Errorf("trim a = %+v, want +0 −2", trim)
	}
	if extend.Subject != "extend a, add blob" || extend.Add != 2 || extend.Del != 0 {
		t.Errorf("extend a, add blob = %+v, want +2 −0", extend)
	}
	if add.Subject != "add a" || add.Add != 1 || add.Del != 0 {
		t.Errorf("add a = %+v, want +1 −0", add)
	}
	// the file list still carries every changed path, binary included
	if len(extend.Files) != 2 {
		t.Errorf("extend commit files = %v, want two entries", extend.Files)
	}
}

// TestBranches lists the local branch names and nothing else: no remote
// refs, no tags, no HEAD.
func TestBranches(t *testing.T) {
	repo := chdirRepo(t)
	writeFile(t, repo, "a.txt", "one\n")
	commitAll(t, repo, "base")
	gitIn(t, repo.Dir, "branch", "topic")
	cur := gitIn(t, repo.Dir, "branch", "--show-current")
	gitIn(t, repo.Dir, "tag", "v1")

	got := repo.Branches()
	if len(got) != 2 {
		t.Fatalf("got %v, want the two branches", got)
	}
	found := map[string]bool{}
	for _, b := range got {
		found[b] = true
	}
	if !found[cur] || !found["topic"] {
		t.Errorf("got %v, want %s and topic", got, cur)
	}
}

// TestDeltaCommits checks the commits a pair covers that the loaded log does
// not hold: newest first with their own line sums and files, nil when every
// covered commit is loaded or the pair covers nothing.
func TestDeltaCommits(t *testing.T) {
	repo := chdirRepo(t)
	writeFile(t, repo, "a.txt", "one\n")
	commitAll(t, repo, "base")
	if err := repo.LoadCommits(500); err != nil {
		t.Fatal(err)
	}
	mainBranch := gitIn(t, repo.Dir, "branch", "--show-current")
	gitIn(t, repo.Dir, "checkout", "-q", "-b", "feature")
	writeFile(t, repo, "b.txt", "two\n")
	commitAll(t, repo, "feat one")
	feat1 := gitIn(t, repo.Dir, "rev-parse", "HEAD")
	writeFile(t, repo, "c.txt", "three\n")
	commitAll(t, repo, "feat two")
	feat2 := gitIn(t, repo.Dir, "rev-parse", "HEAD")

	got := repo.DeltaCommits(mainBranch, "feature")
	if len(got) != 2 {
		t.Fatalf("got %d delta commits, want 2", len(got))
	}
	if got[0].Hash != feat2 || got[1].Hash != feat1 {
		t.Errorf("delta order = %s, %s; want newest first", got[0].Hash[:7], got[1].Hash[:7])
	}
	newest := got[0]
	if newest.Subject != "feat two" || newest.Parent != feat1 || newest.Add != 1 || newest.Del != 0 {
		t.Errorf("newest delta = %+v", newest)
	}
	if len(newest.Files) != 1 || newest.Files[0] != "c.txt" {
		t.Errorf("newest delta files = %v, want [c.txt]", newest.Files)
	}
	if got[1].Subject != "feat one" || got[1].Add != 1 || len(got[1].Files) != 1 || got[1].Files[0] != "b.txt" {
		t.Errorf("older delta = %+v", got[1])
	}

	// once the log holds both commits, the pair's delta is empty
	if err := repo.LoadCommits(500); err != nil {
		t.Fatal(err)
	}
	if got := repo.DeltaCommits(mainBranch, "feature"); got != nil {
		t.Errorf("delta over loaded commits = %v, want nil", got)
	}
	// a pseudo-ref side or the same commit on both sides covers nothing
	for _, pair := range [][2]string{{"HEAD", "worktree"}, {"feature", "feature"}} {
		if got := repo.DeltaCommits(pair[0], pair[1]); got != nil {
			t.Errorf("DeltaCommits(%s, %s) = %v, want nil", pair[0], pair[1], got)
		}
	}
}

// mergeScenario builds a repo whose current branch has merged main in twice.
// main carries m1..m4; the branch carries b1, then a merge of main at m3,
// b2, a merge of main at m4, and b3. It returns the branch tip, the two
// merge commits and one of main's commits (m3), which the branch's own
// history does not hold.
func mergeScenario(t *testing.T) (repo *Repo, tip, merge1, merge2, mainOnly string) {
	t.Helper()
	repo = chdirRepo(t)
	writeFile(t, repo, "m1.txt", "one\n")
	commitAll(t, repo, "m1")
	main := gitIn(t, repo.Dir, "branch", "--show-current")
	gitIn(t, repo.Dir, "checkout", "-q", "-b", "branch")
	writeFile(t, repo, "b1.txt", "one\n")
	commitAll(t, repo, "b1")
	gitIn(t, repo.Dir, "checkout", "-q", main)
	writeFile(t, repo, "m2.txt", "two\n")
	commitAll(t, repo, "m2")
	writeFile(t, repo, "m3.txt", "three\n")
	commitAll(t, repo, "m3")
	mainOnly = gitIn(t, repo.Dir, "rev-parse", "HEAD")
	gitIn(t, repo.Dir, "checkout", "-q", "branch")
	gitIn(t, repo.Dir, "merge", "-q", "--no-ff", main, "-m", "merge main one")
	merge1 = gitIn(t, repo.Dir, "rev-parse", "HEAD")
	writeFile(t, repo, "b2.txt", "two\n")
	commitAll(t, repo, "b2")
	gitIn(t, repo.Dir, "checkout", "-q", main)
	writeFile(t, repo, "m4.txt", "four\n")
	commitAll(t, repo, "m4")
	gitIn(t, repo.Dir, "checkout", "-q", "branch")
	gitIn(t, repo.Dir, "merge", "-q", "--no-ff", main, "-m", "merge main two")
	merge2 = gitIn(t, repo.Dir, "rev-parse", "HEAD")
	writeFile(t, repo, "b3.txt", "three\n")
	commitAll(t, repo, "b3")
	tip = gitIn(t, repo.Dir, "rev-parse", "HEAD")
	return repo, tip, merge1, merge2, mainOnly
}

// TestLoadCommitsFirstParent checks the loaded log is the branch's
// first-parent chain: the branch's commits and the merge commits down to the
// branch point, newest first, with none of the commits the merges brought in
// between them, and each merge reading +0 −0 with no files, the work it
// brought in left to the branch that wrote it.
func TestLoadCommitsFirstParent(t *testing.T) {
	repo, tip, merge1, merge2, mainOnly := mergeScenario(t)
	if err := repo.LoadCommits(500); err != nil {
		t.Fatal(err)
	}
	commits := repo.Commits()
	// b3, merge two, b2, merge one, b1, m1 — six entries: the branch's own
	// chain down to the branch point, none of the commits the merges brought
	// in (m2, m3, m4)
	if len(commits) != 6 {
		t.Fatalf("got %d commits, want 6: %+v", len(commits), commits)
	}
	byHash := map[string]Commit{}
	for _, c := range commits {
		byHash[c.Hash] = c
		if c.Hash == mainOnly {
			t.Error("main's commit should not appear in the branch's log")
		}
	}
	if commits[0].Hash != tip || commits[1].Hash != merge2 || commits[2].Subject != "b2" || commits[3].Hash != merge1 || commits[4].Subject != "b1" || commits[5].Subject != "m1" {
		t.Errorf("chain = %v, want b3, merge two, b2, merge one, b1, m1", commits)
	}
	// both merges only auto-merged: they made no changes of their own, so
	// they read +0 −0 with no files — the m2–m4 lines they brought in are
	// reviewed on main, the branch that wrote them
	m2 := byHash[merge2]
	if m2.Add != 0 || m2.Del != 0 || len(m2.Files) != 0 {
		t.Errorf("merge two = +%d −%d %v, want +0 −0 with no files", m2.Add, m2.Del, m2.Files)
	}
	m1 := byHash[merge1]
	if m1.Add != 0 || m1.Del != 0 || len(m1.Files) != 0 {
		t.Errorf("merge one = +%d −%d %v, want +0 −0 with no files", m1.Add, m1.Del, m1.Files)
	}
	// a merge's parent stays its first parent, so its diff opens against it
	b2 := gitIn(t, repo.Dir, "rev-parse", merge2+"^")
	if m2.Parent != b2 {
		t.Errorf("merge two parent = %s, want its first parent %s", m2.Parent[:7], b2[:7])
	}
}

// conflictScenario builds a repo whose branch merged main in with a conflict:
// both sides changed a.txt, main added m.txt and the branch b.txt, and the
// merge resolved a.txt by keeping main's line and adding one of its own. It
// returns the merge commit, its first parent (the branch's commit) and its
// second parent (main's commit).
func conflictScenario(t *testing.T) (repo *Repo, merge, parent1, parent2 string) {
	t.Helper()
	repo = chdirRepo(t)
	writeFile(t, repo, "a.txt", "one\n")
	commitAll(t, repo, "base")
	main := gitIn(t, repo.Dir, "branch", "--show-current")
	gitIn(t, repo.Dir, "checkout", "-q", "-b", "branch")
	writeFile(t, repo, "a.txt", "branch change\n")
	writeFile(t, repo, "b.txt", "branch\n")
	commitAll(t, repo, "branch one")
	gitIn(t, repo.Dir, "checkout", "-q", main)
	writeFile(t, repo, "a.txt", "main change\n")
	writeFile(t, repo, "m.txt", "main\n")
	commitAll(t, repo, "main one")
	gitIn(t, repo.Dir, "checkout", "-q", "branch")
	// a.txt conflicts; the resolution keeps main's line and adds one of the
	// merge's own
	cmd := exec.Command("git", "merge", "--no-ff", main, "-m", "merge main")
	cmd.Dir = repo.Dir
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("the merge should conflict on a.txt: %s", out)
	}
	writeFile(t, repo, "a.txt", "main change\nresolved line\n")
	commitAll(t, repo, "merge resolved")
	merge = gitIn(t, repo.Dir, "rev-parse", "HEAD")
	parent1 = gitIn(t, repo.Dir, "rev-parse", "HEAD^")
	parent2 = gitIn(t, repo.Dir, "rev-parse", "HEAD^2")
	return repo, merge, parent1, parent2
}

// TestMergePairDiff checks the rule keys off the diff pair: the pair of a
// merge and its first parent, in either order, carries the changes the merge
// made itself — its resolved files against the first parent — and not the
// work it brought in, while any other pair still shows what differs between
// its two sides. The merge's loaded entry carries the same totals.
func TestMergePairDiff(t *testing.T) {
	repo, merge, parent1, parent2 := conflictScenario(t)
	if err := repo.LoadCommits(500); err != nil {
		t.Fatal(err)
	}
	// the branch's chain: the merge, branch one, base — none of main's
	// commits, which the merge brought in
	commits := repo.Commits()
	if len(commits) != 3 || commits[0].Hash != merge || commits[0].Subject != "merge resolved" {
		t.Fatalf("chain = %+v, want the merge leading", commits)
	}
	// the merge's entry carries its own change: a.txt resolved against the
	// first parent, +2 −1; the m.txt it brought in is not its own
	m := commits[0]
	if m.Add != 2 || m.Del != 1 || len(m.Files) != 1 || m.Files[0] != "a.txt" {
		t.Errorf("merge = +%d −%d %v, want +2 −1 [a.txt]", m.Add, m.Del, m.Files)
	}
	// the pair of the merge and its first parent reviews the merge's own
	// change in either order: a.txt against the first parent, and none of
	// the m.txt it brought in
	for _, pair := range [][2]string{{parent1, merge}, {merge, parent1}} {
		files, errMsg := repo.ChangedFiles(pair[0], pair[1])
		if errMsg != "" {
			t.Fatal(errMsg)
		}
		if len(files) != 1 || files[0].Path != "a.txt" || files[0].Status != "M" {
			t.Errorf("ChangedFiles(%s, %s) = %v, want a.txt alone", pair[0][:7], pair[1][:7], files)
		}
	}
	// the counts follow the pair's direction: the merge against its first
	// parent reads +2 −1, the reversed pair the same change the other way
	if files, errMsg := repo.ChangedFiles(parent1, merge); errMsg != "" {
		t.Fatal(errMsg)
	} else if f := files[0]; f.Added == nil || *f.Added != 2 || f.Deleted == nil || *f.Deleted != 1 {
		t.Errorf("a.txt against the first parent = %+v, want +2 −1", f)
	}
	if files, errMsg := repo.ChangedFiles(merge, parent1); errMsg != "" {
		t.Fatal(errMsg)
	} else if f := files[0]; f.Added == nil || *f.Added != 1 || f.Deleted == nil || *f.Deleted != 2 {
		t.Errorf("the reversed pair's a.txt = %+v, want +1 −2", f)
	}
	// any other pair still shows what differs between its two sides: the
	// merge against main's commit carries a.txt's resolution and the b.txt
	// the branch wrote, and not main's m.txt, which both sides hold alike
	files, errMsg := repo.ChangedFiles(parent2, merge)
	if errMsg != "" {
		t.Fatal(errMsg)
	}
	byPath := map[string]File{}
	for _, f := range files {
		byPath[f.Path] = f
	}
	if len(files) != 2 || byPath["a.txt"].Added == nil || *byPath["a.txt"].Added != 1 || byPath["b.txt"].Status != "A" {
		t.Errorf("ChangedFiles(main one, merge) = %v, want a.txt +1 −0 and b.txt added", files)
	}
}

// TestCleanMergePairEmpty checks a merge that only auto-merged reviews
// empty: the pair of it and its first parent carries no files in either
// order, with none of the work it brought in — that is reviewed on the
// branch that wrote it.
func TestCleanMergePairEmpty(t *testing.T) {
	repo, _, merge1, _, _ := mergeScenario(t)
	parent := gitIn(t, repo.Dir, "rev-parse", merge1+"^")
	for _, pair := range [][2]string{{parent, merge1}, {merge1, parent}} {
		files, errMsg := repo.ChangedFiles(pair[0], pair[1])
		if errMsg != "" {
			t.Fatal(errMsg)
		}
		if len(files) != 0 {
			t.Errorf("ChangedFiles(%s, %s) = %v, want no files", pair[0][:7], pair[1][:7], files)
		}
	}
}

// TestCoveredCommitsMerge checks a merge pair covers the merge alone: the
// commits the merge brought in are not part of the range, and the pair with
// its direct parent reviews the merge by itself, so the messages card lists
// the merge and neither the parent nor what the merge brought in.
func TestCoveredCommitsMerge(t *testing.T) {
	repo, tip, merge1, _, _ := mergeScenario(t)
	if err := repo.LoadCommits(500); err != nil {
		t.Fatal(err)
	}
	// the pair below merge one is the merge and its direct parent, so it
	// covers the merge alone
	parent := gitIn(t, repo.Dir, "rev-parse", merge1+"^")
	got := repo.CoveredCommits(parent, merge1)
	if len(got) != 1 || got[0] != merge1 {
		t.Errorf("CoveredCommits(merge1^, merge1) = %v, want the merge alone", got)
	}
	msgs := repo.CommitMessages(parent, merge1)
	if len(msgs) != 1 || !strings.Contains(msgs[0], "merge main one") {
		t.Errorf("CommitMessages = %v, want the merge's message alone", msgs)
	}
	// the branch's own range reviews inclusively: b3, merge two, b2, merge one
	// and the from side b1, newest first
	got = repo.CoveredCommits(gitIn(t, repo.Dir, "rev-parse", tip+"~4"), tip)
	if len(got) != 5 {
		t.Errorf("CoveredCommits over the branch = %v, want 5 commits", got)
	}
}

// TestDeltaCommitsMerge checks the delta a branch comparison leads with
// carries a merge commit with the totals of the changes it made itself: both
// merges only auto-merged, so they read +0 −0 with no files.
func TestDeltaCommitsMerge(t *testing.T) {
	repo, _, merge1, merge2, _ := mergeScenario(t)
	// the loaded log is main's, so both merges are delta
	gitIn(t, repo.Dir, "checkout", "-q", "main")
	if err := repo.LoadCommits(500); err != nil {
		t.Fatal(err)
	}
	delta := repo.DeltaCommits("main", "branch")
	// the branch's own chain: b3, merge two, b2, merge one, b1
	if len(delta) != 5 {
		t.Fatalf("got %d delta commits, want 5", len(delta))
	}
	if delta[1].Hash != merge2 || delta[3].Hash != merge1 {
		t.Errorf("delta order = %v; want merge two second and merge one fourth", delta)
	}
	if delta[1].Add != 0 || delta[1].Del != 0 || len(delta[1].Files) != 0 {
		t.Errorf("delta merge two = +%d −%d %v, want +0 −0 with no files", delta[1].Add, delta[1].Del, delta[1].Files)
	}
	if delta[3].Add != 0 || delta[3].Del != 0 || len(delta[3].Files) != 0 {
		t.Errorf("delta merge one = +%d −%d %v, want +0 −0 with no files", delta[3].Add, delta[3].Del, delta[3].Files)
	}
}
