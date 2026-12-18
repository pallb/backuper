package scan

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func mk(t *testing.T, p string, size int64) {
	t.Helper()
	os.MkdirAll(filepath.Dir(p), 0o755)
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	f.Truncate(size) // sparse: big without using disk
	f.Close()
}

func TestScanFlags(t *testing.T) {
	root := t.TempDir()
	mk(t, filepath.Join(root, "docs", "note.txt"), 100)
	mk(t, filepath.Join(root, "video", "movie.mkv"), 600<<20)
	mk(t, filepath.Join(root, "proj", "node_modules", "lib", "a.js"), 2<<20)
	mk(t, filepath.Join(root, "proj", "node_modules", "big.bin"), 700<<20) // inside junk: not flagged separately
	mk(t, filepath.Join(root, "pipe", ".nextflow.log"), 10)
	mk(t, filepath.Join(root, "pipe", "work", "ab", "x.bam"), 5<<20)
	mk(t, filepath.Join(root, "other", "work", "keep.txt"), 5<<20) // not nextflow
	mk(t, filepath.Join(root, "iso", "disk.iso"), 900<<20)

	res, err := Scan(context.Background(), root, 500<<20, []string{"*.iso"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Finding{}
	for _, f := range res.Findings {
		got[f.Rel] = f
	}
	for _, want := range []string{"video/movie.mkv", "proj/node_modules", "pipe/work"} {
		if _, ok := got[want]; !ok {
			t.Errorf("not flagged: %s (have %v)", want, got)
		}
	}
	for _, not := range []string{"proj/node_modules/big.bin", "other/work", "iso/disk.iso", "docs/note.txt"} {
		if _, ok := got[not]; ok {
			t.Errorf("should not be flagged: %s", not)
		}
	}
	if res.RuleTotals["*.iso"] != 900<<20 {
		t.Errorf("rule total = %d", res.RuleTotals["*.iso"])
	}
	if res.ExcludedSize != 900<<20 || res.ExcludedFiles != 1 {
		t.Errorf("excluded %d/%d", res.ExcludedSize, res.ExcludedFiles)
	}
	if nm := got["proj/node_modules"]; nm.Size != 702<<20 || nm.Files != 2 || !nm.Dir {
		t.Errorf("node_modules finding %+v", nm)
	}
	if got["video/movie.mkv"].Pattern() != "/video/movie.mkv" {
		t.Errorf("pattern %q", got["video/movie.mkv"].Pattern())
	}
}

func TestAnchoredExcludeReported(t *testing.T) {
	root := t.TempDir()
	mk(t, filepath.Join(root, "a", "small [x].txt"), 10)
	pat := "/" + EscapePattern("a/small [x].txt")
	res, err := Scan(context.Background(), root, 1<<30, []string{pat}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Findings) != 1 || res.Findings[0].Reason != "excluded file" || res.Findings[0].Pattern() != pat {
		t.Fatalf("findings %+v", res.Findings)
	}
}

func TestMatcher(t *testing.T) {
	m := NewMatcher([]string{"/a/b/", "node_modules/", "*.tmp", `/x\[1\].txt`})
	cases := []struct {
		rel  string
		dir  bool
		want bool
	}{
		{"a/b", true, true},
		{"a/b", false, false}, // dir-only pattern
		{"z/node_modules", true, true},
		{"z/node_modules", false, false},
		{"q/r.tmp", false, true},
		{"x[1].txt", false, true},
		{"a/bc", true, false},
	}
	for _, c := range cases {
		if got, _ := m.Match(c.rel, c.dir); got != c.want {
			t.Errorf("Match(%q,%v)=%v want %v", c.rel, c.dir, got, c.want)
		}
	}
}
