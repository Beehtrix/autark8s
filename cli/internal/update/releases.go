// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// releases.go reads the platform's repository on GitHub: the releases Run finds the target and the versions
// between in, the commit a release's tag names, and a release's assets and their attestations.

package update

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"

	"github.com/a-h-i/autark8s/cli/internal/release"
)

// Release is one release GitHub lists.
type Release struct {
	Tag        string `json:"tag_name"`
	Draft      bool   `json:"draft"`
	Prerelease bool   `json:"prerelease"`
}

// Releases lists the releases of the platform's repository.
type Releases interface {
	List() ([]Release, error)
	// Branch returns the branch a release's commit is on, main or its line's release branch, and the commit.
	Branch(tag string) (string, string, error)
}

// GitHub reads releases from the GitHub API.
type GitHub struct {
	// API is the API's base URL; empty is https://api.github.com.
	API string
	// Web is the base URL of release downloads; empty is https://github.com.
	Web string
}

// List returns every published release.
func (g GitHub) List() ([]Release, error) {
	var all []Release
	for page := 1; ; page++ {
		var batch []Release
		if _, err := g.get(fmt.Sprintf("repos/%s/releases?per_page=100&page=%d", release.Repository, page), &batch); err != nil {
			return nil, fmt.Errorf("list the releases of %s: %w", release.Repository, err)
		}
		if len(batch) == 0 {
			return all, nil
		}
		all = append(all, batch...)
	}
}

var commitSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)

// Branch returns the branch the tag's commit is on, and the commit: main, or else the release branch of the
// tag's own minor line, release/vX.Y. A tag on neither, or a question GitHub does not answer, is an error.
func (g GitHub) Branch(tag string) (string, string, error) {
	v, err := parseVersion(tag)
	if err != nil {
		return "", "", err
	}
	line := releaseBranch(v)
	for _, branch := range []string{"main", line} {
		commit, on, err := g.commitOn(branch, tag)
		if err != nil {
			return "", "", err
		}
		if on {
			return branch, commit, nil
		}
	}
	return "", "", fmt.Errorf("%s is on neither the main branch nor %s of %s", tag, line, release.Repository)
}

// releaseBranch is the branch of the version's minor line.
func releaseBranch(v version) string { return fmt.Sprintf("release/v%d.%d", v.nums[0], v.nums[1]) }

// commitOn returns the commit tag names and whether it is on branch.
func (g GitHub) commitOn(branch, tag string) (string, bool, error) {
	var body struct {
		Status    string `json:"status"`
		MergeBase struct {
			SHA string `json:"sha"`
		} `json:"merge_base_commit"`
	}
	if _, err := g.get(fmt.Sprintf("repos/%s/compare/%s...%s?per_page=1", release.Repository, url.PathEscape(branch), url.PathEscape(tag)), &body); err != nil {
		return "", false, fmt.Errorf("cannot ask GitHub whether %s is on %s: %w", tag, branch, err)
	}
	if (body.Status != "behind" && body.Status != "identical") || !commitSHA.MatchString(body.MergeBase.SHA) {
		return "", false, nil
	}
	return body.MergeBase.SHA, true, nil
}

// Download writes the release asset to path and returns its sha256, in hex.
func (g GitHub) Download(tag, asset, path string) (string, error) {
	base := g.Web
	if base == "" {
		base = release.WebBase
	}
	address := release.AssetURL(base, tag, asset)
	resp, err := http.Get(address)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download %s: GitHub answered %s", address, resp.Status)
	}
	f, err := os.Create(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	sum := sha256.New()
	if _, err := io.Copy(io.MultiWriter(f, sum), resp.Body); err != nil {
		return "", fmt.Errorf("download %s: %w", address, err)
	}
	return hex.EncodeToString(sum.Sum(nil)), f.Close()
}

// Attestations returns the Sigstore bundles of the attestations GitHub holds for the sha256 in hex, in the repository.
func (g GitHub) Attestations(sum string) ([]json.RawMessage, error) {
	var body struct {
		Attestations []struct {
			Bundle json.RawMessage `json:"bundle"`
		} `json:"attestations"`
	}
	status, err := g.get(fmt.Sprintf("repos/%s/attestations/sha256:%s", release.Repository, sum), &body)
	if status == http.StatusNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("cannot ask GitHub for the attestations of sha256:%s: %w", sum, err)
	}
	bundles := make([]json.RawMessage, len(body.Attestations))
	for i, a := range body.Attestations {
		bundles[i] = a.Bundle
	}
	return bundles, nil
}

// get decodes the JSON GitHub's API answers at path into v, with GITHUB_TOKEN when it is set; it returns
// the answer's status, and an error for any but 200.
func (g GitHub) get(path string, v any) (int, error) {
	base := g.API
	if base == "" {
		base = "https://api.github.com"
	}
	req, err := http.NewRequest(http.MethodGet, base+"/"+path, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	if token := os.Getenv("GITHUB_TOKEN"); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, fmt.Errorf("GitHub answered %s", resp.Status)
	}
	return resp.StatusCode, json.NewDecoder(resp.Body).Decode(v)
}
