// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"regexp"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
)

// designReference matches the references to the internal design documents that
// must not appear in the help: the section sign, the chapter and decision
// numbers of IMPLEMENTATION_PLAN.md (D7, C20, F3) and its requirement IDs
// (FR-12, NFR-03). A reader of the help has no such document.
var designReference = regexp.MustCompile(`§|\b(?:[DFC][0-9]{1,2}|N?FR-[0-9]{1,2}[a-z]?)\b`)

// TestHelpTextHasNoDesignReferences walks the command tree and fails on a help
// string that points into the design documents instead of saying what the
// command does.
func TestHelpTextHasNoDesignReferences(t *testing.T) {
	var walk func(cmd *cobra.Command)
	walk = func(cmd *cobra.Command) {
		path := cmd.CommandPath()
		for _, field := range []struct{ name, text string }{
			{"Use", cmd.Use},
			{"Short", cmd.Short},
			{"Long", cmd.Long},
			{"Example", cmd.Example},
		} {
			assert.NotRegexp(t, designReference, field.text, "%s: %s mentions a design document", path, field.name)
		}
		for _, flags := range []*pflag.FlagSet{cmd.Flags(), cmd.PersistentFlags()} {
			flags.VisitAll(func(f *pflag.Flag) {
				assert.NotRegexp(t, designReference, f.Usage, "%s: --%s mentions a design document", path, f.Name)
			})
		}
		for _, child := range cmd.Commands() {
			walk(child)
		}
	}
	walk(newRootCmd())
}
