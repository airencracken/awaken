//go:build tui

// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"context"
	"fmt"
	"io"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

type diskScreen struct {
	ctx                          context.Context
	report                       diskReport
	filter, notice               string
	index, offset, width, height int
	loading, probe               bool
}
type diskResult struct {
	report diskReport
	err    error
}

func interactiveDisks(ctx context.Context, r diskReport, selected string, probe bool, out io.Writer) error {
	return runScreen(ctx, &diskScreen{ctx: ctx, report: r, filter: selected, probe: probe, width: 80, height: 24}, out)
}
func (s *diskScreen) Init() tea.Cmd { return nil }
func (s *diskScreen) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch m := msg.(type) {
	case tea.WindowSizeMsg:
		s.width, s.height = m.Width, m.Height
	case diskResult:
		s.loading = false
		s.index, s.offset = 0, 0
		s.report = m.report
		s.notice = ""
		if m.err != nil {
			s.notice = fmt.Sprintf("Scan failed. %q", m.err.Error())
		}
	case tea.KeyPressMsg:
		switch m.String() {
		case "q", "esc", "ctrl+c":
			return s, tea.Quit
		case "j", "down", "right", "tab", "k", "up", "left", "shift+tab":
			if n := len(s.report.Disks); n > 0 {
				step := 1
				switch m.String() {
				case "k", "up", "left", "shift+tab":
					step = -1
				}
				s.index, s.offset = (s.index+step+n)%n, 0
			}
		case "pgdown":
			s.offset += s.rows()
		case "pgup":
			s.offset -= s.rows()
		case "g", "home":
			s.offset = 0
		case "G", "end":
			s.offset = 1 << 30
		case "r":
			if !s.loading {
				s.loading = true
				s.notice = "Reading storage again..."
				return s, func() tea.Msg { r, err := scanDisks(s.ctx, s.filter, s.probe); return diskResult{r, err} }
			}
		}
	}
	s.offset = max(0, min(s.offset, len(s.lines())-s.rows()))
	return s, nil
}
func (s *diskScreen) rows() int { return max(1, s.height-5) }
func (s *diskScreen) lines() []string {
	text := "No device-backed disks are visible."
	if len(s.report.Disks) > 0 {
		d := s.report.Disks[s.index]
		text = d.text()
		if len(d.Blockers) == 0 {
			text += "\nUse the exact path with guide --disk to preview capacity."
		}
	}
	for _, w := range s.report.Warnings {
		text += "\n" + safe(w)
	}
	if s.notice != "" {
		text = s.notice + "\n" + text
	}
	return strings.Split(ansi.Hardwrap(text, max(1, s.width-4), true), "\n")
}
func (s *diskScreen) View() tea.View {
	amber := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#ffb26b"))
	mint := lipgloss.NewStyle().Foreground(lipgloss.Color("#83dbb9"))
	warning := lipgloss.NewStyle().Foreground(lipgloss.Color("#ff846d"))
	width := max(1, s.width-3)
	clip := func(line string) string { return ansi.Truncate("  "+line, width, "") }
	n := len(s.report.Disks)
	header := fmt.Sprintf("AWAKEN    /    Storage    %d of %d    |    Read-only", min(s.index+1, n), n)
	lines := []string{clip(amber.Render(header)), ""}
	body := s.lines()
	end := min(len(body), s.offset+s.rows())
	for _, line := range body[s.offset:end] {
		switch {
		case strings.Contains(line, "blocked.") || strings.HasPrefix(line, "Scan failed"):
			line = warning.Render(line)
		case strings.HasPrefix(line, "/dev/"):
			line = mint.Render(line)
		case strings.Contains(line, "active swap") || strings.Contains(line, "->"):
			line = amber.Render(line)
		}
		lines = append(lines, clip(line))
	}
	hint := "Cached signatures may be missing or stale."
	if s.probe {
		hint = "Read-only samples cannot prove a disk is empty."
	}
	lines = append(lines, "", clip(hint), clip(mint.Render("j/k disk   PgUp/PgDn scroll   r refresh   q close")))
	v := tea.NewView(strings.Join(lines[:min(len(lines), max(1, s.height))], "\n"))
	v.AltScreen = true
	return v
}
