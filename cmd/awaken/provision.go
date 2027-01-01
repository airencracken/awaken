// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"

	"github.com/airencracken/awaken/internal/plan"
	"github.com/airencracken/awaken/internal/provision"
	"github.com/airencracken/awaken/internal/stage"
	"golang.org/x/term"
)

const provisionUsage = `awaken provision --disk-size SIZE [--sector-size 512|4096] [--root-size SIZE]
  [--profile FILE | --loader grub-efi|grub-bios|extlinux --table gpt|mbr
    --storage plain|lvm|luks|luks-lvm --fs ext4|xfs|btrfs --lv VG/LV --subvol NAME]
  [--stage3 STAGE.tar.xz --sha512 HEX --bundle DIR --authorized-key FILE [--allow-root-key]
    [--arise FILE --repository DIR --binpkgs DIR --package CATEGORY/NAME ...]]
  [--edit OP ...] [--json | --tui]
  [--apply --output NEW.raw --kernel LINUX --busybox FILE [--kvm]
    [--key-file PRIVATE_FILE] [--cryptsetup FILE] [--lvm FILE] [--btrfs FILE]
    [--qemu FILE] [--bios FILE] [--rom-dir DIR]]

Preview a new storage or Gentoo system image. With --apply, use two isolated QEMU guests to
format and verify a fresh raw image. Existing paths and devices are refused.
Use trusted tools and a trusted kernel. Encrypted images prompt twice on a
terminal or use the exact bytes of a private key file. Never pass a secret
on the command line. Storage only by default. For a system image, use a
GRUB UEFI SSH profile, trusted OpenRC or systemd stage3, and a matching UUID boot bundle.
System images require XZ Utils and GNU tar with ACL and extended attribute support.
Only use trusted offline package inputs. Verification checks installed files
and mounts. Test the firmware boot separately.
`

func imageKey(path string, diag io.Writer) ([]byte, error) {
	if path != "" {
		info, err := os.Lstat(path)
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() || (info.Mode().Perm() != 0600 && info.Mode().Perm() != 0400) || info.Size() < 1 || info.Size() > 4096 {
			return nil, errors.New("choose a private regular key file (mode 0600 or 0400, 1 to 4096 bytes)")
		}
		f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_NOCTTY, 0)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil || !os.SameFile(st, info) || st.Mode() != info.Mode() || st.Size() != info.Size() {
			return nil, errors.New("key file changed before reading")
		}
		b := make([]byte, st.Size())
		if _, err = io.ReadFull(f, b); err != nil {
			clear(b)
			return nil, err
		}
		return b, nil
	}
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return nil, errors.New("use an interactive terminal or a private --key-file for encrypted images")
	}
	fmt.Fprint(diag, "New LUKS passphrase: ")
	key, err := term.ReadPassword(fd)
	fmt.Fprintln(diag)
	if err != nil || len(key) == 0 || len(key) > 4096 {
		clear(key)
		return nil, errors.New("could not read a nonempty passphrase of at most 4096 bytes")
	}
	fmt.Fprint(diag, "Repeat passphrase: ")
	again, err := term.ReadPassword(fd)
	fmt.Fprintln(diag)
	defer clear(again)
	if err != nil || !bytes.Equal(key, again) {
		clear(key)
		return nil, errors.New("passphrases did not match")
	}
	return key, nil
}

func preparePlan(c plan.Choices, disk, root, subvol, output string, sector int64, edits []string) (provision.Plan, error) {
	var p provision.Plan
	if err := stage.ValidateSubvolume(c.FS, subvol); err != nil {
		return p, err
	}
	base, err := c.Layout(disk, "auto")
	if err != nil {
		return p, err
	}
	d, err := newDraft(disk, c.TableType(), c.Loader, c.Storage, sector)
	if err != nil {
		return p, err
	}
	expected := d.table()
	for i, op := range edits {
		if err = d.apply(op); err != nil {
			return p, fmt.Errorf("edit %d: %w", i+1, err)
		}
	}
	t := d.table()
	last := len(expected.Partitions) - 1
	if len(t.Partitions) != last+1 {
		return p, errors.New("keep the template partition count for provisioning")
	}
	for i, part := range t.Partitions {
		orig := expected.Partitions[i]
		if i == last {
			orig.Last = part.Last
		}
		if part != orig {
			return p, errors.New("only the end of the data partition can change during provisioning")
		}
	}
	dataMiB := int64(t.Partitions[last].Last-t.Partitions[last].First+1) * sector >> 20
	layout, err := c.Layout(fmt.Sprintf("%dMiB", base.Disk-base.Partitions[last].Size+dataMiB), root)
	if err != nil {
		return p, err
	}
	p = provision.Plan{Schema: "awaken.provision/v1", Table: t, Storage: c.Storage, Loader: c.Loader, Filesystem: c.FS, Subvolume: subvol, Volume: layout.Volume, RootMiB: layout.Root, FreeMiB: layout.Free, Output: output}
	step := func(s string) { p.Steps = append(p.Steps, s) }
	step("Partition a new sparse raw image. Verify guest disk geometry.")
	if c.Loader == "grub-efi" {
		step("Format the EFI System Partition as FAT32.")
	}
	step("Format /boot as unencrypted ext4.")
	if c.Encrypted() {
		step("Create and open a LUKS2 container on the data partition.")
	}
	if c.HasLVM() {
		step(fmt.Sprintf("Create linear LV %s (%d MiB). Budget %d MiB for growth.", p.Volume, p.RootMiB, p.FreeMiB))
	}
	step(fmt.Sprintf("Create %s root (%d MiB budget) and test writes.", c.FS, p.RootMiB))
	if subvol != "" {
		step("Create and mount Btrfs subvolume " + subvol + ".")
	}

	return p, nil
}

func provisionText(p provision.Plan) string {
	var b strings.Builder
	kind := "storage"
	if p.System != nil {
		kind = "Gentoo system"
	}
	fmt.Fprintln(&b, "Awaken  |  New "+kind+" image  |  "+p.Loader+"  |  "+p.Storage)
	if p.Output != "" {
		fmt.Fprintln(&b, "Destination  "+safe(p.Output))
	}
	if p.System != nil {
		fmt.Fprintln(&b, "Stage3 SHA-512  "+p.System.SHA512)
		fmt.Fprintln(&b, "Boot manifest SHA-256  "+p.System.Boot.Manifest)
		if p.System.Boot.LUKSUUID != "" {
			fmt.Fprintln(&b, "LUKS UUID  "+p.System.Boot.LUKSUUID)
		}
		if p.System.Boot.FilesystemUUID != "" {
			fmt.Fprintln(&b, "Root UUID  "+p.System.Boot.FilesystemUUID)
		}
	}
	fmt.Fprintln(&b, draftText(p.Table))
	for i, s := range p.Steps {
		fmt.Fprintf(&b, "%d. %s\n", i+1, s)
	}
	if p.Verified {
		fmt.Fprintln(&b, "Created and verified "+safe(p.Output))
	} else {
		fmt.Fprintln(&b, "Preview only. Use --apply to proceed.")
	}
	return b.String()
}

func provisionImage(ctx context.Context, args []string, out, diag io.Writer) int {
	f := flag.NewFlagSet("provision", flag.ContinueOnError)
	f.SetOutput(diag)
	f.Usage = func() { fmt.Fprint(diag, provisionUsage) }
	var tools provision.Tools
	var machine stage.Profile
	var src provision.Sources
	f.BoolVar(&src.AllowRoot, "allow-root-key", false, "also authorize this login key for root")
	f.StringVar(&src.Stage3, "stage3", "", "amd64 stage3.tar.xz")
	f.StringVar(&src.SHA512, "sha512", "", "authenticated stage3 digest")
	f.StringVar(&src.Bundle, "bundle", "", "staged kernel bundle")
	f.StringVar(&src.PublicKey, "authorized-key", "", "Ed25519 public key")
	f.StringVar(&src.Arise, "arise", "", "static Arise binary")
	f.StringVar(&src.Repository, "repository", "", "local Gentoo repository")
	f.StringVar(&src.Binpkgs, "binpkgs", "", "binary package cache")
	f.Func("package", "category/name", func(s string) error { src.Packages = append(src.Packages, s); return nil })
	c := plan.Choices{Kernel: "binary", Session: "console"}
	disk := f.String("disk-size", "", "image capacity")
	sector := f.Int64("sector-size", 512, "logical sector size")
	profile := f.String("profile", "", "guide profile")
	root := f.String("root-size", "auto", "root LV size")
	subvol := f.String("subvol", "", "Btrfs subvolume")
	f.StringVar(&c.Storage, "storage", "luks-lvm", "storage stack")
	f.StringVar(&c.LV, "lv", "", "volume")
	f.StringVar(&c.FS, "fs", "xfs", "root filesystem")
	f.StringVar(&c.Loader, "loader", "grub-efi", "boot layout")
	f.StringVar(&c.Table, "table", "gpt", "partition table")
	f.StringVar(&tools.Kernel, "kernel", "", "guest kernel")
	f.StringVar(&tools.Busybox, "busybox", "", "guest busybox")
	f.StringVar(&tools.Cryptsetup, "cryptsetup", "", "guest cryptsetup")
	f.StringVar(&tools.LVM, "lvm", "", "guest LVM")
	f.StringVar(&tools.Btrfs, "btrfs", "", "guest btrfs")
	f.StringVar(&tools.QEMU, "qemu", "qemu-system-x86_64", "QEMU")
	f.StringVar(&tools.BIOS, "bios", "", "firmware")
	f.StringVar(&tools.ROMDir, "rom-dir", "", "firmware directory")
	f.BoolVar(&tools.KVM, "kvm", false, "KVM acceleration")
	var edits []string
	f.Func("edit", "partition edit", func(s string) error { edits = append(edits, s); return nil })
	keyfile := f.String("key-file", "", "private key file")
	output := f.String("output", "", "new image")
	apply := f.Bool("apply", false, "create new image")
	ui := f.Bool("tui", false, "interactive review")
	js := f.Bool("json", false, "machine output")
	if err := f.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if f.NArg() != 0 || *ui && *js || *disk == "" || c.Table == "" {
		f.Usage()
		return 2
	}
	fail := func(err error) int {
		if *js {
			_ = json.NewEncoder(out).Encode(map[string]string{"schema": "awaken.provision-error/v1", "error": err.Error()})
		}
		fmt.Fprintf(diag, "awaken provision: %q\n", err.Error())
		return 1
	}
	if *profile != "" {
		conflict := ""
		f.Visit(func(opt *flag.Flag) {
			switch opt.Name {
			case "storage", "lv", "fs", "loader", "table", "subvol":
				conflict = opt.Name
			}
		})
		if conflict != "" {
			return fail(fmt.Errorf("--%s conflicts with --profile", conflict))
		}
		p, err := stage.ReadProfile(*profile)
		if err != nil {
			return fail(err)
		}
		machine = p
		c, *subvol = p.Choices(), p.Subvol
	}
	if *keyfile != "" && !c.Encrypted() {
		return fail(errors.New("--key-file requires encrypted storage"))
	}
	p, err := preparePlan(c, *disk, *root, *subvol, *output, *sector, edits)
	if err != nil {
		return fail(err)
	}
	if err = p.WithSystem(machine, src); err != nil {
		return fail(err)
	}
	if p.System == nil {
		p.Steps = append(p.Steps, "Close mappings. Reopen in a fresh read-only guest and check all mounts.", "Publish the new image only after verification. No OS or bootloader installed.")
	}
	if *apply && (*output == "" || tools.Kernel == "" || tools.Busybox == "") {
		return fail(errors.New("--apply needs --output NEW.raw, --kernel LINUX and --busybox FILE"))
	}
	if *ui {
		ok, err := reviewAction(ctx, provisionText(p), *apply, out)
		if err != nil {
			return fail(err)
		}
		if !ok {
			if *apply {
				fmt.Fprintln(out, "Cancelled. No image created.")
			}
			return 0
		}
	}
	if *apply {
		if _, err = os.Lstat(*output); err == nil {
			return fail(errors.New("choose a new output path"))
		} else if !os.IsNotExist(err) {
			return fail(err)
		}
		var key []byte
		if c.Encrypted() {
			key, err = imageKey(*keyfile, diag)
			if err != nil {
				return fail(err)
			}
			defer clear(key)
		}
		if !*js {
			if p.System == nil {
				fmt.Fprintln(diag, "Preparing storage and checking it in two isolated guests...")
			} else {
				fmt.Fprintln(diag, "Preparing the stage3, installing Gentoo, and checking the disk in isolated guests...")
			}
		}
		if err = p.Create(ctx, tools, key); err != nil {
			return fail(err)
		}
		p.Verified = true
	}
	if *js {
		err = json.NewEncoder(out).Encode(p)
	} else {
		_, err = io.WriteString(out, provisionText(p))
	}
	if err != nil {
		return fail(err)
	}
	return 0
}
