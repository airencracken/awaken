// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/airencracken/awaken/internal/plan"
)

func TestFirstBootCLI(t *testing.T) {
	call := func(want int, args ...string) string {
		t.Helper()
		var out, stderr bytes.Buffer
		code := run(t.Context(), append([]string{"first-boot"}, args...), &out, &stderr)
		if code != want {
			t.Fatalf("%v got %d: %s %s", args, code, out.String(), stderr.String())
		}
		return out.String()
	}
	for _, args := range [][]string{{"--json", "--tui"}, {"--target", "/dev/sda"}, {"--apply"}, {"--fs", "../xfs"}, {"--loader", "other"}, {"--session", "X;bogus"}, {"--storage", "unknown"}} {
		if call(2, args...) != "" {
			t.Fatal("unexpected plan", args)
		}
	}
	text := call(0, "--session", "x-no-elogind")
	for _, s := range []string{"Read-only", "awaken install --from", "--network offline --console-passwords", "awaken kernel install --from", "LUKS2 (AES-XTS) -> LVM PV", "'sys-fs/lvm2[lvm]'", "After login", "'x11-base/xorg-server[xorg,-elogind,-systemd]'"} {
		if !strings.Contains(text, s) {
			t.Fatal(text)
		}
	}
	if strings.Contains(strings.Split(text, "After login")[0], "elogind") {
		t.Fatal(text)
	}
	name := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(name, []byte("# CONFIG_BLK_DEV_INITRD is not set\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var p plan.FirstBoot
	if err := json.Unmarshal([]byte(call(1, "--kernel-config", name, "--json")), &p); err != nil || !p.Blocked || p.Schema != "awaken.first-boot/v1" || !p.ReadOnly || p.Config != name || p.Choices.Storage != "luks-lvm" {
		t.Fatal(p, err)
	}
}

func TestCustomPlanReadOnly(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "user's config")
	fragment := filepath.Join(dir, "fragment")
	marker := filepath.Join(dir, "launched")
	tree := "$(touch " + marker + ")"
	if err := os.WriteFile(cfg, []byte("# CONFIG_XFS_FS is not set\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "maize"), []byte("#!/bin/sh\n: >\"$MARKER\"\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MARKER", marker)
	t.Setenv("PATH", dir)
	args := []string{"first-boot", "--kernel", "custom", "--kernel-tree", tree, "--kernel-config", cfg, "--fragment", fragment}
	var out, diag bytes.Buffer
	if code := run(t.Context(), args, &out, &diag); code != 1 {
		t.Fatal(code, diag.String())
	}
	for _, want := range []string{"gentoo-sources", "Custom kernel", "'" + tree + "'", `user'"'"'s config'`, "--set CONFIG_XFS_FS=y", "--tui"} {
		if !strings.Contains(out.String(), want) {
			t.Fatal(want, out.String())
		}
	}
	out.Reset()
	if code := run(t.Context(), append(args, "--json"), &out, &diag); code != 1 {
		t.Fatal(code, diag.String())
	}
	var p plan.FirstBoot
	if err := json.Unmarshal(out.Bytes(), &p); err != nil || !p.ReadOnly || !p.Blocked || p.Choices.Kernel != "custom" || p.Tools.Edit[3] != tree || p.Config != cfg {
		t.Fatal(p, err)
	}
	for _, path := range []string{marker, fragment} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatal(path, err)
		}
	}
	for _, bad := range [][]string{{"--kernel", "other"}, {"--kernel-tree", "a\x1b[1m"}, {"--watch-log", "file\nq"}} {
		if code := run(t.Context(), append([]string{"first-boot"}, bad...), &out, &diag); code != 2 {
			t.Fatal(code, bad)
		}
	}
}
