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
	answers := []string{"Kestrel", "kestrel", "root", "alex", "plain", "btrfs", "../bad", "@/root", "", "custom", "genkernel", ":back", "dracut", "openrc", "offline", "x-no-elogind", "yes"}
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
	foundDisks := false
	for _, step := range r.Steps {
		if !strings.HasPrefix(step.Handbook, handbook) {
			t.Fatal(step)
		}
		for _, cmd := range step.Commands {
			if slices.Equal(cmd, []string{"awaken", "disks"}) {
				foundDisks = true
			}
			if slices.Contains(cmd, "--apply") {
				t.Fatal(cmd)
			}
		}
	}
	if !foundDisks {
		t.Fatal("missing native disk review")
	}
	edited := askGuide(t, 0, "merlin\n\n\next4\n\nbinary\n\n\n\nyes\n", "--profile", path, "--edit")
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

func TestGuideStorage(t *testing.T) {
	file := filepath.Join(t.TempDir(), "desktop.json")
	answers := []string{"kestrel", "alex", "", "", "", "vg/a b", "kestrel/root", "1TiB", "128GiB", "", "", "", "", "", "yes"}
	result := askGuide(t, 0, strings.Join(answers, "\n"), "--disk-size", "512GB", "--save", file)
	for _, part := range []string{"use --lv", "choose a root LV", "VG free 346.30 GiB", "131072 MiB", "/dev/kestrel/root", "--lv kestrel/root", "--luks-uuid LUKS_UUID"} {
		if !strings.Contains(result, part) {
			t.Fatal(part, result)
		}
	}
	var r guideReport
	if err := json.Unmarshal([]byte(askGuide(t, 0, "", "--profile", file, "--disk-size", "1TiB", "--json")), &r); err != nil || r.Machine.LV != "kestrel/root" || r.Layout == nil || r.Layout.Root <= 131072 || !slices.Contains(r.Boot.Tools.Stage, "kestrel/root") {
		t.Fatal(err, r)
	}
	for _, args := range [][]string{{"--root-size", "8GiB"}, {"--disk-size", "32GiB", "--root-size", "32GiB"}, {"--disk-size", "32GiB", "--target", "/mnt"}, {"--lv", "other/root"}} {
		askGuide(t, 1, "", append([]string{"--profile", file, "--json"}, args...)...)
	}
	text := askGuide(t, 0, "", "--batch", "--user", "alex", "--hostname", "kestrel", "--lv", "other/root")
	if !strings.Contains(text, "awaken guide --batch") || strings.Contains(text, "awaken plan --target") {
		t.Fatal("unsaved preflight lost storage choices")
	}
}

func TestGuideSeparatesHeaderAndFilesystem(t *testing.T) {
	const outer = "eb880951-1bad-412c-8da3-50e549ee5ca2"
	const inner = "6d880951-1bad-412c-8da3-50e549ee5ca1"
	for _, generator := range []string{"maize", "dracut", "genkernel", "reuse"} {
		kernel := "custom"
		if generator == "reuse" {
			kernel = "binary"
		}
		var r guideReport
		text := askGuide(t, 0, "", "--json", "--hostname", "kestrel", "--user", "alex", "--kernel", kernel, "--initramfs", generator, "--lv", "kestrel/root")
		if err := json.Unmarshal([]byte(text), &r); err != nil {
			t.Fatal(err)
		}
		r.Steps = nil
		r.Stack = &stage.RootStack{LUKSUUID: outer, FilesystemUUID: inner}
		r.buildSteps("machine.json", "/mnt")
		args := r.Boot.Tools.Stage
		if !slices.Contains(args, "kestrel/root") {
			t.Fatal(args)
		}
		if generator == "maize" {
			if !slices.Contains(args, "UUID="+outer) || slices.Contains(args, "--luks-uuid") {
				t.Fatal(args)
			}
		} else if !slices.Contains(args, "UUID="+inner) || !slices.Contains(args, outer) {
			t.Fatal(args)
		}
	}
}

func TestGuideBIOSProfile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.json")
	askGuide(t, 0, "", "--batch", "--hostname", "guest", "--user", "tester", "--loader", "extlinux", "--table", "mbr", "--disk-size", "16GiB", "--save", path, "--json")
	p, err := stage.ReadProfile(path)
	if err != nil || p.Table != "mbr" || p.Loader != "extlinux" {
		t.Fatal(p, err)
	}
	var r guideReport
	got := askGuide(t, 0, "", "--profile", path, "--disk-size", "32GiB", "--json")
	if !strings.Contains(got, "non-sparse") {
		t.Fatal("missing Extlinux boot file guidance")
	}
	if err = json.Unmarshal([]byte(got), &r); err != nil || r.Layout == nil || r.Layout.Table != "mbr" || !r.Layout.Partitions[0].Active {
		t.Fatal(got, err)
	}
	askGuide(t, 1, "", "--profile", path, "--table", "gpt", "--json")
	askGuide(t, 1, "", "--batch", "--hostname", "guest", "--user", "tester", "--table", "mbr", "--json")
	askGuide(t, 2, "", "--table=")
}
