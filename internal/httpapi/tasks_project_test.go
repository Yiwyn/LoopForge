package httpapi

import (
	"net/http"
	"testing"
	"time"

	"agentflow/internal/domain"
	"agentflow/internal/engine"
	"agentflow/internal/repo"
	"agentflow/internal/runtime"
	"agentflow/internal/tracker"
)

func TestTaskListFiltersByProject(t *testing.T) {
	s, err := repo.OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	h := New(s, engine.New(s, runtime.NewManager(t.TempDir())), tracker.NewService(), "", "")
	i1 := domain.Issue{ID: "task-project-i1", ProjectID: "task-project-p1", Title: "one"}
	i2 := domain.Issue{ID: "task-project-i2", ProjectID: "task-project-p2", Title: "two"}
	for _, issue := range []domain.Issue{i1, i2} {
		if err := s.PutIssue(issue); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.DeleteIssue(issue.ID) })
	}
	t1 := domain.Task{ID: "task-project-t1", IssueID: i1.ID, Status: "completed", CreatedAt: time.Now().UTC().Add(-time.Minute)}
	t2 := domain.Task{ID: "task-project-t2", IssueID: i2.ID, Status: "completed", CreatedAt: time.Now().UTC()}
	for _, task := range []domain.Task{t1, t2} {
		if err := s.PutTask(task); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.DB.Exec("DELETE FROM tasks WHERE id = ?", task.ID) })
	}
	got := requestJSON[[]domain.Task](t, h, http.MethodGet, "/api/tasks?projectId=task-project-p1", nil, http.StatusOK)
	if len(got) != 1 || got[0].ID != t1.ID {
		t.Fatalf("/api/tasks?projectId = %+v, want only %s", got, t1.ID)
	}
	all := requestJSON[[]domain.Task](t, h, http.MethodGet, "/api/tasks", nil, http.StatusOK)
	if len(all) < 2 {
		t.Fatalf("/api/tasks must remain unfiltered without projectId: %+v", all)
	}
}
