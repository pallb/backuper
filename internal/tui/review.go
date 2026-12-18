package tui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/local/backuper/internal/config"
	"github.com/local/backuper/internal/engine"
	"github.com/local/backuper/internal/scan"
	"github.com/local/backuper/internal/target"
)

// ── scanning ───────────────────────────────────────────────────────────────

type scanProgMsg scan.Progress
type scanDoneMsg struct {
	res *scan.Result
	err error
}

type scanScreen struct {
	job         *config.Job
	forceReview bool
	big         int64
	ch          chan tea.Msg
	cancel      context.CancelFunc
	prog        scan.Progress
	began       time.Time
}

func newScan(a *App, job *config.Job, forceReview bool) *scanScreen {
	return &scanScreen{job: job, forceReview: forceReview, big: a.cfg.Settings.BigFileMB << 20}
}

func (s *scanScreen) start() tea.Cmd {
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel, s.ch, s.began = cancel, make(chan tea.Msg, 1), time.Now()
	job := s.job
	go func() {
		res, err := scan.Scan(ctx, job.Source, s.big, job.Excludes, func(p scan.Progress) {
			select {
			case s.ch <- scanProgMsg(p):
			default:
			}
		})
		s.ch <- scanDoneMsg{res, err}
	}()
	return s.listen()
}

func (s *scanScreen) listen() tea.Cmd { ch := s.ch; return func() tea.Msg { return <-ch } }

func (s *scanScreen) Title() string     { return "scanning " + s.job.Name }
func (s *scanScreen) Help() [][2]string { return [][2]string{{"ESC", "abort"}} }

func (s *scanScreen) Update(a *App, msg tea.Msg) tea.Cmd {
	switch m := msg.(type) {
	case scanProgMsg:
		s.prog = scan.Progress(m)
		return s.listen()
	case scanDoneMsg:
		if m.err != nil {
			a.flash("scan failed: " + m.err.Error())
			a.pop()
			return nil
		}
		if !s.forceReview && s.job.Ready && len(engine.Undecided(s.job, m.res)) == 0 {
			a.replace(newRun(a, s.job))
			return a.top().(*runScreen).start(a)
		}
		a.replace(newReview(a, s.job, m.res))
	case tea.KeyMsg:
		if m.String() == "esc" || m.String() == "q" {
			s.cancel()
			a.pop()
		}
	}
	return nil
}

func (s *scanScreen) View(a *App) string {
	radar := []string{"[■□□□□□□□]", "[□■□□□□□□]", "[□□■□□□□□]", "[□□□■□□□□]", "[□□□□■□□□]", "[□□□□□■□□]", "[□□□□□□■□]", "[□□□□□□□■]"}
	f := a.frame % 14
	if f >= 8 {
		f = 14 - f
	}
	lines := []string{
		spinner(a.frame) + " " + sTitle.Render("SCANNING ") + sYellow.Render(s.job.Source) + " " + sAccent.Render(radar[f]),
		"",
		fmt.Sprintf("%s %s   %s %s   %s %s",
			sDim.Render("files"), sAccent.Render(fmt.Sprintf("%d", s.prog.Files)),
			sDim.Render("size"), sAccent.Render(human(s.prog.Bytes)),
			sDim.Render("elapsed"), sAccent.Render(time.Since(s.began).Round(time.Second).String())),
		sDim.Render(truncLeft(s.prog.Current, a.bodyWidth()-6)),
		"",
		dataStream(min(a.bodyWidth()-6, 80), a.frame),
		sDim.Render(fmt.Sprintf("flagging files ≥ %s and cache/scratch folders", human(s.big))),
	}
	return sBoxHot.Width(min(a.bodyWidth()-2, 96)).Render(strings.Join(lines, "\n"))
}

// ── review ─────────────────────────────────────────────────────────────────

type rrow struct {
	rule     string // non-empty: a name rule like "node_modules/" or "*.iso"
	ruleSize int64
	f        scan.Finding
	wasEx    bool // excluded before this review (counted in ExcludedSize)
	exclude  bool
	isNew    bool
	covered  bool // swallowed by a rule added during this review
}

func (r *rrow) size() int64 {
	if r.rule != "" {
		return r.ruleSize
	}
	return r.f.Size
}

type review struct {
	job    *config.Job
	res    *scan.Result
	rows   []*rrow
	cursor int
	free   int64
	root   string
	maxSz  int64
}

func newReview(a *App, job *config.Job, res *scan.Result) *review {
	r := &review{job: job, res: res, free: -1}
	if root, err := engine.Locate(job); err == nil {
		r.root = root
		_, free := target.Usage(root)
		r.free = int64(free)
	}
	for _, e := range job.Excludes {
		if !strings.HasPrefix(e, "/") {
			r.rows = append(r.rows, &rrow{rule: e, ruleSize: res.RuleTotals[e], wasEx: true, exclude: true})
		}
	}
	approved := map[string]bool{}
	for _, p := range job.Approved {
		approved[p] = true
	}
	for _, f := range res.Findings {
		row := &rrow{f: f}
		switch {
		case strings.HasPrefix(f.Reason, "excluded"):
			row.wasEx, row.exclude = true, true
		case approved[f.Rel]:
		default:
			row.isNew = true
			row.exclude = f.Dir // suggest skipping caches; keep big files
		}
		r.rows = append(r.rows, row)
	}
	for _, row := range r.rows {
		r.maxSz = max(r.maxSz, row.size())
	}
	return r
}

func (r *review) visible() []*rrow {
	var out []*rrow
	for _, row := range r.rows {
		if !row.covered {
			out = append(out, row)
		}
	}
	return out
}

// totals returns what the backup will hold and what is skipped.
func (r *review) totals() (keep, skip int64) {
	keep, skip = r.res.TotalSize, r.res.ExcludedSize
	for _, row := range r.rows {
		ex := row.exclude || row.covered
		switch {
		case row.wasEx && !ex:
			keep, skip = keep+row.size(), skip-row.size()
		case !row.wasEx && ex && row.rule == "":
			keep, skip = keep-row.size(), skip+row.size()
		}
	}
	return
}

func (r *review) Title() string { return "review: " + r.job.Name }

func (r *review) Help() [][2]string {
	return [][2]string{{"↑↓", "move"}, {"SPACE", "keep/skip"}, {"N", "skip all like this"}, {"K", "keep all"}, {"ENTER", "save & back up"}, {"W", "save only"}, {"ESC", "discard"}}
}

func (r *review) Update(a *App, msg tea.Msg) tea.Cmd {
	k, ok := msg.(tea.KeyMsg)
	if !ok {
		return nil
	}
	vis := r.visible()
	n := len(vis)
	switch k.String() {
	case "up", "k":
		if n > 0 {
			r.cursor = (r.cursor + n - 1) % n
		}
	case "down", "j":
		if n > 0 {
			r.cursor = (r.cursor + 1) % n
		}
	case "pgup":
		r.cursor = max(0, r.cursor-10)
	case "pgdown":
		r.cursor = max(0, min(n-1, r.cursor+10))
	case " ", "x":
		if n > 0 {
			vis[r.cursor].exclude = !vis[r.cursor].exclude
		}
	case "K":
		for _, row := range r.rows {
			if row.rule == "" {
				row.exclude = false
			}
		}
	case "n", "N":
		if n > 0 && vis[r.cursor].rule == "" {
			r.addRule(a, vis[r.cursor].f)
		}
	case "esc", "q":
		a.pop()
	case "w", "W":
		r.save(a)
		a.flash("preferences saved")
		a.pop()
	case "enter":
		r.save(a)
		job := a.cfg.Job(r.job.Name)
		a.replace(newRun(a, job))
		return a.top().(*runScreen).start(a)
	}
	return nil
}

func (r *review) addRule(a *App, f scan.Finding) {
	var rule string
	if f.Dir {
		rule = filepath.Base(f.Rel) + "/"
	} else if ext := filepath.Ext(f.Rel); ext != "" && len(ext) <= 8 {
		rule = "*" + ext
	} else {
		a.flash("no extension to build a rule from; use SPACE")
		return
	}
	for _, row := range r.rows {
		if row.rule == rule {
			row.exclude = true
			return
		}
	}
	m := scan.NewMatcher([]string{rule})
	nr := &rrow{rule: rule, exclude: true}
	for _, row := range r.rows {
		if row.rule == "" && !row.covered {
			if ok, _ := m.Match(row.f.Rel, row.f.Dir); ok {
				row.covered = true
				nr.ruleSize += row.f.Size
			}
		}
	}
	// Rules go first in the list.
	r.rows = append([]*rrow{nr}, r.rows...)
	r.cursor = 0
	a.flash(fmt.Sprintf("rule %q: skipped everywhere in this job (also future matches)", rule))
}

func (r *review) save(a *App) {
	var ex, ap []string
	for _, row := range r.rows {
		switch {
		case row.covered:
		case row.rule != "":
			if row.exclude {
				ex = append(ex, row.rule)
			}
		case row.exclude:
			ex = append(ex, row.f.Pattern())
		default:
			ap = append(ap, row.f.Rel)
		}
	}
	a.save(func(c *config.Config) error {
		j := c.Job(r.job.Name)
		if j == nil {
			return fmt.Errorf("job %q vanished", r.job.Name)
		}
		j.Excludes, j.Approved, j.Pending = ex, ap, nil
		return nil
	})
}

func (r *review) View(a *App) string {
	w := min(a.bodyWidth()-4, 110)
	keep, skip := r.totals()
	free := sDim.Render("target not connected")
	if r.free >= 0 {
		free = sAccent.Render(human(r.free)) + sDim.Render(" free on "+r.job.TargetLabel)
		if r.job.LastRun.IsZero() && keep > r.free {
			free += " " + badge("WON'T FIT", cRed)
		}
	}
	head := fmt.Sprintf("%s %s %s   %s %s   %s",
		sDim.Render("backing up"), sOK.Render(human(keep)), sDim.Render(fmt.Sprintf("(%d files)", r.res.TotalFiles)),
		sDim.Render("skipping"), sWarn.Render(human(skip)), free)
	vis := r.visible()
	var lines []string
	if len(vis) == 0 {
		lines = append(lines, sOK.Render("Nothing flagged - no files over the size limit and no cache folders."),
			sDim.Render("Press ENTER to back up everything."))
	}
	h := a.bodyHeight() - 7
	start, end := window(len(vis), r.cursor, h)
	pathW := max(16, w-76)
	for i := start; i < end; i++ {
		row := vis[i]
		state := badge("✔ KEEP", cGreen)
		if row.exclude {
			state = badge("✘ SKIP", cRed)
		}
		tag := "     "
		if row.isNew {
			tag = sYellow.Render(" NEW ")
		}
		var name, why string
		if row.rule != "" {
			name = sPurple.Render("rule  " + row.rule)
			why = "any match, anywhere"
		} else {
			p := row.f.Rel
			if row.f.Dir {
				p += "/"
			}
			name = sText.Render(truncLeft(p, pathW))
			why = row.f.Reason
			if row.f.Dir {
				why += fmt.Sprintf(", %d files", row.f.Files)
			}
		}
		frac := 0.0
		if r.maxSz > 0 {
			frac = float64(row.size()) / float64(r.maxSz)
		}
		line := fmt.Sprintf("%s%s %9s %s %s", state, tag, human(row.size()), sizeBar(frac, 8), padRight(name, pathW+1)) + sDim.Render(truncRight(why, 30))
		if i == r.cursor {
			line = sTitle.Render("▶ ") + line
		} else {
			line = "  " + line
		}
		lines = append(lines, line)
	}
	if len(vis) > h {
		lines = append(lines, sDim.Render(fmt.Sprintf("  … %d/%d", r.cursor+1, len(vis))))
	}
	return lipgloss.JoinVertical(lipgloss.Left, sBox.Width(w).Render(head), sBoxHot.Width(w).Render(strings.Join(lines, "\n")))
}
