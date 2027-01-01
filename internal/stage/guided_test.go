// SPDX-License-Identifier: GPL-3.0-only
package stage

import (
	"encoding/base64"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/airencracken/awaken/internal/plan"
)

func TestGuidedChoices(t *testing.T) {
	s := Settings{User: "new-user", Hostname: "laptop-1", Network: "offline", Console: true}
	if err := s.validate(); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"root", "-option", "../root", "user;id", "foo\nbar", "two names"} {
		cur := s
		cur.User = bad
		if cur.validate() == nil {
			t.Errorf("accepted user %q", bad)
		}
	}
	for _, bad := range []string{"-name", "host.", "localhost", "host\ncmd", strings.Repeat("a", 64)} {
		cur := s
		cur.Hostname = bad
		if cur.validate() == nil {
			t.Errorf("accepted hostname %q", bad)
		}
	}
	s.Console = false
	if s.validate() == nil {
		t.Fatal("no login")
	}
	s.KeyFile = "pub"
	if s.validate() == nil {
		t.Fatal("SSH only without a network")
	}
	s.Network = "dhcp"
	if err := s.validate(); err != nil {
		t.Fatal(err)
	}
	s.Console = true
	s.KeyFile = ""
	s.AllowRoot = true
	if s.validate() == nil {
		t.Fatal("root SSH without key")
	}
	cmd := exec.Command("bash", "-n")
	cmd.Stdin = strings.NewReader(configure)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
}

func TestPublicKey(t *testing.T) {
	raw := "\x00\x00\x00\x0bssh-ed25519\x00\x00\x00\x20" + strings.Repeat("a", 32)
	pub := "ssh-ed25519 " + base64.StdEncoding.EncodeToString([]byte(raw))
	key, id, err := publicKey([]byte(pub + " local comment\r\n"))
	if err != nil || !strings.HasPrefix(id, "SHA256:") || key != pub {
		t.Fatal(err, id, key)
	}
	for _, bad := range []string{"", "-----BEGIN OPENSSH PRIVATE KEY-----", "restrict " + pub, pub + "\n" + pub, pub[:len(pub)-4], "ssh-ed25519 " + base64.StdEncoding.EncodeToString([]byte(strings.Repeat("x", 51)))} {
		if _, _, err = publicKey([]byte(bad)); err == nil {
			t.Fatal("accepted malformed or extra key")
		}
	}
}

func TestPersistentMounts(t *testing.T) {
	const fs = "6d880951-1bad-412c-8da3-50e549ee5ca1"
	const boot = "eb880951-1bad-412c-8da3-50e549ee5ca2"
	ms := []plan.Mount{{Source: "inner", Filesystem: "btrfs"}, {Source: "boot", Device: "boot", Filesystem: "ext4"}, {Source: "esp", Device: "esp", Filesystem: "vfat"}}
	ids := map[string]string{"inner": fs, "boot": boot, "esp": "CAFE-ABCD"}
	lookup := func(s string) (string, error) { return s, nil }
	read := func(d, fs string) (string, error) { return ids[d], nil }
	tab, err := fstab(ms, "@/root", read, lookup)
	want := "UUID=" + fs + " / btrfs defaults,subvol=@/root 0 0\nUUID=" + boot + " /boot ext4 defaults 0 0\nUUID=CAFE-ABCD /boot/efi vfat umask=0077 0 0\n"
	if err != nil || tab != want {
		t.Fatal(err, tab)
	}
	if _, err = fstab(ms, "@/root\n/dev/sda", read, lookup); err == nil {
		t.Fatal("unsafe subvolume")
	}
	if _, err = fstab(ms, "", read, func(string) (string, error) { return "inner", nil }); err == nil {
		t.Fatal("same block device")
	}
	ids["boot"] = strings.ToUpper(fs)
	if _, err = fstab(ms, "", read, lookup); err == nil {
		t.Fatal("duplicate filesystem UUIDs")
	}
	delete(ids, "boot")
	if _, err = fstab(ms, "", read, lookup); err == nil {
		t.Fatal("missing UUID")
	}
}

func TestFreshStage(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	s := Settings{User: "tester", KeyFile: "key", Network: "dhcp"}
	for _, dir := range []string{"etc/ssh/sshd_config.d", "etc/init.d", "usr/sbin", "home", "root"} {
		if err := root.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	for name, data := range map[string]string{"etc/gentoo-release": "", "etc/passwd": "root:x:0:0::/root:/bin/bash\n", "etc/fstab": "# defaults\n", "etc/init.d/hostname": "", "etc/init.d/sshd": "", "etc/init.d/dhcpcd": "", "usr/sbin/useradd": "", "etc/ssh/sshd_config": "# Gentoo\n\nInclude \"/etc/ssh/sshd_config.d/*.conf\"\n"} {
		if err := root.WriteFile(name, []byte(data), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := fresh(root, s, "ext4"); err != nil {
		t.Fatal(err)
	}
	const conf = "etc/ssh/sshd_config"
	stock, err := root.ReadFile(conf)
	if err != nil {
		t.Fatal(err)
	}
	for _, prefix := range []string{"PermitRootLogin yes", "Match User root", "Include /other.conf"} {
		if err := root.WriteFile(conf, append([]byte(prefix+"\n"), stock...), 0644); err != nil {
			t.Fatal(err)
		}
		if fresh(root, s, "ext4") == nil {
			t.Errorf("accepted SSH directive before drop-ins: %s", prefix)
		}
	}
	if err := root.WriteFile(conf, stock, 0644); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"etc/ssh/sshd_config.d/00-admin.conf", "etc/machine-id", "etc/hostname", "etc/ssh/ssh_host_ed25519_key", "home/tester", "etc/fstab.awaken-original", "root/.ssh"} {
		if err := root.WriteFile(name, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if fresh(root, s, "ext4") == nil {
			t.Errorf("accepted %s", name)
		}
		if err := root.Remove(name); err != nil {
			t.Fatal(err)
		}
	}
	if err := root.WriteFile("etc/fstab", []byte(" UUID=old / ext4 defaults 0 0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if fresh(root, s, "ext4") == nil {
		t.Fatal("active fstab")
	}
}

func TestFreshSystemd(t *testing.T) {
	d := t.TempDir()
	for _, name := range []string{"usr/lib/systemd/systemd", "usr/bin/systemctl", "usr/bin/useradd", "etc/gentoo-release", "etc/fstab", "etc/passwd", "etc/ssh/sshd_config.d/.keep", "etc/systemd/network/.keep"} {
		put(t, d+"/"+name, "")
	}
	for _, unit := range []string{"sshd", "systemd-networkd", "systemd-resolved"} {
		put(t, d+"/usr/lib/systemd/system/"+unit+".service", "")
	}
	put(t, d+"/etc/ssh/sshd_config", "Include /etc/ssh/sshd_config.d/*.conf\n")
	r, err := os.OpenRoot(d)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	for name, target := range map[string]string{"sbin": "usr/bin", "usr/sbin": "bin", "usr/bin/init": "../lib/systemd/systemd"} {
		if err := r.Symlink(target, name); err != nil {
			t.Fatal(err)
		}
	}
	s := Settings{Init: "systemd", Network: "dhcp", KeyFile: "key", User: "alex"}
	if err := fresh(r, s, "xfs"); err != nil {
		t.Fatal(err)
	}
	wrong := s
	wrong.Init = "openrc"
	if fresh(r, wrong, "xfs") == nil {
		t.Fatal("accepted wrong init")
	}
	for _, path := range []string{"etc/systemd/network/00-wired.network", "etc/resolv.conf", "etc/machine-id", "etc/systemd/system-preset/00-awaken.preset"} {
		put(t, d+"/"+path, "existing")
		if fresh(r, s, "xfs") == nil {
			t.Fatal("would overwrite", path)
		}
		if err := r.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.Remove("usr/lib/systemd/system/systemd-networkd.service"); err != nil {
		t.Fatal(err)
	}
	if fresh(r, s, "xfs") == nil {
		t.Fatal("missing networkd")
	}
	s.Network, s.KeyFile, s.Console = "offline", "", true
	if err := fresh(r, s, "xfs"); err != nil {
		t.Fatal(err)
	}
}
