// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/airencracken/awaken/internal/plan"
	"github.com/airencracken/awaken/internal/stage"
)

func TestCloudSeedCLI(t *testing.T) {
	dir := t.TempDir()
	key := filepath.Join(dir, "login.pub")
	const pub = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIGFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFh"
	if err := os.WriteFile(key, []byte(pub+" private comment\n"), 0600); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "seed with spaces.img")
	args := []string{"cloud", "seed", "--instance-id", "i-a", "--hostname", "boot", "--authorized-key", key, "--output", file}
	call := func(want int, more ...string) string {
		t.Helper()
		var out, diag bytes.Buffer
		if rc := run(t.Context(), append(args, more...), &out, &diag); rc != want {
			t.Fatal(rc, diag.String())
		}
		if strings.Contains(out.String(), pub) || strings.Contains(out.String(), "private comment") {
			t.Fatal("exposed the key")
		}
		return out.String()
	}
	if !strings.Contains(call(0), "Preview only") {
		t.Fatal("missing preview")
	}
	var report struct {
		Schema, Hostname, Output string
		Applied                  bool
	}
	if err := json.Unmarshal([]byte(call(0, "--json")), &report); err != nil || report.Applied || report.Schema != "awaken.seed/v1" || report.Hostname != "boot" || report.Output != file {
		t.Fatal(report, err)
	}
	call(2, "--json", "--tui")
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatal("preview wrote a seed")
	}
	if err := os.WriteFile(file, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if !json.Valid([]byte(call(1, "--apply", "--json"))) {
		t.Fatal("invalid error report")
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != "keep" {
		t.Fatal("overwrote destination", err)
	}
	original := os.Getenv("PATH")
	t.Setenv("PATH", t.TempDir())
	args[len(args)-1] = filepath.Join(dir, "new disk.img")
	if err := json.Unmarshal([]byte(call(0, "--json", "--apply")), &report); err != nil || !report.Applied {
		t.Fatal(report, err)
	}
	if fi, err := os.Stat(report.Output); err != nil || fi.Mode().Perm() != 0600 || fi.Size() != 8<<20 {
		t.Fatal(fi, err)
	}
	t.Setenv("PATH", original)
	t.Run("FAT round trip", func(t *testing.T) {
		if _, err := exec.LookPath("mcopy"); err != nil {
			t.Skip("mcopy required for independent interoperability check")
		}
		for _, name := range []string{"meta-data", "user-data"} {
			b, err := exec.Command("mcopy", "-i", report.Output, "::/"+name, "-").Output()
			if err != nil {
				t.Fatal(err)
			}
			if name == "user-data" && len(b) != 0 {
				t.Fatal("nonempty user-data")
			}
			if name == "meta-data" && (!json.Valid(b) || !strings.Contains(string(b), pub) || strings.Contains(string(b), "comment")) {
				t.Fatal("wrong metadata")
			}
		}
	})
}

func TestGuidedCloudReview(t *testing.T) {
	r := stage.Guided{Settings: stage.Settings{NoCloud: true, GrowRoot: true, AllowRoot: true}}
	r.Boot.Mounts = []plan.Mount{{Filesystem: "ext4"}}
	report := describeGuided(r)
	for _, term := range []string{"Root SSH enabled", "/dev/vdb", "/dev/vda3", "ext4"} {
		if !strings.Contains(report, term) {
			t.Fatal(report)
		}
	}
	r.Boot.Mounts[0].Filesystem = "xfs"
	if text := describeGuided(r); !strings.Contains(text, "xfs") || strings.Contains(text, "ext4") {
		t.Fatal(text)
	}
	r.GrowRoot = false
	r.AllowRoot = false
	if text := describeGuided(r); strings.Contains(text, "/dev/vda3") || !strings.Contains(text, "Root SSH disabled") {
		t.Fatal(text)
	}
}
