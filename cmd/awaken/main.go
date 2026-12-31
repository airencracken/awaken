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

const usage = `Awaken  |  Bring Gentoo to life

  awaken plan --target /mnt/gentoo [--json | --tui]

Check a mounted destination.
Read-only preview. No formatting, extraction, package changes, or boot edits.
Exit 0 for a review, 1 for a blocker or inspection error, 2 for usage.
`

func run(ctx context.Context, args []string, out, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "--help" || args[0] == "help" || args[0] == "-h" {
		fmt.Fprint(out, usage)
		return 0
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
	js := fs.Bool("json", false, "emit JSON")
	ui := fs.Bool("tui", false, "interactive review")
	if err := fs.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() != 0 || o.Target == "" || *js && *ui {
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
