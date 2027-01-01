// SPDX-License-Identifier: GPL-3.0-only
// Package provision prepares a new image in an isolated guest and checks
// that a second guest can open and mount it with a read-only drive.
package provision

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/airencracken/awaken/internal/plan"
	"github.com/airencracken/gentooling/initramfs"
	"github.com/airencracken/gentooling/storage"
	"golang.org/x/sys/unix"
)

type Plan struct {
	System     *System                `json:"system,omitempty"`
	Schema     string                 `json:"schema"`
	Table      storage.PartitionTable `json:"partition_table"`
	Loader     string                 `json:"loader"`
	Storage    string                 `json:"storage"`
	Filesystem string                 `json:"filesystem"`
	Subvolume  string                 `json:"subvolume,omitempty"`
	Volume     string                 `json:"logical_volume,omitempty"`
	RootMiB    int64                  `json:"root_mib"`
	FreeMiB    int64                  `json:"vg_free_budget_mib,omitempty"`
	Steps      []string               `json:"steps"`
	Output     string                 `json:"output,omitempty"`
	Verified   bool                   `json:"verified"`
}

type Tools struct {
	media                                   string
	Kernel, Busybox, Cryptsetup, LVM, Btrfs string
	QEMU, BIOS, ROMDir                      string
	KVM                                     bool
}

func (p Plan) choices() plan.Choices {
	return plan.Choices{Table: p.Table.Format, Loader: p.Loader, Storage: p.Storage, FS: p.Filesystem, LV: p.Volume, Kernel: "binary", Session: "console"}
}

func (p Plan) tools(t Tools) map[string]string {
	tools := map[string]string{"busybox": t.Busybox, "mke2fs": "mke2fs"}
	if p.System != nil {
		tools["awaken"] = "/proc/self/exe"
		tools["xz-real"] = "xz"
		// Give GNU tar its own name so BusyBox cannot shadow it.
		tools["stage-tar"] = "tar"
	}
	if p.Loader == "grub-efi" {
		tools["mkfs.fat"] = "mkfs.fat"
	}
	if p.Filesystem != "ext4" {
		tools["mkfs."+p.Filesystem] = "mkfs." + p.Filesystem
	}
	if p.Subvolume != "" {
		tools["btrfs"] = t.Btrfs
	}
	if p.choices().Encrypted() {
		tools["cryptsetup"] = t.Cryptsetup
	}
	if p.Volume != "" {
		tools["lvm"] = t.LVM
	}
	return tools
}

// Every command is fixed except for numbers, validated storage choices,
// VG/LV names, and a validated relative subvolume. Only /dev/vda can be writable.
func (p Plan) script(verify bool) string {
	var b strings.Builder
	b.WriteString(`#!/bin/busybox sh
export PATH=/bin LD_LIBRARY_PATH=/lib LC_ALL=C
umask 077
die() {
	echo "AWAKEN-FAILED $step"
	/bin/busybox reboot -f
	exit 1
}
run() { "$@" || die; }
step=devices
run /bin/busybox mount -n -t devtmpfs devtmpfs /dev
run /bin/busybox mount -n -t proc proc /proc
run /bin/busybox mount -n -t sysfs sysfs /sys
run /bin/busybox --install -s /bin
run mkdir -p /run/lock /mnt /tmp /etc/lvm
run test -b /dev/vda
`)
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	if p.System == nil {
		line("run test ! -e /dev/vdb")
	} else {
		line("run test -b /dev/vdb")
		line("run grep -qx 1 /sys/block/vdb/ro")
		line("run test ! -e /dev/vdc")
	}
	mode := "write"
	ro := ""
	if verify {
		mode = "verify"
		ro = "--readonly "
	}
	line("run grep -qx %d /sys/block/vda/ro", map[bool]int{true: 1}[verify])
	for _, part := range p.Table.Partitions {
		for _, field := range []string{"start", "size"} {
			n := part.First
			if field == "size" {
				n = part.Last - part.First + 1
			}
			line("run grep -qx %d /sys/block/vda/vda%d/%s", n*uint64(p.Table.SectorSize/512), part.Number, field)
		}
	}
	root := len(p.Table.Partitions)
	dev := fmt.Sprintf("/dev/vda%d", root)
	boot := fmt.Sprintf("/dev/vda%d", root-1)
	if p.Loader == "grub-efi" {
		line("step=efi")
		if !verify {
			line("run mkfs.fat -F 32 /dev/vda1")
		}
		line("run mount -n -t vfat -o ro /dev/vda1 /mnt")
		line("run umount -n /mnt")
	}
	line("step=boot")
	if !verify {
		options := ""
		if p.Loader == "extlinux" {
			options = "-O ^64bit,^metadata_csum "
		}
		line("run mke2fs -q -t ext4 %s%s", options, boot)
	}
	line("run mount -n -t ext4 -o ro,noload %s /mnt", boot)
	line("run umount -n /mnt")
	if p.choices().Encrypted() {
		if !verify {
			line("step=luks-format")
			id := ""
			if p.System != nil {
				id = "--uuid " + p.System.Boot.LUKSUUID + " "
			}
			line("run cryptsetup luksFormat --type luks2 %s--batch-mode --key-file /key %s", id, dev)
		}
		line("step=luks-open")
		line("run cryptsetup open %s--type luks2 --key-file /key %s outer", ro, dev)
		line("run rm /key")
		dev = "/dev/mapper/outer"
	}
	vg, lv, _ := strings.Cut(p.Volume, "/")
	if p.Volume != "" {
		line("step=lvm")
		line(`cfg='devices { filter = [ "a|^%s$|", "r|.*|" ] } activation { udev_sync = 0 udev_rules = 0 }'`, dev)
		if !verify {
			line(`run lvm vgcreate --config "$cfg" %s %s`, vg, dev)
			line(`run lvm lvcreate --config "$cfg" -L %dM -n %s %s`, p.RootMiB, lv, vg)
		} else {
			line(`run lvm vgchange --config "$cfg" -ay %s`, vg)
		}
		dev = "/dev/" + p.Volume
	}
	if !verify {
		line("step=format-root")
		id := ""
		if p.System != nil && p.System.Boot.FilesystemUUID != "" {
			id = "-U " + p.System.Boot.FilesystemUUID + " "
			if p.Filesystem == "xfs" {
				id = "-m uuid=" + p.System.Boot.FilesystemUUID + " "
			}
		}
		if p.Filesystem == "ext4" {
			line("run mke2fs -q -t ext4 %s%s", id, dev)
		} else {
			line("run mkfs.%s -q %s%s", p.Filesystem, id, dev)
		}
		if p.Subvolume != "" {
			line("step=subvolume")
			line("run mount -n -t btrfs %s /mnt", dev)
			line("run mkdir -p '/mnt/%s'", filepath.Dir(p.Subvolume))
			line("run btrfs subvolume create '/mnt/%s'", p.Subvolume)
			line("run umount -n /mnt")
		}
	}
	line("step=mount-root")
	options := map[string]string{"ext4": "ro,noload", "xfs": "ro,norecovery", "btrfs": "ro,rescue=nologreplay"}[p.Filesystem]
	if !verify {
		options = "rw"
	}
	if p.Subvolume != "" {
		options += ",subvol=" + p.Subvolume
	}
	line("run mount -n -t %s -o '%s' %s /mnt", p.Filesystem, options, dev)
	if !verify {
		line("run mkdir /mnt/.awaken-test")
		line("run rmdir /mnt/.awaken-test")
		line("run sync")
	}
	if p.System != nil {
		p.System.install(&b, verify)
	}
	line("run umount -n /mnt")
	line("step=close")
	if p.Volume != "" {
		line(`run lvm vgchange --config "$cfg" -an %s`, vg)
	}
	if p.choices().Encrypted() {
		line("run cryptsetup close outer")
	}
	line("run sync")
	line("echo")
	line("echo AWAKEN-%s-OK", mode)
	line("/bin/busybox reboot -f")
	return b.String()
}

func (p Plan) archive(t Tools, key []byte, verify bool) (*os.File, error) {
	fd, err := unix.MemfdCreate("awaken-initramfs", unix.MFD_CLOEXEC|unix.MFD_ALLOW_SEALING)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), "initramfs")
	ok := false
	defer func() {
		if !ok {
			f.Close()
		}
	}()
	a := initramfs.New(f)
	for _, dir := range []string{"proc", "sys", "dev"} {
		if err = a.File(dir+"/.keep", 0600, 0, nil); err != nil {
			return nil, err
		}
	}
	dirs := []string{"/lib64", "/usr/lib64", "/lib/x86_64-linux-gnu", "/usr/lib/x86_64-linux-gnu", "/lib", "/usr/lib"}
	for name, source := range p.tools(t) {
		if source == "" {
			source = name
		}
		if !strings.Contains(source, "/") {
			source, err = exec.LookPath(source)
			if err != nil {
				return nil, fmt.Errorf("guest tool %s: %w", name, err)
			}
		}
		if err = a.Tool("bin/"+name, source, dirs); err != nil {
			return nil, fmt.Errorf("guest tool %s: %w", name, err)
		}
	}
	if p.System != nil {
		// Gentooling clears the decoder environment. Guest libraries live in /lib.
		wrapper := "#!/bin/busybox sh\nexport LD_LIBRARY_PATH=/lib\nexec /bin/xz-real \"$@\"\n"
		if err = a.File("bin/xz", 0755, int64(len(wrapper)), strings.NewReader(wrapper)); err != nil {
			return nil, err
		}
	}
	s := p.script(verify)
	if err = a.File("init", 0700, int64(len(s)), strings.NewReader(s)); err != nil {
		return nil, err
	}
	if len(key) > 0 {
		if err = a.File("key", 0600, int64(len(key)), bytes.NewReader(key)); err != nil {
			return nil, err
		}
	}
	if err = a.Finish(); err != nil {
		return nil, err
	}
	if _, err = unix.FcntlInt(f.Fd(), unix.F_ADD_SEALS, unix.F_SEAL_WRITE|unix.F_SEAL_GROW|unix.F_SEAL_SHRINK|unix.F_SEAL_SEAL); err != nil {
		return nil, err
	}
	if _, err = f.Seek(0, 0); err != nil {
		return nil, err
	}
	if st, err := f.Stat(); err != nil || st.Size() > 256<<20 {
		return nil, errors.New("guest archive exceeds 256 MiB or cannot be inspected")
	}
	ok = true
	return f, nil
}
