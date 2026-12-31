// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/airencracken/awaken/internal/stage"
)

func TestKernelAction(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	dir := t.TempDir() + "/bundle"
	args := []string{"kernel", "stage", "--kernel-tree", "/src", "--config", "seed", "--busybox", "bb", "--fs", "xfs", "--device", "/dev/vda", "--output", dir}
	var out, diag bytes.Buffer
	if rc := run(t.Context(), append(args, "--json"), &out, &diag); rc != 0 {
		t.Fatal(rc, diag.String())
	}
	var r stage.Report
	if err := json.Unmarshal(out.Bytes(), &r); err != nil || r.Schema != "awaken.kernel-stage/v1" || r.Applied || r.Mode != "custom" {
		t.Fatal(r, err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("preview wrote output")
	}
	out.Reset()
	if rc := run(t.Context(), args, &out, &diag); rc != 0 || !strings.Contains(out.String(), "Preview only") {
		t.Fatal(rc, out.String())
	}
	out.Reset()
	if rc := run(t.Context(), []string{"kernel", "install", "--from", dir, "--target", "/", "--json", "--apply"}, &out, &diag); rc != 1 || !strings.Contains(out.String(), "running root") {
		t.Fatal(rc, out.String())
	}
	for _, a := range [][]string{append(args, "--json", "--tui"), {"kernel", "install", "--apply"}, {"kernel", "stage", "--loader", "extlinux"}} {
		if rc := run(t.Context(), a, &out, &diag); rc != 2 {
			t.Fatal(a, rc)
		}
	}
}

func TestDracutCLI(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	args := []string{"kernel", "stage", "--kernel-tree", "/src", "--config", "/seed", "--initramfs", "dracut", "--fs", "xfs", "--device", "UUID=6d880951-1bad-412c-8da3-50e549ee5ca1", "--output", t.TempDir() + "/bundle"}
	var out, diag bytes.Buffer
	for _, a := range [][]string{args, {"first-boot", "--kernel", "custom", "--initramfs", "dracut"}} {
		out.Reset()
		if rc := run(t.Context(), a, &out, &diag); rc != 0 || !strings.Contains(out.String(), "dracut") || strings.Contains(out.String(), "--busybox") {
			t.Fatal(rc, diag.String(), out.String())
		}
		out.Reset()
		if rc := run(t.Context(), append(a, "--json"), &out, &diag); rc != 0 || !json.Valid(out.Bytes()) || !strings.Contains(out.String(), `"initramfs":"dracut"`) {
			t.Fatal(rc, diag.String(), out.String())
		}
	}
	for _, a := range [][]string{{"first-boot", "--kernel", "binary", "--initramfs", "dracut"}, append(args, "--busybox", "bb"), append(args, "--initramfs", "invalid")} {
		out.Reset()
		if rc := run(t.Context(), a, &out, &diag); rc == 0 {
			t.Fatal(a, out.String())
		}
	}
}

func TestGenkernelPlanAndMigrateRoute(t *testing.T) {
	var out, diag bytes.Buffer
	if rc := run(t.Context(), []string{"first-boot", "--kernel", "custom", "--initramfs", "genkernel", "--storage", "luks-lvm", "--json"}, &out, &diag); rc != 0 || !json.Valid(out.Bytes()) {
		t.Fatal(rc, diag.String())
	}
	for _, want := range []string{"/usr/bin/test", "sys-kernel/genkernel", `"--initramfs","genkernel"`, "UUID=FILESYSTEM_UUID", "--luks-uuid", "vg0/root"} {
		if !strings.Contains(out.String(), want) {
			t.Fatal(want, out.String())
		}
	}
	if strings.Contains(out.String(), "--busybox") || strings.Contains(out.String(), "--apply") {
		t.Fatal(out.String())
	}
	d := t.TempDir()
	t.Setenv("PATH", d)
	if err := os.WriteFile(d+"/maize", []byte("#!/bin/sh\nprintf '%s\\n' \"$@\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if rc := run(t.Context(), []string{"kernel", "migrate", "--from", "genkernel", "--config", "one file", "--tui"}, &out, &diag); rc != 0 || out.String() != "boot\nmigrate\n--from\ngenkernel\n--config\none file\n--tui\n" {
		t.Fatal(rc, out.String(), diag.String())
	}
}

func TestKernelStageGenkernelCache(t *testing.T) {
	d := t.TempDir()
	cache := d + "/cache"
	if err := os.Mkdir(cache, 0700); err != nil {
		t.Fatal(err)
	}
	args := []string{"kernel", "stage", "--kernel-tree", "/src", "--config", "seed", "--fs", "ext4", "--device", "UUID=6d880951-1bad-412c-8da3-50e549ee5ca1", "--initramfs", "genkernel", "--genkernel-cache", cache, "--output", d + "/out"}
	var text, data, diag bytes.Buffer
	if rc := run(t.Context(), args, &text, &diag); rc != 0 || !strings.Contains(text.String(), cache) {
		t.Fatal(rc, text.String(), diag.String())
	}
	if rc := run(t.Context(), append(args, "--json"), &data, &diag); rc != 0 {
		t.Fatal(rc, diag.String())
	}
	var r stage.Report
	if err := json.Unmarshal(data.Bytes(), &r); err != nil || r.Applied || !strings.Contains(describe(r), cache) {
		t.Fatal(err, r)
	}
}
