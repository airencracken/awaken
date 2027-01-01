// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/airencracken/awaken/internal/provision"
)

func systemFixture(t *testing.T, init, config string) []string {
	t.Helper()
	d := t.TempDir()
	profile := filepath.Join(d, "guest.json")
	askGuide(t, 0, "", "--batch", "--init", init, "--hostname", "guest", "--user", "tester", "--login", "ssh", "--storage", "plain", "--kernel", "custom", "--save", profile)
	put := func(path, data string) string {
		name := filepath.Join(d, path)
		if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		return name
	}
	const dir = "boot/awaken-1234567890abcdef12345678"
	files := map[string]string{}
	for _, name := range []string{dir + "/linux", dir + "/initramfs", dir + "/grub.cfg", "boot/efi/EFI/BOOT/BOOTX64.EFI"} {
		files[name] = strings.Repeat("a", 64)
	}
	files["boot/config-7.3"] = fmt.Sprintf("%x", sha256.Sum256([]byte(config)))
	put("boot/config-7.3", config)
	data, err := json.Marshal(map[string]any{"schema": "awaken.bundle/v1", "release": "7.3", "boot": dir, "mode": "custom", "filesystem": "xfs", "initramfs": "maize", "root_device": "UUID=6d880951-1bad-412c-8da3-50e549ee5ca1", "sha256": files})
	if err != nil {
		t.Fatal(err)
	}
	put("awaken.json", string(data))
	raw := "\x00\x00\x00\x0bssh-ed25519\x00\x00\x00\x20" + strings.Repeat("a", 32)
	key := put("login.pub", "ssh-ed25519 "+base64.StdEncoding.EncodeToString([]byte(raw))+" private-comment\n")
	return []string{"--disk-size", "8GiB", "--profile", profile, "--bundle", d, "--authorized-key", key, "--stage3", put("stage.tar.xz", "wrong"), "--sha512", strings.Repeat("a", 128)}
}

const imageConfig = "CONFIG_NET=y\nCONFIG_NETDEVICES=y\nCONFIG_PACKET=y\nCONFIG_INET=y\nCONFIG_CGROUPS=y\nCONFIG_INOTIFY_USER=y\nCONFIG_TMPFS=y\n"

func TestProvisionSystem(t *testing.T) {
	args := systemFixture(t, "systemd", imageConfig)
	guide := askGuide(t, 0, "", "--profile", args[3], "--disk-size", "8GiB")
	if !strings.Contains(guide, "--bundle BOOT_BUNDLE") || !strings.Contains(guide, "--stage3 STAGE3.tar.xz") {
		t.Fatal(guide)
	}
	out := prepareCommand(t, 0, append(args, "--json")...)
	var p provision.Plan
	if err := json.Unmarshal([]byte(out), &p); err != nil || p.System == nil || p.System.Machine.Init != "systemd" || p.System.AllowRoot || p.Verified || !strings.HasPrefix(p.System.KeyID, "SHA256:") || strings.Contains(out, "private-comment") {
		t.Fatal(err, out)
	}
	for _, extra := range [][]string{{"--arise", "arise"}, {"--package", "dev-util/demo"}, {"--sha512", "bad"}, {"--authorized-key", "missing"}} {
		prepareCommand(t, 1, append(args, extra...)...)
	}
	offline := append(args, "--arise", "arise", "--repository", "repo", "--binpkgs", "cache", "--package", "sys-apps/pv")
	text := prepareCommand(t, 0, append(offline, "--allow-root-key")...)
	for _, want := range []string{"systemd", "sys-apps/pv", "binary-only", "root SSH", "Preview only"} {
		if !strings.Contains(text, want) {
			t.Error(text)
		}
	}
	for _, cp := range []string{"@world", "sys-apps/pv", "app/foo-1", "-v", "cat/pkg\nbad", "cat/pkg;touch"} {
		prepareCommand(t, 1, append(offline, "--package", cp)...)
	}
	dir := t.TempDir()
	out = prepareCommand(t, 1, append(args, "--apply", "--output", filepath.Join(dir, "guest.raw"), "--kernel", "unused", "--busybox", "unused", "--json")...)
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 || !strings.Contains(out, "SHA-512 mismatch") {
		t.Fatal(err, out, entries)
	}
}

func TestRejectUnreachableImage(t *testing.T) {
	for _, symbol := range []string{"CONFIG_NETDEVICES", "CONFIG_CGROUPS"} {
		args := systemFixture(t, "systemd", strings.Replace(imageConfig, symbol+"=y", "# "+symbol+" is not set", 1))
		if out := prepareCommand(t, 1, append(args, "--json")...); !strings.Contains(out, symbol) {
			t.Fatal(out)
		}
	}
}

func TestSystemdGuide(t *testing.T) {
	args := []string{"--init", "systemd", "--batch", "--hostname", "desk", "--user", "tester"}
	text := askGuide(t, 0, "", args...)
	if !strings.Contains(text, "amd64 systemd stage3") || !strings.Contains(text, "--init systemd") || strings.Contains(text, "OpenRC") {
		t.Fatal(text)
	}
	askGuide(t, 1, "", append(args, "--login", "nocloud")...)
	askGuide(t, 1, "", append(args, "--session", "x-elogind")...)
	askGuide(t, 1, "", append(args, "--init", "other")...)
}
