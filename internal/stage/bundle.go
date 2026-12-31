// SPDX-License-Identifier: GPL-3.0-only
package stage

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"github.com/airencracken/awaken/internal/plan"
)

// Linux x86 boot protocol, setup_header.kernel_version is relative to
// 0x200. A renamed bzImage must not be paired with another module tree.
func checkImage(path, release string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	var header [0x238]byte
	if _, err := io.ReadFull(f, header[:]); err != nil {
		return fmt.Errorf("read bzImage: %w", err)
	}
	if string(header[0x202:0x206]) != "HdrS" || header[0x236]&1 == 0 {
		return errors.New("expected an amd64 bzImage")
	}
	offset := binary.LittleEndian.Uint16(header[0x20e:])
	v := make([]byte, len(release)+1)
	if _, err := f.ReadAt(v, 0x200+int64(offset)); err != nil {
		return fmt.Errorf("read bzImage release: %w", err)
	}
	if string(v[:len(release)]) != release || v[len(release)] != ' ' && v[len(release)] != 0 {
		return fmt.Errorf("bzImage release does not match %q", release)
	}
	return nil
}

func distribution(ctx context.Context, o Options, root, boot string) (string, error) {
	src, err := os.OpenRoot(o.BinaryRoot)
	if err != nil {
		return "", err
	}
	defer src.Close()
	rel := o.Release
	for _, pair := range [][2]string{
		{"boot/config-" + rel, "boot/config-" + rel},
		{"boot/vmlinuz-" + rel, filepath.Join("boot", filepath.Base(boot), "linux")},
		{"boot/initramfs-" + rel + ".img", filepath.Join("boot", filepath.Base(boot), "initramfs")},
	} {
		if _, err := transfer(src, pair[0], filepath.Join(root, pair[1])); err != nil {
			return "", err
		}
	}
	// Avoid copying a staging directory back into itself if the operator
	// selected an output path inside the module tree, including via a link.
	work, err := os.Stat(filepath.Dir(root))
	if err != nil {
		return "", err
	}
	modules := "lib/modules/" + rel
	err = fs.WalkDir(src.FS(), modules, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if name == modules+"/build" || name == modules+"/source" {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		dest := filepath.Join(root, name)
		if d.IsDir() {
			info, err := d.Info()
			if err != nil {
				return err
			}
			if os.SameFile(work, info) {
				return errors.New("choose an output directory outside the installed module tree")
			}
			return os.MkdirAll(dest, 0755)
		}
		_, err = transfer(src, name, dest)
		return err
	})
	if err != nil {
		return "", err
	}
	return externalEntry(o, boot), nil
}

func externalEntry(o Options, boot string) string {
	args := "root=" + o.Device + " rootfstype=" + o.FS
	if o.Initramfs == "genkernel" {
		if o.LUKSUUID != "" {
			args += " crypt_root=UUID=" + o.LUKSUUID
		}
		if o.LV != "" {
			args += " dolvm"
		}
	} else {
		if o.LUKSUUID != "" {
			args += " rd.luks.uuid=luks-" + o.LUKSUUID
		}
		if o.LV != "" {
			args += " rd.lvm.lv=" + o.LV
		}
	}
	if o.Subvol != "" {
		args += " rootflags=subvol=" + o.Subvol
	}
	base := "/" + filepath.Base(boot)
	return fmt.Sprintf("menuentry 'Gentoo (Awaken)' {\n    linux %s/linux %s ro\n    initrd %s/initramfs\n}", base, args, base)
}

// transfer hashes the exact stream written to dest. An empty destination
// performs verification only. The input must be a regular file below src.
func transfer(src *os.Root, name, dest string) (string, error) {
	in, err := src.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return "", err
	}
	if !st.Mode().IsRegular() {
		return "", fmt.Errorf("expected regular file %q", name)
	}
	h := sha256.New()
	if dest == "" {
		_, err = io.Copy(h, in)
	} else {
		mode := os.FileMode(0644)
		// A dracut image may include private material. Keep the installed
		// image private even though the boot directory is traversable.
		if strings.HasPrefix(name, "boot/") && (strings.HasSuffix(name, "/initramfs") || strings.HasPrefix(name, "boot/initramfs-")) {
			mode = 0600
		}
		out, e := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
		if e != nil {
			return "", e
		}
		_, e = io.Copy(io.MultiWriter(h, out), in)
		err = errors.Join(e, out.Sync(), out.Close())
	}
	return hex.EncodeToString(h.Sum(nil)), err
}

const manifestFile = "awaken.json"

type manifest struct {
	Initramfs string `json:"initramfs,omitempty"`
	digest    string
	Subvol    string            `json:"subvolume,omitempty"`
	LV        string            `json:"logical_volume,omitempty"`
	LUKSUUID  string            `json:"luks_uuid,omitempty"`
	Encrypted bool              `json:"encrypted"`
	Schema    string            `json:"schema"`
	Release   string            `json:"release"`
	Boot      string            `json:"boot"`
	Mode      string            `json:"mode"`
	Device    string            `json:"root_device"`
	FS        string            `json:"filesystem"`
	Files     map[string]string `json:"sha256"`
}

var bootDir = regexp.MustCompile(`^boot/awaken-[0-9a-f]{24}$`)

func (m manifest) validate() error {
	if m.Schema != "awaken.bundle/v1" || !releaseName.MatchString(m.Release) || !bootDir.MatchString(m.Boot) || (m.Mode != "binary" && m.Mode != "custom") {
		return errors.New("invalid Awaken boot bundle")
	}
	if m.Initramfs != "maize" && (!strings.HasPrefix(m.Device, "UUID=") || !uuid.MatchString(m.Device[5:]) || m.Encrypted != (m.LUKSUUID != "") || m.Encrypted && !uuid.MatchString(m.LUKSUUID)) {
		return errors.New("expected a filesystem UUID and consistent encryption settings")
	}
	if m.LUKSUUID != "" && (m.Initramfs == "maize" || strings.EqualFold(m.Device, "UUID="+m.LUKSUUID)) {
		return errors.New("expected distinct outer and inner UUIDs for an external initramfs")
	}
	must := []string{loader, "boot/config-" + m.Release, m.Boot + "/linux", m.Boot + "/initramfs", m.Boot + "/grub.cfg"}
	allowed := map[string]bool{}
	for _, file := range must {
		if m.Files[file] == "" {
			return fmt.Errorf("bundle lacks %s", file)
		}
		allowed[file] = true
	}
	prefix := "lib/modules/" + m.Release + "/"
	modules := m.Mode == "binary"
	for name, sum := range m.Files {
		if !fs.ValidPath(name) || len(sum) != 64 {
			return fmt.Errorf("invalid bundle record %q", name)
		}
		if allowed[name] {
			continue
		}
		if !strings.HasPrefix(name, prefix) {
			return fmt.Errorf("unexpected bundle file %q", name)
		}
		modules = true
	}
	if modules && m.Files[prefix+"modules.dep"] == "" {
		return errors.New("incomplete module index")
	}
	return nil
}

func seal(ctx context.Context, root string, r Report) error {
	m := manifest{Initramfs: r.Initramfs, Schema: "awaken.bundle/v1", Release: r.Release, Boot: r.Boot, Mode: r.Mode, Subvol: r.Subvol, LV: r.LV, LUKSUUID: r.LUKSUUID, Encrypted: r.Encrypted, Device: r.Device, FS: r.FS, Files: map[string]string{}}
	src, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer src.Close()
	err = fs.WalkDir(src.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if !strings.HasPrefix(name, "lib/") {
			if err := nonempty(filepath.Join(root, name)); err != nil {
				return err
			}
		}
		sum, err := transfer(src, name, "")
		if err == nil {
			m.Files[name] = sum
		}
		return err
	})
	if err != nil {
		return err
	}
	if err = m.validate(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return src.WriteFile(manifestFile, append(data, '\n'), 0600)
}

func readManifest(src *os.Root) (manifest, error) {
	var m manifest
	f, err := src.OpenFile(manifestFile, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return m, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return m, err
	}
	if !st.Mode().IsRegular() || st.Size() > 32<<20 {
		return m, errors.New("invalid bundle manifest")
	}
	b, err := io.ReadAll(io.LimitReader(f, 32<<20+1))
	if err != nil {
		return m, err
	}
	if err = json.Unmarshal(b, &m); err != nil {
		return m, err
	}
	// Bundles created before generator selection used these defaults.
	m.Initramfs, err = plan.Initramfs(m.Mode, m.Initramfs)
	if err != nil {
		return m, err
	}
	m.digest = fmt.Sprintf("%x", sha256.Sum256(b))
	return m, m.validate()
}
