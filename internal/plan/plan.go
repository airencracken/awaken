// SPDX-License-Identifier: GPL-3.0-only
package plan

import "context"

type Options struct {
	Target string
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
	Blocked  bool      `json:"blocked"`
	Findings []Finding `json:"findings"`
}

func (r *Report) add(code, level, advice string) {
	r.Findings = append(r.Findings, Finding{code, level, advice})
	r.Blocked = r.Blocked || level == "block"
}

// Review checks a destination without extracting files or authorizing changes.
func Review(ctx context.Context, o Options) (Report, error) {
	t, err := inspectTarget(o.Target)
	if err != nil {
		return Report{}, err
	}
	r := Report{Schema: "awaken.plan/v1", ReadOnly: true, Target: t, Findings: []Finding{}}
	r.checkTarget()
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
