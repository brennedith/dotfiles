package review

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"gdifft/internal/git"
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

// setupRepo chdirs into a fresh git repo and returns its git dir.
func setupRepo(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	t.Chdir(tmp)
	gitIn(t, tmp, "init", "-q")
	gitIn(t, tmp, "config", "user.email", "test@example.com")
	gitIn(t, tmp, "config", "user.name", "Test")
	gitIn(t, tmp, "config", "commit.gpgsign", "false")
	gitDir, err := git.GitDir()
	if err != nil {
		t.Fatal(err)
	}
	return gitDir
}

func TestTogglePersists(t *testing.T) {
	gitDir := setupRepo(t)
	store := Open(gitDir)
	store.Toggle("worktree", "a.txt")

	reopened := Open(gitDir)
	if !reopened.Reviewed("worktree")["a.txt"] {
		t.Error("expected a.txt in the worktree bucket after toggle")
	}
	reopened.Toggle("worktree", "a.txt")
	again := Open(gitDir)
	if again.Reviewed("worktree")["a.txt"] {
		t.Error("expected a.txt removed after second toggle")
	}
}

func TestToggleUsesContentKey(t *testing.T) {
	gitDir := setupRepo(t)
	if err := os.WriteFile("a.txt", []byte("one\n"), 0644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, ".", "add", "-A")
	gitIn(t, ".", "commit", "-q", "-m", "base")
	repo, err := git.Open()
	if err != nil {
		t.Fatal(err)
	}
	hash := gitIn(t, ".", "rev-parse", "HEAD")
	key := repo.CommitContentKey(hash, repo.CommitParent(hash))
	if key == "" {
		t.Fatal("empty content key")
	}

	store := Open(gitDir)
	store.Toggle(repo.ContentKey(hash), "a.txt")
	if !store.Reviewed(key)["a.txt"] {
		t.Errorf("toggle should key state by content key %s, got %v", key, store.Snapshot())
	}
	if len(store.Reviewed(hash)) != 0 {
		t.Errorf("toggle should not key state by commit hash: %v", store.Snapshot())
	}
}
