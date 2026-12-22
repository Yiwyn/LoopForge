package httpapi

import (
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"agentflow/internal/domain"
	"agentflow/internal/engine"
	"agentflow/internal/repo"
	"agentflow/internal/runtime"
	"agentflow/internal/tracker"
)

func TestRunListReturnsOnlyPageRowsAndCompactContext(t *testing.T) {
	root := t.TempDir()
	s, err := repo.OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	e := engine.New(s, runtime.NewManager(filepath.Join(root, "workspaces")))
	h := New(s, e, tracker.NewService(), "", "")
	now := time.Now().UTC()
	if err := s.PutProject(domain.Project{ID: "run-list", Key: "RUN", Name: "Runs"}); err != nil {
		t.Fatal(err)
	}
	if err := s.PutProject(domain.Project{ID: "run-other", Key: "OTH", Name: "Other"}); err != nil {
		t.Fatal(err)
	}
	for _, issue := range []domain.Issue{
		{ID: "run-issue-1", ProjectID: "run-list", Number: 1, Kind: "requirement", Title: "Run alpha", Status: "in_progress"},
		{ID: "run-issue-2", ProjectID: "run-list", Number: 2, Kind: "requirement", Title: "Run beta", Status: "in_progress"},
		{ID: "run-issue-other", ProjectID: "run-other", Number: 1, Kind: "requirement", Title: "Other issue", Status: "in_progress"},
	} {
		if err := s.PutIssue(issue); err != nil {
			t.Fatal(err)
		}
	}
	makeRun := func(run domain.Run) {
		t.Helper()
		if err := s.PutRun(run); err != nil {
			t.Fatal(err)
		}
	}
	makeRun(domain.Run{
		ID: "run-newest", WorkflowID: "wf", Status: "waiting", Input: "waiting input", HumanContext: "wide context",
		ExecutionContext: domain.TelemetryContext{ProjectID: "run-list", IssueID: "run-issue-1"},
		WorkflowSnapshot: domain.WorkflowDefinition{ID: "wf", Name: "Flow", Nodes: []domain.WorkflowNode{{ID: "gate", Name: "Gate", Type: "approval"}}},
		Nodes:            map[string]*domain.NodeRun{"gate": {NodeID: "gate", Status: "waiting_approval"}},
		Usage:            domain.TokenUsage{TotalTokens: 50}, CreatedAt: now, UpdatedAt: now,
	})
	makeRun(domain.Run{
		ID: "run-mid", WorkflowID: "wf", Status: "running",
		ExecutionContext: domain.TelemetryContext{ProjectID: "run-list", IssueID: "run-issue-2"},
		WorkflowSnapshot: domain.WorkflowDefinition{ID: "wf", Name: "Flow"},
		Nodes:            map[string]*domain.NodeRun{"step": {NodeID: "step", Status: "failed", Error: "boom"}},
		Usage:            domain.TokenUsage{TotalTokens: 25}, CreatedAt: now.Add(-time.Minute), UpdatedAt: now.Add(-time.Minute),
	})
	makeRun(domain.Run{
		ID: "run-old", WorkflowID: "wf", Status: "succeeded",
		ExecutionContext: domain.TelemetryContext{ProjectID: "run-list", IssueID: "run-issue-1"},
		Nodes:            map[string]*domain.NodeRun{}, Usage: domain.TokenUsage{TotalTokens: 100}, CreatedAt: now.Add(-2 * time.Minute),
	})
	makeRun(domain.Run{
		ID: "run-failed", WorkflowID: "wf", Status: "failed",
		ExecutionContext: domain.TelemetryContext{ProjectID: "run-list"},
		Nodes:            map[string]*domain.NodeRun{}, CreatedAt: now.Add(-3 * time.Minute),
	})
	makeRun(domain.Run{
		ID: "run-workspace", Kind: domain.RunKindWorkspace, WorkflowID: "wf", Status: "waiting",
		ExecutionContext: domain.TelemetryContext{ProjectID: "run-list", IssueID: "run-issue-1"},
		Nodes:            map[string]*domain.NodeRun{}, CreatedAt: now,
	})
	makeRun(domain.Run{
		ID: "run-other", WorkflowID: "wf", Status: "succeeded",
		ExecutionContext: domain.TelemetryContext{ProjectID: "run-other", IssueID: "run-issue-other"},
		Nodes:            map[string]*domain.NodeRun{}, CreatedAt: now,
	})
	if err := s.PutTask(domain.Task{ID: "run-task-1", IssueID: "run-issue-1", WorkflowID: "wf", RunID: "run-newest", Status: "running", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}

	page := requestJSON[runListPage](t, h, http.MethodGet, "/api/runs?projectId=run-list&limit=1&offset=0", nil, http.StatusOK)
	if page.Total != 4 || len(page.Items) != 1 || page.Items[0].ID != "run-newest" || !page.HasMore {
		t.Fatalf("first page = %+v", page)
	}
	if page.Items[0].HumanContext != "" || len(page.Items[0].Repositories) != 0 {
		t.Fatalf("list runs must stay compact: %+v", page.Items[0])
	}
	if len(page.Tasks) != 1 || page.Tasks[0].ID != "run-task-1" {
		t.Fatalf("page tasks = %+v", page.Tasks)
	}
	if len(page.Issues) != 1 || page.Issues[0].ID != "run-issue-1" || page.Issues[0].Title != "Run alpha" {
		t.Fatalf("page issues = %+v", page.Issues)
	}

	second := requestJSON[runListPage](t, h, http.MethodGet, "/api/runs?projectId=run-list&limit=1&offset=1", nil, http.StatusOK)
	if len(second.Items) != 1 || second.Items[0].ID != "run-mid" || !second.HasMore {
		t.Fatalf("second page = %+v", second)
	}
	if len(second.Tasks) != 0 {
		t.Fatalf("second page should not carry the first page task: %+v", second.Tasks)
	}

	failedStep := requestJSON[runListPage](t, h, http.MethodGet, "/api/runs?projectId=run-list&filter=failedstep&limit=20", nil, http.StatusOK)
	if failedStep.Total != 1 || len(failedStep.Items) != 1 || failedStep.Items[0].ID != "run-mid" {
		t.Fatalf("failedstep filter = %+v", failedStep)
	}
	waiting := requestJSON[runListPage](t, h, http.MethodGet, "/api/runs?projectId=run-list&filter=waiting&limit=20", nil, http.StatusOK)
	if waiting.Total != 1 || waiting.Items[0].ID != "run-newest" {
		t.Fatalf("waiting filter = %+v", waiting)
	}
	query := requestJSON[runListPage](t, h, http.MethodGet, "/api/runs?projectId=run-list&q=beta&limit=20", nil, http.StatusOK)
	if query.Total != 1 || query.Items[0].ID != "run-mid" {
		t.Fatalf("query = %+v", query)
	}
	byIssue := requestJSON[runListPage](t, h, http.MethodGet, "/api/runs?projectId=run-list&q=Run%20alpha&limit=20", nil, http.StatusOK)
	if byIssue.Total != 2 {
		t.Fatalf("issue-title query = %+v", byIssue)
	}
	activePage := requestJSON[runListPage](t, h, http.MethodGet, "/api/runs?projectId=run-list&filter=active&limit=20", nil, http.StatusOK)
	if activePage.Total != 0 || len(activePage.Items) != 0 {
		t.Fatalf("failedstep run must not appear as active: %+v", activePage)
	}
	succeeded := requestJSON[runListPage](t, h, http.MethodGet, "/api/runs?projectId=run-list&filter=succeeded&limit=20", nil, http.StatusOK)
	if succeeded.Total != 1 || succeeded.Items[0].ID != "run-old" {
		t.Fatalf("succeeded filter = %+v", succeeded)
	}
	failed := requestJSON[runListPage](t, h, http.MethodGet, "/api/runs?projectId=run-list&filter=failed&limit=20", nil, http.StatusOK)
	if failed.Total != 1 || failed.Items[0].ID != "run-failed" {
		t.Fatalf("failed filter = %+v", failed)
	}
	approval := requestJSON[runListPage](t, h, http.MethodGet, "/api/runs?projectId=run-list&filter=approval&limit=20", nil, http.StatusOK)
	if approval.Total != 1 || len(approval.Items) != 1 || approval.Items[0].ID != "run-newest" {
		t.Fatalf("approval filter = %+v", approval)
	}
	stats := requestJSON[runStats](t, h, http.MethodGet, "/api/run-stats?projectId=run-list", nil, http.StatusOK)
	if stats.Total != 4 || stats.Counts.All != 4 || stats.Counts.Waiting != 1 || stats.Counts.FailedStep != 1 || stats.Counts.Succeeded != 1 || stats.Counts.Failed != 1 || stats.Counts.Active != 0 {
		t.Fatalf("list stats = %+v", stats)
	}
	stats2 := requestJSON[runStats](t, h, http.MethodGet, "/api/run-stats?projectId=run-other", nil, http.StatusOK)
	if stats2.Total != 1 || stats2.Counts.All != 1 {
		t.Fatalf("other project stats = %+v", stats2)
	}
}

func TestRunStatsCountsStatusesTokensLiveAndApprovals(t *testing.T) {
	root := t.TempDir()
	s, err := repo.OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	e := engine.New(s, runtime.NewManager(filepath.Join(root, "workspaces")))
	h := New(s, e, tracker.NewService(), "", "")
	now := time.Now().UTC()
	if err := s.PutProject(domain.Project{ID: "run-stats", Key: "RST", Name: "Stats"}); err != nil {
		t.Fatal(err)
	}
	if err := s.PutIssue(domain.Issue{ID: "run-stat-issue", ProjectID: "run-stats", Number: 1, Kind: "requirement", Title: "Stats issue", Status: "in_progress"}); err != nil {
		t.Fatal(err)
	}
	for _, run := range []domain.Run{
		{ID: "stat-wait", WorkflowID: "wf", Status: "waiting", ExecutionContext: domain.TelemetryContext{ProjectID: "run-stats", IssueID: "run-stat-issue"},
			WorkflowSnapshot: domain.WorkflowDefinition{ID: "wf", Name: "Flow"}, Nodes: map[string]*domain.NodeRun{"gate": {NodeID: "gate", Status: "waiting_approval"}},
			Usage: domain.TokenUsage{TotalTokens: 50}, CreatedAt: now, UpdatedAt: now},
		{ID: "stat-running", WorkflowID: "wf", Status: "running", ExecutionContext: domain.TelemetryContext{ProjectID: "run-stats"},
			WorkflowSnapshot: domain.WorkflowDefinition{ID: "wf", Name: "Flow"}, Nodes: map[string]*domain.NodeRun{"step": {NodeID: "step", Status: "failed"}},
			Usage: domain.TokenUsage{TotalTokens: 25}, CreatedAt: now.Add(-time.Minute), UpdatedAt: now.Add(-time.Minute)},
		{ID: "stat-succeeded", WorkflowID: "wf", Status: "succeeded", ExecutionContext: domain.TelemetryContext{ProjectID: "run-stats"},
			Nodes: map[string]*domain.NodeRun{}, Usage: domain.TokenUsage{TotalTokens: 100}, CreatedAt: now.Add(-2 * time.Minute)},
		{ID: "stat-failed", WorkflowID: "wf", Status: "failed", ExecutionContext: domain.TelemetryContext{ProjectID: "run-stats"},
			Nodes: map[string]*domain.NodeRun{}, CreatedAt: now.Add(-3 * time.Minute)},
		{ID: "stat-workspace", Kind: domain.RunKindWorkspace, WorkflowID: "wf", Status: "waiting", ExecutionContext: domain.TelemetryContext{ProjectID: "run-stats"},
			Nodes: map[string]*domain.NodeRun{}, Usage: domain.TokenUsage{TotalTokens: 999}, CreatedAt: now},
	} {
		if err := s.PutRun(run); err != nil {
			t.Fatal(err)
		}
	}
	stats := requestJSON[runStats](t, h, http.MethodGet, "/api/run-stats?projectId=run-stats", nil, http.StatusOK)
	if stats.Total != 4 || stats.Succeeded != 1 || stats.Failed != 1 || stats.TotalTokens != 175 {
		t.Fatalf("run stats = %+v", stats)
	}
	if !stats.Live || stats.PendingApprovals != 1 {
		t.Fatalf("run live/approval stats = %+v", stats)
	}
	if stats.Counts.All != 4 || stats.Counts.Waiting != 1 || stats.Counts.FailedStep != 1 || stats.Counts.Succeeded != 1 || stats.Counts.Failed != 1 || stats.Counts.Active != 0 {
		t.Fatalf("run filter counts = %+v", stats.Counts)
	}
	filtered := requestJSON[runStats](t, h, http.MethodGet, "/api/run-stats?projectId=run-stats&q=Stats", nil, http.StatusOK)
	if filtered.Counts.All != 1 || filtered.Total != 4 {
		t.Fatalf("query-filtered counts should keep overview totals: %+v", filtered)
	}
}
