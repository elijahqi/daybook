package main

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Commits made outside Claude Code (in an editor, a terminal) are found by
// looking through scan_roots: every git repository under those folders is
// checked for the user's own commits of the day. Only repositories whose
// history moved recently are asked, so a few hundred repositories cost
// next to nothing.

const scanDepth = 5

// Folders that are never worth walking into.
var skipDirs = map[string]bool{
	"node_modules": true, "vendor": true, ".build": true, "build": true, "dist": true, "target": true,
	".venv": true, "venv": true, "__pycache__": true, "Pods": true, ".next": true, ".cache": true,
}

// Folders in the home directory that are not code, or that macOS guards
// with a permission prompt, or that live in the cloud.
var skipHomeDirs = map[string]bool{
	"Library": true, "Applications": true, "Desktop": true, "Documents": true, "Downloads": true,
	"Pictures": true, "Movies": true, "Music": true, "Public": true,
}

func isCloudDir(name string) bool {
	l := strings.ToLower(name)
	return strings.Contains(l, "drive") || strings.Contains(l, "dropbox") || strings.Contains(l, "icloud") ||
		strings.Contains(l, "onedrive") || strings.Contains(l, "virtual machines")
}

// findRepos lists the git working trees under root, down to scanDepth.
// It does not look inside a repository it found.
func findRepos(root string, exclude []string) []string {
	var out []string
	var walk func(dir string, depth int)
	walk = func(dir string, depth int) {
		if underAny(dir, exclude) {
			return
		}
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			out = append(out, dir)
			return
		}
		if depth >= scanDepth {
			return
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, e := range entries {
			name := e.Name()
			if !e.IsDir() || strings.HasPrefix(name, ".") || skipDirs[name] {
				continue
			}
			walk(filepath.Join(dir, name), depth+1)
		}
	}
	walk(expandPath(root), 0)
	return out
}

// detectScanRoots picks the folders in the home directory that hold git
// repositories: ~/Code, ~/Projects, ~/PycharmProjects and the like. It
// never looks in folders macOS protects with a prompt, or in cloud drives.
func detectScanRoots(exclude []string) []string {
	home := homeDirOS()
	entries, err := os.ReadDir(home)
	if err != nil {
		return []string{}
	}
	out := []string{}
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() || strings.HasPrefix(name, ".") || skipHomeDirs[name] || isCloudDir(name) {
			continue
		}
		dir := filepath.Join(home, name)
		if len(findReposLimit(dir, exclude, 3)) > 0 {
			out = append(out, "~/"+name)
		}
	}
	return out
}

// findReposLimit is findRepos with a smaller depth, for detection.
func findReposLimit(root string, exclude []string, depth int) []string {
	var out []string
	var walk func(dir string, d int)
	walk = func(dir string, d int) {
		if len(out) > 0 || underAny(dir, exclude) {
			return
		}
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			out = append(out, dir)
			return
		}
		if d >= depth {
			return
		}
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if e.IsDir() && !strings.HasPrefix(e.Name(), ".") && !skipDirs[e.Name()] {
				walk(filepath.Join(dir, e.Name()), d+1)
			}
		}
	}
	walk(root, 0)
	return out
}

// gitDir returns the repository's git directory: .git itself, or the one a
// worktree's .git file points to.
func gitDir(repo string) string {
	p := filepath.Join(repo, ".git")
	st, err := os.Stat(p)
	if err != nil {
		return ""
	}
	if st.IsDir() {
		return p
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	d := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(raw)), "gitdir:"))
	if !filepath.IsAbs(d) {
		d = filepath.Join(repo, d)
	}
	return d
}

// movedSince reports whether a repository's history may have changed since
// t: a commit updates HEAD's reflog, and fetching or switching branches
// updates the others. When nothing can be told, it says yes.
func movedSince(repo string, t time.Time) bool {
	gd := gitDir(repo)
	if gd == "" {
		return true
	}
	for _, f := range []string{"logs/HEAD", "HEAD", "ORIG_HEAD", "FETCH_HEAD", "packed-refs", "refs/heads"} {
		if st, err := os.Stat(filepath.Join(gd, f)); err == nil && !st.ModTime().Before(t) {
			return true
		}
	}
	if _, err := os.Stat(filepath.Join(gd, "logs", "HEAD")); err != nil {
		return true // no reflog to go by
	}
	return false
}

// scannedRepos is every repository under scan_roots whose history moved
// since a day before from.
func scannedRepos(cfg Config, from time.Time) []string {
	var out []string
	for _, root := range cfg.ScanRoots {
		for _, r := range findRepos(root, cfg.Exclude) {
			if movedSince(r, from.AddDate(0, 0, -1)) {
				out = append(out, r)
			}
		}
	}
	return out
}

// ensureScanRoots fills scan_roots the first time it is needed: on a fresh
// install, or after an update from a version without it. An empty list the
// user chose is kept.
func ensureScanRoots(cfg *Config) {
	if cfg.ScanRoots != nil {
		return
	}
	cfg.ScanRoots = detectScanRoots(cfg.Exclude)
	_ = saveConfig(*cfg)
}
