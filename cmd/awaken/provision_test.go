// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/airencracken/awaken/internal/provision"
)

func prepareCommand(t *testing.T, want int, args ...string) string {
	t.Helper()
	var out, diag bytes.Buffer
	if code := run(t.Context(), append([]string{"provision"}, args...), &out, &diag); code != want {
		t.Fatalf("%v returned %d, wanted %d: %s %s", args, code, want, diag.String(), out.String())
	}
	return out.String()
}

func TestProvisionReview(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "machine.json")
	askGuide(t, 0, "", "--batch", "--hostname", "guest", "--user", "tester", "--loader", "extlinux", "--table", "mbr", "--fs", "btrfs", "--lv", "guest/system", "--subvol", "@/root", "--save", file)
	path := filepath.Join(dir, "trial.raw")
	out := prepareCommand(t, 0, "--disk-size", "16GiB", "--profile", file, "--output", path, "--key-file", "missing", "--edit", "resize:2:6GiB", "--sector-size", "4096", "--root-size", "4GiB", "--json")
	var p provision.Plan
	if err := json.Unmarshal([]byte(out), &p); err != nil || p.Verified || p.Storage != "luks-lvm" || p.Volume != "guest/system" || p.RootMiB != 4096 || p.FreeMiB != 2012 || p.Subvolume != "@/root" || p.Table.SectorSize != 4096 || p.Table.Format != "mbr" || p.Output != path || strings.Contains(out, "missing") {
		t.Fatal(err, out)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("preview created image")
	}
	if !strings.Contains(prepareCommand(t, 0, "--disk-size", "8GiB"), "Preview only") {
		t.Fatal("missing preview warning")
	}
	for _, extra := range [][]string{
		{"--apply", "--output", path}, {"--profile", file, "--loader", "grub-efi"},
		{"--edit", "delete:1"}, {"--edit", "type:3:linux"}, {"--edit", "resize:3:3GiB"},
		{"--storage", "plain", "--key-file", "missing"}, {"--fs", "btrfs", "--subvol", "@/../root"},
		{"--fs", "btrfs", "--subvol", "$(bad)"}, {"--lv", "vg/root;echo"}, {"--loader", "grub-efi", "--table", "mbr"},
	} {
		got := prepareCommand(t, 1, append([]string{"--disk-size", "8GiB", "--json"}, extra...)...)
		if !strings.Contains(got, "awaken.provision-error/v1") {
			t.Fatal(got)
		}
	}
	prepareCommand(t, 2, "--disk-size", "8GiB", "--disk", "/dev/vda")
}

func TestImageKey(t *testing.T) {
	key := filepath.Join(t.TempDir(), "secret")
	data := []byte("preserve\x00bytes\n")
	if err := os.WriteFile(key, data, 0600); err != nil {
		t.Fatal(err)
	}
	var diag bytes.Buffer
	if got, err := imageKey(key, &diag); err != nil || !bytes.Equal(got, data) || diag.Len() != 0 {
		t.Fatal("private key file read failed")
	}
	if err := os.Symlink(key, key+".link"); err != nil {
		t.Fatal(err)
	}
	if _, err := imageKey(key+".link", &diag); err == nil {
		t.Fatal("accepted symlink")
	}
	if err := os.Chmod(key, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := imageKey(key, &diag); err == nil {
		t.Fatal("accepted public key file")
	}
	if err := os.Chmod(key, 0600); err != nil {
		t.Fatal(err)
	}
	for _, n := range []int64{0, 4097} {
		if err := os.Truncate(key, n); err != nil {
			t.Fatal(err)
		}
		if _, err := imageKey(key, &diag); err == nil {
			t.Fatal(n)
		}
	}
}

func TestGuideProvisionHandoff(t *testing.T) {
	for _, save := range []bool{false, true} {
		args := []string{"--batch", "--json", "--hostname", "desk", "--user", "tester", "--disk-size", "512GB", "--lv", "kestrel/sys", "--root-size", "32GiB", "--fs", "btrfs", "--subvol", "@/root"}
		if save {
			args = append(args, "--save", filepath.Join(t.TempDir(), "new profile.json"))
		}
		var r guideReport
		if err := json.Unmarshal([]byte(askGuide(t, 0, "", args...)), &r); err != nil {
			t.Fatal(err)
		}
		found := false
		for _, s := range r.Steps {
			for _, a := range s.Commands {
				if len(a) < 2 || a[0] != "awaken" || a[1] != "provision" {
					continue
				}
				var p provision.Plan
				got := prepareCommand(t, 0, append(a[2:], "--json")...)
				if err := json.Unmarshal([]byte(got), &p); err != nil || p.Verified || p.Output != "" || p.RootMiB != r.Layout.Root || p.Volume != "kestrel/sys" || p.Subvolume != "@/root" || p.FreeMiB != r.Layout.Free {
					t.Fatal(err, got)
				}
				found = true
			}
		}
		if !found {
			t.Fatal("missing provision preview")
		}
	}
}
