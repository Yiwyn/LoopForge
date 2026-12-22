package httpapi

import (
	"net/http"
	"sort"
	"strings"

	"agentflow/internal/domain"
	"agentflow/internal/locale"
	"agentflow/internal/repo"

	"github.com/gin-gonic/gin"
)

const runListDefaultLimit = 20

var runListFilterKeys = []string{"all", "active", "failedstep", "queued", "paused", "waiting", "succeeded", "failed", "cancelled"}

type runListPage struct {
	Items   []domain.Run   `json:"items"`
	Tasks   []domain.Task  `json:"tasks,omitempty"`
	Issues  []domain.Issue `json:"issues,omitempty"`
	Total   int            `json:"total"`
	Offset  int            `json:"offset"`
	Limit   int            `json:"limit"`
	HasMore bool           `json:"hasMore"`
}

type runFilterCounts struct {
	All        int `json:"all"`
	Active     int `json:"active"`
	FailedStep int `json:"failedstep"`
	Queued     int `json:"queued"`
	Paused     int `json:"paused"`
	Waiting    int `json:"waiting"`
	Succeeded  int `json:"succeeded"`
	Failed     int `json:"failed"`
	Cancelled  int `json:"cancelled"`
}

type runStats struct {
	ProjectID        string          `json:"projectId,omitempty"`
	Total            int             `json:"total"`
	Succeeded        int             `json:"succeeded"`
	Failed           int             `json:"failed"`
	TotalTokens      int64           `json:"totalTokens"`
	Live             bool            `json:"live"`
	PendingApprovals int             `json:"pendingApprovals"`
	Counts           runFilterCounts `json:"counts"`
}

func (h *runsHandlers) runListQuery(c *gin.Context, projectID string) (repo.RunListQuery, bool) {
	allowedProjects, restricted := h.visibleProjectIDSet(c.Request)
	user, authenticated := h.requestUser(c.Request, true)
	responsibleMe := c.Query("responsible") == "me"
	if responsibleMe && (!authenticated || user == nil || user.ID <= 0) {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "请先登录"})
		return repo.RunListQuery{}, false
	}
	q := repo.RunListQuery{
		ProjectID:       projectID,
		WorkflowID:      strings.TrimSpace(c.Query("workflowId")),
		Search:          strings.TrimSpace(c.Query("q")),
		Filter:          strings.TrimSpace(c.Query("filter")),
		Restricted:      restricted,
		AllowedProjects: allowedProjects,
	}
	if responsibleMe {
		q.ResponsibleUserID = user.ID
	}
	if authenticated && user != nil && user.ID > 0 {
		q.ViewerUserID = user.ID
	}
	return q, true
}

func (h *runsHandlers) listRunsPage(c *gin.Context) {
	projectID := strings.TrimSpace(c.Query("projectId"))
	window, ok := parseListWindow(c, runListDefaultLimit)
	if !ok {
		return
	}
	q, ok := h.runListQuery(c, projectID)
	if !ok {
		return
	}
	result, err := h.repo.RunListPage(q, window.Limit, window.Offset)
	if err != nil {
		respond(c, err)
		return
	}
	page := result.Runs
	if page == nil {
		page = []domain.Run{}
	}
	if err := h.repo.AttachRunTiming(page); err != nil {
		respond(c, err)
		return
	}
	tasks, issues := h.runListPageContext(page)
	offset := window.Offset
	if offset > result.Total {
		offset = result.Total
	}
	returned := offset + len(page)
	if returned > result.Total {
		returned = result.Total
	}
	c.JSON(http.StatusOK, runListPage{
		Items:   runSummaries(page, locale.Request(c.Request)),
		Tasks:   tasks,
		Issues:  issues,
		Total:   result.Total,
		Offset:  offset,
		Limit:   window.Limit,
		HasMore: returned < result.Total,
	})
}

func (h *runsHandlers) runListPageContext(runs []domain.Run) ([]domain.Task, []domain.Issue) {
	if len(runs) == 0 {
		return nil, nil
	}
	runIDs := make([]string, 0, len(runs))
	issueIDs := map[string]bool{}
	for _, run := range runs {
		runIDs = append(runIDs, run.ID)
		if id := strings.TrimSpace(run.ExecutionContext.IssueID); id != "" {
			issueIDs[id] = true
		}
	}
	runTasks := h.repo.TasksForRuns(runIDs)
	for _, task := range runTasks {
		if id := strings.TrimSpace(task.IssueID); id != "" {
			issueIDs[id] = true
		}
	}
	issueTaskIDs := make([]string, 0, len(issueIDs))
	for id := range issueIDs {
		issueTaskIDs = append(issueTaskIDs, id)
	}
	tasksByID := map[string]domain.Task{}
	for _, task := range runTasks {
		tasksByID[task.ID] = task
	}
	for _, task := range h.repo.TasksForIssues(issueTaskIDs) {
		tasksByID[task.ID] = task
		if id := strings.TrimSpace(task.IssueID); id != "" {
			issueIDs[id] = true
		}
	}
	tasks := make([]domain.Task, 0, len(tasksByID))
	for _, task := range tasksByID {
		tasks = append(tasks, publicTask(task))
	}
	sort.Slice(tasks, func(i, j int) bool {
		if !tasks[i].CreatedAt.Equal(tasks[j].CreatedAt) {
			return tasks[i].CreatedAt.After(tasks[j].CreatedAt)
		}
		return tasks[i].ID > tasks[j].ID
	})
	ids := make([]string, 0, len(issueIDs))
	for id := range issueIDs {
		ids = append(ids, id)
	}
	return tasks, h.repo.IssueListContexts(ids)
}

func (h *runsHandlers) runStats(c *gin.Context) {
	projectID := strings.TrimSpace(c.Query("projectId"))
	q, ok := h.runListQuery(c, projectID)
	if !ok {
		return
	}
	overview, err := h.repo.RunListOverview(q)
	if err != nil {
		respond(c, err)
		return
	}
	counts, err := h.repo.RunListCounts(q)
	if err != nil {
		respond(c, err)
		return
	}
	waiting, err := h.repo.RunListWaiting(q)
	if err != nil {
		respond(c, err)
		return
	}
	uid := int64(0)
	if user, ok := h.requestUser(c.Request, true); ok && user != nil && !user.IsGuest && user.ID > 0 {
		uid = user.ID
	}
	projects := map[string]domain.Project{}
	for _, project := range h.repo.Projects() {
		projects[project.ID] = project
	}
	issueProjects := map[string]string{}
	issueIDs := make([]string, 0, len(waiting))
	for _, run := range waiting {
		if id := strings.TrimSpace(run.ExecutionContext.IssueID); id != "" {
			issueIDs = append(issueIDs, id)
		}
	}
	for _, issue := range h.repo.IssueListContexts(issueIDs) {
		issueProjects[issue.ID] = issue.ProjectID
	}
	pending := 0
	for _, run := range waiting {
		pid := domain.RunProjectID(run, issueProjects[strings.TrimSpace(run.ExecutionContext.IssueID)])
		if projectID != "" && pid != "" && pid != projectID {
			continue
		}
		if runPendingApproval(run, uid, projects[pid]) {
			pending++
		}
	}
	c.JSON(http.StatusOK, runStats{
		ProjectID:        projectID,
		Total:            overview.Total,
		Succeeded:        overview.Succeeded,
		Failed:           overview.Failed,
		TotalTokens:      overview.TotalTokens,
		Live:             overview.Live,
		PendingApprovals: pending,
		Counts: runFilterCounts{
			All:        counts.All,
			Active:     counts.Active,
			FailedStep: counts.FailedStep,
			Queued:     counts.Queued,
			Paused:     counts.Paused,
			Waiting:    counts.Waiting,
			Succeeded:  counts.Succeeded,
			Failed:     counts.Failed,
			Cancelled:  counts.Cancelled,
		},
	})
}
