// SPDX-License-Identifier: GPL-3.0-only
package stage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"reflect"
	"strconv"
	"strings"

	"github.com/airencracken/awaken/internal/plan"
	"golang.org/x/sys/unix"
)

const (
	sectorsPerMiB = 2048
	rootStart     = 385 * sectorsPerMiB
	rootSize      = 4096 * sectorsPerMiB
	efiType       = "C12A7328-F81F-11D2-BA4B-00A0C93EC93B"
	linuxType     = "0FC63DAF-8483-4772-8E79-3D69D8477DE4"
)

type partition struct {
	Node, Type, UUID, Name, Attrs string
	Start, Size                   uint64
}
type table struct {
	Label, Device, Unit, ID       string
	SectorSize, FirstLBA, LastLBA uint64
	Partitions                    []partition
}

// Only the plain disk assembled by rehearse-kernel.py is supported.
// Leave at least a MiB for the backup GPT. A retry can encounter the new
// partition size with the old kernel view or a still-small filesystem.
func growthSize(t table, sectors uint64) (uint64, error) {
	if t.Label != "gpt" || t.Device != "/dev/vda" || t.Unit != "sectors" || t.SectorSize != 512 ||
		t.FirstLBA != sectorsPerMiB || !uuid.MatchString(t.ID) || len(t.Partitions) != 3 ||
		sectors < rootStart+rootSize+sectorsPerMiB || sectors > 1<<35 {
		return 0, errors.New("expected an Awaken GPT disk with 512-byte sectors, up to 16 TiB")
	}
	size := sectors/sectorsPerMiB*sectorsPerMiB - rootStart - sectorsPerMiB
	starts := []uint64{sectorsPerMiB, 193 * sectorsPerMiB, rootStart}
	types := []string{efiType, linuxType, linuxType}
	seen := map[string]bool{}
	for i, p := range t.Partitions {
		if p.Node != "/dev/vda"+strconv.Itoa(i+1) || p.Start != starts[i] || p.Type != types[i] ||
			!uuid.MatchString(p.UUID) || seen[p.UUID] || p.Name != "" || p.Attrs != "" ||
			(i < 2 && p.Size != 192*sectorsPerMiB) || (i == 2 && p.Size != rootSize && p.Size != size) {
			return 0, fmt.Errorf("unexpected layout for partition %d, refusing growth", i+1)
		}
		seen[p.UUID] = true
	}
	if t.LastLBA != sectors-34 && (t.Partitions[2].Size != rootSize || t.LastLBA != rootStart+rootSize+sectorsPerMiB-34) {
		return 0, errors.New("unexpected backup GPT location")
	}
	return size, nil
}

func expectValue(path, want string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(b)) != want {
		return fmt.Errorf("unexpected value at %s, expected %s", path, want)
	}
	return nil
}

func diskTool(ctx context.Context, input string, name string, args ...string) ([]byte, error) {
	if !strings.HasPrefix(name, "/") {
		name = "/usr/bin/" + name
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = []string{"LC_ALL=C", "PATH=/usr/bin:/usr/sbin:/bin:/sbin"}
	cmd.Stdin = strings.NewReader(input)
	data, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return nil, fmt.Errorf("%s: %w %q", name, err, exit.Stderr)
		}
		return nil, err
	}
	return data, nil
}

func diskTable(ctx context.Context) (table, error) {
	var dump struct{ PartitionTable table }
	data, err := diskTool(ctx, "", "sfdisk", "--json", "/dev/vda")
	if err != nil {
		return table{}, err
	}
	if err = json.Unmarshal(data, &dump); err != nil {
		return table{}, err
	}
	return dump.PartitionTable, nil
}

// Only the trusted template chooses a filesystem. A helper supplied to the
// builder lives outside the package manager's paths.
func resizeCommand(root *os.Root, fs string) (string, []string, error) {
	var name string
	var args []string
	switch fs {
	case "ext4":
		name, args = "resize2fs", []string{"/dev/vda3"}
	case "xfs":
		name, args = "xfs_growfs", []string{"-d", "/"}
	case "btrfs":
		name, args = "btrfs", []string{"filesystem", "resize", "max", "/"}
	default:
		return "", nil, errors.New("root growth supports ext4, XFS, and Btrfs")
	}
	for _, prefix := range []string{"usr/local/libexec/awaken-growth/", "usr/bin/", "usr/sbin/"} {
		path := prefix + name
		fi, err := root.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0111 == 0 || fi.Size() == 0 {
			return "", nil, fmt.Errorf("expected an executable file at %s", path)
		}
		return "/" + path, args, nil
	}
	return "", nil, fmt.Errorf("install %s in the image before enabling root growth", name)
}

// Btrfs assigns anonymous device numbers to subvolumes. Check the mount
// source and require exactly device 1, the target of 'resize max'.
func checkBtrfs(sys string) error {
	for dir, want := range map[string]string{"devices": "vda3", "devinfo": "1"} {
		entries, err := os.ReadDir(sys + "/" + dir)
		if err != nil || len(entries) != 1 || entries[0].Name() != want {
			return errors.New("expected a single Btrfs device on vda3 with ID 1")
		}
	}
	return nil
}

func growRoot(ctx context.Context, p cloudPolicy) error {
	id := p.RootUUID
	if !uuid.MatchString(id) {
		return errors.New("missing root UUID")
	}
	base, err := os.OpenRoot("/")
	if err != nil {
		return err
	}
	defer base.Close()
	tool, args, err := resizeCommand(base, p.Filesystem)
	if err != nil {
		return err
	}
	mount, err := plan.RunningRoot()
	if err != nil {
		return err
	}
	if mount.ReadOnly || mount.Filesystem != p.Filesystem || mount.Root != "/"+p.Subvol {
		return errors.New("running root differs from the template filesystem or subvolume")
	}
	paths := []string{"/boot/efi", "/boot", "/"}
	if p.Filesystem == "btrfs" {
		actual, err := blockID(mount.Source)
		want, e := blockID("/dev/vda3")
		if err != nil || e != nil || actual != want {
			return errors.New("expected Btrfs root on /dev/vda3")
		}
		if err = checkBtrfs("/sys/fs/btrfs/" + strings.ToLower(id)); err != nil {
			return err
		}
		paths = paths[:2]
	}
	for i, path := range paths {
		var m, d unix.Stat_t
		dev := "/dev/vda" + strconv.Itoa(i+1)
		if unix.Stat(path, &m) != nil || unix.Stat(dev, &d) != nil || d.Mode&unix.S_IFMT != unix.S_IFBLK || m.Dev != d.Rdev {
			return fmt.Errorf("expected %s mounted on %s", dev, path)
		}
	}
	for field, want := range map[string]string{"UUID": id, "TYPE": p.Filesystem} {
		data, err := diskTool(ctx, "", "blkid", "-p", "-s", field, "-o", "value", "/dev/vda3")
		if err != nil || strings.TrimSpace(string(data)) != want {
			return fmt.Errorf("unexpected root %s", field)
		}
	}
	const sys = "/sys/block/vda/"
	b, err := os.ReadFile(sys + "size")
	if err != nil {
		return err
	}
	sectors, err := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
	if err != nil {
		return err
	}
	t, err := diskTable(ctx)
	if err != nil {
		return err
	}
	size, err := growthSize(t, sectors)
	if err != nil {
		return err
	}
	for _, p := range t.Partitions {
		if err = expectValue(sys+strings.TrimPrefix(p.Node, "/dev/")+"/start", fmt.Sprint(p.Start)); err != nil {
			return err
		}
	}
	root := &t.Partitions[2]
	const live = sys + "vda3/size"
	updated := expectValue(live, fmt.Sprint(size)) == nil
	if !updated || root.Size != size {
		if err = expectValue(live, fmt.Sprint(rootSize)); err != nil {
			return err
		}
	}
	if root.Size != size {
		line := fmt.Sprintf("start=%d, size=%d\n", root.Start, size)
		if _, err = diskTool(ctx, line, "sfdisk", "--no-reread", "--no-tell-kernel", "--wipe", "never", "--wipe-partitions", "never", "-N", "3", "/dev/vda"); err != nil {
			return err
		}
		root.Size = size
		t.LastLBA = sectors - 34
		after, e := diskTable(ctx)
		if e != nil {
			return e
		}
		if !reflect.DeepEqual(t, after) {
			return errors.New("partition verification failed, inspect the disk before retrying")
		}
	}
	if !updated {
		if _, err = diskTool(ctx, "", "partx", "--update", "--nr", "3", "/dev/vda"); err != nil {
			return err
		}
		if err = expectValue(live, fmt.Sprint(size)); err != nil {
			return err
		}
	}
	_, err = diskTool(ctx, "", tool, args...)
	return err
}
