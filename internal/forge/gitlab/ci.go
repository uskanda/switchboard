package gitlab

import (
	"context"
	"fmt"
	"net/http"
	"net/url"

	"github.com/uskanda/switchboard/internal/forge"
)

var _ forge.CI = (*Client)(nil)

type glPipeline struct {
	ID     int64  `json:"id"`
	WebURL string `json:"web_url"`
}

type glJob struct {
	ID            int64  `json:"id"`
	Name          string `json:"name"`
	Status        string `json:"status"`
	WebURL        string `json:"web_url"`
	AllowFailure  bool   `json:"allow_failure"`
	FailureReason string `json:"failure_reason"`
}

// CommitChecks reads the jobs of the pipelines of sha, every page of each. A failed job allowed to fail counts as
// neutral, a manual job that nobody started as skipped (and as held when it may not fail), and a job stopped by its
// timeout as timed out. A pipeline without jobs yet counts as one unfinished check. The jobs of a downstream pipeline
// are not read.
func (c *Client) CommitChecks(ctx context.Context, owner, repo, sha string) ([]forge.Check, error) {
	var pipelines []glPipeline
	first := c.url(project(owner, repo)+"/pipelines", url.Values{"sha": {sha}, "per_page": {"100"}})
	if _, err := pages(ctx, c, first, 0, func(p []glPipeline) { pipelines = append(pipelines, p...) }); err != nil {
		return nil, err
	}
	var checks []forge.Check
	for _, p := range pipelines {
		var jobs []glJob
		path := fmt.Sprintf("%s/pipelines/%d/jobs", project(owner, repo), p.ID)
		if _, err := pages(ctx, c, c.url(path, url.Values{"per_page": {"100"}}), 0, func(p []glJob) { jobs = append(jobs, p...) }); err != nil {
			return nil, err
		}
		if len(jobs) == 0 {
			checks = append(checks, forge.Check{Name: fmt.Sprintf("pipeline %d", p.ID), URL: p.WebURL})
			continue
		}
		for _, j := range jobs {
			ch := forge.Check{Name: j.Name, Done: true, URL: j.WebURL, Job: j.ID}
			switch j.Status {
			case "success":
				ch.Conclusion = forge.Success
			case "failed":
				switch {
				case j.AllowFailure:
					ch.Conclusion = forge.Neutral
				case j.FailureReason == "job_execution_timeout":
					ch.Conclusion = forge.TimedOut
				default:
					ch.Conclusion = forge.Failure
				}
			case "canceled":
				ch.Conclusion = forge.Cancelled
			case "skipped":
				ch.Conclusion = forge.Skipped
			case "manual":
				ch.Conclusion = forge.Skipped
				ch.Held = !j.AllowFailure // GitLab shows the pipeline as blocked, and does not count it as passed
			default: // created, pending, running, scheduled, preparing, waiting_for_resource
				ch.Done = false
			}
			checks = append(checks, ch)
		}
	}
	return checks, nil
}

// CheckLog reads the trace of the job of ch.
func (c *Client) CheckLog(ctx context.Context, owner, repo string, ch forge.Check) (string, error) {
	if ch.Job == 0 {
		return "", nil
	}
	var raw []byte
	if _, err := c.do(ctx, http.MethodGet, c.url(fmt.Sprintf("%s/jobs/%d/trace", project(owner, repo), ch.Job), nil), nil, &raw); err != nil {
		return "", err
	}
	return string(raw), nil
}

// ChangeRequestHead reads the state and the head commit of merge request number.
func (c *Client) ChangeRequestHead(ctx context.Context, owner, repo string, number int) (*forge.ChangeRequestState, error) {
	var mr struct {
		State        string `json:"state"`
		SHA          string `json:"sha"`
		HasConflicts bool   `json:"has_conflicts"`
		MergeStatus  string `json:"detailed_merge_status"`
		TargetBranch string `json:"target_branch"`
	}
	if _, err := c.do(ctx, http.MethodGet, c.url(fmt.Sprintf("%s/merge_requests/%d", project(owner, repo), number), nil), nil, &mr); err != nil {
		return nil, err
	}
	// has_conflicts may still hold the old answer while GitLab checks the merge again. While GitLab prepares a new
	// merge request ("preparing"), it has neither its diff nor its conflicts yet.
	conflict := mr.HasConflicts && mr.MergeStatus != "checking"
	computing := mr.MergeStatus == "checking" || mr.MergeStatus == "unchecked" || mr.MergeStatus == "preparing"
	st := &forge.ChangeRequestState{State: forge.CRClosed, Head: mr.SHA, Base: mr.TargetBranch, Conflict: conflict, Computing: computing}
	switch mr.State {
	case "opened":
		st.State = forge.CROpen
	case "merged":
		st.State = forge.CRMerged
	}
	return st, nil
}

// BranchHead returns the commit at the head of branch.
func (c *Client) BranchHead(ctx context.Context, owner, repo, branch string) (string, error) {
	var b struct {
		Commit struct {
			ID string `json:"id"`
		} `json:"commit"`
	}
	if _, err := c.do(ctx, http.MethodGet, c.url(project(owner, repo)+"/repository/branches/"+url.PathEscape(branch), nil), nil, &b); err != nil {
		return "", err
	}
	return b.Commit.ID, nil
}
