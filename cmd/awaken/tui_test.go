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
	key('t')
	if s.boot.Choices.Table != "mbr" {
		t.Fatal(s.View().Content)
	}
	key('b')
	key('b')
	if s.boot.Choices.Loader != "grub-efi" || s.boot.Choices.Table != "gpt" {
		t.Fatal(s.View().Content)
	}
	key('b')
	s.Update(tea.WindowSizeMsg{Width: 1, Height: 1})
	key('s')
	s.View()
}

func TestKernelChoiceAndHandoff(t *testing.T) {
	p, err := plan.FirstBootPlan(plan.Choices{Storage: "luks", FS: "xfs", Loader: "grub-efi", Session: "console", Tree: "/trusted tree"}, plan.KernelConfig{})
	if err != nil {
		t.Fatal(err)
	}
	s := screen{width: 100, height: 35, ctx: t.Context(), boot: &bootReview{FirstBoot: p}}
	key := func(k rune) tea.Cmd { _, cmd := s.Update(tea.KeyPressMsg{Code: k}); return cmd }
	t.Setenv("PATH", t.TempDir())
	if key('v') != nil || s.confirm {
		t.Fatal("live tools from binary mode")
	}
	key('c')
	if s.page != 3 || s.boot.Choices.Kernel != "custom" || !strings.Contains(s.View().Content, "w watch") {
		t.Fatal(s.View().Content)
	}
	for _, k := range "wei" {
		if key(k) != nil || !strings.Contains(s.View().Content, "maize on PATH") {
			t.Fatal(s.View().Content)
		}
	}
	if key('v') != nil || !s.confirm || !strings.Contains(s.View().Content, "trusted tree") {
		t.Fatal(s.View().Content)
	}
	if key('n') != nil || s.confirm {
		t.Fatal("cancel")
	}
	key('v')
	if key('y') != nil || s.confirm || !strings.Contains(s.View().Content, "maize on PATH") {
		t.Fatal("missing maize")
	}
	key('c')
	if s.boot.Choices.Kernel != "binary" || s.boot.Tools.Edit != nil || s.boot.Choices.Storage != "luks" || s.boot.Choices.FS != "xfs" {
		t.Fatal(s.boot.Choices)
	}
}

func TestDeploymentConfirmation(t *testing.T) {
	for _, apply := range []bool{false, true} {
		s := screen{width: 90, height: 15, action: "Check the destination", applying: apply}
		if !strings.Contains(s.View().Content, "Check the destination") {
			t.Fatal(s.View().Content)
		}
		s.Update(tea.KeyPressMsg{Code: 'y'})
		if s.approved != apply {
			t.Fatal("confirmation ignored apply mode")
		}
	}
}

func TestInitramfsChoice(t *testing.T) {
	p, err := plan.FirstBootPlan(plan.Choices{Storage: "luks-lvm", FS: "xfs", Loader: "grub-efi", Session: "console"}, plan.KernelConfig{})
	if err != nil {
		t.Fatal(err)
	}
	s := screen{width: 100, height: 28, boot: &bootReview{FirstBoot: p}}
	key := func(k rune) { s.Update(tea.KeyPressMsg{Code: k}) }
	key('d')
	if s.boot.Choices.Initramfs != "reuse" {
		t.Fatal(s.boot.Choices)
	}
	key('c')
	if !strings.Contains(s.View().Content, "d initramfs") || s.boot.Choices.Initramfs != "maize" {
		t.Fatal(s.View().Content)
	}
	key('d')
	if s.boot.Choices.Initramfs != "dracut" || !strings.Contains(s.View().Content, "dracut builds") {
		t.Fatal(s.View().Content)
	}
	key('c')
	key('c')
	if s.boot.Choices.Initramfs != "dracut" {
		t.Fatal("lost preference")
	}
	key('d')
	if s.boot.Choices.Initramfs != "genkernel" || !strings.Contains(s.View().Content, "genkernel builds") {
		t.Fatal(s.View().Content)
	}
	key('d')
	if s.boot.Choices.Initramfs != "maize" {
		t.Fatal(s.boot.Choices)
	}
}

func TestInitChoice(t *testing.T) {
	p, err := plan.FirstBootPlan(plan.Choices{Storage: "plain", FS: "xfs", Loader: "grub-efi", Session: "x-no-elogind"}, plan.KernelConfig{})
	if err != nil {
		t.Fatal(err)
	}
	s := screen{width: 110, height: 30, boot: &bootReview{FirstBoot: p}}
	s.Update(tea.KeyPressMsg{Code: 'a'})
	if s.boot.Choices.Init != "systemd" || s.boot.Choices.Session != "console" || !strings.Contains(s.View().Content, "systemd") || !strings.Contains(command(s.boot.Tools.Guided), "--init systemd") {
		t.Fatal(s.View().Content)
	}
	s.Update(tea.KeyPressMsg{Code: 'x'})
	if s.boot.Choices.Session != "console" {
		t.Fatal(s.boot)
	}
	s.Update(tea.KeyPressMsg{Code: 'a'})
	if s.boot.Choices.Init != "openrc" || strings.Contains(command(s.boot.Tools.Guided), "systemd") {
		t.Fatal(s.boot)
	}
}
