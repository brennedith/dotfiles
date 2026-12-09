// Package review persists per-repository review state in the git dir: it
// survives server restarts and never ends up in the worktree.
package review

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"sync"
)

// Store holds reviewed paths keyed by content key.
type Store struct {
	mu       sync.Mutex
	file     string
	reviewed map[string]map[string]bool // content key -> set of reviewed paths
}

// Open reads the state file in the git dir; a missing or unreadable file
// means nothing is reviewed yet.
func Open(gitDir string) *Store {
	s := &Store{
		file:     filepath.Join(gitDir, "difft-review.json"),
		reviewed: map[string]map[string]bool{},
	}
	data, err := os.ReadFile(s.file)
	if err != nil {
		return s
	}
	var raw map[string][]string
	if json.Unmarshal(data, &raw) != nil {
		return s
	}
	for k, v := range raw {
		s.reviewed[k] = map[string]bool{}
		for _, p := range v {
			s.reviewed[k][p] = true
		}
	}
	return s
}

// Toggle flips one path's reviewed mark under key and persists the state.
func (s *Store) Toggle(key, path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.reviewed[key] == nil {
		s.reviewed[key] = map[string]bool{}
	}
	if s.reviewed[key][path] {
		delete(s.reviewed[key], path)
	} else {
		s.reviewed[key][path] = true
	}
	s.persist()
}

// persist writes the state, dropping empty keys.
func (s *Store) persist() {
	out := map[string][]string{}
	for k, v := range s.reviewed {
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
	os.WriteFile(s.file, b, 0644)
}

// Reviewed returns a copy of the reviewed paths under key.
func (s *Store) Reviewed(key string) map[string]bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	dst := map[string]bool{}
	for p := range s.reviewed[key] {
		dst[p] = true
	}
	return dst
}

// Snapshot returns a deep copy of the whole state.
func (s *Store) Snapshot() map[string]map[string]bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	snap := map[string]map[string]bool{}
	for k, v := range s.reviewed {
		snap[k] = map[string]bool{}
		for p := range v {
			snap[k][p] = true
		}
	}
	return snap
}
