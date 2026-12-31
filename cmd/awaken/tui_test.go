//go:build tui

package main

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/airencracken/awaken/internal/plan"
)

func TestNavigation(t *testing.T) {
	s := screen{width: 88, height: 15, report: plan.Report{Blocked: true, Findings: []plan.Finding{{Severity: "block", Advice: "Existing files"}}}}
	for _, tab := range views {
		v := s.View().Content
		if !strings.Contains(v, "["+tab+"]") || tab == "Next steps" && !strings.Contains(v, "Existing files") {
			t.Fatal(v)
		}
		s.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	}
	s.Update(tea.WindowSizeMsg{Width: 1, Height: 1})
	s.Update(tea.KeyPressMsg{Code: tea.KeyEnd})
	s.View()
	s.Update(tea.WindowSizeMsg{Width: 88, Height: 15})
	if !strings.Contains(s.View().Content, "Blocked") {
		t.Fatal("status lost")
	}
}

func TestBootChoices(t *testing.T) {
	p, err := plan.FirstBootPlan(plan.Choices{Storage: "luks-lvm", FS: "xfs", Loader: "grub-efi", Session: "console"}, plan.KernelConfig{})
	if err != nil {
		t.Fatal(err)
	}
	s := screen{width: 92, height: 26, boot: &bootReview{FirstBoot: p}}
	key := func(code rune) { s.Update(tea.KeyPressMsg{Code: code}) }
	key('s')
	key('f')
	key('b')
	key('x')
	key('x')
	if s.boot.Choices.Storage != "luks" || s.boot.Choices.FS != "ext4" || s.boot.Choices.Loader != "grub-bios" || !strings.Contains(s.View().Content, "x-no-elogind") {
		t.Fatal(s.View().Content)
	}
	key('h')
	key('h')
	if got := s.View().Content; strings.Contains(got, "lvm2") || strings.Contains(got, "xfsprogs") || !strings.Contains(got, "grub_platforms_pc") {
		t.Fatal(got)
	}
	s.Update(tea.WindowSizeMsg{Width: 1, Height: 1})
	key('s')
	s.View()
}
