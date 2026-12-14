// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package interact

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// session returns a command with the flags a test uses, and its session on input, a terminal or not.
func session(t *testing.T, input string, terminal bool) (*cobra.Command, *Session, *bytes.Buffer) {
	t.Helper()
	cmd := &cobra.Command{Use: "x"}
	cmd.Flags().String("address", "", "")
	cmd.Flags().String("region", "", "")
	cmd.Flags().String("age", "", "")
	cmd.Flags().String("ssh", "", "")
	AddApply(cmd)
	AddConfirm(cmd)
	var errOut bytes.Buffer
	cmd.SetErr(&errOut)
	if terminal {
		cmd.SetIn(AsTerminal(strings.NewReader(input)))
	} else {
		cmd.SetIn(strings.NewReader(input))
	}
	return cmd, New(cmd), &errOut
}

func TestFillOutsideATerminalNamesEveryMissingValueAtOnce(t *testing.T) {
	cmd, s, _ := session(t, "ignored\n", false)
	var name string
	err := s.Fill(
		[]Value{Arg("name", "the admin's name", &name), Flag(cmd, "address", "address"), Flag(cmd, "region", "region")},
		[]Value{Flag(cmd, "age", "age"), Flag(cmd, "ssh", "ssh")},
	)
	if err == nil {
		t.Fatal("no error")
	}
	for _, want := range []string{"<name>", "--address", "--region", "at least one of --age, --ssh"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not name %s", err, want)
		}
	}
}

func TestFillAsksOnlyForWhatIsMissingInATerminal(t *testing.T) {
	cmd, s, prompts := session(t, "fsn1\n", true)
	if err := cmd.Flags().Set("address", "192.0.2.1"); err != nil {
		t.Fatal(err)
	}
	if err := s.Fill([]Value{Flag(cmd, "address", "address"), Flag(cmd, "region", "region")}, nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := cmd.Flags().GetString("region"); got != "fsn1" {
		t.Errorf("region = %q", got)
	}
	if strings.Contains(prompts.String(), "address") {
		t.Errorf("asked for the address it was given: %q", prompts)
	}
}

func TestFillAsksAgainOnAnEmptyAnswerAndOnARefusedOne(t *testing.T) {
	cmd, s, prompts := session(t, "\nbad\ngood\n", true)
	region := Flag(cmd, "region", "region")
	region.Check = func(a string) error {
		if a == "bad" {
			return errors.New("not a region")
		}
		return nil
	}
	if err := s.Fill([]Value{region}, nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := cmd.Flags().GetString("region"); got != "good" {
		t.Errorf("region = %q", got)
	}
	if !strings.Contains(prompts.String(), "not a region") {
		t.Errorf("the refusal was not shown: %q", prompts)
	}
}

func TestFillTakesBlankAnswersInAGroupOfAlternativesButNeedsOne(t *testing.T) {
	cmd, s, _ := session(t, "\n\n\nkey\n", true)
	if err := s.Fill(nil, []Value{Flag(cmd, "age", "age"), Flag(cmd, "ssh", "ssh")}); err != nil {
		t.Fatal(err)
	}
	age, _ := cmd.Flags().GetString("age")
	ssh, _ := cmd.Flags().GetString("ssh")
	if age != "" || ssh != "key" {
		t.Errorf("age %q, ssh %q", age, ssh)
	}
}

func TestFillFailsWhenTheInputEndsBeforeEveryValueIsAnswered(t *testing.T) {
	cmd, s, _ := session(t, "", true)
	if err := s.Fill([]Value{Flag(cmd, "region", "region")}, nil); err == nil {
		t.Fatal("no error")
	}
}

func TestApplyProceedsOnTheFlagAskedInATerminalAndRefusesElsewhere(t *testing.T) {
	cases := []struct {
		name     string
		input    string
		terminal bool
		flag     bool
		want     error
	}{
		{"flag", "", false, true, nil},
		{"flag in a terminal asks nothing", "", true, true, nil},
		{"yes in a terminal", "y\n", true, false, nil},
		{"no in a terminal", "n\n", true, false, ErrNotApplied},
		{"no terminal, no flag", "y\n", false, false, ErrNotApplied},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cmd, s, _ := session(t, c.input, c.terminal)
			if c.flag {
				_ = cmd.Flags().Set("apply", "true")
			}
			if err := s.Apply("go?"); !errors.Is(err, c.want) {
				t.Errorf("error %v, want %v", err, c.want)
			}
		})
	}
}

func TestConfirmNamesWantsEveryTargetTypedOrGivenOnTheFlag(t *testing.T) {
	cmd, s, _ := session(t, "", false)
	_ = cmd.Flags().Set("confirm", "a")
	err := s.ConfirmNames("a", "b", "c")
	if err == nil || !strings.Contains(err.Error(), "b") || !strings.Contains(err.Error(), "c") || strings.Contains(err.Error(), "--confirm a") {
		t.Errorf("error %v", err)
	}

	_, s, _ = session(t, "a\nwrong\n", true)
	if err := s.ConfirmNames("a", "b"); err == nil {
		t.Error("a wrong name was accepted")
	}
	_, s, _ = session(t, "a\nb\n", true)
	if err := s.ConfirmNames("a", "b"); err != nil {
		t.Error(err)
	}
}
