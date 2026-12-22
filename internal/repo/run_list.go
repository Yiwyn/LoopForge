package repo

import (
	"errors"
	"sort"
	"strings"
	"time"

	"agentflow/internal/domain"

	mysqldriver "github.com/go-sql-driver/mysql"
)

// RunListQuery is the SQL-side scope and display filter for run list pages,
// counts and statistics. It is deliberately separate from HTTP handlers so
// every list request uses the same indexed predicate.
type RunListQuery struct {
	ProjectID              string
	WorkflowID             string
	Search                 string
	Filter                 string
	ResponsibleUserID      int64
	Restricted             bool
	AllowedProjects        map[string]bool
	ViewerUserID           int64
	IncludeEvolutionReplay bool
}

type RunListCounts struct {
	All        int
	Active     int
	FailedStep int
	Queued     int
	Paused     int
	Waiting    int
	Succeeded  int
	Failed     int
	Cancelled  int
}

type RunListOverview struct {
	Total       int
	Succeeded   int
	Failed      int
	TotalTokens int64
	Live        bool
}

type RunListPageResult struct {
	Runs  []domain.Run
	Total int
}

type runListExprs struct {
	project     string
	issue       string
	responsible string
}

func (r *RunsRepo) runListExprs(useColumns bool) runListExprs {
	project := r.sqlColumnJSONText("runs.execution_context", "projectId")
	issue := r.sqlColumnJSONText("runs.execution_context", "issueId")
	var responsible string
	if r.isMySQL() {
		responsible = "COALESCE(CAST(JSON_EXTRACT(runs.execution_context, '$.responsibleUserId') AS SIGNED), 0)"
	} else {
		responsible = "COALESCE(CAST(json_extract(runs.execution_context, '$.responsibleUserId') AS INTEGER), 0)"
	}
	out := runListExprs{
		project:     "NULLIF(" + project + ", '')",
		issue:       "NULLIF(" + issue + ", '')",
		responsible: responsible,
	}
	if useColumns && r.isMySQL() {
		out.project = "NULLIF(runs.exec_project_id, '')"
		out.issue = "NULLIF(runs.exec_issue_id, '')"
	}
	return out
}

// withRunListExprs prefers the indexed generated columns from migration 057 on
// MySQL and falls back to JSON_EXTRACT when a deployment has not applied it.
func (r *RunsRepo) withRunListExprs(fn func(runListExprs) error) error {
	if !r.isMySQL() {
		return fn(r.runListExprs(false))
	}
	err := fn(r.runListExprs(true))
	if err != nil && isMissingRunListColumn(err) {
		return fn(r.runListExprs(false))
	}
	return err
}

func isMissingRunListColumn(err error) bool {
	if err == nil {
		return false
	}
	var mysqlErr *mysqldriver.MySQLError
	if errors.As(err, &mysqlErr) && mysqlErr.Number == 1054 {
		return strings.Contains(mysqlErr.Message, "exec_") || strings.Contains(mysqlErr.Message, "Unknown column")
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unknown column") && strings.Contains(msg, "exec_")
}

func (r *RunsRepo) runListFrom(e runListExprs) string {
	return "FROM runs LEFT JOIN issues li ON li.id = " + e.issue
}

func sqlPlaceholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

func sqlArgList(values []string) []any {
	out := make([]any, len(values))
	for i, value := range values {
		out[i] = value
	}
	return out
}

func (r *RunsRepo) runListFilterSQL(e runListExprs, key string) (string, []any, error) {
	key = strings.ToLower(strings.TrimSpace(key))
	if key == "" || key == "all" {
		return "1=1", nil, nil
	}
	status := "LOWER(COALESCE(runs.status, ''))"
	pauseReq := "COALESCE(runs.pause_requested, 0) = 1"
	cancelReq := "COALESCE(runs.cancel_requested, 0) = 1"
	group := "COALESCE(" + r.sqlColumnJSONText("runs.snapshot", "collaborationMode") + ", '') = 'group'"
	hasFailed := "EXISTS (SELECT 1 FROM run_nodes rn WHERE rn.run_id = runs.id AND rn.status = 'failed')"
	hasWaitingNode := "EXISTS (SELECT 1 FROM run_nodes rn WHERE rn.run_id = runs.id AND rn.status = 'waiting_approval')"
	awaiting := "(NOT (" + group + ") AND NOT (" + pauseReq + ") AND NOT (" + cancelReq + ") AND (" + status + " = 'waiting' OR (" + status + " = 'running' AND " + hasWaitingNode + ")))"
	failedStep := "((" + status + " = 'running' OR (" + status + " = 'waiting' AND " + awaiting + ")) AND NOT (" + pauseReq + ") AND NOT (" + cancelReq + ") AND " + hasFailed + ")"
	switch key {
	case "active":
		return "(" + status + " = 'running' AND NOT (" + pauseReq + ") AND NOT (" + cancelReq + ") AND NOT " + awaiting + " AND NOT " + failedStep + ")", nil, nil
	case "failedstep":
		return failedStep, nil, nil
	case "queued":
		return status + " = 'queued'", nil, nil
	case "paused":
		return "(" + pauseReq + " OR " + status + " = 'paused')", nil, nil
	case "waiting":
		return "(" + awaiting + " AND NOT " + failedStep + ")", nil, nil
	case "succeeded":
		return status + " = 'succeeded'", nil, nil
	case "failed":
		return status + " = 'failed'", nil, nil
	case "cancelled":
		return status + " IN ('cancelled', 'canceled')", nil, nil
	case "approval":
		// Mirrors the approvals page: waiting gates, including a paused gate or
		// one with a parallel failed node, but never workspaces, retired groups
		// or the automatic baseline-alignment workflow.
		snapshotID := "COALESCE(" + r.sqlColumnJSONText("runs.snapshot", "id") + ", '')"
		baseline := "(runs.workflow_id = 'scheduled-baseline-align' OR " + snapshotID + " = 'scheduled-baseline-align')"
		return "(" + status + " = 'waiting' AND NOT (" + group + ") AND NOT " + baseline + ")", nil, nil
	default:
		return status + " = ?", []any{key}, nil
	}
}

func (r *RunsRepo) runListWhere(e runListExprs, q RunListQuery, includeWorkflow, includeSearch, includeFilter bool, now time.Time) (string, []any, error) {
	conds := []string{
		"COALESCE(runs.kind, '') <> ?",
	}
	args := []any{domain.RunKindWorkspace}
	if !q.IncludeEvolutionReplay {
		conds = append(conds, "COALESCE("+r.sqlColumnJSONText("runs.execution_context", "purpose")+", '') <> ?")
		args = append(args, domain.RunPurposeEvolutionReplay)
	}
	if projectID := strings.TrimSpace(q.ProjectID); projectID != "" {
		conds = append(conds, "("+e.project+" = ? OR (COALESCE("+e.project+", '') = '' AND li.project_id = ?))")
		args = append(args, projectID, projectID)
	}
	if q.Restricted {
		allowed := make([]string, 0, len(q.AllowedProjects))
		for id, ok := range q.AllowedProjects {
			if ok && id != "" {
				allowed = append(allowed, id)
			}
		}
		sort.Strings(allowed)
		resolved := "COALESCE(" + e.project + ", li.project_id, '')"
		switch {
		case len(allowed) > 0 && q.ViewerUserID > 0:
			conds = append(conds, "("+resolved+" IN ("+sqlPlaceholders(len(allowed))+") OR ("+resolved+" = '' AND "+e.responsible+" = ?))")
			args = append(args, sqlArgList(allowed)...)
			args = append(args, q.ViewerUserID)
		case len(allowed) > 0:
			conds = append(conds, resolved+" IN ("+sqlPlaceholders(len(allowed))+")")
			args = append(args, sqlArgList(allowed)...)
		case q.ViewerUserID > 0:
			conds = append(conds, "("+resolved+" = '' AND "+e.responsible+" = ?)")
			args = append(args, q.ViewerUserID)
		default:
			conds = append(conds, "1=0")
		}
	}
	if q.ResponsibleUserID > 0 {
		conds = append(conds, "("+e.responsible+" = ? OR COALESCE(li.assignee_user_id, 0) = ?)")
		args = append(args, q.ResponsibleUserID, q.ResponsibleUserID)
	}
	if includeWorkflow {
		if workflowID := strings.TrimSpace(q.WorkflowID); workflowID != "" {
			conds = append(conds, "runs.workflow_id = ?")
			args = append(args, workflowID)
		}
	}
	if includeSearch {
		if raw := strings.ToLower(strings.TrimSpace(q.Search)); raw != "" {
			pattern := "%" + raw + "%"
			conds = append(conds, "("+
				"LOWER(runs.id) LIKE ? OR "+
				"LOWER(COALESCE(SUBSTR(runs.input, 1, 500), '')) LIKE ? OR "+
				"LOWER(COALESCE("+r.sqlColumnJSONText("runs.snapshot", "name")+", '')) LIKE ? OR "+
				"LOWER(COALESCE(li.title, '')) LIKE ? OR "+
				"EXISTS (SELECT 1 FROM tasks qtask JOIN issues qissue ON qissue.id = qtask.issue_id WHERE qtask.run_id = runs.id AND LOWER(COALESCE(qissue.title, '')) LIKE ?)"+
				")")
			args = append(args, pattern, pattern, pattern, pattern, pattern)
		}
	}
	if includeFilter {
		if filter := strings.TrimSpace(q.Filter); filter != "" && !strings.EqualFold(filter, "all") {
			cond, filterArgs, err := r.runListFilterSQL(e, filter)
			if err != nil {
				return "", nil, err
			}
			conds = append(conds, "("+cond+")")
			args = append(args, filterArgs...)
		}
	}
	return strings.Join(conds, " AND "), args, nil
}

func (r *RunsRepo) runListCompactSelect() string {
	return "runs.id, runs.kind, runs.workflow_id, runs.status, runs.pause_requested, runs.cancel_requested, " +
		"SUBSTR(runs.input, 1, 500) AS input, " + r.runListSnapshotExpr() + ", runs.execution_context, runs.usage_json, runs.created_at, runs.updated_at"
}

func (r *RunsRepo) runRowsByIDs(ids []string) (map[string]domain.Run, error) {
	out := make(map[string]domain.Run, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	for start := 0; start < len(ids); start += 500 {
		batch := ids[start:min(start+500, len(ids))]
		var rows []runRow
		args := sqlArgList(batch)
		if err := r.DB.Table("runs").Select(r.runListCompactSelect()).
			Where("runs.id IN ("+sqlPlaceholders(len(batch))+")", args...).Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			out[row.ID] = runFromRow(row)
		}
	}
	return out, nil
}

func (r *RunsRepo) attachRunNodeSummaries(runs []domain.Run) error {
	if len(runs) == 0 {
		return nil
	}
	ids := make([]string, 0, len(runs))
	for _, run := range runs {
		ids = append(ids, run.ID)
	}
	nodes, err := r.runNodeSummaries(ids)
	if err != nil {
		return err
	}
	if err := r.attachWaitingApprovers(nodes); err != nil {
		return err
	}
	for i := range runs {
		if n := nodes[runs[i].ID]; n != nil {
			runs[i].Nodes = n
		} else {
			runs[i].Nodes = map[string]*domain.NodeRun{}
		}
	}
	return nil
}

// RunListPage executes the indexed SQL filter, ordering and LIMIT/OFFSET, then
// hydrates only the current page's compact headers and node summaries.
func (r *RunsRepo) RunListPage(q RunListQuery, limit, offset int) (RunListPageResult, error) {
	if limit <= 0 {
		limit = 20
	}
	if offset < 0 {
		offset = 0
	}
	var out RunListPageResult
	err := r.withRunListExprs(func(e runListExprs) error {
		from := r.runListFrom(e)
		where, args, err := r.runListWhere(e, q, true, true, true, time.Now().UTC())
		if err != nil {
			return err
		}
		var total int64
		if err := r.DB.Raw("SELECT COUNT(*) "+from+" WHERE "+where, args...).Scan(&total).Error; err != nil {
			return err
		}
		out.Total = int(total)
		var idRows []struct {
			ID string `gorm:"column:id"`
		}
		pageArgs := append(append([]any{}, args...), limit, offset)
		if err := r.DB.Raw("SELECT runs.id "+from+" WHERE "+where+" ORDER BY runs.created_at DESC, runs.id DESC LIMIT ? OFFSET ?", pageArgs...).Scan(&idRows).Error; err != nil {
			return err
		}
		ids := make([]string, 0, len(idRows))
		for _, row := range idRows {
			ids = append(ids, row.ID)
		}
		byID, err := r.runRowsByIDs(ids)
		if err != nil {
			return err
		}
		runs := make([]domain.Run, 0, len(ids))
		for _, id := range ids {
			if run, ok := byID[id]; ok {
				runs = append(runs, run)
			}
		}
		if err := r.attachRunNodeSummaries(runs); err != nil {
			return err
		}
		out.Runs = runs
		return nil
	})
	return out, err
}

// RunListCounts returns the derived tab counts in one aggregate query. It
// respects the display workflow/search scope but ignores the selected tab.
func (r *RunsRepo) RunListCounts(q RunListQuery) (RunListCounts, error) {
	q.Filter = ""
	var out RunListCounts
	err := r.withRunListExprs(func(e runListExprs) error {
		where, args, err := r.runListWhere(e, q, true, true, false, time.Now().UTC())
		if err != nil {
			return err
		}
		keys := []struct {
			key   string
			alias string
			ptr   *int
		}{
			{"active", "active_count", &out.Active},
			{"failedstep", "failedstep_count", &out.FailedStep},
			{"queued", "queued_count", &out.Queued},
			{"paused", "paused_count", &out.Paused},
			{"waiting", "waiting_count", &out.Waiting},
			{"succeeded", "succeeded_count", &out.Succeeded},
			{"failed", "failed_count", &out.Failed},
			{"cancelled", "cancelled_count", &out.Cancelled},
		}
		selects := []string{"COUNT(*) AS all_count"}
		for _, item := range keys {
			cond, _, err := r.runListFilterSQL(e, item.key)
			if err != nil {
				return err
			}
			selects = append(selects, "COALESCE(SUM(CASE WHEN "+cond+" THEN 1 ELSE 0 END), 0) AS "+item.alias)
		}
		var row struct {
			All        int64 `gorm:"column:all_count"`
			Active     int64 `gorm:"column:active_count"`
			FailedStep int64 `gorm:"column:failedstep_count"`
			Queued     int64 `gorm:"column:queued_count"`
			Paused     int64 `gorm:"column:paused_count"`
			Waiting    int64 `gorm:"column:waiting_count"`
			Succeeded  int64 `gorm:"column:succeeded_count"`
			Failed     int64 `gorm:"column:failed_count"`
			Cancelled  int64 `gorm:"column:cancelled_count"`
		}
		query := "SELECT " + strings.Join(selects, ", ") + " " + r.runListFrom(e) + " WHERE " + where
		if err := r.DB.Raw(query, args...).Scan(&row).Error; err != nil {
			return err
		}
		out.All = int(row.All)
		out.Active = int(row.Active)
		out.FailedStep = int(row.FailedStep)
		out.Queued = int(row.Queued)
		out.Paused = int(row.Paused)
		out.Waiting = int(row.Waiting)
		out.Succeeded = int(row.Succeeded)
		out.Failed = int(row.Failed)
		out.Cancelled = int(row.Cancelled)
		return nil
	})
	return out, err
}

// RunListOverview aggregates the overview totals over the scope only; workflow
// and search narrow the tab counts, not these totals.
func (r *RunsRepo) RunListOverview(q RunListQuery) (RunListOverview, error) {
	var out RunListOverview
	err := r.withRunListExprs(func(e runListExprs) error {
		where, args, err := r.runListWhere(e, q, false, false, false, time.Now().UTC())
		if err != nil {
			return err
		}
		var tokenExpr string
		if r.isMySQL() {
			tokenExpr = "CAST(COALESCE(JSON_EXTRACT(runs.usage_json, '$.totalTokens'), 0) AS SIGNED)"
		} else {
			tokenExpr = "CAST(COALESCE(json_extract(runs.usage_json, '$.totalTokens'), 0) AS INTEGER)"
		}
		status := "LOWER(COALESCE(runs.status, ''))"
		liveCond := "(" + status + " = 'queued' OR " + status + " = 'waiting' OR (" + status + " = 'running' AND COALESCE(runs.updated_at, runs.created_at) > ?) OR (" +
			status + " IN ('failed', 'cancelled', 'canceled') AND EXISTS (SELECT 1 FROM run_nodes rn WHERE rn.run_id = runs.id AND rn.status IN ('running', 'pending_input'))))"
		var row struct {
			Total       int64 `gorm:"column:total"`
			Succeeded   int64 `gorm:"column:succeeded"`
			Failed      int64 `gorm:"column:failed"`
			TotalTokens int64 `gorm:"column:total_tokens"`
			Live        int64 `gorm:"column:live"`
		}
		query := "SELECT COUNT(*) AS total, " +
			"COALESCE(SUM(CASE WHEN runs.status = 'succeeded' THEN 1 ELSE 0 END), 0) AS succeeded, " +
			"COALESCE(SUM(CASE WHEN runs.status = 'failed' THEN 1 ELSE 0 END), 0) AS failed, " +
			"COALESCE(SUM(" + tokenExpr + "), 0) AS total_tokens, " +
			"COALESCE(MAX(CASE WHEN " + liveCond + " THEN 1 ELSE 0 END), 0) AS live " +
			r.runListFrom(e) + " WHERE " + where
		queryArgs := append([]any{time.Now().UTC().Add(-4 * time.Minute)}, args...)
		if err := r.DB.Raw(query, queryArgs...).Scan(&row).Error; err != nil {
			return err
		}
		out.Total = int(row.Total)
		out.Succeeded = int(row.Succeeded)
		out.Failed = int(row.Failed)
		out.TotalTokens = row.TotalTokens
		out.Live = row.Live > 0
		return nil
	})
	return out, err
}

// RunListWaiting loads only waiting runs in the scope, with node summaries and
// frozen approvers, for pending-approval counts.
func (r *RunsRepo) RunListWaiting(q RunListQuery) ([]domain.Run, error) {
	q.WorkflowID, q.Search, q.Filter = "", "", ""
	var out []domain.Run
	err := r.withRunListExprs(func(e runListExprs) error {
		where, args, err := r.runListWhere(e, q, false, false, false, time.Now().UTC())
		if err != nil {
			return err
		}
		where += " AND runs.status = ?"
		args = append(args, "waiting")
		var rows []runRow
		if err := r.DB.Table("runs").Select(r.runListCompactSelect()).
			Joins("LEFT JOIN issues li ON li.id = "+e.issue).
			Where(where, args...).Find(&rows).Error; err != nil {
			return err
		}
		out = make([]domain.Run, 0, len(rows))
		for _, row := range rows {
			out = append(out, runFromRow(row))
		}
		return r.attachRunNodeSummaries(out)
	})
	return out, err
}
