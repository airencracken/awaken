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
