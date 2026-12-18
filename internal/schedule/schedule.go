// Package schedule installs the unattended run. It prefers a systemd user
// timer (no root, catches up on runs missed while the machine was off) and
// falls back to the user's crontab when systemd is not available.
package schedule

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

var Frequencies = []string{"hourly", "daily", "weekly"}

const cronTag = "# backuper-auto"

type Status struct {
	Backend   string // systemd, cron, none
	Installed bool
	Frequency string
	Next      string
	Detail    string
}

func systemdUser() bool {
	if _, err := exec.LookPath("systemctl"); err != nil {
		return false
	}
	return exec.Command("systemctl", "--user", "show-environment").Run() == nil
}

func unitDir() string {
	d := os.Getenv("XDG_CONFIG_HOME")
	if d == "" {
		home, _ := os.UserHomeDir()
		d = filepath.Join(home, ".config")
	}
	return filepath.Join(d, "systemd", "user")
}

func Backend() string {
	if systemdUser() {
		return "systemd"
	}
	if _, err := exec.LookPath("crontab"); err == nil {
		return "cron"
	}
	return "none"
}

func onCalendar(freq string) string {
	switch freq {
	case "hourly":
		return "hourly"
	case "weekly":
		return "Sun *-*-* 12:00:00"
	default:
		return "*-*-* 12:00:00"
	}
}

func cronSpec(freq string) string {
	switch freq {
	case "hourly":
		return "17 * * * *"
	case "weekly":
		return "0 12 * * 0"
	default:
		return "0 12 * * *"
	}
}

func run(name string, args ...string) error {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %v: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// Install schedules `exe run --auto` at freq, replacing any earlier schedule.
func Install(exe, freq string) (string, error) {
	switch Backend() {
	case "systemd":
		os.MkdirAll(unitDir(), 0o755)
		svc := fmt.Sprintf(`[Unit]
Description=backuper scheduled backup

[Service]
Type=oneshot
ExecStart=%q run --auto
Nice=10
IOSchedulingClass=idle
`, exe)
		tmr := fmt.Sprintf(`[Unit]
Description=backuper schedule (%s)

[Timer]
OnCalendar=%s
Persistent=true
RandomizedDelaySec=5m

[Install]
WantedBy=timers.target
`, freq, onCalendar(freq))
		if err := os.WriteFile(filepath.Join(unitDir(), "backuper.service"), []byte(svc), 0o644); err != nil {
			return "", err
		}
		if err := os.WriteFile(filepath.Join(unitDir(), "backuper.timer"), []byte(tmr), 0o644); err != nil {
			return "", err
		}
		if err := run("systemctl", "--user", "daemon-reload"); err != nil {
			return "", err
		}
		if err := run("systemctl", "--user", "enable", "--now", "backuper.timer"); err != nil {
			return "", err
		}
		removeCron()
		// Let the user's systemd keep running timers without an open
		// terminal. Best effort: polkit may refuse, which is fine.
		exec.Command("loginctl", "enable-linger").Run()
		return "systemd user timer installed", nil
	case "cron":
		if err := setCron(fmt.Sprintf("%s %q run --auto >> %q 2>&1 %s", cronSpec(freq), exe, logPath(), cronTag)); err != nil {
			return "", err
		}
		return "crontab entry installed", nil
	}
	return "", errors.New("neither systemd nor cron is available")
}

func logPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "state", "backuper", "cron.log")
}

func Remove() error {
	var errs []error
	if systemdUser() {
		exec.Command("systemctl", "--user", "disable", "--now", "backuper.timer").Run()
		os.Remove(filepath.Join(unitDir(), "backuper.timer"))
		os.Remove(filepath.Join(unitDir(), "backuper.service"))
		exec.Command("systemctl", "--user", "daemon-reload").Run()
	}
	if err := removeCron(); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

func crontab() []string {
	out, err := exec.Command("crontab", "-l").Output()
	if err != nil {
		return nil
	}
	return strings.Split(strings.TrimRight(string(out), "\n"), "\n")
}

func writeCrontab(lines []string) error {
	cmd := exec.Command("crontab", "-")
	cmd.Stdin = strings.NewReader(strings.Join(lines, "\n") + "\n")
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("crontab: %v: %s", err, out)
	}
	return nil
}

func setCron(line string) error {
	var keep []string
	for _, l := range crontab() {
		if !strings.Contains(l, cronTag) && l != "" {
			keep = append(keep, l)
		}
	}
	return writeCrontab(append(keep, line))
}

func removeCron() error {
	lines := crontab()
	var keep []string
	found := false
	for _, l := range lines {
		if strings.Contains(l, cronTag) {
			found = true
			continue
		}
		keep = append(keep, l)
	}
	if !found {
		return nil
	}
	return writeCrontab(keep)
}

func Get() Status {
	s := Status{Backend: Backend()}
	if s.Backend == "systemd" {
		if b, err := os.ReadFile(filepath.Join(unitDir(), "backuper.timer")); err == nil {
			s.Installed = exec.Command("systemctl", "--user", "is-enabled", "--quiet", "backuper.timer").Run() == nil
			for _, l := range strings.Split(string(b), "\n") {
				if strings.HasPrefix(l, "Description=backuper schedule (") {
					s.Frequency = strings.TrimSuffix(strings.TrimPrefix(l, "Description=backuper schedule ("), ")")
				}
			}
			if out, err := exec.Command("systemctl", "--user", "show", "backuper.timer", "-p", "NextElapseUSecRealtime", "--value").Output(); err == nil {
				s.Next = strings.TrimSpace(string(out))
			}
		}
	}
	for _, l := range crontab() {
		if strings.Contains(l, cronTag) {
			s.Installed, s.Backend = true, "cron"
			for _, f := range Frequencies {
				if strings.HasPrefix(l, cronSpec(f)) {
					s.Frequency = f
				}
			}
		}
	}
	return s
}

// InstallBinary copies the running executable to ~/.local/bin so schedules
// point at a stable path. Returns the installed path.
func InstallBinary() (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	home, _ := os.UserHomeDir()
	dst := filepath.Join(home, ".local", "bin", "backuper")
	if self == dst {
		return dst, nil
	}
	b, err := os.ReadFile(self)
	if err != nil {
		return "", err
	}
	os.MkdirAll(filepath.Dir(dst), 0o755)
	tmp := dst + ".new"
	if err := os.WriteFile(tmp, b, 0o755); err != nil {
		return "", err
	}
	return dst, os.Rename(tmp, dst)
}
