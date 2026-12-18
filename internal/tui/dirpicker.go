package tui

import (
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/local/backuper/internal/target"
)

// dirPicker browses directories. Row 0 selects the current directory.
type dirPicker struct {
	title   string
	cwd     string
	entries []string
	cursor  int
	hidden  bool
	err     string
	typing  bool
	input   textinput.Model
	onPick  func(a *App, dir string) tea.Cmd
}

func newDirPicker(title, start string, onPick func(a *App, dir string) tea.Cmd) *dirPicker {
	if start == "" {
		start, _ = os.UserHomeDir()
	}
	ti := textinput.New()
	ti.Prompt = "path ▸ "
	ti.PromptStyle = sTitle
	ti.TextStyle = sYellow
	d := &dirPicker{title: title, onPick: onPick, input: ti}
	d.cd(start)
	return d
}

// windowsHome guesses C:\Users\<name> inside WSL.
func windowsHome() string {
	if !target.IsWSL() {
		return ""
	}
	if out, err := exec.Command("cmd.exe", "/c", "echo %USERPROFILE%").Output(); err == nil {
		p := strings.TrimSpace(string(out))
		if len(p) > 2 && p[1] == ':' {
			return "/mnt/" + strings.ToLower(p[:1]) + filepath.ToSlash(p[2:])
		}
	}
	return ""
}

func (d *dirPicker) cd(dir string) {
	dir = filepath.Clean(dir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		d.err = err.Error()
		return
	}
	d.err = ""
	prev := d.cwd
	d.cwd = dir
	d.entries = d.entries[:0]
	for _, e := range entries {
		if !d.hidden && strings.HasPrefix(e.Name(), ".") {
			continue
		}
		isDir := e.IsDir()
		if e.Type()&os.ModeSymlink != 0 {
			if st, err := os.Stat(filepath.Join(dir, e.Name())); err == nil && st.IsDir() {
				isDir = true
			}
		}
		if isDir {
			d.entries = append(d.entries, e.Name())
		}
	}
	sort.Slice(d.entries, func(i, j int) bool { return strings.ToLower(d.entries[i]) < strings.ToLower(d.entries[j]) })
	d.cursor = 0
	// Coming back up: land on the folder we just left.
	if filepath.Dir(prev) == dir {
		for i, e := range d.entries {
			if e == filepath.Base(prev) {
				d.cursor = i + 1
			}
		}
	}
}

func (d *dirPicker) Title() string { return d.title }

func (d *dirPicker) Help() [][2]string {
	if d.typing {
		return [][2]string{{"ENTER", "go"}, {"ESC", "cancel"}}
	}
	return [][2]string{{"↑↓", "move"}, {"→/ENTER", "open"}, {"←", "up"}, {"SPACE", "choose"}, {"~", "home"}, {"W", "win home"}, {"/", "type path"}, {".", "hidden"}, {"ESC", "back"}}
}

func (d *dirPicker) Update(a *App, msg tea.Msg) tea.Cmd {
	k, ok := msg.(tea.KeyMsg)
	if !ok {
		return nil
	}
	if d.typing {
		switch k.String() {
		case "enter":
			d.typing = false
			p := d.input.Value()
			if strings.HasPrefix(p, "~") {
				home, _ := os.UserHomeDir()
				p = home + p[1:]
			}
			d.cd(p)
			return nil
		case "esc":
			d.typing = false
			return nil
		}
		var cmd tea.Cmd
		d.input, cmd = d.input.Update(msg)
		return cmd
	}
	n := len(d.entries) + 1
	page := a.bodyHeight() - 6
	switch k.String() {
	case "up", "k":
		d.cursor = (d.cursor + n - 1) % n
	case "down", "j":
		d.cursor = (d.cursor + 1) % n
	case "pgup":
		d.cursor = max(0, d.cursor-page)
	case "pgdown":
		d.cursor = min(n-1, d.cursor+page)
	case "home", "g":
		d.cursor = 0
	case "end", "G":
		d.cursor = n - 1
	case "right", "l", "enter":
		if d.cursor == 0 {
			if k.String() == "enter" {
				return d.pick(a, d.cwd)
			}
			return nil
		}
		d.cd(filepath.Join(d.cwd, d.entries[d.cursor-1]))
	case "left", "h", "backspace":
		d.cd(filepath.Dir(d.cwd))
	case " ", "s":
		if d.cursor == 0 {
			return d.pick(a, d.cwd)
		}
		return d.pick(a, filepath.Join(d.cwd, d.entries[d.cursor-1]))
	case "~":
		home, _ := os.UserHomeDir()
		d.cd(home)
	case "w", "W":
		if h := windowsHome(); h != "" {
			d.cd(h)
		} else {
			a.flash("no Windows home found (not WSL?)")
		}
	case "/":
		d.typing = true
		d.input.SetValue(d.cwd + "/")
		d.input.CursorEnd()
		return d.input.Focus()
	case ".":
		d.hidden = !d.hidden
		d.cd(d.cwd)
	case "esc", "q":
		a.pop()
	}
	return nil
}

func (d *dirPicker) pick(a *App, dir string) tea.Cmd {
	a.pop()
	return d.onPick(a, dir)
}

func (d *dirPicker) View(a *App) string {
	var b strings.Builder
	b.WriteString(sDim.Render("location ") + sYellow.Render(d.cwd) + "\n")
	if d.typing {
		b.WriteString(d.input.View() + "\n")
	} else if d.err != "" {
		b.WriteString(sErr.Render("✘ "+d.err) + "\n")
	} else {
		b.WriteString("\n")
	}
	rows := []string{"✔ choose this folder"}
	for _, e := range d.entries {
		rows = append(rows, "▸ "+e+"/")
	}
	h := a.bodyHeight() - 6
	start, end := window(len(rows), d.cursor, h)
	var lines []string
	for i := start; i < end; i++ {
		r := truncRight(rows[i], a.bodyWidth()-8)
		switch {
		case i == d.cursor:
			lines = append(lines, sSel.Render(" "+r+" "))
		case i == 0:
			lines = append(lines, sOK.Render(" "+r))
		default:
			lines = append(lines, sAccent.Render(" "+r))
		}
	}
	if len(d.entries) == 0 {
		lines = append(lines, sDim.Render("  (no subfolders)"))
	}
	b.WriteString(sBox.Width(min(a.bodyWidth()-2, 90)).Render(strings.Join(lines, "\n")))
	return b.String()
}
