// SPDX-License-Identifier: GPL-3.0-only
// Package stage builds a new boot tree without invoking make install or host
// boot hooks. Inputs, compiler, source tree and tools must be trusted.
package stage

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/airencracken/awaken/internal/plan"
)

type Options struct {
	Initramfs                                                 string
	BinaryRoot, Release, LUKSUUID                             string
	Tree, Config, Fragment, Output, GenkernelCache            string
	Jobs                                                      int
	Device, FS, BusyBox, Cryptsetup, LVM, LV, Subvol, GrubDir string
	Serial                                                    bool
	Require                                                   []string
}

type runner func(ctx context.Context, dir string, out io.Writer, name string, args ...string) error

func execute(ctx context.Context, dir string, out io.Writer, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Stdout, cmd.Stderr = out, out
	// Do not inherit make command overrides, installation destinations or
	// variables from a previous cross build.
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "LC_ALL=C", "HOME=" + dir, "TMPDIR=" + dir}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

var (
	setting     = regexp.MustCompile(`^(?:# )?(CONFIG_[a-zA-Z0-9_]+)(?:=(.*)| is not set)$`)
	releaseName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._+-]{0,63}$`)
	// Kbuild expands these paths through make and a shell.
	buildPath = regexp.MustCompile(`^/[a-zA-Z0-9_./+-]+$`)
)

func settings(data []byte, fragment bool) (map[string]string, error) {
	values := map[string]string{}
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		m := setting.FindStringSubmatch(line)
		if m == nil {
			if strings.HasPrefix(line, "#") && !strings.HasPrefix(line, "# CONFIG_") {
				continue
			}
			return nil, fmt.Errorf("invalid config line %d", i+1)
		}
		v := m[2]
		if strings.HasPrefix(line, "# CONFIG_") {
			if !strings.HasSuffix(line, " is not set") {
				return nil, fmt.Errorf("invalid config comment on line %d", i+1)
			}
			v = "n"
		} else if !strings.Contains(line, "=") {
			return nil, fmt.Errorf("invalid config line %d", i+1)
		}
		if fragment && !slices.Contains([]string{"y", "m", "n"}, v) {
			return nil, fmt.Errorf("expected y, m, or n for %s", m[1])
		}
		if _, ok := values[m[1]]; ok {
			return nil, fmt.Errorf("duplicate %s", m[1])
		}
		values[m[1]] = v
	}
	if len(values) == 0 {
		return nil, fmt.Errorf("no kernel settings")
	}
	return values, nil
}

func prepare(o Options, dir string) (map[string]string, error) {
	data, err := plan.ConfigBytes(o.Config)
	if err != nil {
		return nil, err
	}
	if _, err := settings(data, false); err != nil {
		return nil, err
	}
	var edits map[string]string
	if o.Fragment != "" {
		fragment, err := plan.ConfigBytes(o.Fragment)
		if err != nil {
			return nil, err
		}
		edits, err = settings(fragment, true)
		if err != nil {
			return nil, err
		}
		var b strings.Builder
		for _, line := range strings.Split(string(data), "\n") {
			if m := setting.FindStringSubmatch(strings.TrimSpace(line)); m != nil && edits[m[1]] != "" {
				continue
			}
			b.WriteString(line + "\n")
		}
		b.Write(fragment)
		b.WriteByte('\n')
		data = []byte(b.String())
	}
	return edits, os.WriteFile(filepath.Join(dir, ".config"), data, 0600)
}

func resolved(dir string, edits map[string]string) (map[string]string, error) {
	data, err := plan.ConfigBytes(filepath.Join(dir, ".config"))
	if err != nil {
		return nil, err
	}
	values, err := settings(data, false)
	if err != nil {
		return nil, err
	}
	for key, want := range edits {
		if values[key] != want {
			return nil, fmt.Errorf("Kconfig did not retain %s=%s (resolved %q)", key, want, values[key])
		}
	}
	if values["CONFIG_X86_64"] != "y" || values["CONFIG_EFI"] != "y" || values["CONFIG_BLK_DEV_INITRD"] != "y" {
		return nil, fmt.Errorf("this boot path requires built-in X86_64, EFI, and BLK_DEV_INITRD")
	}
	return values, nil
}

func build(ctx context.Context, o Options, dir, root string, log io.Writer, run runner, preflight func(string) error) (string, error) {
	if !buildPath.MatchString(o.Tree) || !buildPath.MatchString(dir) || !buildPath.MatchString(root) {
		return "", fmt.Errorf("Kbuild needs absolute paths without spaces or shell metacharacters")
	}
	if o.Jobs < 1 || o.Jobs > 1024 {
		return "", fmt.Errorf("jobs must be between 1 and 1024")
	}
	edits, err := prepare(o, dir)
	if err != nil {
		return "", err
	}
	makeTarget := func(args ...string) error {
		fmt.Fprintln(log, "Building", strings.Join(args, " "))
		return run(ctx, dir, log, "make", append([]string{"-C", o.Tree, "O=" + dir, "-j" + strconv.Itoa(o.Jobs)}, args...)...)
	}
	if err := makeTarget("olddefconfig"); err != nil {
		return "", err
	}
	values, err := resolved(dir, edits)
	if err != nil {
		return "", err
	}
	if err := preflight(filepath.Join(dir, ".config")); err != nil {
		return "", err
	}
	targets := []string{"bzImage"}
	if values["CONFIG_MODULES"] == "y" {
		targets = append(targets, "modules")
	}
	if err := makeTarget(targets...); err != nil {
		return "", err
	}
	if _, err := resolved(dir, edits); err != nil {
		return "", err
	}
	release, err := os.ReadFile(filepath.Join(dir, "include/config/kernel.release"))
	if err != nil {
		return "", err
	}
	rel := strings.TrimSpace(string(release))
	if !releaseName.MatchString(rel) {
		return "", fmt.Errorf("invalid kernel release %q", rel)
	}
	if values["CONFIG_MODULES"] == "y" {
		if err := makeTarget("modules_install", "INSTALL_MOD_PATH="+root, "DEPMOD=true"); err != nil {
			return "", err
		}
		mod := filepath.Join(root, "lib/modules", rel)
		for _, name := range []string{"build", "source"} {
			file := filepath.Join(mod, name)
			if st, err := os.Lstat(file); err == nil && st.Mode()&os.ModeSymlink != 0 {
				if err := os.Remove(file); err != nil {
					return "", err
				}
			}
		}
		if err := run(ctx, dir, log, "depmod", "-b", root, rel); err != nil {
			return "", err
		}
		if _, err := os.Stat(filepath.Join(mod, "modules.dep")); err != nil {
			return "", err
		}
	}
	return rel, nil
}
