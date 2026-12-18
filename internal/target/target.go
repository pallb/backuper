// Package target discovers and prepares backup destinations.
//
// A prepared target is any directory holding a .backuper/target.json marker
// with a stable ID. Jobs remember the ID, not the path, so a USB drive that
// comes back as /mnt/f instead of /mnt/e is still found.
package target

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

const markerDir = ".backuper"
const markerFile = "target.json"

type Marker struct {
	ID      string    `json:"id"`
	Label   string    `json:"label"`
	Created time.Time `json:"created"`
	Host    string    `json:"host"`
}

// Location is a mounted place that could hold backups.
type Location struct {
	Path     string
	Device   string // /dev/sdX1, "C:" for Windows drives
	FSType   string
	Total    uint64
	Free     uint64
	System   bool // OS / Windows system drive: allowed, but warned about
	Marker   *Marker
	Hardlink *bool // nil until probed
}

func (l Location) Name() string {
	if l.Marker != nil {
		return l.Marker.Label
	}
	return l.Path
}

func newID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func ReadMarker(root string) (*Marker, error) {
	b, err := os.ReadFile(filepath.Join(root, markerDir, markerFile))
	if err != nil {
		return nil, err
	}
	var m Marker
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

// Init stamps root as a backup target, keeping an existing ID if present.
func Init(root, label string) (*Marker, error) {
	if label == "" {
		return nil, errors.New("label must not be empty")
	}
	st, err := os.Stat(root)
	if err != nil {
		return nil, err
	}
	if !st.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", root)
	}
	if outer, om := Enclosing(root); outer != "" {
		return nil, fmt.Errorf("%s is inside target %q (%s); backups for that target already go in %s",
			root, om.Label, outer, filepath.Join(outer, "backuper"))
	}
	m, err := ReadMarker(root)
	if err != nil {
		host, _ := os.Hostname()
		m = &Marker{ID: newID(), Created: time.Now(), Host: host}
	}
	m.Label = label
	if err := os.MkdirAll(filepath.Join(root, markerDir), 0o755); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(root, "backuper"), 0o755); err != nil {
		return nil, err
	}
	b, _ := json.MarshalIndent(m, "", "  ")
	if err := os.WriteFile(filepath.Join(root, markerDir, markerFile), b, 0o644); err != nil {
		return nil, err
	}
	readme := "This drive is a backuper target.\nBackups live in backuper/<job>/.\n" +
		"Mirror jobs: current/ (plus trash/ for files deleted or replaced at the source).\n" +
		"Snapshot jobs: snapshots/<date>/ - each one is a complete browsable copy.\n"
	os.WriteFile(filepath.Join(root, markerDir, "README.txt"), []byte(readme), 0o644)
	return m, nil
}

// Enclosing returns the nearest target strictly above path, if any. Nesting
// targets would put one target's marker inside another's backup data.
func Enclosing(path string) (string, *Marker) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", nil
	}
	for dir := filepath.Dir(abs); ; dir = filepath.Dir(dir) {
		if m, err := ReadMarker(dir); err == nil {
			return dir, m
		}
		if dir == filepath.Dir(dir) {
			return "", nil
		}
	}
}

// Forget removes the target marker from root. Backup data is left alone.
func Forget(root string) error {
	dir := filepath.Join(root, markerDir)
	if err := os.Remove(filepath.Join(dir, markerFile)); err != nil {
		return err
	}
	os.Remove(filepath.Join(dir, "README.txt"))
	os.Remove(dir) // only succeeds if empty
	return nil
}

// SupportsSymlinks probes root; exFAT/FAT (also via WSL's drvfs) cannot.
func SupportsSymlinks(root string) bool {
	dir := filepath.Join(root, markerDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false
	}
	l := filepath.Join(dir, ".symlinktest")
	os.Remove(l)
	defer os.Remove(l)
	if err := os.Symlink("target.json", l); err != nil {
		return false
	}
	dest, err := os.Readlink(l)
	return err == nil && dest == "target.json"
}

// SupportsHardlinks probes root, which snapshot mode needs to be cheap.
func SupportsHardlinks(root string) bool {
	dir := filepath.Join(root, markerDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false
	}
	a := filepath.Join(dir, ".linktest-a")
	b := filepath.Join(dir, ".linktest-b")
	defer os.Remove(a)
	defer os.Remove(b)
	if err := os.WriteFile(a, []byte("x"), 0o644); err != nil {
		return false
	}
	os.Remove(b)
	if err := os.Link(a, b); err != nil {
		return false
	}
	sa, err1 := os.Stat(a)
	sb, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(sa, sb)
}

func Usage(path string) (total, free uint64) {
	var s syscall.Statfs_t
	if syscall.Statfs(path, &s) != nil {
		return 0, 0
	}
	return s.Blocks * uint64(s.Bsize), s.Bavail * uint64(s.Bsize)
}

var realFS = map[string]bool{
	"ext2": true, "ext3": true, "ext4": true, "xfs": true, "btrfs": true, "zfs": true,
	"vfat": true, "exfat": true, "ntfs": true, "ntfs3": true, "fuseblk": true,
	"9p": true, "drvfs": true, "nfs": true, "nfs4": true, "cifs": true, "f2fs": true,
}

func skipMount(mp string) bool {
	for _, p := range []string{"/snap", "/var/lib/docker", "/mnt/wslg", "/usr/lib/wsl", "/boot", "/init", "/proc", "/sys", "/run/user"} {
		if mp == p || strings.HasPrefix(mp, p+"/") {
			return true
		}
	}
	return false
}

// unescape decodes the octal escapes /proc/mounts uses (\040 space, \134 backslash).
func unescape(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+4 <= len(s) {
			var v int
			if _, err := fmt.Sscanf(s[i+1:i+4], "%3o", &v); err == nil {
				b.WriteByte(byte(v))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func IsWSL() bool {
	b, _ := os.ReadFile("/proc/sys/kernel/osrelease")
	return strings.Contains(strings.ToLower(string(b)), "microsoft")
}

// Locations lists mounted filesystems that could serve as targets.
func Locations() []Location {
	b, err := os.ReadFile("/proc/mounts")
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []Location
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) < 3 {
			continue
		}
		dev, mp, fs := unescape(f[0]), unescape(f[1]), f[2]
		if !realFS[fs] || skipMount(mp) || seen[mp] {
			continue
		}
		seen[mp] = true
		l := Location{Path: mp, Device: strings.TrimSuffix(dev, `\`), FSType: fs}
		if fs == "9p" || fs == "drvfs" {
			l.FSType = "windows"
		}
		l.System = mp == "/" || (IsWSL() && mp == "/mnt/c")
		l.Total, l.Free = Usage(mp)
		l.Marker, _ = ReadMarker(mp)
		out = append(out, l)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].System != out[j].System {
			return !out[i].System
		}
		return out[i].Path < out[j].Path
	})
	return out
}

// Folder describes a prepared folder target, if it is currently reachable.
func Folder(path string) (Location, bool) {
	m, err := ReadMarker(path)
	if err != nil {
		return Location{}, false
	}
	l := Location{Path: path, FSType: "folder", Marker: m}
	l.Total, l.Free = Usage(path)
	return l, true
}

// Find locates the mounted target carrying id. Besides mount roots it checks
// extraRoots (folders that were initialised as targets, not whole drives).
func Find(id string, extraRoots ...string) (string, *Marker, error) {
	for _, r := range extraRoots {
		if m, err := ReadMarker(r); err == nil && m.ID == id {
			return r, m, nil
		}
	}
	for _, l := range Locations() {
		if l.Marker != nil && l.Marker.ID == id {
			return l.Path, l.Marker, nil
		}
	}
	return "", nil, fmt.Errorf("target %s is not connected", id)
}

// JobDir is where a job's data lives on a target.
func JobDir(root, job string) string { return filepath.Join(root, "backuper", job) }
