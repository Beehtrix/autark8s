// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// Package unlock answers a host's initramfs passphrase prompt over SSH, through a terminal of its own.
package unlock

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/creack/pty"
)

// checked holds whatever options follow it: ssh takes the first value it is given for an option.
var checked = []string{"-o", "StrictHostKeyChecking=yes", "-o", "BatchMode=yes"}

const (
	pending   = `test -e /etc/initrd-release && grep -h "^Message=" /run/systemd/ask-password/ask.* 2>/dev/null`
	initramfs = "test -e /etc/initrd-release"
)

// Unlocker unlocks hosts; Defaults holds the waits a real host needs.
type Unlocker struct {
	// Env is the environment ssh and sops run in.
	Env []string
	// SSHOptions go to ssh after the options that check the host's key.
	SSHOptions []string
	// Err receives what the host printed when it asked for nothing.
	Err io.Writer
	// PromptWait is how long a connection may take to show the prompt.
	PromptWait time.Duration
	// Quiet is how long the terminal stays quiet before the passphrase is typed.
	Quiet time.Duration
	// AfterWait is how long the host may take to finish after the passphrase.
	AfterWait time.Duration
	// Settle is how long the boot is given to open the other volumes before the host is asked whether it still asks.
	Settle time.Duration
	// AskWait is how long an initramfs that answers SSH may take to ask: it asks once it has found the drives.
	AskWait time.Duration
}

// Defaults are the waits a real host needs.
var Defaults = Unlocker{PromptWait: 30 * time.Second, Quiet: 500 * time.Millisecond, AfterWait: 60 * time.Second, Settle: 8 * time.Second, AskWait: 60 * time.Second}

// Host types the luks_passphrase of the SOPS file vars at the prompt of the host at address. The passphrase is held in
// memory only, and is typed only after the host asks for it.
func (u Unlocker) Host(ctx context.Context, address, vars string) error {
	passphrase, err := u.passphrase(ctx, vars)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(u.AskWait)
	var s *session
	for {
		if s, err = u.connect(ctx, address); err != nil {
			return err
		}
		seen, eof := s.readUntil(hasPrompt, u.PromptWait)
		if hasPrompt(seen) {
			break
		}
		if !eof {
			s.stop()
		}
		code := s.wait()
		if eof && code == 0 && time.Now().Before(deadline) && u.inInitramfs(ctx, address) {
			time.Sleep(2 * time.Second)
			continue
		}
		u.Err.Write(seen)
		return fmt.Errorf("%s asked for no passphrase: nothing was sent", address)
	}
	s.readUntil(func([]byte) bool { return false }, u.Quiet)
	if _, err := s.terminal.Write(append(passphrase, '\r')); err != nil {
		s.stop()
		s.wait()
		return err
	}
	after, eof := s.readUntil(hasPrompt, u.AfterWait)
	if !eof {
		s.stop()
		s.wait()
		if hasPrompt(after) {
			return fmt.Errorf("%s asked again: the passphrase was not accepted", address)
		}
		return fmt.Errorf("%s did not finish within %s of the passphrase", address, u.AfterWait)
	}
	if code := s.wait(); code != 0 {
		return fmt.Errorf("ssh to %s ended with exit code %d after the passphrase", address, code)
	}
	time.Sleep(u.Settle)
	out, err := u.ssh(ctx, address, pending)
	var asking []string
	for _, line := range strings.Split(string(out), "\n") {
		if message, ok := strings.CutPrefix(line, "Message="); ok {
			asking = append(asking, message)
		}
	}
	if err == nil && len(asking) > 0 {
		return fmt.Errorf("%s is still asking, so the passphrase opened nothing, or another volume asks first:\n  %s", address, strings.Join(asking, "\n  "))
	}
	return nil
}

func (u Unlocker) passphrase(ctx context.Context, vars string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "sops", "-d", "--extract", `["luks_passphrase"]`, vars)
	cmd.Env = u.Env
	out, err := cmd.Output()
	passphrase := bytes.TrimRight(out, "\n")
	if err != nil || len(bytes.TrimSpace(passphrase)) == 0 {
		return nil, fmt.Errorf("cannot decrypt luks_passphrase from %s", vars)
	}
	return passphrase, nil
}

func (u Unlocker) inInitramfs(ctx context.Context, address string) bool {
	_, err := u.ssh(ctx, address, initramfs)
	return err == nil
}

// ssh runs command on the host and returns its output.
func (u Unlocker) ssh(ctx context.Context, address, command string) ([]byte, error) {
	args := append(append(append([]string{}, checked...), "-o", "ConnectTimeout=5"), u.SSHOptions...)
	cmd := exec.CommandContext(ctx, "ssh", append(args, "root@"+address, command)...)
	cmd.Env = u.Env
	return cmd.Output()
}

// session is the password agent's prompt on the host, in a terminal of its own.
type session struct {
	cmd      *exec.Cmd
	terminal *os.File
	chunks   chan []byte
}

func (u Unlocker) connect(ctx context.Context, address string) (*session, error) {
	args := append(append(append([]string{"-tt"}, checked...), "-o", "ConnectTimeout=10"), u.SSHOptions...)
	cmd := exec.CommandContext(ctx, "ssh", append(args, "root@"+address, "systemd-tty-ask-password-agent", "--query")...)
	cmd.Env = u.Env
	terminal, err := pty.Start(cmd)
	if err != nil {
		return nil, err
	}
	s := &session{cmd: cmd, terminal: terminal, chunks: make(chan []byte)}
	go func() {
		defer close(s.chunks)
		for {
			buf := make([]byte, 4096)
			n, err := terminal.Read(buf)
			if n > 0 {
				s.chunks <- buf[:n]
			}
			if err != nil {
				return
			}
		}
	}()
	return s, nil
}

// readUntil reads the terminal until done holds for what it read, the terminal ends, or nothing comes for timeout.
func (s *session) readUntil(done func([]byte) bool, timeout time.Duration) (seen []byte, eof bool) {
	for !done(seen) {
		select {
		case chunk, ok := <-s.chunks:
			if !ok {
				return seen, true
			}
			seen = append(seen, chunk...)
		case <-time.After(timeout):
			return seen, false
		}
	}
	return seen, false
}

func (s *session) stop() { s.cmd.Process.Signal(syscall.SIGTERM) }

// wait waits for ssh to end, closes the terminal and returns ssh's exit code.
func (s *session) wait() int {
	err := s.cmd.Wait()
	s.terminal.Close()
	for range s.chunks {
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode()
	}
	if err != nil {
		return -1
	}
	return 0
}

func hasPrompt(seen []byte) bool { return bytes.Contains(bytes.ToLower(seen), []byte("passphrase")) }
