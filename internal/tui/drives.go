package tui

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/local/backuper/internal/config"
	"github.com/local/backuper/internal/target"
)

type driveMode int

const (
	dmList driveMode = iota
	dmLabel
	dmFS
	dmFmtLabel
	dmConfirm
	dmWinLetter
	dmForget
)

type pickFn func(a *App, root string, m *target.Marker) tea.Cmd

type drives struct {
	locs   []target.Location
	disks  []target.Disk
	links  map[string]bool
	cursor int
	mode   driveMode
	input  textinput.Model

	initPath string // location/folder being initialised
	fmtDisk  target.Disk
	fsCursor int
	fmtLabel string
	script   string
	mountAt  string

	onPick pickFn // non-nil when choosing a target for a job
}

type sudoDoneMsg struct {
	err  error
	then func(a *App) tea.Cmd
}

// runSudo hands the terminal to a root shell script so sudo can prompt, and
// waits for ENTER afterwards so its output can be read.
func runSudo(script string, then func(a *App) tea.Cmd) tea.Cmd {
	wrap := `sudo sh -c "$1"; rc=$?; echo
if [ $rc = 0 ]; then echo ">>> done"; else echo ">>> FAILED (exit $rc)"; fi
printf "press ENTER to return to backuper "; read _; exit $rc`
	c := exec.Command("sh", "-c", wrap, "sh", script)
	return tea.ExecProcess(c, func(err error) tea.Msg { return sudoDoneMsg{err: err, then: then} })
}

func openDrives(a *App, onPick pickFn) tea.Cmd {
	d := &drives{onPick: onPick}
	d.input = textinput.New()
	d.input.PromptStyle = sTitle
	d.input.TextStyle = sYellow
	d.refresh(a)
	a.push(d)
	return nil
}

func (d *drives) refresh(a *App) {
	d.locs = target.Locations()
	seen := map[string]bool{}
	for _, l := range d.locs {
		seen[l.Path] = true
	}
	for _, p := range a.cfg.Settings.TargetFolders {
		if l, ok := target.Folder(p); ok && !seen[p] {
			d.locs = append(d.locs, l)
		}
	}
	d.disks, _ = target.Disks()
	d.links = map[string]bool{}
	for _, l := range d.locs {
		if l.Marker != nil {
			d.links[l.Path] = target.SupportsHardlinks(l.Path)
		}
	}
	if d.cursor >= d.rows() {
		d.cursor = 0
	}
}

func (d *drives) isMountRoot(p string) bool {
	for _, l := range target.Locations() {
		if l.Path == p {
			return true
		}
	}
	return false
}

func (d *drives) rows() int { return len(d.locs) + len(d.disks) }

func (d *drives) Title() string {
	if d.onPick != nil {
		return "choose a backup target"
	}
	return "drives"
}

func (d *drives) Help() [][2]string {
	switch d.mode {
	case dmList:
		h := [][2]string{{"↑↓", "move"}, {"ENTER", "use/prepare"}, {"I", "relabel"}, {"U", "unmark"}, {"F", "folder as target"}}
		if target.IsWSL() {
			h = append(h, [2]string{"W", "mount win drive"})
		}
		return append(h, [2]string{"R", "rescan"}, [2]string{"ESC", "back"})
	case dmFS:
		return [][2]string{{"↑↓", "choose"}, {"ENTER", "next"}, {"ESC", "cancel"}}
	case dmForget:
		return [][2]string{{"Y", "unmark"}, {"N", "keep"}}
	default:
		return [][2]string{{"ENTER", "confirm"}, {"ESC", "cancel"}}
	}
}

func (d *drives) prompt(mode driveMode, label, value string) tea.Cmd {
	d.mode = mode
	d.input.Prompt = label + " ▸ "
	d.input.SetValue(value)
	d.input.CursorEnd()
	return d.input.Focus()
}

func (d *drives) startInit(a *App, path string, current *target.Marker) tea.Cmd {
	d.initPath = path
	def := ""
	if current != nil {
		def = current.Label
	} else {
		def = strings.ToUpper(strings.TrimPrefix(filepath.Base(path), "backuper-"))
		if path == "/" || len(def) > 11 || def == "" {
			def = "BACKUP"
		}
	}
	return d.prompt(dmLabel, "label for "+path, def)
}

func (d *drives) Update(a *App, msg tea.Msg) tea.Cmd {
	if m, ok := msg.(sudoDoneMsg); ok {
		d.refresh(a)
		if m.err != nil {
			a.flash("command failed: " + m.err.Error())
			return nil
		}
		if m.then != nil {
			return m.then(a)
		}
		return nil
	}
	k, ok := msg.(tea.KeyMsg)
	if !ok {
		return nil
	}
	if d.mode != dmList {
		return d.updateMode(a, k)
	}
	n := d.rows()
	switch k.String() {
	case "up", "k":
		if n > 0 {
			d.cursor = (d.cursor + n - 1) % n
		}
	case "down", "j":
		if n > 0 {
			d.cursor = (d.cursor + 1) % n
		}
	case "r", "R":
		d.refresh(a)
		a.flash("drives rescanned")
	case "esc", "q":
		a.pop()
	case "w", "W":
		if target.IsWSL() {
			return d.prompt(dmWinLetter, "Windows drive letter", "")
		}
	case "f", "F":
		start := ""
		if d.cursor < len(d.locs) {
			start = d.locs[d.cursor].Path
		}
		a.push(newDirPicker("folder to use as a target", start, func(a *App, dir string) tea.Cmd {
			m, _ := target.ReadMarker(dir)
			return d.startInit(a, dir, m)
		}))
	case "u", "U":
		if d.cursor < len(d.locs) && d.locs[d.cursor].Marker != nil {
			id := d.locs[d.cursor].Marker.ID
			for _, j := range a.cfg.Jobs {
				if j.TargetID == id {
					a.flash("job " + j.Name + " uses this target - delete that job first")
					return nil
				}
			}
			d.mode = dmForget
		} else {
			a.flash("not a target")
		}
	case "i", "I":
		if d.cursor < len(d.locs) {
			l := d.locs[d.cursor]
			return d.startInit(a, l.Path, l.Marker)
		}
	case "enter":
		if n == 0 {
			return nil
		}
		if d.cursor < len(d.locs) {
			l := d.locs[d.cursor]
			switch {
			case l.Marker != nil && d.onPick != nil:
				a.pop()
				return d.onPick(a, l.Path, l.Marker)
			case l.Marker != nil:
				a.pop()
				return startWizardWithTarget(a, l.Path, l.Marker)
			case l.System:
				a.flash("system drive: press F to pick a folder on it instead")
			default:
				return d.startInit(a, l.Path, nil)
			}
			return nil
		}
		disk := d.disks[d.cursor-len(d.locs)]
		if !disk.Formattable {
			a.flash(fmt.Sprintf("%s can't be formatted: %s", disk.Path, disk.Why))
			return nil
		}
		d.fmtDisk, d.fsCursor, d.mode = disk, 0, dmFS
	}
	return nil
}

var fsChoices = []struct{ fs, desc string }{
	{"ext4", "Linux native · snapshots with hard links · fastest"},
	{"exfat", "readable on Windows & Mac · mirror mode only"},
}

func (d *drives) updateMode(a *App, k tea.KeyMsg) tea.Cmd {
	if d.mode == dmForget {
		d.mode = dmList
		if k.String() != "y" && k.String() != "Y" {
			return nil
		}
		l := d.locs[d.cursor]
		if err := target.Forget(l.Path); err != nil {
			a.flash("unmark failed: " + err.Error())
			return nil
		}
		a.save(func(c *config.Config) error {
			out := c.Settings.TargetFolders[:0]
			for _, p := range c.Settings.TargetFolders {
				if p != l.Path {
					out = append(out, p)
				}
			}
			c.Settings.TargetFolders = out
			return nil
		})
		d.refresh(a)
		a.flash(fmt.Sprintf("%s is no longer a target (its files were not touched)", l.Path))
		return nil
	}
	if k.String() == "esc" {
		d.mode = dmList
		d.input.Blur()
		return nil
	}
	if d.mode == dmFS {
		switch k.String() {
		case "up", "k", "down", "j":
			d.fsCursor = 1 - d.fsCursor
		case "enter":
			if !target.HaveMkfs(fsChoices[d.fsCursor].fs) {
				a.flash("mkfs." + fsChoices[d.fsCursor].fs + " not installed (apt install exfatprogs / e2fsprogs)")
				return nil
			}
			return d.prompt(dmFmtLabel, "volume label", "BACKUP")
		}
		return nil
	}
	if k.String() != "enter" {
		var cmd tea.Cmd
		d.input, cmd = d.input.Update(k)
		return cmd
	}
	val := strings.TrimSpace(d.input.Value())
	switch d.mode {
	case dmLabel:
		if val == "" {
			return nil
		}
		m, err := target.Init(d.initPath, val)
		d.mode = dmList
		d.input.Blur()
		if err != nil {
			a.flash("init failed: " + err.Error())
			return nil
		}
		if !d.isMountRoot(d.initPath) {
			path := d.initPath
			a.save(func(c *config.Config) error { c.RememberTarget(path); return nil })
		}
		d.refresh(a)
		a.flash(fmt.Sprintf("✔ %s is now backup target %q", d.initPath, m.Label))
		if d.onPick != nil {
			a.pop()
			return d.onPick(a, d.initPath, m)
		}
	case dmFmtLabel:
		if !target.ValidLabel(val) {
			a.flash("label: 1-11 letters, digits, _ or -")
			return nil
		}
		script, mp, err := target.FormatScript(d.fmtDisk, fsChoices[d.fsCursor].fs, val)
		if err != nil {
			a.flash(err.Error())
			d.mode = dmList
			return nil
		}
		d.fmtLabel, d.script, d.mountAt = val, script, mp
		return d.prompt(dmConfirm, "type "+d.fmtDisk.Name+" to ERASE it", "")
	case dmConfirm:
		if val != d.fmtDisk.Name {
			a.flash("confirmation did not match - nothing was changed")
			d.mode = dmList
			d.input.Blur()
			return nil
		}
		d.mode = dmList
		d.input.Blur()
		mp, label := d.mountAt, d.fmtLabel
		return runSudo(d.script, func(a *App) tea.Cmd {
			m, err := target.Init(mp, label)
			if err != nil {
				a.flash("formatted, but init failed: " + err.Error())
				return nil
			}
			d.refresh(a)
			a.flash(fmt.Sprintf("✔ formatted and mounted at %s as %q", mp, label))
			if d.onPick != nil {
				a.pop()
				return d.onPick(a, mp, m)
			}
			return nil
		})
	case dmWinLetter:
		d.mode = dmList
		d.input.Blur()
		letter := strings.ToLower(strings.TrimSuffix(val, ":"))
		if len(letter) != 1 || letter[0] < 'a' || letter[0] > 'z' {
			a.flash("enter a single drive letter, e.g. E")
			return nil
		}
		mp := "/mnt/" + letter
		script := fmt.Sprintf("mkdir -p %s && mount -t drvfs %s: %s -o uid=%d,gid=%d,metadata", mp, strings.ToUpper(letter), mp, uid(), gid())
		return runSudo(script, func(a *App) tea.Cmd {
			d.refresh(a)
			a.flash("mounted " + strings.ToUpper(letter) + ": at " + mp)
			return nil
		})
	}
	return nil
}

func (d *drives) View(a *App) string {
	w := min(a.bodyWidth()-4, 100)
	var lines []string
	lines = append(lines, sTitle.Render("MOUNTED LOCATIONS"))
	if len(d.locs) == 0 {
		lines = append(lines, sDim.Render("  none found"))
	}
	for i, l := range d.locs {
		frac := 0.0
		if l.Total > 0 {
			frac = 1 - float64(l.Free)/float64(l.Total)
		}
		status := sDim.Render("unprepared")
		switch {
		case l.Marker != nil:
			status = badge("TARGET "+l.Marker.Label, cGreen)
		case l.System:
			status = badge("SYSTEM", cOrange)
		}
		row := fmt.Sprintf("%-16s %-8s %10s ", truncLeft(l.Path, 16), l.FSType, human(int64(l.Total)))
		line := row + sizeBar(frac, 10) + fmt.Sprintf(" %10s free  ", human(int64(l.Free))) + status
		lines = append(lines, d.row(i, line))
	}
	lines = append(lines, "", sTitle.Render("PHYSICAL DISKS")+sDim.Render("  (format a drive as a dedicated backup volume)"))
	if len(d.disks) == 0 {
		lines = append(lines, sDim.Render("  none visible"))
	}
	for i, dk := range d.disks {
		name := strings.Repeat("  ", dk.Depth) + dk.Name
		info := fmt.Sprintf("%-12s %-5s %10s %-6s %-14s", name, dk.Type, human(int64(dk.Size)), dk.FSType, truncRight(dk.Model, 14))
		var tag string
		switch {
		case dk.Formattable && dk.External():
			tag = badge("EXTERNAL", cCyan)
		case dk.Formattable:
			tag = badge("FORMATTABLE", cYellow)
		default:
			tag = sDim.Render(dk.Why)
		}
		lines = append(lines, d.row(len(d.locs)+i, info+" "+tag))
	}
	body := sBox.Width(w).Render(strings.Join(lines, "\n"))
	return lipgloss.JoinVertical(lipgloss.Left, body, d.detail(a, w))
}

func (d *drives) row(i int, s string) string {
	if i == d.cursor && d.mode == dmList {
		return sSel.Render("▶") + " " + s
	}
	return "  " + s
}

func (d *drives) detail(a *App, w int) string {
	switch d.mode {
	case dmLabel, dmWinLetter, dmFmtLabel:
		return sBoxHot.Width(w).Render(d.input.View())
	case dmFS:
		var l []string
		l = append(l, sWarn.Render(fmt.Sprintf("FORMAT %s  (%s, %s)", d.fmtDisk.Path, human(int64(d.fmtDisk.Size)), d.fmtDisk.Model)), "")
		for i, c := range fsChoices {
			s := fmt.Sprintf(" %-6s %s ", c.fs, c.desc)
			if !target.HaveMkfs(c.fs) {
				s += "(not installed)"
			}
			if i == d.fsCursor {
				l = append(l, sSel.Render("▶"+s))
			} else {
				l = append(l, sAccent.Render(" "+s))
			}
		}
		return sBoxHot.Width(w).Render(strings.Join(l, "\n"))
	case dmForget:
		l := d.locs[d.cursor]
		return sBoxHot.Width(w).Render(sWarn.Render(fmt.Sprintf("Unmark %s (%s) as a backup target?", l.Path, l.Marker.Label)) + "\n" +
			sDim.Render("Only the .backuper marker is removed; no backup data is deleted.") + "\n" + sText.Render("[y/N]"))
	case dmConfirm:
		warn := sErr.Render(fmt.Sprintf("⚠ ALL DATA ON %s (%s %s) WILL BE DESTROYED", d.fmtDisk.Path, human(int64(d.fmtDisk.Size)), d.fmtDisk.Model))
		return sBoxHot.BorderForeground(cRed).Width(w).Render(warn + "\n" + sDim.Render("will run as root:") + "\n" +
			sYellow.Render(strings.TrimSpace(d.script)) + "\n\n" + d.input.View())
	}
	var tips []string
	if d.cursor < len(d.locs) && len(d.locs) > 0 {
		l := d.locs[d.cursor]
		if l.Marker != nil {
			snap := sOK.Render("yes")
			if !d.links[l.Path] {
				snap = sWarn.Render("no (mirror mode only)")
			}
			tips = append(tips, fmt.Sprintf("target %s · id %s · prepared %s", sYellow.Render(l.Marker.Label), l.Marker.ID, l.Marker.Created.Format("2006-01-02")),
				"snapshot support (hard links): "+snap,
				sOK.Render("NEXT ▸ ")+sText.Render("press ENTER to create a backup job that saves to this target"))
			if outer, om := target.Enclosing(l.Path); outer != "" {
				tips = append(tips, sWarn.Render(fmt.Sprintf("⚠ nested inside target %q (%s) - press U to unmark one of them", om.Label, outer)))
			}
		} else {
			tips = append(tips, "ENTER marks this drive as a backup target (writes a small .backuper/ folder, erases nothing).")
		}
	} else if len(d.disks) > 0 {
		dk := d.disks[d.cursor-len(d.locs)]
		tips = append(tips, fmt.Sprintf("%s · %s · removable=%v · bus=%s", dk.Path, human(int64(dk.Size)), dk.External(), dk.Tran))
	}
	if target.IsWSL() {
		tips = append(tips, sDim.Render("WSL: USB drives appear as /mnt/<letter> (press W if one is missing). To format as ext4,"),
			sDim.Render("attach it from an admin PowerShell: wsl --mount \\\\.\\PHYSICALDRIVEn --bare, then press R."))
	}
	return sBox.Width(w).Render(strings.Join(tips, "\n"))
}
