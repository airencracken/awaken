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
	for _, s := range []string{"Read-only", "LUKS2 (AES-XTS) -> LVM PV", "'sys-fs/lvm2[lvm]'", "After login", "'x11-base/xorg-server[xorg,-elogind,-systemd]'"} {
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
