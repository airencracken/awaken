// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/airencracken/awaken/internal/plan"
)

const bootUsage = `awaken first-boot [--json | --tui]
  --storage luks-lvm | luks | lvm | plain
  --fs xfs | ext4 | btrfs
  --loader grub-efi | grub-bios | extlinux
  --session console | x-elogind | x-no-elogind
  --kernel-config FILE   check a plain amd64 kernel .config

The first option on each line is the default. Read-only OpenRC planning
before partitioning. No device inspection, installation, or boot edits.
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
	fs.StringVar(&c.Loader, "loader", plan.Loaders[0], "bootloader")
	fs.StringVar(&c.Session, "session", plan.Sessions[0], "session after first login")
	name := fs.String("kernel-config", "", "plain kernel config")
	js := fs.Bool("json", false, "emit JSON")
	ui := fs.Bool("tui", false, "interactive review")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() != 0 || *js && *ui {
		fs.Usage()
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

// All arguments are constants from the planner. Quote USE atoms so the
// shell cannot expand bracket expressions against local filenames.
func command(args []string) string {
	words := make([]string, len(args))
	for i, a := range args {
		words[i] = a
		if strings.Contains(a, "[") {
			words[i] = "'" + a + "'"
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
		fmt.Fprintf(&b, "\nStorage  |  %s  |  %s\n", p.Choices.Storage, p.Choices.Loader)
		lines(p.Boot)
		fmt.Fprintln(&b, "  "+strings.Join(p.Layers, " -> "))
		fmt.Fprintln(&b, "  Confirm firmware mode, Secure Boot policy, disk identity, and backups.")
	}
	if page == 0 || page == 2 {
		fmt.Fprintln(&b, "\nFirst boot  |  Binary kernel and console")
		fmt.Fprintln(&b, "  Review these package.use entries in the target system.")
		lines(p.Use)
		fmt.Fprintln(&b, "\n  Preview inside the target after indexing. Local binaries first, source fallback.")
		fmt.Fprintln(&b, "  1. Storage, bootloader, and initramfs tools")
		fmt.Fprintln(&b, "  "+command(p.Preview))
		fmt.Fprintln(&b, "  2. Review device firmware and license requirements separately.")
		fmt.Fprintln(&b, "  "+command(p.Firmware))
		fmt.Fprintln(&b, "  3. Preview the kernel after storage tools and firmware are in place.")
		fmt.Fprintln(&b, "  "+command(p.Kernel))
	}
	if page == 0 || page == 3 {
		fmt.Fprintln(&b, "\nKernel and initramfs")
		if p.Config == "" {
			fmt.Fprintln(&b, "  Use --kernel-config FILE to check the proposed kernel before switching.")
		} else {
			fmt.Fprintf(&b, "  Checked %q\n", p.Config)
			for _, check := range p.Checks {
				fmt.Fprintf(&b, "  %-15s %s=%s  %s\n", strings.ToUpper(check.Status), check.Symbol, check.Value, check.Reason)
			}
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
