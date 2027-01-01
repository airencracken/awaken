// SPDX-License-Identifier: GPL-3.0-only
package stage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"reflect"
	"regexp"
	"strings"
	"syscall"

	"github.com/airencracken/awaken/internal/plan"
	"golang.org/x/sys/unix"
)

type Settings struct {
	Init      string `json:"init,omitempty"`
	Hostname  string `json:"hostname"`
	User      string `json:"user"`
	Network   string `json:"network"`
	Console   bool   `json:"console_passwords"`
	AllowRoot bool   `json:"allow_root_key"`
	NoCloud   bool   `json:"nocloud,omitempty"`
	GrowRoot  bool   `json:"grow_root,omitempty"`
	KeyFile   string `json:"-"`
}

type Guided struct {
	Schema string `json:"schema"`
	Settings
	KeyID   string       `json:"ssh_fingerprint,omitempty"`
	Fstab   string       `json:"fstab"`
	Boot    Installation `json:"boot"`
	Applied bool         `json:"applied"`
}

func validateHostname(host string) error {
	if !regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`).MatchString(host) || host == "localhost" {
		return errors.New("choose a lowercase hostname of up to 63 characters")
	}
	return nil
}

func (s Settings) validate() error {
	if s.Init != "" && s.Init != "openrc" && s.Init != "systemd" {
		return errors.New("choose openrc or systemd for --init")
	}
	if s.Init == "systemd" && s.NoCloud {
		return errors.New("the NoCloud service currently requires OpenRC")
	}
	if err := validateHostname(s.Hostname); err != nil {
		return err
	}
	if !regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,30}$`).MatchString(s.User) || s.User == "root" {
		return errors.New("choose a new non-root login name")
	}
	if s.Network != "offline" && s.Network != "dhcp" {
		return errors.New("choose --network offline or dhcp")
	}
	if s.NoCloud {
		if s.Console || s.KeyFile != "" || s.Network != "dhcp" {
			return errors.New("NoCloud requires DHCP and only accepts keys from the seed disk")
		}
		return nil
	}
	if s.GrowRoot {
		return errors.New("--grow-root requires --nocloud")
	}
	if s.KeyFile != "" && s.Network != "dhcp" || s.KeyFile == "" && s.AllowRoot {
		return errors.New("SSH access needs --network dhcp and --authorized-key")
	}
	if !s.Console && s.KeyFile == "" {
		return errors.New("choose --console-passwords or supply --authorized-key for SSH login")
	}
	return nil
}

// Accept one plain OpenSSH Ed25519 public key. Discard comments and never
// pass key options, private material or arbitrary text to the target.
func publicKey(b []byte) (string, string, error) {
	line := strings.TrimSuffix(strings.TrimSuffix(string(b), "\n"), "\r")
	fields := strings.Fields(line)
	if len(fields) >= 2 && fields[0] == "ssh-ed25519" && !strings.ContainsAny(line, "\n\r\x00") {
		raw, err := base64.StdEncoding.Strict().DecodeString(fields[1])
		if err == nil && len(raw) == 51 && bytes.HasPrefix(raw, []byte("\x00\x00\x00\x0bssh-ed25519\x00\x00\x00\x20")) {
			hash := sha256.Sum256(raw)
			return "ssh-ed25519 " + fields[1], "SHA256:" + base64.RawStdEncoding.EncodeToString(hash[:]), nil
		}
	}
	return "", "", errors.New("supply one plain ssh-ed25519 public key")
}

var fatID = regexp.MustCompile(`^[a-fA-F0-9]{4}-[a-fA-F0-9]{4}$`)

func mountedFstab(mounts []plan.Mount, subvol string) (string, error) {
	return fstab(mounts, subvol, deviceIdentity, blockID)
}

func fstab(mounts []plan.Mount, subvol string, read func(string, string) (string, error), lookup func(string) (string, error)) (string, error) {
	if len(mounts) != 3 || subvol != "" && !subvolume.MatchString(subvol) {
		return "", errors.New("invalid mount layout")
	}
	var b strings.Builder
	used := map[string]bool{}
	for i, m := range mounts {
		dev, err := mountedDevice(m, lookup)
		if err != nil {
			return "", err
		}
		id, err := read(dev, m.Filesystem)
		if err != nil {
			return "", fmt.Errorf("identify %q: %w", m.Path, err)
		}
		key := strings.ToLower(id)
		if used[dev] || used[key] || (i < 2 && !uuid.MatchString(id)) || (i == 2 && !fatID.MatchString(id)) {
			return "", fmt.Errorf("need a unique filesystem UUID for %q", m.Path)
		}
		used[dev], used[key] = true, true
		opts := "defaults"
		if i == 0 && subvol != "" {
			opts += ",subvol=" + subvol
		}
		if i == 2 {
			opts = "umask=0077"
		}
		fmt.Fprintf(&b, "UUID=%s %s %s %s 0 0\n", id, []string{"/", "/boot", "/boot/efi"}[i], m.Filesystem, opts)
	}
	return b.String(), nil
}

func fresh(root *os.Root, s Settings, fs string) error {
	absent := []string{
		"etc/hostname", "etc/fstab.awaken-new", "etc/fstab.awaken-original", "home/" + s.User, "etc/machine-id", "root/.ssh",
		"etc/runlevels/default/sshd", "etc/runlevels/default/dhcpcd", "etc/ssh/sshd_config.d/00-awaken.conf",
	}
	if s.NoCloud {
		absent = append(absent, "etc/awaken-cloud.json", "var/lib/awaken-cloud", "usr/local/libexec/awaken", "etc/init.d/awaken-cloud", "etc/runlevels/default/awaken-cloud")
	}
	for _, name := range absent {
		if _, err := root.Lstat(name); !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("expected a fresh stage3, inspect %q before continuing", name)
		}
	}
	files := []string{"etc/gentoo-release", "etc/passwd", "etc/fstab", "usr/sbin/useradd"}
	if s.Init == "systemd" {
		init, err := root.Stat("sbin/init")
		manager, e := root.Stat("usr/lib/systemd/systemd")
		if err != nil || e != nil || !os.SameFile(init, manager) {
			return errors.New("expected a systemd stage3 with /sbin/init pointing to systemd")
		}
		files = append(files, "usr/bin/systemctl", "usr/lib/systemd/systemd")
		if s.KeyFile != "" {
			files = append(files, "usr/lib/systemd/system/sshd.service")
		}
		if s.Network == "dhcp" {
			files = append(files, "usr/lib/systemd/system/systemd-networkd.service", "usr/lib/systemd/system/systemd-resolved.service")
			if _, err := root.Lstat("etc/resolv.conf"); !errors.Is(err, os.ErrNotExist) {
				return errors.New("refusing to replace existing /etc/resolv.conf")
			}
			net, err := root.Open("etc/systemd/network")
			if err != nil {
				return err
			}
			names, err := net.Readdirnames(-1)
			net.Close()
			if err != nil {
				return err
			}
			for _, n := range names {
				if strings.HasSuffix(n, ".network") {
					return fmt.Errorf("review existing network configuration %q", n)
				}
			}
		}
		if _, err := root.Lstat("etc/systemd/system-preset/00-awaken.preset"); !errors.Is(err, os.ErrNotExist) {
			return errors.New("expected a fresh systemd preset directory")
		}
	} else {
		if _, err := root.Lstat("usr/lib/systemd/systemd"); !errors.Is(err, os.ErrNotExist) {
			return errors.New("found systemd, check the stage3 and select --init systemd")
		}
		files = append(files, "etc/init.d/hostname")
		if s.Network == "dhcp" {
			files = append(files, "etc/init.d/dhcpcd")
		}
		if s.KeyFile != "" || s.NoCloud {
			files = append(files, "etc/init.d/sshd")
		}
	}
	if s.NoCloud {
		files = append(files, "etc/conf.d/sshd")
		if s.GrowRoot {
			files = append(files, "usr/bin/sfdisk", "usr/bin/partx", "usr/bin/blkid")
			if _, _, err := resizeCommand(root, fs); err != nil {
				return err
			}
		}
	}
	if s.KeyFile != "" || s.NoCloud {
		files = append(files, "etc/ssh/sshd_config")
	}
	for _, name := range files {
		fi, err := root.Lstat(name)
		if err != nil || !fi.Mode().IsRegular() || fi.Size() > 4<<20 {
			return fmt.Errorf("expected a regular stage3 file at %q", name)
		}
	}
	tab, err := root.ReadFile("etc/fstab")
	if err != nil {
		return err
	}
	for line := range strings.SplitSeq(string(tab), "\n") {
		if v := strings.TrimSpace(line); v != "" && !strings.HasPrefix(v, "#") {
			return errors.New("refusing to replace active fstab entries")
		}
	}
	passwd, err := root.ReadFile("etc/passwd")
	if err != nil {
		return err
	}
	for line := range strings.SplitSeq(string(passwd), "\n") {
		if strings.HasPrefix(line, s.User+":") || strings.Contains(line, ":/home/") {
			return errors.New("existing login found, use a fresh stage3")
		}
	}
	if s.KeyFile != "" || s.NoCloud {
		config, err := root.ReadFile("etc/ssh/sshd_config")
		// OpenSSH uses the first value of many options. An earlier directive
		// or Match block could silently override the reviewed login policy.
		if err != nil {
			return err
		}
		first := ""
		for line := range strings.SplitSeq(string(config), "\n") {
			if v := strings.TrimSpace(line); v != "" && !strings.HasPrefix(v, "#") {
				first = v
				break
			}
		}
		if !regexp.MustCompile(`^Include[ \t]+("/etc/ssh/sshd_config\.d/\*\.conf"|/etc/ssh/sshd_config\.d/\*\.conf)$`).MatchString(first) {
			return errors.New("expected the Gentoo sshd_config.d include before any SSH settings")
		}
		dropins, err := root.Open("etc/ssh/sshd_config.d")
		if err != nil {
			return err
		}
		names, err := dropins.Readdirnames(-1)
		dropins.Close()
		if err != nil {
			return err
		}
		for _, file := range names {
			if strings.HasSuffix(file, ".conf") && file < "00-awaken.conf" {
				return fmt.Errorf("SSH settings in %q would precede the new login policy", file)
			}
		}
		ssh, err := root.Open("etc/ssh")
		if err != nil {
			return err
		}
		defer ssh.Close()
		files, err := ssh.Readdirnames(-1)
		if err != nil {
			return err
		}
		for _, file := range files {
			if strings.HasPrefix(file, "ssh_host_") {
				return errors.New("refusing to reuse SSH host keys")
			}
		}
	}
	return nil
}

// Run the trusted stage's own account tools. All operator values are positional
// arguments. passwd reads directly from the terminal, outside the report.
const configure = `
umask 077
set -C
name=$1
host=$2
net=$3
key=$4
access=$5
console=$6
fstab=$7
policy=$8
service=$9
manager=${10}
test -x /sbin/init && test -x /bin/bash && test -x /usr/sbin/useradd || exit 1
if [[ $manager != systemd && $net == dhcp ]]; then test -x /etc/init.d/dhcpcd || exit 1; fi
if [[ -n $key || -n $policy ]]; then
	[[ $manager == systemd || -x /etc/init.d/sshd ]] && test -d /etc/ssh/sshd_config.d || exit 1
fi
useradd -m -U -s /bin/bash -G wheel "$name" || exit 1
if [[ $console == true ]]; then
	echo "Set the local password for $name" >&2
	passwd "$name" || exit 1
	echo "Set the local root password" >&2
	passwd root || exit 1
fi
if [[ -n $key ]]; then
	install -d -m 0700 -o "$name" -g "$name" "/home/$name/.ssh" &&
	printf '%s\n' "$key" > "/home/$name/.ssh/authorized_keys" &&
	chown "$name:$name" "/home/$name/.ssh/authorized_keys" || exit 1
	if [[ $access == prohibit-password ]]; then
		install -d -m 0700 /root/.ssh && printf '%s\n' "$key" > /root/.ssh/authorized_keys || exit 1
	fi
fi
if [[ -n $policy ]]; then
	install -d -m 0755 /usr/local/libexec /var/lib/awaken-cloud /var/lib/awaken-cloud/keys &&
	cat <&3 > /usr/local/libexec/awaken &&
	printf '%s\n' "$policy" > /etc/awaken-cloud.json &&
	printf '%s' "$service" > /etc/init.d/awaken-cloud &&
	chmod 0755 /usr/local/libexec/awaken /etc/init.d/awaken-cloud &&
	ln -s /etc/init.d/awaken-cloud /etc/runlevels/default/awaken-cloud &&
	printf '\nrc_need="${rc_need} awaken-cloud"\n' >> /etc/conf.d/sshd || exit 1
fi
if [[ -n $key || -n $policy ]]; then
	printf 'AuthenticationMethods publickey\nPasswordAuthentication no\nKbdInteractiveAuthentication no\nPermitRootLogin %s\n' "$access" > /etc/ssh/sshd_config.d/00-awaken.conf || exit 1
	if [[ $manager != systemd ]]; then ln -s /etc/init.d/sshd /etc/runlevels/default/sshd || exit 1; fi
	if [[ -n $policy ]]; then
		printf 'AuthorizedKeysFile .ssh/authorized_keys /var/lib/awaken-cloud/keys/%%u\n' >> /etc/ssh/sshd_config.d/00-awaken.conf || exit 1
	fi
fi
if [[ $manager == systemd ]]; then
	umask 022
	# The kernel mounts root read-only. Give PID 1 an empty bind-mount
	# target for its transient machine ID until root becomes writable.
	: > /etc/machine-id || exit 1
	units=()
	if [[ -n $key ]]; then units+=(sshd.service); fi
	if [[ $net == dhcp ]]; then
		printf '[Match]\nName=en* eth*\n\n[Network]\nDHCP=yes\n' > /etc/systemd/network/20-awaken.network &&
		ln -s /run/systemd/resolve/stub-resolv.conf /etc/resolv.conf || exit 1
		units+=(systemd-networkd.service systemd-resolved.service)
	fi
	if (( ${#units[@]} )); then
		# Keep the explicit selections across first-boot preset application.
		install -d -m 0755 /etc/systemd/system-preset &&
		printf 'enable %s\n' "${units[@]}" > /etc/systemd/system-preset/00-awaken.preset &&
		systemctl --root=/ --no-reload enable "${units[@]}" || exit 1
	fi
elif [[ $net == dhcp ]]; then
	ln -s /etc/init.d/dhcpcd /etc/runlevels/default/dhcpcd || exit 1
fi
umask 022
printf '%s\n' "$host" > /etc/hostname &&
printf '%s' "$fstab" > /etc/fstab.awaken-new &&
ln /etc/fstab /etc/fstab.awaken-original &&
mv -T /etc/fstab.awaken-new /etc/fstab
`

func ReadPublicKey(path string) (string, string, error) {
	file, err := os.OpenFile(path, os.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		return "", "", err
	}
	defer file.Close()
	if fi, e := file.Stat(); e != nil || !fi.Mode().IsRegular() {
		return "", "", errors.New("supply a regular public key file")
	}
	data, err := io.ReadAll(io.LimitReader(file, 4097))
	if err != nil || len(data) > 4096 {
		return "", "", errors.New("expected a small SSH public key file")
	}
	return publicKey(data)
}

func Guide(ctx context.Context, from, target string, s Settings, reviewed *Guided, diag io.Writer) (Guided, error) {
	if s.Init == "" {
		s.Init = "openrc"
	}
	r := Guided{Schema: "awaken.install/v1", Settings: s}
	if err := s.validate(); err != nil {
		return r, err
	}
	key := ""
	if s.KeyFile != "" {
		var err error
		key, r.KeyID, err = ReadPublicKey(s.KeyFile)
		if err != nil {
			return r, err
		}
	}
	var err error
	r.Boot, err = Install(ctx, from, target, nil)
	if err != nil {
		return r, err
	}
	if err = plan.CheckInstallMounts(target, r.Boot.Mounts); err != nil {
		return r, err
	}
	r.Fstab, err = mountedFstab(r.Boot.Mounts, r.Boot.Subvol)
	if err != nil {
		return r, err
	}
	if s.GrowRoot && (r.Boot.Encrypted || r.Boot.LV != "" || !strings.HasPrefix(r.Boot.Device, "UUID=") || !strings.HasPrefix(r.Fstab, r.Boot.Device+" / ")) {
		return r, errors.New("root expansion requires a plain image with matching UUID")
	}
	base, err := openParent(r.Boot.Mounts[0], "", false)
	if err != nil {
		return r, err
	}
	defer base.Close()
	if reviewed != nil {
		if err := unix.Flock(int(base.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
			return r, fmt.Errorf("cannot lock the installation root: %w", err)
		}
	}
	path := fmt.Sprintf("/proc/self/fd/%d", base.Fd())
	root, err := os.OpenRoot(path)
	if err != nil {
		return r, err
	}
	defer root.Close()
	if err = fresh(root, s, r.Boot.Mounts[0].Filesystem); err != nil {
		return r, err
	}
	if reviewed == nil {
		return r, nil
	}
	if !reflect.DeepEqual(*reviewed, r) {
		return r, errors.New("the reviewed installation changed, preview again")
	}
	access := "no"
	if s.AllowRoot {
		access = "prohibit-password"
	}
	var policy []byte
	var extra []*os.File
	if s.NoCloud {
		policy, err = json.Marshal(cloudPolicy{
			User: s.User, RootUUID: strings.TrimPrefix(r.Boot.Device, "UUID="),
			Filesystem: r.Boot.Mounts[0].Filesystem, Subvol: r.Boot.Subvol,
			Grow: s.GrowRoot, RootSSH: s.AllowRoot,
		})
		if err != nil {
			return r, err
		}
		binary, err := os.Open("/proc/self/exe")
		if err != nil {
			return r, err
		}
		defer binary.Close()
		extra = append(extra, binary)
	}
	cmd := exec.CommandContext(ctx, "/bin/bash", "--noprofile", "--norc", "-c", configure, "awaken", s.User, s.Hostname, s.Network, key, access, fmt.Sprint(s.Console), r.Fstab, string(policy), cloudService, s.Init)
	cmd.ExtraFiles = extra
	cmd.Dir = "/"
	cmd.SysProcAttr = &syscall.SysProcAttr{Chroot: path}
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "HOME=/root", "LANG=C"}
	cmd.Stdout, cmd.Stderr = diag, diag
	if s.Console {
		cmd.Stdin = os.Stdin
	}
	if err = cmd.Run(); err != nil {
		return r, fmt.Errorf("target setup failed and may be partial. Inspect accounts and fstab before retrying: %w", err)
	}
	r.Boot, err = Install(ctx, from, target, &reviewed.Boot)
	if err != nil {
		return r, fmt.Errorf("target configured but boot publication failed. Inspect with awaken kernel install before rebooting: %w", err)
	}
	r.Applied = true
	return r, nil
}
