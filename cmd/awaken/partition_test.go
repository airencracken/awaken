// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func draftCommand(t *testing.T, want int, args ...string) string {
	t.Helper()
	var out, diag bytes.Buffer
	if code := run(t.Context(), append([]string{"partition"}, args...), &out, &diag); code != want {
		t.Fatalf("%v: got %d want %d: %s %s", args, code, want, diag.String(), out.String())
	}
	return out.String()
}

func TestDraftImage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new disk.raw")
	args := []string{"--disk-size", "8GiB", "--sector-size", "4096", "--table", "mbr", "--loader", "extlinux", "--storage", "plain", "--edit", "resize:2:3GiB", "--edit", "add:swap:rest", "--edit", "type:3:lvm", "--edit", "undo", "--json"}
	var preview, created partitionReport
	if err := json.Unmarshal([]byte(draftCommand(t, 0, args...)), &preview); err != nil {
		t.Fatal(err)
	}
	if preview.Created != "" || preview.Schema != "awaken.partition/v1" || len(preview.Edits) != 2 || len(preview.Table.Partitions) != 3 || preview.Table.Partitions[2].Type != "0x82" || !preview.Table.Partitions[0].Active {
		t.Fatal(preview)
	}
	args = append(args, "--output", path)
	if err := json.Unmarshal([]byte(draftCommand(t, 0, args...)), &created); err != nil {
		t.Fatal(err)
	}
	got, err := (diskQuery{image: path, sector: 4096}).scan(t.Context())
	if err != nil || created.Created != path || !reflect.DeepEqual(preview.Table, created.Table) || !reflect.DeepEqual(&preview.Table, got.Disks[0].Table) {
		t.Fatal(got, err)
	}
	if !strings.Contains(draftCommand(t, 1, args...), "awaken.partition-error/v1") {
		t.Fatal("missing error schema")
	}
}

func TestDraftFailureAtomicity(t *testing.T) {
	dir := t.TempDir()
	for _, op := range []string{"undo", "redo", "add:linux:0MiB", "add:luks:1MiB", "add:linux:rest:2MiB", "resize:1:8GiB", "boot:2", "delete:1:2", "add:linux:1GiB:8GiB", "type:1:bios", "resize:1:-1GiB", "add:linux:18446744073709551616TiB"} {
		draftCommand(t, 1, "--disk-size", "8GiB", "--table", "mbr", "--edit", "add:linux:3GiB", "--edit", op, "--output", filepath.Join(dir, "new.raw"))
	}
	draftCommand(t, 1, "--disk-size", "8GiB", "--output", filepath.Join(dir, "empty.raw"))
	draftCommand(t, 1, "--disk-size", "8GiB", "--table", "mbr", "--loader", "grub-efi")
	draftCommand(t, 2, "--disk-size", "8GiB", "--storage", "lvm")
	draftCommand(t, 2, "--disk-size", "8GiB", "--output=")
	draftCommand(t, 2, "--disk-size", "8GiB", "--disk", "/dev/vda")
	if entries, err := os.ReadDir(dir); err != nil || len(entries) > 0 {
		t.Fatal(entries, err)
	}
}

func TestEditHistoryAndPlacement(t *testing.T) {
	d, err := newDraft("64MiB", "gpt", "", "", 512)
	if err != nil {
		t.Fatal(err)
	}
	apply := func(op string) {
		t.Helper()
		if err := d.apply(op); err != nil {
			t.Fatal(op, err)
		}
	}
	for _, op := range []string{"add:linux:12MiB:16MiB", "add:efi:rest", "add:lvm:rest", "boot:1", "boot:2", "delete:1", "undo", "redo"} {
		apply(op)
	}
	p := d.table().Partitions
	if len(p) != 2 || p[0].Number != 2 || !p[0].LegacyBIOS || p[0].First != 2048 || p[0].Last != 16*2048-1 || p[1].Number != 3 || p[1].First != 28*2048 {
		t.Fatal(p)
	}
	apply("undo")
	if d.table().Partitions[0].LegacyBIOS {
		t.Fatal("boot flag was not moved")
	}
	before := d.table()
	if d.apply("resize:2:32MiB") == nil || !reflect.DeepEqual(before, d.table()) {
		t.Fatal("overlap changed draft")
	}
	apply("redo")
	apply("add:swap:rest")
	if p = d.table().Partitions; p[0].First != 16*2048 || p[0].Last != 28*2048-1 || p[0].Number != 1 {
		t.Fatal(p)
	}
	apply("undo")
	apply("resize:2:rest")
	if d.apply("redo") == nil || d.table().Partitions[0].Last != 28*2048-1 {
		t.Fatal(d.table())
	}
}

func TestTemplateTypes(t *testing.T) {
	for _, loader := range []string{"grub-efi", "grub-bios", "extlinux"} {
		text := draftCommand(t, 0, "--disk-size", "16GiB", "--loader", loader)
		if !strings.Contains(text, "Linux LUKS") || !strings.Contains(text, map[string]string{"grub-efi": "EFI system", "grub-bios": "BIOS boot", "extlinux": "[legacy BIOS]"}[loader]) {
			t.Fatal(text)
		}
	}
}

func TestDecimalImagePreviewReplay(t *testing.T) {
	var r, again partitionReport
	args := []string{"--disk-size", "512GB", "--table", "gpt", "--loader", "grub-efi", "--edit", "resize:3:24GiB", "--edit", "add:swap:rest", "--edit", "undo", "--json"}
	if err := json.Unmarshal([]byte(draftCommand(t, 0, args...)), &r); err != nil {
		t.Fatal(err)
	}
	if r.Table.Sectors*512 != 512000000000 || len(r.Replay) < 3 || strings.Contains(strings.Join(r.Replay, " "), "--output") {
		t.Fatal(r)
	}
	if err := json.Unmarshal([]byte(draftCommand(t, 0, append(r.Replay[2:], "--json")...)), &again); err != nil || !reflect.DeepEqual(r, again) {
		t.Fatal(err, again)
	}
	d, err := newDraft("512GB", "gpt", "", "", 512)
	if err != nil {
		t.Fatal(err)
	}
	if err = d.apply("add:linux:rest"); err != nil || (d.table().Partitions[0].Last+1)%2048 != 0 {
		t.Fatal(err, d.table())
	}
}
