package tui

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/local/backuper/internal/config"
	"github.com/local/backuper/internal/engine"
	"github.com/local/backuper/internal/schedule"
)

type runProgMsg engine.Progress
type runDoneMsg engine.Result

type runScreen struct {
	job       *config.Job
	root      string
	ch        chan tea.Msg
	cancel    context.CancelFunc
	unlock    func()
	prog      engine.Progress
	res       *engine.Result
	began     time.Time
	confirm   bool
	firstRun  bool
	fatal     string
	scheduled bool
}

func newRun(a *App, job *config.Job) *runScreen {
	return &runScreen{job: job, firstRun: !job.Ready}
}

func (r *runScreen) start(a *App) tea.Cmd {
	unlock, err := engine.Lock()
	if err != nil {
		r.fatal = err.Error()
		return nil
	}
	root, err := engine.Locate(r.job)
	if err != nil {
		unlock()
		r.fatal = fmt.Sprintf("target %q is not connected. Plug in the drive (WSL: press W on the Drives screen to mount its letter) and retry.", r.job.TargetLabel)
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	r.root, r.unlock, r.cancel, r.began = root, unlock, cancel, time.Now()
	r.ch = make(chan tea.Msg, 1)
	job := *r.job
	go func() {
		res := engine.Run(ctx, &job, root, func(p engine.Progress) {
			select {
			case r.ch <- runProgMsg(p):
			default:
			}
		})
		r.ch <- runDoneMsg(res)
	}()
	return r.listen()
}

func (r *runScreen) listen() tea.Cmd { ch := r.ch; return func() tea.Msg { return <-ch } }

func (r *runScreen) Busy() bool { return r.res == nil && r.fatal == "" }

func (r *runScreen) Title() string { return "backup: " + r.job.Name }

func (r *runScreen) Help() [][2]string {
	if r.Busy() {
		if r.confirm {
			return [][2]string{{"Y", "yes, stop"}, {"N", "keep going"}}
		}
		return [][2]string{{"ESC", "cancel backup"}}
	}
	h := [][2]string{{"ENTER", "done"}}
	if r.res != nil && r.res.LogPath != "" {
		h = append(h, [2]string{"L", "view log"})
	}
	if r.firstRun && !r.scheduled {
		h = append(h, [2]string{"S", "schedule"})
	}
	return h
}

func (r *runScreen) Update(a *App, msg tea.Msg) tea.Cmd {
	switch m := msg.(type) {
	case runProgMsg:
		r.prog = engine.Progress(m)
		return r.listen()
	case runDoneMsg:
		res := engine.Result(m)
		r.res = &res
		r.unlock()
		engine.Record(r.job.Name, r.root, res)
		if res.Status == "ok" || res.Status == "warning" {
			config.UpdateJob(r.job.Name, func(j *config.Job) { j.Ready = true })
		}
		a.reload()
		r.scheduled = schedule.Get().Installed
		return nil
	case tea.KeyMsg:
		key := m.String()
		if r.Busy() {
			switch {
			case r.confirm && (key == "y" || key == "Y"):
				r.cancel()
				r.confirm = false
				a.flash("stopping rsync…")
			case r.confirm:
				r.confirm = false
			case key == "esc" || key == "ctrl+c" || key == "q":
				r.confirm = true
			}
			return nil
		}
		switch key {
		case "enter", "esc", "q":
			a.pop()
		case "l", "L":
			if r.res != nil && r.res.LogPath != "" {
				return tea.ExecProcess(exec.Command("less", "-R", "+G", r.res.LogPath), func(error) tea.Msg { return nil })
			}
		case "s", "S":
			a.pop()
			a.push(newSchedule())
		}
	}
	return nil
}

var bigWords = map[string]string{
	"ok":        "█▀▀ █▀█ █▀▄▀█ █▀█ █   █▀▀ ▀█▀ █▀▀\n█▄▄ █▄█ █ ▀ █ █▀▀ █▄▄ ██▄  █  ██▄",
	"warning":   "█▀▄ █▀█ █▄ █ █▀▀   ▀\n█▄▀ █▄█ █ ▀█ ██▄   ▄  (with warnings)",
	"failed":    "█▀▀ ▄▀█ █ █   █▀▀ █▀▄\n█▀  █▀█ █ █▄▄ ██▄ █▄▀",
	"cancelled": "▄▀█ █▄▄ █▀█ █▀█ ▀█▀ █▀▀ █▀▄\n█▀█ █▄█ █▄█ █▀▄  █  ██▄ █▄▀",
}

func (r *runScreen) View(a *App) string {
	w := min(a.bodyWidth()-4, 100)
	if r.fatal != "" {
		return sBoxHot.Width(w).Render(sErr.Render("✘ CAN'T START") + "\n\n" + sText.Render(r.fatal))
	}
	head := sYellow.Render(truncLeft(r.job.Source, w/2)) + sTitle.Render("  ══▶  ") + sAccent.Render(r.job.TargetLabel) + sDim.Render(" · "+r.job.Mode)
	if r.res == nil {
		barW := w - 10
		frac := float64(r.prog.Pct) / 100
		files := ""
		if r.prog.Total > 0 {
			files = fmt.Sprintf("%d files checked of %d · %d copied", r.prog.Total-r.prog.ToCheck, r.prog.Total, r.prog.Xfr)
		}
		eta := r.prog.ETA
		if eta == "" {
			eta = "--:--:--"
		}
		lines := []string{
			head, "",
			spinner(a.frame) + " " + gradientBar(frac, barW, a.frame) + " " + sTitle.Render(fmt.Sprintf("%3d%%", r.prog.Pct)),
			"",
			fmt.Sprintf("%s %s   %s %s   %s %s   %s %s",
				sDim.Render("copied"), sAccent.Render(human(r.prog.Bytes)),
				sDim.Render("speed"), sAccent.Render(r.prog.Rate),
				sDim.Render("eta"), sAccent.Render(eta),
				sDim.Render("elapsed"), sAccent.Render(time.Since(r.began).Round(time.Second).String())),
			sDim.Render(files),
			sPurple.Render("▸ ") + sText.Render(truncLeft(r.prog.File, w-6)),
			"",
			dataStream(w-4, a.frame),
		}
		if r.confirm {
			lines = append(lines, "", sErr.Render("Stop the backup? A snapshot resumes next time; a mirror stays partially updated. [y/N]"))
		}
		return sBoxHot.Width(w).Render(strings.Join(lines, "\n"))
	}
	res := r.res
	word := bigWords[res.Status]
	var title string
	switch res.Status {
	case "ok":
		title = rainbow(strings.Split(word, "\n")[0], a.frame, 0) + "\n" + rainbow(strings.Split(word, "\n")[1], a.frame, 10)
	case "warning":
		title = sWarn.Render(word)
	default:
		title = sErr.Render(word)
	}
	lines := []string{title, "", head,
		fmt.Sprintf("%s %s   %s %d   %s %s",
			sDim.Render("transferred"), sAccent.Render(human(res.Bytes)),
			sDim.Render("files"), res.Files,
			sDim.Render("took"), sAccent.Render(res.Took.Round(time.Second).String())),
	}
	if res.Dest != "" {
		lines = append(lines, sDim.Render("saved to ")+sYellow.Render(res.Dest))
	}
	if res.Err != nil && res.Status != "cancelled" {
		lines = append(lines, sWarn.Render(res.Err.Error()))
	}
	for i, p := range res.Problems {
		if i == 5 {
			lines = append(lines, sDim.Render(fmt.Sprintf("  … %d more in the log", len(res.Problems)-5)))
			break
		}
		lines = append(lines, sDim.Render("  "+truncRight(p, w-6)))
	}
	if r.firstRun && (res.Status == "ok" || res.Status == "warning") {
		lines = append(lines, "", sOK.Render("★ Preferences locked in.")+sText.Render(" This job can now run unattended;"),
			sText.Render("  new big files found by scheduled runs are backed up and queued for your review."))
		if !r.scheduled {
			lines = append(lines, sYellow.Render("  No schedule yet - press S to set one up."))
		}
	}
	if res.LogPath != "" {
		lines = append(lines, "", sDim.Render("log: "+res.LogPath))
	}
	return sBoxHot.Width(w).Render(strings.Join(lines, "\n"))
}
