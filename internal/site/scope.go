// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package site

import (
	"errors"
	"slices"
	"strings"
	"syscall"
)

// ScopeError says whose error it is: that of the server Instance, or with "" that of the whole installation or
// of several servers. Its text is that of Err.
type ScopeError struct {
	Instance string
	Err      error
}

func (e *ScopeError) Error() string { return e.Err.Error() }
func (e *ScopeError) Unwrap() error { return e.Err }

// TextFor is the text of err for a reader who may only know about the server instance: other stands for each
// ScopeError in it that is not about that server, unless the host is to blame: then it is what is wrong with
// that, without the path. all reports that nothing was left out.
func TextFor(instance string, err error, other string) (text string, all bool) {
	text = textFor(instance, err, other)
	return text, text == err.Error()
}

// hidden is the text of an error that is not for the reader.
func hidden(err error, other string) string {
	for _, host := range []syscall.Errno{syscall.ENOSPC, syscall.EDQUOT, syscall.EROFS, syscall.EACCES, syscall.EIO} {
		if errors.Is(err, host) {
			return "the host has an error: " + host.Error()
		}
	}
	return other
}

func textFor(instance string, err error, other string) string {
	if s, ok := err.(*ScopeError); ok { //nolint:errorlint // the tree is walked here
		if s.Instance != instance || instance == "" {
			return hidden(s, other)
		}
		return textFor(instance, s.Err, other)
	}
	var causes []error
	switch e := err.(type) { //nolint:errorlint // as above
	case interface{ Unwrap() error }:
		if cause := e.Unwrap(); cause != nil {
			causes = []error{cause}
		}
	case interface{ Unwrap() []error }:
		causes = e.Unwrap()
	}
	full := err.Error()
	var was, now []string
	for _, cause := range causes {
		was, now = append(was, cause.Error()), append(now, textFor(instance, cause, other))
	}
	switch {
	case slices.Equal(was, now):
		return full
	case full == strings.Join(was, "\n"): // errors.Join: once is enough
		var lines []string
		for _, l := range now {
			if !slices.Contains(lines, l) {
				lines = append(lines, l)
			}
		}
		return strings.Join(lines, "\n")
	}
	// The texts of the causes are in that of err, in their order.
	var out strings.Builder
	for i := range was {
		before, after, found := strings.Cut(full, was[i])
		if !found {
			return hidden(err, other) // reworded, so nobody knows what it says
		}
		out.WriteString(before + now[i])
		full = after
	}
	return out.String() + full
}
