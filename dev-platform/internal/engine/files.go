// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package engine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// serverFiles lays out each server's folder of files, and its QMP socket in the runtime folder.
type serverFiles struct {
	dir, runtime string
}

func (f serverFiles) folder(id string) string { return filepath.Join(f.dir, id) }
func (f serverFiles) drive(id string, i int) string {
	return filepath.Join(f.folder(id), fmt.Sprintf("drive%d.raw", i))
}
func (f serverFiles) vars(id string) string    { return filepath.Join(f.folder(id), "efivars.fd") }
func (f serverFiles) seed(id string) string    { return filepath.Join(f.folder(id), "seed.iso") }
func (f serverFiles) console(id string) string { return filepath.Join(f.folder(id), "console.log") }
func (f serverFiles) qmp(id string) string     { return filepath.Join(f.runtime, id+".qmp") }

// remove removes a server's folder and its QMP socket, either of which may be gone already.
func (f serverFiles) remove(id string) error {
	return errors.Join(os.RemoveAll(f.folder(id)), removeIfThere(f.qmp(id)))
}

func removeIfThere(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
