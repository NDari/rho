package app

import (
	"cmp"
	"context"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sahilm/fuzzy"

	"github.com/NDari/rho/core/tools"
)

const (
	// maxFileCompletions is the most paths FileCompletions returns.
	maxFileCompletions = 50
	// fileWalkLimit and fileWalkTime bound the walk behind a completion,
	// so that a large tree (or ../ out of the project) can't stall typing.
	fileWalkLimit = 20000
	fileWalkTime  = 150 * time.Millisecond
	// fileTreeTTL is how long a walk is reused while the user types.
	fileTreeTTL = 5 * time.Second
)

// leadingDots matches the ./ and ../ elements at the start of a path.
var leadingDots = regexp.MustCompile(`^(?:\.\.?/)+`)

// FileCompletions lists the paths that match partial, for @file and ./
// path completion. The ./ and ../ elements partial starts with name the
// directory searched (cwd when there are none); the rest is matched
// against the paths below it, found as the find tool finds them (paths
// ignored by git are left out). Paths starting with the rest come first,
// then those whose last element starts with it, both shallowest first
// with directories before files, then fuzzy matches, best first. When
// the rest names a directory, only paths inside it are searched. Hidden
// entries are left out unless the rest starts with "." or has "/." in
// it. Directories end in "/" and every path starts with the leading
// elements of partial. An absolute partial lists its directory's entries
// that start with its last element, and so does a partial that matches
// nothing else (inside an ignored directory, say). At most 50 paths are
// returned.
func FileCompletions(cwd, partial string) []string {
	if filepath.IsAbs(partial) {
		return listDir(cwd, partial)
	}
	lead := leadingDots.FindString(partial)
	query := partial[len(lead):]
	base := filepath.Join(cwd, lead)
	root := base
	if i := strings.LastIndex(query, "/"); i >= 0 {
		if info, err := os.Stat(filepath.Join(base, query[:i+1])); err == nil && info.IsDir() {
			root = filepath.Join(base, query[:i+1])
		}
	}
	hidden := strings.HasPrefix(query, ".") || strings.Contains(query, "/.")
	out := rankPaths(query, fileTree(base, root, hidden))
	if len(out) == 0 {
		return listDir(cwd, partial)
	}
	for i := range out {
		out[i] = lead + out[i]
	}
	return out
}

// treeCache keeps the last walk, so that each key typed doesn't walk the
// tree again.
var treeCache struct {
	sync.Mutex
	key   string
	at    time.Time
	paths []string
}

// fileTree lists the paths below root, relative to base and with forward
// slashes, directories ending in "/". The result must not be changed.
func fileTree(base, root string, hidden bool) []string {
	key := base + "\x00" + root + "\x00" + strconv.FormatBool(hidden)
	treeCache.Lock()
	defer treeCache.Unlock()
	if treeCache.key == key && time.Since(treeCache.at) < fileTreeTTL {
		return treeCache.paths
	}
	ctx, cancel := context.WithTimeout(context.Background(), fileWalkTime)
	defer cancel()
	var paths []string
	// A walk cut short by the limits still gives what it found, the
	// shallowest paths first.
	_ = tools.WalkBreadthFirst(ctx, root, func(p string, d fs.DirEntry) error {
		if !hidden && strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(base, p)
		if err != nil {
			return err // not expected: root is inside base
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			rel += "/"
		}
		paths = append(paths, rel)
		if len(paths) >= fileWalkLimit {
			return fs.SkipAll
		}
		return nil
	})
	treeCache.key, treeCache.at, treeCache.paths = key, time.Now(), paths
	return paths
}

// rankPaths returns the paths that match query, best first (see
// FileCompletions), at most maxFileCompletions of them.
func rankPaths(query string, paths []string) []string {
	q := strings.ToLower(query)
	var starts, names, rest []string
	for _, p := range paths {
		switch {
		case strings.HasPrefix(strings.ToLower(p), q):
			starts = append(starts, p)
		case strings.HasPrefix(strings.ToLower(path.Base(p)), q):
			names = append(names, p)
		default:
			rest = append(rest, p)
		}
	}
	shallowFirst(starts)
	shallowFirst(names)
	out := append(starts, names...)
	if q != "" && len(out) < maxFileCompletions {
		for _, m := range fuzzy.Find(query, rest) {
			out = append(out, rest[m.Index])
			if len(out) == maxFileCompletions {
				break
			}
		}
	}
	if len(out) > maxFileCompletions {
		out = out[:maxFileCompletions]
	}
	return out
}

// shallowFirst sorts paths by depth, then directories before files, then
// by name.
func shallowFirst(paths []string) {
	depth := func(p string) int { return strings.Count(strings.TrimSuffix(p, "/"), "/") }
	file := func(p string) int {
		if strings.HasSuffix(p, "/") {
			return 0
		}
		return 1
	}
	slices.SortFunc(paths, func(a, b string) int {
		return cmp.Or(cmp.Compare(depth(a), depth(b)), cmp.Compare(file(a), file(b)), cmp.Compare(a, b))
	})
}

// listDir lists the entries of the directory named in partial whose
// names start with its last element. Relative paths are taken from cwd.
// Directories come first and end in "/"; hidden entries are left out
// unless the name being typed starts with ".". At most 50 paths are
// returned, each starting with the directory part of partial.
func listDir(cwd, partial string) []string {
	dirPart, prefix := "", partial
	if i := strings.LastIndex(partial, "/"); i >= 0 {
		dirPart, prefix = partial[:i+1], partial[i+1:]
	}
	dir := dirPart
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(cwd, dirPart)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var dirs, files []string
	lp := strings.ToLower(prefix)
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") && !strings.HasPrefix(prefix, ".") {
			continue
		}
		if !strings.HasPrefix(strings.ToLower(name), lp) {
			continue
		}
		if e.IsDir() {
			dirs = append(dirs, dirPart+name+"/")
		} else {
			files = append(files, dirPart+name)
		}
	}
	slices.Sort(dirs)
	slices.Sort(files)
	out := append(dirs, files...)
	if len(out) > maxFileCompletions {
		out = out[:maxFileCompletions]
	}
	return out
}
