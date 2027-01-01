// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode"

	"github.com/airencracken/awaken/internal/plan"
)

const bootUsage = `awaken first-boot [--json | --tui]
  --storage luks-lvm | luks | lvm | plain
  --fs xfs | ext4 | btrfs
  --loader grub-efi | grub-bios | extlinux
  --table gpt | mbr   (MBR planning requires a legacy BIOS loader)
  --init openrc | systemd
  --session console | x-elogind | x-no-elogind
  --kernel binary | custom
  --initramfs maize | dracut | genkernel  (custom only, default maize)
  --kernel-config FILE   check a plain or gzip amd64 config, including /proc/config.gz
  --kernel-tree DIR      source tree for Maize review (default /usr/src/linux)
  --reference-modules DIR  consult another kernel for missing driver aliases
  --watch-log FILE       protect saved devices during custom driver review
  --fragment FILE        new output path for the custom editor (press w to save)

The first option on each line is the default. Read-only planning
before partitioning. Optional Maize tools inspect this machine on request.
Live previews run trusted kernel build tools after confirmation in the TUI.
Only an explicit editor save writes a new fragment. No installation or boot edits.
Exit 1 for a kernel blocker or inspection error, 2 for usage.
`

type bootReview struct {
	plan.FirstBoot
	config plan.KernelConfig
}

func firstBoot(ctx context.Context, args []string, out, stderr io.Writer) int {
	fs := flag.NewFlagSet("first-boot", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, bootUsage) }
	var c plan.Choices
	fs.StringVar(&c.Storage, "storage", plan.Storage[0], "root storage stack")
	fs.StringVar(&c.FS, "fs", plan.Filesystems[0], "root filesystem")
	fs.StringVar(&c.Table, "table", "gpt", "partition table")
	fs.StringVar(&c.Loader, "loader", plan.Loaders[0], "bootloader")
	fs.StringVar(&c.Session, "session", plan.Sessions[0], "session after first login")
	fs.StringVar(&c.Init, "init", "openrc", "init system")
	fs.StringVar(&c.Initramfs, "initramfs", "", "custom kernel initramfs generator")
	fs.StringVar(&c.Kernel, "kernel", plan.Kernels[0], "kernel strategy")
	fs.StringVar(&c.Tree, "kernel-tree", "", "kernel sources")
	fs.StringVar(&c.ReferenceModules, "reference-modules", "", "broader kernel module directory")
	fs.StringVar(&c.WatchLog, "watch-log", "", "full watch stream for driver review")
	fs.StringVar(&c.Fragment, "fragment", "", "new custom kernel fragment")
	name := fs.String("kernel-config", "", "kernel config")
	js := fs.Bool("json", false, "emit JSON")
	ui := fs.Bool("tui", false, "interactive review")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if c.Table == "" || fs.NArg() != 0 || *js && *ui {
		fs.Usage()
		return 2
	}
	if strings.IndexFunc(*name, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
		fmt.Fprintln(stderr, "Use a printable kernel configuration path.")
		return 2
	}
	if err := c.Validate(); err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	var b bootReview
	var err error
	if *name != "" {
		b.config, err = plan.ReadKernelConfig(*name)
	}
	if err == nil {
		b.FirstBoot, err = plan.FirstBootPlan(c, b.config)
	}
	if err == nil {
		switch {
		case *js:
			err = json.NewEncoder(out).Encode(b.FirstBoot)
		case *ui:
			err = interactiveBoot(ctx, &b, out)
			if err == nil {
				// Keep the selected plan available to copy after the alternate
				// screen closes. Never execute the commands from this view.
				_, err = io.WriteString(out, renderBoot(b.FirstBoot, 0))
			}
		default:
			_, err = io.WriteString(out, renderBoot(b.FirstBoot, 0))
		}
	}
	if err != nil {
		fmt.Fprintf(stderr, "awaken: %q\n", err.Error())
		return 1
	}
	if b.Blocked {
		return 1
	}
	return 0
}

// Quote paths and USE atoms for display only. Launch Maize with argv directly.
var shellWord = regexp.MustCompile(`^[a-zA-Z0-9_./=:+,-]+$`)

func command(args []string) string {
	words := make([]string, len(args))
	for i, a := range args {
		words[i] = a
		if !shellWord.MatchString(a) {
			words[i] = "'" + strings.ReplaceAll(a, "'", `'"'"'`) + "'"
		}
	}
	return strings.Join(words, " ")
}

func renderBoot(p plan.FirstBoot, page int) string {
	var b strings.Builder
	status := "Config unchecked"
	if p.Config != "" {
		status = "Config reviewed"
	}
	if p.Blocked {
		status = "Blocked kernel"
	}
	fmt.Fprintf(&b, "%s  |  %s  |  Read-only\n", status, p.Baseline)
	lines := func(items []string) {
		for _, s := range items {
			fmt.Fprintln(&b, "  "+s)
		}
	}
	if page == 0 || page == 1 {
		fmt.Fprintf(&b, "\nStorage  |  %s  |  %s\n", p.Choices.Storage, p.Choices.Loader+" / "+p.Choices.Table)
		lines(p.Boot)
		fmt.Fprintln(&b, "  "+strings.Join(p.Layers, " -> "))
		fmt.Fprintln(&b, "  Confirm firmware mode, Secure Boot policy, disk identity, and backups.")
	}
	if page == 0 || page == 2 {
		if p.Choices.Kernel == "custom" {
			fmt.Fprintln(&b, "\nFirst boot  |  Custom kernel and console")
		} else {
			fmt.Fprintln(&b, "\nFirst boot  |  Binary kernel and console")
		}
		fmt.Fprintln(&b, "  Review these package.use entries in the target system.")
		lines(p.Use)
		fmt.Fprintln(&b, "\n  Preview inside the target after indexing. Local binaries first, source fallback.")
		fmt.Fprintln(&b, "  1. Storage, bootloader, and initramfs tools")
		fmt.Fprintln(&b, "  "+command(p.Preview))
		fmt.Fprintln(&b, "  2. Review device firmware and license requirements separately.")
		fmt.Fprintln(&b, "  "+command(p.Firmware))
		if p.Choices.Kernel == "custom" {
			fmt.Fprintln(&b, "  3. Preview kernel sources. You still need to configure, build, and install a kernel.")
		} else {
			fmt.Fprintln(&b, "  3. Preview the kernel after storage tools and firmware are in place.")
		}
		fmt.Fprintln(&b, "  "+command(p.Kernel))
	}
	if page == 0 || page == 3 {
		fmt.Fprintf(&b, "\nKernel and initramfs  |  %s\n", p.Choices.Kernel)
		switch p.Choices.Initramfs {
		case "genkernel":
			fmt.Fprintln(&b, "  genkernel builds the initramfs in a private directory. Use the inner filesystem UUID and a separate LUKS UUID if encrypted.")
		case "dracut":
			fmt.Fprintln(&b, "  dracut builds a generic image. Use the filesystem UUID for root and a separate LUKS UUID if encrypted.")
		case "maize":
			fmt.Fprintln(&b, "  Maize uses static tools. Build early drivers into the kernel.")
		default:
			fmt.Fprintln(&b, "  Reuse the installed initramfs supplied with the distribution kernel.")
		}
		fmt.Fprintln(&b, "  Watch this machine for devices and missing drivers.")
		fmt.Fprintln(&b, "  "+command(p.Tools.Watch))
		if p.Choices.Kernel == "custom" {
			fmt.Fprintln(&b, "  Compare a working config with device and package requirements.")
			fmt.Fprintln(&b, "  "+command(p.Tools.Review))
			fmt.Fprintln(&b, "  Preview edits with trusted sources. Check rejected settings and indirect changes.")
			fmt.Fprintln(&b, "  "+command(p.Tools.Edit)+" --tui")
			if p.Choices.Fragment == "" {
				fmt.Fprintln(&b, "  To save changes, add --output FILE to the editor command. Press w to write a new fragment.")
			} else {
				fmt.Fprintln(&b, "  Press w in the editor to save staged changes as a new fragment.")
			}
			fmt.Fprintln(&b, "  After booting the target, review drivers with no observed use.")
			fmt.Fprintln(&b, "  "+command(p.Tools.Trim))
			fmt.Fprintln(&b, "  Host hardware and packages describe the running system. Recheck on the destination.")
		} else {
			fmt.Fprintln(&b, "  Start with Gentoo's prebuilt kernel. Keep this boot entry while testing custom kernels.")
			fmt.Fprintln(&b, "  With sources installed, inspect support on this machine.")
			fmt.Fprintln(&b, "  "+command(p.Tools.Review))
		}
		if p.Config == "" {
			fmt.Fprintln(&b, "  Use --kernel-config FILE to check the proposed kernel before switching.")
			if p.Choices.Kernel == "custom" {
				fmt.Fprintln(&b, "  No boot fixes staged. To start from this machine, pass --kernel-config /proc/config.gz if available.")
			}
		} else {
			fmt.Fprintf(&b, "  Checked %q\n", p.Config)
			for _, check := range p.Checks {
				fmt.Fprintf(&b, "  %-15s %s=%s  %s\n", strings.ToUpper(check.Status), check.Symbol, check.Value, check.Reason)
			}
		}
		if len(p.Tools.Stage) > 0 {
			fmt.Fprintln(&b, "\nStage and install  |  Unsigned GRUB UEFI fallback")
			fmt.Fprintln(&b, "  Replace the placeholders and check the target paths. These commands only preview.")
			if p.Choices.FS == "btrfs" {
				fmt.Fprintln(&b, "  For a Btrfs subvolume, add --subvol NAME to the stage command.")
			}
			fmt.Fprintln(&b, "  "+command(p.Tools.Stage))
			fmt.Fprintln(&b, "  Add --apply after review to stage the bundle, then choose one install path.")
			fmt.Fprintln(&b, "  Fresh "+p.Baseline+" with console login and UUID mounts (use --network dhcp for Ethernet)")
			fmt.Fprintln(&b, "  "+command(p.Tools.Guided))
			fmt.Fprintln(&b, "  Boot files only, keeping existing accounts and fstab")
			fmt.Fprintln(&b, "  "+command(p.Tools.Install))
			fmt.Fprintln(&b, "  Review your chosen install, then add --apply. Existing fallback loaders are preserved.")
		} else {
			fmt.Fprintln(&b, "  Plan only. Install this bootloader separately. Awaken currently installs GRUB UEFI only.")
		}
		fmt.Fprintln(&b, "\nBefore reboot")
		lines(p.Checklist)
	}
	if page == 0 || page == 4 {
		fmt.Fprintln(&b, "\nAfter login  |  "+p.Choices.Session)
		lines(p.Later)
		if len(p.LaterUse) > 0 {
			fmt.Fprintln(&b, "  Review separately in package.use")
			lines(p.LaterUse)
			fmt.Fprintln(&b, "  "+command(p.LaterPreview))
		}
	}
	return b.String()
}
