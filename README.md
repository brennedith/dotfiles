# gdifft

Serve difftastic's terminal output for git changes over a local HTTP server.

## Usage

    gdifft                  # serve the repo in the current directory
    gdifft [-dir DIR] [-commits N] [-ip IP] [-port PORT] [REV [REV2]]

Every run listens on a free port chosen by the OS, so any number of instances
run side by side. `-ip IP` and `-port PORT` bind a chosen address instead;
each is optional, and a taken or malformed address exits with an error rather
than falling back to another port.

With no REV/REV2 arguments the page opens with both sides at HEAD; pass two
sides to diff them, e.g. `gdifft HEAD HEAD~1`. In the browser, From and To are
filtrable pickers: the text input shows the current side and typing filters the
entries by a case-insensitive substring of the hash, branch name or subject.
Enter picks the highlighted entry, or submits typed text that matches no entry
(a tag, a remote ref, a hash outside the commit window) as-is. The entries are
staged and unstaged — each listed only while its side holds changed files —
then the loaded commits, the local branches, and any CLI-passed ref outside
the commit window; the branch list refreshes with the commit list. From and To
are inclusive: when both sides resolve to commits and the from side is the
older one, the review diffs from the from commit's parent, so the from commit's
own changes join the diff, the file list, the messages and the highlighted
commits; the exception is a pair whose from side is the to side's direct first
parent, which reviews the to commit alone — clicking a commit in the sidebar,
which pairs the commit with its parent, reviews that commit on its own; a pair
that does not run forward — reversed, the same commit on both sides, a
pseudo-ref or an unresolvable side — does not widen. The swap button
exchanges the two sides, and clicking the gdifft brand resets both sides to
HEAD while keeping the other controls. Review state persists in the repo's git
dir and never enters the worktree. It is keyed by
the content of the diff (git patch-id), so it survives a rebase that does not
change the diff. A file header's copy icon copies the file's repo-relative path.
The topbar also picks difftastic's syntax highlighting (on/off, on by
default), the display mode (side-by-side by default, side-by-side-show-both
or inline) and the context line count (default 3); the width field sets the
diff width in characters, and the Fit button sets it to the largest value
that fits the window. The theme follows the system by default — graphite's
colors in dark or no preference, paper's in light, switching with the OS
without a reload — and the select pins graphite or paper. The sidebar
toggle collapses the files and commits list and its state persists per
browser origin; the Files heading counts reviewed files and the lines left
to review, and hovering a commit shows
the +/− totals of its own diff; the commit list highlights the commits the
current diff covers, and when the pair covers commits the loaded commit list
does not hold — a branch against another branch, say — those commits lead the
list, highlighted, and clicking one opens a review like the list's own
entries.

The commit lists — the sidebar's, the delta entries a branch comparison
leads with, the pickers' and the messages above the diff — show the
branch's own history: the first-parent chain, where each merge commit
stands as a single entry carrying the +/− totals of the changes it made
itself — empty for a clean merge — and the commits it brought in are left
out. There is no standalone HEAD entry: the head commit's entry is the HEAD
side, and HEAD stays valid as a typed or CLI-passed side.

When the repository has a CODEOWNERS file (at the root, in `docs/`, or in
`.github/`), the stats row gains one chip per owner group: the group, how
many of the changed files it owns and their summed +/− lines, with files no
pattern claims under `unowned`. Clicking a chip filters the file list to
that group's files; clicking it again restores the full list.

The commit list shows the 500 newest commits of the chain; `-commits N`
changes that and `-commits -1` shows the chain's total history.

## Build

    cd gdifft && go build ./cmd/gdifft
    cd gdifft && make install   # builds and installs to ~/bin/gdifft

## Test

    cd gdifft && go test ./...

## License

WTFPL — see [LICENSE](LICENSE).
