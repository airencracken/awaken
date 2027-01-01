// SPDX-License-Identifier: GPL-3.0-only
package stage

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestGenkernel(t *testing.T) {
	for _, fail := range []string{"", "missing", "failed", "wrong-release", "empty"} {
		t.Run("build-"+fail, func(t *testing.T) {
			o := dracutFixture(t)
			o.Initramfs = "genkernel"
			var calls []string
			other := tools(t, "", &calls)
			run := func(ctx context.Context, dir string, out io.Writer, name string, args ...string) error {
				if name != "genkernel" {
					return other(ctx, dir, out, name, args...)
				}
				prefix := func(k string) string {
					for _, arg := range args {
						if v, ok := strings.CutPrefix(arg, "--"+k+"="); ok {
							return v
						}
					}
					t.Fatal("missing", k, args)
					return ""
				}
				if b, err := os.ReadFile(prefix("config")); err != nil || !strings.Contains(string(b), "GK_SHARE=/usr/share/genkernel") || !strings.HasPrefix(prefix("config"), dir+"/") {
					t.Fatal(err, args)
				}
				if slices.Contains(args, "--version") {
					calls = append(calls, "check")
					if fail == "missing" {
						return os.ErrNotExist
					}
					return nil
				}
				calls = append(calls, "genkernel")
				for _, k := range []string{"bootdir", "tmpdir", "cachedir", "logfile", "kernel-modules-prefix", "kernel-outputdir", "kernel-config"} {
					if !strings.HasPrefix(prefix(k), filepath.Dir(dir)+"/") {
						t.Fatal(k, args)
					}
				}
				if prefix("kernel-modules-prefix") != filepath.Join(filepath.Dir(dir), "root") || prefix("kernel-outputdir") != dir || args[len(args)-1] != "initramfs" {
					t.Fatal(args)
				}
				for _, arg := range []string{"--install", "--no-mountboot", "--no-bootloader", "--no-symlink", "--no-save-config", "--no-clean", "--no-mrproper", "--no-module-rebuild", "--luks", "--lvm", "--btrfs", "--ramdisk-modules"} {
					if !slices.Contains(args, arg) {
						t.Fatal(arg, args)
					}
				}
				image := prefix("bootdir") + "/initramfs-7.3-test"
				switch fail {
				case "failed":
					return errors.New("failure")
				case "wrong-release":
					put(t, image+"-old", "wrong")
				case "empty":
					put(t, image, "")
				default:
					put(t, image, "cpio")
				}
				return nil
			}
			r, err := stage(t.Context(), o, io.Discard, run)
			if fail != "" {
				if err == nil || slices.Contains(calls, "grub-mkstandalone") || fail == "missing" && slices.Contains(calls, "bzImage") {
					t.Fatal(err, calls)
				}
				if _, err := os.Lstat(o.Output); !os.IsNotExist(err) {
					t.Fatal("published partial output")
				}
				return
			}
			if err != nil || !slices.Equal(calls, []string{"olddefconfig", "check-grub", "check", "bzImage", "modules_install", "depmod", "genkernel", "grub-mkstandalone"}) {
				t.Fatal(err, calls)
			}
			cfg, err := os.ReadFile(filepath.Join(o.Output, r.Boot, "grub.cfg"))
			if err != nil || strings.Contains(string(cfg), " rd.") {
				t.Fatal(err, string(cfg))
			}
			for _, arg := range []string{"root=" + device, "crypt_root=UUID=" + o.LUKSUUID, "dolvm", "rootflags=subvol=@/root"} {
				if !slices.Contains(strings.Fields(string(cfg)), arg) {
					t.Fatal(arg, string(cfg))
				}
			}
			got, err := install(t.Context(), o.Output, mounts(t, o.FS), nil, fixtureDevice)
			if err != nil || got.Initramfs != "genkernel" {
				t.Fatal(got, err)
			}
		})
	}
}

func TestGenkernelCache(t *testing.T) {
	o := dracutFixture(t)
	d := t.TempDir()
	cache := filepath.Join(d, "cache")
	o.GenkernelCache = cache
	if err := os.Mkdir(cache, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := Preview(o); err == nil {
		t.Fatal("dracut accepted genkernel cache")
	}
	o.Initramfs = "genkernel"
	link := filepath.Join(d, "link")
	if err := os.Symlink(cache, link); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{link, cache + "/missing", "relative", o.Config} {
		o.GenkernelCache = bad
		if _, err := Preview(o); err == nil {
			t.Fatal("accepted", bad)
		}
	}
	o.GenkernelCache = cache
	if err := os.Chmod(cache, 0777); err != nil {
		t.Fatal(err)
	}
	if _, err := Preview(o); err == nil {
		t.Fatal("accepted shared cache")
	}
	if err := os.Chmod(cache, 0700); err != nil {
		t.Fatal(err)
	}
	p, err := Preview(o)
	if err != nil || p.GenkernelCache != cache {
		t.Fatal(p, err)
	}
	if list, err := os.ReadDir(cache); err != nil || len(list) != 0 {
		t.Fatal("preview touched cache", list, err)
	}
	held, err := openGenkernelCache(cache, true)
	if err != nil {
		t.Fatal(err)
	}
	var calls []string
	if _, err := stage(t.Context(), o, io.Discard, tools(t, "", &calls)); err == nil || !strings.Contains(err.Error(), "lock genkernel") || len(calls) > 0 {
		t.Fatal(calls, err)
	}
	held.Close()
	other := tools(t, "", &calls)
	run := func(ctx context.Context, dir string, out io.Writer, name string, args ...string) error {
		if name != "genkernel" {
			return other(ctx, dir, out, name, args...)
		}
		if slices.Contains(args, "--version") {
			return nil
		}
		if !slices.Contains(args, "--cachedir="+cache) || !slices.Contains(args, "--no-clear-cachedir") {
			t.Fatal(args)
		}
		for _, arg := range args {
			if boot, ok := strings.CutPrefix(arg, "--bootdir="); ok {
				put(t, boot+"/initramfs-7.3-test", "image")
			}
		}
		return os.WriteFile(cache+"/helper", []byte("helper"), 0600)
	}
	if _, err := stage(t.Context(), o, io.Discard, run); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(cache + "/helper"); err != nil || string(data) != "helper" {
		t.Fatal(string(data), err)
	}
	reopened, err := openGenkernelCache(cache, true)
	if err != nil {
		t.Fatal(err)
	}
	reopened.Close()
}
