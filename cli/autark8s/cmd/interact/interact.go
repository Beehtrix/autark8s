// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// Package interact holds the rules every command follows for prompts, flags and confirmation.
package interact

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"
)

// ErrNotApplied says a change was not made: the answer was no, or there was no terminal to ask on and no --apply.
var ErrNotApplied = errors.New("not applied")

// asTerminal is a reader that says it is a terminal.
type asTerminal struct{ io.Reader }

func (asTerminal) IsTerminal() bool { return true }

// AsTerminal returns r as a terminal, for a test that answers prompts.
func AsTerminal(r io.Reader) io.Reader { return asTerminal{r} }

func isTerminal(r io.Reader) bool {
	switch r := r.(type) {
	case interface{ IsTerminal() bool }:
		return r.IsTerminal()
	case *os.File:
		return term.IsTerminal(int(r.Fd()))
	}
	return false
}

// AddApply adds --apply to cmd.
func AddApply(cmd *cobra.Command) {
	cmd.Flags().Bool("apply", false, "make the change without asking; outside a terminal the change is made only with it")
}

// AddConfirm adds --confirm to cmd.
func AddConfirm(cmd *cobra.Command) {
	cmd.Flags().StringSlice("confirm", nil, "the name of a target to destroy, as a person would type it; give it once for each target")
}

// Session is one command's conversation with the person: its flags, input, prompts and whether input is a terminal.
type Session struct {
	cmd      *cobra.Command
	in       *bufio.Reader
	terminal bool
}

// New returns the session of cmd, on its input and its error output.
func New(cmd *cobra.Command) *Session {
	in := cmd.InOrStdin()
	return &Session{cmd: cmd, in: bufio.NewReader(in), terminal: isTerminal(in)}
}

// Terminal says whether the session may prompt.
func (s *Session) Terminal() bool { return s.terminal }

// Value is one value a command needs: a flag or an argument.
type Value struct {
	// Name is how a message names the value: --region or <name>.
	Name string
	// Prompt is what a prompt asks for.
	Prompt string
	// Check refuses an answer, saying why; nil accepts any.
	Check func(answer string) error

	given bool
	set   func(answer string) error
}

// Flag is the value of flag name of cmd.
func Flag(cmd *cobra.Command, name, prompt string) Value {
	return Value{Name: "--" + name, Prompt: prompt, given: cmd.Flags().Changed(name), set: func(a string) error { return cmd.Flags().Set(name, a) }}
}

// Arg is an argument that is given when *dst is not empty.
func Arg(name, prompt string, dst *string) Value {
	return Value{Name: "<" + name + ">", Prompt: prompt, given: *dst != "", set: func(a string) error { *dst = a; return nil }}
}

// Fill makes sure every required value and at least one of the alternatives is given. Without a terminal it
// returns one error naming all that are missing; with one it asks for them.
func (s *Session) Fill(required, oneOf []Value) error {
	missing := slices.DeleteFunc(slices.Clone(required), func(v Value) bool { return v.given })
	needOne := len(oneOf) > 0 && !slices.ContainsFunc(oneOf, func(v Value) bool { return v.given })
	if len(missing) == 0 && !needOne {
		return nil
	}
	if !s.terminal {
		var parts []string
		if len(missing) > 0 {
			parts = append(parts, "missing "+names(missing))
		}
		if needOne {
			parts = append(parts, "give at least one of "+names(oneOf))
		}
		return errors.New(strings.Join(parts, "; "))
	}
	for _, v := range missing {
		if _, err := s.ask(v, false); err != nil {
			return err
		}
	}
	for needOne {
		for _, v := range oneOf {
			answered, err := s.ask(v, true)
			if err != nil {
				return err
			}
			needOne = needOne && !answered
		}
		if needOne {
			fmt.Fprintln(s.cmd.ErrOrStderr(), "give at least one of "+names(oneOf))
		}
	}
	return nil
}

func names(values []Value) string {
	var all []string
	for _, v := range values {
		all = append(all, v.Name)
	}
	return strings.Join(all, ", ")
}

// ask asks for v until it is answered and accepted; a blank answer is taken as none when blank is allowed.
func (s *Session) ask(v Value, blank bool) (bool, error) {
	out := s.cmd.ErrOrStderr()
	for {
		suffix := ""
		if blank {
			suffix = " (blank to skip)"
		}
		fmt.Fprintf(out, "%s%s: ", v.Prompt, suffix)
		answer, err := s.line()
		if err != nil {
			return false, fmt.Errorf("no answer for %s: %w", v.Name, err)
		}
		if answer == "" {
			if blank {
				return false, nil
			}
			continue
		}
		if v.Check != nil {
			if err := v.Check(answer); err != nil {
				fmt.Fprintln(out, err)
				continue
			}
		}
		if err := v.set(answer); err != nil {
			fmt.Fprintln(out, err)
			continue
		}
		return true, nil
	}
}

// line reads one answer, without its newline.
func (s *Session) line() (string, error) {
	line, err := s.in.ReadString('\n')
	if err != nil && !(errors.Is(err, io.EOF) && line != "") {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

// Apply asks the question, after the command has printed its plan. It returns nil when --apply is given or the
// answer in a terminal is yes, and ErrNotApplied otherwise.
func (s *Session) Apply(question string) error {
	if apply, _ := s.cmd.Flags().GetBool("apply"); apply {
		return nil
	}
	if !s.terminal {
		return fmt.Errorf("%w: pass --apply to make the change", ErrNotApplied)
	}
	fmt.Fprintf(s.cmd.ErrOrStderr(), "%s [y/N] ", question)
	answer, err := s.line()
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	if a := strings.ToLower(answer); a != "y" && a != "yes" {
		return ErrNotApplied
	}
	return nil
}

// ConfirmNames asks for the name of each target to be typed, whatever --apply says; without a terminal each name
// must be given with --confirm.
func (s *Session) ConfirmNames(targets ...string) error {
	if !s.terminal {
		given, _ := s.cmd.Flags().GetStringSlice("confirm")
		var missing []string
		for _, t := range targets {
			if !slices.Contains(given, t) {
				missing = append(missing, "--confirm "+t)
			}
		}
		if len(missing) > 0 {
			return fmt.Errorf("%w: give %s", ErrNotApplied, strings.Join(missing, ", "))
		}
		return nil
	}
	for _, t := range targets {
		fmt.Fprintf(s.cmd.ErrOrStderr(), "type %s to confirm: ", t)
		typed, err := s.line()
		if err != nil {
			return err
		}
		if typed != t {
			return fmt.Errorf("%w: %q is not %q", ErrNotApplied, typed, t)
		}
	}
	return nil
}
