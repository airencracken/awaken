package plan

import (
	"archive/tar"
	"bytes"
	"crypto/sha512"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBackup(t *testing.T) {
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	for name, data := range map[string]string{"var/lib/portage/world": "sys-apps/coreutils\n", "etc/fstab": "UUID=test /home xfs defaults 0 2\n", "var/db/pkg/sys-apps/coreutils-9/CONTENTS": ""} {
		if err := tw.WriteHeader(&tar.Header{Name: name, Size: int64(len(data)), Mode: 0644}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(data)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "backup.tar")
	if err := os.WriteFile(file, b.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	o := Options{Stage4: file, Target: t.TempDir(), SHA512: fmt.Sprintf("%x", sha512.Sum512(b.Bytes()))}
	r, err := Review(t.Context(), o)
	if err != nil || r.Source.Packages != 1 || r.Source.World != 1 || !r.Source.DigestMatched || len(r.Source.Separate) != 1 || r.Source.Separate[0] != "/home" {
		t.Fatal(r, err)
	}
	o.SHA512 = strings.Repeat("0", 128)
	if _, err := Review(t.Context(), o); err == nil {
		t.Fatal("digest mismatch missed")
	}
	o.SHA512 = ""
	r, err = Review(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range r.Findings {
		if f.Code == "unverified" && f.Severity == "block" {
			return
		}
	}
	t.Fatal("no unverified blocker")
}
