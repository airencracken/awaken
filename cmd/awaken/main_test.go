package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/airencracken/awaken/internal/plan"
)

func TestCLI(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "important")
	if err := os.WriteFile(file, []byte("untouched"), 0600); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	call := func(rc int, args ...string) {
		t.Helper()
		out.Reset()
		stderr.Reset()
		if code := run(t.Context(), args, &out, &stderr); code != rc {
			t.Fatal(code, out.String(), stderr.String())
		}
	}
	call(0, "--help")
	for _, opt := range []string{"--version", "version"} {
		call(0, opt)
		if out.String() != "awaken 0.2.0\n" || stderr.Len() != 0 {
			t.Fatal(out.String(), stderr.String())
		}
		call(2, opt, "plan")
	}
	call(2, "install")
	call(2, "plan", "--target", dir, "--json", "--tui")
	call(2, "plan", "--target", dir, "--stage3", "a", "--stage4", "b")
	call(1, "plan", "--target", "/")
	if !strings.Contains(stderr.String(), "running root") {
		t.Fatal(stderr.String())
	}
	call(1, "plan", "--target", dir)
	if !strings.Contains(out.String(), "already contains files") || !strings.Contains(out.String(), "not a mount point") {
		t.Fatal(out.String())
	}
	call(1, "plan", "--target", dir, "--json")
	var r plan.Report
	if err := json.Unmarshal(out.Bytes(), &r); err != nil || !r.ReadOnly || !r.Blocked || len(r.Findings) != 2 || r.Schema != "awaken.plan/v1" {
		t.Fatal(err, r)
	}
	got, err := os.ReadFile(file)
	if err != nil || string(got) != "untouched" {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatal(entries, err)
	}
}

func TestArchivePresentation(t *testing.T) {
	r := plan.Report{Source: &plan.Source{Kind: "stage4", Path: "backup.tar", DigestMatched: true, Packages: 42, World: 3, Profile: "default/linux", Separate: []string{"/home"}}}
	for _, view := range []int{0, 2} {
		out := render(r, view)
		for _, want := range []string{"stage4", "backup.tar", "SHA-512 matches", "42 package records", "3 world entries", "default/linux", "/home"} {
			if !strings.Contains(out, want) {
				t.Fatalf("missing %q in %s", want, out)
			}
		}
	}
}
