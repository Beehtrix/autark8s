// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package project

// addSSH gives the admin an SSH key alone and says whether the project file changed.
func addSSH(root, name, key string) (bool, error) {
	added, err := AddAdmin(root, name, AdminKeys{SSH: key})
	return added.SSHChanged, err
}

// addAge gives the admin an age key alone.
func addAge(root, name, recipient string) (bool, SOPSChange, error) {
	added, err := AddAdmin(root, name, AdminKeys{Age: recipient})
	return added.AgeChanged, added.SOPS, err
}
