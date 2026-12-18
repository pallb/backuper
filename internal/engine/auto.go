package engine

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/local/backuper/internal/config"
	"github.com/local/backuper/internal/scan"
	"github.com/local/backuper/internal/target"
)

// Locate finds where a job's target is mounted right now.
func Locate(job *config.Job) (string, error) {
	roots := []string{}
	if job.TargetHint != "" {
		roots = append(roots, job.TargetHint)
	}
	if cfg, err := config.Load(); err == nil {
		roots = append(roots, cfg.Settings.TargetFolders...)
	}
	root, _, err := target.Find(job.TargetID, roots...)
	return root, err
}

// Undecided returns flagged items the user has neither excluded nor approved.
func Undecided(job *config.Job, res *scan.Result) []scan.Finding {
	approved := map[string]bool{}
	for _, a := range job.Approved {
		approved[a] = true
	}
	m := scan.NewMatcher(job.Excludes)
	var out []scan.Finding
	for _, f := range res.Findings {
		if ex, _ := m.Match(f.Rel, f.Dir); ex || approved[f.Rel] {
			continue
		}
		out = append(out, f)
	}
	return out
}

// Record saves a run's outcome on the job.
func Record(name, root string, r Result) {
	config.UpdateJob(name, func(j *config.Job) {
		j.LastRun = time.Now()
		j.LastStatus = r.Status
		j.LastBytes = r.Bytes
		j.LastFiles = r.Files
		if root != "" {
			j.TargetHint = root
		}
	})
}

// RunAuto runs every ready, auto-enabled job (or just `only`), as the
// scheduler does. Jobs whose drive is not connected are skipped. New big
// files are backed up anyway and queued for review. Returns failures.
func RunAuto(ctx context.Context, only string, out io.Writer) int {
	unlock, err := Lock()
	if err != nil {
		fmt.Fprintln(out, "backuper:", err)
		return 1
	}
	defer unlock()
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(out, "backuper:", err)
		return 1
	}
	failures, ran := 0, 0
	for _, job := range cfg.Jobs {
		if only != "" && job.Name != only {
			continue
		}
		// A job's first backup is always interactive, so its big files and
		// caches get reviewed; that holds for a job named on the command line too.
		if !job.Ready {
			fmt.Fprintf(out, "[%s] skipped: first backup must be run interactively (open backuper, Backup Jobs, ENTER)\n", job.Name)
			if only != "" {
				failures++
			}
			continue
		}
		if only == "" && !job.Auto {
			continue
		}
		root, err := Locate(job)
		if err != nil {
			fmt.Fprintf(out, "[%s] skipped: %v\n", job.Name, err)
			continue
		}
		ran++
		if res, err := scan.Scan(ctx, job.Source, cfg.Settings.BigFileMB<<20, job.Excludes, nil); err == nil {
			if und := Undecided(job, res); len(und) > 0 {
				config.UpdateJob(job.Name, func(j *config.Job) {
					seen := map[string]bool{}
					for _, p := range j.Pending {
						seen[p] = true
					}
					for _, f := range und {
						if !seen[f.Rel] {
							j.Pending = append(j.Pending, f.Rel)
						}
					}
				})
				fmt.Fprintf(out, "[%s] %d new flagged item(s) included, awaiting review in the TUI\n", job.Name, len(und))
			}
		}
		fmt.Fprintf(out, "[%s] %s -> %s (%s)\n", job.Name, job.Source, root, job.Mode)
		r := Run(ctx, job, root, nil)
		Record(job.Name, root, r)
		fmt.Fprintf(out, "[%s] %s: %d files, %d bytes in %s; log %s\n", job.Name, r.Status, r.Files, r.Bytes, r.Took.Round(time.Second), r.LogPath)
		if r.Err != nil {
			fmt.Fprintf(out, "[%s] %v\n", job.Name, r.Err)
		}
		if r.Status == "failed" {
			failures++
		}
	}
	if ran == 0 {
		fmt.Fprintln(out, "backuper: nothing to run")
	}
	return failures
}
