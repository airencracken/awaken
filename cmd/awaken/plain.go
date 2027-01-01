//go:build !tui

// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"context"
	"errors"
	"io"

	"github.com/airencracken/awaken/internal/plan"
)

func interactive(context.Context, plan.Report, io.Writer) error {
	return errors.New("build with make tui for interactive review")
}

func interactiveBoot(context.Context, *bootReview, io.Writer) error {
	return errors.New("build with make tui for interactive review")
}

func reviewAction(context.Context, string, bool, io.Writer) (bool, error) {
	return false, errors.New("build with make tui for interactive review")
}

func interactiveDisks(context.Context, diskReport, diskQuery, io.Writer) error {
	return errors.New("use awaken disks without --tui or build with make tui")
}

func interactiveGuide(context.Context, *interview, io.Writer) (bool, error) {
	return false, errors.New("use awaken guide without --tui or build with make tui")
}

func interactivePartition(context.Context, *partitionDraft, io.Writer) (bool, error) {
	return false, errors.New("use awaken partition without --tui or build with make tui")
}
