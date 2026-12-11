// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"fmt"
	"strconv"
	"text/tabwriter"

	"github.com/spf13/cobra"
)

// noneWord is what an operator types for "no group" and "no faction".
const noneWord = "none"

// groupArg reads a group id, or "none" as -1.
func groupArg(s, what string) (int, error) {
	if s == noneWord {
		return -1, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("%s must be a group id or %q, not %q", what, noneWord, s)
	}
	return n, nil
}

// factionArg reads a faction name, or "none" as the empty name.
func factionArg(s string) string {
	if s == noneWord {
		return ""
	}
	return s
}

// newPlayerAffiliationCmds are `dzo player group`, `faction` and `groups`: the Expansion group and AI
// faction of a player.
func newPlayerAffiliationCmds(t *apiTarget) []*cobra.Command {
	var expectGroup string
	group := &cobra.Command{
		Use: "group <instance> <steamid> <group-id|none> --expect <id|none>", Args: cobra.ExactArgs(3),
		Short: "Move an online player into an Expansion group, or out of every group with none; --expect is the group the player is in now",
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := groupArg(args[2], "the group")
			if err != nil {
				return err
			}
			exp, err := groupArg(expectGroup, "--expect")
			if err != nil {
				return err
			}
			c, err := t.client()
			if err != nil {
				return err
			}
			r, err := c.SetPlayerGroup(ctxOf(cmd), args[0], args[1], id, strconv.Itoa(exp))
			if err != nil {
				return err
			}
			return printResult(cmd, r)
		},
	}
	group.Flags().StringVar(&expectGroup, "expect", "", "the group id the player is in now, or none (required)")
	_ = group.MarkFlagRequired("expect") // the flag is defined on the line above

	var expectFaction string
	faction := &cobra.Command{
		Use: "faction <instance> <steamid> <name|none> --expect <name|none>", Args: cobra.ExactArgs(3),
		Short: "Set the Expansion AI faction of an online player, or remove it with none; --expect is the faction the player has now",
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := t.client()
			if err != nil {
				return err
			}
			r, err := c.SetPlayerFaction(ctxOf(cmd), args[0], args[1], factionArg(args[2]), factionArg(expectFaction))
			if err != nil {
				return err
			}
			return printResult(cmd, r)
		},
	}
	faction.Flags().StringVar(&expectFaction, "expect", "", "the faction the player has now, or none (required)")
	_ = faction.MarkFlagRequired("expect") // the flag is defined on the line above

	groups := &cobra.Command{
		Use: "groups <instance>", Short: "List the Expansion groups of an instance with their members", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := t.client()
			if err != nil {
				return err
			}
			gs, err := c.Groups(ctxOf(cmd), args[0])
			if err != nil {
				return err
			}
			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			for _, g := range gs {
				_, _ = fmt.Fprintf(tw, "%d\t%s\t%d members\n", g.ID, g.Name, len(g.Members))
				for _, m := range g.Members {
					_, _ = fmt.Fprintf(tw, "\t  %s\t%s\t%s\n", m.Rank, m.Name, m.GUID)
				}
			}
			return tw.Flush()
		},
	}
	return []*cobra.Command{group, faction, groups}
}
