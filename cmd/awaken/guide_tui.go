//go:build tui

// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

type guideScreen struct {
	*interview
	width, height, choice int
	input, notice         string
	accepted              bool
}

func interactiveGuide(ctx context.Context, w *interview, out io.Writer) (bool, error) {
	s := &guideScreen{interview: w, width: 80, height: 24}
	s.load()
	err := runScreen(ctx, s, out)
	return s.accepted, err
}

func (s *guideScreen) load() {
	s.input, s.notice = "", ""
	if qs := s.questions(); s.index < len(qs) {
		q := qs[s.index]
		s.input = *q.value
		s.choice = max(0, slices.Index(q.options, s.input))
	}
}

func (s *guideScreen) Init() tea.Cmd { return nil }

func (s *guideScreen) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch m := msg.(type) {
	case tea.WindowSizeMsg:
		s.width, s.height = m.Width, m.Height
	case tea.PasteMsg:
		if qs := s.questions(); s.index < len(qs) && len(qs[s.index].options) == 0 {
			s.insert(m.Content)
		}
	case tea.KeyPressMsg:
		s.notice = ""
		key := m.String()
		switch key {
		case "ctrl+c", "esc":
			return s, tea.Quit
		case "shift+tab", "left":
			s.index = max(0, s.index-1)
			s.load()
			return s, nil
		}
		qs := s.questions()
		if s.index == len(qs) {
			if key == "y" {
				s.accepted = true
				return s, tea.Quit
			}
			return s, nil
		}
		q := qs[s.index]
		n := len(q.options)
		if key == "enter" || key == "tab" {
			value := s.input
			if n != 0 {
				value = q.options[s.choice]
			} else if value == "" && *q.value != "" {
				if q.value == &s.machine.Subvol {
					value = "-"
				} else {
					s.notice = "Enter a value or go back."
					return s, nil
				}
			}
			if err := s.answer(value); err != nil {
				s.notice = err.Error()
			} else {
				s.load()
			}
			return s, nil
		}
		if n > 0 {
			switch key {
			case "j", "down":
				s.choice = (s.choice + 1) % n
			case "k", "up":
				s.choice = (s.choice + n - 1) % n
			default:
				if len(key) == 1 && key[0] >= '1' && int(key[0]-'1') < n {
					s.choice = int(key[0] - '1')
				}
			}
		} else {
			switch key {
			case "backspace":
				if s.input != "" {
					r := []rune(s.input)
					s.input = string(r[:len(r)-1])
				}
			case "ctrl+u":
				s.input = ""
			default:
				s.insert(m.Text)
			}
		}
	}
	return s, nil
}

func (s *guideScreen) insert(text string) {
	if len(s.input)+len(text) > 4096 || strings.IndexFunc(text, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
		s.notice = "Enter a single printable line."
		return
	}
	s.input += text
}

func (s *guideScreen) View() tea.View {
	amber := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#ffb26b"))
	mint := lipgloss.NewStyle().Foreground(lipgloss.Color("#83dbb9"))
	dim := lipgloss.NewStyle().Foreground(lipgloss.Color("#99a9ba"))
	width := max(1, s.width-4)
	qs := s.questions()
	top := "AWAKEN    /    Gentoo amd64 OpenRC"
	lines := []string{amber.Render(top), ""}
	hint := "Enter next   Left back   Esc cancel"
	if s.index == len(qs) {
		lines = append(lines, mint.Render("Review your machine"), "")
		for _, q := range qs {
			value := *q.value
			if value == "" {
				value = "/"
			}
			lines = append(lines, fmt.Sprintf("%-20s %s", q.title, value))
		}
		lines = append(lines, "", "Build the plan without changing the system?")
		hint = "y build plan   Left back   Esc cancel"
	} else {
		q := qs[s.index]
		lines = append(lines, fmt.Sprintf("%02d   %s", s.index+1, mint.Render(q.title)), "")
		if len(q.options) > 0 {
			hint = "j/k select   " + hint
			for i, value := range q.options {
				line := fmt.Sprintf("%d  %s", i+1, value)
				if i == s.choice {
					line = amber.Render("> " + line)
				} else {
					line = "  " + line
				}
				lines = append(lines, line)
			}
		} else {
			lines = append(lines, "> "+ansi.TruncateLeft(s.input, max(0, ansi.StringWidth(s.input)-width+4), "")+"_")
			hint += "   Ctrl+U clear"
		}
		lines = append(lines, "")
		lines = append(lines, strings.Split(ansi.Wordwrap(q.help, width, ""), "\n")...)
		if q.value == &s.root {
			if l, err := s.machine.Choices().Layout(s.disk, s.input); err == nil {
				lines = append(lines, "", mint.Render(capacity(l)))
			}
		}
		lines = append(lines, "", dim.Render(handbook+q.chapter))
		if s.index >= 2 && len(lines)+6 <= s.height {
			lines = append(lines, "")
			lines = append(lines, strings.Split(s.summary(), "\n")...)
		}
	}
	lines = lines[:min(len(lines), max(0, s.height-2))]
	lines = append(lines, amber.Render(s.notice), mint.Render(hint))
	for i, l := range lines {
		lines[i] = ansi.Truncate("  "+l, max(0, s.width-1), "")
	}
	v := tea.NewView(strings.Join(lines[:min(len(lines), max(1, s.height))], "\n"))
	v.AltScreen = true
	return v
}
