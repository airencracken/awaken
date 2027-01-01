// SPDX-License-Identifier: GPL-3.0-only
package provision

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/airencracken/awaken/internal/stage"
	"github.com/airencracken/gentooling/storage"
)

// Bound and discard guest output. Only known stage names escape to terminal
// or JSON. Never include arbitrary console bytes in a provisioning error.
type console struct{ buffer bytes.Buffer }

func (c *console) Write(b []byte) (int, error) {
	if c.buffer.Len()+len(b) > 1<<20 {
		return 0, errors.New("guest console limit exceeded")
	}
	return c.buffer.Write(b)
}

func (p Plan) boot(ctx context.Context, t Tools, image string, key []byte, verify bool) error {
	ram, err := p.archive(t, key, verify)
	if err != nil {
		return err
	}
	defer ram.Close()
	mode, accel, cpu := "write", "tcg", "max"
	if t.KVM {
		accel, cpu = "kvm", "host"
	}
	if verify {
		mode = "verify"
	}
	disk, err := json.Marshal(map[string]any{"driver": "raw", "node-name": "target", "read-only": verify, "file": map[string]string{"driver": "file", "filename": image}})
	if err != nil {
		return err
	}
	args := []string{"-nodefaults", "-no-user-config", "-no-reboot", "-display", "none", "-monitor", "none", "-net", "none", "-serial", "stdio",
		"-sandbox", "on,obsolete=deny,elevateprivileges=deny,spawn=deny,resourcecontrol=deny",
		"-accel", accel, "-cpu", cpu, "-m", "2048", "-machine", "pc", "-kernel", t.Kernel, "-initrd", "/proc/self/fd/3",
		"-append", "console=ttyS0,115200 loglevel=4 rdinit=/init reboot=k panic=1",
		"-blockdev", string(disk), "-device", fmt.Sprintf("virtio-blk-pci,drive=target,logical_block_size=%d,physical_block_size=%d", p.Table.SectorSize, p.Table.SectorSize)}
	if t.media != "" {
		drive, err := mediaDrive(t.media)
		if err != nil {
			return err
		}
		args = append(args, "-blockdev", drive, "-device", "virtio-blk-pci,drive=media")
	}
	if t.BIOS != "" {
		args = append(args, "-bios", t.BIOS)
	}
	if t.ROMDir != "" {
		args = append(args, "-L", t.ROMDir)
	}
	timeout := 10 * time.Minute
	if p.System != nil && !verify {
		timeout = 45 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, t.QEMU, args...)
	cmd.ExtraFiles = []*os.File{ram}
	var log console
	cmd.Stdout, cmd.Stderr = &log, &log
	err = cmd.Run()
	defer clear(log.buffer.Bytes())
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return fmt.Errorf("start or run %s guest: %w. Check QEMU, firmware and acceleration", mode, err)
	}
	if !bytes.Contains(log.buffer.Bytes(), []byte("\nAWAKEN-"+mode+"-OK\r\n")) && !bytes.Contains(log.buffer.Bytes(), []byte("\nAWAKEN-"+mode+"-OK\n")) {
		for _, step := range strings.Fields("devices efi boot luks-format luks-open lvm format-root subvolume mount-root close media stage3-check stage3-extract packages system-mounts installed-files services install") {
			if bytes.Contains(log.buffer.Bytes(), []byte("AWAKEN-FAILED "+step)) {
				advice := map[string]string{
					"stage3-check":    "Check the signed stage3 digest, archive contents, and available root space.",
					"stage3-extract":  "Check the XZ stage3, GNU tar with ACL and xattr support, and filesystem metadata support in the installer kernel.",
					"packages":        "Check the Arise binary, package names, repository, and matching binary packages and USE flags.",
					"install":         "Check that the stage3 matches the profile init system and that the bundle is complete.",
					"services":        "Check the network and SSH services in the selected stage3.",
					"installed-files": "Check the installed boot files, SSH key, and mount configuration.",
				}[step]
				if advice == "" {
					advice = "Check kernel support and guest tools."
				}
				return fmt.Errorf("%s guest failed during %s. %s", mode, step, advice)
			}
		}
		return fmt.Errorf("%s guest did not confirm success. Check early drivers, BusyBox, and serial console support", mode)
	}
	return nil
}

type guest func(context.Context, Tools, string, []byte, bool) error

// Create works only in a private staging directory. Boot and verify the
// same image in two independent guests before linking it to a new name.
func (p Plan) Create(ctx context.Context, t Tools, key []byte) error {
	return p.create(ctx, t, key, p.boot)
}

func (p Plan) create(ctx context.Context, t Tools, key []byte, run guest) error {
	if err := p.choices().Validate(); err != nil {
		return err
	}
	if err := stage.ValidateSubvolume(p.Filesystem, p.Subvolume); err != nil {
		return err
	}
	if p.choices().Encrypted() != (len(key) > 0) || len(key) > 4096 {
		return errors.New("encrypted images require a nonempty key of at most 4096 bytes")
	}
	if p.choices().HasLVM() != (p.Volume != "") || p.RootMiB < 4096 || len(p.Table.Partitions) < 2 || p.Output == "" || t.Kernel == "" || t.QEMU == "" {
		return errors.New("incomplete image or guest settings")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := os.Lstat(p.Output); err == nil {
		return fmt.Errorf("destination %q already exists", p.Output)
	} else if !os.IsNotExist(err) {
		return err
	}
	parent := filepath.Dir(p.Output)
	dir, err := os.MkdirTemp(parent, ".awaken-provision-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	if p.System != nil {
		t.media, err = p.System.media(ctx, dir)
		if err != nil {
			return err
		}
	}
	image := filepath.Join(dir, "disk.raw")
	if err = storage.CreatePartitionImage(image, p.Table); err != nil {
		return err
	}
	for _, verify := range []bool{false, true} {
		if err = ctx.Err(); err != nil {
			return err
		}
		if err = run(ctx, t, image, key, verify); err != nil {
			return err
		}
	}
	f, err := os.Open(image)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	got, err := storage.ReadPartitionTable(f, st.Size(), p.Table.SectorSize)
	if err != nil {
		return err
	}
	if got.Format != p.Table.Format || got.Sectors != p.Table.Sectors || !slices.Equal(got.Partitions, p.Table.Partitions) {
		return errors.New("guest changed the partition layout")
	}
	if err = p.checkSignatures(f); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	return os.Link(image, p.Output)
}

// Cross-check the outer headers independently of both guest consoles.
// The unlocked filesystem is only accessible inside the guests.
func (p Plan) checkSignatures(f io.ReaderAt) error {
	for i, part := range p.Table.Partitions {
		want := "ext"
		switch i {
		case len(p.Table.Partitions) - 1:
			switch {
			case p.choices().Encrypted():
				want = "crypto_LUKS"
			case p.choices().HasLVM():
				want = "LVM2_member"
			case p.Filesystem != "ext4":
				want = p.Filesystem
			}
		case len(p.Table.Partitions) - 2:
			// The separate /boot is always ext4.
		default:
			if p.Loader != "grub-efi" {
				continue
			}
			want = "vfat"
		}
		size := int64(part.Last-part.First+1) * p.Table.SectorSize
		section := io.NewSectionReader(f, int64(part.First)*p.Table.SectorSize, size)
		result, err := storage.Probe(section, size)
		if err != nil {
			return err
		}
		if want == "crypto_LUKS" {
			var header [8]byte
			if _, err := section.ReadAt(header[:], 0); err != nil || header[6] != 0 || header[7] != 2 {
				return errors.New("expected a LUKS2 header")
			}
		}
		if len(result.Signatures) != 1 || result.Signatures[0].Type != want {
			return fmt.Errorf("partition %d did not verify as %s", part.Number, want)
		}
	}
	return nil
}
