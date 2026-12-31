// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/airencracken/awaken/internal/stage"
)

func askGuide(t *testing.T, want int, stdin string, args ...string) string {
	t.Helper()
	var out, diag bytes.Buffer
	if rc := guide(t.Context(), args, strings.NewReader(stdin), &out, &diag); rc != want {
		t.Fatalf("%v got %d, want %d\n%s\n%s", args, rc, want, diag.String(), out.String())
	}
	return out.String()
}

func TestInterviewProfile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "laptop's plan.json")
	answers := []string{"Kestrel", "kestrel", "root", "alex", "plain", "btrfs", "../bad", "@/root", "", "custom", "genkernel", ":back", "dracut", "offline", "x-no-elogind", "yes"}
	text := askGuide(t, 0, strings.Join(answers, "\n"), "--save", path)
	for _, term := range []string{"lowercase", "non-root", "relative Btrfs", "@/root", "--profile", "dracut", "x-no-elogind", "Profile saved", "--pretend", handbook + "Stage"} {
		if !strings.Contains(text, term) {
			t.Fatal(term, text)
		}
	}
	p, err := stage.ReadProfile(path)
	if err != nil || p.User != "alex" || p.Network != "offline" || p.Login != "console" || p.Initramfs != "dracut" {
		t.Fatal(p, err)
	}
	var r guideReport
	if err = json.Unmarshal([]byte(askGuide(t, 0, "", "--profile", path, "--json")), &r); err != nil {
		t.Fatal(err)
	}
	if r.Machine != p || r.Blocked || len(r.Steps) < 6 || !slices.Contains(r.Boot.Tools.Guided, path) || !slices.Contains(r.Boot.Tools.Stage, "@/root") {
		t.Fatal(r)
	}
	for _, step := range r.Steps {
		if !strings.HasPrefix(step.Handbook, handbook) {
			t.Fatal(step)
		}
		for _, cmd := range step.Commands {
			if slices.Contains(cmd, "--apply") {
				t.Fatal(cmd)
			}
		}
	}
	edited := askGuide(t, 0, "merlin\n\n\next4\n\nbinary\n\n\nyes\n", "--profile", path, "--edit")
	if !strings.Contains(edited, "--hostname merlin") || strings.Contains(edited, "--profile") || strings.Contains(edited, "@/root") {
		t.Fatal(edited)
	}
	if after, err := stage.ReadProfile(path); err != nil || after != p {
		t.Fatal(after, err)
	}
}

func TestGuideRefusals(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "profile")
	for _, stop := range []string{":quit\n", "kestrel\nalex\n"} {
		if !strings.Contains(askGuide(t, 0, stop, "--save", path), "Cancelled") {
			t.Fatal(stop)
		}
	}
	args := []string{"--hostname", "kestrel", "--user", "alex", "--json", "--save", path}
	var r guideReport
	if err := json.Unmarshal([]byte(askGuide(t, 1, "", append(args, "--target", dir)...)), &r); err != nil || !r.Blocked || r.Destination == nil {
		t.Fatal(err, r)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("saved on cancellation or blocker", err)
	}
	askGuide(t, 0, "", args...)
	for _, extra := range [][]string{{"--profile", path, "--user", "sam"}, {"--profile", path, "--save", path}, {"--hostname", "name", "--user", "tester", "--login", "ssh", "--network", "offline"}} {
		result := askGuide(t, 1, "", append(extra, "--json")...)
		if !json.Valid([]byte(result)) || !strings.Contains(result, "awaken.guide-error/v1") {
			t.Fatal(result)
		}
	}
	askGuide(t, 2, "", "--apply")
	askGuide(t, 2, "", "--tui", "--json")
}

func TestProfileLoginAndInstall(t *testing.T) {
	file := filepath.Join(t.TempDir(), "host.json")
	askGuide(t, 0, "", "--batch", "--user", "alex", "--hostname", "server", "--login", "ssh", "--save", file)
	remote := askGuide(t, 0, "", "--profile", file)
	if strings.Contains(remote, "Test console login") || !strings.Contains(remote, "Test SSH") {
		t.Fatal(remote)
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{nil, "authorized-key"}, {[]string{"--hostname", "other"}, "comes from"},
		{[]string{"--console-passwords=false"}, "comes from"}, {[]string{"--nocloud"}, "comes from"},
	} {
		var out, diag bytes.Buffer
		args := []string{"install", "--target", t.TempDir(), "--from", "missing", "--json", "--profile", file}
		if rc := run(t.Context(), append(args, tc.args...), &out, &diag); rc != 1 || !json.Valid(out.Bytes()) || !strings.Contains(out.String(), tc.want) {
			t.Fatal(rc, out.String(), diag.String())
		}
	}
	text := askGuide(t, 0, "", "--batch", "--user", "alex", "--hostname", "host", "--loader", "grub-bios")
	if strings.Contains(text, "awaken install") || !strings.Contains(text, "Manual installation required") {
		t.Fatal(text)
	}
}

func TestProfileStaysOutsideEmptyTarget(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "root")
	if err := os.Mkdir(root, 0755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(parent, "mount")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{root, link} {
		if outsideTarget(root, filepath.Join(dir, "machine")) == nil {
			t.Fatal(dir)
		}
	}
	if err := outsideTarget(root, filepath.Join(parent, "machine")); err != nil {
		t.Fatal(err)
	}
}

func TestGuideKernelBlockStopsSave(t *testing.T) {
	d := t.TempDir()
	file := filepath.Join(d, "machine.json")
	cfg := filepath.Join(d, "config")
	if err := os.WriteFile(cfg, []byte("CONFIG_X86_64=y\n# CONFIG_XFS_FS is not set\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var r guideReport
	text := askGuide(t, 1, "", "--hostname", "kestrel", "--user", "alex", "--kernel-config", cfg, "--save", file, "--json")
	if err := json.Unmarshal([]byte(text), &r); err != nil || !r.Blocked || !r.Boot.Blocked || r.Saved != "" {
		t.Fatal(text, err)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatal("wrote file for blocked kernel", err)
	}
}
