package repo

import (
	"strings"

	"agentflow/internal/domain"
)

type SOPRunStats struct {
	Total     int
	ByProject map[string]int
	Waiting   []domain.Run
}

// SOPRunStats aggregates requirement-page run counts in SQL and loads full
// headers only for waiting runs whose frozen approvers decide pending counts.
func (r *RunsRepo) SOPRunStats(projectID string, issueIDs []string) SOPRunStats {
	projectID = strings.TrimSpace(projectID)
	out := SOPRunStats{ByProject: map[string]int{}}
	_ = r.withRunListExprs(func(e runListExprs) error {
		conds := []string{"COALESCE(runs.kind, '') <> ?"}
		args := []any{domain.RunKindWorkspace}
		if projectID != "" {
			if len(issueIDs) > 0 {
				conds = append(conds, "("+e.project+" = ? OR (COALESCE("+e.project+", '') = '' AND EXISTS (SELECT 1 FROM issues si WHERE si.id = "+e.issue+" AND si.project_id = ?)))")
				args = append(args, projectID, projectID)
			} else {
				conds = append(conds, "("+e.project+" = ? OR COALESCE("+e.project+", '') = '')")
				args = append(args, projectID)
			}
		}
		where := strings.Join(conds, " AND ")
		from := "FROM runs LEFT JOIN issues li ON li.id = " + e.issue
		resolved := "COALESCE(" + e.project + ", li.project_id, '')"
		var rows []struct {
			PID  string `gorm:"column:pid"`
			Runs int64  `gorm:"column:runs"`
		}
		query := "SELECT " + resolved + " AS pid, COUNT(*) AS runs " + from + " WHERE " + where + " GROUP BY " + resolved
		if err := r.DB.Raw(query, args...).Scan(&rows).Error; err != nil {
			return err
		}
		for _, row := range rows {
			out.ByProject[row.PID] = int(row.Runs)
			out.Total += int(row.Runs)
		}
		var waitingRows []runRow
		waitingWhere := where + " AND runs.status = ?"
		waitingArgs := append(append([]any{}, args...), "waiting")
		if err := r.DB.Table("runs").Select(r.runListCompactSelect()).
			Joins("LEFT JOIN issues li ON li.id = "+e.issue).
			Where(waitingWhere, waitingArgs...).Find(&waitingRows).Error; err != nil {
			return err
		}
		out.Waiting = make([]domain.Run, 0, len(waitingRows))
		for _, row := range waitingRows {
			out.Waiting = append(out.Waiting, runFromRow(row))
		}
		return r.attachRunNodeSummaries(out.Waiting)
	})
	return out
}
