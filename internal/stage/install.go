// SPDX-License-Identifier: GPL-3.0-only
package stage

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/airencracken/awaken/internal/plan"
	"golang.org/x/sys/unix"
)

type Installation struct {
	Initramfs string       `json:"initramfs"`
	Manifest  string       `json:"manifest_sha256"`
	Mode      string       `json:"mode"`
	Subvol    string       `json:"subvolume,omitempty"`
	LV        string       `json:"logical_volume,omitempty"`
	Encrypted bool         `json:"encrypted"`
	LUKSUUID  string       `json:"luks_uuid,omitempty"`
	Schema    string       `json:"schema"`
	Source    string       `json:"source"`
	Target    string       `json:"target"`
	Mounts    []plan.Mount `json:"mounts"`
	Release   string       `json:"release"`
	Device    string       `json:"device"`
	Paths     []string     `json:"publish"`
	Reused    []string     `json:"reused,omitempty"`
	Applied   bool         `json:"applied"`
}

// Install previews with a nil review. To install, pass that same review back.
func Install(ctx context.Context, from, target string, reviewed *Installation) (Installation, error) {
	mounts, err := plan.BootMounts(target)
	if err != nil {
		return Installation{}, err
	}
	return install(ctx, from, mounts, reviewed, verifyRoot)
}

// Anchor each operation to an open mount. No path beneath a destination
// can traverse a symlink or cross into an unexpected nested mount.
func openParent(m plan.Mount, sub string, create bool) (*os.File, error) {
	fd, err := unix.Open(m.Path, unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_RDONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	var st unix.Statx_t
	if err = unix.Statx(fd, "", unix.AT_EMPTY_PATH, unix.STATX_MNT_ID, &st); err != nil || st.Mnt_id != uint64(m.ID) {
		unix.Close(fd)
		return nil, fmt.Errorf("cannot verify mount ID for %q", m.Path)
	}
	for _, part := range strings.Split(sub, "/") {
		if part == "" || part == "." {
			continue
		}
		if create {
			if err = unix.Mkdirat(fd, part, 0755); err != nil && !errors.Is(err, unix.EEXIST) {
				unix.Close(fd)
				return nil, err
			}
		}
		next, e := unix.Openat2(fd, part, &unix.OpenHow{Flags: unix.O_DIRECTORY | unix.O_RDONLY | unix.O_CLOEXEC, Resolve: unix.RESOLVE_NO_XDEV | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_BENEATH})
		unix.Close(fd)
		if e != nil {
			return nil, e
		}
		fd = next
	}
	return os.NewFile(uintptr(fd), m.Path), nil
}

type publication struct {
	path   string
	mount  plan.Mount
	sub    string
	parent *os.File
	temp   string
}

func (p *publication) base() string { return fmt.Sprintf("/proc/self/fd/%d", p.parent.Fd()) }

func install(ctx context.Context, from string, mounts []plan.Mount, reviewed *Installation, verify func(plan.Mount, manifest) error) (Installation, error) {
	r := Installation{Schema: "awaken.kernel-install/v1", Source: from, Target: mounts[0].Path, Mounts: mounts}
	src, err := os.OpenRoot(from)
	if err != nil {
		return r, err
	}
	defer src.Close()
	m, err := readManifest(src)
	if err != nil {
		return r, err
	}
	r.Initramfs = m.Initramfs
	r.Release, r.Device = m.Release, m.Device
	r.Manifest, r.Mode, r.Subvol, r.LV, r.Encrypted, r.LUKSUUID = m.digest, m.Mode, m.Subvol, m.LV, m.Encrypted, m.LUKSUUID
	if mounts[0].Filesystem != m.FS {
		return r, fmt.Errorf("expected %s for the root filesystem, got %s", m.FS, mounts[0].Filesystem)
	}
	if err = verify(mounts[0], m); err != nil {
		return r, err
	}
	var paths []publication
	mod := "lib/modules/" + m.Release
	if m.Files[mod+"/modules.dep"] != "" {
		lib := "lib"
		if link, err := os.Readlink(filepath.Join(r.Target, "lib")); err == nil {
			if link != "usr/lib" && link != "/usr/lib" {
				return r, errors.New("unexpected target /lib symlink")
			}
			lib = "usr/lib"
		}
		paths = append(paths, publication{path: mod, mount: mounts[0], sub: lib + "/modules"})
	}
	paths = append(paths, publication{path: "boot/config-" + m.Release, mount: mounts[1]},
		publication{path: m.Boot, mount: mounts[1]}, publication{path: loader, mount: mounts[2], sub: "EFI/BOOT"})
	// Verify all inputs and conflicts before creating any destination.
	for _, p := range paths {
		parent, e := openParent(p.mount, p.sub, false)
		if errors.Is(e, os.ErrNotExist) {
			r.Paths = append(r.Paths, p.path)
			continue
		}
		if e != nil {
			return r, e
		}
		p.parent = parent
		_, e = os.Lstat(filepath.Join(p.base(), filepath.Base(p.path)))
		if e == nil && m.Mode == "binary" && (p.path == mod || p.path == "boot/config-"+m.Release) {
			e = checkExisting(ctx, p, m)
			parent.Close()
			if e != nil {
				return r, e
			}
			r.Reused = append(r.Reused, p.path)
			continue
		}
		parent.Close()
		if !errors.Is(e, os.ErrNotExist) {
			return r, fmt.Errorf("cannot publish %q without risking existing files. Keep the fallback and review the destination", p.path)
		}
		r.Paths = append(r.Paths, p.path)
	}
	for name, want := range m.Files {
		if err := ctx.Err(); err != nil {
			return r, err
		}
		got, e := transfer(src, name, "")
		if e != nil {
			return r, e
		}
		if got != want {
			return r, fmt.Errorf("bundle file changed: %q", name)
		}
	}
	if reviewed == nil {
		return r, nil
	}
	if r.Manifest != reviewed.Manifest || r.Source != reviewed.Source || !slices.Equal(r.Mounts, reviewed.Mounts) ||
		!slices.Equal(r.Paths, reviewed.Paths) || !slices.Equal(r.Reused, reviewed.Reused) {
		return r, errors.New("bundle or destination changed since review. Preview the installation again")
	}
	var pending []*publication
	for i := range paths {
		p := &paths[i]
		if slices.Contains(r.Reused, p.path) {
			continue
		}
		p.parent, err = openParent(p.mount, p.sub, true)
		if err != nil {
			return r, err
		}
		defer p.parent.Close()
		p.temp, err = os.MkdirTemp(p.base(), ".awaken-install-")
		if err != nil {
			return r, err
		}
		defer os.RemoveAll(p.temp)
		for name, want := range m.Files {
			if name != p.path && !strings.HasPrefix(name, p.path+"/") {
				continue
			}
			if err := ctx.Err(); err != nil {
				return r, err
			}
			dest := filepath.Join(p.temp, "ready"+strings.TrimPrefix(name, p.path))
			if err = os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
				return r, err
			}
			got, e := transfer(src, name, dest)
			if e != nil {
				return r, e
			}
			if got != want {
				return r, fmt.Errorf("bundle file changed: %q", name)
			}
		}
		pending = append(pending, p)
	}
	for _, m := range mounts {
		f, err := openParent(m, "", false)
		if err != nil {
			return r, err
		}
		f.Close()
	}
	if err = publish(ctx, pending); err != nil {
		return r, err
	}
	r.Applied = true
	return r, nil
}

func checkExisting(ctx context.Context, p publication, m manifest) error {
	root, err := os.OpenRoot(p.base())
	if err != nil {
		return err
	}
	defer root.Close()
	for name, want := range m.Files {
		if name != p.path && !strings.HasPrefix(name, p.path+"/") {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel := filepath.Base(p.path) + strings.TrimPrefix(name, p.path)
		got, err := transfer(root, rel, "")
		if err != nil || got != want {
			return fmt.Errorf("existing %q differs from the distribution bundle", name)
		}
	}
	return nil
}

func publish(ctx context.Context, items []*publication) (err error) {
	// The EFI loader is the commit point. No boot entry can select a partial
	// bundle. Move published files back to private staging on earlier failures.
	for _, p := range items {
		if err = ctx.Err(); err != nil {
			return err
		}
		fd := int(p.parent.Fd())
		tmp := filepath.Base(p.temp) + "/ready"
		name := filepath.Base(p.path)
		before, e := os.Lstat(filepath.Join(p.temp, "ready"))
		if e != nil {
			return e
		}
		if err = unix.Renameat2(fd, tmp, fd, name, unix.RENAME_NOREPLACE); err != nil {
			return fmt.Errorf("publish %s: %w", p.path, err)
		}
		defer func() {
			if err != nil {
				now, e := os.Lstat(filepath.Join(p.base(), name))
				if e != nil || !os.SameFile(before, now) {
					err = errors.Join(err, fmt.Errorf("cannot roll back changed path %q", p.path))
					return
				}
				if e := unix.Renameat2(fd, name, fd, tmp, unix.RENAME_NOREPLACE); e != nil {
					err = errors.Join(err, fmt.Errorf("rollback %s: %w", p.path, e))
				}
			}
		}()
		if err = p.parent.Sync(); err != nil {
			return err
		}
	}
	return nil
}
