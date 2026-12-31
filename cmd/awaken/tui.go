//go:build tui

// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"golang.org/x/term"

	"github.com/airencracken/awaken/internal/plan"
)

type screen struct {
	report                      plan.Report
	boot                        *bootReview
	page, width, height, offset int
}

var views = []string{"Summary", "Target", "Archive", "Next steps"}

func (s *screen) tabs() []string {
	if s.boot != nil {
		return []string{"Summary", "Storage", "Packages", "Kernel", "Later"}
	}
	return views
}

func (s *screen) cycle(key string) {
	c := s.boot.Choices
	next := func(value string, values []string) string { return values[(slices.Index(values, value)+1)%len(values)] }
	switch key {
	case "s":
		c.Storage = next(c.Storage, plan.Storage)
	case "f":
		c.FS = next(c.FS, plan.Filesystems)
	case "b":
		c.Loader = next(c.Loader, plan.Loaders)
	case "x":
		c.Session = next(c.Session, plan.Sessions)
	}
	p, err := plan.FirstBootPlan(c, s.boot.config)
	if err != nil {
		return
	}
	s.boot.FirstBoot = p
	s.offset = 0
	if key == "x" {
		s.page = 4
	} else if s.page == 4 {
		s.page = 1
	}
}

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
			s.page, s.offset = (s.page+1)%len(s.tabs()), 0
		case "shift+tab", "left", "h":
			s.page, s.offset = (s.page+len(s.tabs())-1)%len(s.tabs()), 0
		case "s", "f", "b", "x":
			if s.boot != nil {
				s.cycle(m.String())
			}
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
	var text string
	if s.boot != nil {
		text = renderBoot(s.boot.FirstBoot, s.page)
	} else {
		text = render(s.report, s.page)
	}
	return strings.Split(ansi.Hardwrap(strings.TrimSpace(text), max(1, s.width-4), true), "\n")
}
func (s *screen) View() tea.View {
	accent := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#ffb26b"))
	warning := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#ff846d"))
	clip := func(str string) string { return ansi.Truncate(str, max(1, s.width-1), "") }
	tabs := slices.Clone(s.tabs())
	tabs[s.page] = accent.Render("[" + tabs[s.page] + "]")
	header := strings.Join(tabs, "  ")
	if ansi.StringWidth(header)+12 > s.width {
		header = tabs[s.page]
	}
	hint := "Tab views   j/k scroll   q quit"
	if s.boot != nil {
		hint = "s storage  f fs  b loader  x session  Tab views  j/k scroll  q quit"
	}
	if s.boot != nil && s.width < 78 {
		hint = "s/f/b/x  Tab  j/k  q quit"
	}
	rows := s.lines()
	first := min(s.offset, max(0, len(rows)-s.rows()))
	last := min(first+s.rows(), len(rows))
	body := []string{clip("  " + accent.Render("AWAKEN") + "   " + header), ""}
	for _, line := range rows[first:last] {
		if strings.HasPrefix(line, "Blocked") || strings.HasPrefix(line, "  BLOCK") {
			line = warning.Render(line)
		}
		if s.boot != nil {
			switch {
			case strings.HasPrefix(line, "  REVIEW"), strings.HasPrefix(line, "  CHECK-"):
				line = accent.Render(line)
			case strings.Contains(line, "  |  ") && !strings.HasPrefix(line, "Blocked"):
				line = accent.Render(line)
			}
		}
		body = append(body, clip("  "+line))
	}
	if s.boot != nil {
		c := s.boot.Choices
		body = append(body, clip("  "+accent.Render(strings.Join([]string{c.Storage, c.FS, c.Loader, c.Session}, "  |  "))))
	} else {
		body = append(body, "")
	}
	body = append(body, clip(fmt.Sprintf("  %s   %d/%d", hint, last, len(rows))))
	view := tea.NewView(strings.Join(body[:min(len(body), max(1, s.height))], "\n"))
	view.AltScreen = true
	return view
}
func interactive(ctx context.Context, r plan.Report, out io.Writer) error {
	return runScreen(ctx, &screen{report: r}, out)
}
func interactiveBoot(ctx context.Context, b *bootReview, out io.Writer) error {
	return runScreen(ctx, &screen{boot: b}, out)
}
func runScreen(ctx context.Context, s *screen, out io.Writer) error {
	f, ok := out.(*os.File)
	if !ok || !term.IsTerminal(int(f.Fd())) || !term.IsTerminal(int(os.Stdin.Fd())) {
		return errors.New("--tui requires an interactive terminal")
	}
	_, err := tea.NewProgram(s, tea.WithContext(ctx), tea.WithOutput(out)).Run()
	return err
}
