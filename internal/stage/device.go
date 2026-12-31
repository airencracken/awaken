// SPDX-License-Identifier: GPL-3.0-only
package stage

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/airencracken/awaken/internal/plan"
	"golang.org/x/sys/unix"
)

func blockID(name string) (string, error) {
	var st unix.Stat_t
	if err := unix.Stat(name, &st); err != nil {
		return "", err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFBLK {
		return "", fmt.Errorf("expected a block device at %q", name)
	}
	return fmt.Sprintf("%d:%d", unix.Major(st.Rdev), unix.Minor(st.Rdev)), nil
}

func verifyRoot(m plan.Mount, b manifest) error {
	if m.Root != "/"+b.Subvol {
		return fmt.Errorf("mounted filesystem root %q differs from selected subvolume %q", m.Root, b.Subvol)
	}
	actual, err := blockID(m.Source)
	if err != nil {
		return err
	}
	device := b.Device
	if id, ok := strings.CutPrefix(device, "UUID="); ok && uuid.MatchString(id) {
		device = filepath.Join("/dev/disk/by-uuid", strings.ToLower(id))
	} else if !devicePath.MatchString(device) {
		return errors.New("invalid root device in bundle")
	}
	want, err := blockID(device)
	if err != nil {
		return fmt.Errorf("cannot resolve staged root device: %w", err)
	}
	if b.LV != "" {
		if !lvName.MatchString(b.LV) {
			return errors.New("invalid VG/LV")
		}
		lv, err := blockID(filepath.Join("/dev", b.LV))
		if err != nil || lv != actual {
			return errors.New("mounted root does not match the selected logical volume")
		}
	}
	if b.Initramfs != "maize" && b.Encrypted {
		if actual != want || !uuid.MatchString(b.LUKSUUID) {
			return errors.New("check the root and LUKS UUIDs")
		}
		want, err = blockID(filepath.Join("/dev/disk/by-uuid", strings.ToLower(b.LUKSUUID)))
		if err != nil {
			return err
		}
	}
	layered := b.Encrypted || b.Initramfs == "maize" && b.LV != ""
	if !layered && actual == want {
		return nil
	}
	if layered && actual != want {
		match, err := backedBy("/sys/dev/block", actual, want, map[string]bool{})
		if err != nil {
			return err
		}
		if match {
			return nil
		}
	}
	return errors.New("bundle device does not match the mounted root stack. Verify the filesystem, LUKS and volume choices")
}

func backedBy(sys, id, want string, seen map[string]bool) (bool, error) {
	if id == want {
		return true, nil
	}
	if seen[id] || len(seen) > 256 {
		return false, nil
	}
	seen[id] = true
	dir := filepath.Join(sys, id, "slaves")
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for _, d := range entries {
		data, err := os.ReadFile(filepath.Join(dir, d.Name(), "dev"))
		if err != nil {
			return false, err
		}
		ok, err := backedBy(sys, strings.TrimSpace(string(data)), want, seen)
		if err != nil || ok {
			return ok, err
		}
	}
	return false, nil
}
