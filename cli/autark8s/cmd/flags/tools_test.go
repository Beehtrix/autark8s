// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package flags

import (
	"testing"

	"github.com/spf13/cobra"

	"github.com/a-h-i/autark8s/cli/internal/buildinfo"
	"github.com/a-h-i/autark8s/cli/internal/project"
)

func TestToolsAreTheCLIsReleaseUnlessTheFlagNamesOthers(t *testing.T) {
	for _, c := range []struct {
		version, flag string
		want          project.Tools
	}{
		{"0.0.1", "", project.Tools{Release: "v0.0.1"}},
		{"1.4.2-rc.3", "", project.Tools{Release: "v1.4.2-rc.3"}},
		{buildinfo.Dev, "../tools", project.Tools{Folder: "../tools"}},
	} {
		cmd := &cobra.Command{}
		AddTools(cmd, buildinfo.Parse(c.version))
		if c.flag != "" {
			_ = cmd.Flags().Set("tools", c.flag)
		}
		if got, err := Tools(cmd); err != nil || got != c.want {
			t.Errorf("%s --tools %q: got %+v, %v", c.version, c.flag, got, err)
		}
	}
	cmd := &cobra.Command{}
	AddTools(cmd, buildinfo.Parse(buildinfo.Dev))
	if _, err := Tools(cmd); err == nil {
		t.Error("a dev build without --tools was given tools")
	}
}
