// SPDX-License-Identifier: GPL-3.0-only
package stage

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const dracutSeed = seed + "CONFIG_BINFMT_ELF=y\nCONFIG_BINFMT_SCRIPT=y\nCONFIG_DEVTMPFS=y\nCONFIG_PROC_FS=y\nCONFIG_SYSFS=y\nCONFIG_TMPFS=y\nCONFIG_RD_GZIP=y\nCONFIG_BLK_DEV_DM=m\nCONFIG_DM_CRYPT=m\nCONFIG_BTRFS_FS=m\n"

func dracutFixture(t *testing.T) Options {
	o := custom(t)
	o.Initramfs, o.BusyBox, o.Device = "dracut", "", device
	o.FS, o.Subvol, o.LV, o.LUKSUUID = "btrfs", "@/root", "vg0/root", "0b147d74-b004-48f0-839b-804ea360edc1"
	put(t, o.Config, dracutSeed)
	return o
}

func TestDracutPipeline(t *testing.T) {
	for _, failure := range []string{"", "missing", "build", "empty", "builtin"} {
		t.Run("case-"+failure, func(t *testing.T) {
			o := dracutFixture(t)
			o.Require = []string{"CONFIG_EXT4_FS"}
			if failure == "builtin" {
				o.Require = []string{"BTRFS_FS"}
			}
			var calls []string
			other := tools(t, "", &calls)
			run := func(ctx context.Context, dir string, out io.Writer, name string, args ...string) error {
				if name != "dracut" {
					return other(ctx, dir, out, name, args...)
				}
				if slices.Equal(args, []string{"--version"}) {
					calls = append(calls, "check")
					if failure == "missing" {
						return os.ErrNotExist
					}
					return nil
				}
				calls = append(calls, "dracut")
				for _, arg := range []string{"--no-hostonly", "--no-hostonly-cmdline", "--no-uefi", "--gzip", "--kver", "7.3-test", "--kmoddir", filepath.Join(filepath.Dir(dir), "root/lib/modules/7.3-test"), "--add-drivers", "btrfs dm_mod dm_crypt", "crypt", "lvm"} {
					if !slices.Contains(args, arg) {
						t.Fatal(arg, args)
					}
				}
				if failure == "build" {
					return errors.New("image failed")
				}
				body := "dracut cpio"
				if failure == "empty" {
					body = ""
				}
				put(t, args[len(args)-1], body)
				return nil
			}
			r, err := stage(t.Context(), o, io.Discard, run)
			if failure != "" {
				if err == nil || slices.Contains(calls, "grub-mkstandalone") {
					t.Fatal(err, calls)
				}
				if (failure == "missing" || failure == "builtin") && slices.Contains(calls, "bzImage") {
					t.Fatal(calls)
				}
				if _, err := os.Lstat(o.Output); !os.IsNotExist(err) {
					t.Fatal("partial output")
				}
				return
			}
			if err != nil || r.Initramfs != "dracut" || !slices.Equal(calls, []string{"olddefconfig", "check-grub", "check", "bzImage", "modules_install", "depmod", "dracut", "grub-mkstandalone"}) {
				t.Fatal(err, calls)
			}
			cfg, err := os.ReadFile(filepath.Join(o.Output, r.Boot, "grub.cfg"))
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{"root=" + device, "rd.luks.uuid=luks-" + o.LUKSUUID, "rd.lvm.lv=vg0/root", "rootflags=subvol=@/root"} {
				if !slices.Contains(strings.Fields(string(cfg)), want) {
					t.Fatal(want, string(cfg))
				}
			}
			report, err := install(t.Context(), o.Output, mounts(t, o.FS), nil, fixtureDevice)
			if err != nil || report.Initramfs != "dracut" || report.Mode != "custom" || !report.Encrypted {
				t.Fatal(err, report)
			}
		})
	}
}

func TestDracutChoices(t *testing.T) {
	for _, change := range []func(*Options){
		func(o *Options) { o.Device = "/dev/sda2" }, func(o *Options) { o.LUKSUUID = "bad" },
		func(o *Options) { o.LVM = "lvm" }, func(o *Options) { o.Cryptsetup = "cryptsetup" },
		func(o *Options) { o.Initramfs = "reuse" }, func(o *Options) { o.Initramfs = "other" },
	} {
		o := dracutFixture(t)
		change(&o)
		if _, err := Preview(o); err == nil {
			t.Fatal(o)
		}
	}
	values, err := settings([]byte(dracutSeed), false)
	if err != nil {
		t.Fatal(err)
	}
	delete(values, "CONFIG_RD_GZIP")
	args, err := dracutOptions(Options{FS: "ext4"}, values)
	if err != nil || !slices.Contains(args, "--no-compress") || slices.Contains(args, "--add-drivers") {
		t.Fatal(args, err)
	}
	if _, err = dracutOptions(Options{FS: "xfs"}, values); err == nil {
		t.Fatal("disabled filesystem")
	}
}

func TestLegacyInitramfsSelection(t *testing.T) {
	for _, o := range []Options{custom(t), binaryOptions(t)} {
		var calls []string
		r, err := stage(t.Context(), o, io.Discard, tools(t, "", &calls))
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(o.Output, manifestFile)
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var record map[string]json.RawMessage
		if err := json.Unmarshal(raw, &record); err != nil {
			t.Fatal(err)
		}
		delete(record, "initramfs")
		raw, err = json.Marshal(record)
		if err != nil {
			t.Fatal(err)
		}
		put(t, path, string(raw))
		ms := mounts(t, o.FS)
		got, err := install(t.Context(), o.Output, ms, nil, fixtureDevice)
		if err != nil || got.Initramfs != r.Initramfs {
			t.Fatal(got, err)
		}
		record["initramfs"] = json.RawMessage(`"dracut"`)
		raw, err = json.Marshal(record)
		if err != nil {
			t.Fatal(err)
		}
		put(t, path, string(raw))
		if _, err := install(t.Context(), o.Output, ms, nil, fixtureDevice); err == nil {
			t.Fatal("inconsistent generator and root accepted")
		}
	}
}

func TestDracutWithoutModules(t *testing.T) {
	o := dracutFixture(t)
	o.FS, o.LV, o.LUKSUUID, o.Subvol = "ext4", "", "", ""
	dir := t.TempDir()
	put(t, dir+"/.config", strings.Replace(dracutSeed, "CONFIG_MODULES=y", "# CONFIG_MODULES is not set", 1))
	run := func(_ context.Context, _ string, _ io.Writer, name string, args ...string) error {
		if name != "dracut" || !slices.Contains(args, "--no-kernel") || slices.Contains(args, "--kmoddir") {
			t.Fatal(name, args)
		}
		put(t, args[len(args)-1], "image")
		return nil
	}
	if _, err := dracut(t.Context(), o, dir, t.TempDir(), t.TempDir(), "7.3-test", io.Discard, run); err != nil {
		t.Fatal(err)
	}
}
