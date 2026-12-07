// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/bzed/dayz-server-operator/internal/mission"
)

func newMissionCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "mission",
		Short: "Render, apply and roll back the mission files of an instance",
	}
	cmd.AddCommand(newMissionDiffCmd(), newMissionApplyCmd(), newMissionUpdateCmd(), newMissionInitCmd(), newMissionStatusCmd(), newMissionRollbackCmd(), newMissionReinitCmd())
	return cmd
}

func splitCommaList(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, ",")
}

func printPlan(cmd *cobra.Command, plan mission.Plan) {
	out := cmd.OutOrStdout()
	symbol := map[mission.Action]string{
		mission.ActionNew:       "+",
		mission.ActionUpdate:    "~",
		mission.ActionDrift:     "!",
		mission.ActionObsolete:  "-",
		mission.ActionUnchanged: " ",
	}
	for _, e := range plan.Entries {
		if e.Action == mission.ActionUnchanged {
			continue
		}
		_, _ = fmt.Fprintf(out, "%s %s (%s)\n", symbol[e.Action], e.Path, e.Action)
	}
	if plan.Empty() {
		_, _ = fmt.Fprintln(out, "no changes")
	}
}

func printReport(cmd *cobra.Command, report mission.Report) {
	out := cmd.OutOrStdout()
	_, _ = fmt.Fprintf(out, "written: %d, drifted: %d, obsolete: %d\n", len(report.Written), len(report.Drifted), len(report.Obsolete))
	for _, e := range report.Drifted {
		_, _ = fmt.Fprintf(out, "warning: drift on %s (backed up before overwrite)\n", e.Path)
	}
}

func newMissionDiffCmd() *cobra.Command {
	var manifestPath, unmanaged string
	cmd := &cobra.Command{
		Use:   "diff <staging-dir> <live-dir>",
		Short: "Show the apply plan without touching the live mission (dry-run)",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			m, err := mission.LoadManifest(manifestPath)
			if err != nil {
				return err
			}
			plan, err := mission.Classify(args[0], args[1], m, splitCommaList(unmanaged))
			if err != nil {
				return err
			}
			printPlan(cmd, plan)
			return nil
		},
	}
	cmd.Flags().StringVar(&manifestPath, "manifest", "", "path to the mission manifest file (required)")
	cmd.Flags().StringVar(&unmanaged, "unmanaged", "", "comma-separated unmanaged glob patterns")
	_ = cmd.MarkFlagRequired("manifest")
	return cmd
}

func newMissionApplyCmd() *cobra.Command {
	var manifestPath, unmanaged, filehistoryDir string
	var keepHistory int
	cmd := &cobra.Command{
		Use:   "apply <staging-dir> <live-dir>",
		Short: "Classify and apply staging onto the live mission, in place",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			m, err := mission.LoadManifest(manifestPath)
			if err != nil {
				return err
			}
			plan, err := mission.Classify(args[0], args[1], m, splitCommaList(unmanaged))
			if err != nil {
				return err
			}
			report, err := mission.Apply(plan, args[0], args[1], filehistoryDir, m, mission.Options{KeepFileHistory: keepHistory})
			if err != nil {
				return err
			}
			if err := m.Save(manifestPath); err != nil {
				return err
			}
			printReport(cmd, report)
			return nil
		},
	}
	cmd.Flags().StringVar(&manifestPath, "manifest", "", "path to the mission manifest file (required)")
	cmd.Flags().StringVar(&unmanaged, "unmanaged", "", "comma-separated unmanaged glob patterns")
	cmd.Flags().StringVar(&filehistoryDir, "filehistory", "", "directory for pre-overwrite file backups (required)")
	cmd.Flags().IntVar(&keepHistory, "keep-history", mission.DefaultKeepFileHistory, "number of filehistory generations to keep")
	_ = cmd.MarkFlagRequired("manifest")
	_ = cmd.MarkFlagRequired("filehistory")
	return cmd
}

// idLabel is the short name of a source version: eight characters of a commit, or the build.
func idLabel(i mission.Identity) string {
	if i.Install {
		return i.Build
	}
	if len(i.Commit) > 8 {
		return i.Commit[:8]
	}
	return i.Commit
}

func mib(n int64) string { return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20)) }

// printUpdate prints what a fetch of the pristine mission changed.
func printUpdate(cmd *cobra.Command, u *mission.Update) {
	out := cmd.OutOrStdout()
	for _, w := range u.Warnings {
		_, _ = fmt.Fprintf(out, "  warning: %s\n", w)
	}
	newLabel := idLabel(u.New)
	if !u.First && u.Old != nil && len(u.Changes) == 0 && idLabel(*u.Old) == newLabel {
		_, _ = fmt.Fprintf(out, "mission source: unchanged (%s)\n", newLabel)
		return
	}
	if u.New.Install {
		_, _ = fmt.Fprintf(out, "mission source: install %s %s\n", u.New.Build, u.New.Path)
	} else {
		_, _ = fmt.Fprintf(out, "mission source: %s %s\n", u.New.Git, u.New.Ref)
	}
	if u.First {
		_, _ = fmt.Fprintf(out, "  first fetch, %d file(s)\n", len(u.Changes)+u.Unchanged)
		return
	}
	old := "unknown"
	if u.Old != nil {
		old = idLabel(*u.Old)
	}
	_, _ = fmt.Fprintf(out, "  %s \u2192 %s\n", old, newLabel)
	for _, c := range u.Changes {
		detail := ""
		switch {
		case c.Kind == "changed" && c.Binary:
			detail = mib(c.OldSize) + " \u2192 " + mib(c.NewSize)
		case c.Kind == "changed":
			detail = fmt.Sprintf("+%d \u2212%d", c.Added, c.Removed)
		}
		_, _ = fmt.Fprintf(out, "  %-8s %-40s %s\n", c.Kind, c.Path, detail)
	}
	_, _ = fmt.Fprintf(out, "  %d file(s) unchanged\n", u.Unchanged)
}
