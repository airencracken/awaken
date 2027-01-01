// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/airencracken/awaken/internal/plan"
	"github.com/airencracken/awaken/internal/stage"
)

const handbook = "https://wiki.gentoo.org/wiki/Handbook:AMD64/Installation/"

type question struct {
	title, help, chapter string
	value                *string
	options              []string
}

type interview struct {
	machine    stage.Profile
	index      int
	disk, root string
}

func (w *interview) questions() []question {
	p := &w.machine
	q := []question{
		{"Machine name", "Use a short lowercase name such as kestrel. A NoCloud seed replaces this name on first boot.", "System", &p.Hostname, nil},
		{"New login", "Choose a non-root account. Awaken adds it to wheel. Passwords and keys come later.", "Finalizing", &p.User, nil},
		{"Root storage", "LUKS encrypts the data partition. LVM lets you divide it into logical volumes. Plain uses one partition. Boot stays separate.", "Disks", &p.Storage, plan.Storage},
		{"Root filesystem", "XFS grows online. ext4 is a straightforward general-purpose choice. Btrfs supports subvolumes and snapshots.", "Disks", &p.FS, plan.Filesystems},
	}
	if p.FS == "btrfs" {
		q = append(q, question{"Root subvolume", "Enter a relative path like @/root or leave empty for the filesystem root. Use - to clear.", "Disks", &p.Subvol, nil})
	}
	q = append(q, question{"Bootloader", "Choose grub-efi for Awaken installation on UEFI. Legacy BIOS choices produce a plan for manual installation.", "Bootloader", &p.Loader, plan.Loaders})
	if p.Loader != "grub-efi" {
		q = append(q, question{"Partition table", "GPT supports large disks. MBR is for legacy BIOS disks up to 2 TiB with 512-byte sectors.", "Disks", &p.Table, plan.Tables})
	}
	if p.Choices().HasLVM() {
		q = append(q, question{"Root logical volume", "Choose VG/LV, for example kestrel/root. Check existing group names with vgs to avoid collisions.", "Disks", &p.LV, nil})
		if w.disk != "" {
			q = append(q, question{"Root LV size", "Enter auto to leave about 15% for growth, or a size like 64GiB. This is a one-time estimate for " + w.disk + ".", "Disks", &w.root, nil})
		}
	}
	q = append(q, question{"First kernel", "Binary uses Gentoo's kernel and initramfs. Custom builds from sources. You can tune the kernel after a successful boot.", "Kernel", &p.Kernel, plan.Kernels})
	if p.Kernel == "custom" {
		q = append(q, question{"Early userspace", "Maize needs built-in early drivers. Dracut and genkernel use their own image builders.", "Kernel", &p.Initramfs, []string{"maize", "dracut", "genkernel"}})
	}
	q = append(q, question{"Init system", "Match the stage3 archive. OpenRC uses dhcpcd. systemd uses networkd and resolved.", "System", &p.Init, []string{"openrc", "systemd"}})
	q = append(q, question{"Networking", "DHCP configures Ethernet. Offline leaves networking to you and requires console access.", "Networking", &p.Network, []string{"dhcp", "offline"}})
	if p.Init == "systemd" {
		if p.Network == "dhcp" {
			q = append(q, question{"Login method", "SSH needs an Ed25519 public key. Console prompts for local passwords.", "Tools", &p.Login, []string{"console", "ssh", "console-ssh"}})
		}
		return q
	}
	if p.Network == "dhcp" {
		q = append(q, question{"Login method", "Console prompts for local passwords at install. SSH needs an Ed25519 public key. NoCloud reads a seed disk on first boot. Remote-only users need a separate admin plan.", "Tools", &p.Login, []string{"console", "ssh", "console-ssh", "nocloud"}})
	}
	return append(q, question{"After first login", "Start at a console. Optionally plan X with or without elogind after the first successful login.", "Finalizing", &p.Session, plan.Sessions})
}

func (w *interview) answer(value string) error {
	p := &w.machine
	q := w.questions()[w.index]
	if value == "" && q.value == &p.Init && p.Init == "" {
		value = "openrc"
	}
	if value == "" {
		value = *q.value
	}
	if len(q.options) != 0 {
		if n, err := strconv.Atoi(value); err == nil && n > 0 && n <= len(q.options) {
			value = q.options[n-1]
		}
		if !slices.Contains(q.options, value) {
			return errors.New("choose a listed number or name")
		}
	}
	if q.value == &w.root {
		if _, err := p.Choices().Layout(w.disk, value); err != nil {
			return err
		}
	}
	old := *p
	if q.value == &p.Subvol && value == "-" {
		value = ""
	}
	*q.value = value
	if q.value == &p.Loader && p.Loader == "grub-efi" {
		p.Table = "gpt"
	}
	if q.value == &p.Storage {
		p.LV = p.Choices().Volume()
		if p.LV == "" {
			w.root = "auto"
		}
	}
	if p.FS != "btrfs" {
		p.Subvol = ""
	}
	if p.Kernel != old.Kernel {
		p.Initramfs, _ = plan.Initramfs(p.Kernel, "")
	}
	if p.Init == "systemd" && q.value == &p.Init {
		p.Session = "console"
		if p.Login == "nocloud" {
			p.Login = "console"
		}
	}
	if p.Network == "offline" {
		p.Login = "console"
	}
	// Check each answer immediately, even before the user supplies a login.
	check := *p
	if q.value == &p.Hostname && check.User == "" {
		check.User = "placeholder"
	}
	if err := check.Validate(); err != nil {
		*p = old
		return err
	}
	w.index++
	return nil
}

func (w *interview) summary() string {
	p := w.machine
	fs := p.FS
	if p.Subvol != "" {
		fs += " /" + p.Subvol
	}
	storage := p.Storage
	if p.Choices().HasLVM() {
		storage += " " + p.Choices().Volume()
	}
	return fmt.Sprintf("%s@%s  |  %s  |  %s\n%s  |  %s  |  %s\n%s kernel  |  %s  |  %s after login",
		p.User, p.Hostname, p.Init+" / "+p.Network, p.Login, storage, fs, p.Loader+" / "+p.Choices().TableType(), p.Kernel, p.Initramfs, p.Session)
}

func (w *interview) prompt(in io.Reader, out io.Writer) (bool, error) {
	sc := bufio.NewScanner(in)
	fmt.Fprintln(out, "Awaken  |  Gentoo amd64\nEnter accepts a default. Type :back to revisit a choice or :quit to cancel.")
	for {
		list := w.questions()
		review := w.index == len(list)
		if review {
			fmt.Fprintf(out, "\n%s\nBuild this plan? [yes/no] ", w.summary())
		} else {
			q := list[w.index]
			fmt.Fprintf(out, "\n%d. %s\n%s\nHandbook  %s%s\n", w.index+1, q.title, q.help, handbook, q.chapter)
			if q.value == &w.root {
				if l, err := w.machine.Choices().Layout(w.disk, w.root); err == nil {
					fmt.Fprintln(out, capacity(l))
				}
			}
			for i, choice := range q.options {
				fmt.Fprintf(out, "  %d  %s\n", i+1, choice)
			}
			if *q.value != "" {
				fmt.Fprintf(out, "[%s] ", *q.value)
			}
			fmt.Fprint(out, "> ")
		}
		if !sc.Scan() {
			return false, sc.Err()
		}
		answer := strings.TrimSpace(sc.Text())
		switch answer {
		case ":quit":
			return false, nil
		case ":back":
			w.index = max(0, w.index-1)
			continue
		}
		if review {
			switch strings.ToLower(answer) {
			case "yes", "y":
				return true, nil
			case "no", "n":
				return false, nil
			}
			continue
		}
		if err := w.answer(answer); err != nil {
			fmt.Fprintln(out, err)
		}
	}
}
