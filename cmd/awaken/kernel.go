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
  --live                     run Kconfig in a TRUSTED tree for edit previews
  --set SYMBOL=y|m|n         stage an edit with --live (repeatable)
  --output FILE              export a new fragment only (w in the editor)

Requires maize with review --evidence on PATH. For --tui, use a TUI build
of maize. All other options pass to maize review. See maize review --help.
No kernel is installed and no existing configuration is replaced.
`

func kernelReview(ctx context.Context, args []string, out, stderr io.Writer) int {
	if len(args) == 0 || len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		fmt.Fprint(out, kernelHelp)
		return 0
	}
	path, err := exec.LookPath("maize")
	if err != nil {
		fmt.Fprintln(stderr, "awaken kernel needs maize on PATH with support for review --evidence. Run awaken kernel --help for options.")
		return 1
	}
	cmd := exec.CommandContext(ctx, path, append([]string{"review", "--evidence"}, args...)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, out, stderr
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() >= 0 {
			return exit.ExitCode()
		}
		fmt.Fprintln(stderr, "Maize kernel review failed.", err)
		return 1
	}
	return 0
}
