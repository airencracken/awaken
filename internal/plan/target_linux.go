// SPDX-License-Identifier: GPL-3.0-only
// Package plan collects read-only evidence for a proposed Gentoo installation.
package plan

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

type Mount struct {
	Source     string `json:"source,omitempty"`
	Path       string `json:"path"`
	ID         int    `json:"mount_id"`
	Device     string `json:"major_minor"`
	Filesystem string `json:"filesystem"`
	Root       string `json:"filesystem_root"`
	ReadOnly   bool   `json:"read_only"`
}

type Target struct {
	Path      string  `json:"path"`
	Mount     *Mount  `json:"mount,omitempty"`
	Nested    []Mount `json:"nested"`
	Occupied  bool    `json:"occupied"`
	Available uint64  `json:"available_bytes"`
}

func inspectTarget(name string) (Target, error) {
	t := Target{Nested: []Mount{}}
	if !filepath.IsAbs(name) || !utf8.ValidString(name) || strings.Contains("/"+name+"/", "/../") {
		return t, errors.New("choose an absolute target path without .. components")
	}
	t.Path = filepath.Clean(name)
	resolved, err := filepath.EvalSymlinks(t.Path)
	if err != nil {
		return t, err
	}
	if resolved != t.Path {
		return t, fmt.Errorf("target crosses a symlink. Review the actual path %q", resolved)
	}
	dir, err := os.OpenFile(t.Path, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return t, err
	}
	defer dir.Close()
	st, err := dir.Stat()
	if err != nil {
		return t, err
	}
	live, err := os.Stat("/")
	if err != nil {
		return t, err
	}
	if os.SameFile(st, live) {
		return t, errors.New("refusing the running root or a bind mount of it")
	}
	names, err := dir.Readdirnames(1)
	if err != nil && err != io.EOF {
		return t, err
	}
	t.Occupied = len(names) > 0
	fd := int(dir.Fd())
	var stat syscall.Statfs_t
	if err := syscall.Fstatfs(fd, &stat); err != nil {
		return t, err
	}
	t.Available = stat.Bavail * uint64(stat.Bsize)
	fdinfo, err := os.ReadFile(fmt.Sprintf("/proc/self/fdinfo/%d", fd))
	if err != nil {
		return t, err
	}
	var id int
	for _, line := range strings.Split(string(fdinfo), "\n") {
		if n, ok := strings.CutPrefix(line, "mnt_id:"); ok {
			id, err = strconv.Atoi(strings.TrimSpace(n))
			if err != nil {
				return t, err
			}
		}
	}
	if id <= 0 {
		return t, errors.New("kernel did not report the destination mount ID")
	}
	f, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return t, err
	}
	defer f.Close()
	if err = t.mounts(f, id); err != nil {
		return t, err
	}
	now, err := os.Stat(t.Path)
	if err != nil || !os.SameFile(st, now) {
		return t, errors.New("target changed while reading it. Check mounts and try again")
	}
	return t, nil
}

// RunningRoot identifies the visible root for first-boot verification.
// Installation targets still pass through inspectTarget's live-root refusal.
func RunningRoot() (Mount, error) {
	var st unix.Statx_t
	if err := unix.Statx(unix.AT_FDCWD, "/", 0, unix.STATX_MNT_ID, &st); err != nil {
		return Mount{}, err
	}
	f, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return Mount{}, err
	}
	defer f.Close()
	t := Target{Path: "/"}
	if err = t.mounts(f, int(st.Mnt_id)); err != nil {
		return Mount{}, err
	}
	if t.Mount == nil {
		return Mount{}, errors.New("missing running root mount")
	}
	return *t.Mount, nil
}

var unescape = strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, "\\")

func (t *Target) mounts(r io.Reader, id int) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		left, right, ok := strings.Cut(sc.Text(), " - ")
		fields, fs := strings.Fields(left), strings.Fields(right)
		if !ok || len(fields) < 6 || len(fs) < 3 {
			return errors.New("incomplete kernel mount table")
		}
		path := unescape.Replace(fields[4])
		if path != t.Path && !strings.HasPrefix(path, t.Path+"/") {
			continue
		}
		n, err := strconv.Atoi(fields[0])
		if err != nil || n <= 0 {
			return errors.New("invalid kernel mount ID")
		}
		ro := func(s string) bool { return strings.Contains(","+s+",", ",ro,") }
		m := Mount{Source: unescape.Replace(fs[1]), Path: path, ID: n, Device: fields[2], Root: unescape.Replace(fields[3]), Filesystem: fs[0], ReadOnly: ro(fields[5]) || ro(fs[2])}
		if path != t.Path {
			t.Nested = append(t.Nested, m)
			continue
		}
		if t.Mount != nil || n != id {
			return errors.New("stacked or changed target mounts. Check which filesystem is visible")
		}
		t.Mount = &m
	}
	return sc.Err()
}

// BootMounts requires the distinct filesystems in the first-boot plan. Match
// mount IDs again on the open directories before writing through them.
func BootMounts(name string) ([]Mount, error) {
	t, err := inspectTarget(name)
	if err != nil {
		return nil, err
	}
	if t.Mount == nil {
		return nil, errors.New("mount the target root before installing")
	}
	mounts := append([]Mount{*t.Mount}, t.Nested...)
	used := map[string]bool{}
	for _, p := range []string{"/", "/boot", "/boot/efi"} {
		var st syscall.Stat_t
		if err := syscall.Stat(p, &st); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, err
		}
		used[fmt.Sprintf("%d:%d", unix.Major(st.Dev), unix.Minor(st.Dev))] = true
	}
	return bootMounts(t.Path, mounts, used)
}

func bootMounts(base string, mounts []Mount, used map[string]bool) ([]Mount, error) {
	var result []Mount
	for i, name := range []string{base, filepath.Join(base, "boot"), filepath.Join(base, "boot/efi")} {
		var hit *Mount
		for j, m := range mounts {
			if m.Path != name {
				continue
			}
			if hit != nil {
				return nil, fmt.Errorf("stacked mounts at %q", name)
			}
			hit = &mounts[j]
		}
		if hit == nil || hit.ReadOnly || used[hit.Device] {
			return nil, fmt.Errorf("need a distinct writable mount at %q, separate from the running system", name)
		}
		if i == 0 && hit.Root != "/" && hit.Filesystem != "btrfs" {
			return nil, errors.New("refusing a target rooted in a filesystem subdirectory")
		}
		if i == 1 && hit.Filesystem != "ext4" || i == 2 && hit.Filesystem != "vfat" || i > 0 && hit.Root != "/" {
			return nil, fmt.Errorf("expected separate ext4 /boot and FAT EFI volumes, check %q", name)
		}
		used[hit.Device] = true
		result = append(result, *hit)
	}
	return result, nil
}

// CheckInstallMounts keeps account and configuration writes off unrelated
// filesystems, including bind mounts over /etc or /home.
func CheckInstallMounts(base string, reviewed []Mount) error {
	t, err := inspectTarget(base)
	if err != nil {
		return err
	}
	return checkInstallMounts(t, reviewed)
}

func checkInstallMounts(t Target, reviewed []Mount) error {
	if len(reviewed) != 3 || t.Mount == nil || *t.Mount != reviewed[0] {
		return errors.New("root mount changed since review")
	}
	seen := map[int]bool{}
	for _, m := range t.Nested {
		if m == reviewed[1] || m == reviewed[2] {
			seen[m.ID] = true
			continue
		}
		// A chroot may already have the live environment's virtual filesystems.
		rel := strings.TrimPrefix(m.Path, t.Path+"/")
		top, _, _ := strings.Cut(rel, "/")
		if top != "dev" && top != "proc" && top != "sys" && top != "run" {
			return fmt.Errorf("unexpected mount at %q. Unmount it before configuring the new system", m.Path)
		}
	}
	if len(seen) != 2 {
		return errors.New("boot mounts changed since review")
	}
	return nil
}
