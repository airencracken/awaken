// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/airencracken/gentooling/storage"
)

func testDisks() storage.Inventory {
	return storage.Inventory{Blocks: []storage.Block{
		{Node: storage.Node{Name: "nvme0n1", Kind: "disk", Device: "259:0", Model: "fake\x1b[2Jdrive"}, DeviceBacked: true, Bytes: 1 << 40, Children: []string{"259:1"}},
		{Node: storage.Node{Name: "nvme0n1p1", Kind: "partition", Device: "259:1"}, Start: 1 << 20, Children: []string{"253:0"}, Signature: "crypto_LUKS"},
		{Node: storage.Node{Name: "dm-0", Kind: "luks2", Mapping: "outer", Device: "253:0"}, Children: []string{"253:1", "253:2"}},
		{Node: storage.Node{Name: "dm-1", Kind: "lvm", Mapping: "vg-root", Device: "253:1"}, Mounts: []storage.MountPoint{{Path: "/mnt/my root", Filesystem: "xfs"}}},
		{Node: storage.Node{Name: "dm-2", Kind: "lvm", Mapping: "vg-swap", Device: "253:2"}, Swap: true},
		{Node: storage.Node{Name: "vdb", Kind: "disk", Device: "8:16"}, Bytes: 32 << 30, DeviceBacked: true},
		{Node: storage.Node{Name: "loop0", Kind: "disk", Device: "7:0"}},
	}}
}

func TestDiskReport(t *testing.T) {
	inv := testDisks()
	r, err := reviewDisks(inv, "")
	if err != nil || len(r.Disks) != 2 || len(r.Disks[0].Layers) != 5 || len(r.Disks[1].Blockers) != 0 {
		t.Fatal(r, err)
	}
	text := r.text()
	if strings.Contains(text, "\x1b") {
		t.Fatal("unsafe model")
	}
	for _, term := range []string{"active swap", "vg-root", "/mnt/my root", "crypto_LUKS", "planning blocked", "Contents unverified"} {
		if !strings.Contains(text, term) {
			t.Error(term, text)
		}
	}
	for _, path := range []string{"/dev/nvme0n1p1", "/dev/loop0", "/dev/dm-0", "vdb", "/dev/../dev/vdb"} {
		if _, err := reviewDisks(inv, path); err == nil {
			t.Error(path)
		}
	}
	for _, mutate := range []func(*storage.Block){
		func(b *storage.Block) { b.ReadOnly = true }, func(b *storage.Block) { b.Swap = true },
		func(b *storage.Block) { b.Signature = "xfs" }, func(b *storage.Block) { b.Table = "gpt" },
		func(b *storage.Block) { b.Bytes = 0 }, func(b *storage.Block) { b.Mounts = []storage.MountPoint{{Path: "/"}} },
	} {
		x := testDisks()
		mutate(&x.Blocks[5])
		r, err := reviewDisks(x, "/dev/vdb")
		if err != nil || len(r.Disks) != 1 || len(r.Disks[0].Blockers) == 0 {
			t.Fatal(r, err)
		}
	}
}

func TestDiskGuideRefusal(t *testing.T) {
	r, err := reviewDisks(testDisks(), "/dev/nvme0n1")
	if err != nil {
		t.Fatal(err)
	}
	var out, diag bytes.Buffer
	if rc := blockedDisk(t.Context(), r, true, false, &out, &diag); rc != 1 {
		t.Fatal(rc)
	}
	var result struct {
		Blocked bool
		Review  diskReport `json:"disk_review"`
	}
	if err := json.Unmarshal(out.Bytes(), &result); err != nil || !result.Blocked || len(result.Review.Disks) != 1 || len(result.Review.Disks[0].Blockers) < 3 {
		t.Fatal(out.String(), err)
	}
	path := filepath.Join(t.TempDir(), "unsaved")
	for _, extra := range []string{"--disk-size", "--target"} {
		askGuide(t, 1, "", "--disk", "/dev/vda", "--json", "--save", path, extra, "x")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("profile created")
	}
	for _, args := range [][]string{{"--apply"}, {"--tui", "--json"}, {"extra"}} {
		if rc := run(t.Context(), append([]string{"disks"}, args...), &out, &diag); rc != 2 {
			t.Fatal(args, rc)
		}
	}
}
