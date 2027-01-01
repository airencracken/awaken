// SPDX-License-Identifier: GPL-3.0-only
package stage

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/airencracken/awaken/internal/plan"
	"golang.org/x/sys/unix"
)

// A profile describes intent. Device identities, credentials, privilege
// grants and authorization to write are always supplied separately.
const ProfileSchema = "awaken.machine/v1"

type Profile struct {
	Init      string `json:"init,omitempty"`
	Schema    string `json:"schema"`
	Hostname  string `json:"hostname"`
	User      string `json:"user"`
	Network   string `json:"network"`
	Login     string `json:"login"`
	Storage   string `json:"storage"`
	LV        string `json:"lv,omitempty"`
	FS        string `json:"filesystem"`
	Subvol    string `json:"subvolume,omitempty"`
	Table     string `json:"table,omitempty"`
	Loader    string `json:"loader"`
	Kernel    string `json:"kernel"`
	Initramfs string `json:"initramfs"`
	Session   string `json:"session"`
}

func (p Profile) Choices() plan.Choices {
	return plan.Choices{Init: p.Init, Storage: p.Storage, LV: p.LV, FS: p.FS, Loader: p.Loader, Table: p.Table, Kernel: p.Kernel, Initramfs: p.Initramfs, Session: p.Session}
}

func ValidateSubvolume(filesystem, name string) error {
	if name != "" && (len(name) > 4096 || filesystem != "btrfs" || !subvolume.MatchString(name) || filepath.Clean("/"+name) != "/"+name) {
		return errors.New("choose a relative Btrfs subvolume without . or .. components")
	}
	return nil
}

func (p Profile) NeedsKey() bool { return p.Login == "ssh" || p.Login == "console-ssh" }

func (p Profile) Validate() error {
	if p.Schema != ProfileSchema {
		return fmt.Errorf("expected profile schema %s", ProfileSchema)
	}
	if err := p.Choices().Validate(); err != nil {
		return err
	}
	if p.Initramfs == "" {
		return errors.New("specify an initramfs strategy")
	}
	if err := ValidateSubvolume(p.FS, p.Subvol); err != nil {
		return err
	}
	key := ""
	if p.NeedsKey() {
		key = "PUBLIC_KEY"
	}
	_, err := p.Settings(key, false, false)
	return err
}

func (p Profile) Settings(key string, allowRoot, grow bool) (Settings, error) {
	s := Settings{Init: p.Init, Hostname: p.Hostname, User: p.User, Network: p.Network,
		Console: p.Login == "console" || p.Login == "console-ssh",
		KeyFile: key, NoCloud: p.Login == "nocloud", AllowRoot: allowRoot, GrowRoot: grow}
	if !s.Console && !p.NeedsKey() && !s.NoCloud {
		return s, errors.New("choose console, ssh, console-ssh, or nocloud for login")
	}
	if p.NeedsKey() != (key != "") {
		return s, errors.New("supply --authorized-key FILE only for ssh or console-ssh profiles")
	}
	return s, s.validate()
}

func (p Profile) CheckBoot(b Installation) error {
	if p.Loader != "grub-efi" {
		return errors.New("automatic installation requires GRUB UEFI. Follow the selected loader's manual steps")
	}
	if len(b.Mounts) == 0 || b.Mounts[0].Filesystem != p.FS || b.Subvol != p.Subvol {
		return fmt.Errorf("the installed root must match profile filesystem %s and subvolume %q", p.FS, p.Subvol)
	}
	if (p.Storage == "luks" || p.Storage == "luks-lvm") != b.Encrypted ||
		(p.Storage == "lvm" || p.Storage == "luks-lvm") != (b.LV != "") {
		return fmt.Errorf("the boot bundle does not match profile storage %s", p.Storage)
	}
	if p.LV != "" && p.LV != b.LV {
		return fmt.Errorf("expected root on %s, bundle selects %s", p.LV, b.LV)
	}
	if p.Kernel != b.Mode || p.Initramfs != b.Initramfs {
		return fmt.Errorf("profile needs %s kernel with %s initramfs, bundle has %s with %s", p.Kernel, p.Initramfs, b.Mode, b.Initramfs)
	}
	return nil
}

func ReadProfile(path string) (Profile, error) {
	var p Profile
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		return p, err
	}
	defer f.Close()
	const limit = 16 << 10
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > limit {
		return p, errors.New("expected a regular machine profile of at most 16 KiB")
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(data) > limit || !json.Valid(data) {
		return p, errors.New("cannot read a single JSON machine profile")
	}
	// encoding/json normally accepts duplicate keys and ignores nulls.
	d := json.NewDecoder(bytes.NewReader(data))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return p, errors.New("expected a JSON object")
	}
	seen := map[string]bool{}
	for d.More() {
		t, err := d.Token()
		name, ok := t.(string)
		if err != nil || !ok || strings.IndexFunc(name, func(r rune) bool { return r < 'a' || r > 'z' }) >= 0 || seen[name] {
			return p, fmt.Errorf("invalid or repeated profile field %q", name)
		}
		seen[name] = true
		v, err := d.Token()
		if _, ok := v.(string); err != nil || !ok {
			return p, fmt.Errorf("expected a string for %q", name)
		}
	}
	d = json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&p); err != nil {
		return p, err
	}
	return p, p.Validate()
}

func (p Profile) Save(path string) error {
	if err := p.Validate(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".awaken-machine-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(append(data, '\n'))
	if err == nil {
		err = tmp.Sync()
	}
	if err = errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	// Publish the complete file without replacing a path created meanwhile.
	return unix.Renameat2(unix.AT_FDCWD, tmp.Name(), unix.AT_FDCWD, path, unix.RENAME_NOREPLACE)
}
