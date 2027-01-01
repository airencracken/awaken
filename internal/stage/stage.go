// SPDX-License-Identifier: GPL-3.0-only
package stage

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"github.com/airencracken/awaken/internal/plan"
	"golang.org/x/sys/unix"
)

const loader = "boot/efi/EFI/BOOT/BOOTX64.EFI"

var (
	devicePath = regexp.MustCompile(`^/dev/[A-Za-z0-9][A-Za-z0-9._+-]*$`)
	uuid       = regexp.MustCompile(`^[0-9A-Fa-f]{8}(-[0-9A-Fa-f]{4}){3}-[0-9A-Fa-f]{12}$`)
	subvolume  = regexp.MustCompile(`^[A-Za-z0-9_@+.-]+(/[A-Za-z0-9_@+.-]+)*$`)
	lvName     = regexp.MustCompile(`^[A-Za-z0-9_+][A-Za-z0-9_+.-]*/[A-Za-z0-9_+][A-Za-z0-9_+.-]*$`)
)

type Input struct {
	Label string `json:"label"`
	Path  string `json:"path"`
}

type Report struct {
	GenkernelCache string   `json:"genkernel_cache,omitempty"`
	Initramfs      string   `json:"initramfs"`
	Inputs         []Input  `json:"inputs"`
	Require        []string `json:"require_built_in,omitempty"`
	Serial         bool     `json:"serial"`
	Jobs           int      `json:"jobs,omitempty"`
	Subvol         string   `json:"subvolume,omitempty"`
	LV             string   `json:"logical_volume,omitempty"`
	LUKSUUID       string   `json:"luks_uuid,omitempty"`
	Encrypted      bool     `json:"encrypted"`
	Schema         string   `json:"schema"`
	Mode           string   `json:"mode"`
	Output         string   `json:"output"`
	Device         string   `json:"device"`
	FS             string   `json:"filesystem"`
	Steps          []string `json:"steps"`
	Applied        bool     `json:"applied"`
	Release        string   `json:"release,omitempty"`
	Boot           string   `json:"boot_directory,omitempty"`
	Loader         string   `json:"loader"`
}

func Preview(o Options) (Report, error) {
	r := Report{Schema: "awaken.kernel-stage/v1", Output: o.Output, Device: o.Device, FS: o.FS, Mode: "custom", Loader: loader, Subvol: o.Subvol, LV: o.LV, LUKSUUID: o.LUKSUUID, Encrypted: o.Cryptsetup != "" || o.LUKSUUID != ""}
	r.Serial = o.Serial
	for _, in := range []Input{
		{"Distribution", o.BinaryRoot}, {"Sources", o.Tree}, {"Config", o.Config}, {"Fragment", o.Fragment},
		{"BusyBox", o.BusyBox}, {"cryptsetup", o.Cryptsetup}, {"LVM", o.LVM}, {"GRUB modules", o.GrubDir},
	} {
		if in.Path != "" {
			r.Inputs = append(r.Inputs, in)
		}
	}
	if o.Output == "" || !(strings.HasPrefix(o.Device, "UUID=") && uuid.MatchString(o.Device[5:]) || devicePath.MatchString(o.Device)) || (o.FS != "xfs" && o.FS != "ext4" && o.FS != "btrfs") {
		return r, errors.New("provide --output DIR, --device DEVICE and --fs xfs, ext4 or btrfs")
	}
	if _, err := os.Lstat(o.Output); !os.IsNotExist(err) {
		return r, fmt.Errorf("choose a new output directory, cannot use %q", o.Output)
	}
	if o.Subvol != "" && (o.FS != "btrfs" || !subvolume.MatchString(o.Subvol) || filepath.Clean("/"+o.Subvol) != "/"+o.Subvol) {
		return r, errors.New("invalid Btrfs subvolume")
	}
	if o.LV != "" && !lvName.MatchString(o.LV) {
		return r, errors.New("use --lv VG/LV")
	}
	if o.Subvol == "." || o.Subvol == ".." {
		return r, errors.New("invalid Btrfs subvolume")
	}
	if o.BinaryRoot != "" {
		r.Mode = "binary"
	}
	generator, err := plan.Initramfs(r.Mode, o.Initramfs)
	if err != nil {
		return r, err
	}
	r.Initramfs = generator
	if o.GenkernelCache != "" {
		if generator != "genkernel" {
			return r, errors.New("--genkernel-cache requires --initramfs genkernel")
		}
		cache, err := openGenkernelCache(o.GenkernelCache, false)
		if err != nil {
			return r, err
		}
		cache.Close()
		r.GenkernelCache = o.GenkernelCache
	}
	if generator != "maize" && (!strings.HasPrefix(o.Device, "UUID=") || o.LUKSUUID != "" && !uuid.MatchString(o.LUKSUUID)) {
		return r, errors.New("this generator needs --device UUID=FILESYSTEM_UUID and a valid --luks-uuid if encrypted")
	}
	if o.LUKSUUID != "" && strings.EqualFold(o.Device, "UUID="+o.LUKSUUID) {
		return r, errors.New("use distinct UUIDs for the LUKS container and the inner filesystem")
	}
	if o.BinaryRoot != "" {
		r.Release = o.Release
		if !releaseName.MatchString(o.Release) {
			return r, errors.New("binary mode needs a valid --release")
		}
		if o.Tree != "" || o.Config != "" || o.Fragment != "" || o.BusyBox != "" || o.LVM != "" || o.Cryptsetup != "" || len(o.Require) > 0 {
			return r, errors.New("binary mode uses the installed config, modules, and dracut image. Omit source and Maize options")
		}
		r.Steps = []string{"Copy the distribution kernel, configuration, and matching installed modules", "Reuse the matching dracut image. Verify its drivers and root settings before booting"}
	} else {
		if o.Release != "" || o.Tree == "" || o.Config == "" || o.Jobs < 1 || o.Jobs > 1024 {
			return r, errors.New("custom mode needs --kernel-tree, --config and 1 to 1024 jobs. Omit --release")
		}
		r.Require, r.Jobs = o.Require, o.Jobs
		r.Steps = []string{"Resolve the seed and optional fragment in a private build directory"}
		const compile = "Build bzImage and configured modules, install modules and run depmod in staging"
		switch r.Initramfs {
		case "maize":
			if o.LUKSUUID != "" || o.BusyBox == "" || (o.LV == "") != (o.LVM == "") {
				return r, errors.New("Maize needs --busybox and paired --lvm and --lv for LVM. Use --cryptsetup for LUKS")
			}
			r.Steps = append(r.Steps, "Check early boot requirements with Maize before compiling", compile, "Generate a Maize initramfs with built-in early drivers")
		case "dracut", "genkernel":
			if o.BusyBox != "" || o.LVM != "" || o.Cryptsetup != "" {
				return r, fmt.Errorf("%s uses tools from the build environment. Omit --busybox, --lvm and --cryptsetup", generator)
			}
			r.Steps = append(r.Steps, "Check "+generator+" and kernel support for the selected root", compile, "Generate a "+generator+" image for the staged release. Inspect early drivers and firmware")
		}
	}
	r.Steps = append(r.Steps, "Build standalone x86_64 GRUB for the UEFI fallback path", "Publish a new boot tree without changing firmware or mounted boot files")
	return r, nil
}

func Stage(ctx context.Context, o Options, log io.Writer) (Report, error) {
	return stage(ctx, o, log, execute)
}

func stage(ctx context.Context, o Options, log io.Writer, run runner) (Report, error) {
	r, err := Preview(o)
	if err != nil {
		return r, err
	}
	if o.GenkernelCache != "" {
		cache, err := openGenkernelCache(o.GenkernelCache, true)
		if err != nil {
			return r, err
		}
		defer cache.Close()
	}
	dest, err := filepath.Abs(o.Output)
	if err != nil {
		return r, err
	}
	parent := filepath.Dir(dest)
	work, err := os.MkdirTemp(parent, ".awaken-")
	if err != nil {
		return r, err
	}
	defer os.RemoveAll(work)
	dir := filepath.Join(work, "build")
	root := filepath.Join(work, "root")
	if err = os.Mkdir(dir, 0700); err != nil {
		return r, err
	}
	if err = os.Mkdir(root, 0700); err != nil {
		return r, err
	}
	// Random loader paths disambiguate release-identical removable media.
	var id [12]byte
	if _, err = rand.Read(id[:]); err != nil {
		return r, err
	}
	r.Boot = "boot/awaken-" + hex.EncodeToString(id[:])
	boot := filepath.Join(root, r.Boot)
	if err = os.MkdirAll(boot, 0755); err != nil {
		return r, err
	}
	var entry string
	if r.Mode == "custom" {
		r.Release, err = build(ctx, o, dir, root, log, run, func(config string) error {
			// Run with the same restricted environment as the final loader
			// build. Looking up the executable misses unavailable libraries.
			if e := run(ctx, dir, log, "grub-mkstandalone", "--version"); e != nil {
				return fmt.Errorf("cannot start GRUB before kernel compilation: %w", e)
			}
			if r.Initramfs != "maize" {
				v, e := resolved(dir, nil)
				if e != nil {
					return e
				}
				if _, e = earlyDrivers(o, v); e != nil {
					return e
				}
				if r.Initramfs == "genkernel" {
					return checkGenkernel(ctx, dir, log, run)
				}
				return run(ctx, dir, log, "dracut", "--version")
			}
			_, e := maize(ctx, o, dir, boot, config, false, run)
			return e
		})
		if err != nil {
			return r, err
		}
		if err = copyFile(filepath.Join(dir, "arch/x86/boot/bzImage"), filepath.Join(boot, "linux")); err != nil {
			return r, err
		}
		cfg := filepath.Join(root, "boot/config-"+r.Release)
		if err = copyFile(filepath.Join(dir, ".config"), cfg); err != nil {
			return r, err
		}
		switch r.Initramfs {
		case "genkernel":
			entry, err = genkernel(ctx, o, dir, root, boot, r.Release, log, run)
		case "dracut":
			entry, err = dracut(ctx, o, dir, root, boot, r.Release, log, run)
		default:
			entry, err = maize(ctx, o, dir, boot, cfg, true, run)
		}
	} else {
		entry, err = distribution(ctx, o, root, boot)
	}
	if err != nil {
		return r, err
	}
	if err = checkImage(filepath.Join(boot, "linux"), r.Release); err != nil {
		return r, err
	}
	if err = grub(ctx, o, root, dir, boot, entry, log, run); err != nil {
		return r, err
	}
	if err = seal(ctx, root, r); err != nil {
		return r, err
	}
	if err = ctx.Err(); err != nil {
		return r, err
	}
	if err = unix.Renameat2(unix.AT_FDCWD, root, unix.AT_FDCWD, dest, unix.RENAME_NOREPLACE); err != nil {
		return r, fmt.Errorf("publish new tree: %w", err)
	}
	r.Applied = true
	return r, nil
}

func maize(ctx context.Context, o Options, dir, boot, config string, write bool, run runner) (string, error) {
	base := "/" + filepath.Base(boot)
	args := []string{"boot", "--json", "--kernel-config", config, "--busybox", o.BusyBox, "--device", o.Device, "--fs", o.FS, "--loader", "grub", "--linux", base + "/linux", "--initrd", base + "/initramfs"}
	for _, pair := range [][2]string{{"--cryptsetup", o.Cryptsetup}, {"--lvm", o.LVM}, {"--lv", o.LV}, {"--subvol", o.Subvol}} {
		if pair[1] != "" {
			args = append(args, pair[0], pair[1])
		}
	}
	for _, symbol := range o.Require {
		args = append(args, "--require-built-in", symbol)
	}
	image := filepath.Join(boot, "initramfs")
	if write {
		args = append(args, "--output", image)
	}
	var b bytes.Buffer
	err := run(ctx, dir, &b, "maize", args...)
	var report struct {
		Schema, Entry, Device string
		Created               bool
		Kernel                *struct {
			Missing []string `json:"missing"`
		} `json:"kernel_check"`
	}
	parseErr := json.Unmarshal(b.Bytes(), &report)
	if parseErr == nil && report.Kernel != nil && len(report.Kernel.Missing) > 0 {
		return "", fmt.Errorf("Maize needs built-in drivers: %s", strings.Join(report.Kernel.Missing, ", "))
	}
	if err != nil {
		return "", fmt.Errorf("%w: %.500s", err, b.String())
	}
	if parseErr != nil || report.Schema != "maize.boot/v1" || report.Kernel == nil || report.Kernel.Missing == nil || report.Device != o.Device || report.Entry == "" || report.Created != write {
		return "", errors.New("unexpected Maize boot report. Check maize boot --help")
	}
	if write {
		if err := nonempty(image); err != nil {
			return "", err
		}
	}
	return report.Entry, nil
}

func grub(ctx context.Context, o Options, root, dir, boot, entry string, log io.Writer, run runner) error {
	// Both paths in the entry are relative to a separate /boot filesystem.
	cfg := "set timeout=3\nsearch --no-floppy --file --set=root /" + filepath.Base(boot) + "/linux\n"
	if o.Serial {
		cfg = "serial --speed=115200\nterminal_output serial\n" + cfg
		entry = strings.Replace(entry, " rootfstype=", " console=ttyS0,115200 rootfstype=", 1)
	}
	cfg += entry + "\n"
	if err := os.WriteFile(filepath.Join(boot, "grub.cfg"), []byte(cfg), 0644); err != nil {
		return err
	}
	dest := filepath.Join(root, loader)
	if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
		return err
	}
	args := []string{"-O", "x86_64-efi", "--locales=", "--fonts=", "--themes=", "--modules=part_gpt part_msdos fat ext2 search search_fs_file linux normal serial terminal"}
	if o.GrubDir != "" {
		args = append(args, "-d", o.GrubDir)
	}
	// A relative graft avoids passing user paths through GRUB's graft syntax.
	args = append(args, "-o", dest, "boot/grub/grub.cfg=grub.cfg")
	if err := run(ctx, boot, log, "grub-mkstandalone", args...); err != nil {
		return err
	}
	return nonempty(dest)
}

func nonempty(path string) error {
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() || st.Size() == 0 {
		return fmt.Errorf("expected nonempty regular file %q", path)
	}
	return nil
}

func copyFile(src, dest string) error {
	in, err := os.OpenFile(src, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() {
		return fmt.Errorf("not a regular file: %q", src)
	}
	out, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return err
	}
	_, e := io.Copy(out, in)
	return errors.Join(e, out.Sync(), out.Close())
}
