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

awaken kernel watch [--once] [--unbound] [--json | --tui]
  Watch PCI and USB devices on this machine. Use --reference-modules DIR
  for another kernel's aliases. Save --json output for --watch-log.

Requires maize on PATH. For --tui, use a TUI build of maize.
Options pass through to maize review --evidence or maize watch.
No kernel is installed and no existing configuration is replaced.
`

func maizeCommand(ctx context.Context, args []string) (*exec.Cmd, error) {
	path, err := exec.LookPath("maize")
	if err != nil {
		return nil, errors.New("awaken kernel needs maize on PATH. Run awaken kernel --help for options.")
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
