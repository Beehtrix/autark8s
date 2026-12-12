// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// pins.go holds the pins: the places a project names the release, found in each file by its keys
// and moved by replacing only the value's bytes. The scan of each file is in pins_mise.go, pins_yaml.go
// and pins_hcl.go.

package update

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/a-h-i/autark8s/cli/internal/release"
)

// Digests reads the digest an OCI artifact's tag points at; insecure reads it over plain HTTP.
type Digests interface {
	Digest(artifact, tag string, insecure bool) (string, error)
}

// pin is one place a file names the platform's release. The release the pin names is in release, or the
// pin is on a folder; a pin with neither (an artifact's digest) follows the pin beside it, or the project's release.
type pin struct {
	file, name string
	release    string
	folder     bool
	// artifact is the address the pin takes an artifact from, read over plain HTTP when insecure; upstream is the
	// artifact on ghcr.io it stands for, release.PlatformArtifact or ModuleArtifact; digest marks a digest pin.
	artifact, upstream string
	insecure, digest   bool
	// start and end are the byte range in the file that render's result replaces.
	start, end int
	render     func(release string, digests Digests) (string, error)
	// toDigest, on a module source on ghcr.io by tag, returns the source by the release's verified digest instead.
	toDigest func(release string, digests Digests) (string, error)
}

func (p pin) String() string { return p.file + ": " + p.name }

// pinSet is every pin of a project, and the files they are in.
type pinSet struct {
	root  string
	files map[string][]byte
	pins  []pin
}

// readPins finds every pin of the project at root, each through the keys of the file that holds it.
func readPins(root string) (*pinSet, error) {
	s := &pinSet{root: root, files: map[string][]byte{}}
	for _, scan := range []func(*pinSet) error{(*pinSet).scanMise, (*pinSet).scanAnsible, (*pinSet).scanTofu, (*pinSet).scanKubernetes} {
		if err := scan(s); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// read returns a file of the project, once.
func (s *pinSet) read(rel string) ([]byte, error) {
	if b, ok := s.files[rel]; ok {
		return b, nil
	}
	b, err := os.ReadFile(filepath.Join(s.root, filepath.FromSlash(rel)))
	if err != nil {
		return nil, err
	}
	s.files[rel] = b
	return b, nil
}

// add records a pin.
func (s *pinSet) add(p pin) { s.pins = append(s.pins, p) }

// folders returns the pins on a folder.
func (s *pinSet) folders() []pin {
	var out []pin
	for _, p := range s.pins {
		if p.folder {
			out = append(out, p)
		}
	}
	return out
}

// mirrors returns the pins whose artifact is not the one on ghcr.io they stand for.
func (s *pinSet) mirrors() []pin {
	var out []pin
	for _, p := range s.pins {
		if p.artifact != "" && p.artifact != p.upstream {
			out = append(out, p)
		}
	}
	return out
}

// release returns the one release every pin names, or an error that lists each pin with its release.
func (s *pinSet) release() (string, error) {
	seen := map[string]bool{}
	var lines []string
	for _, p := range s.pins {
		if p.release == "" {
			continue
		}
		seen[p.release] = true
		lines = append(lines, fmt.Sprintf("  %s: %s", p, p.release))
	}
	if len(seen) == 0 {
		return "", fmt.Errorf("the project pins no release of autark8s")
	}
	if len(seen) > 1 {
		return "", fmt.Errorf("the pins name different releases; make them name one, then run update again:\n%s", strings.Join(lines, "\n"))
	}
	for r := range seen {
		return r, nil
	}
	return "", nil
}

// apply moves every pin to release and writes the files; it returns them, relative to the project.
func (s *pinSet) apply(release string, digests Digests) ([]string, error) {
	byFile := map[string][]pin{}
	for _, p := range s.pins {
		byFile[p.file] = append(byFile[p.file], p)
	}
	var changed []string
	for file, pins := range byFile {
		sort.Slice(pins, func(i, j int) bool { return pins[i].start > pins[j].start })
		doc := s.files[file]
		out := append([]byte(nil), doc...)
		for _, p := range pins {
			text, err := p.render(release, digests)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", p, err)
			}
			out = append(out[:p.start:p.start], append([]byte(text), out[p.end:]...)...)
		}
		if string(out) == string(doc) {
			continue
		}
		path := filepath.Join(s.root, filepath.FromSlash(file))
		info, err := os.Stat(path)
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(path, out, info.Mode().Perm()); err != nil {
			return nil, err
		}
		changed = append(changed, file)
	}
	sort.Strings(changed)
	return changed, nil
}

// setQuery returns address with the query key set to value; address must carry the key.
func setQuery(address, key, value string) (string, error) {
	return replaceQuery(address, key, key, value)
}

// replaceQuery returns address with the query key replaced by to=value, in its place; address must carry the key.
func replaceQuery(address, key, to, value string) (string, error) {
	base, query, ok := strings.Cut(address, "?")
	if !ok {
		return "", fmt.Errorf("%q has no ?%s=", address, key)
	}
	parts := strings.Split(query, "&")
	for i, part := range parts {
		if strings.HasPrefix(part, key+"=") {
			parts[i] = to + "=" + value
			return base + "?" + strings.Join(parts, "&"), nil
		}
	}
	return "", fmt.Errorf("%q has no ?%s=", address, key)
}

// queryValue returns the query key's value in address, or "".
func queryValue(address, key string) string {
	_, query, _ := strings.Cut(address, "?")
	for _, part := range strings.Split(query, "&") {
		if v, ok := strings.CutPrefix(part, key+"="); ok {
			return v
		}
	}
	return ""
}

// checkModuleDigests refuses a module source by digest that is not the project's release's digest at ModuleArtifact, as verify gives it.
func (s *pinSet) checkModuleDigests(tag string, verify Verifier) error {
	var wrong []string
	want := ""
	for _, p := range s.pins {
		if p.upstream != release.ModuleArtifact || !p.digest {
			continue
		}
		if want == "" {
			d, err := verify.Artifact(release.ModuleArtifact, tag)
			if err != nil {
				return fmt.Errorf("%s: the platform's OpenTofu modules, which the project pins by digest, are not verified: %w", tag, err)
			}
			want = d
		}
		text := string(s.files[p.file][p.start:p.end])
		if got := queryValue(text, release.ModuleDigestKey); got != want {
			wrong = append(wrong, fmt.Sprintf("  %s: %s", p, got))
		}
	}
	if len(wrong) > 0 {
		return fmt.Errorf("the module sources name a digest that is not %s, the modules of %s, which the project pins; make them name it, then run update again:\n%s", want, tag, strings.Join(wrong, "\n"))
	}
	return nil
}
