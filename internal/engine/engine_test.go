package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/local/backuper/internal/config"
	"github.com/local/backuper/internal/scan"
	"github.com/local/backuper/internal/target"
)

func write(t *testing.T, p, s string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func inode(t *testing.T, p string) uint64 {
	t.Helper()
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	return st.Sys().(*syscall.Stat_t).Ino
}

func setup(t *testing.T) (src, root string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("BACKUPER_CONFIG_DIR", filepath.Join(dir, "cfg"))
	t.Setenv("BACKUPER_STATE_DIR", filepath.Join(dir, "state"))
	src, root = filepath.Join(dir, "src"), filepath.Join(dir, "drive")
	write(t, filepath.Join(src, "a.txt"), "alpha")
	write(t, filepath.Join(src, "sub", "b.txt"), "bravo")
	write(t, filepath.Join(src, "node_modules", "x.js"), "junk")
	write(t, filepath.Join(src, "big [1].bin"), "pretend this is huge")
	os.MkdirAll(root, 0o755)
	if _, err := target.Init(root, "TEST"); err != nil {
		t.Fatal(err)
	}
	return
}

func TestMirror(t *testing.T) {
	src, root := setup(t)
	job := &config.Job{Name: "m", Source: src, Mode: config.ModeMirror, KeepSnapshots: 2,
		Excludes: []string{"node_modules/", "/" + scan.EscapePattern("big [1].bin")}}
	var sawProgress bool
	r := Run(context.Background(), job, root, func(Progress) { sawProgress = true })
	if r.Status != "ok" {
		t.Fatalf("status %s err %v problems %v", r.Status, r.Err, r.Problems)
	}
	cur := filepath.Join(target.JobDir(root, "m"), "current")
	for _, p := range []string{"a.txt", "sub/b.txt"} {
		if _, err := os.Stat(filepath.Join(cur, p)); err != nil {
			t.Errorf("missing %s", p)
		}
	}
	for _, p := range []string{"node_modules", "big [1].bin"} {
		if _, err := os.Stat(filepath.Join(cur, p)); err == nil {
			t.Errorf("%s should be excluded", p)
		}
	}
	if !sawProgress {
		t.Error("no progress callbacks")
	}
	if log, _ := os.ReadFile(r.LogPath); strings.Contains(string(log), "--partial") {
		t.Error("--partial would leave truncated files in current/ on interrupt")
	}
	if r.Files != 2 {
		t.Errorf("files transferred = %d, want 2", r.Files)
	}

	// Delete + modify at the source: old versions land in trash.
	os.Remove(filepath.Join(src, "a.txt"))
	write(t, filepath.Join(src, "sub", "b.txt"), "bravo v2")
	r = Run(context.Background(), job, root, nil)
	if r.Status != "ok" {
		t.Fatalf("second run %s %v", r.Status, r.Err)
	}
	if _, err := os.Stat(filepath.Join(cur, "a.txt")); err == nil {
		t.Error("deleted file still in mirror")
	}
	trash, _ := filepath.Glob(filepath.Join(target.JobDir(root, "m"), "trash", "*", "a.txt"))
	if len(trash) != 1 {
		t.Errorf("deleted file not in trash: %v", trash)
	}
	b, _ := os.ReadFile(filepath.Join(cur, "sub", "b.txt"))
	if string(b) != "bravo v2" {
		t.Errorf("b.txt = %q", b)
	}
}

func TestSnapshot(t *testing.T) {
	src, root := setup(t)
	if !target.SupportsHardlinks(root) {
		t.Skip("temp dir has no hard links")
	}
	job := &config.Job{Name: "s", Source: src, Mode: config.ModeSnapshot, KeepSnapshots: 2, Excludes: []string{"node_modules/"}}
	var snaps []string
	for i := 0; i < 3; i++ {
		if i == 1 {
			write(t, filepath.Join(src, "a.txt"), "alpha v2")
		}
		r := Run(context.Background(), job, root, nil)
		if r.Status != "ok" {
			t.Fatalf("run %d: %s %v %v", i, r.Status, r.Err, r.Problems)
		}
		snaps = append(snaps, r.Dest)
		// Stamps have 1s resolution; keep runs distinct.
		if i < 2 {
			sleepToNextSecond()
		}
	}
	got := Snapshots(root, "s")
	if len(got) != 2 {
		t.Fatalf("kept %d snapshots, want 2: %v", len(got), got)
	}
	// Unchanged file is one inode across the two kept snapshots.
	if inode(t, filepath.Join(snaps[1], "sub/b.txt")) != inode(t, filepath.Join(snaps[2], "sub/b.txt")) {
		t.Error("unchanged file was not hard-linked")
	}
	b, _ := os.ReadFile(filepath.Join(snaps[2], "a.txt"))
	if string(b) != "alpha v2" {
		t.Errorf("latest a.txt = %q", b)
	}
	if _, err := os.Stat(snaps[0]); err == nil {
		t.Error("oldest snapshot should have been pruned")
	}
	if _, err := os.Stat(filepath.Join(snaps[2], "node_modules")); err == nil {
		t.Error("excluded dir present in snapshot")
	}
}

func TestPartialSnapshotResumes(t *testing.T) {
	src, root := setup(t)
	snapDir := filepath.Join(target.JobDir(root, "p"), "snapshots")
	stale := filepath.Join(snapDir, "2000-01-01_000000.partial")
	write(t, filepath.Join(stale, "leftover.txt"), "x")
	job := &config.Job{Name: "p", Source: src, Mode: config.ModeSnapshot, KeepSnapshots: 5}
	r := Run(context.Background(), job, root, nil)
	if r.Status != "ok" {
		t.Fatal(r.Err)
	}
	if _, err := os.Stat(stale); err == nil {
		t.Error("partial dir not reused")
	}
	if _, err := os.Stat(filepath.Join(r.Dest, "leftover.txt")); err == nil {
		t.Error("stale file not removed by --delete")
	}
}

func TestLockExclusive(t *testing.T) {
	t.Setenv("BACKUPER_STATE_DIR", t.TempDir())
	u, err := Lock()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Lock(); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Errorf("second lock: %v", err)
	}
	u()
	u2, err := Lock()
	if err != nil {
		t.Fatal(err)
	}
	u2()
}

func sleepToNextSecond() {
	now := time.Now()
	time.Sleep(now.Truncate(time.Second).Add(time.Second + 20*time.Millisecond).Sub(now))
}

func TestRunAutoRefusesUnreviewedJob(t *testing.T) {
	src, root := setup(t)
	m, _ := target.ReadMarker(root)
	job := &config.Job{Name: "fresh", Source: src, Mode: config.ModeMirror, TargetID: m.ID, TargetHint: root, Auto: true}
	if _, err := config.Update(func(c *config.Config) error { c.Jobs = append(c.Jobs, job); return nil }); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if n := RunAuto(context.Background(), "fresh", &out); n != 1 {
		t.Errorf("named unreviewed job: failures = %d, want 1\n%s", n, out.String())
	}
	if n := RunAuto(context.Background(), "", &out); n != 0 {
		t.Errorf("--auto with unreviewed job: failures = %d, want 0", n)
	}
	if _, err := os.Stat(target.JobDir(root, "fresh")); err == nil {
		t.Error("unreviewed job was backed up")
	}
	if !strings.Contains(out.String(), "must be run interactively") {
		t.Errorf("no explanation printed:\n%s", out.String())
	}
}
