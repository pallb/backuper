package tui

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/local/backuper/internal/config"
)

type menuItem struct {
	key, label, desc string
	open             func(a *App) tea.Cmd
}

type menu struct {
	items  []menuItem
	cursor int
}

func newMenu() *menu {
	return &menu{items: []menuItem{
		{"B", "BACKUP JOBS", "run, review & tune your backups", func(a *App) tea.Cmd { a.push(newJobs()); return nil }},
		{"N", "NEW JOB", "pick a folder & a target drive", func(a *App) tea.Cmd { return startWizard(a) }},
		{"D", "DRIVES", "prepare / format a backup drive", func(a *App) tea.Cmd { return openDrives(a, nil) }},
		{"S", "SCHEDULE", "automatic background runs", func(a *App) tea.Cmd { a.push(newSchedule()); return nil }},
		{"Q", "QUIT", "jack out", func(a *App) tea.Cmd { return func() tea.Msg { return quitMsg{} } }},
	}}
}

func (m *menu) Title() string { return "main menu" }

func (m *menu) Help() [][2]string {
	return [][2]string{{"↑↓", "move"}, {"ENTER", "select"}, {"B/N/D/S", "jump"}, {"Q", "quit"}}
}

func (m *menu) Update(a *App, msg tea.Msg) tea.Cmd {
	k, ok := msg.(tea.KeyMsg)
	if !ok {
		return nil
	}
	switch k.String() {
	case "up", "k":
		m.cursor = (m.cursor + len(m.items) - 1) % len(m.items)
	case "down", "j", "tab":
		m.cursor = (m.cursor + 1) % len(m.items)
	case "enter", " ":
		return m.items[m.cursor].open(a)
	case "esc", "q":
		return func() tea.Msg { return quitMsg{} }
	default:
		for i, it := range m.items {
			if strings.EqualFold(k.String(), it.key) {
				m.cursor = i
				return it.open(a)
			}
		}
	}
	return nil
}

func (m *menu) View(a *App) string {
	var rows []string
	for i, it := range m.items {
		label := fmt.Sprintf(" %s  %-12s", it.key, it.label)
		if i == m.cursor {
			rows = append(rows, sSel.Render("▶"+label+" ")+" "+rainbow(it.desc, a.frame, 200))
		} else {
			rows = append(rows, sAccent.Render(" "+label+" ")+" "+sDim.Render(it.desc))
		}
	}
	left := sBoxHot.Render(strings.Join(rows, "\n"))
	right := sBox.Render(jobSummary(a, 46))
	if a.width < lipgloss.Width(left)+lipgloss.Width(right)+2 {
		return lipgloss.JoinVertical(lipgloss.Left, left, right)
	}
	return lipgloss.JoinHorizontal(lipgloss.Top, left, " ", right)
}

func jobState(j *config.Job) string {
	switch {
	case !j.Ready:
		return badge("FIRST RUN", cOrange)
	case len(j.Pending) > 0:
		return badge(fmt.Sprintf("%d TO REVIEW", len(j.Pending)), cYellow)
	case j.LastStatus == "failed":
		return badge("FAILED", cRed)
	case j.Auto:
		return badge("AUTO", cGreen)
	default:
		return badge("MANUAL", cPurple)
	}
}

func ago(t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	}
}

func jobSummary(a *App, w int) string {
	head := sTitle.Render("JOBS") + sDim.Render(fmt.Sprintf("  %d configured", len(a.cfg.Jobs)))
	if len(a.cfg.Jobs) == 0 {
		return head + "\n\n" + sDim.Render("No jobs yet. Press ") + sAccent.Render("N") + sDim.Render(" to create one.") + "\n" +
			sDim.Render("Tip: prepare a drive first with ") + sAccent.Render("D") + sDim.Render(".")
	}
	lines := []string{head, ""}
	for _, j := range a.cfg.Jobs {
		lines = append(lines,
			sYellow.Render(truncRight(j.Name, 18))+" "+jobState(j),
			sDim.Render("  "+truncLeft(j.Source, w-14)+" → "+j.TargetLabel),
			sDim.Render("  last: "+ago(j.LastRun)+" "+j.LastStatus),
		)
	}
	return strings.Join(lines, "\n")
}
