// SPDX-License-Identifier: GPL-3.0-only
package stage

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/airencracken/awaken/internal/plan"
)

func testMachine() Profile {
	return Profile{Schema: ProfileSchema, Hostname: "kestrel", User: "alex", Login: "console", Network: "dhcp",
		FS: "btrfs", Subvol: "@/root", Storage: "luks-lvm", Loader: "grub-efi", Kernel: "custom", Initramfs: "maize", Session: "console"}
}

func TestMachineFile(t *testing.T) {
	dir := t.TempDir()
	name := filepath.Join(dir, "machine.json")
	p := testMachine()
	if err := p.Save(name); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(name); err != nil || st.Mode().Perm() != 0600 {
		t.Fatal(st, err)
	}
	q := p
	q.Hostname = "merlin"
	if err := q.Save(name); err == nil {
		t.Fatal("overwrote machine")
	}
	if got, err := ReadProfile(name); err != nil || got != p {
		t.Fatal(got, err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(filepath.Join(dir, "absent"), link); err != nil {
		t.Fatal(err)
	}
	if err := p.Save(link); err == nil {
		t.Fatal("overwrote broken symlink")
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 2 {
		t.Fatal(entries, err)
	}
	raw, _ := json.Marshal(p)
	for _, bad := range []string{
		string(raw) + "{}", strings.Replace(string(raw), ProfileSchema, "awaken.machine/v2", 1),
		strings.Replace(string(raw), "@/root", "../outside", 1),
		strings.Replace(string(raw), "alex", "root", 1),
		strings.Replace(string(raw), "custom", "binary", 1),
		strings.Repeat(" ", 16<<10) + string(raw),
		`{"login":"nocloud",` + string(raw[1:]), `{"Login":"ssh",` + string(raw[1:]),
		`{"allow_root_key":true,` + string(raw[1:]), `{"apply":"yes",` + string(raw[1:]),
		`{"subvolume":null,` + string(raw[1:]),
	} {
		if err := os.WriteFile(name, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadProfile(name); err == nil {
			t.Errorf("accepted bad profile %.120s", bad)
		}
	}
}

func TestProfileChecksReviewedBundle(t *testing.T) {
	p := testMachine()
	b := Installation{Mounts: []plan.Mount{{Filesystem: "btrfs"}}, Subvol: "@/root", LV: "vg0/root", Encrypted: true, Mode: "custom", Initramfs: "maize"}
	if err := p.CheckBoot(b); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*Profile){
		func(p *Profile) { p.Storage = "luks" }, func(p *Profile) { p.Storage = "lvm" },
		func(p *Profile) { p.Subvol = "@" }, func(p *Profile) { p.FS = "ext4" },
		func(p *Profile) { p.Initramfs = "dracut" }, func(p *Profile) { p.Kernel = "binary" },
		func(p *Profile) { p.Loader = "extlinux" },
		func(p *Profile) { p.LV = "kestrel/root" },
	} {
		q := p
		mutate(&q)
		if q.CheckBoot(b) == nil {
			t.Fatal("accepted mismatched machine", q)
		}
	}
}

func TestProfileCredentials(t *testing.T) {
	for _, tc := range []struct {
		login, network, key string
		root, grow, ok      bool
	}{
		{"console", "offline", "", false, false, true},
		{"console", "dhcp", "key", false, false, false},
		{"ssh", "dhcp", "", false, false, false},
		{"ssh", "dhcp", "key", false, false, true},
		{"console-ssh", "dhcp", "key", true, false, true},
		{"ssh", "offline", "key", false, false, false},
		{"nocloud", "dhcp", "", false, true, true},
		{"nocloud", "dhcp", "key", false, false, false},
		{"console", "offline", "", true, false, false},
	} {
		p := testMachine()
		p.Login, p.Network = tc.login, tc.network
		s, err := p.Settings(tc.key, tc.root, tc.grow)
		if (err == nil) != tc.ok || s.AllowRoot != tc.root || s.GrowRoot != tc.grow || s.Console != strings.HasPrefix(tc.login, "console") {
			t.Fatal(tc, s, err)
		}
	}
}
