// SPDX-License-Identifier: GPL-3.0-only
package stage

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Both external generators can include modules needed before switching root.
func earlyDrivers(o Options, values map[string]string) ([]string, error) {
	builtins := []string{"BINFMT_ELF", "BINFMT_SCRIPT", "DEVTMPFS", "PROC_FS", "SYSFS", "TMPFS"}
	for _, symbol := range append(builtins, o.Require...) {
		key := "CONFIG_" + strings.TrimPrefix(symbol, "CONFIG_")
		if values[key] != "y" {
			return nil, fmt.Errorf("early boot requires %s built in", key)
		}
	}
	required := [][2]string{{strings.ToUpper(o.FS) + "_FS", o.FS}}
	if o.LUKSUUID != "" || o.LV != "" {
		required = append(required, [2]string{"BLK_DEV_DM", "dm_mod"})
	}
	if o.LUKSUUID != "" {
		required = append(required, [2]string{"DM_CRYPT", "dm_crypt"})
	}
	var drivers []string
	for _, pair := range required {
		key := "CONFIG_" + pair[0]
		switch values[key] {
		case "y":
		case "m":
			if values["CONFIG_MODULES"] != "y" {
				return nil, fmt.Errorf("%s needs CONFIG_MODULES", key)
			}
			drivers = append(drivers, pair[1])
		default:
			return nil, fmt.Errorf("enable %s for the selected root", key)
		}
	}
	return drivers, nil
}

func dracutOptions(o Options, values map[string]string) ([]string, error) {
	drivers, err := earlyDrivers(o, values)
	if err != nil {
		return nil, err
	}
	args := []string{"--no-hostonly", "--no-hostonly-cmdline", "--no-uefi"}
	if values["CONFIG_RD_GZIP"] == "y" {
		args = append(args, "--gzip")
	} else {
		args = append(args, "--no-compress")
	}
	if o.LUKSUUID != "" {
		args = append(args, "--add", "crypt")
	}
	if o.LV != "" {
		args = append(args, "--add", "lvm")
	}
	if len(drivers) > 0 {
		args = append(args, "--add-drivers", strings.Join(drivers, " "))
	}
	return args, nil
}

func dracut(ctx context.Context, o Options, dir, root, boot, release string, log io.Writer, run runner) (string, error) {
	values, err := resolved(dir, nil)
	if err != nil {
		return "", err
	}
	args, err := dracutOptions(o, values)
	if err != nil {
		return "", err
	}
	// Build for the selected kernel, even if the installer runs that same
	// release. Never fall back to /lib/modules or the installer's root config.
	conf := filepath.Join(dir, "awaken-dracut.conf.d")
	if err := os.Mkdir(conf, 0700); err != nil {
		return "", err
	}
	args = append(args, "--conf", "/dev/null", "--confdir", conf, "--tmpdir", dir, "--kver", release)
	if values["CONFIG_MODULES"] == "y" {
		args = append(args, "--kmoddir", filepath.Join(root, "lib/modules", release))
	} else {
		args = append(args, "--no-kernel")
	}
	image := filepath.Join(boot, "initramfs")
	if err := run(ctx, dir, log, "dracut", append(args, image)...); err != nil {
		return "", err
	}
	if err := nonempty(image); err != nil {
		return "", err
	}
	return externalEntry(o, boot), nil
}
