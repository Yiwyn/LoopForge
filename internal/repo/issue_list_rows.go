package repo

import (
	"sort"
	"strings"

	"agentflow/internal/domain"
)

// IssueListRows loads compact requirement rows for list summary calculation.
// Description is kept because requirement search includes it; the audit trail
// and clarification history stay on the detail endpoint.
func (r *IssuesRepo) IssueListRows(projectID string) []domain.Issue {
	projectID = strings.TrimSpace(projectID)
	remove := "JSON_REMOVE(payload, '$.operations', '$.clarification.history')"
	if !r.isMySQL() {
		remove = "json_remove(payload, '$.operations', '$.clarification.history')"
	}
	var rows []issueRow
	q := r.DB.Table("issues").Select("id, project_id, number, title, status, kind, source, workflow_id, assignee_user_id, created_at, updated_at, " + remove + " AS payload")
	if projectID != "" {
		q = q.Where("project_id = ?", projectID)
	}
	if err := q.Order("updated_at DESC, number DESC, id DESC").Find(&rows).Error; err != nil {
		// Older sqlite builds may lack json_remove; keep the list functional.
		if projectID != "" {
			return r.ProjectIssues(projectID)
		}
		return r.Issues()
	}
	out := make([]domain.Issue, 0, len(rows))
	for _, row := range rows {
		var issue domain.Issue
		if jsonUnmarshal(row.Payload, &issue) != nil {
			continue
		}
		if row.ProjectID != "" {
			issue.ProjectID = row.ProjectID
		}
		if row.AssigneeUserID != nil {
			issue.AssigneeUserID = *row.AssigneeUserID
		} else {
			issue.AssigneeUserID = 0
		}
		out = append(out, issue)
	}
	return out
}

// IssuesByIDs loads full requirement payloads for the selected list page and
// its relation rows.
func (r *IssuesRepo) IssuesByIDs(ids []string) []domain.Issue {
	ids = uniqueIDs(ids)
	if len(ids) == 0 {
		return []domain.Issue{}
	}
	out := make([]domain.Issue, 0, len(ids))
	for start := 0; start < len(ids); start += 500 {
		batch := ids[start:min(start+500, len(ids))]
		var rows []issueRow
		if err := r.DB.Where("id IN ("+sqlPlaceholders(len(batch))+")", sqlArgList(batch)...).Find(&rows).Error; err != nil {
			continue
		}
		for _, row := range rows {
			var issue domain.Issue
			if jsonUnmarshal(row.Payload, &issue) != nil {
				continue
			}
			if row.AssigneeUserID != nil {
				issue.AssigneeUserID = *row.AssigneeUserID
			} else {
				issue.AssigneeUserID = 0
			}
			out = append(out, issue)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// IssueSyncRows loads the fields task reconciliation derives issue state from,
// keeping description and audit payloads off the 2-second sync path.
func (r *IssuesRepo) IssueSyncRows(projectID string) []domain.Issue {
	projectID = strings.TrimSpace(projectID)
	remove := "JSON_REMOVE(payload, '$.description', '$.operations', '$.clarification.history')"
	if !r.isMySQL() {
		remove = "json_remove(payload, '$.description', '$.operations', '$.clarification.history')"
	}
	var rows []issueRow
	q := r.DB.Table("issues").Select("id, project_id, number, title, status, kind, source, workflow_id, assignee_user_id, created_at, updated_at, " + remove + " AS payload")
	if projectID != "" {
		q = q.Where("project_id = ?", projectID)
	}
	if err := q.Find(&rows).Error; err != nil {
		if projectID != "" {
			return r.ProjectIssues(projectID)
		}
		return r.Issues()
	}
	out := make([]domain.Issue, 0, len(rows))
	for _, row := range rows {
		var issue domain.Issue
		if jsonUnmarshal(row.Payload, &issue) != nil {
			continue
		}
		if row.ProjectID != "" {
			issue.ProjectID = row.ProjectID
		}
		if row.AssigneeUserID != nil {
			issue.AssigneeUserID = *row.AssigneeUserID
		} else {
			issue.AssigneeUserID = 0
		}
		out = append(out, issue)
	}
	return out
}
