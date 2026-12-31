// SPDX-License-Identifier: GPL-3.0-only
package plan

import "slices"

// KernelTools contains operator-invoked commands. Keep paths as distinct
// arguments, including when a configuration came from removable media.
type KernelTools struct {
	Watch  []string `json:"watch_argv"`
	Review []string `json:"review_argv"`
	Trim   []string `json:"unobserved_argv,omitempty"`
	Edit   []string `json:"edit_argv,omitempty"`
}

func (p *FirstBoot) kernelTools() {
	c := p.Choices
	tree := c.Tree
	if tree == "" {
		tree = "/usr/src/linux"
	}
	t := KernelTools{Watch: []string{"awaken", "kernel", "watch"}, Review: []string{"awaken", "kernel", "--kernel-tree", tree}}
	if c.Tree != "" {
		t.Watch = append(t.Watch, "--kernel-tree", c.Tree)
	}
	if c.ReferenceModules != "" {
		t.Watch = append(t.Watch, "--reference-modules", c.ReferenceModules)
	}
	// Watch can use another kernel's aliases before sources exist.
	if p.Config != "" {
		t.Review = append(t.Review, "--config", p.Config)
	}
	if c.Kernel == "custom" {
		t.Trim = append(slices.Clone(t.Review), "--unobserved")
		if c.WatchLog != "" {
			t.Trim = append(t.Trim, "--watch-log", c.WatchLog)
		}
		t.Edit = append(slices.Clone(t.Review), "--live")
		if c.Fragment != "" {
			t.Edit = append(t.Edit, "--output", c.Fragment)
		}
		// Suggest fixes only for explicit, required settings. Unknown options
		// may not even exist in the chosen Kconfig. Leave policy to the user.
		for _, check := range p.Checks {
			if check.Status == "block" && check.Value == "n" {
				t.Edit = append(t.Edit, "--set", check.Symbol+"=y")
			}
		}
	}
	p.Tools = t
}
