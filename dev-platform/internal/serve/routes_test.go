// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package serve

import (
	"bytes"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/a-h-i/autark8s/dev-platform/protocol"
)

func send(handler http.Handler, method, path, body string) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(method, path, strings.NewReader(body)))
	return recorder
}

func failure(t *testing.T, recorder *httptest.ResponseRecorder) *protocol.Error {
	t.Helper()
	var body protocol.ErrorBody
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil || body.Error == nil {
		t.Fatalf("HTTP %d %q is not an error body: %v", recorder.Code, recorder.Body, err)
	}
	return body.Error
}

func TestARouteAnswersItsValueOrNoContent(t *testing.T) {
	routes := NewRoutes(Limits{Read: time.Second, Work: time.Minute}, RouteOptions{Body: 1 << 10})
	routes.Handle("GET /value", func(*http.Request) (any, error) { return map[string]int{"n": 1}, nil })
	routes.Handle("DELETE /value", func(*http.Request) (any, error) { return nil, nil })

	got := send(routes, "GET", "/value", "")
	if got.Code != http.StatusOK || got.Header().Get("Content-Type") != "application/json" || strings.TrimSpace(got.Body.String()) != `{"n":1}` {
		t.Errorf("a value: HTTP %d %q %q", got.Code, got.Header().Get("Content-Type"), got.Body)
	}
	if got := send(routes, "DELETE", "/value", ""); got.Code != http.StatusNoContent || got.Body.Len() != 0 {
		t.Errorf("no value: HTTP %d %q", got.Code, got.Body)
	}
}

func TestARouteAnswersItsFailureAsTheErrorBody(t *testing.T) {
	routes := NewRoutes(Limits{Read: time.Second, Work: time.Minute}, RouteOptions{Body: 1 << 10})
	refused := &protocol.Error{Code: protocol.CodeConflict, Message: "taken", Source: protocol.SourceNetd}
	routes.Handle("PUT /refused", func(*http.Request) (any, error) { return nil, refused })
	routes.Handle("PUT /broken", func(*http.Request) (any, error) { return nil, errors.New("disk full") })

	got := send(routes, "PUT", "/refused", "")
	if f := failure(t, got); got.Code != http.StatusConflict || *f != *refused {
		t.Errorf("a refusal: HTTP %d %+v", got.Code, f)
	}
	got = send(routes, "PUT", "/broken", "")
	if f := failure(t, got); got.Code != http.StatusInternalServerError || f.Code != protocol.CodeInternal || f.Message != "disk full" || f.Source != "" {
		t.Errorf("another error: HTTP %d %+v", got.Code, f)
	}
}

func TestReadBodyRefusesWhatTheValueDoesNotHold(t *testing.T) {
	routes := NewRoutes(Limits{Read: time.Second, Work: time.Minute}, RouteOptions{Body: 32, Source: protocol.SourceEngine})
	routes.Handle("PUT /spec", func(r *http.Request) (any, error) {
		var spec struct {
			Name string `json:"name"`
		}
		return spec, routes.ReadBody(r, &spec)
	})
	if got := send(routes, "PUT", "/spec", `{"name":"a"}`); got.Code != http.StatusOK || strings.TrimSpace(got.Body.String()) != `{"name":"a"}` {
		t.Errorf("a body: HTTP %d %q", got.Code, got.Body)
	}
	for name, body := range map[string]string{
		"an unknown field":      `{"name":"a","other":1}`,
		"a body over the limit": `{"name":"` + strings.Repeat("a", 64) + `"}`,
		"no body":               "",
	} {
		got := send(routes, "PUT", "/spec", body)
		f := failure(t, got)
		if got.Code != http.StatusBadRequest || f.Code != protocol.CodeInvalid || f.Source != protocol.SourceEngine ||
			!strings.HasPrefix(f.Message, "the request's body: ") {
			t.Errorf("%s: HTTP %d %+v", name, got.Code, f)
		}
	}
}

func TestARouteWorksWithinItsOwnTimeoutOrElseWithinLimitsWork(t *testing.T) {
	routes := NewRoutes(Limits{Read: time.Second, Work: 2 * time.Minute}, RouteOptions{Body: 1 << 10})
	left := func(r *http.Request) (any, error) {
		deadline, ok := r.Context().Deadline()
		if !ok {
			return nil, errors.New("no deadline")
		}
		return time.Until(deadline).Round(time.Minute).String(), nil
	}
	routes.HandleWithin("POST /things", 30*time.Minute, left)
	routes.Handle("POST /things/{id}/start", left)
	for path, want := range map[string]string{"/things": `"30m0s"`, "/things/x/start": `"2m0s"`} {
		if got := send(routes, "POST", path, ""); strings.TrimSpace(got.Body.String()) != want {
			t.Errorf("%s works for %s, want %s", path, got.Body, want)
		}
	}
}

func TestARequestIsLoggedOnOneLineWithItsCaller(t *testing.T) {
	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	routes := NewRoutes(Limits{Read: time.Second, Work: time.Minute}, RouteOptions{Body: 1 << 10, Caller: func(*http.Request) string { return " uid=7" }})
	routes.Handle("PUT /refused", func(*http.Request) (any, error) {
		return nil, &protocol.Error{Code: protocol.CodeRefused, Message: "not yours"}
	})
	send(routes, "PUT", "/refused", "")
	if got, want := logged.String(), `PUT "/refused" uid=7: 403 "not yours"`+"\n"; !strings.HasSuffix(got, want) || strings.Count(got, "\n") != 1 {
		t.Errorf("logged %q, want it to end %q", got, want)
	}
}
