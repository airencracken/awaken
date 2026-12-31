// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestKernelReview(t *testing.T) {
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	var out, stderr bytes.Buffer
	if rc := run(t.Context(), []string{"kernel", "--help"}, &out, &stderr); rc != 0 || !strings.Contains(out.String(), "TRUSTED") {
		t.Fatal(rc, out.String())
	}
	args := []string{"kernel", "--kernel-tree", "/src/a tree", "--symbol", "$(echo x)", "--json"}
	if rc := run(t.Context(), args, &out, &stderr); rc != 1 || !strings.Contains(stderr.String(), "maize on PATH") {
		t.Fatal(rc, stderr.String())
	}
	if err := os.WriteFile(filepath.Join(bin, "maize"), []byte("#!/bin/sh\nprintf '<%s>' \"$@\"\nprintf warning >&2\nexit 2\n"), 0755); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	stderr.Reset()
	if rc := run(t.Context(), args, &out, &stderr); rc != 2 || out.String() != "<review><--evidence><--kernel-tree></src/a tree><--symbol><$(echo x)><--json>" || stderr.String() != "warning" {
		t.Fatal(rc, out.String(), stderr.String())
	}
}

func TestKernelWatch(t *testing.T) {
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	if err := os.WriteFile(filepath.Join(bin, "maize"), []byte("#!/bin/sh\nprintf '<%s>' \"$@\"\n"), 0755); err != nil {
		t.Fatal(err)
	}
	var out, diag bytes.Buffer
	if code := run(t.Context(), []string{"kernel", "watch", "--once", "--json", "--reference-modules", "/mnt/a b"}, &out, &diag); code != 0 || out.String() != "<watch><--once><--json><--reference-modules></mnt/a b>" {
		t.Fatal(code, out.String(), diag.String())
	}
}
