// SPDX-License-Identifier: GPL-3.0-only
package plan

import "slices"

// KernelTools contains operator-invoked commands. Keep paths as distinct
// arguments, including when a configuration came from removable media.
type KernelTools struct {
	Watch   []string `json:"watch_argv"`
	Review  []string `json:"review_argv"`
	Trim    []string `json:"unobserved_argv,omitempty"`
	Stage   []string `json:"stage_template_argv,omitempty"`
	Install []string `json:"install_template_argv,omitempty"`
	Guided  []string `json:"guided_install_template_argv,omitempty"`
	Edit    []string `json:"edit_argv,omitempty"`
}

func (p *FirstBoot) kernelTools(crypt, lvm bool) {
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
			if check.Status == "block" && (check.Value == "n" || check.Value == "m") {
				t.Edit = append(t.Edit, "--set", check.Symbol+"=y")
			}
		}
	}
	if c.Loader == "grub-efi" {
		t.Stage = []string{"awaken", "kernel", "stage", "--output", "NEW_DIR", "--fs", c.FS}
		if c.Kernel == "custom" {
			config := p.Config
			if config == "" {
				config = "FULL_CONFIG"
			}
			t.Stage = append(t.Stage, "--initramfs", c.Initramfs, "--kernel-tree", tree, "--config", config, "--require-built-in", "EFI_PARTITION")
			if c.Initramfs == "maize" {
				t.Stage = append(t.Stage, "--busybox", "STATIC_BUSYBOX")
				device := "UUID=FILESYSTEM_UUID"
				if crypt {
					device = "UUID=LUKS_UUID"
					t.Stage = append(t.Stage, "--cryptsetup", "STATIC_CRYPTSETUP")
				} else if lvm {
					device = "/dev/PV_PARTITION"
				}
				if lvm {
					t.Stage = append(t.Stage, "--lvm", "STATIC_LVM")
				}
				t.Stage = append(t.Stage, "--device", device)
			}
			if c.Fragment != "" {
				t.Stage = append(t.Stage, "--fragment", c.Fragment)
			}
		} else {
			t.Stage = append(t.Stage, "--binary-root", "/mnt/gentoo", "--release", "RELEASE")
		}
		if c.Initramfs != "maize" {
			t.Stage = append(t.Stage, "--device", "UUID=FILESYSTEM_UUID")
			if crypt {
				t.Stage = append(t.Stage, "--luks-uuid", "LUKS_UUID")
			}
		}
		if lvm {
			t.Stage = append(t.Stage, "--lv", c.Volume())
		}
		t.Install = []string{"awaken", "kernel", "install", "--from", "NEW_DIR", "--target", "/mnt/gentoo"}
		t.Guided = []string{"awaken", "install", "--from", "NEW_DIR", "--target", "/mnt/gentoo",
			"--hostname", "HOSTNAME", "--user", "LOGIN", "--network", "offline", "--console-passwords"}
		if c.Init == "systemd" {
			t.Guided = append(t.Guided, "--init", c.Init)
		}
	}
	p.Tools = t
}
