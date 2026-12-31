//go:build tui

// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"golang.org/x/term"

	"github.com/airencracken/awaken/internal/plan"
)

type screen struct {
	report                      plan.Report
	page, width, height, offset int
}

var views = []string{"Summary", "Target", "Archive", "Next steps"}

func (s *screen) Init() tea.Cmd { return nil }
func (s *screen) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch m := msg.(type) {
	case tea.WindowSizeMsg:
		s.width, s.height = m.Width, m.Height
	case tea.KeyPressMsg:
		switch m.String() {
		case "q", "esc", "ctrl+c":
			return s, tea.Quit
		case "tab", "right", "l":
			s.page, s.offset = (s.page+1)%len(views), 0
		case "shift+tab", "left", "h":
			s.page, s.offset = (s.page+len(views)-1)%len(views), 0
		case "j", "down":
			s.offset++
		case "k", "up":
			s.offset--
		case "pgdown":
			s.offset += s.rows()
		case "pgup":
			s.offset -= s.rows()
		case "home", "g":
			s.offset = 0
		case "end", "G":
			s.offset = 1 << 30
		}
	}
	s.offset = max(0, min(s.offset, len(s.lines())-s.rows()))
	return s, nil
}
func (s *screen) rows() int { return max(1, s.height-5) }
func (s *screen) lines() []string {
	return strings.Split(ansi.Hardwrap(strings.TrimSpace(render(s.report, s.page)), max(1, s.width-4), true), "\n")
}
func (s *screen) View() tea.View {
	accent := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#ffb26b"))
	warning := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#ff846d"))
	clip := func(str string) string { return ansi.Truncate(str, max(1, s.width-1), "") }
	tabs := append([]string{}, views...)
	tabs[s.page] = accent.Render("[" + views[s.page] + "]")
	header := strings.Join(tabs, "  ")
	if s.width < 56 {
		header = tabs[s.page]
	}
	rows := s.lines()
	first := min(s.offset, max(0, len(rows)-s.rows()))
	last := min(first+s.rows(), len(rows))
	body := []string{clip("  " + accent.Render("AWAKEN") + "   " + header), ""}
	for _, line := range rows[first:last] {
		if strings.HasPrefix(line, "Blocked") || strings.HasPrefix(line, "  BLOCK") {
			line = warning.Render(line)
		}
		body = append(body, clip("  "+line))
	}
	body = append(body, "", clip(fmt.Sprintf("  Tab views   j/k scroll   q quit    %d/%d", last, len(rows))))
	view := tea.NewView(strings.Join(body[:min(len(body), max(1, s.height))], "\n"))
	view.AltScreen = true
	return view
}
func interactive(ctx context.Context, r plan.Report, out io.Writer) error {
	f, ok := out.(*os.File)
	if !ok || !term.IsTerminal(int(f.Fd())) || !term.IsTerminal(int(os.Stdin.Fd())) {
		return errors.New("--tui requires an interactive terminal")
	}
	_, err := tea.NewProgram(&screen{report: r}, tea.WithContext(ctx), tea.WithOutput(out)).Run()
	return err
}
