// Package engine runs a job with rsync.
//
//	mirror:   <target>/backuper/<job>/current/ is kept identical to the source;
//	          files deleted or overwritten at the source move to trash/<stamp>/.
//	snapshot: <target>/backuper/<job>/snapshots/<stamp>/ is a full browsable
//	          copy; unchanged files are hard links into the previous snapshot,
//	          so each run only costs the space of what changed.
package engine

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/local/backuper/internal/config"
	"github.com/local/backuper/internal/target"
)

const stampFmt = "2006-01-02_150405"

type Progress struct {
	Bytes   int64
	Pct     int
	Rate    string
	ETA     string
	Xfr     int64
	ToCheck int64
	Total   int64
	File    string
}

type Result struct {
	Status   string // ok, warning, failed, cancelled
	Bytes    int64  // bytes actually transferred
	Files    int64  // files transferred
	Dest     string
	Took     time.Duration
	Err      error
	LogPath  string
	Problems []string // rsync error lines, for display
}

// Lock takes the global run lock so only one backup runs at a time.
func Lock() (func(), error) {
	if err := os.MkdirAll(config.StateDir(), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(config.StateDir(), "run.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, errors.New("another backup is already running")
	}
	return func() { syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, nil
}

func fsType(path string) string {
	b, err := os.ReadFile("/proc/mounts")
	if err != nil {
		return ""
	}
	best, fs := "", ""
	abs, _ := filepath.Abs(path)
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) < 3 {
			continue
		}
		mp := f[1]
		if (abs == mp || strings.HasPrefix(abs, strings.TrimSuffix(mp, "/")+"/")) && len(mp) > len(best) {
			best, fs = mp, f[2]
		}
	}
	return fs
}

// rsyncFlags picks attribute handling the destination filesystem can store.
func rsyncFlags(dest string) []string {
	switch fsType(dest) {
	case "vfat", "exfat", "msdos":
		// No symlinks, no permissions, 2s timestamp resolution.
		return []string{"-rt", "--modify-window=2"}
	case "9p", "drvfs", "ntfs", "ntfs3", "fuseblk", "cifs":
		// Windows drives: NTFS keeps symlinks, exFAT/FAT behind drvfs don't,
		// and rsync would report every symlink as an error.
		if target.SupportsSymlinks(dest) {
			return []string{"-rlt", "--modify-window=1"}
		}
		return []string{"-rt", "--modify-window=2"}
	default:
		return []string{"-aH"}
	}
}

func snapshots(dir string) []string {
	entries, _ := os.ReadDir(dir)
	var out []string
	for _, e := range entries {
		if e.IsDir() && !strings.HasSuffix(e.Name(), ".partial") {
			if _, err := time.Parse(stampFmt, e.Name()); err == nil {
				out = append(out, e.Name())
			}
		}
	}
	sort.Strings(out)
	return out
}

// Snapshots lists finished snapshots of a job, oldest first.
func Snapshots(root, job string) []string {
	return snapshots(filepath.Join(target.JobDir(root, job), "snapshots"))
}

func prune(dir string, keep int, also func(string) bool) {
	if keep <= 0 {
		return
	}
	entries, _ := os.ReadDir(dir)
	var names []string
	for _, e := range entries {
		if e.IsDir() && also(e.Name()) {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	for len(names) > keep {
		os.RemoveAll(filepath.Join(dir, names[0]))
		names = names[1:]
	}
}

var progRe = regexp.MustCompile(`^\s*([\d,]+)\s+(\d+)%\s+(\S+)\s+(\d+:\d+:\d+)(?:\s+\(xfr#(\d+),\s+(?:to|ir)-chk=(\d+)/(\d+)\))?`)
var statRe = regexp.MustCompile(`^(Number of regular files transferred|Total transferred file size):\s*([\d,]+)`)

func num(s string) int64 {
	n, _ := strconv.ParseInt(strings.ReplaceAll(s, ",", ""), 10, 64)
	return n
}

// splitCRLF tokenises on \r or \n, since rsync redraws progress with \r.
func splitCRLF(data []byte, atEOF bool) (int, []byte, error) {
	if i := bytes.IndexAny(data, "\r\n"); i >= 0 {
		return i + 1, data[:i], nil
	}
	if atEOF && len(data) > 0 {
		return len(data), data, nil
	}
	return 0, nil, nil
}

func writeExcludes(job *config.Job) (string, error) {
	f, err := os.CreateTemp("", "backuper-excludes-*")
	if err != nil {
		return "", err
	}
	defer f.Close()
	for _, e := range job.Excludes {
		fmt.Fprintln(f, e)
	}
	return f.Name(), nil
}

// Run backs job up into the target mounted at root. The caller holds Lock.
func Run(ctx context.Context, job *config.Job, root string, onProgress func(Progress)) (res Result) {
	start := time.Now()
	defer func() { res.Took = time.Since(start) }()
	fail := func(err error) Result { res.Status, res.Err = "failed", err; return res }

	if _, err := os.Stat(job.Source); err != nil {
		return fail(fmt.Errorf("source: %w", err))
	}
	if _, err := exec.LookPath("rsync"); err != nil {
		return fail(errors.New("rsync is not installed (sudo apt install rsync)"))
	}
	jobDir := target.JobDir(root, job.Name)
	stamp := time.Now().Format(stampFmt)

	args := rsyncFlags(root)
	// No --partial: local copies are whole-file anyway, so it can't resume
	// anything, and on interrupt it would rename the truncated fragment over
	// the good copy in a mirror's current/. Without it the temp file is
	// discarded and the previous version stays in place.
	args = append(args, "--info=progress2,stats2,name1", "--no-inc-recursive")
	excl, err := writeExcludes(job)
	if err != nil {
		return fail(err)
	}
	defer os.Remove(excl)
	args = append(args, "--exclude-from="+excl, "--exclude=/.backuper/")

	var dest, final string
	switch job.Mode {
	case config.ModeSnapshot:
		snapDir := filepath.Join(jobDir, "snapshots")
		if err := os.MkdirAll(snapDir, 0o755); err != nil {
			return fail(err)
		}
		// Resume an interrupted snapshot rather than start another copy.
		dest = filepath.Join(snapDir, stamp+".partial")
		if entries, _ := os.ReadDir(snapDir); entries != nil {
			for _, e := range entries {
				if strings.HasSuffix(e.Name(), ".partial") {
					dest = filepath.Join(snapDir, e.Name())
				}
			}
		}
		final = filepath.Join(snapDir, stamp)
		if prev := snapshots(snapDir); len(prev) > 0 {
			args = append(args, "--link-dest="+filepath.Join(snapDir, prev[len(prev)-1]))
		}
		args = append(args, "--delete", "--delete-excluded")
	default:
		dest = filepath.Join(jobDir, "current")
		final = dest
		trash := filepath.Join(jobDir, "trash", stamp)
		args = append(args, "--delete", "--delete-excluded", "--backup", "--backup-dir="+trash)
	}
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return fail(err)
	}
	args = append(args, strings.TrimSuffix(job.Source, "/")+"/", dest+"/")

	if err := os.MkdirAll(config.LogDir(), 0o755); err != nil {
		return fail(err)
	}
	res.LogPath = filepath.Join(config.LogDir(), fmt.Sprintf("%s_%s.log", stamp, job.Name))
	logf, err := os.Create(res.LogPath)
	if err != nil {
		return fail(err)
	}
	defer logf.Close()
	fmt.Fprintf(logf, "backuper job=%s mode=%s\nsource=%s\ndest=%s\nrsync %s\n\n", job.Name, job.Mode, job.Source, dest, strings.Join(args, " "))

	cmd := exec.CommandContext(ctx, "rsync", args...)
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = 10 * time.Second
	stdout, _ := cmd.StdoutPipe()
	stderr, _ := cmd.StderrPipe()
	if err := cmd.Start(); err != nil {
		return fail(err)
	}

	var mu sync.Mutex
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		sc := bufio.NewScanner(stderr)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		for sc.Scan() {
			line := sc.Text()
			mu.Lock()
			fmt.Fprintln(logf, "ERR", line)
			if len(res.Problems) < 200 {
				res.Problems = append(res.Problems, line)
			}
			mu.Unlock()
		}
	}()
	go func() {
		defer wg.Done()
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		sc.Split(splitCRLF)
		var p Progress
		for sc.Scan() {
			line := sc.Text()
			if strings.TrimSpace(line) == "" {
				continue
			}
			if m := progRe.FindStringSubmatch(line); m != nil {
				p.Bytes, p.Pct, p.Rate, p.ETA = num(m[1]), int(num(m[2])), m[3], m[4]
				if m[5] != "" {
					p.Xfr, p.ToCheck, p.Total = num(m[5]), num(m[6]), num(m[7])
				}
				if onProgress != nil {
					onProgress(p)
				}
				continue
			}
			mu.Lock()
			fmt.Fprintln(logf, line)
			if m := statRe.FindStringSubmatch(line); m != nil {
				if strings.HasPrefix(m[1], "Number") {
					res.Files = num(m[2])
				} else {
					res.Bytes = num(m[2])
				}
			}
			mu.Unlock()
			if !strings.Contains(line, ": ") && !strings.HasPrefix(line, "sent ") && !strings.HasPrefix(line, "total size") {
				p.File = line
				if onProgress != nil {
					onProgress(p)
				}
			}
		}
		io.Copy(io.Discard, stdout)
	}()
	wg.Wait()
	err = cmd.Wait()

	code := 0
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		code = ee.ExitCode()
	} else if err != nil {
		return fail(err)
	}
	switch {
	case ctx.Err() != nil:
		res.Status, res.Err = "cancelled", errors.New("cancelled")
	case code == 0:
		res.Status = "ok"
	case code == 23 || code == 24:
		// Some files unreadable or vanished mid-run: the rest is good.
		res.Status = "warning"
		res.Err = fmt.Errorf("rsync exit %d: some files could not be copied (see log)", code)
	default:
		res.Status = "failed"
		res.Err = fmt.Errorf("rsync exit %d", code)
	}
	fmt.Fprintf(logf, "\nstatus=%s code=%d took=%s\n", res.Status, code, time.Since(start).Round(time.Second))

	if res.Status == "ok" || res.Status == "warning" {
		if job.Mode == config.ModeSnapshot {
			if err := os.Rename(dest, final); err != nil {
				return fail(fmt.Errorf("finalise snapshot: %w", err))
			}
			prune(filepath.Dir(final), job.KeepSnapshots, func(n string) bool {
				_, err := time.Parse(stampFmt, n)
				return err == nil
			})
		} else {
			prune(filepath.Join(jobDir, "trash"), job.KeepSnapshots, func(string) bool { return true })
		}
		res.Dest = final
	} else {
		res.Dest = dest
	}
	pruneLogs(50)
	return res
}

func pruneLogs(keep int) {
	entries, _ := os.ReadDir(config.LogDir())
	if len(entries) <= keep {
		return
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, e := range entries[:len(entries)-keep] {
		os.Remove(filepath.Join(config.LogDir(), e.Name()))
	}
}
