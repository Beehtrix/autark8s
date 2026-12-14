// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// Command gendocs writes docs/cli/autark8s.md, the reference of every autark8s command, to stdout.
package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/a-h-i/autark8s/cli/autark8s/cmd"
	"github.com/spf13/cobra"
	"github.com/spf13/cobra/doc"
)

// tagMarker stands for the release's tag; the website replaces it with the tag of the docs it builds.
const tagMarker = "@AUTARK8S_TAG@"

func main() {
	if err := write(os.Stdout, cmd.New(tagMarker)); err != nil {
		fmt.Fprintln(os.Stderr, "gendocs:", err)
		os.Exit(1)
	}
}

// write writes the page: a title, then each documented command of root's tree, a parent before its subcommands.
func write(w io.Writer, root *cobra.Command) error {
	root.InitDefaultVersionFlag()
	var page bytes.Buffer
	fmt.Fprintf(&page, "# %s CLI\n\n", root.Name())
	var walk func(c *cobra.Command) error
	walk = func(c *cobra.Command) error {
		c.DisableAutoGenTag = true
		if err := doc.GenMarkdownCustom(c, &page, anchor); err != nil {
			return err
		}
		for _, sub := range c.Commands() {
			if documented(sub) {
				if err := walk(sub); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := walk(root); err != nil {
		return err
	}
	_, err := fmt.Fprintln(w, tidy(strings.TrimRight(page.String(), "\n")))
	return err
}

// tidy keeps the page's headings to the title and one per command, so the website's table of contents lists the
// commands: a command's subsections become bold lines, and its code blocks are marked as text.
func tidy(page string) string {
	lines := strings.Split(page, "\n")
	open := false
	for i, line := range lines {
		switch {
		case strings.HasPrefix(line, "```"):
			if !open {
				lines[i] = "```text"
			}
			open = !open
		case !open && strings.HasPrefix(line, "### "):
			lines[i] = "**" + strings.TrimPrefix(line, "### ") + "**"
		}
	}
	return strings.Join(lines, "\n")
}

// documented says whether a command has a section: not hidden, and not one cobra adds itself.
func documented(c *cobra.Command) bool {
	return !c.Hidden && c.Name() != "help" && c.Name() != "completion"
}

// anchor turns cobra's file name for a command, such as autark8s_cluster_add:age.md, into its heading's anchor.
func anchor(file string) string {
	return "#" + slug(strings.ReplaceAll(strings.TrimSuffix(filepath.Base(file), ".md"), "_", " "))
}

// slug is the anchor the website gives a heading: lowercase, spaces as hyphens, other punctuation dropped.
func slug(heading string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(heading) {
		switch {
		case r == ' ':
			b.WriteRune('-')
		case r == '-' || r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
		}
	}
	return b.String()
}
