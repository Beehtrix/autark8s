// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package main

import (
	"bytes"
	"regexp"
	"strings"
	"testing"

	"github.com/a-h-i/autark8s/cli/autark8s/cmd"
	"github.com/spf13/cobra"
)

func page(t *testing.T) string {
	t.Helper()
	var out bytes.Buffer
	if err := write(&out, cmd.New("dev")); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func headings(p string) map[string]bool {
	found := map[string]bool{}
	for _, line := range strings.Split(p, "\n") {
		if strings.HasPrefix(line, "## ") {
			found[strings.TrimPrefix(line, "## ")] = true
		}
	}
	return found
}

func TestThePageHasEveryCommandButHelpAndCompletion(t *testing.T) {
	h := headings(page(t))
	for _, want := range []string{"autark8s", "autark8s add component", "autark8s admin add", "autark8s cluster add:age"} {
		if !h[want] {
			t.Errorf("no heading %q", want)
		}
	}
	for heading := range h {
		if strings.HasPrefix(heading, "autark8s help") || strings.HasPrefix(heading, "autark8s completion") {
			t.Errorf("heading %q is on the page", heading)
		}
	}
}

func TestLinksBetweenCommandsAreAnchorsOnThePage(t *testing.T) {
	p := page(t)
	anchors := map[string]bool{}
	for heading := range headings(p) {
		anchors["#"+slug(heading)] = true
	}
	links := regexp.MustCompile(`\]\(([^)]*)\)`).FindAllStringSubmatch(p, -1)
	if len(links) == 0 {
		t.Fatal("the page has no links")
	}
	for _, link := range links {
		if !anchors[link[1]] {
			t.Errorf("link %q is not the anchor of a heading on the page", link[1])
		}
	}
	if !anchors["#autark8s-cluster-addage"] {
		t.Errorf("cluster add:age's anchor is not #autark8s-cluster-addage")
	}
}

func TestThePageIsTheSameOnEveryRun(t *testing.T) {
	first, second := page(t), page(t)
	if first != second {
		t.Error("two runs differ")
	}
	if !strings.HasPrefix(first, "# autark8s CLI\n\n## autark8s\n") || !strings.HasSuffix(first, "\n") || strings.HasSuffix(first, "\n\n") {
		t.Error("the page does not open with its title and the root command, or does not end with exactly one newline")
	}
	if strings.Contains(first, "Auto generated") {
		t.Error("the page has cobra's date footer")
	}
}

func TestEveryCommandThatRunsHasLongHelpAndAnExample(t *testing.T) {
	var missing []string
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		if documented(c) && c.Runnable() && (c.Long == "" || c.Example == "") {
			missing = append(missing, c.CommandPath())
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(cmd.New("dev"))
	if len(missing) > 0 {
		t.Errorf("no Long or no Example: %s", strings.Join(missing, ", "))
	}
}

func TestTheOnlyHeadingsAreTheTitleAndOnePerCommand(t *testing.T) {
	for _, line := range strings.Split(page(t), "\n") {
		if strings.HasPrefix(line, "#") && !strings.HasPrefix(line, "# ") && !strings.HasPrefix(line, "## ") {
			t.Errorf("heading %q is neither the title nor a command's", line)
		}
	}
}

func TestEveryCodeBlockNamesItsLanguage(t *testing.T) {
	open := false
	for _, line := range strings.Split(page(t), "\n") {
		if !strings.HasPrefix(line, "```") {
			continue
		}
		if !open && line != "```text" {
			t.Errorf("code block opened with %q, not ```text", line)
		}
		open = !open
	}
}
