// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package engine

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/a-h-i/autark8s/dev-platform/protocol"
)

func TestADetachTheNetworkDaemonRefusesFailsAndLeavesTheServerAttached(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	v := w.mustVSwitch("dev", "", 4000, "192.0.2.1/25")
	s := w.mustServer(w.spec("dev", "db", "198.51.100.10"))
	if _, err := w.client.Attach(context.Background(), v.ID, s.ID); err != nil {
		t.Fatal(err)
	}
	w.netd.detachFailure = &protocol.Error{Code: protocol.CodeNotFound, Message: "network 0 has no vSwitch 4000"}
	_, err := w.client.Detach(context.Background(), v.ID, s.ID)
	if code(err) != protocol.CodeNotFound || source(err) != protocol.SourceNetd || !strings.Contains(err.Error(), "has no vSwitch 4000") {
		t.Fatalf("detach: %v", err)
	}
	if shown := w.showServer(s.ID); len(shown.VSwitches) != 1 {
		t.Fatalf("the server shows %v", shown.VSwitches)
	}
}

func TestANotFoundFromTheNetworkDaemonFailsARequestThatIsNotARemoval(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	v := w.mustVSwitch("dev", "", 4000, "192.0.2.1/25")
	s := w.mustServer(w.spec("dev", "db", "198.51.100.10"))
	notFound := func(what string, err error) {
		t.Helper()
		if code(err) != protocol.CodeNotFound || source(err) != protocol.SourceNetd {
			t.Fatalf("%s: %v", what, err)
		}
	}
	w.netd.attachFailure = &protocol.Error{Code: protocol.CodeNotFound, Message: "network 0 has no uplink for host 1"}
	_, err := w.client.Attach(context.Background(), v.ID, s.ID)
	notFound("attach", err)
	if _, err := w.client.StopServer(context.Background(), s.ID); err != nil {
		t.Fatal(err)
	}
	w.netd.uplinkRefusal = &protocol.Error{Code: protocol.CodeNotFound, Message: "network 0 does not exist"}
	_, err = w.client.StartServer(context.Background(), s.ID)
	notFound("start", err)
	w.netd.vswitchRemoveFailure = &protocol.Error{Code: protocol.CodeNotFound, Message: "network 0 does not exist"}
	notFound("vswitch rm", w.client.RemoveVSwitch(context.Background(), v.ID))
	if kept := w.listVSwitches("dev"); len(kept) != 1 {
		t.Fatalf("the vSwitch the daemon did not remove is not kept: %+v", kept)
	}
}

func TestOnlyAnAnswerOtherThanInternalMadeNothing(t *testing.T) {
	for _, c := range []struct {
		err  error
		want bool
	}{
		{&protocol.Error{Code: protocol.CodeConflict, Source: protocol.SourceNetd}, true},
		{&protocol.Error{Code: protocol.CodeUnavailable, Source: protocol.SourceNetd}, true},
		{&protocol.Error{Code: protocol.CodeInternal, Source: protocol.SourceNetd}, false},
		{errors.New("the record could not be read"), false},
	} {
		if got := madeNothing(c.err); got != c.want {
			t.Errorf("madeNothing(%v) = %v, want %v", c.err, got, c.want)
		}
	}
}
