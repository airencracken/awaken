// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"fmt"
	"strings"

	"github.com/airencracken/awaken/internal/plan"
)

func capacity(l plan.Layout) string {
	if l.Volume == "" {
		return fmt.Sprintf("Root budget  %d MiB", l.Root)
	}
	const width = 24
	n := l.Root * width / (l.Root + l.Free)
	if l.Free > 0 {
		n = max(1, min(width-1, n))
	}
	return fmt.Sprintf("[%s%s]  / %.2f GiB  |  VG free %.2f GiB", strings.Repeat("#", int(n)), strings.Repeat(".", width-int(n)), float64(l.Root)/1024, float64(l.Free)/1024)
}

func (r guideReport) prepareStorage(s *guideStep) {
	c := r.Boot.Choices
	if r.Stack != nil {
		s.Title = "Check mounted storage"
		s.Advice = []string{"Root mappings checked. Leave the existing filesystems intact.", "Planned layout  " + strings.Join(r.Boot.Layers, " -> "), "Verify the partition table and boot flags separately with awaken disks --disk /dev/NAME --probe."}
		if id := r.Stack.LUKSUUID; id != "" {
			s.Advice = append(s.Advice, "Outer LUKS UUID  "+id)
		}
		if id := r.Stack.FilesystemUUID; id != "" {
			s.Advice = append(s.Advice, "Inner filesystem UUID  "+id)
		}
		return
	}
	if r.Destination != nil {
		s.Title = "Check mounted storage"
		s.Advice = []string{strings.Join(r.Boot.Layers, " -> "), "Resolve the destination checks before extraction. Preserve any existing data."}
		return
	}
	s.Advice = append(s.Advice, r.Boot.Boot...)
	if l := r.Layout; l != nil {
		s.Advice = append(s.Advice, fmt.Sprintf("Empty %s disk estimate  |  %d MiB  |  1 MiB reserved at each end", strings.ToUpper(l.Table), l.Disk))
		for i, part := range l.Partitions {
			if part.Active {
				part.Type += " [active]"
			}
			if part.LegacyBIOS {
				part.Type += " [legacy BIOS bootable]"
			}
			s.Advice = append(s.Advice, fmt.Sprintf("  %d  %-24s %8d MiB  at %d MiB  %s", i+1, part.Role, part.Size, part.Start, part.Type))
		}
		if l.Encryption+l.Metadata > 0 {
			s.Advice = append(s.Advice, fmt.Sprintf("  Allow %d MiB for LUKS and %d MiB for PV metadata and alignment.", l.Encryption, l.Metadata))
		}
		s.Advice = append(s.Advice, capacity(*l))
		if c.HasLVM() {
			s.Advice = append(s.Advice, fmt.Sprintf("Plan %d MiB for %s in 4 MiB extents. Confirm actual free extents with vgs before allocation.", l.Root, l.Volume))
			if l.Free == 0 {
				s.Advice = append(s.Advice, "No VG space left for snapshots or growth. Choose a smaller root LV to leave room.")
			}
		}
	}
	if c.Encrypted() {
		s.Advice = append(s.Advice, "Use LUKS2 on the data partition only. Test the passphrase from rescue media and keep a protected header backup off this disk.",
			"Open the container first. Work inside the unlocked mapping, never on the outer partition.")
		s.Advice = append(s.Advice, "After mounting the root, rerun the guide with --target to check the active mapping and UUIDs.")
	}
	if c.HasLVM() {
		vg, lv, _ := strings.Cut(c.Volume(), "/")
		source, rescue := "the data partition", "For rescue, activate "
		if c.Encrypted() {
			source, rescue = "the unlocked mapping", "For rescue, unlock LUKS first, then activate "
		}
		s.Advice = append(s.Advice, "Check for an existing "+vg+" group before creating anything. Use "+source+" as the physical volume.",
			"Create group "+vg+" on that PV, then a linear logical volume named "+lv+". Put "+c.FS+" on /dev/"+c.Volume()+".",
			rescue+vg+" and mount /dev/"+c.Volume()+".")
		s.Commands = append(s.Commands, []string{"pvs", "-o", "pv_name,vg_name,pv_free"}, []string{"vgs", "-o", "vg_name,vg_size,vg_free,vg_extent_size"}, []string{"lvs", "-o", "lv_path,lv_size,devices"})
	}
	if c.Encrypted() {
		if c.Initramfs == "maize" {
			s.Advice = append(s.Advice, "Maize uses the outer LUKS UUID for --device. The filesystem UUID belongs in fstab.")
		} else {
			s.Advice = append(s.Advice, "Use the outer UUID for --luks-uuid and the inner filesystem UUID for --device and fstab.")
		}
	}
}
