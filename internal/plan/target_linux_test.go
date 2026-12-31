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

func TestBootMountRequirements(t *testing.T) {
	base := []Mount{{Path: "/mnt", Filesystem: "ext4", Device: "8:1", Root: "/"}, {Path: "/mnt/boot", Filesystem: "ext4", Device: "8:2", Root: "/"}, {Path: "/mnt/boot/efi", Filesystem: "vfat", Device: "8:3", Root: "/"}}
	if got, err := bootMounts("/mnt", base, map[string]bool{}); err != nil || len(got) != 3 {
		t.Fatal(got, err)
	}
	for _, change := range []func([]Mount) []Mount{
		func(m []Mount) []Mount { return m[:2] }, func(m []Mount) []Mount { return append(m, m[1]) },
		func(m []Mount) []Mount { m[1].ReadOnly = true; return m },
		func(m []Mount) []Mount { m[1].Filesystem = "xfs"; return m },
		func(m []Mount) []Mount { m[2].Root = "/sub"; return m },
		func(m []Mount) []Mount { m[2].Device = m[1].Device; return m },
		func(m []Mount) []Mount { m[0].Device = "host"; return m },
	} {
		if _, err := bootMounts("/mnt", change(append([]Mount(nil), base...)), map[string]bool{"host": true}); err == nil {
			t.Fatal("accepted unsafe mount")
		}
	}
	if _, err := BootMounts("/"); err == nil {
		t.Fatal("running root allowed")
	}
}

func TestInstallMountBoundary(t *testing.T) {
	m := []Mount{{ID: 5, Path: "/mnt"}, {ID: 7, Path: "/mnt/boot"}, {ID: 9, Path: "/mnt/boot/efi"}}
	target := Target{Path: "/mnt", Mount: &m[0], Nested: append([]Mount{}, m[1:]...)}
	if err := checkInstallMounts(target, m); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"etc", "home", "var/lib", "device", "boot/efi/EFI"} {
		cur := target
		cur.Nested = append(cur.Nested, Mount{ID: 10, Path: "/mnt/" + path})
		if checkInstallMounts(cur, m) == nil {
			t.Errorf("accepted %s", path)
		}
	}
	target.Nested = target.Nested[:1]
	if checkInstallMounts(target, m) == nil {
		t.Fatal("missing ESP")
	}
}

func TestRunningRootOnlyForInspection(t *testing.T) {
	m, err := RunningRoot()
	if err != nil || m.Path != "/" || m.Filesystem == "" || m.ID <= 0 {
		t.Fatalf("running root = %+v, err = %v", m, err)
	}
	if _, err := BootMounts("/"); err == nil {
		t.Fatal("live root accepted as a boot installation target")
	}
}
