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

	"github.com/airencracken/awaken/internal/plan"
	"github.com/airencracken/awaken/internal/stage"
	"github.com/airencracken/gentooling/storage"
)

const guideUsage = `awaken guide [--save NEW_FILE] [--tui]
awaken guide --profile FILE [--edit | --json | --tui] [--save NEW_FILE]
awaken guide --batch --hostname NAME --user LOGIN [--save NEW_FILE] [--json]
  [--storage luks-lvm|luks|lvm|plain] [--lv VG/LV] [--fs xfs|ext4|btrfs] [--subvol PATH]
  [--loader grub-efi|grub-bios|extlinux] [--table gpt|mbr] [--kernel binary|custom]
  [--initramfs maize|dracut|genkernel] [--init openrc|systemd] [--network dhcp|offline]
  [--login console|ssh|console-ssh|nocloud] [--session console|x-elogind|x-no-elogind]

Optional storage estimate for an empty disk, without probing any drives
  --disk-size 512GB [--root-size auto|128GiB]   custom root size needs LVM
  --disk /dev/NAME instead of --disk-size checks live capacity and samples the disk read-only. Run awaken disks first.
  Disk and root sizes are estimates for this run. --save retains the LV name.

Optional checks for any plan
  --target DIR [--stage3 FILE --sha512 HEX]   before extraction
  --kernel-config FILE                        check an amd64 kernel

Without flags, answer one question at a time. --json implies batch mode.
Only --save writes a file. A profile contains choices, never disk names,
keys, passwords, or approval to apply changes. Use install --profile to
preview the final installation after preparing the stage and boot bundle.
`

type guideStep struct {
	Title    string     `json:"title"`
	Handbook string     `json:"handbook"`
	Advice   []string   `json:"advice"`
	Commands [][]string `json:"preview_argv,omitempty"`
}

type guideReport struct {
	Schema      string           `json:"schema"`
	Machine     stage.Profile    `json:"machine"`
	Boot        plan.FirstBoot   `json:"first_boot"`
	Destination *plan.Report     `json:"destination,omitempty"`
	Steps       []guideStep      `json:"steps"`
	Blocked     bool             `json:"blocked"`
	Disk        *diskReport      `json:"disk_review,omitempty"`
	Layout      *plan.Layout     `json:"layout,omitempty"`
	Stack       *stage.RootStack `json:"mounted_root,omitempty"`
	Saved       string           `json:"saved,omitempty"`
}

func guide(ctx context.Context, args []string, in io.Reader, out, diag io.Writer) int {
	f := flag.NewFlagSet("guide", flag.ContinueOnError)
	f.SetOutput(diag)
	f.Usage = func() { fmt.Fprint(diag, guideUsage) }
	w := interview{machine: stage.Profile{Schema: stage.ProfileSchema}}
	p := &w.machine
	profile := f.String("profile", "", "existing machine profile")
	save := f.String("save", "", "new output profile")
	batch := f.Bool("batch", false, "skip questions")
	edit := f.Bool("edit", false, "revisit saved choices")
	js := f.Bool("json", false, "JSON plan")
	ui := f.Bool("tui", false, "terminal interview")
	config := f.String("kernel-config", "", "kernel config to check")
	var dest plan.Options
	f.StringVar(&dest.Target, "target", "", "empty mount")
	f.StringVar(&dest.Stage3, "stage3", "", "trusted stage3")
	f.StringVar(&dest.SHA512, "sha512", "", "stage3 digest")
	disk := f.String("disk", "", "whole device from awaken disks")
	f.StringVar(&w.disk, "disk-size", "", "empty disk capacity")
	f.StringVar(&w.root, "root-size", "auto", "estimated root LV size")
	f.StringVar(&p.Hostname, "hostname", "", "machine name")
	f.StringVar(&p.User, "user", "", "wheel login")
	f.StringVar(&p.Init, "init", "openrc", "init system")
	f.StringVar(&p.Network, "network", "dhcp", "network")
	f.StringVar(&p.Login, "login", "console", "access")
	f.StringVar(&p.Storage, "storage", plan.Storage[0], "root storage")
	f.StringVar(&p.LV, "lv", "", "root volume group and logical volume")
	f.StringVar(&p.FS, "fs", plan.Filesystems[0], "root filesystem")
	f.StringVar(&p.Subvol, "subvol", "", "Btrfs subvolume")
	f.StringVar(&p.Table, "table", "gpt", "partition table")
	f.StringVar(&p.Loader, "loader", plan.Loaders[0], "boot loader")
	f.StringVar(&p.Kernel, "kernel", plan.Kernels[0], "first kernel")
	f.StringVar(&p.Initramfs, "initramfs", "", "generator")
	f.StringVar(&p.Session, "session", plan.Sessions[0], "later session")
	if err := f.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if p.Table == "" || f.NArg() != 0 || *ui && (*js || *batch) || *edit && (*profile == "" || *js || *batch) ||
		dest.Stage3 != "" && dest.Target == "" || dest.Stage3 == "" && dest.SHA512 != "" {
		f.Usage()
		return 2
	}
	fail := func(err error) int {
		if *js {
			_ = json.NewEncoder(out).Encode(map[string]string{"schema": "awaken.guide-error/v1", "error": err.Error()})
		}
		fmt.Fprintf(diag, "awaken guide: %q\n", err.Error())
		return 1
	}
	for _, name := range []string{*disk, *profile, *save, *config, dest.Target, dest.Stage3} {
		if strings.IndexFunc(name, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
			return fail(errors.New("choose printable paths"))
		}
	}
	var err error
	if *profile != "" {
		var conflict string
		f.Visit(func(opt *flag.Flag) {
			switch opt.Name {
			case "init", "hostname", "user", "network", "login", "storage", "lv", "fs", "subvol", "loader", "table", "kernel", "initramfs", "session":
				conflict = opt.Name
			}
		})
		if conflict != "" {
			return fail(fmt.Errorf("--%s conflicts with --profile. Use --edit to change saved choices", conflict))
		}
		*p, err = stage.ReadProfile(*profile)
		if *edit || *ui {
			p.Table = p.Choices().TableType()
		}
	} else {
		if p.LV == "" {
			p.LV = p.Choices().Volume()
		}
		p.Initramfs, err = plan.Initramfs(p.Kernel, p.Initramfs)
	}
	if err != nil {
		return fail(err)
	}
	var review *diskReport
	if *disk != "" {
		if w.disk != "" || dest.Target != "" {
			return fail(errors.New("choose one of --disk, --disk-size, or --target"))
		}
		d, err := scanDisks(ctx, *disk, false)
		if err != nil {
			return fail(err)
		}
		if len(d.Disks[0].Blockers) == 0 {
			if err = probeDisk(&d, storage.ProbeDevice); err != nil {
				return fail(fmt.Errorf("%w. Use --disk-size for a hypothetical plan", err))
			}
		}
		review = &d
		if len(d.Disks[0].Blockers) > 0 {
			return blockedDisk(ctx, d, *js, *ui, out, diag)
		}
		w.disk = fmt.Sprintf("%dMiB", d.Disks[0].Layers[0].Bytes>>20)
	}
	if w.disk != "" {
		if dest.Target != "" {
			return fail(errors.New("use --disk-size before preparing a disk, or --target to check the mounted result"))
		}
		if _, err = plan.SizeMiB(w.disk); err != nil {
			return fail(err)
		}
	} else if w.root != "auto" {
		return fail(errors.New("--root-size needs --disk-size or --disk"))
	}
	if *ui || *edit || *profile == "" && !*batch && !*js {
		// Reject invalid prefilled values before displaying them in the terminal.
		check := *p
		if check.Hostname == "" {
			check.Hostname = "example"
		}
		if check.User == "" {
			check.User = "example"
		}
		if err = check.Validate(); err != nil {
			return fail(err)
		}
		original := *p
		var ok bool
		if *ui {
			ok, err = interactiveGuide(ctx, &w, out)
		} else {
			ok, err = w.prompt(in, out)
		}
		if err != nil {
			return fail(err)
		}
		if !ok {
			fmt.Fprintln(out, "Cancelled. No profile saved.")
			return 0
		}
		if *p != original {
			// Never direct an edited plan back to a stale machine file.
			*profile = ""
		}
	}
	if err = p.Validate(); err != nil {
		return fail(err)
	}
	var cfg plan.KernelConfig
	if *config != "" {
		cfg, err = plan.ReadKernelConfig(*config)
		if err != nil {
			return fail(err)
		}
	}
	boot, err := plan.FirstBootPlan(p.Choices(), cfg)
	if err != nil {
		return fail(err)
	}
	r := guideReport{Disk: review, Schema: "awaken.guide/v1", Machine: *p, Boot: boot, Blocked: boot.Blocked}
	if w.disk != "" {
		layout, err := p.Choices().Layout(w.disk, w.root)
		if err != nil {
			return fail(err)
		}
		r.Layout = &layout
	}
	if dest.Target != "" {
		d, err := plan.Review(ctx, dest)
		if err != nil {
			return fail(err)
		}
		if m := d.Target.Mount; m != nil && (m.Filesystem != p.FS || m.Root != "/"+p.Subvol) {
			d.Blocked = true
			d.Findings = append(d.Findings, plan.Finding{Code: "machine_root", Severity: "block", Advice: fmt.Sprintf("Mount the planned %s filesystem root %q before extraction.", p.FS, "/"+p.Subvol)})
		}
		if !d.Blocked && d.Target.Mount != nil {
			stack, err := stage.InspectRoot(*d.Target.Mount, p.Choices())
			if err != nil {
				d.Blocked = true
				d.Findings = append(d.Findings, plan.Finding{Code: "storage_layers", Severity: "block", Advice: err.Error()})
			} else {
				r.Stack = &stack
			}
		}
		r.Destination = &d
		r.Blocked = r.Blocked || d.Blocked
	}
	if err = ctx.Err(); err != nil {
		return fail(err)
	}
	if *save != "" && !r.Blocked {
		if r.Destination != nil {
			if err = outsideTarget(r.Destination.Target.Path, *save); err != nil {
				return fail(err)
			}
		}
		if err = p.Save(*save); err != nil {
			return fail(err)
		}
		r.Saved = *save
		*profile = *save
	}
	r.buildSteps(*profile, dest.Target)
	if *js {
		err = json.NewEncoder(out).Encode(r)
	} else {
		text := r.text()
		if *ui {
			_, err = reviewAction(ctx, text, false, out)
		}
		if err == nil {
			_, err = io.WriteString(out, text)
		}
	}
	if err != nil {
		return fail(err)
	}
	if r.Blocked {
		return 1
	}
	return 0
}

// A verified empty root must stay empty until the stage is extracted.
func outsideTarget(target, save string) error {
	parent, err := filepath.Abs(filepath.Dir(save))
	if err != nil {
		return err
	}
	parent, err = filepath.EvalSymlinks(parent)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(target, parent)
	if err != nil || rel == "." || filepath.IsLocal(rel) {
		return errors.New("save the machine profile outside the installation target")
	}
	return nil
}

func (r *guideReport) buildSteps(file, target string) {
	if target == "" {
		target = "/mnt/gentoo"
	}
	p, b := r.Machine, &r.Boot
	step := func(title, chapter string, advice ...string) *guideStep {
		r.Steps = append(r.Steps, guideStep{Title: title, Handbook: handbook + chapter, Advice: advice})
		return &r.Steps[len(r.Steps)-1]
	}
	live := step("Start on live media", "Networking",
		"Check firmware mode, the system clock, and network access. Keep rescue media and a verified backup available.",
		"If Maize is installed, use kernel watch to check for unbound devices on the live machine.")
	live.Commands = [][]string{{"ip", "-brief", "address"}, {"awaken", "disks"}, {"awaken", "kernel", "watch", "--once", "--unbound"}}
	storage := step("Prepare storage", "Disks", "Identify the intended disk by model and size. Partition and format manually. Never assume the first disk is the target.", strings.Join(b.Layers, " -> "))
	r.prepareStorage(storage)
	if l := r.Layout; l != nil && !r.Blocked && r.Destination == nil {
		preview := []string{"awaken", "provision", "--disk-size", fmt.Sprintf("%dMiB", l.Disk)}
		if file != "" {
			preview = append(preview, "--profile", file)
		} else {
			preview = append(preview, "--loader", p.Loader, "--table", l.Table, "--storage", p.Storage, "--fs", p.FS)
			if l.Volume != "" {
				preview = append(preview, "--lv", l.Volume)
			}
			if p.Subvol != "" {
				preview = append(preview, "--subvol", p.Subvol)
			}
		}
		if l.Volume != "" {
			preview = append(preview, "--root-size", fmt.Sprintf("%dMiB", l.Root))
		}
		storage.Advice = append(storage.Advice, "Optional rehearsal. Preview this storage budget on a new raw image before preparing physical disks.")
		storage.Commands = append(storage.Commands, preview)
		if file != "" && p.Login == "ssh" && p.Loader == "grub-efi" && !(p.Initramfs == "maize" && p.Storage == "lvm") {
			storage.Advice = append(storage.Advice, "To build a Gentoo image, stage the kernel bundle with a fresh UUID. Replace the placeholders below and review the SSH key fingerprint before applying.")
			storage.Commands = append(storage.Commands, append(append([]string{}, preview...), "--stage3", "STAGE3.tar.xz", "--sha512", "TRUSTED_SHA512", "--bundle", "BOOT_BUNDLE", "--authorized-key", "ED25519_PUBLIC_KEY"))
		}
	}
	if p.Subvol != "" {
		storage.Advice = append(storage.Advice, "Mount the Btrfs subvolume "+p.Subvol+" as root.")
	}
	stageStep := step("Verify the base system", "Stage", "Mount only the empty root at "+target+". Verify the Gentoo signature and use the trusted SHA-512. Extract the "+b.Baseline+" manually only after the checks pass.")
	if r.Destination == nil || r.Destination.Source == nil {
		check := []string{"awaken", "guide"}
		if file != "" {
			check = append(check, "--profile", file)
		} else {
			check = append(check, "--batch", "--hostname", p.Hostname, "--user", p.User, "--storage", p.Storage, "--fs", p.FS,
				"--loader", p.Loader, "--table", p.Choices().TableType(), "--kernel", p.Kernel, "--initramfs", p.Initramfs, "--network", p.Network, "--login", p.Login, "--session", p.Session)
			if p.Init == "systemd" {
				check = append(check, "--init", p.Init)
			}
			if p.LV != "" {
				check = append(check, "--lv", p.LV)
			}
			if p.Subvol != "" {
				check = append(check, "--subvol", p.Subvol)
			}
		}
		stageStep.Commands = [][]string{append(check, "--target", target, "--stage3", "STAGE3_FILE", "--sha512", "TRUSTED_DIGEST")}
	}
	base := step("Configure the base", "Base", "Set the profile, timezone, locale, and mirrors. Mount the boot filesystems before installing packages. Inside the prepared chroot, review these package.use settings and Arise previews against the target repository.")
	base.Advice = append(base.Advice, b.Use...)
	base.Commands = [][]string{b.Preview, b.Firmware, b.Kernel}
	k := step("Prepare a boot bundle", "Kernel", "Check storage drivers, firmware, and the initramfs. Replace uppercase placeholders. Run kernel staging from the live environment and review it before adding --apply.")
	if p.Kernel == "custom" {
		k.Commands = append(k.Commands, b.Tools.Review)
	}
	if len(b.Tools.Stage) > 0 {
		for _, argv := range [][]string{b.Tools.Stage, b.Tools.Install} {
			// Both kernel commands use flag/value pairs after the subcommand.
			for i := 3; i+1 < len(argv); i += 2 {
				switch argv[i] {
				case "--binary-root", "--target":
					argv[i+1] = target
				case "--luks-uuid":
					if r.Stack != nil && r.Stack.LUKSUUID != "" {
						argv[i+1] = r.Stack.LUKSUUID
					}
				case "--device":
					if r.Stack != nil {
						switch argv[i+1] {
						case "UUID=LUKS_UUID":
							if r.Stack.LUKSUUID != "" {
								argv[i+1] = "UUID=" + r.Stack.LUKSUUID
							}
						case "UUID=FILESYSTEM_UUID":
							if r.Stack.FilesystemUUID != "" {
								argv[i+1] = "UUID=" + r.Stack.FilesystemUUID
							}
						}
					}
				}
			}
		}
		if p.Subvol != "" {
			b.Tools.Stage = append(b.Tools.Stage, "--subvol", p.Subvol)
		}
		k.Commands = append(k.Commands, b.Tools.Stage)
	} else {
		k.Advice = []string{"Build or install the selected kernel and initramfs manually for legacy BIOS."}
	}
	login := step("Configure access and boot", "Bootloader", "Keep the original stage3 fstab and login configuration untouched for Awaken. Review every mount and the new account before adding --apply.")
	if p.Loader == "grub-efi" {
		cmd := []string{"awaken", "install", "--from", "NEW_DIR", "--target", target}
		if file != "" {
			cmd = append(cmd, "--profile", file)
		} else {
			cmd = append(cmd, "--hostname", p.Hostname, "--user", p.User, "--network", p.Network)
			if p.Login == "console" || p.Login == "console-ssh" {
				cmd = append(cmd, "--console-passwords")
			}
			if p.Login == "nocloud" {
				cmd = append(cmd, "--nocloud")
			}
		}
		if file == "" && p.Init == "systemd" {
			cmd = append(cmd, "--init", p.Init)
		}
		if p.NeedsKey() {
			cmd = append(cmd, "--authorized-key", "ED25519_PUBLIC_KEY")
		}
		b.Tools.Guided = cmd
		login.Commands = [][]string{cmd}
	} else {
		login.Advice = []string{"Manual installation required. Configure fstab, accounts, networking, and the selected BIOS bootloader using the Handbook."}
	}
	if p.Login == "nocloud" {
		login.Advice = append(login.Advice, "Attach a read-only CIDATA seed as /dev/vdb on first boot. SSH stays off without it.")
	}
	if p.NeedsKey() || p.Login == "nocloud" {
		b.Later = append([]string{"Test SSH as " + p.User + " with the matching private key. Verify the host key using a trusted console."}, b.Later...)
	}
	if p.Login == "ssh" || p.Login == "nocloud" {
		login.Advice = append(login.Advice, "No administrator login configured. Plan separate administrator access before rebooting.")
	}
	step("Check before reboot", "Finalizing", b.Checklist...)
	later := step("After first login", "Finalizing", b.Later...)
	later.Advice = append(later.Advice, b.LaterUse...)
	if len(b.LaterPreview) > 0 {
		later.Commands = [][]string{b.LaterPreview}
	}
}

func (r guideReport) text() string {
	var b strings.Builder
	w := interview{machine: r.Machine}
	fmt.Fprintf(&b, "Awaken  |  %s  |  Installation plan\n%s\n", r.Boot.Baseline, w.summary())
	if r.Blocked {
		fmt.Fprintln(&b, "Blocked. Resolve the checks below before continuing. No profile saved.")
	}
	if r.Saved != "" {
		fmt.Fprintf(&b, "Profile saved to %q\n", r.Saved)
	}
	if r.Disk != nil {
		fmt.Fprintln(&b, r.Disk.text())
	}
	if r.Destination != nil {
		fmt.Fprintln(&b, render(*r.Destination, 0))
	}
	for _, c := range r.Boot.Checks {
		if c.Status != "built-in" {
			fmt.Fprintf(&b, "  %s  %s  %s\n", strings.ToUpper(c.Status), c.Symbol, c.Reason)
		}
	}
	for i, s := range r.Steps {
		fmt.Fprintf(&b, "\n%d. %s\n", i+1, s.Title)
		for _, line := range s.Advice {
			fmt.Fprintln(&b, "  "+line)
		}
		for _, argv := range s.Commands {
			fmt.Fprintln(&b, "  $ "+command(argv))
		}
		fmt.Fprintln(&b, "  Handbook  "+s.Handbook)
	}
	return b.String()
}
