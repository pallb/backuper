package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/local/backuper/internal/config"
	"github.com/local/backuper/internal/schedule"
	"github.com/local/backuper/internal/target"
)

type scheduleScreen struct {
	st    schedule.Status
	freq  int
	field int // 0 frequency, 1 big-file threshold
}

func newSchedule() *scheduleScreen {
	s := &scheduleScreen{st: schedule.Get(), freq: 1}
	for i, f := range schedule.Frequencies {
		if f == s.st.Frequency {
			s.freq = i
		}
	}
	return s
}

func (s *scheduleScreen) Title() string { return "schedule & settings" }

func (s *scheduleScreen) Help() [][2]string {
	return [][2]string{{"↑↓", "field"}, {"←→", "change"}, {"ENTER", "install schedule"}, {"X", "remove schedule"}, {"ESC", "back"}}
}

var thresholds = []int64{50, 100, 250, 500, 1024, 2048, 5120, 10240}

func (s *scheduleScreen) Update(a *App, msg tea.Msg) tea.Cmd {
	k, ok := msg.(tea.KeyMsg)
	if !ok {
		return nil
	}
	switch k.String() {
	case "up", "k", "down", "j", "tab":
		s.field = 1 - s.field
	case "left", "right", "h", "l":
		d := 1
		if k.String() == "left" || k.String() == "h" {
			d = -1
		}
		if s.field == 0 {
			s.freq = (s.freq + d + len(schedule.Frequencies)) % len(schedule.Frequencies)
		} else {
			cur := a.cfg.Settings.BigFileMB
			idx := 3
			for i, t := range thresholds {
				if t == cur {
					idx = i
				}
			}
			idx = max(0, min(len(thresholds)-1, idx+d))
			a.save(func(c *config.Config) error { c.Settings.BigFileMB = thresholds[idx]; return nil })
		}
	case "enter":
		exe, err := schedule.InstallBinary()
		if err != nil {
			a.flash("couldn't install binary: " + err.Error())
			return nil
		}
		msg, err := schedule.Install(exe, schedule.Frequencies[s.freq])
		if err != nil {
			a.flash(err.Error())
			return nil
		}
		a.save(func(c *config.Config) error { c.Settings.Schedule = schedule.Frequencies[s.freq]; return nil })
		s.st = schedule.Get()
		a.flash("✔ " + msg + " → " + exe)
	case "x", "X":
		if err := schedule.Remove(); err != nil {
			a.flash(err.Error())
		} else {
			a.flash("schedule removed")
		}
		a.save(func(c *config.Config) error { c.Settings.Schedule = ""; return nil })
		s.st = schedule.Get()
	case "esc", "q":
		a.pop()
	}
	return nil
}

func (s *scheduleScreen) View(a *App) string {
	w := min(a.bodyWidth()-4, 96)
	status := badge("NOT SCHEDULED", cOrange)
	if s.st.Installed {
		status = badge("ACTIVE · "+strings.ToUpper(s.st.Frequency), cGreen)
	}
	var lines []string
	lines = append(lines, sDim.Render("status   ")+status+sDim.Render("   via "+s.st.Backend))
	if s.st.Next != "" {
		lines = append(lines, sDim.Render("next run ")+sAccent.Render(s.st.Next))
	}
	lines = append(lines, "")
	opt := func(i int, label, value string) string {
		if s.field == i {
			return sTitle.Render("▶ "+label) + "  " + sSel.Render(" ◀ "+value+" ▶ ")
		}
		return sPurple.Render("  "+label) + "  " + sAccent.Render("   "+value)
	}
	lines = append(lines, opt(0, "FREQUENCY      ", schedule.Frequencies[s.freq]))
	lines = append(lines, opt(1, "FLAG FILES OVER", human(a.cfg.Settings.BigFileMB<<20)))
	lines = append(lines, "", sTitle.Render("JOBS THAT WILL RUN UNATTENDED"))
	any := false
	for _, j := range a.cfg.Jobs {
		switch {
		case j.Ready && j.Auto:
			lines = append(lines, sOK.Render("  ✔ ")+sYellow.Render(j.Name)+sDim.Render(" → "+j.TargetLabel+" (skipped if drive not connected)"))
			any = true
		case !j.Ready:
			lines = append(lines, sWarn.Render("  ⧗ ")+sYellow.Render(j.Name)+sDim.Render(" - waiting for its first interactive run"))
		default:
			lines = append(lines, sDim.Render("  ✘ "+j.Name+" - auto is off"))
		}
	}
	if !any && len(a.cfg.Jobs) == 0 {
		lines = append(lines, sDim.Render("  no jobs yet"))
	}
	lines = append(lines, "", sDim.Width(w-4).Render(fmt.Sprintf("ENTER copies this program to ~/.local/bin/backuper and installs a %s schedule.", s.st.Backend)))
	if target.IsWSL() {
		lines = append(lines, sDim.Width(w-4).Render("WSL note: scheduled runs happen only while WSL is running. Missed runs are caught up the next time it starts (systemd Persistent=true)."))
	}
	return sBoxHot.Width(w).Render(strings.Join(lines, "\n"))
}
