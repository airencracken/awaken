// SPDX-License-Identifier: GPL-3.0-only
package stage

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/airencracken/awaken/internal/plan"
	"github.com/airencracken/gentooling/storage"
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

func deviceIdentity(dev, kind string) (string, error) {
	p, err := storage.ProbeDevice(dev, nil)
	if err != nil {
		return "", fmt.Errorf("inspect %s: %w", dev, err)
	}
	return p.Identity(kind)
}

func mountedDevice(m plan.Mount, lookup func(string) (string, error)) (string, error) {
	actual, err := lookup(m.Source)
	if err != nil {
		return "", fmt.Errorf("cannot identify the mounted device %q: %w", m.Source, err)
	}
	// Btrfs assigns a synthetic device number to its mounted subvolume.
	if m.Filesystem != "btrfs" && actual != m.Device {
		return "", errors.New("mount source changed. Recheck the device")
	}
	return actual, nil
}

func verifyRoot(m plan.Mount, b manifest) error {
	if m.Root != "/"+b.Subvol {
		return fmt.Errorf("mounted filesystem root %q differs from selected subvolume %q", m.Root, b.Subvol)
	}
	actual, err := mountedDevice(m, blockID)
	if err != nil {
		return err
	}
	if b.LV != "" && (!lvName.MatchString(b.LV) || !volumeMatches("/sys/dev/block", actual, b.LV, blockID)) {
		return errors.New("mounted root does not match the selected logical volume")
	}
	if id, ok := strings.CutPrefix(b.Device, "UUID="); ok && uuid.MatchString(id) {
		stack, err := traceRoot("/sys/dev/block", actual, b.LV != "", b.Encrypted)
		if err != nil {
			return err
		}
		return verifyIdentities(stack, m.Filesystem, id, b, deviceIdentity)
	}
	if !devicePath.MatchString(b.Device) || b.Initramfs != "maize" {
		return errors.New("invalid root device in bundle")
	}
	want, err := blockID(b.Device)
	if err != nil {
		return fmt.Errorf("cannot resolve staged root device: %w", err)
	}
	return verifyLayers("/sys/dev/block", actual, want, b)
}

func verifyIdentities(stack RootStack, fs, id string, b manifest, read func(string, string) (string, error)) error {
	if !b.Encrypted || b.Initramfs != "maize" {
		got, err := read(stack.Root, fs)
		if err != nil {
			return err
		}
		if !strings.EqualFold(got, id) {
			return errors.New("filesystem UUID does not match the mounted root")
		}
	}
	want := stack.Root
	if b.Encrypted {
		want = stack.Backing
		expected := b.LUKSUUID
		if b.Initramfs == "maize" {
			expected = id
		}
		got, err := read(want, "crypto_LUKS")
		if err != nil {
			return err
		}
		if !uuid.MatchString(expected) || !strings.EqualFold(got, expected) {
			return errors.New("LUKS header differs from the selected UUID")
		}
	}
	return checkLayers(stack, want, b)
}

func volumeMatches(sys, actual, lv string, lookup func(string) (string, error)) bool {
	id, err := lookup("/dev/" + lv)
	if err == nil {
		return id == actual
	}
	if !os.IsNotExist(err) {
		return false
	}
	// devtmpfs exposes dm-N even when no userspace VG/LV links exist.
	name, err := os.ReadFile(filepath.Join(sys, actual, "dm/name"))
	return err == nil && strings.TrimSpace(string(name)) == strings.ReplaceAll(strings.ReplaceAll(lv, "-", "--"), "/", "-")
}

// Verify the single-device layout the selected image can activate. Finding a
// partition somewhere under the mount does not establish the unlock sequence.
func verifyLayers(sys, actual, want string, b manifest) error {
	stack, err := traceRoot(sys, actual, b.LV != "", b.Encrypted)
	if err != nil {
		return err
	}
	return checkLayers(stack, want, b)
}

func checkLayers(stack RootStack, want string, b manifest) error {
	actual := stack.Root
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
	// An unprivileged preview may leave UUID placeholders. A conflicting
	// header or an I/O error must stop the guide even if the mount exists.
	id, err := deviceIdentity(s.Root, m.Filesystem)
	if errors.Is(err, os.ErrPermission) {
		return s, nil
	}
	if err != nil {
		return RootStack{}, fmt.Errorf("identify the root filesystem: %w", err)
	}
	s.FilesystemUUID = id
	return s, nil
}

func inspectRoot(sys string, m plan.Mount, c plan.Choices, lookup func(string) (string, error)) (RootStack, error) {
	actual, err := mountedDevice(m, lookup)
	if err != nil {
		return RootStack{}, err
	}
	s, err := traceRoot(sys, actual, c.HasLVM(), c.Encrypted())
	if err != nil {
		return RootStack{}, err
	}
	if c.Encrypted() && (!s.luks2 || s.LUKSUUID == "") {
		return RootStack{}, errors.New("expected an open LUKS2 container with a readable UUID")
	}
	if lv := c.Volume(); lv != "" {
		if !volumeMatches(sys, actual, lv, lookup) {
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
		kind, header := storage.ParseMapping(id)
		s.luks2 = kind == "luks2"
		if !s.luks2 && kind != "luks1" {
			return s, errors.New("expected an open LUKS mapping directly above the selected device. Check the encryption and LVM choices")
		}
		s.LUKSUUID = header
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
