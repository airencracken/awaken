// SPDX-License-Identifier: GPL-3.0-only
package stage

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"

	"golang.org/x/sys/unix"
)

// The cache contains executable build inputs. Require an explicit private
// directory, and serialize Awaken writers without creating lock files.
func openGenkernelCache(path string, lock bool) (*os.File, error) {
	if !buildPath.MatchString(path) || filepath.Clean(path) != path {
		return nil, fmt.Errorf("use an absolute genkernel cache path without spaces or shell metacharacters")
	}
	fd, err := unix.Openat2(unix.AT_FDCWD, path, &unix.OpenHow{
		Flags:   unix.O_RDONLY | unix.O_DIRECTORY | unix.O_CLOEXEC,
		Resolve: unix.RESOLVE_NO_SYMLINKS,
	})
	if err != nil {
		return nil, fmt.Errorf("open genkernel cache %q: %w", path, err)
	}
	f := os.NewFile(uintptr(fd), path)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		f.Close()
		return nil, err
	}
	if st.Uid != uint32(os.Geteuid()) || st.Mode&0777 != 0700 {
		f.Close()
		return nil, fmt.Errorf("use a dedicated genkernel cache owned by the current user with mode 0700")
	}
	if lock {
		if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
			f.Close()
			return nil, fmt.Errorf("cannot lock genkernel cache %q for this build: %w", path, err)
		}
	}
	return f, nil
}

// genkernel sources its config even for --version. Never source a migration
// input or the live machine's genkernel.conf during staging.
func checkGenkernel(ctx context.Context, dir string, log io.Writer, run runner) error {
	const config = "GK_SHARE=/usr/share/genkernel\nDISTDIR=${GK_SHARE}/distfiles\nNOCOLOR=true\n"
	name := filepath.Join(dir, "awaken-genkernel.conf")
	if err := os.WriteFile(name, []byte(config), 0600); err != nil {
		return err
	}
	return run(ctx, dir, log, "genkernel", "--config="+name, "--version")
}

func genkernel(ctx context.Context, o Options, dir, root, boot, release string, log io.Writer, run runner) (string, error) {
	v, err := resolved(dir, nil)
	if err != nil {
		return "", err
	}
	if _, err = earlyDrivers(o, v); err != nil {
		return "", err
	}
	work, err := os.MkdirTemp(filepath.Dir(dir), "genkernel-")
	if err != nil {
		return "", err
	}
	for _, name := range []string{"boot", "cache", "tmp"} {
		if err := os.Mkdir(filepath.Join(work, name), 0700); err != nil {
			return "", err
		}
	}
	cache := o.GenkernelCache
	if cache == "" {
		cache = filepath.Join(work, "cache")
	}
	// genkernel 4 ignores --kernel-modules-prefix with --no-install.
	// Install only the initramfs into an empty, private boot directory.
	args := []string{"--config=" + filepath.Join(dir, "awaken-genkernel.conf"),
		"--kerneldir=" + o.Tree, "--kernel-outputdir=" + dir, "--kernel-config=" + filepath.Join(dir, ".config"),
		"--kernel-modules-prefix=" + root, "--bootdir=" + filepath.Join(work, "boot"),
		"--cachedir=" + cache, "--no-clear-cachedir", "--tmpdir=" + filepath.Join(work, "tmp"),
		"--logfile=" + filepath.Join(work, "genkernel.log"), "--makeopts=-j" + strconv.Itoa(o.Jobs),
		"--install", "--no-mountboot", "--no-symlink", "--no-save-config", "--no-bootloader",
		"--no-clean", "--no-mrproper", "--no-module-rebuild", "--microcode=no",
		"--initramfs-filename=initramfs-%%KV%%"}
	toggle := func(name string, on bool) {
		if !on {
			name = "no-" + name
		}
		args = append(args, "--"+name)
	}
	toggle("luks", o.LUKSUUID != "")
	toggle("lvm", o.LV != "")
	toggle("btrfs", o.FS == "btrfs")
	toggle("ramdisk-modules", v["CONFIG_MODULES"] == "y")
	toggle("firmware", v["CONFIG_MODULES"] == "y")
	if v["CONFIG_RD_GZIP"] == "y" {
		args = append(args, "--compress-initramfs-type=gzip")
	} else {
		args = append(args, "--no-compress-initramfs")
	}
	if err = run(ctx, dir, log, "genkernel", append(args, "initramfs")...); err != nil {
		return "", err
	}
	image := filepath.Join(work, "boot", "initramfs-"+release)
	if err = nonempty(image); err != nil {
		return "", fmt.Errorf("expected genkernel image for %s: %w", release, err)
	}
	if err = os.Rename(image, filepath.Join(boot, "initramfs")); err != nil {
		return "", err
	}
	return externalEntry(o, boot), nil
}
