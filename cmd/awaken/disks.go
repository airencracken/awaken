// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/airencracken/gentooling/storage"
)

const diskUsage = `awaken disks [--disk /dev/NAME [--probe]] [--json | --tui]

awaken disks --image FILE [--sector-size 512|4096] [--json | --tui]

Review whole disks, partitions, active mappings, mountpoints and swap.
By default only metadata is read. Cached signatures can be missing or stale.
--probe samples up to 72 KiB per disk and direct partition. It also checks
GPT or MBR metadata. Empty samples cannot rule out existing data.
--image checks a raw disk image offline. Logical sectors default to 512 bytes.
Use guide --disk /dev/NAME for a capacity estimate on an unused disk.
`

type diskReport struct {
	Schema   string     `json:"schema"`
	Disks    []diskView `json:"disks"`
	Warnings []string   `json:"warnings"`
}
type diskSample struct {
	Nonzero bool     `json:"nonzero"`
	Formats []string `json:"formats"`
}

type diskView struct {
	Table    *storage.PartitionTable `json:"partition_table,omitempty"`
	Image    bool                    `json:"image,omitempty"`
	Samples  map[string]diskSample   `json:"samples,omitempty"`
	Path     string                  `json:"path"`
	Layers   []storage.Layer         `json:"layers"`
	Blockers []string                `json:"blockers"`
}

func reviewDisks(inv storage.Inventory, selected string) (diskReport, error) {
	r := diskReport{Schema: "awaken.disks/v1", Warnings: inv.Warnings, Disks: []diskView{}}
	for _, d := range inv.Blocks {
		if d.Kind != "disk" || !d.DeviceBacked {
			continue
		}
		path := "/dev/" + d.Name
		if selected != "" && selected != path {
			continue
		}
		v := diskView{Path: path, Layers: inv.Consumers(d.Device), Blockers: []string{}}
		if d.ReadOnly {
			v.Blockers = append(v.Blockers, "The disk is read-only.")
		}
		if d.Bytes == 0 {
			v.Blockers = append(v.Blockers, "The device reports no capacity.")
		}
		if d.Table != "" || d.Signature != "" || len(v.Layers) > 1 {
			v.Blockers = append(v.Blockers, "Existing storage detected. Preserve these devices and inspect their contents.")
		}
		for _, b := range v.Layers {
			for _, m := range b.Mounts {
				v.Blockers = append(v.Blockers, fmt.Sprintf("/dev/%s is mounted at %q.", safe(b.Name), m.Path))
			}
			if b.Swap {
				v.Blockers = append(v.Blockers, "/dev/"+safe(b.Name)+" is active swap.")
			}
		}
		r.Disks = append(r.Disks, v)
	}
	if selected != "" && len(r.Disks) == 0 {
		return r, fmt.Errorf("no whole disk named %q. Choose an exact path shown by awaken disks", selected)
	}
	slices.SortFunc(r.Disks, func(a, b diskView) int { return strings.Compare(a.Path, b.Path) })
	return r, nil
}

func probeDisk(r *diskReport, read func(string, *storage.Block) (storage.ProbeResult, error)) error {
	if len(r.Disks) != 1 || len(r.Disks[0].Layers) == 0 {
		return errors.New("select one whole disk to probe")
	}
	v := &r.Disks[0]
	v.Samples = map[string]diskSample{}
	for i, layer := range v.Layers {
		if i != 0 && (layer.Depth != 1 || layer.Kind != "partition") {
			continue
		}
		p, err := read(layer.Device, &layer.Block)
		if err != nil {
			return fmt.Errorf("cannot probe /dev/%s: %w", safe(layer.Name), err)
		}
		s := diskSample{Nonzero: p.Nonzero, Formats: []string{}}
		for _, sig := range p.Signatures {
			s.Formats = append(s.Formats, sig.Type)
		}
		v.Samples[layer.Device] = s
		if p.Nonzero || len(s.Formats) > 0 {
			v.Blockers = append(v.Blockers, "Found data on /dev/"+safe(layer.Name)+". Preserve this device.")
		}
	}
	return nil
}

type diskQuery struct {
	path, image string
	sector      int64
	probe       bool
}

func (q diskQuery) scan(ctx context.Context) (diskReport, error) {
	if q.image == "" {
		return scanDisks(ctx, q.path, q.probe)
	}
	fi, err := os.Lstat(q.image)
	if err != nil {
		return diskReport{}, err
	}
	if !fi.Mode().IsRegular() {
		return diskReport{}, errors.New("choose a regular raw image file")
	}
	f, err := os.OpenFile(q.image, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_NOCTTY, 0)
	if err != nil {
		return diskReport{}, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !os.SameFile(st, fi) || st.Size() != fi.Size() {
		return diskReport{}, errors.New("image changed before inspection")
	}
	table, err := storage.ReadPartitionTable(f, st.Size(), q.sector)
	if err != nil {
		return diskReport{}, err
	}
	v := diskView{Path: q.image, Image: true, Table: &table, Layers: []storage.Layer{}, Blockers: []string{}}
	return diskReport{Schema: "awaken.disks/v1", Disks: []diskView{v}, Warnings: []string{}}, nil
}

func scanDisks(ctx context.Context, selected string, probe bool) (diskReport, error) {
	inv, err := storage.Live(ctx)
	if err != nil {
		return diskReport{}, err
	}
	r, err := reviewDisks(inv, selected)
	if err == nil && probe {
		if selected == "" {
			return diskReport{}, errors.New("--probe needs --disk /dev/NAME")
		}
		if err = probeDisk(&r, storage.ProbeDevice); err != nil {
			return diskReport{}, err
		}
		v := &r.Disks[0]
		s := v.Samples[v.Layers[0].Device]
		if slices.Contains(s.Formats, "gpt") || slices.Contains(s.Formats, "mbr") {
			table, err := storage.ReadDeviceTable(v.Layers[0].Block)
			if err != nil {
				return diskReport{}, fmt.Errorf("cannot verify the partition table on %s: %w. Keep the disk intact", safe(selected), err)
			}
			v.Table = &table
		}
	}
	return r, err
}

// Device labels and mount paths can originate on removable media.
func safe(value string) string {
	q := strconv.QuoteToASCII(value)
	return q[1 : len(q)-1]
}
func diskSize(bytes uint64) string {
	if bytes < 1<<20 {
		return fmt.Sprintf("%.1f KiB", float64(bytes)/1024)
	}
	if bytes < 1<<30 {
		return fmt.Sprintf("%.1f MiB", float64(bytes)/(1<<20))
	}
	return fmt.Sprintf("%.2f GiB", float64(bytes)/(1<<30))
}

// A zero partition number represents a top-level gap.
func tableRows(t *storage.PartitionTable) []storage.Partition {
	rows := slices.Clone(t.Partitions)
	for _, g := range t.Gaps {
		rows = append(rows, storage.Partition{First: g.First, Last: g.Last})
	}
	slices.SortFunc(rows, func(a, b storage.Partition) int { return cmp.Compare(a.First, b.First) })
	return rows
}

func partitionKind(p storage.Partition) string {
	if p.Number == 0 {
		if p.First == 1 {
			return "Gap (possible boot code)"
		}
		return "Gap"
	}
	kind := p.Type
	switch kind {
	case "0x83", "0fc63daf-8483-4772-8e79-3d69d8477de4":
		kind = "Linux"
	case "0x8e", "e6d6d379-f507-44c2-a23c-238f2a3df928":
		kind = "Linux LVM"
	case "0x05", "0x0f", "0x85":
		kind = "Extended container"
	case "0x82", "0657fd6d-a4ab-43c4-84e5-0933c84b4f4f":
		kind = "Linux swap"
	case "21686148-6449-6e6f-744e-656564454649":
		kind = "BIOS boot"
	case "0xef", "c12a7328-f81f-11d2-ba4b-00a0c93ec93b":
		kind = "EFI system"
	case "ca7d7ccb-63ed-4c53-861c-1742536059cc":
		kind = "Linux LUKS"
	}
	if p.Active {
		kind += "  [active]"
	}
	if p.LegacyBIOS {
		kind += "  [legacy BIOS]"
	}
	return kind
}

func tableRow(p storage.Partition, sector int64, sectors bool) string {
	number := "-"
	if p.Number != 0 {
		number = strconv.Itoa(p.Number)
	}
	count := p.Last - p.First + 1
	size := diskSize(count * uint64(sector))
	if sectors {
		size = fmt.Sprintf("%d", count)
	}
	return fmt.Sprintf("%3s  %12d  %12d  %12s  %s", number, p.First, p.Last, size, partitionKind(p))
}

func tableHeader(t *storage.PartitionTable, sectors bool) string {
	unit := "Size"
	if sectors {
		unit = "Sectors"
	}
	return fmt.Sprintf("%s  |  %s  |  %d-byte sectors\n%3s  %12s  %12s  %12s  Type / flags", strings.ToUpper(t.Format), diskSize(t.Sectors*uint64(t.SectorSize)), t.SectorSize, "#", "First LBA", "Last LBA", unit)
}

func tableText(t *storage.PartitionTable) string {
	var b strings.Builder
	fmt.Fprintln(&b, tableHeader(t, false))
	for _, p := range tableRows(t) {
		fmt.Fprintln(&b, tableRow(p, t.SectorSize, false))
	}
	if len(t.Gaps) > 0 {
		b.WriteString("Gaps can contain boot code or existing data.\n")
	}
	return b.String()
}

func (v diskView) text() string {
	var s strings.Builder
	if v.Image {
		return safe(v.Path) + "\n" + tableText(v.Table)
	}
	for i, b := range v.Layers {
		if i == 0 {
			fmt.Fprintf(&s, "%s  |  %s", safe(v.Path), diskSize(b.Bytes))
			if b.Model != "" {
				s.WriteString("  " + safe(b.Model))
			}
			if b.Removable {
				s.WriteString("  removable")
			}
			if b.Table != "" {
				s.WriteString("  " + safe(b.Table))
			}
		} else {
			label := b.Name
			if b.Mapping != "" {
				label += " (" + b.Mapping + ")"
			}
			fmt.Fprintf(&s, "%s+- %s  %s  %s", strings.Repeat("  ", min(20, b.Depth-1)), safe(label), safe(b.Kind), diskSize(b.Bytes))
		}
		if b.Kind == "partition" {
			fmt.Fprintf(&s, "  at %d MiB", b.Start>>20)
		}
		if b.ReadOnly {
			s.WriteString("  read-only")
		}
		if b.Signature != "" {
			s.WriteString("  " + safe(b.Signature))
		}
		if sample, ok := v.Samples[b.Device]; ok {
			label := strings.Join(sample.Formats, ", ")
			if label == "" {
				label = "zero samples, contents unverified"
				if sample.Nonzero {
					label = "unrecognized data"
				}
			}
			s.WriteString("  [probe: " + safe(label) + "]")
		}
		if b.Swap {
			s.WriteString("  active swap")
		}
		for _, m := range b.Mounts {
			if m.Filesystem != b.Signature {
				s.WriteString("  " + safe(m.Filesystem))
			}
			fmt.Fprintf(&s, "  -> %q", m.Path)
		}
		s.WriteByte('\n')
	}
	if v.Table != nil {
		s.WriteString(tableText(v.Table))
	}
	if len(v.Blockers) > 0 {
		s.WriteString("  Keep intact. Whole-disk planning blocked.\n")
	} else {
		s.WriteString("  Contents unverified. Check for existing data and backups independently.\n")
	}
	return s.String()
}

func (r diskReport) text() string {
	var s strings.Builder
	if len(r.Disks) == 1 && r.Disks[0].Image {
		return "Raw disk image  |  Read-only\n" + r.Disks[0].text()
	}
	s.WriteString("Storage  |  Read-only  |  Cached filesystem types may be missing or stale.\n")
	for _, w := range r.Warnings {
		fmt.Fprintln(&s, safe(w))
	}
	if len(r.Disks) == 0 {
		s.WriteString("No device-backed whole disks are visible.\n")
	}
	for _, d := range r.Disks {
		s.WriteString("\n" + d.text())
	}
	return s.String()
}

func disks(ctx context.Context, args []string, out, diag io.Writer) int {
	f := flag.NewFlagSet("disks", flag.ContinueOnError)
	f.SetOutput(diag)
	f.Usage = func() { fmt.Fprint(diag, diskUsage) }
	image := f.String("image", "", "raw disk image")
	sector := f.Int64("sector-size", 512, "logical sector size of image")
	selected := f.String("disk", "", "whole device")
	probe := f.Bool("probe", false, "read selected storage signatures")
	js := f.Bool("json", false, "JSON inventory")
	ui := f.Bool("tui", false, "interactive review")
	if err := f.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	given := map[string]bool{}
	f.Visit(func(opt *flag.Flag) { given[opt.Name] = true })
	if given["image"] && (*image == "" || given["disk"] || *probe) ||
		given["sector-size"] && (*image == "" || *sector != 512 && *sector != 4096) ||
		f.NArg() != 0 || (given["disk"] || *probe) && *selected == "" || *js && *ui {
		f.Usage()
		return 2
	}
	q := diskQuery{path: *selected, image: *image, sector: *sector, probe: *probe}
	r, err := q.scan(ctx)
	if err != nil {
		if *js {
			_ = json.NewEncoder(out).Encode(map[string]string{"schema": "awaken.disks-error/v1", "error": err.Error()})
		}
	} else if *js {
		err = json.NewEncoder(out).Encode(r)
	} else if *ui {
		err = interactiveDisks(ctx, r, q, out)
	} else {
		_, err = io.WriteString(out, r.text())
	}
	if err != nil {
		fmt.Fprintf(diag, "awaken disks: %q\n", err.Error())
		return 1
	}
	return 0
}

func blockedDisk(ctx context.Context, r diskReport, js, ui bool, out, diag io.Writer) int {
	const advice = "Existing data or disk constraints prevent a whole-disk plan. No profile saved. Use --disk-size to explore a hypothetical layout or --target to check an already prepared mount."
	var err error
	if js {
		err = json.NewEncoder(out).Encode(map[string]any{"schema": "awaken.guide-error/v1", "blocked": true, "error": advice, "disk_review": r})
	} else {
		text := r.text() + "\n" + advice + "\n"
		if ui {
			_, err = reviewAction(ctx, text, false, out)
		}
		if err == nil {
			_, err = io.WriteString(out, text)
		}
	}
	if err != nil {
		fmt.Fprintf(diag, "awaken guide: %q\n", err.Error())
	}
	return 1
}
