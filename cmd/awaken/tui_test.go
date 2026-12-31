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
