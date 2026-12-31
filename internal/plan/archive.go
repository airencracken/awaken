// SPDX-License-Identifier: GPL-3.0-only
package plan

import (
	"context"

	"github.com/airencracken/gentooling/stage"
)

func (r *Report) inspectSource(ctx context.Context, o Options) error {
	s := &Source{Kind: "stage3", Path: o.Stage3, DigestMatched: o.SHA512 != ""}
	if o.Stage4 != "" {
		s.Kind = "stage4"
		s.Path = o.Stage4
	}
	inv, err := stage.InspectFile(ctx, s.Path, o.SHA512)
	if err != nil {
		return err
	}
	s.FileBytes, s.Packages, s.World, s.Profile = inv.FileBytes, inv.PackageRecords, inv.WorldEntries, inv.Profile
	r.Source = s
	for _, f := range inv.Findings {
		r.add(f.Code, f.Severity, f.Advice)
	}
	for _, m := range inv.Mounts {
		if m.NoArchivedChildren {
			s.Separate = append(s.Separate, m.Path)
		}
		if m.Path == "/" && r.Target.Mount != nil && m.Filesystem != "auto" && m.Filesystem != r.Target.Mount.Filesystem {
			r.add("filesystem_change", "review", "The archived root filesystem differs from the destination. Check fstab and the kernel drivers.")
		}
	}
	return nil
}
