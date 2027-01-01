//go:build tui

// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/airencracken/awaken/internal/stage"
)

func TestGuideScreen(t *testing.T) {
	w := interview{machine: stage.Profile{Schema: stage.ProfileSchema, Storage: "luks-lvm", FS: "xfs", Loader: "grub-efi", Kernel: "binary", Initramfs: "reuse", Network: "dhcp", Login: "console", Session: "console"}}
	s := &guideScreen{interview: &w, width: 80, height: 24}
	s.load()
	key := func(code rune) { t.Helper(); s.Update(tea.KeyPressMsg{Code: code}) }
	enter := func() { key(tea.KeyEnter) }
	enter()
	if s.index != 0 || !strings.Contains(s.View().Content, "lowercase") {
		t.Fatal(s.View().Content)
	}
	s.Update(tea.PasteMsg{Content: "test\nuser"})
	if s.input != "" {
		t.Fatal(s.input)
	}
	s.Update(tea.PasteMsg{Content: "kestrel"})
	if !strings.Contains(s.View().Content, "kestrel_") {
		t.Fatal(s.View().Content)
	}
	enter()
	s.Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
	enter()
	key('k')
	enter()
	key('3')
	enter()
	s.Update(tea.PasteMsg{Content: "@/root"})
	enter()
	key(tea.KeyLeft)
	key(tea.KeyLeft)
	key('2')
	enter()
	if w.machine.Storage != "plain" || w.machine.FS != "ext4" || w.machine.Subvol != "" {
		t.Fatal(w)
	}
	enter()
	key('j')
	enter()
	if w.machine.Initramfs != "maize" || !strings.Contains(s.View().Content, "Early userspace") {
		t.Fatal(s.View().Content)
	}
	key('2')
	enter()
	enter()
	key('2')
	enter()
	enter()
	if !strings.Contains(s.View().Content, "Review your machine") || w.machine.Initramfs != "dracut" || w.machine.User != "q" || s.accepted {
		t.Fatal(s.View().Content)
	}
	for _, size := range []int{1, 32, 80} {
		s.Update(tea.WindowSizeMsg{Width: size, Height: size})
		if len(strings.Split(s.View().Content, "\n")) > size {
			t.Fatal(s.View().Content)
		}
	}
	key('y')
	if !s.accepted {
		t.Fatal("review not accepted")
	}
}

func TestLiveCapacity(t *testing.T) {
	w := interview{disk: "512GB", root: "auto", machine: stage.Profile{Schema: stage.ProfileSchema, Hostname: "laptop", User: "alex", Storage: "luks-lvm", LV: "vg/root", FS: "xfs", Loader: "grub-efi", Kernel: "binary", Initramfs: "reuse", Network: "dhcp", Login: "console", Session: "console"}}
	s := &guideScreen{interview: &w, width: 92, height: 24}
	for i, q := range w.questions() {
		if q.value == &w.root {
			w.index = i
		}
	}
	s.load()
	s.Update(tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
	s.Update(tea.PasteMsg{Content: "128GiB"})
	if !strings.Contains(s.View().Content, "VG free 346.30 GiB") {
		t.Fatal(s.View().Content)
	}
	s.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if w.root != "128GiB" {
		t.Fatal(w.root)
	}
}
