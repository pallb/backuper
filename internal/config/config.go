// Package config stores backup jobs and user preferences as JSON under the
// XDG config directory, with an exclusive lock around every read-modify-write
// so the TUI and a scheduled run never clobber each other's changes.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

const (
	ModeMirror   = "mirror"
	ModeSnapshot = "snapshot"
)

// Job is one source folder backed up to one prepared target.
type Job struct {
	Name        string `json:"name"`
	Source      string `json:"source"`
	TargetID    string `json:"target_id"`
	TargetLabel string `json:"target_label"`
	// TargetHint is the last path the target was seen at; it is how folder
	// targets (not whole drives) are found again. The marker ID is authoritative.
	TargetHint string `json:"target_hint"`
	Mode       string `json:"mode"`

	// Excludes are rsync patterns. Anchored ones ("/videos/big.mkv") come from
	// per-item decisions; unanchored ones ("node_modules/") are name rules.
	Excludes []string `json:"excludes"`
	// Approved are relative paths of flagged items the user chose to keep.
	Approved []string `json:"approved"`
	// Pending are flagged items found by an unattended run that nobody has
	// decided on yet. They were backed up (safe default) and await review.
	Pending []string `json:"pending,omitempty"`

	// Ready is set once an interactive run has confirmed the preferences.
	// Only ready jobs run unattended.
	Ready         bool `json:"ready"`
	Auto          bool `json:"auto"`
	KeepSnapshots int  `json:"keep_snapshots"`

	CreatedAt  time.Time `json:"created_at"`
	LastRun    time.Time `json:"last_run"`
	LastStatus string    `json:"last_status"`
	LastBytes  int64     `json:"last_bytes"`
	LastFiles  int64     `json:"last_files"`
}

type Settings struct {
	BigFileMB int64  `json:"big_file_mb"`
	Schedule  string `json:"schedule"` // "", hourly, daily, weekly
	// TargetFolders are folders (not whole drives) prepared as targets;
	// drive roots are discovered from the mount table instead.
	TargetFolders []string `json:"target_folders,omitempty"`
}

// RememberTarget records a folder target so it is listed next time.
func (c *Config) RememberTarget(path string) {
	for _, p := range c.Settings.TargetFolders {
		if p == path {
			return
		}
	}
	c.Settings.TargetFolders = append(c.Settings.TargetFolders, path)
}

type Config struct {
	Version  int      `json:"version"`
	Settings Settings `json:"settings"`
	Jobs     []*Job   `json:"jobs"`
}

func Dir() string {
	if d := os.Getenv("BACKUPER_CONFIG_DIR"); d != "" {
		return d
	}
	if d := os.Getenv("XDG_CONFIG_HOME"); d != "" {
		return filepath.Join(d, "backuper")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "backuper")
}

func StateDir() string {
	if d := os.Getenv("BACKUPER_STATE_DIR"); d != "" {
		return d
	}
	if d := os.Getenv("XDG_STATE_HOME"); d != "" {
		return filepath.Join(d, "backuper")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "state", "backuper")
}

func LogDir() string { return filepath.Join(StateDir(), "logs") }

func path() string { return filepath.Join(Dir(), "config.json") }

func defaults() *Config {
	return &Config{Version: 1, Settings: Settings{BigFileMB: 500}}
}

func lock() (func(), error) {
	if err := os.MkdirAll(Dir(), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(Dir(), ".lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() { syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, nil
}

func read() (*Config, error) {
	b, err := os.ReadFile(path())
	if errors.Is(err, os.ErrNotExist) {
		return defaults(), nil
	}
	if err != nil {
		return nil, err
	}
	c := defaults()
	if err := json.Unmarshal(b, c); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path(), err)
	}
	if c.Settings.BigFileMB <= 0 {
		c.Settings.BigFileMB = 500
	}
	return c, nil
}

func write(c *Config) error {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp := path() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path())
}

// Load returns the current config (defaults if none saved yet).
func Load() (*Config, error) {
	unlock, err := lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	return read()
}

// Update re-reads the config under lock, applies fn and saves the result.
// It returns the saved config.
func Update(fn func(*Config) error) (*Config, error) {
	unlock, err := lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	c, err := read()
	if err != nil {
		return nil, err
	}
	if err := fn(c); err != nil {
		return nil, err
	}
	return c, write(c)
}

func (c *Config) Job(name string) *Job {
	for _, j := range c.Jobs {
		if j.Name == name {
			return j
		}
	}
	return nil
}

// UpdateJob is Update scoped to one job, failing if it no longer exists.
func UpdateJob(name string, fn func(*Job)) (*Config, error) {
	return Update(func(c *Config) error {
		j := c.Job(name)
		if j == nil {
			return fmt.Errorf("job %q not found", name)
		}
		fn(j)
		return nil
	})
}

func (c *Config) DeleteJob(name string) {
	out := c.Jobs[:0]
	for _, j := range c.Jobs {
		if j.Name != name {
			out = append(out, j)
		}
	}
	c.Jobs = out
}
