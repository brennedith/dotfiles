package web

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gdifft/internal/git"
)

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
func (a *App) codeOwnerRules() ([]ownerRule, bool) {
	for _, cand := range codeOwnerCandidates {
		data, err := os.ReadFile(filepath.Join(a.repo.Dir, cand))
		if err != nil {
			continue
		}
		return parseCodeOwners(string(data)), true
	}
	return nil, false
}

// chipData is one stats-row chip as the template sees it.
type chipData struct {
	Owner string
	Muted bool
	Files int
	Add   int
	Del   int
}

// ownerChips renders the stats-row chips for the served repository's
// CODEOWNERS file; "" when the repository has none. Each chip carries one
// owner, the number of changed files it owns and their summed line counts; a
// line naming several owners counts the file under each. Files no pattern
// claims gather under "unowned". Order: files owned descending, ties
// alphabetically.
func (a *App) ownerChips(files []git.File) string {
	rules, found := a.codeOwnerRules()
	if !found {
		return ""
	}
	type totals struct{ files, add, del int }
	byOwner := map[string]*totals{}
	for _, f := range files {
		owners := codeOwnersFor(rules, f.Path)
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
			if f.Added != nil {
				t.add += *f.Added
			}
			if f.Deleted != nil {
				t.del += *f.Deleted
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
	chips := make([]chipData, 0, len(names))
	for _, name := range names {
		t := byOwner[name]
		chips = append(chips, chipData{
			Owner: name,
			Muted: name == unownedOwner,
			Files: t.files,
			Add:   t.add,
			Del:   t.del,
		})
	}
	return render("owner-chips.html", chips)
}

type attrsData struct{ Path, Owners string }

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
	return render("owner-attrs.html", attrsData{Path: path, Owners: strings.Join(owners, " ")})
}

type prefixAttrData struct{ Prefix string }

// dirPrefixAttr renders the data-prefix attribute a directory label carries
// so the page can hide it when no visible file sits under it.
func dirPrefixAttr(prefix string, found bool) string {
	if !found {
		return ""
	}
	return render("dir-prefix-attr.html", prefixAttrData{Prefix: prefix})
}
