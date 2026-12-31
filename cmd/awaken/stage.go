// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/airencracken/awaken/internal/stage"
)

const stageHelp = `awaken kernel stage --output NEW_DIR --fs ext4|xfs|btrfs --device DEVICE [--apply]
  Custom     --kernel-tree TRUSTED_DIR --config FILE [--initramfs maize|dracut|genkernel]
             [--fragment FILE] [--jobs N] [--require-built-in SYMBOL ...]
  Maize      --busybox STATIC_FILE [--cryptsetup STATIC_FILE] [--lvm STATIC_FILE --lv VG/LV]
  dracut or genkernel
             --device UUID=FILESYSTEM_UUID [--luks-uuid OUTER_UUID] [--lv VG/LV]
  genkernel  [--genkernel-cache TRUSTED_DIR]   reuse helper builds (private directory, mode 0700)
  Binary     --binary-root DIR --release RELEASE --device UUID=FILESYSTEM_UUID
             [--luks-uuid OUTER_UUID] [--lv VG/LV]
  Both       [--subvol PATH] [--grub-dir DIR] [--serial] [--json | --tui]

Preview by default. --apply runs trusted build tools and creates a new tree.
Custom builds use a clean amd64 tree. Maize is the default and needs static
tools and the outer device. dracut uses the build environment and staged
modules to build a generic image for the inner root filesystem UUID.
genkernel uses the same UUID inputs, its packaged tools, and a private
configuration, cache, and boot directory. It may compile extra utilities.
Binary mode reuses boot/{vmlinuz-RELEASE,config-RELEASE,initramfs-RELEASE.img}
and lib/modules/RELEASE. Verify the supplied dracut image covers your root.
Both paths build an unsigned GRUB UEFI fallback loader for separate ext4 /boot.
`

const installHelp = `awaken kernel install --from DIR --target /mnt/gentoo [--apply] [--json | --tui]

Verify a trusted staged bundle, mounted target root, separate ext4 /boot,
and FAT /boot/efi. --apply publishes new files with the EFI loader last.
No replacement of an existing loader, disk formatting, or NVRAM changes.
`

func kernelAction(ctx context.Context, kind string, args []string, out, diag io.Writer) int {
	f := flag.NewFlagSet("kernel "+kind, flag.ContinueOnError)
	f.SetOutput(diag)
	help := stageHelp
	var o stage.Options
	var from, target string
	if kind == "install" {
		help = installHelp
		f.StringVar(&from, "from", "", "bundle")
		f.StringVar(&target, "target", "", "mounted target")
	} else {
		f.StringVar(&o.Initramfs, "initramfs", "", "maize, dracut, genkernel, or reuse")
		f.StringVar(&o.GenkernelCache, "genkernel-cache", "", "private read/write cache for trusted genkernel helper builds")
		f.IntVar(&o.Jobs, "jobs", 1, "build jobs")
		f.BoolVar(&o.Serial, "serial", false, "use ttyS0 at 115200 baud")
		for name, p := range map[string]*string{"output": &o.Output, "kernel-tree": &o.Tree, "config": &o.Config, "fragment": &o.Fragment, "busybox": &o.BusyBox, "cryptsetup": &o.Cryptsetup, "lvm": &o.LVM, "lv": &o.LV, "subvol": &o.Subvol, "device": &o.Device, "fs": &o.FS, "grub-dir": &o.GrubDir, "release": &o.Release, "binary-root": &o.BinaryRoot, "luks-uuid": &o.LUKSUUID} {
			f.StringVar(p, name, "", name)
		}
		f.Func("require-built-in", "required early driver", func(symbol string) error { o.Require = append(o.Require, symbol); return nil })
	}
	f.Usage = func() { fmt.Fprint(diag, help) }
	js := f.Bool("json", false, "JSON")
	ui := f.Bool("tui", false, "interactive review")
	apply := f.Bool("apply", false, "perform the action")
	if err := f.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if f.NArg() != 0 || *js && *ui || kind == "install" && (from == "" || target == "") {
		f.Usage()
		return 2
	}
	fail := func(err error) int {
		if *js {
			_ = json.NewEncoder(out).Encode(map[string]string{"schema": "awaken.kernel-error/v1", "error": err.Error()})
		}
		fmt.Fprintf(diag, "awaken kernel %s: %q\n", kind, err.Error())
		return 1
	}
	for _, path := range []*string{&o.Tree, &o.GenkernelCache, &o.GrubDir, &o.BusyBox, &o.Cryptsetup, &o.LVM, &o.BinaryRoot, &o.Output, &o.Config, &o.Fragment} {
		if *path != "" {
			abs, err := filepath.Abs(*path)
			if err != nil {
				return fail(err)
			}
			if strings.IndexFunc(abs, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
				return fail(errors.New("use printable staging paths"))
			}
			*path = abs
		}
	}
	var reviewed *stage.Installation
	action := func(write bool) (any, error) {
		if kind == "install" {
			return stage.Install(ctx, from, target, reviewed)
		}
		if write {
			return stage.Stage(ctx, o, diag)
		}
		return stage.Preview(o)
	}
	report, err := action(false)
	if err != nil {
		return fail(err)
	}
	if *ui {
		ok, err := reviewAction(ctx, describe(report), *apply, out)
		if err != nil {
			return fail(err)
		}
		if !ok && *apply {
			fmt.Fprintln(out, "Cancelled. No changes made.")
			return 0
		}
	}
	if *apply {
		if preview, ok := report.(stage.Installation); ok {
			reviewed = &preview
		}
		report, err = action(true)
		if err != nil {
			return fail(err)
		}
	}
	if *js {
		if err = json.NewEncoder(out).Encode(report); err != nil {
			return fail(err)
		}
	} else {
		fmt.Fprint(out, describe(report))
	}
	return 0
}

func describe(v any) string {
	var b strings.Builder
	layers := func(encrypted bool, uuid, lv, sub string) {
		if encrypted {
			fmt.Fprintln(&b, "  Unlock LUKS before mounting root")
		}
		for _, pair := range [][2]string{{"LUKS UUID", uuid}, {"Logical volume", lv}, {"Subvolume", sub}} {
			if pair[1] != "" {
				fmt.Fprintf(&b, "  %s  %q\n", pair[0], pair[1])
			}
		}
	}
	switch r := v.(type) {
	case stage.Report:
		fmt.Fprintf(&b, "Stage %s kernel  |  amd64 GRUB UEFI\nRoot  %q  %q\nOutput  %q\n", r.Mode, r.Device, r.FS, r.Output)
		fmt.Fprintln(&b, "Initramfs ", r.Initramfs)
		layers(r.Encrypted, r.LUKSUUID, r.LV, r.Subvol)
		for _, in := range r.Inputs {
			fmt.Fprintf(&b, "  %s  %q\n", in.Label, in.Path)
		}
		if r.GenkernelCache != "" {
			fmt.Fprintf(&b, "  Trusted genkernel cache (read/write)  %q\n", r.GenkernelCache)
		}
		if r.Jobs > 0 {
			fmt.Fprintf(&b, "  Build jobs  %d\n", r.Jobs)
		}
		if len(r.Require) > 0 {
			fmt.Fprintf(&b, "  Extra built-ins  %q\n", r.Require)
		}
		if r.Serial {
			fmt.Fprintln(&b, "  Serial console  ttyS0 at 115200")
		}
		if r.Release != "" {
			fmt.Fprintf(&b, "Release  %s\n", r.Release)
		}
		for i, s := range r.Steps {
			fmt.Fprintf(&b, "  %d. %s\n", i+1, s)
		}
		if r.Applied {
			fmt.Fprintf(&b, "Staged kernel %s and unsigned EFI loader. Verify your firmware policy.\nNext  %s\n", r.Release, command([]string{"awaken", "kernel", "install", "--from", r.Output, "--target", "/mnt/gentoo"}))
			return b.String()
		}
		fmt.Fprintln(&b, "Only use trusted inputs and build tools. The EFI loader is unsigned.")
	case stage.Installation:
		fmt.Fprintf(&b, "Install kernel %s  |  Root device %q\nBundle  %q\nTarget  %q\n", r.Release, r.Device, r.Source, r.Target)
		fmt.Fprintln(&b, "Initramfs ", r.Initramfs)
		layers(r.Encrypted, r.LUKSUUID, r.LV, r.Subvol)
		fmt.Fprintf(&b, "Mode  %s  |  Unsigned GRUB UEFI fallback\n", r.Mode)
		for _, m := range r.Mounts {
			fmt.Fprintf(&b, "  %q  %q  %q  %q\n", m.Path, m.Filesystem, m.Device, m.Source)
		}
		for _, s := range r.Reused {
			fmt.Fprintf(&b, "  Reuse  %s\n", s)
		}
		for _, s := range r.Paths {
			fmt.Fprintf(&b, "  New    %s\n", s)
		}
		if r.Applied {
			return b.String() + "Published the UEFI fallback loader. Verify boot order, Secure Boot policy, and root access before rebooting.\n"
		}
		fmt.Fprintln(&b, "Verify the selected device, storage stack, and firmware policy. No NVRAM updates.")
	}
	return b.String() + "Preview only. Use --apply to proceed.\n"
}
