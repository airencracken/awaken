// SPDX-License-Identifier: GPL-3.0-only
package plan

import (
	"strconv"
	"testing"
)

func TestStorageBudget(t *testing.T) {
	c := Choices{Kernel: "binary", FS: "xfs", Session: "console"}
	for _, storage := range Storage {
		for _, loader := range Loaders {
			c.Storage, c.Loader = storage, loader
			for _, disk := range []string{"8GiB", "512GB", "1TiB", "500000MiB", "2TB"} {
				l, err := c.Layout(disk, "auto")
				if err != nil {
					t.Fatal(err)
				}
				next := int64(1)
				for _, part := range l.Partitions {
					if part.Start != next || part.Size <= 0 {
						t.Fatal(part)
					}
					next += part.Size
				}
				data := l.Partitions[len(l.Partitions)-1]
				if next+1 != l.Disk || data.Size != l.Root+l.Free+l.Metadata+l.Encryption || (l.Encryption > 0) != c.Encrypted() || (l.Free > 0) != c.HasLVM() || (l.Volume != "") != c.HasLVM() {
					t.Fatal(storage, loader, l)
				}
				if c.HasLVM() && (l.Root%4 != 0 || l.Free%4 != 0) {
					t.Fatal(l)
				}
			}
		}
	}
}

func TestStorageBounds(t *testing.T) {
	c := Choices{Storage: "luks-lvm", Loader: "grub-efi", FS: "ext4", Kernel: "custom", Session: "console", LV: "my-vg/sys"}
	l, err := c.Layout("512GB", "128GiB")
	if err != nil || l.Disk != 488281 || l.Root != 131072 || l.Free != 354608 || l.Volume != "my-vg/sys" {
		t.Fatal(l, err)
	}
	l, err = c.Layout("6694MiB", "auto")
	if err != nil || l.Root != 4096 || l.Free != 0 {
		t.Fatal(l, err)
	}
	l, err = c.Layout("8GiB", "4097MiB")
	if err != nil || l.Root != 4100 {
		t.Fatal(l, err)
	}
	for n := int64(5); n < 100; n++ {
		l, err = c.Layout("1TB", strconv.FormatInt(n, 10)+"GB")
		if err != nil || l.Root<<20 < n*1e9 || (l.Root-4)<<20 >= n*1e9 {
			t.Fatal(n, l, err)
		}
	}
	for _, disk := range []string{"6693MiB", "0MiB", "20", "-1GiB", "18446744073709551615TB", "8.25GiB", "4GB"} {
		if _, err := c.Layout(disk, "auto"); err == nil {
			t.Fatal(disk)
		}
	}
	for _, root := range []string{"1GiB", "22GiB", "-2GiB", "100%FREE"} {
		if _, err := c.Layout("20GiB", root); err == nil {
			t.Fatal(root)
		}
	}
	for _, name := range []string{"-vg/root", "vg/../root", "vg/a b", "vg/root;id", "vg", "../root"} {
		c.LV = name
		if err := c.Validate(); err == nil {
			t.Fatal(name)
		}
	}
	c.Storage, c.LV = "plain", ""
	if _, err := c.Layout("1TB", "128GiB"); err == nil {
		t.Fatal("root size accepted without LVM")
	}
}

func TestLegacyTables(t *testing.T) {
	c := Choices{Kernel: "binary", FS: "ext4", Session: "console", Storage: "plain", Loader: "grub-bios"}
	k := KernelConfig{values: map[string]string{"CONFIG_X86_64": "y", "CONFIG_BLK_DEV_INITRD": "y", "CONFIG_DEVTMPFS": "y", "CONFIG_EXT4_FS": "y", "CONFIG_MSDOS_PARTITION": "y"}}
	l, err := c.Layout("3TiB", "auto")
	if err != nil || l.Table != "gpt" || len(l.Partitions) != 3 || l.Partitions[0].Type != "bios-boot" || l.Partitions[1].Start != 3 {
		t.Fatal(l, err)
	}
	if p, err := FirstBootPlan(c, k); err != nil || !p.Blocked {
		t.Fatal("kernel lacks GPT support", p, err)
	}
	c.Table = "mbr"
	if p, err := FirstBootPlan(c, k); err != nil || p.Blocked {
		t.Fatal(p, err)
	}
	l, err = c.Layout("2TiB", "auto")
	if err != nil || len(l.Partitions) != 2 || l.Partitions[0].Start != 1 || l.Partitions[0].Active || l.Partitions[1].Type != "0x83" {
		t.Fatal(l, err)
	}
	if _, err = c.Layout("2097153MiB", "auto"); err == nil {
		t.Fatal("accepted oversized MBR")
	}
	c.Storage = "lvm"
	c.Loader = "extlinux"
	l, err = c.Layout("16GiB", "auto")
	if err != nil || !l.Partitions[0].Active || l.Partitions[0].LegacyBIOS || l.Partitions[1].Type != "0x8e" {
		t.Fatal(l, err)
	}
	c.Table = "gpt"
	l, err = c.Layout("16GiB", "auto")
	if err != nil || l.Partitions[0].Active || !l.Partitions[0].LegacyBIOS || l.Partitions[1].LegacyBIOS {
		t.Fatal(l, err)
	}
	c.Loader = "grub-efi"
	for _, table := range []string{"mbr", "dos", "hybrid"} {
		c.Table = table
		if _, err = c.Layout("8GiB", "auto"); err == nil {
			t.Fatal("accepted", table)
		}
	}
}
