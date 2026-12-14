// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package unlock

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const passphrase = "fake pass phrase-123"

// sshStub plays the initramfs: SSH_MODE says how the prompt goes, SSH_AFTER whether a volume still asks afterwards.
// It records the prompt connection's arguments in $ARGS, the later check's in $ARGS.after, and what was typed in $SENT.
const sshStub = `#!/usr/bin/env bash
if [[ "$*" == *initrd-release* && "$*" != *ask-password* ]]; then
  [[ ${SSH_MODE:-ok} == late || ${SSH_MODE:-ok} == silent ]] && exit 0
  exit 255
fi
if [[ "$*" == *initrd-release* ]]; then
  printf '%s\n' "$@" > "$ARGS.after"
  [[ ${SSH_AFTER:-gone} == pending ]] || exit 255
  echo "Message=Please enter passphrase for disk luks-old:"; exit 0
fi
printf '%s\n' "$@" > "$ARGS"
case ${SSH_MODE:-ok} in
  ok) printf 'Please enter passphrase for disk root (luks-1): '; read -rs line; printf '%s' "$line" > "$SENT"; echo ;;
  again) printf 'Please enter passphrase for disk root: '; read -rs line; printf '%s' "$line" > "$SENT"
         printf '\nPlease enter passphrase for disk root: '; read -rs line ;;
  none | silent) echo "nothing to answer" ;;
  late) if [[ -e $SENT.asked ]]; then
          printf 'Please enter passphrase for disk root (luks-1): '; read -rs line; printf '%s' "$line" > "$SENT"; echo
        else
          : > "$SENT.asked"; echo "nothing to answer"
        fi ;;
  refused) echo "ssh: connect to host 192.0.2.7 port 22: Connection refused"; exit 255 ;;
  unknown) echo "No ED25519 host key is known for 192.0.2.7 and you have requested strict checking."; echo "Host key verification failed."; exit 255 ;;
esac
`

type stub struct{ args, sent string }

// stubs puts the stand-in ssh and a sops that prints the passphrase on PATH, in mode and after.
func stubs(t *testing.T, mode, after string) stub {
	t.Helper()
	bin := t.TempDir()
	s := stub{args: filepath.Join(bin, "args"), sent: filepath.Join(bin, "sent")}
	for name, script := range map[string]string{"ssh": sshStub, "sops": "#!/bin/sh\necho '" + passphrase + "'\n"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("ARGS", s.args)
	t.Setenv("SENT", s.sent)
	t.Setenv("SSH_MODE", mode)
	t.Setenv("SSH_AFTER", after)
	return s
}

func unlock(t *testing.T, options ...string) (string, error) {
	t.Helper()
	var errOut bytes.Buffer
	u := Unlocker{Env: os.Environ(), SSHOptions: options, Err: &errOut, PromptWait: 5 * time.Second, Quiet: 100 * time.Millisecond, AfterWait: 5 * time.Second, AskWait: time.Second}
	err := u.Host(context.Background(), "192.0.2.7", "vars.sops.yaml")
	if err != nil {
		errOut.WriteString(err.Error())
	}
	if strings.Contains(errOut.String(), "phrase-123") {
		t.Errorf("the passphrase is in the output: %q", errOut.String())
	}
	return errOut.String(), err
}

func read(path string) string {
	raw, _ := os.ReadFile(path)
	return string(raw)
}

func TestHostTypesThePassphraseAtThePromptOfTheAddress(t *testing.T) {
	for _, mode := range []string{"ok", "late"} {
		t.Run(mode, func(t *testing.T) {
			s := stubs(t, mode, "gone")
			if _, err := unlock(t); err != nil {
				t.Fatal(err)
			}
			if got := read(s.sent); got != passphrase {
				t.Errorf("sent %q", got)
			}
			if args := read(s.args); !strings.Contains(args, "root@192.0.2.7\n") || strings.Contains(args, "phrase-123") {
				t.Errorf("arguments %q", args)
			}
		})
	}
}

func TestHostFailsWhenThePassphraseIsNotAccepted(t *testing.T) {
	stubs(t, "again", "gone")
	if out, err := unlock(t); err == nil || !strings.Contains(out, "not accepted") {
		t.Errorf("got %v", err)
	}
}

func TestHostFailsWhenTheInitramfsStillAsksAndNamesTheVolume(t *testing.T) {
	stubs(t, "ok", "pending")
	if out, err := unlock(t); err == nil || !strings.Contains(out, "still asking") || !strings.Contains(out, "disk luks-old") {
		t.Errorf("got %v", err)
	}
}

func TestHostSendsNothingToAHostThatDoesNotAsk(t *testing.T) {
	for _, c := range []struct{ mode, says string }{
		{"none", "nothing to answer"},
		{"silent", "nothing to answer"},
		{"refused", "Connection refused"},
		{"unknown", "Host key verification failed"},
	} {
		t.Run(c.mode, func(t *testing.T) {
			s := stubs(t, c.mode, "gone")
			out, err := unlock(t)
			if err == nil || !strings.Contains(out, "nothing was sent") || !strings.Contains(out, c.says) {
				t.Errorf("got %q", out)
			}
			if _, err := os.Stat(s.sent); err == nil {
				t.Error("something was sent")
			}
		})
	}
}

func TestBothConnectionsCheckTheHostsKeyAheadOfTheOptionsGiven(t *testing.T) {
	s := stubs(t, "ok", "gone")
	if _, err := unlock(t, "-p", "2222", "-o", "StrictHostKeyChecking=no"); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{s.args, s.args + ".after"} {
		args := strings.ReplaceAll(read(f), "\n", " ")
		if i, j := strings.Index(args, "-o StrictHostKeyChecking=yes -o BatchMode=yes"), strings.Index(args, "-p 2222 -o StrictHostKeyChecking=no root@192.0.2.7 "); i < 0 || j < i {
			t.Errorf("arguments %q", args)
		}
	}
}
