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
	customInitramfs             string
	action                      string
	applying, approved          bool
	ctx                         context.Context
	confirm                     bool
	notice                      string
	report                      plan.Report
	boot                        *bootReview
	page, width, height, offset int
}

var views = []string{"Summary", "Target", "Archive", "Next steps"}

func (s *screen) tabs() []string {
	if s.action != "" {
		if !s.applying {
			return []string{"Read-only review"}
		}
		return []string{"Deployment review"}
	}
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
		if c.Loader == "grub-efi" {
			c.Table = "gpt"
		}
	case "t":
		if c.Loader == "grub-efi" {
			s.notice = "Press b to choose a BIOS loader before selecting MBR."
			return
		}
		c.Table = next(c.TableType(), plan.Tables)
	case "c":
		if c.Kernel == "custom" {
			s.customInitramfs = c.Initramfs
		}
		c.Kernel = next(c.Kernel, plan.Kernels)
		c.Initramfs = ""
		if c.Kernel == "custom" {
			c.Initramfs = s.customInitramfs
		}
	case "d":
		if c.Kernel != "custom" {
			s.notice = "Binary kernels reuse their image. Press c to choose a custom kernel."
			return
		}
		c.Initramfs = next(c.Initramfs, []string{"maize", "dracut", "genkernel"})
	case "a":
		c.Init = next(c.Init, []string{"openrc", "systemd"})
		if c.Init == "systemd" {
			c.Session = "console"
		}
	case "x":
		if c.Init == "systemd" {
			s.notice = "Plan systemd desktops with logind after the first console boot."
			return
		}
		c.Session = next(c.Session, plan.Sessions)
	}
	p, err := plan.FirstBootPlan(c, s.boot.config)
	if err != nil {
		return
	}
	s.boot.FirstBoot = p
	s.offset = 0
	if key == "c" || key == "d" {
		s.page = 3
	} else if key == "x" {
		s.page = 4
	} else if s.page == 4 {
		s.page = 1
	}
}

func (s *screen) Init() tea.Cmd { return nil }
func (s *screen) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch m := msg.(type) {
	case toolResult:
		s.notice = m.message
	case tea.WindowSizeMsg:
		s.width, s.height = m.Width, m.Height
	case tea.KeyPressMsg:
		s.notice = ""
		if s.action != "" && s.applying && m.String() == "y" {
			s.approved = true
			return s, tea.Quit
		}
		if s.confirm {
			s.confirm = false
			if m.String() == "y" {
				return s, s.openTool(s.boot.Tools.Edit)
			}
			return s, nil
		}
		switch m.String() {
		case "w", "e", "i", "v":
			if s.boot == nil {
				break
			}
			s.page, s.offset = 3, 0
			tools := s.boot.Tools
			switch m.String() {
			case "w":
				return s, s.openTool(tools.Watch)
			case "e":
				return s, s.openTool(tools.Review)
			}
			if s.boot.Choices.Kernel != "custom" {
				s.notice = "Press c to select a custom kernel first."
			} else if m.String() == "i" {
				return s, s.openTool(tools.Trim)
			} else {
				s.confirm = true
			}
		case "q", "esc", "ctrl+c":
			return s, tea.Quit
		case "tab", "right", "l":
			s.page, s.offset = (s.page+1)%len(s.tabs()), 0
		case "shift+tab", "left", "h":
			s.page, s.offset = (s.page+len(s.tabs())-1)%len(s.tabs()), 0
		case "s", "f", "b", "t", "x", "c", "d", "a":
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
	if s.action != "" {
		text = s.action
	} else if s.confirm {
		text = "Run build tools from this trusted source tree?\n\n" + command(s.boot.Tools.Edit) + " --tui\n\nReview staged edits with p and effects with v. Only w with an output path saves a new fragment."
	} else if s.boot != nil {
		text = renderBoot(s.boot.FirstBoot, s.page)
	} else {
		text = render(s.report, s.page)
	}
	if s.notice != "" {
		text = s.notice + "\n" + text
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
	if s.action != "" {
		hint = "j/k scroll   q close"
		if s.applying {
			hint = "y apply   j/k scroll   q cancel"
		}
	}
	if s.boot != nil {
		hint = "s storage  f fs  b loader  t table  a init  c kernel  x session  Tab views  j/k  q quit"
	}
	if s.boot != nil && s.width < 78 {
		hint = "s/f/b  t table  a init  c kernel  x session  Tab  j/k  q quit"
	}
	if s.boot != nil && s.page == 3 {
		hint = "c kernel  w watch  e evidence  Tab views  j/k  q quit"
		if s.boot.Choices.Kernel == "custom" {
			hint = "c kernel  d initramfs  w watch  e evidence  i unobserved  v edit  Tab  q quit"
		}
	}
	if s.confirm {
		hint = "y run trusted Kconfig   any other key cancels"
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
		body = append(body, clip("  "+accent.Render(strings.Join([]string{c.Init, c.Kernel, c.Initramfs, c.Storage, c.FS, c.Loader, c.Table, c.Session}, "  |  "))))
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
	return runScreen(ctx, &screen{boot: b, ctx: ctx}, out)
}
func runScreen(ctx context.Context, s tea.Model, out io.Writer) error {
	f, ok := out.(*os.File)
	if !ok || !term.IsTerminal(int(f.Fd())) || !term.IsTerminal(int(os.Stdin.Fd())) {
		return errors.New("--tui requires an interactive terminal")
	}
	_, err := tea.NewProgram(s, tea.WithContext(ctx), tea.WithOutput(out)).Run()
	return err
}

type toolResult struct{ message string }

// Suspend the planner while Maize owns the terminal. Never execute the
// package previews or parse shell syntax from a displayed command.
func (s *screen) openTool(argv []string) tea.Cmd {
	args := append(slices.Clone(argv[2:]), "--tui")
	cmd, err := maizeCommand(s.ctx, args)
	if err != nil {
		s.notice = err.Error()
		return nil
	}
	var diag strings.Builder
	cmd.Stderr = &diag
	return tea.ExecProcess(cmd, func(err error) tea.Msg {
		if err != nil {
			msg := strings.TrimSpace(diag.String())
			if msg == "" {
				msg = err.Error()
			}
			return toolResult{"Maize failed. " + fmt.Sprintf("%q", msg)}
		}
		return toolResult{"Back in the planner. The input configuration and its checks are unchanged."}
	})
}

func reviewAction(ctx context.Context, text string, apply bool, out io.Writer) (bool, error) {
	if apply {
		text = strings.TrimSuffix(text, "Preview only. Use --apply to proceed.\n")
	}
	s := &screen{action: text, applying: apply}
	err := runScreen(ctx, s, out)
	return s.approved, err
}
