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
	stack, err := traceRoot(sys, actual, b.LV != "", b.Encrypted)
	if err != nil {
		return err
	}
	if b.Encrypted {
		expected := b.LUKSUUID
		if b.Initramfs == "maize" {
			if value, ok := strings.CutPrefix(b.Device, "UUID="); ok {
				expected = value
			}
		}
		if expected != "" && !strings.EqualFold(expected, stack.LUKSUUID) {
			return errors.New("active LUKS mapping differs from the selected LUKS UUID")
		}
	}
	// External images specify the inner filesystem UUID unless a separate
	// LUKS UUID was supplied. Maize always identifies the outer device.
	if b.Initramfs != "maize" && !b.Encrypted {
		if actual != want {
			return errors.New("filesystem UUID does not match the mounted root")
		}
	} else if stack.Backing != want {
		return errors.New("bundle device does not match the mounted root stack. Verify the filesystem, LUKS and volume choices")
	}
	return nil
}

// RootStack identifies the layers actually mounted on the live system.
// major:minor values are transient and never stored in a machine profile.
type RootStack struct {
	Root           string `json:"root_device"`
	Backing        string `json:"backing_device"`
	LUKSUUID       string `json:"luks_uuid,omitempty"`
	FilesystemUUID string `json:"filesystem_uuid,omitempty"`
	luks2          bool
}

func InspectRoot(m plan.Mount, c plan.Choices) (RootStack, error) {
	s, err := inspectRoot("/sys/dev/block", m, c, blockID)
	if err != nil {
		return RootStack{}, err
	}
	if ids, err := deviceUUIDs(); err == nil && uuid.MatchString(ids[s.Root]) {
		s.FilesystemUUID = ids[s.Root]
	}
	return s, nil
}

func inspectRoot(sys string, m plan.Mount, c plan.Choices, lookup func(string) (string, error)) (RootStack, error) {
	actual, err := lookup(m.Source)
	if err != nil {
		return RootStack{}, fmt.Errorf("cannot identify the mounted root device: %w", err)
	}
	// Btrfs assigns a synthetic device number to its mounted subvolume.
	if m.Filesystem != "btrfs" && actual != m.Device {
		return RootStack{}, errors.New("mount source changed. Recheck the root device")
	}
	s, err := traceRoot(sys, actual, c.HasLVM(), c.Encrypted())
	if err != nil {
		return RootStack{}, err
	}
	if c.Encrypted() && (!s.luks2 || s.LUKSUUID == "") {
		return RootStack{}, errors.New("expected an open LUKS2 container with a readable UUID")
	}
	if lv := c.Volume(); lv != "" {
		id, err := lookup("/dev/" + lv)
		if err != nil || id != actual {
			return RootStack{}, fmt.Errorf("mount /dev/%s as the root or correct the planned VG/LV", lv)
		}
	}
	return s, nil
}

func traceRoot(sys, actual string, lv, encrypted bool) (RootStack, error) {
	s := RootStack{Root: actual, Backing: actual}
	if lv {
		id, err := mappingID(sys, actual)
		if err != nil {
			return s, err
		}
		if !strings.HasPrefix(id, "LVM-") {
			return s, errors.New("expected the root filesystem on an active LVM logical volume")
		}
		s.Backing, err = singleBacking(sys, actual)
		if err != nil {
			return s, err
		}
	}
	if encrypted {
		id, err := mappingID(sys, s.Backing)
		if err != nil {
			return s, err
		}
		header, ok := strings.CutPrefix(id, "CRYPT-LUKS2-")
		s.luks2 = ok
		if !ok {
			header, ok = strings.CutPrefix(id, "CRYPT-LUKS1-")
		}
		if !ok {
			return s, errors.New("expected an open LUKS mapping directly above the selected device. Check the encryption and LVM choices")
		}
		if h, _, ok := strings.Cut(header, "-"); ok && len(h) == 32 {
			value := h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
			if uuid.MatchString(value) {
				s.LUKSUUID = strings.ToLower(value)
			}
		}
		s.Backing, err = singleBacking(sys, s.Backing)
		if err != nil {
			return s, err
		}
	}
	// A mapped endpoint would require an additional activation step.
	id, err := mappingID(sys, s.Backing)
	if err != nil {
		return s, err
	}
	if strings.HasPrefix(id, "CRYPT-") || strings.HasPrefix(id, "LVM-") {
		return s, errors.New("another LUKS or LVM layer is present. Check the selected root stack")
	}
	return s, nil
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
