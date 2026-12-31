// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
)

const kernelHelp = `awaken kernel --kernel-tree DIR [--symbol TEXT] [--json | --tui]
  Find options by device, driver, package, prompt, or symbol.
  --root DIR                 inspect an installed root without host hardware
  --config FILE              compare a candidate with the current config
  --unobserved               review unused driver candidates on the live root
  --watch-log FILE           protect previously connected devices during review
  --live                     run Kconfig in a TRUSTED tree for edit previews
  --set SYMBOL=y|m|n         stage an edit with --live (repeatable)
  --output FILE              export a new fragment only (w in the editor)

awaken kernel migrate --from dracut|genkernel [--config FILE] [--cmdline FILE]
  Review a migration to Maize. Add --kernel-config FILE to check early drivers.
  Use --json or --tui for the same read-only report.

awaken kernel stage --help       build a new amd64 GRUB UEFI boot tree
awaken kernel install --help     publish to a mounted target

awaken kernel watch [--once] [--unbound] [--json | --tui]
  Watch PCI and USB devices on this machine. Use --reference-modules DIR
  for another kernel's aliases. Save --json output for --watch-log.

Custom kernels use Maize by default. Choose --initramfs dracut or genkernel.
Review, migration, and watch require maize on PATH. For interactive use, build it with TUI.
Options pass through to maize review --evidence, maize boot migrate, or maize watch.
Stage and install require --apply to write. Review only exports new fragments.
`

func maizeCommand(ctx context.Context, args []string) (*exec.Cmd, error) {
	path, err := exec.LookPath("maize")
	if err != nil {
		return nil, errors.New("awaken kernel needs maize on PATH. Run awaken kernel --help for options.")
	}
	if len(args) > 0 && args[0] == "migrate" {
		return exec.CommandContext(ctx, path, append([]string{"boot"}, args...)...), nil
	}
	if len(args) > 0 && args[0] == "watch" {
		return exec.CommandContext(ctx, path, args...), nil
	}
	return exec.CommandContext(ctx, path, append([]string{"review", "--evidence"}, args...)...), nil
}

func kernelReview(ctx context.Context, args []string, out, stderr io.Writer) int {
	if len(args) == 0 || len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		fmt.Fprint(out, kernelHelp)
		return 0
	}
	if args[0] == "stage" || args[0] == "install" {
		return kernelAction(ctx, args[0], args[1:], out, stderr)
	}
	cmd, err := maizeCommand(ctx, args)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, out, stderr
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() >= 0 {
			return exit.ExitCode()
		}
		fmt.Fprintln(stderr, "Maize kernel command failed.", err)
		return 1
	}
	return 0
}
