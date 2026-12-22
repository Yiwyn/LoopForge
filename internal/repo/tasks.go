package repo

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"agentflow/internal/domain"
	"gorm.io/gorm"
)

// ---------- Tasks ----------

func (r *TasksRepo) Tasks() []domain.Task {
	out := payloadList[domain.Task](r.DB, "tasks", "")
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

// TasksForProject returns only tasks whose requirement belongs to projectID.
func (r *TasksRepo) TasksForProject(projectID string) []domain.Task {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return r.Tasks()
	}
	out := payloadList[domain.Task](r.DB, "tasks", "issue_id IN (SELECT id FROM issues WHERE project_id = ?)", projectID)
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

// TasksForIssues loads tasks for a page or project of requirements in one
// batch, newest first. It keeps requirement list requests off the full tasks
// table when only the visible page needs task state.
func (r *TasksRepo) TasksForIssues(issueIDs []string) []domain.Task {
	return r.tasksForColumn("issue_id", issueIDs)
}

// TasksForRuns loads the tasks dispatched for the given run IDs in one batch,
// newest first, for run list rows.
func (r *TasksRepo) TasksForRuns(runIDs []string) []domain.Task {
	return r.tasksForColumn("run_id", runIDs)
}

func (r *TasksRepo) tasksForColumn(column string, values []string) []domain.Task {
	ids := uniqueIDs(values)
	if len(ids) == 0 {
		return []domain.Task{}
	}
	out := make([]domain.Task, 0)
	for start := 0; start < len(ids); start += 500 {
		batch := ids[start:min(start+500, len(ids))]
		out = append(out, payloadList[domain.Task](r.DB, "tasks", column+" IN ?", batch)...)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID > out[j].ID
	})
	return out
}

func (r *TasksRepo) Task(id string) (domain.Task, bool) {
	return payloadOne[domain.Task](r.DB, "tasks", id)
}

// ReleaseTaskReservation removes an unstarted dispatch so it can be retried.
func (r *TasksRepo) ReleaseTaskReservation(id string) error {
	return r.DB.Where("id = ? AND status = ? AND COALESCE(run_id, '') = ''", id, "queued").Delete(&taskRow{}).Error
}

func (r *TasksRepo) PutTask(v domain.Task) error {
	now := time.Now().UTC()
	if old, ok := r.Task(v.ID); ok {
		v.CreatedAt = old.CreatedAt
	} else {
		v.CreatedAt = now
	}
	v.UpdatedAt = now
	return upsert(r.DB, "tasks", map[string]any{
		"id": v.ID, "issue_id": v.IssueID, "run_id": v.RunID, "status": v.Status,
		"payload": mustJSON(v), "created_at": timePtr(v.CreatedAt), "updated_at": timePtr(v.UpdatedAt),
	})
}

// UpdateTaskStatus reconciles an existing task without re-creating it if its
// issue and execution history were deleted in the meantime.
func (r *TasksRepo) UpdateTaskStatus(v domain.Task, status string) error {
	v.Status, v.UpdatedAt = status, time.Now().UTC()
	return r.DB.Model(&taskRow{}).Where("id = ? AND issue_id = ? AND COALESCE(run_id, '') = ?", v.ID, v.IssueID, v.RunID).
		Updates(map[string]any{"status": v.Status, "payload": mustJSON(v), "updated_at": timePtr(v.UpdatedAt)}).Error
}

// createTask uses the task's primary key as the cross-instance idempotency key.
func (r *TasksRepo) createTask(tx *gorm.DB, v domain.Task) (domain.Task, bool, error) {
	if strings.TrimSpace(v.ID) == "" || strings.TrimSpace(v.IssueID) == "" {
		return domain.Task{}, false, fmt.Errorf("task id and issue id are required")
	}
	now := time.Now().UTC()
	v.CreatedAt, v.UpdatedAt = now, now
	created, err := insertIgnore(tx, "tasks", map[string]any{
		"id": v.ID, "issue_id": v.IssueID, "run_id": v.RunID, "status": v.Status,
		"payload": mustJSON(v), "created_at": timePtr(v.CreatedAt), "updated_at": timePtr(v.UpdatedAt),
	})
	if err == nil && created {
		return v, true, nil
	}
	if err != nil && !errors.Is(err, gorm.ErrDuplicatedKey) {
		return domain.Task{}, false, err
	}
	existing, ok := payloadOne[domain.Task](tx, "tasks", v.ID)
	if !ok {
		return domain.Task{}, false, fmt.Errorf("task reservation was not persisted")
	}
	return existing, false, nil
}

// deleteIssueTasks participates in the issue deletion transaction.
func (r *TasksRepo) deleteIssueTasks(tx *gorm.DB, issueID string) error {
	return tx.Where("issue_id = ?", issueID).Delete(&taskRow{}).Error
}

// IssueHasTasks reports whether the issue was ever dispatched: every LOOP
// dispatch reserves a Task first, and nothing else creates one.
func (r *TasksRepo) IssueHasTasks(issueID string) (bool, error) {
	var n int64
	if err := r.DB.Model(&taskRow{}).Where("issue_id = ?", issueID).Limit(1).Count(&n).Error; err != nil {
		return false, err
	}
	return n > 0, nil
}

// TaskSyncHeaders loads the minimal columns task reconciliation needs; full
// task payloads are fetched only for rows whose status actually changes.
func (r *TasksRepo) TaskSyncHeaders(projectID string) []domain.Task {
	var rows []struct {
		ID      string     `gorm:"column:id"`
		IssueID string     `gorm:"column:issue_id"`
		RunID   string     `gorm:"column:run_id"`
		Status  string     `gorm:"column:status"`
		Created *time.Time `gorm:"column:created_at"`
	}
	q := r.DB.Table("tasks").Select("id, COALESCE(issue_id, '') AS issue_id, COALESCE(run_id, '') AS run_id, COALESCE(status, '') AS status, created_at")
	if projectID = strings.TrimSpace(projectID); projectID != "" {
		q = q.Where("issue_id IN (SELECT id FROM issues WHERE project_id = ?)", projectID)
	}
	if err := q.Find(&rows).Error; err != nil {
		return []domain.Task{}
	}
	out := make([]domain.Task, 0, len(rows))
	for _, row := range rows {
		task := domain.Task{ID: row.ID, IssueID: row.IssueID, RunID: row.RunID, Status: row.Status}
		if row.Created != nil {
			task.CreatedAt = *row.Created
		}
		out = append(out, task)
	}
	return out
}

// IssueListTasks loads only the task fields requirement list summaries read:
// the latest task per requirement plus any still-active tasks. Task payloads
// carry wide repository and dispatch context, so the projection stays in SQL.
func (r *TasksRepo) IssueListTasks(issueIDs []string) []domain.Task {
	ids := uniqueIDs(issueIDs)
	if len(ids) == 0 {
		return []domain.Task{}
	}
	workflowExpr := r.sqlColumnJSONText("t.payload", "workflowId")
	out := make([]domain.Task, 0)
	for start := 0; start < len(ids); start += 500 {
		batch := ids[start:min(start+500, len(ids))]
		query := `SELECT issue_id, id, run_id, status, workflow_id, created_at FROM (
			SELECT t.issue_id AS issue_id, t.id AS id, COALESCE(t.run_id, '') AS run_id, t.status AS status,
				` + workflowExpr + ` AS workflow_id, t.created_at AS created_at,
				ROW_NUMBER() OVER (PARTITION BY t.issue_id ORDER BY t.created_at DESC, t.id DESC) AS rn
			FROM tasks t WHERE t.issue_id IN (` + sqlPlaceholders(len(batch)) + `)
		) ranked WHERE rn = 1 OR status IN ('queued', 'dispatched', 'running')`
		var rows []struct {
			IssueID    string     `gorm:"column:issue_id"`
			ID         string     `gorm:"column:id"`
			RunID      string     `gorm:"column:run_id"`
			Status     string     `gorm:"column:status"`
			WorkflowID string     `gorm:"column:workflow_id"`
			Created    *time.Time `gorm:"column:created_at"`
		}
		if err := r.DB.Raw(query, sqlArgList(batch)...).Scan(&rows).Error; err != nil {
			// Fallback for engines/wrappers without window functions.
			for _, task := range r.TasksForIssues(batch) {
				out = append(out, domain.Task{
					ID: task.ID, IssueID: task.IssueID, RunID: task.RunID,
					WorkflowID: task.WorkflowID, Status: task.Status, CreatedAt: task.CreatedAt,
				})
			}
			continue
		}
		for _, row := range rows {
			task := domain.Task{
				ID: row.ID, IssueID: row.IssueID, RunID: row.RunID,
				Status: row.Status, WorkflowID: row.WorkflowID,
			}
			if row.Created != nil {
				task.CreatedAt = *row.Created
			}
			out = append(out, task)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID > out[j].ID
	})
	return out
}
