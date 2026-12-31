// SPDX-License-Identifier: GPL-3.0-only
// Package plan collects read-only evidence for a proposed Gentoo installation.
package plan

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"unicode/utf8"
)

type Mount struct {
	Path       string `json:"path"`
	ID         int    `json:"mount_id"`
	Device     string `json:"major_minor"`
	Filesystem string `json:"filesystem"`
	Root       string `json:"filesystem_root"`
	ReadOnly   bool   `json:"read_only"`
}

type Target struct {
	Path      string  `json:"path"`
	Mount     *Mount  `json:"mount,omitempty"`
	Nested    []Mount `json:"nested"`
	Occupied  bool    `json:"occupied"`
	Available uint64  `json:"available_bytes"`
}

func inspectTarget(name string) (Target, error) {
	t := Target{Nested: []Mount{}}
	if !filepath.IsAbs(name) || !utf8.ValidString(name) || strings.Contains("/"+name+"/", "/../") {
		return t, errors.New("choose an absolute target path without .. components")
	}
	t.Path = filepath.Clean(name)
	resolved, err := filepath.EvalSymlinks(t.Path)
	if err != nil {
		return t, err
	}
	if resolved != t.Path {
		return t, fmt.Errorf("target crosses a symlink. Review the actual path %q", resolved)
	}
	dir, err := os.OpenFile(t.Path, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return t, err
	}
	defer dir.Close()
	st, err := dir.Stat()
	if err != nil {
		return t, err
	}
	live, err := os.Stat("/")
	if err != nil {
		return t, err
	}
	if os.SameFile(st, live) {
		return t, errors.New("refusing the running root or a bind mount of it")
	}
	names, err := dir.Readdirnames(1)
	if err != nil && err != io.EOF {
		return t, err
	}
	t.Occupied = len(names) > 0
	fd := int(dir.Fd())
	var stat syscall.Statfs_t
	if err := syscall.Fstatfs(fd, &stat); err != nil {
		return t, err
	}
	t.Available = stat.Bavail * uint64(stat.Bsize)
	fdinfo, err := os.ReadFile(fmt.Sprintf("/proc/self/fdinfo/%d", fd))
	if err != nil {
		return t, err
	}
	var id int
	for _, line := range strings.Split(string(fdinfo), "\n") {
		if n, ok := strings.CutPrefix(line, "mnt_id:"); ok {
			id, err = strconv.Atoi(strings.TrimSpace(n))
			if err != nil {
				return t, err
			}
		}
	}
	if id <= 0 {
		return t, errors.New("kernel did not report the destination mount ID")
	}
	f, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return t, err
	}
	defer f.Close()
	if err = t.mounts(f, id); err != nil {
		return t, err
	}
	now, err := os.Stat(t.Path)
	if err != nil || !os.SameFile(st, now) {
		return t, errors.New("target changed while reading it. Check mounts and try again")
	}
	return t, nil
}

var unescape = strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, "\\")

func (t *Target) mounts(r io.Reader, id int) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		left, right, ok := strings.Cut(sc.Text(), " - ")
		fields, fs := strings.Fields(left), strings.Fields(right)
		if !ok || len(fields) < 6 || len(fs) < 3 {
			return errors.New("incomplete kernel mount table")
		}
		path := unescape.Replace(fields[4])
		if path != t.Path && !strings.HasPrefix(path, t.Path+"/") {
			continue
		}
		n, err := strconv.Atoi(fields[0])
		if err != nil || n <= 0 {
			return errors.New("invalid kernel mount ID")
		}
		ro := func(s string) bool { return strings.Contains(","+s+",", ",ro,") }
		m := Mount{Path: path, ID: n, Device: fields[2], Root: unescape.Replace(fields[3]), Filesystem: fs[0], ReadOnly: ro(fields[5]) || ro(fs[2])}
		if path != t.Path {
			t.Nested = append(t.Nested, m)
			continue
		}
		if t.Mount != nil || n != id {
			return errors.New("stacked or changed target mounts. Check which filesystem is visible")
		}
		t.Mount = &m
	}
	return sc.Err()
}
