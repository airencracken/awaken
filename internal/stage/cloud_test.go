// SPDX-License-Identifier: GPL-3.0-only
package stage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/airencracken/gentooling/storage"
)

const seedKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIGFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFh"

func TestStrictMetadata(t *testing.T) {
	dir := t.TempDir()
	put := func(name, s string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const good = `{"instance-id":"i-01","local-hostname":"dev-1","public-keys":["` + seedKey + `"]}`
	put("meta-data", good)
	if _, err := readSeed(dir); err == nil {
		t.Fatal("missing user-data")
	}
	put("user-data", "")
	seed, err := readSeed(dir)
	if err != nil || seed.Host != "dev-1" || seed.key != seedKey {
		t.Fatal(seed, err)
	}
	for _, bad := range []string{good + "{}", strings.Replace(good, "dev-1", "$(cmd)", 1), strings.Replace(good, "i-01", "..", 1), strings.Replace(good, seedKey, "command=bad "+seedKey, 1), strings.Replace(good, "[", `["`+seedKey+`",`, 1), `{"instance-id":"two",` + good[1:], `{"root":true,` + good[1:], strings.Repeat(" ", 8192) + good} {
		put("meta-data", bad)
		if _, err = readSeed(dir); err == nil {
			t.Fatal("accepted unsafe metadata")
		}
	}
	put("meta-data", good)
	for _, name := range []string{"network-config", "user-data", "vendor-data"} {
		put(name, "#!/bin/sh\necho untrusted")
		if _, err = readSeed(dir); err == nil {
			t.Fatal(name)
		}
		put(name, "")
	}
}

func TestCloudPolicy(t *testing.T) {
	s := Settings{Hostname: "template", User: "alex", Network: "dhcp", NoCloud: true, GrowRoot: true, AllowRoot: true}
	if err := s.validate(); err != nil {
		t.Fatal(err)
	}
	for _, set := range []func(*Settings){func(x *Settings) { x.NoCloud = false; x.KeyFile = "login" }, func(x *Settings) { x.Network = "offline" }, func(x *Settings) { x.Console = true }, func(x *Settings) { x.KeyFile = "login" }} {
		mod := s
		set(&mod)
		if mod.validate() == nil {
			t.Fatal(mod)
		}
	}
}

func TestCloudRetryBindsIdentity(t *testing.T) {
	s, err := parseSeed(metadata{"i-01", "first", []string{seedKey}})
	if err != nil {
		t.Fatal(err)
	}
	for _, root := range []bool{false, true} {
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, "keys"), 0755); err != nil {
			t.Fatal(err)
		}
		p := cloudPolicy{User: "alex", RootSSH: root, Grow: true}
		fail := errors.New("growth stopped")
		host := ""
		set := func(name string) error { host = name; return nil }
		if err = initialize(dir, p, s, func() error { return fail }, set); !errors.Is(err, fail) || host != "" {
			t.Fatal(err)
		}
		if _, err = os.Stat(filepath.Join(dir, "keys", "alex")); !os.IsNotExist(err) {
			t.Fatal(err)
		}
		other := s
		other.Fingerprint = "new key"
		if err = initialize(dir, p, other, nil, set); err == nil {
			t.Fatal("rebound first login after failure")
		}
		p.Grow = false
		if err = initialize(dir, p, s, nil, set); err != nil || host != "first" {
			t.Fatal(err)
		}
		b, err := os.ReadFile(filepath.Join(dir, "keys", "alex"))
		if err != nil || string(b) != seedKey+"\n" {
			t.Fatal(err)
		}
		if _, err = os.Stat(filepath.Join(dir, "keys", "root")); (err == nil) != root {
			t.Fatal("root policy", root, err)
		}
		b, err = os.ReadFile(filepath.Join(dir, "instance.json"))
		if err != nil || !json.Valid(b) || strings.Contains(string(b), seedKey) {
			t.Fatal(err)
		}
	}
}

func TestGrowthLayout(t *testing.T) {
	const id = "6d880951-1bad-412c-8da3-50e549ee5ca"
	const expanded = (4482 + 512) * 2048
	valid := func() table {
		return table{
			Label: "gpt", Device: "/dev/vda", Unit: "sectors", ID: id + "0", SectorSize: 512, FirstLBA: 2048, LastLBA: 4482*2048 - 34,
			Partitions: []partition{
				{Node: "/dev/vda1", Type: efiType, UUID: id + "1", Start: 2048, Size: 393216},
				{Node: "/dev/vda2", Type: linuxType, UUID: id + "2", Start: 395264, Size: 393216},
				{Node: "/dev/vda3", Type: linuxType, UUID: id + "3", Start: 788480, Size: 8388608},
			},
		}
	}
	layout := valid()
	if size, err := growthSize(layout, 4482*2048); err != nil || size != 8388608 {
		t.Fatal(size, err)
	}
	for range 2 {
		size, err := growthSize(layout, expanded)
		if err != nil || size != 9437184 {
			t.Fatal(size, err)
		}
		layout.Partitions[2].Size = size
		layout.LastLBA = expanded - 34
	}
	for _, bad := range []func(*table){
		func(x *table) { x.Label = "dos" }, func(x *table) { x.Device = "/dev/sda" }, func(x *table) { x.SectorSize = 4096 },
		func(x *table) { x.Partitions = append(x.Partitions, partition{}) }, func(x *table) { x.Partitions[2].Start++ },
		func(x *table) { x.Partitions[0].Size-- }, func(x *table) { x.Partitions[1].UUID = x.Partitions[0].UUID },
		func(x *table) { x.Partitions[2].Size++ }, func(x *table) { x.Partitions[2].Type = efiType },
		func(x *table) { x.LastLBA++ }, func(x *table) { x.Partitions[2].Attrs = "RequiredPartition" },
	} {
		layout = valid()
		bad(&layout)
		if _, err := growthSize(layout, expanded); err == nil {
			t.Fatal(layout)
		}
	}
	if _, err := growthSize(valid(), 4481*2048); err == nil {
		t.Fatal("accepted truncated disk")
	}
}

func TestResizeCommand(t *testing.T) {
	for _, tc := range []struct {
		fs, name, args string
	}{
		{"ext4", "usr/bin/resize2fs", "/dev/vda3"},
		{"xfs", "usr/sbin/xfs_growfs", "-d /"},
		{"btrfs", "usr/local/libexec/awaken-growth/btrfs", "filesystem resize max /"},
	} {
		t.Run(tc.fs, func(t *testing.T) {
			root, err := os.OpenRoot(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			if _, _, err = resizeCommand(root, tc.fs); err == nil {
				t.Fatal("missing resize tool accepted")
			}
			if err = root.MkdirAll(filepath.Dir(tc.name), 0755); err != nil {
				t.Fatal(err)
			}
			if err = root.WriteFile(tc.name, []byte("fixture"), 0644); err != nil {
				t.Fatal(err)
			}
			if _, _, err = resizeCommand(root, tc.fs); err == nil {
				t.Fatal("non-executable resize tool accepted")
			}
			if err = root.Chmod(tc.name, 0755); err != nil {
				t.Fatal(err)
			}
			tool, args, err := resizeCommand(root, tc.fs)
			if err != nil || tool != "/"+tc.name || strings.Join(args, " ") != tc.args {
				t.Fatal(tool, args, err)
			}
			if _, _, err = resizeCommand(root, tc.name); err == nil {
				t.Fatal("path accepted as filesystem")
			}
		})
	}
}

func TestBtrfsGrowthRequiresSingleDevice(t *testing.T) {
	for _, extra := range []string{"", "devices/vdb", "devinfo/2"} {
		dir := t.TempDir()
		for _, name := range []string{"devices/vda3", "devinfo/1", extra} {
			if err := os.MkdirAll(filepath.Join(dir, name), 0755); err != nil {
				t.Fatal(err)
			}
		}
		if err := checkBtrfs(dir); (err != nil) != (extra != "") {
			t.Fatal(extra, err)
		}
	}
}

func TestSeedDeviceLabel(t *testing.T) {
	for _, label := range []string{"CIDATA", "OTHER"} {
		b, err := storage.FATSeed(label, 1, map[string][]byte{"user-data": nil})
		if err != nil {
			t.Fatal(err)
		}
		if err := checkSeedVolume(bytes.NewReader(b), int64(len(b))); (err == nil) != (label == "CIDATA") {
			t.Fatal(label, err)
		}
		if err := checkSeedVolume(bytes.NewReader(b[:512]), int64(len(b))); err == nil {
			t.Fatal("accepted only a boot sector")
		}
	}
}

func TestSeedCancellation(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	seed, err := parseSeed(metadata{"id", "server", []string{seedKey}})
	if err != nil {
		t.Fatal(err)
	}
	if err = seed.Write(ctx, filepath.Join(dir, "image")); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if list, err := os.ReadDir(dir); err != nil || len(list) != 0 {
		t.Fatal(list, err)
	}
}
