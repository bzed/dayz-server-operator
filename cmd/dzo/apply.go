// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/bzed/dayz-server-operator/internal/config"
	"github.com/bzed/dayz-server-operator/internal/control"
	"github.com/bzed/dayz-server-operator/internal/units"
)

// siteUnits gives dzo serve the options of dzo units sync, which reads the configuration anew.
func siteUnits(configPath string) func() (units.Options, error) {
	return func() (units.Options, error) {
		cfg, err := config.Load(configPath)
		if err != nil {
			return units.Options{}, err
		}
		abs, err := filepath.Abs(configPath) // as jobs.Launcher.StartUnit gives it to the sync, which writes it to the units
		if err != nil {
			return units.Options{}, err
		}
		return unitOptions(cfg, abs, "", ""), nil
	}
}

// errEnded is the error of an apply that got a signal, whether or not a step has noticed.
var errEnded = errors.New("the apply was ended by a signal before it was complete")

// withResult runs the sync of the service that dzo serve starts for an apply (control.Control.Apply), and writes
// its result to a file. Neither the output nor the error has a secret. A signal, which also is the time limit of
// the service, ends the sync, and its result says so.
func withResult(cmd *cobra.Command, configPath, file string, sync func() error) error {
	ctx, stop := interruptible(cmd)
	defer stop()
	cmd.SetContext(ctx)
	cfg, err := config.Load(configPath)
	if err != nil { // sync says so
		cfg = &config.Config{}
	}
	scrub := scrubberOfAll(cfg)
	var output bytes.Buffer
	log := &jobLog{out: io.MultiWriter(cmd.OutOrStdout(), &output), scrub: scrub}
	cmd.SetOut(log)
	cmd.SetErr(log)
	err = sync()
	if ctx.Err() != nil {
		err = errors.Join(err, errEnded)
	}
	if err != nil {
		err = &scrubbed{scrub(err.Error()), err}
		_, _ = fmt.Fprintf(&output, "error: %v\n", err) // a buffer takes everything
	}
	if werr := control.FinishApply(file, time.Now(), output.String(), err); werr != nil {
		return errors.Join(err, werr)
	}
	return err
}
