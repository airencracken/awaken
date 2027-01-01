// SPDX-License-Identifier: GPL-3.0-only
package provision

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/airencracken/gentooling/storage"
)

func sample(t *testing.T) Plan {
	t.Helper()
	table, err := storage.NewPartitionTable("mbr", 8<<30, 512, []storage.Partition{
		{Number: 1, Type: "0x83", First: 2048, Last: 4196351},
		{Number: 2, Type: "0x83", First: 4196352, Last: 16775167},
	})
	if err != nil {
		t.Fatal(err)
	}
	return Plan{Table: table, Loader: "grub-bios", Filesystem: "ext4", Storage: "plain", RootMiB: 6142, Output: filepath.Join(t.TempDir(), "output.raw")}
}

func TestImageFailureAtomicity(t *testing.T) {
	for _, test := range []string{"write", "verify", "missing-headers", "cancel", "race", "success"} {
		t.Run(test, func(t *testing.T) {
			p := sample(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			count := 0
			guest := func(_ context.Context, _ Tools, path string, _ []byte, verify bool) error {
				count++
				if (count == 2) != verify || path == p.Output {
					t.Fatal(count, verify, path)
				}
				if _, err := os.Lstat(p.Output); !os.IsNotExist(err) {
					t.Fatal("published too early")
				}
				if test == "write" && !verify || test == "verify" && verify {
					return errors.New("interrupted")
				}
				if test == "cancel" {
					cancel()
					return nil
				}
				if !verify && test != "missing-headers" {
					f, err := os.OpenFile(path, os.O_WRONLY, 0)
					if err != nil {
						return err
					}
					defer f.Close()
					for _, part := range p.Table.Partitions {
						if _, err = f.WriteAt([]byte{0x53, 0xef}, int64(part.First)*512+1080); err != nil {
							return err
						}
					}
				}
				if verify && test == "race" {
					return os.WriteFile(p.Output, []byte("preserve"), 0600)
				}
				return nil
			}
			err := p.create(ctx, Tools{Kernel: "test", QEMU: "test"}, nil, guest)
			if (err == nil) != (test == "success") {
				t.Fatal(test, err)
			}
			want := 0
			if test == "success" || test == "race" {
				want = 1
			}
			if entries, err := os.ReadDir(filepath.Dir(p.Output)); err != nil || len(entries) != want {
				t.Fatal(entries, err)
			}
			if test == "race" {
				if got, err := os.ReadFile(p.Output); err != nil || string(got) != "preserve" {
					t.Fatal("concurrent output overwritten")
				}
			}
		})
	}
}

func TestGuestCheckOnly(t *testing.T) {
	p := sample(t)
	p.Filesystem, p.Subvolume, p.Storage, p.Volume = "btrfs", "@/root", "luks-lvm", "vg0/root"
	verify := p.script(true)
	for _, term := range []string{"rescue=nologreplay,subvol=@/root", "cryptsetup open --readonly", "vgchange", "/sys/block/vda/ro", "AWAKEN-verify-OK"} {
		if !strings.Contains(verify, term) {
			t.Fatal(term, verify)
		}
	}
	for _, term := range []string{"mkfs", "mke2fs", "luksFormat", "vgcreate", "lvcreate", "subvolume create", "/mnt/.awaken-test"} {
		if strings.Contains(verify, term) {
			t.Fatal(term, verify)
		}
	}
}

func TestOfflineMediaBoundaries(t *testing.T) {
	d := t.TempDir()
	src := filepath.Join(d, "repo")
	if err := os.Mkdir(src, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "item"), []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../outside", filepath.Join(src, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(src, ".arise-recovery"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, ".arise-recovery", "private"), []byte("keep local"), 0600); err != nil {
		t.Fatal(err)
	}
	limit := budget(5)
	dst := filepath.Join(d, "copy")
	if err := limit.tree(t.Context(), src, dst); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(dst, ".arise-recovery")); !os.IsNotExist(err) {
		t.Fatal("included host recovery data")
	}
	if v, err := os.Readlink(filepath.Join(dst, "link")); err != nil || v != "../outside" || limit != 0 {
		t.Fatal(v, err, limit)
	}
	if err := limit.tree(t.Context(), src, filepath.Join(d, "over")); err == nil {
		t.Fatal("ignored combined copy budget")
	}
	limit = 100
	if err := limit.tree(t.Context(), src, filepath.Join(src, "inside")); err == nil {
		t.Fatal("recursive copy")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := limit.tree(ctx, src, filepath.Join(d, "cancelled")); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
