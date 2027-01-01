// SPDX-License-Identifier: GPL-3.0-only
package provision

import (
	"context"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/airencracken/awaken/internal/stage"
	"github.com/airencracken/gentooling"
)

type Sources struct {
	AllowRoot                         bool
	Stage3, SHA512, Bundle, PublicKey string
	Arise, Repository, Binpkgs        string
	Packages                          []string
}

type System struct {
	AllowRoot bool            `json:"allow_root_key"`
	Machine   stage.Profile   `json:"machine"`
	Boot      stage.ImageBoot `json:"boot"`
	SHA512    string          `json:"stage3_sha512"`
	KeyID     string          `json:"ssh_fingerprint"`
	Packages  []string        `json:"packages,omitempty"`
	sources   Sources
	publicKey string
}

func (p *Plan) WithSystem(m stage.Profile, s Sources) error {
	if !s.AllowRoot && s.Stage3 == "" && s.SHA512 == "" && s.Bundle == "" && s.PublicKey == "" && s.Arise == "" && s.Repository == "" && s.Binpkgs == "" && len(s.Packages) == 0 {
		return nil
	}
	if s.Stage3 == "" || s.Bundle == "" || s.PublicKey == "" || m.Schema == "" {
		return errors.New("system images need --profile, --stage3, --sha512, --bundle, and --authorized-key")
	}
	if err := m.Validate(); err != nil {
		return err
	}
	if m.Login != "ssh" || m.Loader != "grub-efi" || p.Loader != m.Loader || p.Table.Format != "gpt" || p.Storage != m.Storage || p.Volume != m.Choices().Volume() || p.Filesystem != m.FS || p.Subvolume != m.Subvol {
		return errors.New("choose a matching GRUB UEFI profile with --login ssh and --network dhcp")
	}
	if m.Init == "" {
		m.Init = "openrc"
	}
	if b, err := hex.DecodeString(s.SHA512); err != nil || len(b) != sha512.Size {
		return errors.New("supply a trusted stage3 --sha512 of 128 hex digits")
	}
	packages := len(s.Packages) > 0
	if (s.Arise != "") != packages || (s.Repository != "") != packages || (s.Binpkgs != "") != packages {
		return errors.New("supply --package category/name together with --arise, --repository, and --binpkgs")
	}
	seen := map[string]bool{}
	for _, cp := range s.Packages {
		if _, _, v, e := gentooling.SplitCPV(cp); e != nil || v != "" || seen[cp] || strings.HasPrefix(cp, "-") {
			return fmt.Errorf("expected a distinct unversioned category/name, got %q", cp)
		}
		seen[cp] = true
	}
	boot, err := m.ImageBoot(s.Bundle)
	if err != nil {
		return err
	}
	key, id, err := stage.ReadPublicKey(s.PublicKey)
	if err != nil {
		return err
	}
	p.System = &System{AllowRoot: s.AllowRoot, Machine: m, Boot: boot, SHA512: strings.ToLower(s.SHA512), KeyID: id, Packages: s.Packages, sources: s, publicKey: key}
	p.Steps = append(p.Steps, "Verify the stage3 SHA-512 and inspect the archive. Restore numeric owners, modes, ACLs, and extended attributes with GNU tar.")
	if packages {
		p.Steps = append(p.Steps, "Use Arise to preview and apply an offline binary-only plan for "+strings.Join(s.Packages, ", ")+".")
	}
	access := "No administrator login. Wheel membership alone does not grant root."
	if s.AllowRoot {
		access = "Authorize the same public key for root SSH."
	}
	p.Steps = append(p.Steps, fmt.Sprintf("Configure %s on %s, Ethernet DHCP, and SSH for %s (%s).", m.Init, m.Hostname, m.User, id), access,
		"Install "+boot.Release+" with "+m.Initramfs+" and the GRUB UEFI fallback. Use a fresh bundle UUID per disk.",
		"Reopen read-only and verify boot files, login settings, mounts, and requested packages. Publish without starting the installed OS.")
	return nil
}

// Copy regular files into private staging, with a single logical size
// budget for sparse files, the stage, modules, and offline packages.
type budget int64

func (b *budget) copy(ctx context.Context, src, dst string, extra io.Writer) error {
	in, err := os.OpenFile(src, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_NOCTTY, 0)
	if err != nil {
		return err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > int64(*b) {
		return fmt.Errorf("expected regular input within the 4 GiB media budget at %q", src)
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	n, err := io.Copy(io.MultiWriter(out, extra), io.LimitReader(in, st.Size()+1))
	if err = errors.Join(err, out.Close(), ctx.Err()); err != nil {
		return err
	}
	if n != st.Size() {
		return errors.New("installation input changed size")
	}
	*b -= budget(n)
	return nil
}

func (b *budget) tree(ctx context.Context, src, dst string) error {
	real, err := filepath.EvalSymlinks(src)
	if err != nil {
		return err
	}
	root, err := os.Stat(real)
	if err != nil || !root.IsDir() {
		return fmt.Errorf("expected directory %q", src)
	}
	staging, err := os.Stat(filepath.Dir(dst))
	if err != nil {
		return err
	}
	return filepath.WalkDir(real, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(real, path)
		if err != nil {
			return err
		}
		// Never stage a host recovery store (including its signing key).
		if rel == ".arise-recovery" {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		name := filepath.Join(dst, rel)
		if d.IsDir() {
			st, err := d.Info()
			if err != nil {
				return err
			}
			if os.SameFile(st, staging) {
				return errors.New("output must be outside installation inputs")
			}
			return os.Mkdir(name, 0755)
		}
		if d.Type()&fs.ModeSymlink != 0 {
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(link, name)
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("unsupported installation input %q", path)
		}
		return b.copy(ctx, path, name, io.Discard)
	})
}

func (s *System) media(ctx context.Context, dir string) (string, error) {
	root := filepath.Join(dir, "incoming")
	if err := os.Mkdir(root, 0700); err != nil {
		return "", err
	}
	remaining := budget(4 << 30)
	h := sha512.New()
	if err := remaining.copy(ctx, s.sources.Stage3, filepath.Join(root, "stage3.tar.xz"), h); err != nil {
		return "", err
	}
	if hex.EncodeToString(h.Sum(nil)) != s.SHA512 {
		return "", errors.New("stage3 SHA-512 mismatch. Check the archive and its authenticated digest")
	}
	archive, err := os.Open(filepath.Join(root, "stage3.tar.xz"))
	if err != nil {
		return "", err
	}
	var magic [6]byte
	_, err = io.ReadFull(archive, magic[:])
	archive.Close()
	if err != nil || string(magic[:]) != "\xfd7zXZ\x00" {
		return "", errors.New("system image provisioning requires an XZ-compressed stage3")
	}
	if err := remaining.tree(ctx, s.sources.Bundle, filepath.Join(root, "bundle")); err != nil {
		return "", err
	}
	boot, err := s.Machine.ImageBoot(filepath.Join(root, "bundle"))
	if err != nil || boot != s.Boot {
		return "", errors.New("boot manifest changed after review")
	}
	if err = s.Machine.Save(filepath.Join(root, "machine.json")); err != nil {
		return "", err
	}
	if err = os.WriteFile(filepath.Join(root, "login.pub"), []byte(s.publicKey+"\n"), 0600); err != nil {
		return "", err
	}
	if len(s.Packages) > 0 {
		for name, path := range map[string]string{"gentoo": s.sources.Repository, "binpkgs": s.sources.Binpkgs} {
			if err = remaining.tree(ctx, path, filepath.Join(root, name)); err != nil {
				return "", err
			}
		}
		if err = os.Mkdir(filepath.Join(root, "binpkgs", ".arise-recovery"), 0700); err != nil {
			return "", err
		}
		if err = remaining.copy(ctx, s.sources.Arise, filepath.Join(root, "arise"), io.Discard); err != nil {
			return "", err
		}
		if err = os.WriteFile(filepath.Join(root, "packages"), []byte(strings.Join(s.Packages, "\n")+"\n"), 0600); err != nil {
			return "", err
		}
	}
	image := filepath.Join(dir, "media.raw")
	// Use an absolute output so mke2fs never interprets it as an option.
	image, err = filepath.Abs(image)
	if err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, "mke2fs", "-q", "-t", "ext4", "-d", root, image, "5120M")
	if err = cmd.Run(); err != nil {
		return "", fmt.Errorf("prepare read-only installation media: %w", err)
	}
	return image, nil
}

func mediaDrive(path string) (string, error) {
	raw, err := json.Marshal(map[string]any{"driver": "raw", "node-name": "media", "read-only": true, "file": map[string]string{"driver": "file", "filename": path}})
	return string(raw), err
}
