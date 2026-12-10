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
// commit on both sides.
func TestCoveredCommits(t *testing.T) {
	repo := chdirRepo(t)
	var hashes []string
	for _, name := range []string{"one", "two", "three"} {
		writeFile(t, repo, "a.txt", name+"\n")
		commitAll(t, repo, name)
		hashes = append(hashes, gitIn(t, repo.Dir, "rev-parse", "HEAD"))
	}

	// the normal direction: HEAD~2..HEAD holds the two newest commits,
	// newest first as git lists them
	got := repo.CoveredCommits("HEAD~2", "HEAD")
	if len(got) != 2 || got[0] != hashes[2] || got[1] != hashes[1] {
		t.Errorf("CoveredCommits(HEAD~2, HEAD) = %v, want the two newest", got)
	}
	// a reversed pair falls back to the other range and names the rev side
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
