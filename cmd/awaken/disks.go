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

	"github.com/airencracken/gentooling/storage"
)

const diskUsage = `awaken disks [--disk /dev/NAME [--probe]] [--json | --tui]

Review whole disks, partitions, active mappings, mountpoints and swap.
By default only metadata is read. Cached signatures can be missing or stale.
--probe reads the selected disk and its partitions read-only, up to 72 KiB
each. Empty samples cannot rule out existing data.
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
	Samples  map[string]diskSample `json:"samples,omitempty"`
	Path     string                `json:"path"`
	Layers   []storage.Layer       `json:"layers"`
	Blockers []string              `json:"blockers"`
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
	}
	return r, err
}

// Device labels and mount paths can originate on removable media.
func safe(value string) string {
	q := strconv.QuoteToASCII(value)
	return q[1 : len(q)-1]
}
func diskSize(bytes uint64) string {
	if bytes < 1<<30 {
		return fmt.Sprintf("%.1f MiB", float64(bytes)/(1<<20))
	}
	return fmt.Sprintf("%.2f GiB", float64(bytes)/(1<<30))
}

func (v diskView) text() string {
	var s strings.Builder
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
	if len(v.Blockers) > 0 {
		s.WriteString("  Keep intact. Whole-disk planning blocked.\n")
	} else {
		s.WriteString("  Contents unverified. Check for existing data and backups independently.\n")
	}
	return s.String()
}

func (r diskReport) text() string {
	var s strings.Builder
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
	if f.NArg() != 0 || *probe && *selected == "" || *js && *ui {
		f.Usage()
		return 2
	}
	r, err := scanDisks(ctx, *selected, *probe)
	if err != nil {
		if *js {
			_ = json.NewEncoder(out).Encode(map[string]string{"schema": "awaken.disks-error/v1", "error": err.Error()})
		}
	} else if *js {
		err = json.NewEncoder(out).Encode(r)
	} else if *ui {
		err = interactiveDisks(ctx, r, *selected, *probe, out)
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
