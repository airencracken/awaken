// SPDX-License-Identifier: GPL-3.0-only
package stage

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"

	"github.com/airencracken/awaken/internal/plan"
)

// ImageBoot describes the identities the new disk must provide for a staged
// kernel. An encrypted Maize image locates the outer container by UUID.
type ImageBoot struct {
	Release        string `json:"release"`
	Dir            string `json:"directory"`
	Manifest       string `json:"manifest_sha256"`
	FilesystemUUID string `json:"filesystem_uuid,omitempty"`
	LUKSUUID       string `json:"luks_uuid,omitempty"`
}

func (p Profile) ImageBoot(from string) (ImageBoot, error) {
	src, err := os.OpenRoot(from)
	if err != nil {
		return ImageBoot{}, err
	}
	defer src.Close()
	m, err := readManifest(src)
	if err != nil {
		return ImageBoot{}, err
	}
	err = p.CheckBoot(Installation{Mounts: []plan.Mount{{Filesystem: m.FS}}, Subvol: m.Subvol, LV: m.LV, Encrypted: m.Encrypted, Mode: m.Mode, Initramfs: m.Initramfs})
	if err != nil {
		return ImageBoot{}, err
	}
	id, ok := strings.CutPrefix(m.Device, "UUID=")
	if !ok || !uuid.MatchString(id) || m.LV != p.Choices().Volume() {
		return ImageBoot{}, errors.New("stage a matching bundle with a fresh --device UUID=... and the selected logical volume")
	}
	if m.Initramfs == "maize" && m.LV != "" && !m.Encrypted {
		return ImageBoot{}, errors.New("plain LVM with Maize needs a PV device path. Use dracut or genkernel for a UUID-based LVM image")
	}
	name := "boot/config-" + m.Release
	f, err := src.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return ImageBoot{}, err
	}
	defer f.Close()
	if st, e := f.Stat(); e != nil || !st.Mode().IsRegular() || st.Size() > 8<<20 {
		return ImageBoot{}, errors.New("expected a regular kernel config up to 8 MiB")
	}
	data, err := io.ReadAll(io.LimitReader(f, (8<<20)+1))
	if err != nil || len(data) > 8<<20 || fmt.Sprintf("%x", sha256.Sum256(data)) != m.Files[name] {
		return ImageBoot{}, errors.New("kernel config differs from boot manifest")
	}
	if err = plan.CheckImageKernel(data, p.Init); err != nil {
		return ImageBoot{}, err
	}
	b := ImageBoot{Release: m.Release, Dir: m.Boot, Manifest: m.digest, FilesystemUUID: id, LUKSUUID: m.LUKSUUID}
	if m.Encrypted && m.Initramfs == "maize" {
		b.FilesystemUUID, b.LUKSUUID = "", id
	}
	return b, nil
}
