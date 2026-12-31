// SPDX-License-Identifier: GPL-3.0-only
package plan

import (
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
				c := Choices{storage, fs, loader, "console"}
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
	c := Choices{"lvm", "xfs", "grub-bios", "console"}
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
