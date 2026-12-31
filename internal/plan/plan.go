// SPDX-License-Identifier: GPL-3.0-only
package plan

import (
	"context"
	"errors"
	"fmt"
)

type Options struct {
	Target string
	Stage3 string
	Stage4 string
	SHA512 string
}

type Source struct {
	Kind          string   `json:"kind"`
	Path          string   `json:"path"`
	DigestMatched bool     `json:"digest_matched"`
	FileBytes     int64    `json:"file_bytes"`
	Packages      int      `json:"package_records"`
	World         int      `json:"world_entries"`
	Profile       string   `json:"profile,omitempty"`
	Separate      []string `json:"separate_mounts,omitempty"`
}

type Finding struct {
	Code     string `json:"code"`
	Severity string `json:"severity"`
	Advice   string `json:"advice"`
}

type Report struct {
	Schema   string    `json:"schema"`
	ReadOnly bool      `json:"read_only"`
	Target   Target    `json:"target"`
	Source   *Source   `json:"source,omitempty"`
	Blocked  bool      `json:"blocked"`
	Findings []Finding `json:"findings"`
}

func (r *Report) add(code, level, advice string) {
	r.Findings = append(r.Findings, Finding{code, level, advice})
	r.Blocked = r.Blocked || level == "block"
}

// Review checks a destination without extracting files or authorizing changes.
func Review(ctx context.Context, o Options) (Report, error) {
	if o.Stage3 != "" && o.Stage4 != "" {
		return Report{}, errors.New("choose one stage3 installation or stage4 restore")
	}
	if o.Stage3 == "" && o.Stage4 == "" && o.SHA512 != "" {
		return Report{}, errors.New("--sha512 needs --stage3 or --stage4")
	}
	t, err := inspectTarget(o.Target)
	if err != nil {
		return Report{}, err
	}
	r := Report{Schema: "awaken.plan/v1", ReadOnly: true, Target: t, Findings: []Finding{}}
	r.checkTarget()
	if o.Stage3 != "" || o.Stage4 != "" {
		if err := r.inspectSource(ctx, o); err != nil {
			return Report{}, err
		}
		r.compare()
	}
	if err := ctx.Err(); err != nil {
		return Report{}, err
	}
	return r, nil
}

func (r *Report) checkTarget() {
	t := r.Target
	if t.Mount == nil {
		r.add("unmounted", "block", "This directory is not a mount point. Check the destination disk before mounting the intended root here.")
	} else {
		if t.Mount.ReadOnly {
			r.add("read_only", "block", "The destination is read-only. Confirm its identity and why writes are disabled.")
		}
		if t.Available == 0 {
			r.add("no_space", "block", "No available space reported. Check quotas and filesystem capacity.")
		}
	}
	if t.Occupied {
		r.add("occupied", "block", "This directory already contains files. Check for an existing installation or select an empty destination. Preserve existing data.")
	}
	if len(t.Nested) > 0 {
		r.add("nested", "block", "Review the nested mounts before restoring. An archive could write into a separate filesystem.")
	}
}

func (r *Report) compare() {
	s := r.Source
	if !s.DigestMatched {
		r.add("unverified", "block", "Obtain the SHA-512 from a trusted source and repeat the plan with --sha512.")
	}
	if r.Target.Mount != nil && uint64(s.FileBytes) > r.Target.Available {
		r.add("capacity", "block", fmt.Sprintf("Archived files exceed available space by %d bytes. Check separate volumes, snapshots, and free space.", uint64(s.FileBytes)-r.Target.Available))
	}
	if s.Kind == "stage4" {
		r.add("restore", "review", "Compare the saved profile, world selections, machine identity, and boot entries with the intended host.")
	} else {
		r.add("install", "review", "Choose a profile and package set for the new system. Plan the kernel, initramfs, and boot entry before rebooting.")
	}
}
