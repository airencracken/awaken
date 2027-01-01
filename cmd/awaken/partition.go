// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/airencracken/awaken/internal/plan"
	"github.com/airencracken/gentooling/storage"
)

const partitionUsage = `awaken partition --disk-size SIZE [--table gpt|mbr] [--sector-size 512|4096]
  [--loader grub-efi|grub-bios|extlinux [--storage plain|luks|lvm|luks-lvm]]
  [--edit OP ...] [--output NEW.raw] [--json | --tui]

Start blank, or seed the draft from the guide with --loader (default storage
luks-lvm). Sizes and optional starts are whole MiB, GiB, or TiB. Use rest
to fill a gap. Leave 1 MiB at each end. Edits are applied in order.

  add:TYPE:SIZE[:START]    first fitting gap or an exact start
  resize:N:SIZE            keep partition N's start
  type:N:TYPE              linux, lvm, swap, efi, or GPT-only luks and bios
  boot:N                   toggle active (MBR) or legacy BIOS (GPT)
  delete:N                 preserve other partition numbers
  undo | redo              step through the draft

  awaken partition --disk-size 8GiB --table mbr --loader extlinux
  awaken partition --disk-size 8GiB --edit add:efi:512MiB --edit add:linux:rest

Preview only unless --output names a new raw file. The image contains only
partition metadata. No filesystem, encryption, LVM, or boot code is created.
`

type partitionDraft struct {
	history []storage.PartitionTable
	edits   []string
	at      int
	output  string
}

func (d *partitionDraft) table() storage.PartitionTable { return d.history[d.at] }

type partType struct{ name, gpt, mbr string }

var partTypes = []partType{
	{"linux", "0fc63daf-8483-4772-8e79-3d69d8477de4", "0x83"},
	{"lvm", "e6d6d379-f507-44c2-a23c-238f2a3df928", "0x8e"},
	{"swap", "0657fd6d-a4ab-43c4-84e5-0933c84b4f4f", "0x82"},
	{"efi", "c12a7328-f81f-11d2-ba4b-00a0c93ec93b", "0xef"},
	{"luks", "ca7d7ccb-63ed-4c53-861c-1742536059cc", ""},
	{"bios", "21686148-6449-6e6f-744e-656564454649", ""},
}

func typeCode(format, name string) (string, error) {
	for _, k := range partTypes {
		if name != k.name {
			continue
		}
		if format == "gpt" {
			return k.gpt, nil
		}
		if k.mbr != "" {
			return k.mbr, nil
		}
	}
	return "", fmt.Errorf("unknown %s type %q. Use linux, lvm, swap, efi, or GPT-only luks and bios", format, name)
}

func newDraft(disk, format, loader, stack string, sector int64) (*partitionDraft, error) {
	n, err := plan.SizeBytes(disk)
	if err != nil {
		return nil, err
	}
	if n < 3<<20 {
		return nil, errors.New("choose a disk of at least 3 MiB")
	}
	var parts []storage.Partition
	if sector != 512 && sector != 4096 {
		return nil, errors.New("use 512 or 4096 byte sectors")
	}
	if loader != "" {
		c := plan.Choices{Loader: loader, Storage: stack, Table: format, Kernel: "binary", FS: "ext4", Session: "console"}
		layout, err := c.Layout(disk, "auto")
		if err != nil {
			return nil, err
		}
		unit := uint64(1 << 20 / sector)
		for i, p := range layout.Partitions {
			kind := p.Type
			if format == "gpt" {
				name := map[string]string{"bios-boot": "bios", "efi-system": "efi", "linux-filesystem": "linux", "linux-lvm": "lvm", "linux-luks": "luks"}[kind]
				kind, err = typeCode(format, name)
				if err != nil {
					return nil, err
				}
			}
			parts = append(parts, storage.Partition{Number: i + 1, Type: kind, First: uint64(p.Start) * unit, Last: uint64(p.Start+p.Size)*unit - 1, Active: p.Active, LegacyBIOS: p.LegacyBIOS})
		}
	}
	t, err := storage.NewPartitionTable(format, n, sector, parts)
	if err != nil {
		return nil, err
	}
	return &partitionDraft{history: []storage.PartitionTable{t}, edits: []string{}}, nil
}

func extent(s string, sector int64) (uint64, error) {
	n, err := plan.SizeBytes(s)
	if err != nil || n%(1<<20) != 0 {
		return 0, errors.New("choose a whole MiB size such as 512MiB or 2GiB")
	}
	return uint64(n / sector), nil
}

// Preserve the exact disk size for decimal capacities. Only the partition
// budget rounds down, just like the guide.
func draftEnd(t storage.PartitionTable) uint64 {
	unit := uint64(1 << 20 / t.SectorSize)
	return (t.Sectors/unit - 1) * unit
}

// Use an exclusive upper bound here. The inspector reports inclusive LBAs.
func gapBounds(t storage.PartitionTable, g storage.SectorRange) (uint64, uint64) {
	unit := uint64(1 << 20 / t.SectorSize)
	return max(unit, g.First), min(draftEnd(t), g.Last+1)
}

func addPart(t storage.PartitionTable, fields []string) (storage.Partition, error) {
	var p storage.Partition
	kind, err := typeCode(t.Format, fields[1])
	if err != nil {
		return p, err
	}
	var start, size uint64
	if len(fields) == 4 {
		if start, err = extent(fields[3], t.SectorSize); err != nil {
			return p, err
		}
	}
	if fields[2] != "rest" {
		if size, err = extent(fields[2], t.SectorSize); err != nil {
			return p, err
		}
	}
	p.Number = 1
	for _, old := range t.Partitions {
		if old.Number == p.Number {
			p.Number++
		}
	}
	for _, g := range t.Gaps {
		first, end := gapBounds(t, g)
		if start != 0 {
			if start < first || start >= end {
				continue
			}
			first = start
		}
		if end <= first || size > end-first {
			continue
		}
		if size == 0 {
			size = end - first
		}
		p.First, p.Last, p.Type = first, first+size-1, kind
		return p, nil
	}
	return p, errors.New("no matching gap has enough space. Keep 1 MiB at each end")
}

func (d *partitionDraft) apply(op string) error {
	switch op {
	case "undo":
		if d.at == 0 {
			return errors.New("nothing to undo")
		}
		d.at--
		return nil
	case "redo":
		if d.at == len(d.history)-1 {
			return errors.New("nothing to redo")
		}
		d.at++
		return nil
	}
	if d.at >= 512 {
		return errors.New("draft limit reached (512 edits)")
	}
	t := d.table()
	parts := slices.Clone(t.Partitions)
	a := strings.Split(op, ":")
	if a[0] == "add" && (len(a) == 3 || len(a) == 4) {
		p, err := addPart(t, a)
		if err != nil {
			return err
		}
		parts = append(parts, p)
	} else {
		if len(a) < 2 {
			return errors.New("expected an edit such as add:linux:1GiB or delete:2")
		}
		n, err := strconv.Atoi(a[1])
		if err != nil {
			return errors.New("expected a partition number")
		}
		i := slices.IndexFunc(parts, func(p storage.Partition) bool { return p.Number == n })
		if i < 0 {
			return fmt.Errorf("partition %d does not exist", n)
		}
		switch {
		case a[0] == "delete" && len(a) == 2:
			parts = slices.Delete(parts, i, i+1)
		case a[0] == "type" && len(a) == 3:
			parts[i].Type, err = typeCode(t.Format, a[2])
			if err != nil {
				return err
			}
		case a[0] == "boot" && len(a) == 2:
			on := !(parts[i].Active || parts[i].LegacyBIOS)
			for j := range parts {
				parts[j].Active = j == i && on && t.Format == "mbr"
				parts[j].LegacyBIOS = j == i && on && t.Format == "gpt"
			}
		case a[0] == "resize" && len(a) == 3:
			end := draftEnd(t)
			for _, p := range parts {
				if p.First > parts[i].First {
					end = min(end, p.First)
				}
			}
			if a[2] != "rest" {
				size, err := extent(a[2], t.SectorSize)
				if err != nil {
					return err
				}
				if size > end-parts[i].First {
					return errors.New("resize would cross another partition or the reserved end")
				}
				end = parts[i].First + size
			}
			parts[i].Last = end - 1
		default:
			return errors.New("invalid edit. See awaken partition --help")
		}
	}
	next, err := storage.NewPartitionTable(t.Format, int64(t.Sectors)*t.SectorSize, t.SectorSize, parts)
	if err != nil {
		return err
	}
	d.history = append(d.history[:d.at+1], next)
	d.edits = append(d.edits[:d.at], op)
	d.at++
	return nil
}

// Display only the portion of each gap available to this editor.
func draftRows(t storage.PartitionTable) []storage.Partition {
	rows := tableRows(&t)
	result := rows[:0]
	for _, p := range rows {
		if p.Number == 0 {
			start, end := gapBounds(t, storage.SectorRange{First: p.First, Last: p.Last})
			if start >= end {
				continue
			}
			p.First, p.Last = start, end-1
		}
		result = append(result, p)
	}
	return result
}

func draftText(t storage.PartitionTable) string {
	var b strings.Builder
	fmt.Fprintln(&b, tableHeader(&t, false))
	for _, p := range draftRows(t) {
		fmt.Fprintln(&b, tableRow(p, t.SectorSize, false))
	}
	b.WriteString("At least 1 MiB reserved at each end.\n")
	return b.String()
}

type partitionReport struct {
	Replay  []string               `json:"preview_argv"`
	Schema  string                 `json:"schema"`
	Table   storage.PartitionTable `json:"partition_table"`
	Edits   []string               `json:"edits"`
	Created string                 `json:"created,omitempty"`
	Notice  string                 `json:"notice"`
}

func partition(ctx context.Context, args []string, out, diag io.Writer) int {
	f := flag.NewFlagSet("partition", flag.ContinueOnError)
	f.SetOutput(diag)
	f.Usage = func() { fmt.Fprint(diag, partitionUsage) }
	disk := f.String("disk-size", "", "image size")
	format := f.String("table", "gpt", "partition table")
	sector := f.Int64("sector-size", 512, "sector bytes")
	loader := f.String("loader", "", "guide template")
	stack := f.String("storage", "luks-lvm", "template data partition")
	output := f.String("output", "", "new raw image")
	ui := f.Bool("tui", false, "interactive draft")
	js := f.Bool("json", false, "machine output")
	var edits []string
	f.Func("edit", "draft edit", func(v string) error { edits = append(edits, v); return nil })
	if err := f.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	given := map[string]bool{}
	f.Visit(func(opt *flag.Flag) { given[opt.Name] = true })
	if f.NArg() != 0 || *ui && *js || *disk == "" || *loader == "" && (given["storage"] || given["loader"]) || given["output"] && *output == "" {
		f.Usage()
		return 2
	}
	fail := func(err error) int {
		if *js {
			_ = json.NewEncoder(out).Encode(map[string]string{"schema": "awaken.partition-error/v1", "error": err.Error()})
		}
		fmt.Fprintf(diag, "awaken partition: %q\n", err.Error())
		return 1
	}
	d, err := newDraft(*disk, *format, *loader, *stack, *sector)
	if err != nil {
		return fail(err)
	}
	d.output = *output
	for i, op := range edits {
		if err := d.apply(op); err != nil {
			return fail(fmt.Errorf("edit %d (%q): %w", i+1, op, err))
		}
	}
	if *ui {
		ok, err := interactivePartition(ctx, d, out)
		if err != nil {
			return fail(err)
		}
		if !ok {
			fmt.Fprintln(out, "Cancelled. No image created.")
			return 0
		}
	}
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	r := partitionReport{Schema: "awaken.partition/v1", Table: d.table(), Edits: d.edits[:d.at], Notice: "Partition metadata only. No filesystems, encryption, LVM, or boot code."}
	r.Replay = []string{"awaken", "partition", "--disk-size", *disk, "--table", *format, "--sector-size", strconv.FormatInt(*sector, 10)}
	if *loader != "" {
		r.Replay = append(r.Replay, "--loader", *loader, "--storage", *stack)
	}
	for _, op := range r.Edits {
		r.Replay = append(r.Replay, "--edit", op)
	}
	if d.output != "" {
		if err := storage.CreatePartitionImage(d.output, r.Table); err != nil {
			if *ui {
				fmt.Fprintln(out, "Keep your draft with this preview command\n"+command(r.Replay))
			}
			return fail(err)
		}
		r.Created = d.output
	}
	if *js {
		err = json.NewEncoder(out).Encode(r)
	} else {
		status := "Preview only. No image created."
		if r.Created != "" {
			status = "Created " + safe(r.Created)
		}
		_, err = fmt.Fprintln(out, status+"\n"+draftText(r.Table)+r.Notice)
		if err == nil && *ui {
			_, err = fmt.Fprintln(out, "Preview this draft again\n"+command(r.Replay))
		}
	}
	if err != nil {
		return fail(err)
	}
	return 0
}
