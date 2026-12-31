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
	return verifyLayers("/sys/dev/block", actual, want, b)
}

// Verify the single-device layout the selected image can activate. Finding a
// partition somewhere under the mount does not establish the unlock sequence.
func verifyLayers(sys, actual, want string, b manifest) error {
	current := actual
	if b.LV != "" {
		id, err := mappingID(sys, current)
		if err != nil {
			return err
		}
		if !strings.HasPrefix(id, "LVM-") {
			return errors.New("expected the root filesystem on an active LVM logical volume")
		}
		current, err = singleBacking(sys, current)
		if err != nil {
			return err
		}
	}
	if b.Encrypted {
		id, err := mappingID(sys, current)
		if err != nil {
			return err
		}
		header, ok := strings.CutPrefix(id, "CRYPT-LUKS2-")
		if !ok {
			header, ok = strings.CutPrefix(id, "CRYPT-LUKS1-")
		}
		if !ok {
			return errors.New("expected an open LUKS mapping directly above the selected device. Check the encryption and LVM choices")
		}
		expected := b.LUKSUUID
		if b.Initramfs == "maize" {
			if value, ok := strings.CutPrefix(b.Device, "UUID="); ok {
				expected = value
			}
		}
		if expected != "" && !strings.HasPrefix(strings.ToLower(header), strings.ToLower(strings.ReplaceAll(expected, "-", ""))+"-") {
			return errors.New("active LUKS mapping differs from the selected LUKS UUID")
		}
		current, err = singleBacking(sys, current)
		if err != nil {
			return err
		}
	}
	// External images specify the inner filesystem UUID unless a separate
	// LUKS UUID was supplied. Maize always identifies the outer device.
	if b.Initramfs != "maize" && !b.Encrypted {
		if actual != want {
			return errors.New("filesystem UUID does not match the mounted root")
		}
	} else if current != want {
		return errors.New("bundle device does not match the mounted root stack. Verify the filesystem, LUKS and volume choices")
	}
	// A mapped endpoint would require an additional activation step.
	id, err := mappingID(sys, current)
	if err != nil {
		return err
	}
	if strings.HasPrefix(id, "CRYPT-") || strings.HasPrefix(id, "LVM-") {
		return errors.New("another LUKS or LVM layer is present. Check the selected root stack")
	}
	return nil
}

func mappingID(sys, device string) (string, error) {
	data, err := os.ReadFile(filepath.Join(sys, device, "dm/uuid"))
	if os.IsNotExist(err) {
		if _, statErr := os.Stat(filepath.Join(sys, device)); statErr != nil {
			return "", statErr
		}
		return "", nil
	}
	return strings.TrimSpace(string(data)), err
}

func singleBacking(sys, device string) (string, error) {
	dir := filepath.Join(sys, device, "slaves")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	if len(entries) != 1 {
		return "", fmt.Errorf("expected one backing device beneath %s, found %d. Check for a multi-device or incomplete mapping", device, len(entries))
	}
	data, err := os.ReadFile(filepath.Join(dir, entries[0].Name(), "dev"))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(data)), nil
}
