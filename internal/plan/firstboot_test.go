// SPDX-License-Identifier: GPL-3.0-only
package plan

import (
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestFirstBootLayers(t *testing.T) {
	for _, storage := range Storage {
		for _, fs := range Filesystems {
			for _, loader := range Loaders {
				c := Choices{Storage: storage, FS: fs, Loader: loader, Session: "console"}
				p, err := FirstBootPlan(c, KernelConfig{})
				if err != nil || p.Blocked || !p.ReadOnly || p.Layers[len(p.Layers)-1] != fs+" /" {
					t.Fatal(c, p, err)
				}
				for atom, want := range map[string]bool{
					"sys-fs/cryptsetup": strings.Contains(storage, "luks"),
					"sys-fs/lvm2[lvm]":  strings.Contains(storage, "lvm"),
					"sys-fs/xfsprogs":   fs == "xfs", "sys-fs/btrfs-progs": fs == "btrfs",
					"sys-boot/syslinux[bios]":                 loader == "extlinux",
					"sys-boot/grub[grub_platforms_efi-64]":    loader == "grub-efi",
					"sys-boot/grub[grub_platforms_pc]":        loader == "grub-bios",
					"sys-fs/dosfstools":                       loader == "grub-efi",
					"sys-kernel/installkernel[dracut]":        true,
					"sys-kernel/gentoo-kernel-bin[initramfs]": false,
					"sys-kernel/linux-firmware":               false,
				} {
					if slices.Contains(p.Preview, atom) != want {
						t.Fatalf("%+v: unexpected %s selection in %v", c, atom, p.Preview)
					}
				}
				if !slices.Contains(p.Kernel, "sys-kernel/gentoo-kernel-bin[initramfs]") || !slices.Contains(p.Firmware, "sys-kernel/linux-firmware") || p.LaterPreview != nil {
					t.Fatal(p)
				}
				for _, session := range Sessions[1:] {
					c.Session = session
					q, err := FirstBootPlan(c, KernelConfig{})
					if err != nil || !slices.Equal(q.Preview, p.Preview) || !slices.Equal(q.Use, p.Use) || !slices.Equal(q.Kernel, p.Kernel) {
						t.Fatal("session leaked into first boot", q, err)
					}
					for _, args := range [][]string{q.Preview, q.Kernel, q.Firmware, q.LaterPreview} {
						if args[0] != "arise" || !slices.Contains(args, "--pretend") || !slices.Contains(args, "--binpkg-respect-use") {
							t.Fatal(args)
						}
					}
					if slices.Contains(q.LaterUse, "sys-auth/pambase elogind") != (session == "x-elogind") || slices.Contains(q.LaterPreview, "x11-base/xorg-server[xorg,-elogind,-systemd]") != (session == "x-no-elogind") {
						t.Fatal(q)
					}
				}
			}
		}
	}
}

func configFile(t *testing.T, text string) string {
	t.Helper()
	name := filepath.Join(t.TempDir(), "kernel.config")
	if err := os.WriteFile(name, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	return name
}

func TestKernelEvidence(t *testing.T) {
	k, err := ReadKernelConfig(configFile(t, `CONFIG_X86_64=y
CONFIG_BLK_DEV_INITRD=y
CONFIG_EFI_PARTITION=y
CONFIG_DEVTMPFS=y
CONFIG_EXT4_FS=m
CONFIG_XFS_FS=m
CONFIG_BLK_DEV_DM=y
# CONFIG_USER_NS is not set
# CONFIG_DM_CRYPT is not set
`))
	if err != nil {
		t.Fatal(err)
	}
	c := Choices{Storage: "lvm", FS: "xfs", Loader: "grub-bios", Session: "console"}
	p, err := FirstBootPlan(c, k)
	if err != nil || p.Blocked {
		t.Fatal(p, err)
	}
	status := func(p FirstBoot, symbol string) string {
		for _, check := range p.Checks {
			if check.Symbol == symbol {
				return check.Status
			}
		}
		return ""
	}
	if status(p, "CONFIG_USER_NS") != "review" || status(p, "CONFIG_XFS_FS") != "check-initramfs" || status(p, "CONFIG_EXT4_FS") != "check-module" || status(p, "CONFIG_DM_CRYPT") != "" {
		t.Fatal(p.Checks)
	}
	c.Storage = "luks-lvm"
	p, err = FirstBootPlan(c, k)
	if err != nil || !p.Blocked || status(p, "CONFIG_DM_CRYPT") != "block" || status(p, "CONFIG_CRYPTO_XTS") != "block" {
		t.Fatal(p, err)
	}
}

func TestBadConfig(t *testing.T) {
	for _, path := range []string{t.TempDir(), configFile(t, ""), configFile(t, "CONFIG_EFI=y\n# CONFIG_EFI is not set\n"), configFile(t, "CONFIG_EFI=y\n"+strings.Repeat(" ", 8<<20))} {
		if _, err := ReadKernelConfig(path); err == nil {
			t.Fatal("accepted", path)
		}
	}
}

func TestKernelStrategies(t *testing.T) {
	k, err := ReadKernelConfig(configFile(t, `CONFIG_X86_64=y
CONFIG_BLK_DEV_INITRD=y
CONFIG_EFI_PARTITION=y
CONFIG_DEVTMPFS=y
CONFIG_EXT4_FS=m
CONFIG_VFAT_FS=m
CONFIG_EFI=y
CONFIG_BLK_DEV_DM=y
CONFIG_CRYPTO_AES=y
CONFIG_CRYPTO_XTS=m
# CONFIG_XFS_FS is not set
# CONFIG_DM_CRYPT is not set
# CONFIG_USER_NS is not set
`))
	if err != nil {
		t.Fatal(err)
	}
	for _, storage := range Storage {
		for _, fs := range Filesystems {
			for _, loader := range Loaders {
				c := Choices{Storage: storage, FS: fs, Loader: loader, Session: "console", Tree: "/mnt/kernel tree", WatchLog: "d log", ReferenceModules: "other modules", Fragment: "new file"}
				b, err := FirstBootPlan(c, k)
				if err != nil || b.Choices.Kernel != "binary" || b.Tools.Trim != nil || b.Tools.Edit != nil || !slices.Contains(b.Kernel, "sys-kernel/gentoo-kernel-bin[initramfs]") {
					t.Fatal(b, err)
				}
				c.Kernel = "custom"
				p, err := FirstBootPlan(c, k)
				if err != nil || p.Choices.Initramfs != "maize" || b.Choices.Initramfs != "reuse" ||
					!slices.Equal(b.Preview, append(slices.Clone(p.Preview), "sys-kernel/installkernel[dracut]")) ||
					!slices.Equal(b.Layers, p.Layers) || !slices.Equal(p.Kernel, preview("sys-kernel/gentoo-sources")) ||
					strings.Contains(strings.Join(p.Use, " "), "gentoo-kernel-bin") {
					t.Fatal(p, err)
				}
				if len(b.Checks) != len(p.Checks) || p.Blocked != (b.Blocked || fs == "ext4") {
					t.Fatal(b.Checks, p.Checks)
				}
				for i, check := range b.Checks {
					if check.Status == "check-initramfs" {
						got := p.Checks[i]
						if got.Symbol != check.Symbol || got.Value != "m" || got.Status != "block" || !strings.Contains(got.Reason, "Maize") {
							t.Fatal(got)
						}
					} else if check != p.Checks[i] {
						t.Fatal(check, p.Checks[i])
					}
				}
				c.Initramfs = "dracut"
				d, err := FirstBootPlan(c, k)
				if err != nil || !slices.Equal(b.Checks, d.Checks) || b.Blocked != d.Blocked {
					t.Fatal(d, err)
				}
				if !slices.Equal(p.Tools.Watch, []string{"awaken", "kernel", "watch", "--kernel-tree", c.Tree, "--reference-modules", c.ReferenceModules}) ||
					!slices.Equal(p.Tools.Trim, []string{"awaken", "kernel", "--kernel-tree", c.Tree, "--config", k.path, "--unobserved", "--watch-log", c.WatchLog}) {
					t.Fatal(p.Tools)
				}
				edit := []string{"awaken", "kernel", "--kernel-tree", c.Tree, "--config", k.path, "--live", "--output", c.Fragment}
				if fs == "ext4" {
					edit = append(edit, "--set", "CONFIG_EXT4_FS=y")
				}
				if strings.Contains(storage, "luks") {
					edit = append(edit, "--set", "CONFIG_DM_CRYPT=y", "--set", "CONFIG_CRYPTO_XTS=y")
				}
				if fs == "xfs" {
					edit = append(edit, "--set", "CONFIG_XFS_FS=y")
				}
				if !slices.Equal(p.Tools.Edit, edit) {
					t.Fatal(c, p.Tools.Edit, edit)
				}
			}
		}
	}
}

func TestCompressedSeed(t *testing.T) {
	compress := func(input string) string {
		t.Helper()
		var b bytes.Buffer
		w := gzip.NewWriter(&b)
		if _, err := w.Write([]byte(input)); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	data := compress("CONFIG_X86_64=y\n# CONFIG_XFS_FS is not set\n")
	k, err := ReadKernelConfig(configFile(t, data))
	if err != nil || k.values["CONFIG_XFS_FS"] != "n" || k.values["CONFIG_X86_64"] != "y" {
		t.Fatal(k, err)
	}
	for _, bad := range []string{data[:len(data)-1], data + data, compress("CONFIG_X86_64=y\n" + strings.Repeat("# ignored\n", 900000))} {
		if _, err := ReadKernelConfig(configFile(t, bad)); err == nil {
			t.Fatal("accepted truncated, duplicate, or oversized config")
		}
	}
}

func TestBootDeploymentTemplates(t *testing.T) {
	for _, loader := range Loaders {
		for _, kernel := range Kernels {
			for _, storage := range Storage {
				c := Choices{Kernel: kernel, Storage: storage, FS: "xfs", Loader: loader, Session: "console", Tree: "/src", Fragment: "/edit me"}
				p, err := FirstBootPlan(c, KernelConfig{path: "/seed config"})
				if err != nil {
					t.Fatal(err)
				}
				a := p.Tools.Stage
				if loader != "grub-efi" {
					if a != nil || p.Tools.Install != nil || p.Tools.Guided != nil {
						t.Fatal(p.Tools)
					}
					continue
				}
				crypt, lvm := strings.Contains(storage, "luks"), strings.Contains(storage, "lvm")
				custom := kernel == "custom"
				for flag, want := range map[string]bool{
					"--apply": false, "--luks-uuid": crypt && !custom, "--cryptsetup": crypt && custom,
					"--lv": lvm, "--lvm": lvm && custom, "--binary-root": !custom,
					"/edit me": custom, "/seed config": custom, "xfs": true,
				} {
					if slices.Contains(a, flag) != want {
						t.Fatal(c, flag, a)
					}
				}
				g := p.Tools.Guided
				if !slices.Contains(g, "--console-passwords") || !slices.Contains(g, "offline") ||
					!slices.Contains(g, "--target") || slices.Contains(g, "--apply") || slices.Contains(g, "--allow-root-key") {
					t.Fatal(p.Tools)
				}
				if !slices.Contains(p.Tools.Install, "--target") || slices.Contains(p.Tools.Install, "--apply") {
					t.Fatal(p.Tools)
				}
			}
		}
	}
}

func TestDracutPlan(t *testing.T) {
	for _, storage := range Storage {
		c := Choices{Kernel: "custom", Initramfs: "dracut", Storage: storage, FS: "btrfs", Loader: "grub-efi", Session: "console", Tree: "/src", Fragment: "/edits"}
		p, err := FirstBootPlan(c, KernelConfig{path: "/full"})
		if err != nil || !slices.Contains(p.Preview, "sys-kernel/dracut") || !p.ReadOnly {
			t.Fatal(p, err)
		}
		for flag, want := range map[string]bool{
			"--initramfs": true, "dracut": true, "UUID=FILESYSTEM_UUID": true, "--luks-uuid": strings.Contains(storage, "luks"),
			"--lv": strings.Contains(storage, "lvm"), "--lvm": false, "--busybox": false, "--cryptsetup": false,
			"/full": true, "/edits": true, "/src": true, "--apply": false,
		} {
			if slices.Contains(p.Tools.Stage, flag) != want {
				t.Fatal(flag, p.Tools.Stage)
			}
		}
	}
}
