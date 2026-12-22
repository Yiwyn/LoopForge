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

func TestIssueListReturnsOnlyPageRowsAndCompactData(t *testing.T) {
	root := t.TempDir()
	s, err := repo.OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	e := engine.New(s, runtime.NewManager(filepath.Join(root, "workspaces")))
	h := New(s, e, tracker.NewService(), "", "")
	now := time.Now().UTC()
	if err := s.PutProject(domain.Project{ID: "req-list", Key: "REQ", Name: "Requirements"}); err != nil {
		t.Fatal(err)
	}
	issues := []domain.Issue{
		{ID: "req-a", ProjectID: "req-list", Number: 1, Kind: "requirement", Title: "Alpha", Status: "in_progress", WorkflowID: "wf-req", UpdatedAt: now},
		{ID: "req-b", ProjectID: "req-list", Number: 2, Kind: "requirement", Title: "Beta", Status: "todo", WorkflowID: "wf-req", UpdatedAt: now.Add(-time.Minute)},
	}
	for _, issue := range issues {
		if err := s.PutIssue(issue); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.PutRun(domain.Run{
		ID: "run-a", WorkflowID: "wf-req", Status: "running",
		ExecutionContext: domain.TelemetryContext{ProjectID: "req-list", IssueID: "req-a", ResponsibleUserID: 1},
		WorkflowSnapshot: domain.WorkflowDefinition{ID: "wf-req", Name: "Requirement flow", Nodes: []domain.WorkflowNode{{ID: "step", Name: "Implement"}}},
		Nodes:            map[string]*domain.NodeRun{"step": {NodeID: "step", Status: "running"}},
		CreatedAt:        now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.PutRun(domain.Run{
		ID: "run-b", WorkflowID: "wf-req", Status: "failed",
		ExecutionContext: domain.TelemetryContext{ProjectID: "req-list", IssueID: "req-b", ResponsibleUserID: 1},
		WorkflowSnapshot: domain.WorkflowDefinition{ID: "wf-req", Name: "Requirement flow", Nodes: []domain.WorkflowNode{{ID: "step", Name: "Implement"}}},
		Nodes:            map[string]*domain.NodeRun{"step": {NodeID: "step", Status: "failed", Error: "boom"}},
		CreatedAt:        now.Add(-time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.PutTask(domain.Task{ID: "task-a", IssueID: "req-b", WorkflowID: "wf-req", RunID: "run-b", Status: "failed", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}

	page := requestJSON[issueListPage](t, h, http.MethodGet, "/api/issues?projectId=req-list&limit=1&offset=0", nil, http.StatusOK)
	if page.Total != 2 || len(page.Items) != 1 || page.Items[0].ID != "req-b" || !page.HasMore {
		t.Fatalf("first page = %+v", page)
	}
	if page.Items[0].Summary == nil || page.Items[0].Summary.Health != "attention" || page.Items[0].Summary.LatestRunID != "run-b" {
		t.Fatalf("first page summary = %+v", page.Items[0].Summary)
	}
	if len(page.Tasks) != 1 || page.Tasks[0].ID != "task-a" {
		t.Fatalf("first page must carry only its task: %+v", page.Tasks)
	}
	if len(page.Runs) != 1 || page.Runs[0].ID != "run-b" {
		t.Fatalf("first page must carry only its compact run: %+v", page.Runs)
	}
	if page.Runs[0].Input != "" || page.Runs[0].HumanContext != "" {
		t.Fatalf("list runs must not include wide payloads: %+v", page.Runs[0])
	}
	if page.Stats == nil || page.Stats.Requirements != 2 || page.Stats.Active != 1 || page.Stats.Attention != 1 || page.Stats.Runs != 2 || page.Stats.PendingApprovals != 0 {
		t.Fatalf("page stats = %+v", page.Stats)
	}

	second := requestJSON[issueListPage](t, h, http.MethodGet, "/api/issues?projectId=req-list&limit=1&offset=1", nil, http.StatusOK)
	if second.Total != 2 || len(second.Items) != 1 || second.Items[0].ID != "req-a" || second.HasMore {
		t.Fatalf("second page = %+v", second)
	}
	if second.Items[0].Summary == nil || second.Items[0].Summary.Health != "active" || second.Items[0].Summary.LatestRunID != "run-a" {
		t.Fatalf("second page summary = %+v", second.Items[0].Summary)
	}
	if len(second.Tasks) != 0 || len(second.Runs) != 1 || second.Runs[0].ID != "run-a" {
		t.Fatalf("second page task/run payload = tasks %+v runs %+v", second.Tasks, second.Runs)
	}

	attention := requestJSON[issueListPage](t, h, http.MethodGet, "/api/issues?projectId=req-list&run=attention&limit=20", nil, http.StatusOK)
	if attention.Total != 1 || len(attention.Items) != 1 || attention.Items[0].ID != "req-b" {
		t.Fatalf("attention filter = %+v", attention)
	}
	active := requestJSON[issueListPage](t, h, http.MethodGet, "/api/issues?projectId=req-list&run=active&limit=20", nil, http.StatusOK)
	if active.Total != 1 || len(active.Items) != 1 || active.Items[0].ID != "req-a" {
		t.Fatalf("active filter = %+v", active)
	}
	query := requestJSON[issueListPage](t, h, http.MethodGet, "/api/issues?projectId=req-list&q=REQ-1&limit=20", nil, http.StatusOK)
	if query.Total != 1 || query.Items[0].ID != "req-a" {
		t.Fatalf("key query = %+v", query)
	}
}

func TestIssueStatsCountsProjectIssuesRunsAndApprovals(t *testing.T) {
	root := t.TempDir()
	s, err := repo.OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	e := engine.New(s, runtime.NewManager(filepath.Join(root, "workspaces")))
	h := New(s, e, tracker.NewService(), "", "")
	now := time.Now().UTC()
	if err := s.PutProject(domain.Project{ID: "req-stats", Key: "RST", Name: "Stats"}); err != nil {
		t.Fatal(err)
	}
	if err := s.PutProject(domain.Project{ID: "req-other", Key: "ROT", Name: "Other"}); err != nil {
		t.Fatal(err)
	}
	for _, issue := range []domain.Issue{
		{ID: "stat-active", ProjectID: "req-stats", Number: 1, Kind: "requirement", Title: "Active", Status: "in_progress", WorkflowID: "wf", AssigneeUserID: 9, UpdatedAt: now},
		{ID: "stat-wait", ProjectID: "req-stats", Number: 2, Kind: "requirement", Title: "Waiting", Status: "in_progress", WorkflowID: "wf", AssigneeID: "agent-1", AssigneeType: "agent", UpdatedAt: now},
		{ID: "stat-closed", ProjectID: "req-stats", Number: 3, Kind: "requirement", Title: "Closed", Status: "done", WorkflowID: "wf", DeliveryState: "merged", DeliveryMRURL: "https://git.example/o/r/merge_requests/1", DeliveryMRState: "merged", UpdatedAt: now},
		{ID: "stat-other", ProjectID: "req-other", Number: 1, Kind: "requirement", Title: "Other", Status: "todo", WorkflowID: "wf", UpdatedAt: now},
	} {
		if err := s.PutIssue(issue); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.PutRun(domain.Run{
		ID: "stat-run-active", WorkflowID: "wf", Status: "running",
		ExecutionContext: domain.TelemetryContext{ProjectID: "req-stats", IssueID: "stat-active"},
		Nodes:            map[string]*domain.NodeRun{"step": {NodeID: "step", Status: "running"}}, CreatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.PutRun(domain.Run{
		ID: "stat-run-wait", WorkflowID: "wf", Status: "waiting",
		ExecutionContext: domain.TelemetryContext{ProjectID: "req-stats", IssueID: "stat-wait"},
		WorkflowSnapshot: domain.WorkflowDefinition{ID: "wf", Name: "WF", Nodes: []domain.WorkflowNode{{ID: "gate", Name: "Gate", Type: "approval"}}},
		Nodes:            map[string]*domain.NodeRun{"gate": {NodeID: "gate", Status: "waiting_approval"}}, CreatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.PutRun(domain.Run{
		ID: "stat-run-direct", WorkflowID: "wf", Status: "succeeded",
		ExecutionContext: domain.TelemetryContext{ProjectID: "req-stats"},
		Nodes:            map[string]*domain.NodeRun{}, CreatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.PutRun(domain.Run{
		ID: "stat-run-other", WorkflowID: "wf", Status: "succeeded",
		ExecutionContext: domain.TelemetryContext{ProjectID: "req-other", IssueID: "stat-other"},
		Nodes:            map[string]*domain.NodeRun{}, CreatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	stats := requestJSON[issueStats](t, h, http.MethodGet, "/api/issue-stats?projectId=req-stats", nil, http.StatusOK)
	if stats.ProjectID != "req-stats" || stats.Requirements != 3 || stats.Active != 1 || stats.Attention != 1 || stats.Closed != 1 {
		t.Fatalf("project stats = %+v", stats)
	}
	if stats.Runs != 3 || stats.PendingApprovals != 1 {
		t.Fatalf("project run stats = %+v", stats)
	}
	if stats.Assignees["9"] != 1 || stats.Assignees["agent-1"] != 1 || stats.Unassigned != 1 {
		t.Fatalf("project assignee stats = %+v", stats)
	}
	all := requestJSON[issueStats](t, h, http.MethodGet, "/api/issue-stats?allProjects=1", nil, http.StatusOK)
	if all.Requirements != 4 || all.Projects["req-stats"].Requirements != 3 || all.Projects["req-other"].Requirements != 1 {
		t.Fatalf("all-project stats = %+v", all)
	}
	if all.Projects["req-stats"].Runs != 3 || all.Projects["req-other"].Runs != 1 {
		t.Fatalf("all-project run counts = %+v", all.Projects)
	}
}
