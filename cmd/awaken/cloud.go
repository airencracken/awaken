// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/airencracken/awaken/internal/stage"
)

const cloudHelp = `awaken cloud seed --instance-id ID --hostname NAME --authorized-key FILE
  --output NEW.img [--apply] [--json | --tui]

Preview a NoCloud seed for an Awaken template. Apply uses mkfs.fat and
mcopy to create an 8 MiB CIDATA disk. Attach read-only as /dev/vdb on
first boot. The image policy controls root access and disk expansion.
`

func cloud(ctx context.Context, args []string, out, diag io.Writer) int {
	if len(args) == 2 && args[0] == "init" && args[1] == "--apply" {
		if err := stage.CloudInit(ctx); err != nil {
			fmt.Fprintf(diag, "awaken first boot: %q\n", err.Error())
			return 1
		}
		return 0
	}
	if len(args) == 0 || args[0] != "seed" {
		fmt.Fprint(diag, cloudHelp)
		if len(args) == 1 && args[0] == "--help" {
			return 0
		}
		return 2
	}
	f := flag.NewFlagSet("cloud seed", flag.ContinueOnError)
	f.SetOutput(diag)
	f.Usage = func() { fmt.Fprint(diag, cloudHelp) }
	id := f.String("instance-id", "", "instance identifier")
	host := f.String("hostname", "", "instance hostname")
	key := f.String("authorized-key", "", "Ed25519 public key")
	path := f.String("output", "", "new CIDATA disk")
	apply := f.Bool("apply", false, "create the seed disk")
	js := f.Bool("json", false, "JSON")
	ui := f.Bool("tui", false, "terminal review")
	if err := f.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if f.NArg() != 0 || *path == "" || *host == "" || *key == "" || *id == "" || *js && *ui {
		f.Usage()
		return 2
	}
	fail := func(err error) int {
		if *js {
			_ = json.NewEncoder(out).Encode(map[string]string{"schema": "awaken.seed-error/v1", "error": err.Error()})
		}
		fmt.Fprintf(diag, "awaken cloud seed: %q\n", err.Error())
		return 1
	}
	if _, err := os.Lstat(*path); !errors.Is(err, os.ErrNotExist) {
		return fail(errors.New("choose a new, accessible output path"))
	}
	seed, err := stage.NewSeed(*id, *host, *key)
	if err != nil {
		return fail(err)
	}
	desc := fmt.Sprintf("NoCloud  |  %s  |  %s\nLogin key  %s\nCIDATA  %q  |  8 MiB\nAttach read-only as /dev/vdb on first boot. Check the template's root SSH policy.\n", seed.ID, seed.Host, seed.Fingerprint, *path)
	if *ui {
		ok, e := reviewAction(ctx, desc, *apply, out)
		if e != nil {
			return fail(e)
		}
		if *apply && !ok {
			fmt.Fprintln(out, "Cancelled. No changes made.")
			return 0
		}
	}
	if *apply {
		if err = seed.Write(ctx, *path); err != nil {
			return fail(err)
		}
	}
	if *js {
		err = json.NewEncoder(out).Encode(struct {
			stage.Instance
			Schema  string `json:"schema"`
			Output  string `json:"output"`
			Applied bool   `json:"applied"`
		}{seed.Instance, "awaken.seed/v1", *path, *apply})
	} else {
		if *apply {
			desc += "Seed created.\n"
		} else {
			desc += "Preview only. Add --apply to write the seed.\n"
		}
		_, err = io.WriteString(out, desc)
	}
	if err != nil {
		return 1
	}
	return 0
}
