// SPDX-License-Identifier: GPL-3.0-only
package provision

import (
	"archive/tar"
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

// Exercise the extraction step alone, without privileges or a VM. Use the
// current numeric UID so this works in a single-ID user namespace too.
func TestStageExtraction(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "target"), 0700); err != nil {
		t.Fatal(err)
	}
	var data bytes.Buffer
	w := tar.NewWriter(&data)
	acl := fmt.Sprintf("user::rw-\nuser:%d:r--\ngroup::---\nmask::r--\nother::---\n", os.Getuid())
	for _, h := range []*tar.Header{
		{Name: "etc/", Typeflag: tar.TypeDir, Mode: 0750, PAXRecords: map[string]string{"SCHILY.acl.default": acl}},
		{Name: "etc/data", Mode: 0640, PAXRecords: map[string]string{"SCHILY.acl.access": acl, "SCHILY.xattr.user.awaken": "hello\x00world"}},
		{Name: "hard", Typeflag: tar.TypeLink, Linkname: "etc/data"},
	} {
		h.Uid, h.Gid = os.Getuid(), os.Getgid()
		if err := w.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("xz", "-c")
	cmd.Stdin = &data
	payload, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "stage.tar.xz"), payload, 0600); err != nil {
		t.Fatal(err)
	}

	tool := (Plan{System: &System{}}).tools(Tools{})["stage-tar"]
	if tool == "" {
		t.Fatal("guest relies on BusyBox tar, which drops ACLs and extended attributes")
	}
	bin, err := exec.LookPath(tool)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(bin, filepath.Join(dir, "stage-tar")); err != nil {
		t.Fatal(err)
	}
	extract := func() ([]byte, error) {
		cmd := exec.Command("sh", "-c", extractStage+"\nextract_stage stage.tar.xz target diagnostics")
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
		return cmd.CombinedOutput()
	}
	if out, err := extract(); err != nil {
		diag, _ := os.ReadFile(filepath.Join(dir, "diagnostics"))
		t.Fatalf("%v: %s%s", err, out, diag)
	}
	attr := func(path, name string) []byte {
		t.Helper()
		buf := make([]byte, 256)
		n, err := unix.Getxattr(filepath.Join(dir, "target", path), name, buf)
		if err != nil {
			t.Fatalf("%s %s: %v", path, name, err)
		}
		return buf[:n]
	}
	if got := attr("hard", "user.awaken"); string(got) != "hello\x00world" {
		t.Fatalf("xattr: %q", got)
	}
	if !bytes.Equal(attr("etc", "system.posix_acl_default"), attr("etc/data", "system.posix_acl_access")) {
		t.Fatal("ACL changed")
	}

	// GNU tar may warn about failed attributes and still exit successfully.
	if err := os.Remove(filepath.Join(dir, "stage-tar")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "stage-tar"), []byte("#!/bin/sh\necho 'attribute lost' >&2\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := extract(); err == nil {
		t.Fatal("accepted a warning-only extraction")
	}
}
