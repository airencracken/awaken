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
