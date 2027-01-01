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

type partitionScreen struct {
	*partitionDraft
	row, width, height, kind int
	mode, input, notice      string
	sectors, accepted        bool
}

func interactivePartition(ctx context.Context, d *partitionDraft, out io.Writer) (bool, error) {
	s := &partitionScreen{partitionDraft: d, width: 80, height: 24}
	err := runScreen(ctx, s, out)
	return s.accepted, err
}

func (s *partitionScreen) Init() tea.Cmd { return nil }

func (s *partitionScreen) edit(op string, anchor uint64) {
	if err := s.apply(op); err != nil {
		s.notice = err.Error()
		return
	}
	s.mode, s.input = "", ""
	s.notice = "Applied " + op
	for i, p := range draftRows(s.table()) {
		if p.First <= anchor && anchor <= p.Last {
			s.row = i
			break
		}
	}
}

func (s *partitionScreen) changeType(dir int) {
	for {
		s.kind = (s.kind + dir + len(partTypes)) % len(partTypes)
		if _, err := typeCode(s.table().Format, partTypes[s.kind].name); err == nil {
			return
		}
	}
}

func (s *partitionScreen) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch m := msg.(type) {
	case tea.WindowSizeMsg:
		s.width, s.height = m.Width, m.Height
	case tea.KeyPressMsg:
		t := s.table()
		rows := draftRows(t)
		p := rows[s.row]
		key := m.String()
		s.notice = ""
		if key == "ctrl+c" {
			return s, tea.Quit
		}
		if s.mode != "" {
			switch key {
			case "esc":
				s.mode, s.input = "", ""
			case "y":
				switch s.mode {
				case "write":
					s.accepted = true
					return s, tea.Quit
				case "delete":
					s.edit(fmt.Sprintf("delete:%d", p.Number), p.First)
				}
			case "left", "right", "tab":
				if s.mode == "add" || s.mode == "type" {
					dir := 1
					if key == "left" {
						dir = -1
					}
					s.changeType(dir)
				}
			case "enter":
				size := s.input
				if size == "" {
					size = "rest"
				}
				switch s.mode {
				case "type":
					s.edit(fmt.Sprintf("type:%d:%s", p.Number, partTypes[s.kind].name), p.First)
				case "add":
					start := p.First
					if amount, offset, ok := strings.Cut(size, "@"); ok {
						lba, err := extent(offset, t.SectorSize)
						if err != nil || lba < p.First || lba > p.Last {
							s.notice = "Choose a start inside this gap, for example 512MiB@2MiB."
							break
						}
						start, size = lba, amount
						if size == "" {
							size = "rest"
						}
					}
					s.edit(fmt.Sprintf("add:%s:%s:%dMiB", partTypes[s.kind].name, size, start*uint64(t.SectorSize)>>20), start)
				case "resize":
					s.edit(fmt.Sprintf("resize:%d:%s", p.Number, size), p.First)
				}
			case "backspace":
				if len(s.input) > 0 {
					s.input = s.input[:len(s.input)-1]
				}
			default:
				if (s.mode == "add" || s.mode == "resize") && len(key) == 1 && strings.Contains("0123456789MGiBTrest@", key) && len(s.input) < 48 {
					s.input += key
				}
			}
			return s, nil
		}
		switch key {
		case "q", "esc":
			return s, tea.Quit
		case "j", "down":
			s.row++
		case "k", "up":
			s.row--
		case "g", "home":
			s.row = 0
		case "G", "end":
			s.row = len(rows) - 1
		case "pgup":
			s.row -= max(1, s.height-11)
		case "pgdown":
			s.row += max(1, s.height-11)
		case "s":
			s.sectors = !s.sectors
		case "u":
			s.edit("undo", p.First)
		case "ctrl+r":
			s.edit("redo", p.First)
		case "n":
			if p.Number != 0 {
				s.notice = "Move to a gap to create a partition."
			} else {
				s.mode = "add"
				s.kind = 0
			}
		case "r", "b", "d", "t":
			if p.Number == 0 {
				s.notice = "Choose a partition, or press n to fill this gap."
				break
			}
			switch key {
			case "r":
				s.mode = "resize"
			case "d":
				s.mode = "delete"
			case "b":
				s.edit(fmt.Sprintf("boot:%d", p.Number), p.First)
			case "t":
				s.mode = "type"
				for i, k := range partTypes {
					if k.mbr == p.Type || k.gpt == p.Type {
						s.kind = i
						break
					}
				}
			}
		case "w", "enter":
			if s.output == "" {
				s.accepted = true
				return s, tea.Quit
			}
			if len(t.Partitions) == 0 {
				s.notice = "Create a partition before writing the image."
				break
			}
			s.mode = "write"
		}
		s.row = max(0, min(s.row, len(draftRows(s.table()))-1))
	}
	return s, nil
}

func (s *partitionScreen) View() tea.View {
	width, height := max(1, s.width-3), max(1, s.height)
	amber := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#ffb26b"))
	mint := lipgloss.NewStyle().Foreground(lipgloss.Color("#83dbb9"))
	cursor := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#11212b")).Background(lipgloss.Color("#83dbb9"))
	clip := func(line string) string { return ansi.Truncate(line, width, "") }
	view := func(lines []string) tea.View {
		v := tea.NewView(" " + strings.Join(lines[:min(height, len(lines))], "\n "))
		v.AltScreen = true
		return v
	}
	t := s.table()
	rows := draftRows(t)
	current := rows[s.row]
	title := amber.Render(clip(fmt.Sprintf("AWAKEN   /   Partition draft     Partitions %d    Edits %d", len(t.Partitions), s.at)))
	if s.mode == "write" {
		summary, _, _ := strings.Cut(tableHeader(&t, false), "\n")
		lines := []string{title, "", clip("Create a new sparse image with this table?"), clip(summary)}
		lines = append(lines, strings.Split(ansi.Hardwrap(safe(s.output), width, true), "\n")...)
		lines = append(lines, "", clip("Metadata only. No filesystem or boot code."), mint.Render("y create   Esc return"))
		return view(lines)
	}
	var free uint64
	for _, r := range rows {
		if r.Number == 0 {
			free += r.Last - r.First + 1
		}
	}
	// Reserve a cell per extent when possible, so a small boot partition
	// remains visible next to a much larger data partition.
	var bar strings.Builder
	span := width
	if width >= 2*len(rows)-1 {
		span -= len(rows) - 1
	}
	reserve := 0
	if span >= len(rows) {
		reserve = 1
	}
	var used uint64
	drawn := 0
	total := rows[len(rows)-1].Last + 1 - rows[0].First
	for i, r := range rows {
		used += r.Last - r.First + 1
		if i > 0 && span != width {
			bar.WriteString("│")
		}
		end := (i+1)*reserve + int(float64(span-len(rows)*reserve)*float64(used)/float64(total))
		n := end - drawn
		drawn = end
		if n <= 0 {
			continue
		}
		label := "·"
		if r.Number != 0 {
			label = fmt.Sprint(r.Number)
		}
		if len([]rune(label)) > n {
			label = "+"
		}
		fill := "─"
		if r.Number == 0 {
			fill = "·"
		}
		left := (n - len([]rune(label))) / 2
		part := strings.Repeat(fill, left) + label + strings.Repeat(fill, n-left-len([]rune(label)))
		if i == s.row {
			part = cursor.Render(part)
		} else if r.Number != 0 {
			part = mint.Render(part)
		}
		bar.WriteString(part)
	}
	header := strings.Split(tableHeader(&t, s.sectors), "\n")
	space := "No space available"
	if free != 0 {
		space = diskSize(free*uint64(t.SectorSize)) + " available"
	}
	lines := []string{title, clip(header[0] + "  |  " + space), bar.String(), clip("  " + header[1])}
	count := max(1, height-10)
	start := max(0, min(s.row-count/2, len(rows)-count))
	for i := start; i < min(start+count, len(rows)); i++ {
		r := rows[i]
		line := tableRow(r, t.SectorSize, s.sectors)
		if i == s.row {
			lines = append(lines, cursor.Render(clip("> "+line)))
		} else {
			lines = append(lines, clip("  "+line))
		}
	}
	detail := fmt.Sprintf("Start %d MiB   |   %d MiB   |   1 MiB reserved at each end", current.First*uint64(t.SectorSize)>>20, (current.Last-current.First+1)*uint64(t.SectorSize)>>20)
	hint := "j/k move   n new   r resize   t type   b boot   d delete   s units"
	keys := "u undo   Ctrl+r redo   Enter print draft   q cancel"
	if s.output != "" {
		keys = "u undo   Ctrl+r redo   w review image   q cancel"
	}
	switch s.mode {
	case "add", "resize", "type":
		hint = s.mode + "  "
		if s.mode != "resize" {
			hint += "< " + partTypes[s.kind].name + " >   "
		}
		if s.mode == "add" && s.notice == "" {
			detail = fmt.Sprintf("Gap starts at %d MiB. Optional start offset, e.g. 512MiB@2MiB.", current.First*uint64(t.SectorSize)>>20)
		}
		if s.mode != "type" {
			hint += "Size  " + s.input + "_   (512MiB, 2GiB, or blank to fill)"
		}
		keys = "Enter apply   Esc cancel"
		if s.mode != "resize" {
			keys = "Left/right type   " + keys
		}
	case "delete":
		hint = fmt.Sprintf("Remove partition %d from this draft?", current.Number)
		keys = "y delete   Esc return"
	}
	if s.notice != "" {
		detail = s.notice
	}
	lines = append(lines, "", amber.Render(clip(detail)), clip(hint), mint.Render(clip(keys)))
	return view(lines)
}
