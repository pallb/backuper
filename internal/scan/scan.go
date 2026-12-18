// Package scan walks a source folder before a backup, totals what will be
// copied and flags items the user may want to exclude: very large files and
// well-known regenerable folders (caches, virtualenvs, build scratch).
package scan

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type Finding struct {
	Rel    string // path relative to the source root, "/"-separated
	Size   int64
	Files  int64
	Dir    bool
	Reason string
}

// Pattern is the anchored rsync exclude pattern for this one item.
func (f Finding) Pattern() string {
	p := "/" + EscapePattern(f.Rel)
	if f.Dir {
		p += "/"
	}
	return p
}

type Result struct {
	Root          string
	TotalSize     int64 // everything not excluded: what the backup will hold
	TotalFiles    int64
	ExcludedSize  int64
	ExcludedFiles int64
	RuleTotals    map[string]int64 // size excluded by each name rule
	Findings      []Finding        // flagged, including ones already excluded
	Errors        int
	Took          time.Duration
}

type Progress struct {
	Files   int64
	Bytes   int64
	Current string
}

// junk maps folder names to why they are usually not worth backing up.
var junk = map[string]string{
	"node_modules":  "npm packages (reinstallable)",
	"__pycache__":   "python bytecode cache",
	".cache":        "cache folder",
	".venv":         "python virtualenv",
	"venv":          "python virtualenv",
	".tox":          "tox environments",
	".mypy_cache":   "mypy cache",
	".pytest_cache": "pytest cache",
	".ruff_cache":   "ruff cache",
	".gradle":       "gradle cache",
	".npm":          "npm cache",
	".Trash":        "trash",
	".snakemake":    "snakemake scratch",
	".nextflow":     "nextflow scratch",
	"pkgs":          "conda package cache",
}

func junkReason(dir, name string) string {
	if name == "pkgs" {
		// Only a conda package cache, not any folder called pkgs.
		if _, err := os.Stat(filepath.Join(dir, "conda-meta")); err != nil {
			if _, err := os.Stat(filepath.Join(dir, "condabin")); err != nil {
				return ""
			}
		}
		return junk[name]
	}
	if name == "work" {
		// Nextflow's work dir sits next to .nextflow/ or .nextflow.log.
		for _, s := range []string{".nextflow", ".nextflow.log"} {
			if _, err := os.Stat(filepath.Join(dir, s)); err == nil {
				return "nextflow work dir (intermediate files)"
			}
		}
		return ""
	}
	return junk[name]
}

// EscapePattern makes a literal path safe to use as an rsync pattern.
func EscapePattern(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`)
	return r.Replace(s)
}

func unescapePattern(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// Matcher answers "is this path excluded?" with the same rules the job hands
// to rsync: "/a/b" anchored literal paths and "name"/"name/" basename globs.
type Matcher struct {
	anchored map[string]bool // rel path -> dirOnly
	rules    []string
}

func NewMatcher(excludes []string) *Matcher {
	m := &Matcher{anchored: map[string]bool{}}
	for _, e := range excludes {
		if strings.HasPrefix(e, "/") {
			p := strings.TrimSuffix(unescapePattern(e[1:]), "/")
			m.anchored[p] = strings.HasSuffix(e, "/")
		} else if e != "" {
			m.rules = append(m.rules, e)
		}
	}
	return m
}

// Match returns whether rel is excluded and, for name rules, which rule.
func (m *Matcher) Match(rel string, dir bool) (bool, string) {
	if dirOnly, ok := m.anchored[rel]; ok && (dir || !dirOnly) {
		return true, ""
	}
	base := filepath.Base(rel)
	for _, r := range m.rules {
		dirOnly := strings.HasSuffix(r, "/")
		if dirOnly && !dir {
			continue
		}
		if ok, _ := filepath.Match(strings.TrimSuffix(r, "/"), base); ok {
			return true, r
		}
	}
	return false, ""
}

type walker struct {
	ctx      context.Context
	root     string
	big      int64
	m        *Matcher
	res      *Result
	prog     func(Progress)
	lastProg time.Time
}

func (w *walker) tick(rel string) {
	if w.prog == nil || time.Since(w.lastProg) < 80*time.Millisecond {
		return
	}
	w.lastProg = time.Now()
	w.prog(Progress{Files: w.res.TotalFiles + w.res.ExcludedFiles, Bytes: w.res.TotalSize + w.res.ExcludedSize, Current: rel})
}

// size totals a subtree without flagging anything inside it.
func (w *walker) size(abs string) (int64, int64) {
	var size, files int64
	filepath.WalkDir(abs, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			w.res.Errors++
			return nil
		}
		if w.ctx.Err() != nil {
			return filepath.SkipAll
		}
		if !d.IsDir() {
			if info, err := d.Info(); err == nil {
				size += info.Size()
			}
			files++
		}
		return nil
	})
	return size, files
}

func (w *walker) walk(rel string) {
	if w.ctx.Err() != nil {
		return
	}
	abs := filepath.Join(w.root, rel)
	entries, err := os.ReadDir(abs)
	if err != nil {
		w.res.Errors++
		return
	}
	for _, e := range entries {
		if w.ctx.Err() != nil {
			return
		}
		r := e.Name()
		if rel != "" {
			r = rel + "/" + e.Name()
		}
		isDir := e.IsDir() // symlinks to dirs are not followed, like rsync -l
		ex, rule := w.m.Match(r, isDir)
		if isDir {
			reason := junkReason(abs, e.Name())
			if ex || reason != "" {
				s, n := w.size(filepath.Join(abs, e.Name()))
				switch {
				case ex:
					w.res.ExcludedSize += s
					w.res.ExcludedFiles += n
					if rule != "" {
						w.res.RuleTotals[rule] += s
					} else {
						w.res.Findings = append(w.res.Findings, Finding{Rel: r, Size: s, Files: n, Dir: true, Reason: "excluded folder"})
					}
				default:
					w.res.TotalSize += s
					w.res.TotalFiles += n
					if s >= 1<<20 { // ignore trivially small caches
						w.res.Findings = append(w.res.Findings, Finding{Rel: r, Size: s, Files: n, Dir: true, Reason: reason})
					}
				}
				w.tick(r)
				continue
			}
			w.walk(r)
			continue
		}
		info, err := e.Info()
		if err != nil {
			w.res.Errors++
			continue
		}
		s := info.Size()
		if ex {
			w.res.ExcludedSize += s
			w.res.ExcludedFiles++
			if rule != "" {
				w.res.RuleTotals[rule] += s
			} else {
				w.res.Findings = append(w.res.Findings, Finding{Rel: r, Size: s, Files: 1, Reason: "excluded file"})
			}
		} else {
			w.res.TotalSize += s
			w.res.TotalFiles++
			if s >= w.big {
				w.res.Findings = append(w.res.Findings, Finding{Rel: r, Size: s, Files: 1, Reason: "big file"})
			}
		}
		w.tick(r)
	}
}

// Scan walks root. Items of at least bigBytes are flagged, as are known
// junk folders. Already-excluded items are tallied separately.
func Scan(ctx context.Context, root string, bigBytes int64, excludes []string, prog func(Progress)) (*Result, error) {
	if _, err := os.Stat(root); err != nil {
		return nil, err
	}
	start := time.Now()
	w := &walker{ctx: ctx, root: root, big: bigBytes, m: NewMatcher(excludes), prog: prog,
		res: &Result{Root: root, RuleTotals: map[string]int64{}}}
	w.walk("")
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sort.Slice(w.res.Findings, func(i, j int) bool { return w.res.Findings[i].Size > w.res.Findings[j].Size })
	w.res.Took = time.Since(start)
	return w.res, nil
}
