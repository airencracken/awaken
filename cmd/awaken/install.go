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
	"strings"

	"github.com/airencracken/awaken/internal/stage"
	"golang.org/x/term"
)

const guidedHelp = `awaken install --profile FILE --target DIR --from BUNDLE [--authorized-key FILE]
  [--allow-root-key] [--grow-root] [--apply] [--json | --tui]
awaken install --target DIR --from BUNDLE --hostname NAME --user LOGIN
  --network offline|dhcp [--console-passwords] [--authorized-key FILE | --nocloud [--grow-root]]
  [--allow-root-key] [--apply] [--json | --tui]

Finish a trusted amd64 stage3. Select --init openrc (default) or --init systemd. Mount root,
ext4 /boot and FAT /boot/efi first. Preview by default. Apply runs target
programs as root, creates a wheel user, saves the original fstab, writes
UUID mounts, and publishes the kernel and unsigned GRUB UEFI fallback.
No partitioning or formatting. Use --console-passwords for interactive
user and root passwords, or --authorized-key for key-only SSH with DHCP.
--allow-root-key also authorizes that Ed25519 key for root.
--nocloud installs a first-boot service for an Awaken CIDATA disk on vdb.
--grow-root expands the Awaken GPT root on vda at first boot. Install
resize2fs for ext4, xfs_growfs for XFS, or btrfs for single-device Btrfs.
`

func guided(ctx context.Context, args []string, out, diag io.Writer) int {
	f := flag.NewFlagSet("install", flag.ContinueOnError)
	f.SetOutput(diag)
	f.Usage = func() { fmt.Fprint(diag, guidedHelp) }
	var s stage.Settings
	f.StringVar(&s.Init, "init", "openrc", "init system")
	profile := f.String("profile", "", "machine profile from awaken guide")
	target := f.String("target", "", "mounted stage3")
	from := f.String("from", "", "kernel bundle")
	f.StringVar(&s.Hostname, "hostname", "", "machine name")
	f.StringVar(&s.User, "user", "", "new login")
	f.StringVar(&s.Network, "network", "", "offline or dhcp")
	f.StringVar(&s.KeyFile, "authorized-key", "", "Ed25519 public key")
	f.BoolVar(&s.Console, "console-passwords", false, "prompt for passwords")
	f.BoolVar(&s.AllowRoot, "allow-root-key", false, "also allow root SSH by key")
	f.BoolVar(&s.NoCloud, "nocloud", false, "defer SSH login to an Awaken seed disk")
	f.BoolVar(&s.GrowRoot, "grow-root", false, "grow the template root on first boot")
	apply := f.Bool("apply", false, "configure the target")
	js := f.Bool("json", false, "JSON")
	ui := f.Bool("tui", false, "terminal review")
	if err := f.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if f.NArg() != 0 || *target == "" || *from == "" || *js && *ui {
		f.Usage()
		return 2
	}
	fail := func(err error) int {
		if *js {
			_ = json.NewEncoder(out).Encode(map[string]string{"schema": "awaken.install-error/v1", "error": err.Error()})
		}
		fmt.Fprintf(diag, "awaken install: %q\n", err.Error())
		return 1
	}
	var machine stage.Profile
	if *profile != "" {
		var conflict string
		f.Visit(func(opt *flag.Flag) {
			switch opt.Name {
			case "init", "hostname", "user", "network", "console-passwords", "nocloud":
				conflict = opt.Name
			}
		})
		if conflict != "" {
			return fail(fmt.Errorf("--%s comes from --profile. Edit the profile with awaken guide", conflict))
		}
		var err error
		machine, err = stage.ReadProfile(*profile)
		if err != nil {
			return fail(err)
		}
		s, err = machine.Settings(s.KeyFile, s.AllowRoot, s.GrowRoot)
		if err != nil {
			return fail(err)
		}
	}
	if s.Console && *apply && !term.IsTerminal(int(os.Stdin.Fd())) {
		return fail(errors.New("console passwords require an interactive terminal"))
	}
	r, err := stage.Guide(ctx, *from, *target, s, nil, diag)
	if err != nil {
		return fail(err)
	}
	if *profile != "" {
		if err := machine.CheckBoot(r.Boot); err != nil {
			return fail(err)
		}
	}
	if *ui {
		ok, err := reviewAction(ctx, describeGuided(r), *apply, out)
		if err != nil {
			return fail(err)
		}
		if !ok && *apply {
			fmt.Fprintln(out, "Cancelled. No changes made.")
			return 0
		}
	}
	if *apply {
		r, err = stage.Guide(ctx, *from, *target, s, &r, diag)
		if err != nil {
			return fail(err)
		}
	}
	if *js {
		err = json.NewEncoder(out).Encode(r)
	} else {
		_, err = io.WriteString(out, describeGuided(r))
	}
	if err != nil {
		return 1
	}
	return 0
}

func describeGuided(r stage.Guided) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Gentoo %s  |  %s  |  %s networking\nNew wheel account  %s\n", r.Init, r.Hostname, r.Network, r.User)
	if r.Console {
		fmt.Fprintln(&b, "Local passwords for the new user and root")
	}
	if r.NoCloud {
		fmt.Fprintln(&b, "First boot installs the hostname and SSH key from read-only CIDATA on /dev/vdb.")
		if r.GrowRoot {
			fmt.Fprintf(&b, "First boot will expand /dev/vda3 and its %s filesystem to fill the disk.\n", r.Boot.Mounts[0].Filesystem)
		}
	} else if r.KeyID != "" {
		fmt.Fprintln(&b, "Key-only SSH  "+r.KeyID)
	}
	if r.NoCloud || r.KeyID != "" {
		if r.AllowRoot {
			fmt.Fprintln(&b, "Root SSH enabled with the login key")
		} else {
			fmt.Fprintln(&b, "Root SSH disabled")
		}
	}
	if !r.AllowRoot && !r.Console {
		fmt.Fprintln(&b, "No administrator login configured. Wheel membership alone does not grant root.")
	}
	fmt.Fprintf(&b, "\nPersistent mounts  |  original saved as /etc/fstab.awaken-original on apply\n%s\n", r.Fstab)
	if !r.Applied {
		fmt.Fprintln(&b, "Apply runs the target's account tools as root. Use a trusted stage3.")
	}
	return b.String() + describe(r.Boot)
}
