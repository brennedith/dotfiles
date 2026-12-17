// Package git wraps the git plumbing gdifft runs: the commit log, diffs,
// blob reads and content keys. Git runs in the process working directory;
// main chdirs into the served directory before opening the repository.
package git

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// Error carries git's stderr for a failed command.
type Error struct{ stderr string }

func (e *Error) Error() string { return e.stderr }

// Repo is an opened repository. Dir is the toplevel, used for worktree
// reads.
type Repo struct {
	Dir string

	emptyTree string // diff base for the first commit, which has no parent

	mu      sync.Mutex // guards commits and each Commit's key
	commits []Commit   // newest first along the first-parent chain
}

// Commit is one entry of the loaded log. Add and Del sum the commit's own
// changes — for a merge, the changes it made itself, not the work it brought
// in — so a clean merge reads +0 −0; binary files contribute nothing.
type Commit struct {
	Hash    string
	Parent  string
	Label   string
	Subject string
	Files   []string
	Add     int
	Del     int

	key     string // git patch-id of the diff, stable across rebases
	keyDone bool
}

// File is one changed path with its status letter (A/M/D) and line counts;
// nil counts mean binary.
type File struct {
	Path           string
	Status         string
	Added, Deleted *int
}

// BlobKey names one side's bytes for one path.
type BlobKey struct{ Spec, Path string }

func runGit(args ...string) ([]byte, error) {
	cmd := exec.Command("git", args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, &Error{stderr: stderr.String()}
	}
	return stdout.Bytes(), nil
}

// Open resolves the working directory to the repository toplevel.
func Open() (*Repo, error) {
	out, err := runGit("rev-parse", "--show-toplevel")
	if err != nil {
		return nil, err
	}
	empty, err := runGit("hash-object", "-t", "tree", "/dev/null")
	if err != nil {
		return nil, err
	}
	return &Repo{
		Dir:       strings.TrimSpace(string(out)),
		emptyTree: strings.TrimSpace(string(empty)),
	}, nil
}

// GitDir returns the repository's absolute git directory.
func GitDir() (string, error) {
	out, err := runGit("rev-parse", "--absolute-git-dir")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// Commits returns the loaded commits, newest first.
func (r *Repo) Commits() []Commit { return r.commits }

// CommitParent returns the commit's first parent; the empty tree for the
// first commit.
func (r *Repo) CommitParent(hash string) string {
	out, err := runGit("rev-parse", hash+"^")
	if err != nil {
		return r.emptyTree
	}
	return strings.TrimSpace(string(out))
}

// CommitContentKey is git patch-id for the commit's diff. It ignores line
// numbers and whitespace, so it is stable across rebases that don't change
// the diff; review state keyed by it survives history rewrites.
func (r *Repo) CommitContentKey(hash, parent string) string {
	out, err := runGit("diff", parent, hash)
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

// CommitHashFor resolves rev to a full commit hash; false if it is not one.
func (r *Repo) CommitHashFor(rev string) (string, bool) {
	out, err := runGit("rev-parse", "--verify", rev+"^{commit}")
	if err != nil {
		return "", false
	}
	return strings.TrimSpace(string(out)), true
}

// ensureCommitKey computes and caches the content key for commits[i].
func (r *Repo) ensureCommitKey(i int) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.commits[i].keyDone {
		return r.commits[i].key
	}
	r.commits[i].key = r.CommitContentKey(r.commits[i].Hash, r.commits[i].Parent)
	r.commits[i].keyDone = true
	return r.commits[i].key
}

// ensureAllKeys computes the content key for every loaded commit that has
// none yet, in parallel.
func (r *Repo) ensureAllKeys() {
	r.mu.Lock()
	missing := make([]int, 0, len(r.commits))
	for i := range r.commits {
		if !r.commits[i].keyDone {
			missing = append(missing, i)
		}
	}
	r.mu.Unlock()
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
			key := r.CommitContentKey(r.commits[i].Hash, r.commits[i].Parent)
			r.mu.Lock()
			if !r.commits[i].keyDone {
				r.commits[i].key = key
				r.commits[i].keyDone = true
			}
			r.mu.Unlock()
		}(i)
	}
	wg.Wait()
}

// ContentKeyOf returns the content key for a full commit hash, using the
// loaded commit cache when the hash is among the loaded commits.
func (r *Repo) ContentKeyOf(hash string) string {
	for i := range r.commits {
		if r.commits[i].Hash == hash {
			return r.ensureCommitKey(i)
		}
	}
	return r.CommitContentKey(hash, r.CommitParent(hash))
}

// ContentKey resolves a diff side (worktree, index, HEAD, hash, branch) to
// the stable key used for review state. Pseudo-refs keep their raw key; a
// ref that resolves to a commit keys by the commit's content, so review
// state survives rebases; anything else keys by its raw string.
func (r *Repo) ContentKey(rev string) string {
	hash, ok := r.CommitHashFor(rev)
	if !ok {
		return rev
	}
	return r.ContentKeyOf(hash)
}

// parseLog parses git log output in the commit\x1f header format with
// numstat rows into commits, newest first. A merge's rows carry its diff
// against the first parent, the work it brought in included, so the parse
// replaces them with the changes the merge made itself.
func (r *Repo) parseLog(out []byte) []Commit {
	var commits []Commit
	var parentSets [][]string
	var cur *Commit
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, "commit\x1f") {
			parts := strings.Split(line, "\x1f")
			// a merge shows only its first parent; that keeps "one by one" linear
			parents := strings.Fields(parts[2])
			parent := r.emptyTree
			if len(parents) > 0 {
				parent = parents[0]
			}
			commits = append(commits, Commit{
				Hash: parts[1], Parent: parent,
				Subject: parts[3],
				Label:   parts[1][:7] + " " + parts[3],
			})
			parentSets = append(parentSets, parents)
			cur = &commits[len(commits)-1]
		} else if line != "" && cur != nil {
			// numstat rows: added, deleted, path; "-" for a binary file
			parts := strings.SplitN(line, "\t", 3)
			if len(parts) < 3 {
				continue
			}
			if parts[0] != "-" {
				n, _ := strconv.Atoi(parts[0])
				cur.Add += n
			}
			if parts[1] != "-" {
				n, _ := strconv.Atoi(parts[1])
				cur.Del += n
			}
			cur.Files = append(cur.Files, parts[2])
		}
	}
	for i := range commits {
		if len(parentSets[i]) > 1 {
			mergeOwnStats(&commits[i], parentSets[i])
		}
	}
	return commits
}

// parentsOf returns a commit's parent hashes, first parent first; nil when
// the hash does not resolve to a commit or has no parent.
func parentsOf(hash string) []string {
	out, err := runGit("rev-parse", hash+"^@")
	if err != nil {
		return nil
	}
	var parents []string
	for _, line := range strings.Split(string(out), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			parents = append(parents, line)
		}
	}
	return parents
}

// mergeOwnPaths returns the paths a merge changed itself — those whose
// content differs from every parent's, as a combined diff shows — in the
// order the first parent's diff lists them. A merge that only auto-merged
// both sides changed nothing, so it has none.
func mergeOwnPaths(hash string, parents []string) []string {
	out, err := runGit("diff", "--name-only", "--no-renames", "-z", parents[0], hash)
	if err != nil {
		return nil
	}
	var own []string
	for _, path := range strings.Split(string(out), "\x00") {
		if path != "" {
			own = append(own, path)
		}
	}
	for _, parent := range parents[1:] {
		out, err := runGit("diff", "--name-only", "--no-renames", "-z", parent, hash)
		if err != nil {
			return nil
		}
		touched := map[string]bool{}
		for _, path := range strings.Split(string(out), "\x00") {
			if path != "" {
				touched[path] = true
			}
		}
		kept := own[:0]
		for _, path := range own {
			if touched[path] {
				kept = append(kept, path)
			}
		}
		own = kept
		if len(own) == 0 {
			return nil
		}
	}
	return own
}

// mergeOwnStats replaces a merge entry's log totals with the changes the
// merge made itself: its own-changed paths with their line counts against
// the first parent. The work it brought in belongs to the branch that wrote
// it, so a clean merge reads +0 −0 with no files.
func mergeOwnStats(commit *Commit, parents []string) {
	commit.Files, commit.Add, commit.Del = nil, 0, 0
	paths := mergeOwnPaths(commit.Hash, parents)
	if len(paths) == 0 {
		return
	}
	own := map[string]bool{}
	for _, p := range paths {
		own[p] = true
	}
	out, err := runGit("diff", "--numstat", "--no-renames", parents[0], commit.Hash)
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(out), "\n") {
		parts := strings.SplitN(line, "\t", 3)
		if len(parts) < 3 || !own[parts[2]] {
			continue
		}
		if parts[0] != "-" {
			n, _ := strconv.Atoi(parts[0])
			commit.Add += n
		}
		if parts[1] != "-" {
			n, _ := strconv.Atoi(parts[1])
			commit.Del += n
		}
		commit.Files = append(commit.Files, parts[2])
	}
}

// LoadCommits reads up to maxCommits commits (-1 = all) of the first-parent
// chain with their parents, files and line-count sums, newest first,
// replacing the loaded list. A merge stands as a single entry carrying the
// sums of the changes it made itself; the work it brought in is left to the
// branch that wrote it. Content keys carry over by hash, so a reload does not
// recompute patch-ids for commits it has already seen.
func (r *Repo) LoadCommits(maxCommits int) error {
	args := []string{"log", "--first-parent", "--pretty=format:commit\x1f%H\x1f%P\x1f%s", "--numstat", "--no-renames"}
	if maxCommits > 0 {
		args = append(args, "-"+strconv.Itoa(maxCommits))
	}
	var commits []Commit
	if maxCommits > 0 {
		out, err := runGit(args...)
		if err != nil {
			return err
		}
		commits = r.parseLog(out)
	}
	r.mu.Lock()
	keys := map[string]string{}
	for i := range r.commits {
		if r.commits[i].keyDone {
			keys[r.commits[i].Hash] = r.commits[i].key
		}
	}
	r.commits = commits
	for i := range r.commits {
		if k, ok := keys[r.commits[i].Hash]; ok {
			r.commits[i].key, r.commits[i].keyDone = k, true
		}
	}
	r.mu.Unlock()
	r.ensureAllKeys()
	return nil
}

// isDirectParent reports whether from is the to commit's direct first parent;
// false when the to side has no parent.
func isDirectParent(from, to string) bool {
	parents := parentsOf(to)
	return len(parents) > 0 && parents[0] == from
}

// DiffBase returns the base a rev/rev2 pair diffs from: the from side's first
// parent when both sides resolve to commits and the from side is the older
// one, so the pair reviews history inclusively and the from commit's own
// changes join the diff. A pair whose from side is the to side's direct first
// parent is the exception: the base stays at the from side, so the review
// carries the to commit alone. Every other pair diffs from rev itself. The
// first commit's parent is the empty tree, which git diff accepts as a base.
func (r *Repo) DiffBase(rev, rev2 string) string {
	h1, ok1 := r.CommitHashFor(rev)
	h2, ok2 := r.CommitHashFor(rev2)
	if !ok1 || !ok2 || h1 == h2 {
		return rev
	}
	if _, err := runGit("merge-base", "--is-ancestor", h1, h2); err != nil {
		return rev
	}
	if isDirectParent(h1, h2) {
		return rev
	}
	return r.CommitParent(h1)
}

// ResolveRef expands a short hash to its full form; worktree, index and HEAD
// pass through unchanged. A branch name passes through as its name so the
// page shows it as typed; tags and hashes still expand. An unknown ref is
// left as-is — the diff will fail and the error card says why.
func (r *Repo) ResolveRef(s string) string {
	if s == "worktree" || s == "index" || s == "HEAD" {
		return s
	}
	if _, err := runGit("rev-parse", "--verify", "-q", "refs/heads/"+s); err == nil {
		return s
	}
	out, err := runGit("rev-parse", "--verify", s)
	if err != nil {
		return s
	}
	return strings.TrimSpace(string(out))
}

// Branches lists the local branch names, as git sorts them.
func (r *Repo) Branches() []string {
	out, err := runGit("for-each-ref", "--format=%(refname:short)", "refs/heads")
	if err != nil {
		return nil
	}
	var names []string
	for _, line := range strings.Split(string(out), "\n") {
		if line != "" {
			names = append(names, strings.TrimSpace(line))
		}
	}
	return names
}

// ValidatePositional rejects a path that exists on disk passed as a ref: it
// would only surface git's raw error in the error card, so reject it. A
// positional that is a path is a misuse of -dir. Unknown refs are left as-is.
func ValidatePositional(arg string) error {
	if _, err := runGit("rev-parse", "--verify", arg+"^{commit}"); err == nil {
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

// ChangedFiles lists changed files with their status letter (A/M/D) and line
// counts. The second result is git's error text, empty on success. A pair
// naming a merge and its first parent lists only the changes the merge made
// itself — conflict resolutions and edits made during the merge — and not
// the work it brought in; any other pair lists what differs between its two
// sides.
func (r *Repo) ChangedFiles(rev, rev2 string) ([]File, string) {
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
	statusOut, err := runGit(diffArgs("--name-status")...)
	if err != nil {
		return nil, strings.TrimSpace(err.Error())
	}
	statOut, err := runGit(diffArgs("--numstat")...)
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
	var files []File
	for _, line := range strings.Split(string(statOut), "\n") {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 3)
		if len(parts) < 3 {
			continue
		}
		fi := File{Path: parts[2], Status: "M"}
		if s, ok := status[parts[2]]; ok {
			fi.Status = s
		}
		if parts[0] != "-" {
			n, _ := strconv.Atoi(parts[0])
			fi.Added = &n
		}
		if parts[1] != "-" {
			n, _ := strconv.Atoi(parts[1])
			fi.Deleted = &n
		}
		files = append(files, fi)
	}
	// git diff skips untracked files; they are worktree content, so they are
	// added to any view that involves the worktree.
	if rev == "worktree" || rev2 == "worktree" {
		out, err := runGit("ls-files", "-z", "--others", "--exclude-standard")
		if err == nil {
			for _, path := range strings.Split(string(out), "\x00") {
				if path == "" {
					continue
				}
				data, err := os.ReadFile(filepath.Join(r.Dir, path))
				if err != nil {
					continue // deleted between ls-files and the read
				}
				if bytes.IndexByte(data[:min(len(data), 8000)], 0) >= 0 {
					files = append(files, File{Path: path, Status: "A"})
					continue
				}
				n := bytes.Count(data, []byte("\n"))
				zero := 0
				files = append(files, File{Path: path, Status: "A", Added: &n, Deleted: &zero})
			}
		}
	}
	// a merge paired with its first parent reviews the changes the merge made
	// itself, so the list keeps only those; the pair still diffs the merge
	// against the first parent, showing each resolved file as it stands
	// against the first parent
	if own, ok := r.mergePairOwnPaths(rev, rev2); ok {
		ownSet := map[string]bool{}
		for _, p := range own {
			ownSet[p] = true
		}
		var kept []File
		for _, f := range files {
			if ownSet[f.Path] {
				kept = append(kept, f)
			}
		}
		files = kept
	}
	return files, ""
}

// mergePairOwnPaths returns the paths a merge changed itself when the
// rev/rev2 pair names a merge and its first parent, in either order; nil
// and false for any other pair.
func (r *Repo) mergePairOwnPaths(rev, rev2 string) ([]string, bool) {
	for _, side := range [][2]string{{rev, rev2}, {rev2, rev}} {
		merge, ok := r.CommitHashFor(side[0])
		if !ok {
			continue
		}
		parents := parentsOf(merge)
		if len(parents) < 2 {
			continue
		}
		other, ok := r.CommitHashFor(side[1])
		if !ok || other != parents[0] {
			continue
		}
		return mergeOwnPaths(merge, parents), true
	}
	return nil, false
}

// LoadBlobs reads every side's bytes in one git process. Per-file `git show`
// spawns cost ~50ms each in a large repo; cat-file --batch pays repo setup
// once. Worktree reads stay in-process.
func (r *Repo) LoadBlobs(rev, rev2 string, paths []string) map[BlobKey][]byte {
	data := map[BlobKey][]byte{}
	var want []BlobKey
	for _, path := range paths {
		for _, spec := range []string{rev, rev2} {
			if spec != "worktree" {
				want = append(want, BlobKey{Spec: spec, Path: path})
			}
		}
	}
	if len(want) > 0 {
		cmd := exec.Command("git", "cat-file", "--batch")
		cmd.Dir = r.Dir
		stdin, _ := cmd.StdinPipe()
		stdout, _ := cmd.StdoutPipe()
		cmd.Start()
		// write refs on a goroutine: a big diff would otherwise fill the
		// stdin pipe and block the write while the child blocks on stdout
		go func() {
			for _, k := range want {
				ref := k.Spec + ":" + k.Path
				if k.Spec == "index" {
					ref = ":" + k.Path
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
			k := BlobKey{Spec: spec, Path: path}
			if _, ok := data[k]; !ok {
				b, err := os.ReadFile(filepath.Join(r.Dir, path))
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

// CoveredCommits returns the commits the rev/rev2 diff covers: those on
// rev2's first-parent chain that rev does not reach, or the other way round
// when that range is empty, so a reversed pair still names its commit. A pair
// that runs forward reviews history inclusively, so the from commit joins the
// set, oldest last; a pair whose from side is the to side's direct first
// parent reviews the to commit alone, so the from side stays out. A merge
// stands as itself — the commits it brought in are not covered. Nil when
// either side does not resolve to a commit or both name the same one.
func (r *Repo) CoveredCommits(rev, rev2 string) []string {
	h1, ok1 := r.CommitHashFor(rev)
	h2, ok2 := r.CommitHashFor(rev2)
	if !ok1 || !ok2 || h1 == h2 {
		return nil
	}
	out, err := runGit("rev-list", "--first-parent", h1+".."+h2)
	if err != nil {
		return nil
	}
	if strings.TrimSpace(string(out)) == "" {
		out, err = runGit("rev-list", "--first-parent", h2+".."+h1)
		if err != nil {
			return nil
		}
	}
	var hashes []string
	for _, line := range strings.Split(string(out), "\n") {
		if line != "" {
			hashes = append(hashes, strings.TrimSpace(line))
		}
	}
	// the pair runs forward when the from side is an ancestor of the to side
	// and the two differ; the from commit joins the covered set, oldest last,
	// unless it is the to side's direct first parent, which reviews the to
	// commit alone
	if _, err := runGit("merge-base", "--is-ancestor", h1, h2); err == nil && !isDirectParent(h1, h2) {
		hashes = append(hashes, h1)
	}
	return hashes
}

// DeltaCommits returns the commits the rev/rev2 pair covers that the loaded
// log does not hold — a branch against another branch, say — newest first
// along the first-parent chain, or nil when every covered commit is loaded
// or the pair covers nothing. A merge keeps the sums of the changes it made
// itself, not of the work it brought in.
func (r *Repo) DeltaCommits(rev, rev2 string) []Commit {
	covered := r.CoveredCommits(rev, rev2)
	if len(covered) == 0 {
		return nil
	}
	r.mu.Lock()
	loaded := map[string]bool{}
	for i := range r.commits {
		loaded[r.commits[i].Hash] = true
	}
	r.mu.Unlock()
	var missing []string
	for _, h := range covered {
		if !loaded[h] {
			missing = append(missing, h)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	args := append([]string{"log", "--no-walk", "--first-parent", "--numstat", "--no-renames", "--pretty=format:commit\x1f%H\x1f%P\x1f%s"}, missing...)
	out, err := runGit(args...)
	if err != nil {
		return nil
	}
	parsed := r.parseLog(out)
	// --no-walk orders by its own rules; the rev-list order (newest first)
	// is what callers expect
	order := map[string]int{}
	for i, h := range missing {
		order[h] = i
	}
	sort.SliceStable(parsed, func(a, b int) bool { return order[parsed[a].Hash] < order[parsed[b].Hash] })
	return parsed
}

// CommitMessages returns the full messages of the commits in the rev..rev2
// range along the first-parent chain, so a merge's card never lists what the
// merge brought in; empty for worktree/index diffs.
func (r *Repo) CommitMessages(rev, rev2 string) []string {
	if rev == "worktree" || rev == "index" || rev2 == "worktree" || rev2 == "index" {
		return nil
	}
	out, err := runGit("log", "--first-parent", "--pretty=format:rec\x1f%h %s%n%B", "--reverse", rev+".."+rev2)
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
