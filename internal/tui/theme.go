package tui

import (
	"fmt"
	"math"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// Neon synthwave palette.
var (
	cPink   = lipgloss.Color("#FF2E97")
	cCyan   = lipgloss.Color("#00F0FF")
	cPurple = lipgloss.Color("#B967FF")
	cYellow = lipgloss.Color("#FFE45E")
	cGreen  = lipgloss.Color("#39FF14")
	cOrange = lipgloss.Color("#FF9E3D")
	cRed    = lipgloss.Color("#FF3B3B")
	cDim    = lipgloss.Color("#7A6A9E")
	cText   = lipgloss.Color("#E6E6FA")
	cDeep   = lipgloss.Color("#2B1B47")
)

var (
	sTitle  = lipgloss.NewStyle().Foreground(cPink).Bold(true)
	sAccent = lipgloss.NewStyle().Foreground(cCyan)
	sDim    = lipgloss.NewStyle().Foreground(cDim)
	sText   = lipgloss.NewStyle().Foreground(cText)
	sWarn   = lipgloss.NewStyle().Foreground(cOrange).Bold(true)
	sErr    = lipgloss.NewStyle().Foreground(cRed).Bold(true)
	sOK     = lipgloss.NewStyle().Foreground(cGreen).Bold(true)
	sYellow = lipgloss.NewStyle().Foreground(cYellow)
	sPurple = lipgloss.NewStyle().Foreground(cPurple)
	sSel    = lipgloss.NewStyle().Foreground(lipgloss.Color("#0D0221")).Background(cPink).Bold(true)
	sKey    = lipgloss.NewStyle().Foreground(lipgloss.Color("#0D0221")).Background(cCyan).Bold(true).Padding(0, 1)
	sKeyLbl = lipgloss.NewStyle().Foreground(cCyan)
	sBox    = lipgloss.NewStyle().Border(lipgloss.DoubleBorder()).BorderForeground(cPurple).Padding(0, 1)
	sBoxHot = sBox.BorderForeground(cPink)
)

func badge(text string, c lipgloss.Color) string {
	return lipgloss.NewStyle().Foreground(lipgloss.Color("#0D0221")).Background(c).Bold(true).Padding(0, 1).Render(text)
}

var bannerArt = []string{
	`██████╗  █████╗  ██████╗██╗  ██╗██╗   ██╗██████╗ ███████╗██████╗ `,
	`██╔══██╗██╔══██╗██╔════╝██║ ██╔╝██║   ██║██╔══██╗██╔════╝██╔══██╗`,
	`██████╔╝███████║██║     █████╔╝ ██║   ██║██████╔╝█████╗  ██████╔╝`,
	`██╔══██╗██╔══██║██║     ██╔═██╗ ██║   ██║██╔═══╝ ██╔══╝  ██╔══██╗`,
	`██████╔╝██║  ██║╚██████╗██║  ██╗╚██████╔╝██║     ███████╗██║  ██║`,
	`╚═════╝ ╚═╝  ╚═╝ ╚═════╝╚═╝  ╚═╝ ╚═════╝ ╚═╝     ╚══════╝╚═╝  ╚═╝`,
}

func hsv(h, s, v float64) lipgloss.Color {
	h = math.Mod(h, 360)
	if h < 0 {
		h += 360
	}
	c := v * s
	x := c * (1 - math.Abs(math.Mod(h/60, 2)-1))
	m := v - c
	var r, g, b float64
	switch {
	case h < 60:
		r, g, b = c, x, 0
	case h < 120:
		r, g, b = x, c, 0
	case h < 180:
		r, g, b = 0, c, x
	case h < 240:
		r, g, b = 0, x, c
	case h < 300:
		r, g, b = x, 0, c
	default:
		r, g, b = c, 0, x
	}
	return lipgloss.Color(fmt.Sprintf("#%02X%02X%02X", int((r+m)*255), int((g+m)*255), int((b+m)*255)))
}

// rainbow paints s with a hue sweep that drifts with frame (color cycling).
func rainbow(s string, frame int, offset float64) string {
	var b strings.Builder
	i := 0
	for _, r := range s {
		if r == ' ' {
			b.WriteRune(r)
		} else {
			b.WriteString(lipgloss.NewStyle().Foreground(hsv(float64(i)*4+offset-float64(frame)*8, 0.85, 1)).Render(string(r)))
		}
		i++
	}
	return b.String()
}

func banner(frame, width, height int) string {
	if width < len([]rune(bannerArt[0]))+2 || height < 32 {
		return rainbow("▓▒░ B A C K U P E R ░▒▓", frame, 0)
	}
	lines := make([]string, len(bannerArt))
	for i, l := range bannerArt {
		lines[i] = rainbow(l, frame, float64(i)*10)
	}
	return strings.Join(lines, "\n")
}

// gradientBar draws a progress bar whose filled part runs pink→purple→cyan,
// with a shimmer that travels along it.
func gradientBar(frac float64, width, frame int) string {
	if width < 4 {
		width = 4
	}
	frac = math.Max(0, math.Min(1, frac))
	full := frac * float64(width)
	n := int(full)
	parts := []rune(" ▏▎▍▌▋▊▉")
	var b strings.Builder
	for i := 0; i < width; i++ {
		t := float64(i) / float64(width)
		col := hsv(320-t*140, 0.9, 1)
		if (i+frame)%24 == 0 && i < n {
			col = lipgloss.Color("#FFFFFF")
		}
		st := lipgloss.NewStyle().Foreground(col).Background(cDeep)
		switch {
		case i < n:
			b.WriteString(st.Render("█"))
		case i == n && full-float64(n) > 0:
			b.WriteString(st.Render(string(parts[int((full-float64(n))*8)])))
		default:
			b.WriteString(lipgloss.NewStyle().Background(cDeep).Foreground(cDim).Render("·"))
		}
	}
	return b.String()
}

// sizeBar is a small heat bar: green for modest, red for huge.
func sizeBar(frac float64, width int) string {
	frac = math.Max(0, math.Min(1, frac))
	n := int(math.Round(frac * float64(width)))
	if n == 0 && frac > 0 {
		n = 1
	}
	var b strings.Builder
	for i := 0; i < width; i++ {
		if i < n {
			b.WriteString(lipgloss.NewStyle().Foreground(hsv(120-float64(i)/float64(width)*120, 0.9, 1)).Render("▰"))
		} else {
			b.WriteString(sDim.Render("▱"))
		}
	}
	return b.String()
}

// dataStream is decorative: scrolling hex like a tape drive readout.
func dataStream(width, frame int) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	seed := uint32(frame*2654435761) ^ 0x9E3779B9
	for i := 0; i < width; i++ {
		seed = seed*1664525 + 1013904223
		ch := hex[(seed>>24)%16]
		if i%3 == 2 {
			b.WriteString(" ")
			continue
		}
		b.WriteString(lipgloss.NewStyle().Foreground(hsv(160+float64((i+frame*3)%60), 0.8, 0.5+float64((seed>>8)%50)/100)).Render(string(ch)))
	}
	return b.String()
}

var spinFrames = []string{"◐", "◓", "◑", "◒"}

func spinner(frame int) string {
	return lipgloss.NewStyle().Foreground(hsv(float64(frame)*20, 0.9, 1)).Render(spinFrames[frame%len(spinFrames)])
}

func cursorBlink(frame int) string {
	if (frame/4)%2 == 0 {
		return sTitle.Render("█")
	}
	return " "
}

func human(n int64) string {
	const u = 1024
	if n < u {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(u), 0
	for m := n / u; m >= u; m /= u {
		div *= u
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

func truncLeft(s string, w int) string {
	r := []rune(s)
	if w <= 1 || len(r) <= w {
		return s
	}
	return "…" + string(r[len(r)-w+1:])
}

func truncRight(s string, w int) string {
	r := []rune(s)
	if w <= 1 || len(r) <= w {
		return s
	}
	return string(r[:w-1]) + "…"
}

// window returns the slice [start,end) of n rows to show so cursor is visible.
func window(n, cursor, height int) (int, int) {
	if height < 1 {
		height = 1
	}
	if n <= height {
		return 0, n
	}
	start := cursor - height/2
	if start < 0 {
		start = 0
	}
	if start+height > n {
		start = n - height
	}
	return start, start + height
}

func padRight(s string, w int) string {
	if d := w - lipgloss.Width(s); d > 0 {
		return s + strings.Repeat(" ", d)
	}
	return s
}
