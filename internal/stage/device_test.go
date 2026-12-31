// SPDX-License-Identifier: GPL-3.0-only
package stage

import (
	"strings"
	"testing"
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
