// SPDX-License-Identifier: GPL-3.0-only
package stage

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"

	"github.com/airencracken/gentooling/storage"
	"golang.org/x/sys/unix"
)

// NoCloud's meta-data file accepts JSON. User-data is deliberately empty.
type metadata struct {
	ID   string   `json:"instance-id"`
	Host string   `json:"local-hostname"`
	Keys []string `json:"public-keys"`
}

type Instance struct {
	ID          string `json:"instance_id"`
	Host        string `json:"hostname"`
	Fingerprint string `json:"ssh_fingerprint"`
}

type Seed struct {
	Instance
	key string
}

func parseSeed(m metadata) (Seed, error) {
	if !regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`).MatchString(m.ID) || len(m.Keys) != 1 {
		return Seed{}, errors.New("supply one Ed25519 key and a short instance ID starting with a letter or digit")
	}
	if err := validateHostname(m.Host); err != nil {
		return Seed{}, err
	}
	key, fp, err := publicKey([]byte(m.Keys[0]))
	if err != nil {
		return Seed{}, err
	}
	return Seed{Instance: Instance{m.ID, m.Host, fp}, key: key}, nil
}

func NewSeed(id, host, path string) (Seed, error) {
	key, _, err := ReadPublicKey(path)
	if err != nil {
		return Seed{}, err
	}
	return parseSeed(metadata{id, host, []string{key}})
}

func (s Seed) Write(ctx context.Context, out string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	out, err := filepath.Abs(out)
	if err != nil {
		return err
	}
	data, err := json.Marshal(metadata{s.ID, s.Host, []string{s.key}})
	if err != nil {
		return err
	}
	var nonce [4]byte
	for nonce == [4]byte{} {
		if _, err = rand.Read(nonce[:]); err != nil {
			return err
		}
	}
	img, err := storage.FATSeed("CIDATA", binary.LittleEndian.Uint32(nonce[:]), map[string][]byte{"meta-data": data, "user-data": nil})
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp(filepath.Dir(out), ".awaken-seed-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	image := filepath.Join(dir, "seed.img")
	if err = atomicFile(image, img, 0600); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	return unix.Renameat2(unix.AT_FDCWD, image, unix.AT_FDCWD, out, unix.RENAME_NOREPLACE)
}

func readSeed(dir string) (Seed, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return Seed{}, err
	}
	defer root.Close()
	for _, name := range []string{"user-data", "vendor-data", "network-config", "meta-data"} {
		fi, e := root.Lstat(name)
		if errors.Is(e, os.ErrNotExist) && (name == "vendor-data" || name == "network-config") {
			continue
		}
		if e != nil || !fi.Mode().IsRegular() || fi.Size() > 8192 || name != "meta-data" && fi.Size() != 0 {
			return Seed{}, fmt.Errorf("expected small JSON meta-data and empty user-data, check %s", name)
		}
	}
	b, err := root.ReadFile("meta-data")
	if err != nil {
		return Seed{}, err
	}
	// Reject unknown and duplicate keys, including case variants.
	dec := json.NewDecoder(bytes.NewReader(b))
	if tok, e := dec.Token(); e != nil || tok != json.Delim('{') {
		return Seed{}, errors.New("expected a JSON object in meta-data")
	}
	var m metadata
	fields := map[string]any{"instance-id": &m.ID, "local-hostname": &m.Host, "public-keys": &m.Keys}
	for dec.More() {
		t, e := dec.Token()
		name, ok := t.(string)
		if e != nil || !ok || fields[name] == nil {
			return Seed{}, errors.New("unknown or repeated metadata field")
		}
		if e = dec.Decode(fields[name]); e != nil {
			return Seed{}, e
		}
		delete(fields, name)
	}
	if tok, e := dec.Token(); e != nil || tok != json.Delim('}') || len(fields) != 0 || dec.Decode(new(any)) != io.EOF {
		return Seed{}, errors.New("incomplete or trailing metadata")
	}
	return parseSeed(m)
}

func checkSeedVolume(r io.ReaderAt, size int64) error {
	label, err := storage.FATLabel(r, size)
	if err != nil {
		return fmt.Errorf("read CIDATA label: %w", err)
	}
	if label != "CIDATA" {
		return errors.New("expected CIDATA on /dev/vdb")
	}
	return nil
}

func bootSeed(ctx context.Context) (Seed, error) {
	const dev = "/dev/vdb"
	if err := expectValue("/sys/block/vdb/ro", "1"); err != nil {
		return Seed{}, fmt.Errorf("attach a read-only CIDATA disk as %s: %w", dev, err)
	}
	if err := ctx.Err(); err != nil {
		return Seed{}, err
	}
	f, err := os.OpenFile(dev, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_NOCTTY, 0)
	if err != nil {
		return Seed{}, err
	}
	defer f.Close()
	// Check the opened device and mount that same descriptor even if the
	// node is replaced between reading its label and mounting the volume.
	var st unix.Stat_t
	if err = unix.Fstat(int(f.Fd()), &st); err != nil {
		return Seed{}, err
	}
	id := fmt.Sprintf("%d:%d", unix.Major(st.Rdev), unix.Minor(st.Rdev))
	if st.Mode&unix.S_IFMT != unix.S_IFBLK || expectValue("/sys/block/vdb/dev", id) != nil {
		return Seed{}, errors.New("expected the kernel vdb block device")
	}
	if ro, e := unix.IoctlGetInt(int(f.Fd()), unix.BLKROGET); e != nil || ro != 1 {
		return Seed{}, errors.New("expected a read-only seed device")
	}
	size, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return Seed{}, err
	}
	if err = checkSeedVolume(f, size); err != nil {
		return Seed{}, err
	}
	dir, err := os.MkdirTemp("/run", "awaken-")
	if err != nil {
		return Seed{}, err
	}
	defer os.Remove(dir)
	if err = unix.Mount(fmt.Sprintf("/proc/self/fd/%d", f.Fd()), dir, "vfat", unix.MS_RDONLY|unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, ""); err != nil {
		return Seed{}, err
	}
	s, err := readSeed(dir)
	return s, errors.Join(err, unix.Unmount(dir, 0))
}

const cloudService = `#!/sbin/openrc-run
description="Set up this Awaken instance"
depend() {
	need localmount
	after hostname
	before sshd
}
start() {
	/usr/local/libexec/awaken cloud init --apply
}
`

// The policy is installed in the trusted template. The seed cannot choose
// an account, authorize root, select a disk, or request partition changes.
type cloudPolicy struct {
	User       string
	RootUUID   string
	Filesystem string
	Subvol     string
	Grow       bool
	RootSSH    bool
}

func atomicFile(path string, data []byte, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".awaken-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Chmod(mode)
	}
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

const stateDir = "/var/lib/awaken-cloud"

// CloudInit runs only in an explicitly prepared guest. Pin the first valid
// identity before growth so a failed attempt cannot be retried with a new key.
func CloudInit(ctx context.Context) error {
	d, err := os.Open(stateDir)
	if err != nil {
		return err
	}
	defer d.Close()
	if err = unix.Flock(int(d.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return err
	}
	if _, err = os.Lstat(stateDir + "/instance.json"); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	b, err := os.ReadFile("/etc/awaken-cloud.json")
	if err != nil {
		return err
	}
	var p cloudPolicy
	if err = json.Unmarshal(b, &p); err != nil {
		return err
	}
	if err = (Settings{Hostname: "template", User: p.User, Network: "dhcp", NoCloud: true}).validate(); err != nil {
		return err
	}
	seed, err := bootSeed(ctx)
	if err != nil {
		return err
	}
	return initialize(stateDir, p, seed, func() error { return growRoot(ctx, p) }, func(host string) error {
		if err := atomicFile("/etc/hostname", []byte(host+"\n"), 0644); err != nil {
			return err
		}
		return unix.Sethostname([]byte(host))
	})
}

func initialize(dir string, p cloudPolicy, s Seed, grow func() error, hostname func(string) error) error {
	pending := filepath.Join(dir, "pending.json")
	record, err := json.Marshal(s.Instance)
	if err != nil {
		return err
	}
	if prev, e := os.ReadFile(pending); e == nil {
		if !bytes.Equal(prev, record) {
			return errors.New("first boot is incomplete, reattach the original seed")
		}
	} else if !os.IsNotExist(e) {
		return e
	} else if err = atomicFile(pending, record, 0600); err != nil {
		return err
	}
	if p.Grow {
		if err = grow(); err != nil {
			return err
		}
	}
	if err = hostname(s.Host); err != nil {
		return err
	}
	for _, user := range []string{p.User, "root"} {
		if user == "root" && !p.RootSSH {
			continue
		}
		if err = atomicFile(filepath.Join(dir, "keys", user), []byte(s.key+"\n"), 0644); err != nil {
			return err
		}
	}
	if err = os.Rename(pending, filepath.Join(dir, "instance.json")); err != nil {
		return err
	}
	parent, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer parent.Close()
	return parent.Sync()
}
