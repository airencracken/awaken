//go:build tui

// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestPartitionScreen(t *testing.T) {
	d, err := newDraft("64MiB", "mbr", "", "", 512)
	if err != nil {
		t.Fatal(err)
	}
	d.output = "disk.raw"
	s := partitionScreen{partitionDraft: d, width: 80, height: 18}
	key := func(k rune) tea.Cmd { _, cmd := s.Update(tea.KeyPressMsg{Code: k}); s.View(); return cmd }
	key('n')
	for _, k := range "8MiB" {
		key(k)
	}
	key(tea.KeyEnter)
	key('b')
	if len(d.table().Partitions) != 1 || !d.table().Partitions[0].Active || d.table().Partitions[0].Last != 9*2048-1 {
		t.Fatal(s.View().Content)
	}
	key('j')
	key('n')
	key(tea.KeyRight)
	key(tea.KeyEnter)
	if !strings.Contains(s.View().Content, "Linux LVM") {
		t.Fatal(s.View().Content)
	}
	key('t')
	key(tea.KeyRight)
	key(tea.KeyEnter)
	if !strings.Contains(s.View().Content, "Linux swap") {
		t.Fatal(s.View().Content)
	}
	key('r')
	for _, k := range "90GiB" {
		key(k)
	}
	key(tea.KeyEnter)
	if s.mode != "resize" || s.notice == "" {
		t.Fatal(s.View().Content)
	}
	key(tea.KeyEsc)
	key('d')
	key('y')
	if len(d.table().Partitions) != 1 {
		t.Fatal(s.View().Content)
	}
	key('u')
	if len(d.table().Partitions) != 2 {
		t.Fatal(s.View().Content)
	}
	key('w')
	if s.accepted || !strings.Contains(s.View().Content, "disk.raw") {
		t.Fatal(s.View().Content)
	}
	key(tea.KeyEsc)
	if s.accepted || s.mode != "" {
		t.Fatal("unexpected accept")
	}
	key('w')
	if key('y') == nil || !s.accepted {
		t.Fatal("not confirmed")
	}
	s.Update(tea.WindowSizeMsg{Width: 1, Height: 1})
	s.View()
}

func TestDraftOffsetAndCancel(t *testing.T) {
	d, err := newDraft("16GiB", "gpt", "", "", 4096)
	if err != nil {
		t.Fatal(err)
	}
	s := partitionScreen{partitionDraft: d, width: 85, height: 18}
	for _, k := range "n2MiB@4MiB" {
		s.Update(tea.KeyPressMsg{Code: k})
	}
	s.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if len(d.table().Partitions) != 1 || d.table().Partitions[0].First != 1024 || s.row != 1 {
		t.Fatal(s.View().Content)
	}
	if v := s.View().Content; strings.Count(v, "│") != 2 {
		t.Fatal("tiny partition lost between two gaps", v)
	}
	if _, cmd := s.Update(tea.KeyPressMsg{Code: 'q'}); cmd == nil || s.accepted {
		t.Fatal("expected cancel")
	}
}
