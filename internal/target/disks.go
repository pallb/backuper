package target

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
)

// Disk is a block device as lsblk reports it.
type Disk struct {
	Name        string   `json:"name"`
	Path        string   `json:"path"`
	Size        uint64   `json:"size"`
	Type        string   `json:"type"`
	FSType      string   `json:"fstype"`
	Label       string   `json:"label"`
	Mountpoints []string `json:"mountpoints"`
	RM          bool     `json:"rm"`
	Hotplug     bool     `json:"hotplug"`
	Model       string   `json:"model"`
	Tran        string   `json:"tran"`
	Children    []Disk   `json:"children"`

	Formattable bool   `json:"-"`
	Why         string `json:"-"` // reason it is not formattable
	Depth       int    `json:"-"`
}

func (d Disk) mounted() bool {
	for _, m := range d.Mountpoints {
		if m != "" {
			return true
		}
	}
	for _, c := range d.Children {
		if c.mounted() {
			return true
		}
	}
	return false
}

func (d Disk) External() bool { return d.RM || d.Hotplug || d.Tran == "usb" }

// Disks returns whole disks and their partitions, flattened, each marked
// with whether backuper is willing to format it and why not.
func Disks() ([]Disk, error) {
	out, err := exec.Command("lsblk", "-J", "-b", "-o",
		"NAME,PATH,SIZE,TYPE,FSTYPE,LABEL,MOUNTPOINTS,RM,HOTPLUG,MODEL,TRAN").Output()
	if err != nil {
		return nil, fmt.Errorf("lsblk: %w", err)
	}
	var res struct {
		Blockdevices []Disk `json:"blockdevices"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		return nil, err
	}
	var flat []Disk
	var walk func(d Disk, depth int, parentVirtual bool)
	walk = func(d Disk, depth int, parentVirtual bool) {
		d.Depth = depth
		d.Model = strings.TrimSpace(d.Model)
		virtual := parentVirtual || d.Model == "Virtual Disk"
		switch {
		case d.Type != "disk" && d.Type != "part":
			d.Why = "not a disk or partition"
		case virtual:
			d.Why = "WSL/VM virtual disk (system)"
		case d.FSType == "swap":
			d.Why = "swap"
		case d.mounted():
			d.Why = "mounted - unmount first"
		case d.Size < 64<<20:
			d.Why = "too small"
		default:
			d.Formattable = true
		}
		flat = append(flat, d)
		for _, c := range d.Children {
			walk(c, depth+1, virtual)
		}
	}
	for _, d := range res.Blockdevices {
		if strings.HasPrefix(d.Name, "loop") || strings.HasPrefix(d.Name, "ram") || strings.HasPrefix(d.Name, "zram") {
			continue
		}
		walk(d, 0, false)
	}
	return flat, nil
}

var labelRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,11}$`)

func ValidLabel(s string) bool { return labelRe.MatchString(s) }

// HaveMkfs reports whether the formatter for fs is installed.
func HaveMkfs(fs string) bool {
	_, err := exec.LookPath("mkfs." + fs)
	if err != nil {
		_, err = exec.LookPath("/usr/sbin/mkfs." + fs)
	}
	return err == nil
}

// FormatScript builds the shell script that formats d and mounts it at the
// returned mountpoint, owned by the current user. Run it with sudo.
func FormatScript(d Disk, fs, label string) (script, mountpoint string, err error) {
	if !d.Formattable {
		return "", "", fmt.Errorf("%s cannot be formatted: %s", d.Path, d.Why)
	}
	if fs != "ext4" && fs != "exfat" {
		return "", "", fmt.Errorf("unsupported filesystem %q", fs)
	}
	if !ValidLabel(label) {
		return "", "", fmt.Errorf("label must be 1-11 letters, digits, _ or -")
	}
	part := d.Path
	var b strings.Builder
	b.WriteString("set -eu\n")
	if d.Type == "disk" {
		// One partition spanning the disk.
		sep := ""
		if last := d.Path[len(d.Path)-1]; last >= '0' && last <= '9' {
			sep = "p" // nvme0n1 -> nvme0n1p1
		}
		part = d.Path + sep + "1"
		ptype := "L"
		if fs == "exfat" {
			ptype = "EBD0A0A2-B9E5-4433-87C0-68B6B72699C7" // Microsoft basic data
		}
		fmt.Fprintf(&b, "wipefs -a %s\n", d.Path)
		fmt.Fprintf(&b, "printf 'label: gpt\\n,,%s\\n' | sfdisk %s\n", ptype, d.Path)
		b.WriteString("udevadm settle || sleep 2\n")
	} else {
		fmt.Fprintf(&b, "wipefs -a %s\n", part)
	}
	if fs == "ext4" {
		fmt.Fprintf(&b, "mkfs.ext4 -F -L %s %s\n", label, part)
	} else {
		fmt.Fprintf(&b, "mkfs.exfat -n %s %s\n", label, part)
	}
	mountpoint = "/mnt/backuper-" + strings.ToLower(label)
	uid, gid := os.Getuid(), os.Getgid()
	fmt.Fprintf(&b, "mkdir -p %s\n", mountpoint)
	if fs == "ext4" {
		fmt.Fprintf(&b, "mount %s %s\n", part, mountpoint)
		fmt.Fprintf(&b, "chown %d:%d %s\n", uid, gid, mountpoint)
	} else {
		fmt.Fprintf(&b, "mount -o uid=%d,gid=%d %s %s\n", uid, gid, part, mountpoint)
	}
	return b.String(), mountpoint, nil
}
