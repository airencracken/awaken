// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"

	"github.com/airencracken/awaken/internal/plan"
)

const version = "0.1.0"

const usage = `Awaken  |  Bring Gentoo to life

  awaken --version
  awaken resume --target /mnt/gentoo [--running [--module-release RELEASE]] [--json | --tui]
  awaken doctor --target /mnt/gentoo [--running [--module-release RELEASE]] [--json | --tui]
  awaken guide [--disk-size 512GB] [--profile FILE] [--save FILE] [--json | --tui]
  awaken provision --disk-size SIZE [--profile FILE] [--output NEW.raw --apply] [--json | --tui]
  awaken partition --disk-size SIZE [--table gpt|mbr] [--edit OP] [--output NEW.raw] [--tui | --json]
  awaken disks [--disk /dev/NAME [--probe] | --image FILE] [--json | --tui]
  awaken install --help
  awaken cloud seed --help
  awaken first-boot [--kernel binary|custom] [--help | --json | --tui]
  awaken kernel migrate --from dracut|genkernel --cmdline FILE [--json | --tui]
  awaken kernel stage --help
  awaken kernel install --from DIR --target /mnt/gentoo [--apply] [--json | --tui]
  awaken kernel watch [--once] [--json | --tui]
  awaken kernel --kernel-tree DIR [--unobserved] [--live] [--json | --tui]
  awaken plan --target /mnt/gentoo [--json | --tui]
  awaken plan --target /mnt/gentoo --stage3 FILE --sha512 HEX
  awaken plan --target /mnt/gentoo --stage4 FILE --sha512 HEX

Start with guide for a step-by-step OpenRC or systemd installation plan.
Check a mounted destination and optionally inspect one installation or backup archive.
Plans are read-only. Kernel review can export a new fragment with --output.
Staging and both install commands write only with --apply. Check each command's --help.
Exit 0 for success, 1 for a blocker or operation error, 2 for usage.
`

func run(ctx context.Context, args []string, out, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "--help" || args[0] == "help" || args[0] == "-h" {
		fmt.Fprint(out, usage)
		return 0
	}
	if args[0] == "--version" || args[0] == "version" {
		if len(args) != 1 {
			fmt.Fprintln(stderr, "awaken version accepts no arguments")
			return 2
		}
		fmt.Fprintln(out, "awaken", version)
		return 0
	}
	if args[0] == "resume" || args[0] == "doctor" {
		return reviewTarget(ctx, args[0], args[1:], out, stderr)
	}
	if args[0] == "cloud" {
		return cloud(ctx, args[1:], out, stderr)
	}
	if args[0] == "provision" {
		return provisionImage(ctx, args[1:], out, stderr)
	}
	if args[0] == "partition" {
		return partition(ctx, args[1:], out, stderr)
	}
	if args[0] == "disks" {
		return disks(ctx, args[1:], out, stderr)
	}
	if args[0] == "guide" {
		return guide(ctx, args[1:], os.Stdin, out, stderr)
	}
	if args[0] == "install" {
		return guided(ctx, args[1:], out, stderr)
	}
	if args[0] == "kernel" {
		return kernelReview(ctx, args[1:], out, stderr)
	}
	if args[0] == "first-boot" {
		return firstBoot(ctx, args[1:], out, stderr)
	}
	if args[0] != "plan" {
		fmt.Fprint(stderr, usage)
		return 2
	}
	fs := flag.NewFlagSet("plan", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, usage) }
	var o plan.Options
	fs.StringVar(&o.Target, "target", "", "mounted destination")
	fs.StringVar(&o.Stage3, "stage3", "", "new installation archive")
	fs.StringVar(&o.Stage4, "stage4", "", "backup archive")
	fs.StringVar(&o.SHA512, "sha512", "", "trusted archive checksum")
	js := fs.Bool("json", false, "emit JSON")
	ui := fs.Bool("tui", false, "interactive review")
	if err := fs.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() != 0 || o.Target == "" || *js && *ui || o.Stage3 != "" && o.Stage4 != "" || o.SHA512 != "" && o.Stage3 == "" && o.Stage4 == "" {
		fs.Usage()
		return 2
	}
	r, err := plan.Review(ctx, o)
	if err == nil {
		switch {
		case *js:
			err = json.NewEncoder(out).Encode(r)
		case *ui:
			err = interactive(ctx, r, out)
		default:
			_, err = io.WriteString(out, render(r, 0))
		}
	}
	if err != nil {
		fmt.Fprintf(stderr, "awaken: %q\n", err.Error())
		return 1
	}
	if r.Blocked {
		return 1
	}
	return 0
}

func render(r plan.Report, page int) string {
	var b strings.Builder
	status := "Review required"
	if r.Blocked {
		status = "Blocked"
	}
	fmt.Fprintf(&b, "%s  |  Read-only plan  |  No changes made\n", status)
	if page == 0 || page == 1 {
		t := r.Target
		fmt.Fprintf(&b, "\nDestination  %q\n", t.Path)
		if t.Mount != nil {
			m := t.Mount
			access := "read-write"
			if m.ReadOnly {
				access = "read-only"
			}
			fmt.Fprintf(&b, "  %s  |  device %s  |  mount %d  |  %s\n  Filesystem root %q  |  %.2f GiB available\n", m.Filesystem, m.Device, m.ID, access, m.Root, float64(t.Available)/(1<<30))
		}
		for _, m := range t.Nested {
			fmt.Fprintf(&b, "  Nested mount %q (%s)\n", m.Path, m.Filesystem)
		}
		if !t.Occupied {
			fmt.Fprintln(&b, "  Directory is empty.")
		}
	}
	if page == 0 || page == 2 {
		if s := r.Source; s != nil {
			fmt.Fprintf(&b, "\n%s  %q\n", s.Kind, s.Path)
			if s.DigestMatched {
				fmt.Fprintln(&b, "  SHA-512 matches the supplied digest.")
			}
			fmt.Fprintf(&b, "  %d package records  |  %d world entries  |  %.2f GiB in regular files\n", s.Packages, s.World, float64(s.FileBytes)/(1<<30))
			if s.Profile != "" {
				fmt.Fprintf(&b, "  Profile %q\n", s.Profile)
			}
			for _, path := range s.Separate {
				fmt.Fprintf(&b, "  No archived contents for %q\n", path)
			}
		} else {
			fmt.Fprintln(&b, "\nDestination check only. No archive reviewed.")
		}
	}
	if page == 0 || page == 3 {
		for _, level := range []string{"block", "review"} {
			for _, f := range r.Findings {
				if f.Severity == level {
					fmt.Fprintf(&b, "\n  %-6s  %s\n", strings.ToUpper(level), f.Advice)
				}
			}
		}
		if len(r.Findings) == 0 {
			fmt.Fprintln(&b, "\nConfirm the device and choose a trusted installation archive or backup.")
		}
	}
	return b.String()
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	rc := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(rc)
}
