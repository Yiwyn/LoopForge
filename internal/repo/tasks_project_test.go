package repo

import (
	"fmt"
	"testing"
	"time"

	"agentflow/internal/domain"
)

func TestTasksForProjectFiltersByIssueProject(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	prefix := fmt.Sprintf("tasks-project-%d-", time.Now().UnixNano())
	p1, p2 := prefix+"p1", prefix+"p2"
	i1 := domain.Issue{ID: prefix + "i1", ProjectID: p1, Title: "one"}
	i2 := domain.Issue{ID: prefix + "i2", ProjectID: p2, Title: "two"}
	for _, issue := range []domain.Issue{i1, i2} {
		if err := s.PutIssue(issue); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.DeleteIssue(issue.ID) })
	}
	t1 := domain.Task{ID: prefix + "t1", IssueID: i1.ID, Status: "completed", CreatedAt: time.Now().UTC().Add(-time.Minute)}
	t2 := domain.Task{ID: prefix + "t2", IssueID: i2.ID, Status: "completed", CreatedAt: time.Now().UTC()}
	for _, task := range []domain.Task{t1, t2} {
		if err := s.PutTask(task); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.DB.Where("id = ?", task.ID).Delete(&taskRow{}) })
	}
	got := s.TasksForProject(p1)
	if len(got) != 1 || got[0].ID != t1.ID {
		t.Fatalf("TasksForProject(%s) = %+v, want only %s", p1, got, t1.ID)
	}
	if all := s.TasksForProject(""); len(all) < 2 {
		t.Fatalf("empty project filter must keep all tasks: %+v", all)
	}
}
