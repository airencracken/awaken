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
