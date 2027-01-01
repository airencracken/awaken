// SPDX-License-Identifier: GPL-3.0-only
package stage

import (
	"os"
	"strings"
	"testing"

	"github.com/airencracken/awaken/internal/plan"
)

func TestVerifyLayers(t *testing.T) {
	const outer = "eb880951-1bad-412c-8da3-50e549ee5ca2"
	const other = "6d880951-1bad-412c-8da3-50e549ee5ca1"
	sys := t.TempDir()
	put(t, sys+"/252:0/dev", "252:0")
	put(t, sys+"/253:1/dm/uuid", "LVM-volume\n")
	put(t, sys+"/253:1/slaves/dm-0/dev", "253:0\n")
	put(t, sys+"/253:0/dm/uuid", "CRYPT-LUKS2-"+strings.ReplaceAll(outer, "-", "")+"-opened\n")
	put(t, sys+"/253:0/slaves/vda/dev", "252:0\n")
	put(t, sys+"/253:2/dm/uuid", "LVM-another\n")
	put(t, sys+"/253:2/slaves/vda/dev", "252:0\n")
	for _, tc := range []struct {
		name, root, lv, luks string
		valid                bool
	}{
		{"luks", "253:0", "", outer, true},
		{"luks-lvm", "253:1", "vg/root", outer, true},
		{"lvm", "253:2", "vg/root", "", true},
		{"omitted encryption", "253:1", "vg/root", "", false},
		{"omitted volume", "253:1", "", outer, false},
		{"unencrypted PV", "253:2", "vg/root", outer, false},
		{"wrong header UUID", "253:0", "", other, false},
		{"missing volume", "253:0", "vg/root", outer, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := manifest{Initramfs: "maize", Device: "/dev/vda", LV: tc.lv, Encrypted: tc.luks != ""}
			if b.Encrypted {
				b.Device = "UUID=" + tc.luks
			}
			err := verifyLayers(sys, tc.root, "252:0", b)
			if (err == nil) != tc.valid {
				t.Fatalf("native verification: %v", err)
			}
			b.Initramfs = "genkernel"
			b.LUKSUUID = tc.luks
			b.Device = "UUID=" + other
			want := tc.root
			if b.Encrypted {
				want = "252:0"
			}
			err = verifyLayers(sys, tc.root, want, b)
			if (err == nil) != tc.valid {
				t.Fatalf("external verification: %v", err)
			}
		})
	}
}

func TestRejectSameLUKSAndFilesystemUUID(t *testing.T) {
	for _, o := range []Options{dracutFixture(t), binaryOptions(t)} {
		o.LUKSUUID = strings.ToUpper(strings.TrimPrefix(o.Device, "UUID="))
		if _, err := Preview(o); err == nil || !strings.Contains(err.Error(), "distinct") {
			t.Fatalf("accepted repeated UUID or failed for unrelated reason: %v", err)
		}
	}
}

func TestGuideChecksActiveStorage(t *testing.T) {
	sys := t.TempDir()
	put(t, sys+"/252:3/dev", "252:3")
	put(t, sys+"/253:0/dm/uuid", "CRYPT-LUKS2-eb8809511bad412c8da350e549ee5ca2-open")
	put(t, sys+"/253:0/slaves/vda3/dev", "252:3")
	put(t, sys+"/253:1/dm/uuid", "LVM-id")
	put(t, sys+"/253:1/slaves/dm-0/dev", "253:0")
	lookup := func(path string) (string, error) {
		if path == "/dev/dm-1" || path == "/dev/kestrel/root" {
			return "253:1", nil
		}
		return "253:0", nil
	}
	m := plan.Mount{Source: "/dev/dm-1", Device: "253:1", Filesystem: "xfs"}
	c := plan.Choices{Storage: "luks-lvm", LV: "kestrel/root"}
	s, err := inspectRoot(sys, m, c, lookup)
	if err != nil || s.Backing != "252:3" || s.LUKSUUID != "eb880951-1bad-412c-8da3-50e549ee5ca2" {
		t.Fatal(s, err)
	}
	for _, bad := range []plan.Choices{{Storage: "luks-lvm", LV: "other/root"}, {Storage: "plain"}, {Storage: "lvm", LV: c.LV}, {Storage: "luks"}} {
		if _, err := inspectRoot(sys, m, bad, lookup); err == nil {
			t.Fatal(bad)
		}
	}
	m.Device = "0:28"
	if _, err := inspectRoot(sys, m, c, lookup); err == nil {
		t.Fatal("accepted stale device")
	}
	m.Filesystem = "btrfs"
	if _, err := inspectRoot(sys, m, c, lookup); err != nil {
		t.Fatal(err)
	}
	put(t, sys+"/253:0/dm/uuid", "CRYPT-LUKS1-eb8809511bad412c8da350e549ee5ca2-open")
	if _, err := inspectRoot(sys, m, c, lookup); err == nil {
		t.Fatal("expected LUKS2")
	}
}

func TestVolumeWithoutAliases(t *testing.T) {
	sys := t.TempDir()
	put(t, sys+"/253:1/dm/name", "vg--test-lv--root\n")
	missing := func(string) (string, error) { return "", os.ErrNotExist }
	if !volumeMatches(sys, "253:1", "vg-test/lv-root", missing) || volumeMatches(sys, "253:1", "vg/test-lv-root", missing) {
		t.Fatal("did not compare escaped LVM names")
	}
	if volumeMatches(sys, "253:1", "vg-test/lv-root", func(string) (string, error) { return "253:0", nil }) {
		t.Fatal("overrode mismatched alias")
	}
}

func TestMountedIDs(t *testing.T) {
	const fs = "6d880951-1bad-412c-8da3-50e549ee5ca1"
	const outer = "eb880951-1bad-412c-8da3-50e549ee5ca2"
	stack := RootStack{Root: "253:1", Backing: "252:3", LUKSUUID: outer}
	for _, gen := range []string{"maize", "dracut", "genkernel"} {
		id := fs
		b := manifest{Initramfs: gen, Encrypted: true, LUKSUUID: outer}
		if gen == "maize" {
			id = outer
			b.LUKSUUID = ""
		}
		b.Device = "UUID=" + id
		for _, bad := range []string{"", "mapping", "header", "unreadable", "inner"} {
			if gen == "maize" && bad == "inner" {
				continue
			}
			s := stack
			if bad == "mapping" {
				s.LUKSUUID = fs
			}
			read := func(dev, kind string) (string, error) {
				switch {
				case bad == "unreadable":
					return "", os.ErrPermission
				case dev == "253:1" && kind == "xfs" && gen != "maize":
					if bad == "inner" {
						return outer, nil
					}
					return fs, nil
				case dev == "252:3" && kind == "crypto_LUKS":
					if bad == "header" {
						return fs, nil
					}
					return strings.ToUpper(outer), nil
				}
				t.Fatal(dev, kind)
				return "", nil
			}
			if err := verifyIdentities(s, "xfs", id, b, read); (err == nil) != (bad == "") {
				t.Fatal(gen, bad, err)
			}
		}
	}
}
