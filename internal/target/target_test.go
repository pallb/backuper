package target

import (
	"strings"
	"testing"
)

func TestInitAndFind(t *testing.T) {
	dir := t.TempDir()
	m, err := Init(dir, "USB1")
	if err != nil {
		t.Fatal(err)
	}
	m2, err := Init(dir, "RENAMED")
	if err != nil || m2.ID != m.ID {
		t.Fatalf("re-init changed id: %v %v", m2, err)
	}
	root, got, err := Find(m.ID, "/nonexistent", dir)
	if err != nil || root != dir || got.Label != "RENAMED" {
		t.Fatalf("find: %s %v %v", root, got, err)
	}
	if _, _, err := Find("nope", dir); err == nil {
		t.Error("found a missing target")
	}
}

func TestUnescape(t *testing.T) {
	if got := unescape(`C:\134`); got != `C:\` {
		t.Errorf("got %q", got)
	}
	if got := unescape(`/media/my\040disk`); got != "/media/my disk" {
		t.Errorf("got %q", got)
	}
}

func TestFormatScript(t *testing.T) {
	d := Disk{Name: "sde", Path: "/dev/sde", Type: "disk", Size: 1 << 40, Formattable: true}
	s, mp, err := FormatScript(d, "ext4", "BACKUP1")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"set -eu", "wipefs -a /dev/sde", "sfdisk /dev/sde", "mkfs.ext4 -F -L BACKUP1 /dev/sde1", "mount /dev/sde1 /mnt/backuper-backup1"} {
		if !strings.Contains(s, want) {
			t.Errorf("script missing %q:\n%s", want, s)
		}
	}
	if mp != "/mnt/backuper-backup1" {
		t.Errorf("mountpoint %s", mp)
	}
	nv := Disk{Name: "nvme1n1", Path: "/dev/nvme1n1", Type: "disk", Formattable: true}
	s, _, _ = FormatScript(nv, "exfat", "X")
	if !strings.Contains(s, "mkfs.exfat -n X /dev/nvme1n1p1") {
		t.Errorf("nvme partition naming:\n%s", s)
	}
	if _, _, err := FormatScript(Disk{Path: "/dev/sda", Why: "mounted"}, "ext4", "A"); err == nil {
		t.Error("formatted a non-formattable disk")
	}
	if _, _, err := FormatScript(d, "ext4", "bad label!"); err == nil {
		t.Error("accepted bad label")
	}
}

func TestDisksNeverOfferSystemDisks(t *testing.T) {
	disks, err := Disks()
	if err != nil {
		t.Skip(err)
	}
	for _, d := range disks {
		if d.Formattable && (d.Model == "Virtual Disk" || d.mounted() || d.FSType == "swap") {
			t.Errorf("%s offered for formatting: %+v", d.Path, d)
		}
	}
}

func TestNestedTargetsRefusedAndForget(t *testing.T) {
	outer := t.TempDir()
	if _, err := Init(outer, "OUTER"); err != nil {
		t.Fatal(err)
	}
	inner := outer + "/backuper"
	if _, err := Init(inner, "INNER"); err == nil || !strings.Contains(err.Error(), "inside target") {
		t.Fatalf("nested init allowed: %v", err)
	}
	if dir, m := Enclosing(inner + "/x/y"); dir != outer || m.Label != "OUTER" {
		t.Errorf("Enclosing = %s %v", dir, m)
	}
	if dir, _ := Enclosing(outer); dir != "" {
		t.Errorf("a target encloses itself: %s", dir)
	}
	if err := Forget(outer); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadMarker(outer); err == nil {
		t.Error("marker still present")
	}
	if _, err := Init(inner, "INNER"); err != nil {
		t.Errorf("init after forget: %v", err)
	}
}
