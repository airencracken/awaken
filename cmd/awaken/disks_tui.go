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
	row                          int
	sectors, tree                bool
	ctx                          context.Context
	report                       diskReport
	query                        diskQuery
	notice                       string
	index, offset, width, height int
	loading                      bool
}
type diskResult struct {
	report diskReport
	err    error
}

func interactiveDisks(ctx context.Context, r diskReport, query diskQuery, out io.Writer) error {
	return runScreen(ctx, &diskScreen{ctx: ctx, report: r, query: query, width: 80, height: 24}, out)
}
func (s *diskScreen) Init() tea.Cmd { return nil }
func (s *diskScreen) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch m := msg.(type) {
	case tea.WindowSizeMsg:
		s.width, s.height = m.Width, m.Height
	case diskResult:
		s.loading = false
		s.index, s.offset, s.row = 0, 0, 0
		s.report = m.report
		if s.partitionDisk() == nil {
			s.tree = false
		}
		s.notice = ""
		if m.err != nil {
			s.notice = fmt.Sprintf("Scan failed. %q", m.err.Error())
		}
	case tea.KeyPressMsg:
		if d := s.partitionDisk(); d != nil {
			if m.String() == "p" && !d.Image {
				s.tree = !s.tree
				s.offset = 0
				return s, nil
			}
			if !s.tree {
				count := len(d.Table.Partitions) + len(d.Table.Gaps)
				switch m.String() {
				case "u":
					s.sectors = !s.sectors
				case "j", "down":
					s.row++
				case "k", "up":
					s.row--
				case "pgdown":
					s.row += max(1, s.height-9)
				case "pgup":
					s.row -= max(1, s.height-9)
				case "g", "home":
					s.row = 0
				case "G", "end":
					s.row = count - 1
				}
				s.row = max(0, min(count-1, s.row))
			}
		}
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
				return s, func() tea.Msg { r, err := s.query.scan(s.ctx); return diskResult{r, err} }
			}
		}
	}
	if s.partitionDisk() == nil || s.tree {
		s.offset = max(0, min(s.offset, len(s.lines())-s.rows()))
	}
	return s, nil
}
func (s *diskScreen) rows() int { return max(1, s.height-5) }
func (s *diskScreen) lines() []string {
	text := "No device-backed disks are visible."
	if len(s.report.Disks) > 0 {
		d := s.report.Disks[s.index]
		if s.tree {
			d.Table = nil
		}
		text = d.text()
		if !d.Image && len(d.Blockers) == 0 {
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
func (s *diskScreen) partitionDisk() *diskView {
	if len(s.report.Disks) == 1 && s.report.Disks[0].Table != nil {
		return &s.report.Disks[0]
	}
	return nil
}

func (s *diskScreen) tableView(d *diskView) tea.View {
	t := d.Table
	rows := tableRows(t)
	height := max(s.height, 1)
	count := max(1, height-8)
	pos := max(0, min(s.row, len(rows)-1))
	start := max(0, min(pos-count/2, len(rows)-count))
	clip := func(line string) string { return ansi.Truncate(" "+line, max(1, s.width-1), "") }
	accent := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#ffb26b"))
	selected := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#11212b")).Background(lipgloss.Color("#83dbb9"))
	lines := []string{accent.Render(clip("AWAKEN  /  Read-only  /  " + safe(d.Path)))}
	for _, h := range strings.Split(tableHeader(t, s.sectors), "\n") {
		lines = append(lines, clip("  "+h))
	}
	detail := ""
	for i := start; i < min(start+count, len(rows)); i++ {
		p := rows[i]
		line := tableRow(p, t.SectorSize, s.sectors)
		if i == pos {
			lines = append(lines, selected.Render(clip("> "+line)))
			detail = partitionKind(p)
			if p.Number != 0 {
				detail += "  " + p.Type
			}
		} else {
			lines = append(lines, clip("  "+line))
		}
	}
	hint := "j/k move   u units   r refresh   q close"
	if !d.Image {
		hint += "   p device tree"
	}
	if s.notice != "" {
		detail = s.notice
	}
	warning := "Gaps may contain boot code or existing data."
	if !d.Image && len(d.Blockers) != 0 {
		warning = "Whole-disk planning blocked. Press p for mounts and the device tree."
	}
	lines = append(lines, "", clip(detail), clip(warning), clip(hint))
	v := tea.NewView(strings.Join(lines[:min(len(lines), height)], "\n"))
	v.AltScreen = true
	return v
}

func (s *diskScreen) View() tea.View {
	if d := s.partitionDisk(); d != nil && !s.tree {
		return s.tableView(d)
	}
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
	if s.tree {
		hint = "p partition table"
	} else if s.query.image != "" {
		hint = "Raw image. Partition types do not verify filesystem contents."
	} else if s.query.probe {
		hint = "Read-only samples cannot prove a disk is empty."
	}
	lines = append(lines, "", clip(hint), clip(mint.Render("j/k disk   PgUp/PgDn scroll   r refresh   q close")))
	v := tea.NewView(strings.Join(lines[:min(len(lines), max(1, s.height))], "\n"))
	v.AltScreen = true
	return v
}
