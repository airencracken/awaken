// SPDX-License-Identifier: GPL-3.0-only
package stage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/airencracken/awaken/internal/plan"
	"golang.org/x/sys/unix"
)

func put(t *testing.T, path, body string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
	return path
}

const seed = "CONFIG_X86_64=y\nCONFIG_EFI=y\nCONFIG_BLK_DEV_INITRD=y\nCONFIG_MODULES=y\nCONFIG_EXT4_FS=y\n# CONFIG_XFS_FS is not set\nCONFIG_LOCALVERSION=\"-test\"\n"
const device = "UUID=6d880951-1bad-412c-8da3-50e549ee5ca1"

func image(release string) string {
	header := make([]byte, 0x300)
	copy(header[0x202:], "HdrS")
	header[0x20f], header[0x236] = 1, 1
	return string(header) + release + " (fixture)"
}

func custom(t *testing.T) Options {
	d := t.TempDir()
	return Options{Config: put(t, d+"/seed config", seed), Fragment: put(t, d+"/edit", "CONFIG_XFS_FS=y\n"), Tree: d, Jobs: 2, Device: "/dev/vda", FS: "xfs", BusyBox: "busybox", Output: d + "/bundle", Serial: true}
}

func tools(t *testing.T, fail string, calls *[]string) runner {
	return func(ctx context.Context, dir string, out io.Writer, name string, args ...string) error {
		t.Helper()
		get := func(key string) string {
			pos := slices.Index(args, key)
			if pos < 0 {
				t.Fatalf("missing argument %s in %v", key, args)
			}
			return args[pos+1]
		}
		switch name {
		case "make":
			name = args[4]
			switch name {
			case "olddefconfig":
				b, err := os.ReadFile(dir + "/.config")
				if err != nil || !strings.Contains(string(b), "CONFIG_XFS_FS=y") || strings.Contains(string(b), "# CONFIG_XFS_FS is not set") || !strings.Contains(string(b), "CONFIG_LOCALVERSION=\"-test\"") {
					t.Fatal(err, string(b))
				}
				if fail == "rejected" {
					put(t, dir+"/.config", seed)
				}
			case "bzImage":
				put(t, dir+"/arch/x86/boot/bzImage", image("7.3-test"))
				put(t, dir+"/include/config/kernel.release", "7.3-test\n")
			case "modules_install":
				base := strings.TrimPrefix(args[5], "INSTALL_MOD_PATH=")
				if base == args[5] || !strings.HasPrefix(base, filepath.Dir(dir)+"/") {
					t.Fatal(args)
				}
				put(t, base+"/lib/modules/7.3-test/kernel/driver.ko", "driver")
				if err := os.Symlink(dir, base+"/lib/modules/7.3-test/build"); err != nil {
					t.Fatal(err)
				}
			default:
				t.Fatal(args)
			}
		case "depmod":
			put(t, get("-b")+"/lib/modules/7.3-test/modules.dep", "driver")
		case "maize":
			write := slices.Contains(args, "--output")
			if write {
				put(t, get("--output"), "cpio")
				name = "initramfs"
			} else {
				name = "preflight"
			}
			if fail == "missing" {
				fmt.Fprint(out, `{"kernel_check":{"missing":["CONFIG_XFS_FS"]}}`)
				return errors.New("missing")
			}
			fmt.Fprintf(out, `{"schema":"maize.boot/v1","device":%q,"kernel_check":{"missing":[]},"entry":"linux %s rootfstype=xfs ro\ninitrd %s","created":%t}`, get("--device"), get("--linux"), get("--initrd"), write)
		case "grub-mkstandalone":
			if slices.Equal(args, []string{"--version"}) {
				name = "check-grub"
			} else {
				put(t, get("-o"), "efi")
			}
		default:
			t.Fatal(name)
		}
		*calls = append(*calls, name)
		if name == fail {
			return errors.New("injected failure")
		}
		return nil
	}
}

func TestPipeline(t *testing.T) {
	o := custom(t)
	var calls []string
	r, err := stage(t.Context(), o, io.Discard, tools(t, "", &calls))
	if err != nil || !r.Applied || !slices.Equal(calls, []string{"olddefconfig", "check-grub", "preflight", "bzImage", "modules_install", "depmod", "initramfs", "grub-mkstandalone"}) {
		t.Fatal(err, r, calls)
	}
	if _, err := os.Lstat(o.Output + "/lib/modules/7.3-test/build"); !os.IsNotExist(err) {
		t.Fatal("leaked build link")
	}
	cfg, err := os.ReadFile(filepath.Join(o.Output, r.Boot, "grub.cfg"))
	if err != nil || !strings.Contains(string(cfg), "console=ttyS0") || !strings.Contains(string(cfg), filepath.Base(r.Boot)+"/linux") {
		t.Fatal(err, string(cfg))
	}
	if b, err := os.ReadFile(o.Config); err != nil || string(b) != seed {
		t.Fatal("seed changed", err)
	}
	if _, err := Preview(o); err == nil {
		t.Fatal("accepted existing destination")
	}
}

func TestFailedBuildDoesNotPublish(t *testing.T) {
	for _, fail := range []string{"rejected", "missing", "olddefconfig", "check-grub", "preflight", "bzImage", "modules_install", "depmod", "initramfs", "grub-mkstandalone"} {
		t.Run(fail, func(t *testing.T) {
			o := custom(t)
			var calls []string
			_, err := stage(t.Context(), o, io.Discard, tools(t, fail, &calls))
			if err == nil {
				t.Fatal(calls)
			}
			if fail == "missing" && !strings.Contains(err.Error(), "CONFIG_XFS_FS") {
				t.Fatal(err)
			}
			if (fail == "missing" || fail == "rejected" || fail == "check-grub") && slices.Contains(calls, "bzImage") {
				t.Fatal(calls)
			}
			if _, err := os.Stat(o.Output); !os.IsNotExist(err) {
				t.Fatal("published partial bundle")
			}
			if dirs, _ := filepath.Glob(filepath.Dir(o.Output) + "/.awaken-*"); len(dirs) > 0 {
				t.Fatal(dirs)
			}
		})
	}
}

func binaryOptions(t *testing.T) Options {
	d := t.TempDir()
	root := d + "/source"
	for _, p := range []string{"boot/config-1", "boot/initramfs-1.img", "boot/vmlinuz-1", "lib/modules/1/modules.dep"} {
		put(t, root+"/"+p, "fixture")
	}
	put(t, root+"/boot/vmlinuz-1", image("1"))
	return Options{BinaryRoot: root, Release: "1", Device: device, FS: "ext4", Output: d + "/out"}
}

func TestUnsafeInputs(t *testing.T) {
	for _, f := range []func(*Options){
		func(o *Options) { o.Release = "../boot" }, func(o *Options) { o.Device = "UUID=xx\nlinux" },
		func(o *Options) { o.Subvol = "@bad" }, func(o *Options) { o.LV = "a/../c" },
		func(o *Options) { o.LUKSUUID = "bad" }, func(o *Options) { o.Fragment = "file" },
	} {
		o := binaryOptions(t)
		f(&o)
		if _, err := Preview(o); err == nil {
			t.Fatal(o)
		}
	}
	for _, data := range []string{"CONFIG_TEST=m\nCONFIG_TEST=y", "CONFIG_BAD=x", "VAR=$(touch /tmp/no)", "CONFIG_A=y; bad"} {
		if _, err := settings([]byte(data), true); err == nil {
			t.Fatal(data)
		}
	}
}

func mounts(t *testing.T, fs string) []plan.Mount {
	var ms []plan.Mount
	root := t.TempDir()
	for _, dir := range []string{root, root + "/boot", root + "/boot/efi"} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		var st unix.Statx_t
		if err := unix.Statx(unix.AT_FDCWD, dir, 0, unix.STATX_MNT_ID, &st); err != nil {
			t.Fatal(err)
		}
		ms = append(ms, plan.Mount{Path: dir, ID: int(st.Mnt_id), Filesystem: fs})
	}
	return ms
}
func fixtureDevice(plan.Mount, manifest) error { return nil }

func TestInstall(t *testing.T) {
	for _, o := range []Options{binaryOptions(t), custom(t)} {
		var calls []string
		r, err := stage(t.Context(), o, io.Discard, tools(t, "", &calls))
		if err != nil {
			t.Fatal(err)
		}
		ms := mounts(t, o.FS)
		root := ms[0].Path
		if o.BinaryRoot != "" {
			if err := os.Symlink("usr/lib", root+"/lib"); err != nil {
				t.Fatal(err)
			}
			put(t, root+"/usr/lib/modules/1/modules.dep", "fixture")
			put(t, root+"/boot/config-1", "fixture")
		}
		preview, err := install(t.Context(), o.Output, ms, nil, fixtureDevice)
		if err != nil || preview.Applied || preview.Paths[len(preview.Paths)-1] != loader {
			t.Fatal(preview, err)
		}
		if _, e := os.Stat(root + "/" + loader); !os.IsNotExist(e) {
			t.Fatal("preview wrote files")
		}
		got, err := install(t.Context(), o.Output, ms, &preview, fixtureDevice)
		if err != nil || !got.Applied || o.BinaryRoot != "" && len(got.Reused) != 2 {
			t.Fatal(got, err)
		}
		for _, p := range []string{loader, r.Boot + "/linux", r.Boot + "/initramfs", "boot/config-" + r.Release, "lib/modules/" + r.Release + "/modules.dep"} {
			if err := nonempty(root + "/" + p); err != nil {
				t.Fatal(err)
			}
		}
		if info, err := os.Stat(root + "/" + r.Boot + "/initramfs"); err != nil || info.Mode().Perm()&0077 != 0 {
			t.Fatal("installed image is not private", err)
		}
		if _, err := install(t.Context(), o.Output, ms, &preview, fixtureDevice); err == nil {
			t.Fatal("duplicate install")
		}
	}
}
func TestInstallRefusals(t *testing.T) {
	for _, failure := range []string{"loader", "tamper", "path", "alias", "mount", "root"} {
		t.Run(failure, func(t *testing.T) {
			o := binaryOptions(t)
			var calls []string
			r, err := stage(t.Context(), o, io.Discard, tools(t, "", &calls))
			if err != nil {
				t.Fatal(err)
			}
			ms := mounts(t, o.FS)
			root := ms[0].Path
			preview, err := install(t.Context(), o.Output, ms, nil, fixtureDevice)
			if err != nil {
				t.Fatal(err)
			}
			switch failure {
			case "loader":
				put(t, root+"/"+loader, "keep")
			case "tamper":
				put(t, o.Output+"/"+r.Boot+"/linux", "changed")
			case "alias":
				if err := os.Symlink(t.TempDir(), root+"/boot/efi/EFI"); err != nil {
					t.Fatal(err)
				}
			case "mount":
				ms[2].ID++
			case "root":
				ms[0].Filesystem = "xfs"
			case "path":
				var m manifest
				f := o.Output + "/" + manifestFile
				b, err := os.ReadFile(f)
				if err != nil || json.Unmarshal(b, &m) != nil {
					t.Fatal(err)
				}
				m.Files["lib/modules/1/../../../etc/file"] = strings.Repeat("a", 64)
				b, err = json.Marshal(m)
				if err != nil {
					t.Fatal(err)
				}
				put(t, f, string(b))
			}
			if _, err := install(t.Context(), o.Output, ms, &preview, fixtureDevice); err == nil {
				t.Fatal("accepted", failure)
			}
			if _, err := os.Stat(root + "/" + r.Boot); !os.IsNotExist(err) {
				t.Fatal("installed boot entry")
			}
			if failure == "loader" {
				if b, err := os.ReadFile(root + "/" + loader); err != nil || string(b) != "keep" {
					t.Fatal("loader clobbered")
				}
			}
		})
	}
}

func TestLateConflictRollsBack(t *testing.T) {
	base := t.TempDir()
	parent, err := os.Open(base)
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Close()
	var items []*publication
	for _, name := range []string{"modules", "config", "kernel", "loader"} {
		temp := base + "/." + name
		put(t, temp+"/ready", "staged")
		items = append(items, &publication{parent: parent, path: name, temp: temp})
	}
	put(t, base+"/loader", "other")
	if err := publish(t.Context(), items); err == nil {
		t.Fatal("late conflict")
	}
	for _, item := range items {
		if b, err := os.ReadFile(item.temp + "/ready"); err != nil || string(b) != "staged" {
			t.Fatal(item, err)
		}
		if item.path != "loader" {
			if _, err := os.Stat(base + "/" + item.path); !os.IsNotExist(err) {
				t.Fatal("leftover", item.path)
			}
		}
	}
	if b, err := os.ReadFile(base + "/loader"); err != nil || string(b) != "other" {
		t.Fatal("lost loader")
	}
}

func TestDeviceStack(t *testing.T) {
	sys := t.TempDir()
	put(t, sys+"/253:1/dm/uuid", "LVM-volume")
	put(t, sys+"/253:0/dm/uuid", "CRYPT-LUKS2-header-mapping")
	put(t, sys+"/253:1/slaves/dm-0/dev", "253:0\n")
	put(t, sys+"/253:0/slaves/nvme0n1p3/dev", "259:3\n")
	put(t, sys+"/259:3/dev", "259:3\n")
	b := manifest{Initramfs: "maize", Encrypted: true, LV: "vg/root", Device: "/dev/nvme0n1p3"}
	for _, want := range []string{"259:3", "259:4"} {
		err := verifyLayers(sys, "253:1", want, b)
		if (err == nil) != (want == "259:3") {
			t.Fatal(want, err)
		}
	}
	// Even if one branch matches, never accept a second, cyclic branch.
	put(t, sys+"/253:0/slaves/broken/dev", "253:1\n")
	if err := verifyLayers(sys, "253:1", "259:3", b); err == nil {
		t.Fatal("accepted ambiguous stack")
	}
}

func TestMismatchedDistribution(t *testing.T) {
	for _, data := range []string{"", image("10"), image("1-r1"), strings.Repeat("x", 1024)} {
		o := binaryOptions(t)
		put(t, o.BinaryRoot+"/boot/vmlinuz-1", data)
		var calls []string
		if _, err := stage(t.Context(), o, io.Discard, tools(t, "", &calls)); err == nil || len(calls) != 0 {
			t.Fatal(err, calls)
		}
	}
	o := binaryOptions(t)
	o.Output = o.BinaryRoot + "/lib/modules/1/bundle"
	var calls []string
	if _, err := stage(t.Context(), o, io.Discard, tools(t, "", &calls)); err == nil || !strings.Contains(err.Error(), "outside") {
		t.Fatal(err)
	}
}

func TestStaleReview(t *testing.T) {
	o := binaryOptions(t)
	var calls []string
	_, err := stage(t.Context(), o, io.Discard, tools(t, "", &calls))
	if err != nil {
		t.Fatal(err)
	}
	ms := mounts(t, o.FS)
	preview, err := install(t.Context(), o.Output, ms, nil, fixtureDevice)
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []string{"mount", "manifest", "reuse"} {
		stale := preview
		switch change {
		case "mount":
			stale.Mounts = slices.Clone(ms)
			stale.Mounts[1].ID++
		case "manifest":
			stale.Manifest = "other"
		case "reuse":
			put(t, ms[0].Path+"/boot/config-1", "fixture")
		}
		if _, err := install(t.Context(), o.Output, ms, &stale, fixtureDevice); err == nil || !strings.Contains(err.Error(), "since review") {
			t.Fatal(change, err)
		}
		if _, err := os.Lstat(ms[0].Path + "/" + loader); !os.IsNotExist(err) {
			t.Fatal("published after drift")
		}
	}
}

func TestDistributionStorageArguments(t *testing.T) {
	o := binaryOptions(t)
	o.FS, o.Subvol, o.LUKSUUID, o.LV = "btrfs", "@/system", "0b147d74-b004-48f0-839b-804ea360edc1", "vg0/root"
	var calls []string
	r, err := stage(t.Context(), o, io.Discard, tools(t, "", &calls))
	if err != nil || !r.Encrypted || !slices.Equal(calls, []string{"grub-mkstandalone"}) {
		t.Fatal(err, r, calls)
	}
	cfg, err := os.ReadFile(filepath.Join(o.Output, r.Boot, "grub.cfg"))
	if err != nil {
		t.Fatal(err)
	}
	for _, arg := range []string{"root=" + device, "rootfstype=btrfs", "rd.luks.uuid=luks-" + o.LUKSUUID, "rd.lvm.lv=vg0/root", "rootflags=subvol=@/system"} {
		if !slices.Contains(strings.Fields(string(cfg)), arg) {
			t.Fatal(string(cfg))
		}
	}
}
