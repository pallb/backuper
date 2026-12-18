// Package tui is backuper's interactive terminal interface.
package tui

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/local/backuper/internal/config"
)

// screen is one page of the UI. Screens navigate with a.push / a.pop.
type screen interface {
	Title() string
	Update(a *App, msg tea.Msg) tea.Cmd
	View(a *App) string
	Help() [][2]string
}

// busy screens get ctrl+c / esc themselves (e.g. to confirm cancelling).
type busy interface{ Busy() bool }

type tickMsg time.Time

func tick() tea.Cmd {
	return tea.Tick(110*time.Millisecond, func(t time.Time) tea.Msg { return tickMsg(t) })
}

type App struct {
	cfg     *config.Config
	stack   []screen
	width   int
	height  int
	frame   int
	boot    int // boot-sequence lines shown; -1 when done
	toast   string
	toastT  time.Time
	Version string
}

func New(version string) *App {
	cfg, err := config.Load()
	a := &App{cfg: cfg, width: 80, height: 24, Version: version}
	if err != nil {
		a.cfg = &config.Config{Settings: config.Settings{BigFileMB: 500}}
		a.flash("config error: " + err.Error())
	}
	a.stack = []screen{newMenu()}
	return a
}

func (a *App) Init() tea.Cmd { return tea.Batch(tick(), tea.SetWindowTitle("BACKUPER")) }

func (a *App) top() screen { return a.stack[len(a.stack)-1] }

func (a *App) push(s screen) { a.stack = append(a.stack, s) }

func (a *App) pop() {
	if len(a.stack) > 1 {
		a.stack = a.stack[:len(a.stack)-1]
	}
}

// replace swaps the top screen, used for linear flows (scan → review → run).
func (a *App) replace(s screen) { a.stack[len(a.stack)-1] = s }

func (a *App) flash(s string) { a.toast, a.toastT = s, time.Now() }

// reload re-reads the config after another part of the app saved it.
func (a *App) reload() {
	if c, err := config.Load(); err == nil {
		a.cfg = c
	}
}

// save applies fn through the locked config update and keeps the result.
func (a *App) save(fn func(*config.Config) error) error {
	c, err := config.Update(fn)
	if err != nil {
		a.flash("save failed: " + err.Error())
		return err
	}
	a.cfg = c
	return nil
}

func (a *App) bodyHeight() int {
	h := a.height - a.headerHeight() - 3
	if h < 5 {
		h = 5
	}
	return h
}

func (a *App) headerHeight() int { return lipgloss.Height(a.header()) }

func (a *App) bodyWidth() int { return a.width - 2 }

var bootLines = []string{
	"BACKUPER BIOS v%s  (C) 1987-2026 NEON DATA SYSTEMS",
	"MEMORY TEST ........ 640K OK",
	"DETECTING DRIVES ... OK",
	"LOADING PREFERENCES  OK",
	"RSYNC CO-PROCESSOR . ONLINE",
	"",
	"READY.",
}

func (a *App) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch m := msg.(type) {
	case tea.WindowSizeMsg:
		a.width, a.height = m.Width, m.Height
	case tickMsg:
		a.frame++
		if a.boot >= 0 {
			a.boot++
			if a.boot > len(bootLines)+3 {
				a.boot = -1
			}
		}
		if a.toast != "" && time.Since(a.toastT) > 5*time.Second {
			a.toast = ""
		}
		cmd := a.top().Update(a, msg)
		return a, tea.Batch(tick(), cmd)
	case tea.KeyMsg:
		if a.boot >= 0 {
			a.boot = -1
			return a, nil
		}
		if m.String() == "ctrl+c" {
			if b, ok := a.top().(busy); !ok || !b.Busy() {
				return a, tea.Quit
			}
		}
	case quitMsg:
		return a, tea.Quit
	}
	return a, a.top().Update(a, msg)
}

type quitMsg struct{}

func (a *App) header() string {
	return lipgloss.JoinVertical(lipgloss.Left,
		banner(a.frame, a.width, a.height),
		sDim.Render(strings.Repeat("═", max(0, min(a.width, 66))))+" "+sPurple.Render("v"+a.Version),
	)
}

func (a *App) footer(s screen) string {
	var parts []string
	for _, h := range s.Help() {
		parts = append(parts, sKey.Render(h[0])+" "+sKeyLbl.Render(h[1]))
	}
	line := lipgloss.NewStyle().MaxWidth(a.width).Render(strings.Join(parts, "  "))
	if a.toast != "" {
		line = sYellow.Render("» "+a.toast) + "\n" + line
	} else {
		line = "\n" + line
	}
	return line
}

func (a *App) View() string {
	if a.boot >= 0 {
		var b strings.Builder
		b.WriteString("\n")
		for i := 0; i < a.boot && i < len(bootLines); i++ {
			l := bootLines[i]
			if i == 0 {
				l = fmt.Sprintf(l, a.Version)
			}
			if strings.HasSuffix(l, "OK") || strings.HasSuffix(l, "ONLINE") {
				idx := strings.LastIndex(l, " ")
				b.WriteString("  " + sAccent.Render(l[:idx+1]) + sOK.Render(l[idx+1:]) + "\n")
			} else {
				b.WriteString("  " + sAccent.Render(l) + "\n")
			}
		}
		b.WriteString("  " + cursorBlink(a.frame))
		return b.String()
	}
	s := a.top()
	title := sTitle.Render("▓▒░ " + strings.ToUpper(s.Title()) + " ░▒▓")
	body := lipgloss.NewStyle().Height(a.bodyHeight()).MaxHeight(a.bodyHeight()).Render(s.View(a))
	return lipgloss.JoinVertical(lipgloss.Left, a.header(), title, body) + "\n" + a.footer(s)
}

// Run starts the TUI.
func Run(version string) error {
	p := tea.NewProgram(New(version), tea.WithAltScreen())
	_, err := p.Run()
	return err
}
