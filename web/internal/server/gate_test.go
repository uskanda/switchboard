package server

import (
	"context"
	"net/http"
	"testing"

	"github.com/uskanda/switchboard/inboxapi"
)

func (f *fakeInbox) StopGate(context.Context) error {
	if f.err != nil {
		return f.err
	}
	f.stopped++
	return nil
}

// The stop of the merge gate is passed on to the inbox service.
func TestTheStopOfTheGateIsPassedOn(t *testing.T) {
	f := &fakeInbox{}
	if w := do(newServer(f), "POST", "/api/gate/stop", `{}`, good); w.Code != http.StatusNoContent || f.stopped != 1 {
		t.Fatalf("status = %d, stopped = %d", w.Code, f.stopped)
	}
	// What the inbox service answers reaches the page.
	f = &fakeInbox{err: &inboxapi.Error{Code: inboxapi.CodeNotFound, Message: "no such endpoint"}}
	if w := do(newServer(f), "POST", "/api/gate/stop", `{}`, good); w.Code != http.StatusNotFound {
		t.Fatalf("an inbox service without a gate: status = %d", w.Code)
	}
}

// The stop gets the checks of a merge: a page of another origin, or a body that is not sent as JSON, is refused.
func TestStoppingTheGateFromElsewhereIsRefused(t *testing.T) {
	for name, tc := range map[string]struct {
		h    map[string]string
		want int
	}{
		"other origin":  {map[string]string{"Content-Type": "application/json", "Origin": "https://evil.example"}, http.StatusForbidden},
		"rebound host":  {map[string]string{"Content-Type": "application/json", "Origin": "http://" + listen, "Host": "evil.example:8783"}, http.StatusMisdirectedRequest},
		"form encoding": {map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Origin": "http://" + listen}, http.StatusUnsupportedMediaType},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeInbox{}
			if w := do(newServer(f), "POST", "/api/gate/stop", `{}`, tc.h); w.Code != tc.want || f.stopped != 0 {
				t.Fatalf("status = %d, want %d; stopped = %d", w.Code, tc.want, f.stopped)
			}
		})
	}
}

// The page can stop the gate and nothing else: it is resumed on the host of the inbox service.
func TestThePageCannotResumeTheGate(t *testing.T) {
	f := &fakeInbox{}
	for _, path := range []string{"/api/gate/resume", "/api/gate/start", "/api/gate"} {
		if w := do(newServer(f), "POST", path, `{}`, good); w.Code != http.StatusNotFound {
			t.Errorf("POST %s: status = %d, want 404", path, w.Code)
		}
	}
	if w := do(newServer(f), "GET", "/api/gate/stop", ``, good); w.Code != http.StatusNotFound || f.stopped != 0 {
		t.Errorf("GET /api/gate/stop: status = %d, stopped = %d", w.Code, f.stopped)
	}
}

// The page cannot put a lowered level back either: that is done on the host of the inbox service.
func TestThePageCannotPutALoweredLevelBack(t *testing.T) {
	f := &fakeInbox{}
	for _, path := range []string{"/api/gate/restore", "/api/gate/restore/gh:o%2Fr", "/api/gate/demoted", "/api/gate/level"} {
		for _, method := range []string{"POST", "PUT", "DELETE"} {
			if w := do(newServer(f), method, path, `{"project":"gh:o/r"}`, good); w.Code != http.StatusNotFound {
				t.Errorf("%s %s: status = %d, want 404", method, path, w.Code)
			}
		}
	}
}
