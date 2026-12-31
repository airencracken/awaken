// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/airencracken/awaken/internal/stage"
)

func TestGuidedCLI(t *testing.T) {
	var out, diag bytes.Buffer
	if rc := run(t.Context(), []string{"install", "--help"}, &out, &diag); rc != 0 || !strings.Contains(diag.String(), "--console-passwords") {
		t.Fatal(rc, diag.String())
	}
	args := []string{"install", "--target", "/", "--from", "/bundle", "--user", "tester", "--network", "offline", "--console-passwords", "--hostname", "test", "--json"}
	if rc := run(t.Context(), args, &out, &diag); rc != 1 || !json.Valid(out.Bytes()) || !strings.Contains(out.String(), "running root") {
		t.Fatal(rc, out.String())
	}
	if rc := run(t.Context(), append(args, "--tui"), &out, &diag); rc != 2 {
		t.Fatal(rc)
	}
	s := stage.Guided{Settings: stage.Settings{User: "tester", Network: "dhcp", KeyFile: "private/path"}, KeyID: "SHA256:example"}
	data, err := json.Marshal(s)
	if err != nil || bytes.Contains(data, []byte("private/path")) || !bytes.Contains(data, []byte("SHA256:example")) {
		t.Fatal(err, string(data))
	}
	report := describeGuided(s)
	if !strings.Contains(report, "Root SSH disabled") || !strings.Contains(report, "No administrator login") {
		t.Fatal(report)
	}
}
