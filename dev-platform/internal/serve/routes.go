// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package serve

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"time"

	"github.com/a-h-i/autark8s/dev-platform/protocol"
)

// RouteOptions are what a daemon sets of how its routes read requests and log them.
type RouteOptions struct {
	// Body is the most bytes of a request's body that are read.
	Body int64
	// Source names the daemon in the failures the routes make themselves; empty leaves it out.
	Source protocol.ErrorSource
	// Caller is what a request's log line says of who sent it; nothing when nil.
	Caller func(*http.Request) string
}

// Routes answer a daemon's requests as JSON, each working to its end or its route's timeout, and log each one.
type Routes struct {
	mux     *http.ServeMux
	send    time.Duration
	work    time.Duration
	options RouteOptions
}

// NewRoutes returns routes with no route yet, working within limits.Work unless a route sets its own timeout, whose
// answers a caller has limits.Read to take once their work ends.
func NewRoutes(limits Limits, options RouteOptions) *Routes {
	return &Routes{mux: http.NewServeMux(), send: limits.Read, work: limits.Work, options: options}
}

// Handle routes a pattern to a request working for at most the routes' Limits.Work.
func (rt *Routes) Handle(pattern string, request func(r *http.Request) (any, error)) {
	rt.HandleWithin(pattern, rt.work, request)
}

// HandleWithin routes a pattern to a request working for at most timeout, answering its value as JSON or its error's
// body.
func (rt *Routes) HandleWithin(pattern string, timeout time.Duration, request func(r *http.Request) (any, error)) {
	rt.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), timeout)
		defer cancel()
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(timeout + rt.send))
		value, err := request(r.WithContext(ctx))
		switch {
		case err != nil:
			writeError(w, err)
		case value == nil:
			w.WriteHeader(http.StatusNoContent)
		default:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(value)
		}
	})
}

// ReadBody reads a request's JSON body into a value, refusing a field the value does not have.
func (rt *Routes) ReadBody(r *http.Request, into any) error {
	decoder := json.NewDecoder(io.LimitReader(r.Body, rt.options.Body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(into); err != nil {
		return &protocol.Error{Code: protocol.CodeInvalid, Message: fmt.Sprintf("the request's body: %v", err), Source: rt.options.Source}
	}
	return nil
}

func (rt *Routes) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	recorder := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
	rt.mux.ServeHTTP(recorder, r)
	caller := ""
	if rt.options.Caller != nil {
		caller = rt.options.Caller(r)
	}
	log.Printf("%s %q%s: %d %q", r.Method, r.URL.Path, caller, recorder.status, recorder.failure)
}

func writeError(w http.ResponseWriter, err error) {
	var failure *protocol.Error
	if !errors.As(err, &failure) {
		failure = &protocol.Error{Code: protocol.CodeInternal, Message: err.Error()}
	}
	if recorder, ok := w.(*statusRecorder); ok {
		recorder.failure = failure.Message
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(failure.Status())
	_ = json.NewEncoder(w).Encode(protocol.ErrorBody{Error: failure})
}

type statusRecorder struct {
	http.ResponseWriter
	status  int
	failure string
}

func (s *statusRecorder) WriteHeader(status int) {
	s.status = status
	s.ResponseWriter.WriteHeader(status)
}

func (s *statusRecorder) Unwrap() http.ResponseWriter {
	return s.ResponseWriter
}
