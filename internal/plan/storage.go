// SPDX-License-Identifier: GPL-3.0-only
package plan

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var volumeName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9+_.-]{0,126}/[a-zA-Z0-9][a-zA-Z0-9+_.-]{0,126}$`)

func (c Choices) HasLVM() bool    { return c.Storage == "lvm" || c.Storage == "luks-lvm" }
func (c Choices) Encrypted() bool { return c.Storage == "luks" || c.Storage == "luks-lvm" }
func (c Choices) Volume() string {
	if !c.HasLVM() {
		return ""
	}
	if c.LV == "" {
		return "vg0/root"
	}
	return c.LV
}

// A budget for an empty disk, never instructions to overwrite an existing table.
// Count whole MiB from the start and keep space at both ends for GPT.
type Partition struct {
	Role  string `json:"role"`
	Start int64  `json:"start_mib"`
	Size  int64  `json:"size_mib"`
}
type Layout struct {
	Disk       int64       `json:"disk_mib"`
	Partitions []Partition `json:"partitions"`
	Encryption int64       `json:"luks_budget_mib"`
	Metadata   int64       `json:"pv_budget_mib"`
	Volume     string      `json:"logical_volume,omitempty"`
	Root       int64       `json:"root_mib"`
	Free       int64       `json:"vg_free_mib"`
}

// SizeMiB rounds the input capacity down so a fractional MiB never
// extends the proposed last partition past the end of the disk.
func SizeMiB(s string) (int64, error) {
	n, err := sizeBytes(s)
	return n >> 20, err
}

func sizeBytes(s string) (int64, error) {
	for unit, bytes := range map[string]int64{"MiB": 1 << 20, "GiB": 1 << 30, "TiB": 1 << 40, "GB": 1e9, "TB": 1e12} {
		v, ok := strings.CutSuffix(s, unit)
		if !ok {
			continue
		}
		n, err := strconv.ParseUint(v, 10, 63)
		if err == nil && n > 0 && n <= uint64((1<<63-1)/bytes) {
			return int64(n) * bytes, nil
		}
	}
	return 0, errors.New("use a positive whole size such as 512GB, 128GiB, 1TiB, or 8192MiB")
}

func (c Choices) Layout(disk, root string) (Layout, error) {
	var l Layout
	if err := c.Validate(); err != nil {
		return l, err
	}
	size, err := SizeMiB(disk)
	if err != nil {
		return l, fmt.Errorf("disk size: %w", err)
	}
	l.Disk = size
	start := int64(1)
	add := func(role string, size int64) {
		l.Partitions = append(l.Partitions, Partition{role, start, size})
		start += size
	}
	switch c.Loader {
	case "grub-efi":
		add("EFI /boot/efi (FAT32)", 512)
	case "grub-bios":
		add("BIOS boot (unformatted)", 2)
	}
	add("/boot (ext4)", 2048)
	data := size - start - 1
	if c.Encrypted() {
		l.Encryption = 32
	}
	usable := data - l.Encryption
	if c.HasLVM() {
		l.Volume = c.Volume()
		l.Metadata = 4
		usable -= l.Metadata
		l.Metadata += usable % 4
		usable -= usable % 4
	}
	const minRoot = 4096
	if usable < minRoot {
		return Layout{}, errors.New("this layout budgets at least 4 GiB for root. Increase the disk size or plan a smaller installation manually")
	}
	add("Data ("+c.Storage+")", data)
	l.Root = usable
	if c.HasLVM() {
		// Keep about 15% free by default, rounded to whole 4 MiB extents.
		l.Root = max(minRoot, (usable*85/100)/4*4)
	}
	if root != "" && root != "auto" {
		if !c.HasLVM() {
			return Layout{}, errors.New("--root-size requires LVM. Without LVM the root spans the data area")
		}
		requested, err := sizeBytes(root)
		if err != nil {
			return Layout{}, fmt.Errorf("root size: %w", err)
		}
		// Round the request up, even for decimal GB. Avoid overflow near MaxInt64.
		l.Root = ((requested-1)/(4<<20) + 1) * 4
		if l.Root < minRoot || l.Root > usable {
			return Layout{}, fmt.Errorf("choose a root LV between %d and %d MiB, or auto to reserve space for growth", minRoot, usable)
		}
	}
	l.Free = usable - l.Root
	return l, nil
}
