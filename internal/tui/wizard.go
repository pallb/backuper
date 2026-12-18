package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/local/backuper/internal/config"
	"github.com/local/backuper/internal/target"
)

func uid() int { return os.Getuid() }
func gid() int { return os.Getgid() }

var nameRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,40}$`)

type wizard struct {
	source    string
	root      string
	marker    *target.Marker
	hardlinks bool
	mode      string
	keep      int
	name      textinput.Model
	field     int
	editing   bool
}

const (
	wfSource = iota
	wfTarget
	wfMode
	wfKeep
	wfName
	wfCreate
	wfCount
)

func startWizard(a *App) tea.Cmd {
	w := &wizard{mode: config.ModeMirror, keep: 10}
	w.name = textinput.New()
	w.name.Prompt = ""
	w.name.TextStyle = sYellow
	w.name.CharLimit = 40
	a.push(w)
	return w.pickSource(a)
}

// startWizardWithTarget begins a job whose target is already chosen.
func startWizardWithTarget(a *App, root string, m *target.Marker) tea.Cmd {
	w := &wizard{mode: config.ModeMirror, keep: 10, root: root, marker: m, hardlinks: target.SupportsHardlinks(root)}
	w.name = textinput.New()
	w.name.Prompt = ""
	w.name.TextStyle = sYellow
	w.name.CharLimit = 40
	a.push(w)
	return w.pickSource(a)
}

func (w *wizard) pickSource(a *App) tea.Cmd {
	a.push(newDirPicker("folder to back up", w.source, func(a *App, dir string) tea.Cmd {
		w.source = dir
		if w.name.Value() == "" {
			n := regexp.MustCompile(`[^A-Za-z0-9._-]+`).ReplaceAllString(filepath.Base(dir), "-")
			if n == "" || n == "-" || n == "." {
				n = "home"
			}
			w.name.SetValue(truncRight(n, 40))
		}
		if w.root == "" {
			w.field = wfTarget
			return w.pickTarget(a)
		}
		w.field = wfMode
		return nil
	}))
	return nil
}

func (w *wizard) pickTarget(a *App) tea.Cmd {
	return openDrives(a, func(a *App, root string, m *target.Marker) tea.Cmd {
		w.root, w.marker = root, m
		w.hardlinks = target.SupportsHardlinks(root)
		if !w.hardlinks {
			w.mode = config.ModeMirror
		}
		w.field = wfMode
		return nil
	})
}

func (w *wizard) Title() string { return "new backup job" }

func (w *wizard) Help() [][2]string {
	if w.editing {
		return [][2]string{{"ENTER", "done"}, {"ESC", "cancel"}}
	}
	return [][2]string{{"↑↓", "field"}, {"ENTER", "edit/choose"}, {"←→", "change"}, {"ESC", "abort"}}
}

func (w *wizard) validate(a *App) string {
	switch {
	case w.source == "":
		return "choose a source folder"
	case w.marker == nil:
		return "choose a target drive"
	case !nameRe.MatchString(w.name.Value()):
		return "name: letters, digits, . _ - only"
	case a.cfg.Job(w.name.Value()) != nil:
		return "a job with that name already exists"
	}
	if rel, err := filepath.Rel(w.source, w.root); err == nil && !strings.HasPrefix(rel, "..") {
		return "the target is inside the source folder"
	}
	return ""
}

func (w *wizard) Update(a *App, msg tea.Msg) tea.Cmd {
	k, ok := msg.(tea.KeyMsg)
	if !ok {
		return nil
	}
	if w.editing {
		switch k.String() {
		case "enter", "esc", "tab":
			w.editing = false
			w.name.Blur()
			return nil
		}
		var cmd tea.Cmd
		w.name, cmd = w.name.Update(k)
		return cmd
	}
	switch k.String() {
	case "up", "k", "shift+tab":
		w.field = (w.field + wfCount - 1) % wfCount
	case "down", "j", "tab":
		w.field = (w.field + 1) % wfCount
	case "esc", "q":
		a.pop()
	case "left", "right", "h", "l":
		delta := 1
		if k.String() == "left" || k.String() == "h" {
			delta = -1
		}
		switch w.field {
		case wfMode:
			w.toggleMode(a)
		case wfKeep:
			w.keep = max(1, min(999, w.keep+delta))
		}
	case "enter", " ":
		switch w.field {
		case wfSource:
			return w.pickSource(a)
		case wfTarget:
			return w.pickTarget(a)
		case wfMode:
			w.toggleMode(a)
		case wfKeep:
			w.keep = w.keep%30 + 1
		case wfName:
			w.editing = true
			return w.name.Focus()
		case wfCreate:
			if e := w.validate(a); e != "" {
				a.flash(e)
				return nil
			}
			job := &config.Job{
				Name: w.name.Value(), Source: w.source, TargetID: w.marker.ID, TargetLabel: w.marker.Label,
				TargetHint: w.root, Mode: w.mode, KeepSnapshots: w.keep, Auto: true, CreatedAt: time.Now(),
			}
			if err := a.save(func(c *config.Config) error {
				if c.Job(job.Name) != nil {
					return fmt.Errorf("job %q exists", job.Name)
				}
				c.Jobs = append(c.Jobs, job)
				return nil
			}); err != nil {
				return nil
			}
			a.flash("job created - scanning for big files…")
			a.replace(newScan(a, a.cfg.Job(job.Name), true))
			return a.top().(*scanScreen).start()
		}
	}
	return nil
}

func (w *wizard) toggleMode(a *App) {
	if w.mode == config.ModeMirror {
		if w.marker != nil && !w.hardlinks {
			a.flash("this target can't do hard links - snapshots need ext4/NTFS; mirror only")
			return
		}
		w.mode = config.ModeSnapshot
	} else {
		w.mode = config.ModeMirror
	}
}

func (w *wizard) View(a *App) string {
	val := func(s, empty string) string {
		if s == "" {
			return sDim.Render(empty)
		}
		return sYellow.Render(s)
	}
	tgt := ""
	if w.marker != nil {
		tgt = fmt.Sprintf("%s  (%s)", w.marker.Label, w.root)
	}
	modeDesc := map[string]string{
		config.ModeMirror:   "mirror   · one exact copy; deleted/changed files go to a trash folder",
		config.ModeSnapshot: "snapshot · dated full copies, unchanged files hard-linked (cheap)",
	}[w.mode]
	keepDesc := fmt.Sprintf("%d %s", w.keep, map[string]string{config.ModeMirror: "trash generations", config.ModeSnapshot: "snapshots"}[w.mode])
	name := w.name.View()
	if !w.editing {
		name = val(w.name.Value(), "(name)")
	}
	fields := []struct{ label, value string }{
		{"SOURCE", val(w.source, "(choose folder)")},
		{"TARGET", val(tgt, "(choose drive)")},
		{"MODE", sAccent.Render(modeDesc)},
		{"KEEP", sAccent.Render(keepDesc)},
		{"NAME", name},
	}
	var lines []string
	for i, f := range fields {
		marker := "  "
		lbl := sPurple.Render(fmt.Sprintf("%-7s", f.label))
		if i == w.field {
			marker = sTitle.Render("▶ ")
			lbl = sTitle.Render(fmt.Sprintf("%-7s", f.label))
		}
		lines = append(lines, marker+lbl+" "+f.value)
	}
	btn := "  ▸ CREATE & SCAN  "
	if w.field == wfCreate {
		lines = append(lines, "", "  "+sSel.Render(btn)+" "+cursorBlink(a.frame))
	} else {
		lines = append(lines, "", "  "+sAccent.Render(btn))
	}
	if e := w.validate(a); e != "" {
		lines = append(lines, "", sDim.Render("  · "+e))
	}
	lines = append(lines, "", sDim.Render("  The first backup is always interactive: you'll review big files and"),
		sDim.Render("  caches before anything is copied. After that it can run on schedule."))
	return sBoxHot.Width(min(a.bodyWidth()-2, 96)).Render(strings.Join(lines, "\n"))
}
