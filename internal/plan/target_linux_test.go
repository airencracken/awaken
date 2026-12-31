package plan

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMountBoundaries(t *testing.T) {
	const root = "36 25 8:1 /@root /mnt/new\\040root rw shared:1 - btrfs /dev/sda ro,subvolid=256\n"
	var table = root + "37 36 8:1 /@home /mnt/new\\040root/home rw - btrfs /dev/sda rw\n38 25 8:2 / /mnt/new\\040root2 rw - xfs /dev/sdb rw\n"
	dst := Target{Path: "/mnt/new root"}
	if err := dst.mounts(strings.NewReader(table), 36); err != nil {
		t.Fatal(err)
	}
	if dst.Mount == nil || !dst.Mount.ReadOnly || dst.Mount.Root != "/@root" || len(dst.Nested) != 1 || dst.Nested[0].Path != "/mnt/new root/home" {
		t.Fatal(dst)
	}
	for _, test := range []struct {
		input string
		id    int
	}{{root + root, 36}, {root, 35}, {"bad", 36}} {
		x := Target{Path: dst.Path}
		if x.mounts(strings.NewReader(test.input), test.id) == nil {
			t.Fatal("accepted ambiguous mount")
		}
	}
}

func TestRefuseAlias(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "alias")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"", "relative", "/", dir + "/..", link} {
		if _, err := inspectTarget(name); err == nil {
			t.Fatal(name)
		}
	}
}

func TestDestinationPolicy(t *testing.T) {
	for _, tc := range []struct {
		target Target
		code   string
	}{
		{Target{}, "unmounted"},
		{Target{Mount: &Mount{ReadOnly: true}, Available: 10}, "read_only"},
		{Target{Mount: &Mount{}, Available: 10, Nested: []Mount{{Path: "/mnt/home"}}}, "nested"},
		{Target{Mount: &Mount{}}, "no_space"},
		{Target{Mount: &Mount{}, Available: 10}, ""},
	} {
		r := Report{Target: tc.target}
		r.checkTarget()
		if r.Blocked != (tc.code != "") || r.Blocked && r.Findings[0].Code != tc.code {
			t.Fatal(r)
		}
	}
	r := Report{Target: Target{Mount: &Mount{}, Available: 9}, Source: &Source{Kind: "stage4", DigestMatched: true, FileBytes: 10}}
	r.compare()
	if !r.Blocked || r.Findings[0].Code != "capacity" {
		t.Fatal(r)
	}
}
