//go:build tui

// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestDiskScreen(t *testing.T) {
	r, err := reviewDisks(testDisks(), "")
	if err != nil {
		t.Fatal(err)
	}
	s := &diskScreen{ctx: t.Context(), report: r, width: 80, height: 24}
	if !strings.Contains(s.View().Content, "vg-root") {
		t.Fatal(s.View().Content)
	}
	key := func(code rune) tea.Cmd { _, cmd := s.Update(tea.KeyPressMsg{Code: code}); return cmd }
	key('j')
	if !strings.Contains(s.View().Content, "/dev/vdb") {
		t.Fatal(s.View().Content)
	}
	key('k')
	if s.index != 0 {
		t.Fatal(s.index)
	}
	s.Update(tea.WindowSizeMsg{Width: 44, Height: 9})
	key('G')
	if s.offset == 0 || len(strings.Split(s.View().Content, "\n")) > 9 {
		t.Fatal(s.View().Content)
	}
	if key('r') == nil || key('r') != nil {
		t.Fatal("expected a single refresh")
	}
	s.Update(diskResult{err: errors.New("removed")})
	if s.loading || s.offset != 0 || !strings.Contains(s.View().Content, "removed") || strings.Contains(s.View().Content, "vg-root") {
		t.Fatal(s.View().Content)
	}
	if key('q') == nil {
		t.Fatal("cannot leave browser")
	}
}

func TestProbeScreen(t *testing.T) {
	r, err := reviewDisks(testDisks(), "/dev/vdb")
	if err != nil {
		t.Fatal(err)
	}
	r.Disks[0].Samples = map[string]diskSample{"8:16": {Formats: []string{"xfs"}, Nonzero: true}}
	s := diskScreen{report: r, width: 90, height: 14, query: diskQuery{probe: true}}
	view := s.View().Content
	if !strings.Contains(view, "[probe: xfs]") || !strings.Contains(view, "cannot prove") {
		t.Fatal(view)
	}
}

func TestPartitionBrowser(t *testing.T) {
	q := diskQuery{image: testMBRImage(t, 512), sector: 512}
	r, err := q.scan(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	s := diskScreen{query: q, report: r, width: 96, height: 15}
	key := func(k rune) { s.Update(tea.KeyPressMsg{Code: k}) }
	key('j')
	key('u')
	if v := s.View().Content; !strings.Contains(v, "0x83") || !strings.Contains(v, "Sectors") {
		t.Fatal(v)
	}
	key('G')
	key('j')
	if s.row != 2 {
		t.Fatal(s.row)
	}
	key('p')
	if s.tree {
		t.Fatal("raw image has no device tree")
	}
	s.report.Disks[0].Image = false
	s.report.Disks[0].Blockers = []string{"disk in use"}
	if v := s.View().Content; !strings.Contains(v, "planning blocked") {
		t.Fatal(v)
	}
	key('p')
	if !s.tree {
		t.Fatal("cannot inspect device tree")
	}
	s.Update(diskResult{err: errors.New("missing")})
	if s.tree || !strings.Contains(s.View().Content, "missing") {
		t.Fatal(s.View().Content)
	}
}
