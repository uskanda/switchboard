package github

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/uskanda/switchboard/internal/forge"
)

func TestCommitChecks(t *testing.T) {
	s, c := newServer(t)
	s.on("GET /repos/o/r/actions/runs", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("head_sha") != "abc" {
			t.Errorf("query = %s", r.URL.RawQuery)
		}
		jsonReply(map[string]any{"workflow_runs": []map[string]any{
			{"id": 1, "name": "CI", "status": "completed"},
			{"id": 2, "name": "Lint", "status": "queued", "html_url": "https://github.test/o/r/actions/runs/2"},
		}})(w, r)
	})
	s.on("GET /repos/o/r/actions/runs/1/jobs", jsonReply(map[string]any{"jobs": []map[string]any{
		{"id": 11, "name": "test", "status": "completed", "conclusion": "failure", "html_url": "https://github.test/j/11",
			"steps": []map[string]any{{"name": "checkout", "conclusion": "success"}, {"name": "go test", "conclusion": "failure"}}},
		{"id": 12, "name": "build", "status": "in_progress", "conclusion": nil},
	}}))
	s.on("GET /repos/o/r/actions/runs/2/jobs", jsonReply(map[string]any{"jobs": []any{}}))
	s.on("GET /repos/o/r/commits/abc/status", jsonReply(map[string]any{"statuses": []map[string]any{
		{"context": "ext/ci", "state": "error", "description": "boom", "target_url": "https://ci.test/1"},
		{"context": "ext/lint", "state": "pending"},
	}}))
	checks, err := c.CommitChecks(ctx, "o", "r", "abc")
	if err != nil {
		t.Fatal(err)
	}
	want := []forge.Check{
		{Name: "CI / test", Done: true, Conclusion: "failure", URL: "https://github.test/j/11", FailedSteps: []string{"go test"}, Job: 11},
		{Name: "CI / build", Job: 12},
		{Name: "Lint", URL: "https://github.test/o/r/actions/runs/2"},
		{Name: "ext/ci", Done: true, Conclusion: "failure", URL: "https://ci.test/1", Description: "boom"},
		{Name: "ext/lint"},
	}
	if len(checks) != len(want) {
		t.Fatalf("checks = %+v", checks)
	}
	for i := range want {
		g, w := checks[i], want[i]
		if g.Name != w.Name || g.Done != w.Done || g.Conclusion != w.Conclusion || g.URL != w.URL || g.Description != w.Description ||
			g.Job != w.Job || len(g.FailedSteps) != len(w.FailedSteps) || (len(w.FailedSteps) > 0 && g.FailedSteps[0] != w.FailedSteps[0]) {
			t.Errorf("checks[%d] = %+v, want %+v", i, g, w)
		}
	}
}

func TestCommitChecksForbidden(t *testing.T) {
	s, c := newServer(t)
	s.on("GET /repos/o/r/actions/runs", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"message":"Resource not accessible by personal access token"}`, http.StatusForbidden)
	})
	if _, err := c.CommitChecks(ctx, "o", "r", "abc"); !errors.Is(err, forge.ErrForbidden) {
		t.Fatalf("err = %v, want ErrForbidden", err)
	}
}

func TestCheckLog(t *testing.T) {
	s, c := newServer(t)
	s.on("GET /repos/o/r/actions/jobs/11/logs", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("2026-11-02T00:00:00.0000000Z --- FAIL: TestX\n"))
	})
	log, err := c.CheckLog(ctx, "o", "r", forge.Check{Job: 11})
	if err != nil || log != "2026-11-02T00:00:00.0000000Z --- FAIL: TestX\n" {
		t.Fatalf("CheckLog = %q, %v", log, err)
	}
	if log, err := c.CheckLog(ctx, "o", "r", forge.Check{}); err != nil || log != "" {
		t.Fatalf("CheckLog of a status = %q, %v, want nothing", log, err)
	}
}

func TestChangeRequestHead(t *testing.T) {
	s, c := newServer(t)
	s.on("GET /repos/o/r/pulls/48", jsonReply(map[string]any{"state": "closed", "merged": true, "head": map[string]any{"sha": "def"}}))
	s.on("GET /repos/o/r/pulls/49", jsonReply(map[string]any{"state": "open", "merged": false, "head": map[string]any{"sha": "abc"}}))
	st, err := c.ChangeRequestHead(ctx, "o", "r", 48)
	if err != nil || st.State != forge.CRMerged || st.Head != "def" {
		t.Fatalf("ChangeRequestHead(48) = %+v, %v", st, err)
	}
	st, err = c.ChangeRequestHead(ctx, "o", "r", 49)
	if err != nil || st.State != forge.CROpen || st.Head != "abc" || st.Conflict {
		t.Fatalf("ChangeRequestHead(49) = %+v, %v", st, err)
	}
}

func TestChangeRequestConflict(t *testing.T) {
	s, c := newServer(t)
	cases := map[int]struct {
		mergeable any
		state     string
		want      bool
		computing bool
	}{
		50: {false, "dirty", true, false},
		51: {nil, "unknown", false, true},
		52: {true, "behind", false, false},
		53: {false, "blocked", false, false},
		54: {true, "clean", false, false},
	}
	for n, tc := range cases {
		s.on(fmt.Sprintf("GET /repos/o/r/pulls/%d", n), jsonReply(map[string]any{
			"state": "open", "head": map[string]any{"sha": "abc"}, "mergeable": tc.mergeable, "mergeable_state": tc.state,
		}))
	}
	for n, tc := range cases {
		st, err := c.ChangeRequestHead(ctx, "o", "r", n)
		if err != nil || st.Conflict != tc.want || st.Computing != tc.computing {
			t.Errorf("ChangeRequestHead(%d) with mergeable %v, %s = %+v, %v, want Conflict %v, Computing %v", n, tc.mergeable, tc.state, st, err, tc.want, tc.computing)
		}
	}
}

func TestBranchHead(t *testing.T) {
	s, c := newServer(t)
	s.on("GET /repos/o/r/branches/main", jsonReply(map[string]any{"name": "main", "commit": map[string]any{"sha": "base1"}}))
	s.on("GET /repos/o/r/branches/gone", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"message":"Branch not found"}`, http.StatusNotFound)
	})
	sha, err := c.BranchHead(ctx, "o", "r", "main")
	if err != nil || sha != "base1" {
		t.Fatalf("BranchHead = %q, %v", sha, err)
	}
	if _, err := c.BranchHead(ctx, "o", "r", "gone"); !errors.Is(err, forge.ErrNotFound) {
		t.Fatalf("missing branch: err = %v", err)
	}
}

// A commit can have more runs, jobs and statuses than one page holds: the failed job of a later page still counts.
func TestCommitChecksReadsEveryPage(t *testing.T) {
	s, c := newServer(t)
	paged := func(path string, first, second map[string]any) {
		s.on("GET "+path, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("page") == "2" {
				jsonReply(second)(w, r)
				return
			}
			q := r.URL.Query()
			q.Set("page", "2")
			w.Header().Set("Link", fmt.Sprintf(`<http://%s%s?%s>; rel="next"`, r.Host, path, q.Encode()))
			jsonReply(first)(w, r)
		})
	}
	paged("/repos/o/r/actions/runs",
		map[string]any{"total_count": 2, "workflow_runs": []map[string]any{{"id": 1, "name": "CI", "status": "completed"}}},
		map[string]any{"total_count": 2, "workflow_runs": []map[string]any{{"id": 2, "name": "Late", "status": "completed"}}})
	paged("/repos/o/r/actions/runs/1/jobs",
		map[string]any{"total_count": 2, "jobs": []map[string]any{{"id": 11, "name": "first", "status": "completed", "conclusion": "success"}}},
		map[string]any{"total_count": 2, "jobs": []map[string]any{{"id": 12, "name": "last", "status": "completed", "conclusion": "failure"}}})
	s.on("GET /repos/o/r/actions/runs/2/jobs", jsonReply(map[string]any{"jobs": []map[string]any{
		{"id": 21, "name": "only", "status": "completed", "conclusion": "success"},
	}}))
	paged("/repos/o/r/commits/abc/status",
		map[string]any{"total_count": 2, "statuses": []map[string]any{{"context": "ext/a", "state": "success"}}},
		map[string]any{"total_count": 2, "statuses": []map[string]any{{"context": "ext/late", "state": "failure"}}})
	checks, err := c.CommitChecks(ctx, "o", "r", "abc")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, ch := range checks {
		got = append(got, ch.Name+"="+ch.Conclusion)
	}
	want := []string{"CI / first=success", "CI / last=failure", "Late / only=success", "ext/a=success", "ext/late=failure"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("checks = %v, want %v", got, want)
	}
}
