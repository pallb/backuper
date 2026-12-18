package tui

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/local/backuper/internal/config"
	"github.com/local/backuper/internal/engine"
	"github.com/local/backuper/internal/target"
)

type jobs struct {
	cursor  int
	confirm bool // delete confirmation
	loc     map[string]locInfo
}

// locInfo caches where a job's target is, so rendering (10x a second)
// doesn't re-probe every mount.
type locInfo struct {
	root  string
	free  uint64
	snaps int
	at    time.Time
}

func (j *jobs) locate(job *config.Job) locInfo {
	if l, ok := j.loc[job.Name]; ok && time.Since(l.at) < 3*time.Second {
		return l
	}
	l := locInfo{at: time.Now()}
	if root, err := engine.Locate(job); err == nil {
		l.root = root
		_, l.free = target.Usage(root)
		if job.Mode == config.ModeSnapshot {
			l.snaps = len(engine.Snapshots(root, job.Name))
		}
	}
	if j.loc == nil {
		j.loc = map[string]locInfo{}
	}
	j.loc[job.Name] = l
	return l
}

func newJobs() *jobs { return &jobs{} }

func (j *jobs) Title() string { return "backup jobs" }

func (j *jobs) Help() [][2]string {
	if j.confirm {
		return [][2]string{{"Y", "delete job"}, {"N", "keep"}}
	}
	return [][2]string{{"ENTER", "back up now"}, {"R", "review"}, {"A", "auto on/off"}, {"M", "mode"}, {"+/-", "keep"}, {"L", "last log"}, {"N", "new"}, {"X", "delete"}, {"ESC", "back"}}
}

func (j *jobs) current(a *App) *config.Job {
	if len(a.cfg.Jobs) == 0 {
		return nil
	}
	j.cursor = max(0, min(j.cursor, len(a.cfg.Jobs)-1))
	return a.cfg.Jobs[j.cursor]
}

func lastLog(job string) string {
	entries, _ := os.ReadDir(config.LogDir())
	var names []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), "_"+job+".log") {
			names = append(names, e.Name())
		}
	}
	if len(names) == 0 {
		return ""
	}
	sort.Strings(names)
	return filepath.Join(config.LogDir(), names[len(names)-1])
}

func (j *jobs) Update(a *App, msg tea.Msg) tea.Cmd {
	k, ok := msg.(tea.KeyMsg)
	if !ok {
		return nil
	}
	job := j.current(a)
	if j.confirm {
		j.confirm = false
		if (k.String() == "y" || k.String() == "Y") && job != nil {
			name := job.Name
			a.save(func(c *config.Config) error { c.DeleteJob(name); return nil })
			a.flash("job " + name + " deleted (backups on the drive were left alone)")
		}
		return nil
	}
	n := len(a.cfg.Jobs)
	switch k.String() {
	case "up", "k":
		if n > 0 {
			j.cursor = (j.cursor + n - 1) % n
		}
	case "down", "j":
		if n > 0 {
			j.cursor = (j.cursor + 1) % n
		}
	case "esc", "q":
		a.pop()
	case "n", "N":
		return startWizard(a)
	}
	if job == nil {
		return nil
	}
	switch k.String() {
	case "enter", "r", "R":
		s := newScan(a, job, k.String() != "enter")
		a.push(s)
		return s.start()
	case "a", "A":
		a.save(func(c *config.Config) error { c.Job(job.Name).Auto = !job.Auto; return nil })
	case "m", "M":
		next := config.ModeSnapshot
		if job.Mode == config.ModeSnapshot {
			next = config.ModeMirror
		}
		if next == config.ModeSnapshot {
			if root, err := engine.Locate(job); err != nil {
				a.flash("connect the target first to check it supports snapshots")
				return nil
			} else if !target.SupportsHardlinks(root) {
				a.flash("target can't do hard links: mirror only")
				return nil
			}
		}
		a.save(func(c *config.Config) error { c.Job(job.Name).Mode = next; return nil })
		if !job.LastRun.IsZero() {
			a.flash("mode changed; the old " + job.Mode + " data stays on the drive until you delete it")
		}
	case "+", "=":
		a.save(func(c *config.Config) error {
			c.Job(job.Name).KeepSnapshots = min(999, job.KeepSnapshots+1)
			return nil
		})
	case "-", "_":
		a.save(func(c *config.Config) error { c.Job(job.Name).KeepSnapshots = max(1, job.KeepSnapshots-1); return nil })
	case "l", "L":
		if p := lastLog(job.Name); p != "" {
			return tea.ExecProcess(exec.Command("less", "-R", "+G", p), func(error) tea.Msg { return nil })
		}
		a.flash("no log yet")
	case "x", "X", "delete":
		j.confirm = true
	}
	return nil
}

func (j *jobs) View(a *App) string {
	if len(a.cfg.Jobs) == 0 {
		return sBoxHot.Render(sDim.Render("No backup jobs yet. Press ") + sAccent.Render("N") + sDim.Render(" to create one."))
	}
	var rows []string
	for i, job := range a.cfg.Jobs {
		name := fmt.Sprintf(" %-16s", truncRight(job.Name, 16))
		if i == j.cursor {
			name = sSel.Render("▶" + name)
		} else {
			name = sYellow.Render(" " + name)
		}
		rows = append(rows, name+" "+jobState(job))
	}
	list := sBoxHot.Render(strings.Join(rows, "\n"))
	dw := a.bodyWidth() - lipgloss.Width(list) - 2
	detail := sBox.Width(max(40, dw)).Render(j.detail(a, j.current(a), max(36, dw-4)))
	if j.confirm {
		detail = sBoxHot.BorderForeground(cRed).Render(sErr.Render("Delete job "+j.current(a).Name+"?") + "\n" +
			sDim.Render("Only the job settings are removed; backups on the drive stay.") + "\n" + sText.Render("[y/N]"))
	}
	if dw < 40 {
		return lipgloss.JoinVertical(lipgloss.Left, list, detail)
	}
	return lipgloss.JoinHorizontal(lipgloss.Top, list, " ", detail)
}

func (j *jobs) detail(a *App, job *config.Job, w int) string {
	kv := func(k, v string) string { return sPurple.Render(fmt.Sprintf("%-9s", k)) + " " + v }
	tgt := sAccent.Render(job.TargetLabel)
	snaps := ""
	if l := j.locate(job); l.root != "" {
		tgt += sOK.Render(" ● connected ") + sDim.Render(truncLeft(l.root, w-40)+" · "+human(int64(l.free))+" free")
		if job.Mode == config.ModeSnapshot {
			snaps = fmt.Sprintf("%d snapshots on drive", l.snaps)
		}
	} else {
		tgt += sWarn.Render(" ○ not connected")
	}
	keepWhat := "trash generations"
	if job.Mode == config.ModeSnapshot {
		keepWhat = "snapshots"
	}
	auto := sOK.Render("on")
	if !job.Auto {
		auto = sDim.Render("off")
	}
	if !job.Ready {
		auto += sWarn.Render("  (after first interactive run)")
	}
	last := ago(job.LastRun)
	if !job.LastRun.IsZero() {
		last += fmt.Sprintf(" · %s · %s in %d files", job.LastStatus, human(job.LastBytes), job.LastFiles)
	}
	lines := []string{
		kv("source", sYellow.Render(truncLeft(job.Source, w-10))),
		kv("target", tgt),
		kv("mode", sAccent.Render(job.Mode)+sDim.Render(fmt.Sprintf("  keep %d %s  %s", job.KeepSnapshots, keepWhat, snaps))),
		kv("auto", auto),
		kv("last run", sText.Render(last)),
		"",
		sTitle.Render(fmt.Sprintf("SKIPPING (%d)", len(job.Excludes))),
	}
	for i, e := range job.Excludes {
		if i == 6 {
			lines = append(lines, sDim.Render(fmt.Sprintf("  … %d more (R to review)", len(job.Excludes)-6)))
			break
		}
		lines = append(lines, sRed("  ✘ ")+sDim.Render(truncLeft(e, w-6)))
	}
	if len(job.Pending) > 0 {
		lines = append(lines, "", sYellow.Render(fmt.Sprintf("NEW SINCE LAST REVIEW (%d) - backed up, press R to decide", len(job.Pending))))
		for i, p := range job.Pending {
			if i == 4 {
				lines = append(lines, sDim.Render("  …"))
				break
			}
			lines = append(lines, sDim.Render("  ? "+truncLeft(p, w-6)))
		}
	}
	return strings.Join(lines, "\n")
}

func sRed(s string) string { return sErr.Render(s) }
