package httpapi

import (
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"agentflow/internal/domain"
	"agentflow/internal/locale"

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

type runListData struct {
	scoped     []domain.Run
	issues     map[string]domain.Issue
	tasksByRun map[string]domain.Task
	language   locale.Language
}

func (h *runsHandlers) loadRunListData(c *gin.Context, projectID string) (runListData, bool) {
	all, err := h.repo.RunListHeaders(projectID)
	if err != nil {
		respond(c, err)
		return runListData{}, false
	}
	user, authenticated := h.requestUser(c.Request, true)
	allowedProjects, restricted := h.visibleProjectIDSet(c.Request)
	q := strings.TrimSpace(c.Query("q"))
	responsibleMe := c.Query("responsible") == "me"
	if responsibleMe && (!authenticated || user == nil || user.ID <= 0) {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "请先登录"})
		return runListData{}, false
	}
	var tasksByRun map[string]domain.Task
	if q != "" {
		runIDs := make([]string, 0, len(all))
		for _, run := range all {
			runIDs = append(runIDs, run.ID)
		}
		tasksByRun = map[string]domain.Task{}
		for _, task := range h.repo.TasksForRuns(runIDs) {
			if strings.TrimSpace(task.RunID) == "" {
				continue
			}
			if _, ok := tasksByRun[task.RunID]; !ok {
				tasksByRun[task.RunID] = task
			}
		}
	}
	issueIDs := map[string]bool{}
	for _, run := range all {
		execIssue := strings.TrimSpace(run.ExecutionContext.IssueID)
		if execIssue != "" {
			if restricted || q != "" || responsibleMe || strings.TrimSpace(run.ExecutionContext.ProjectID) == "" {
				issueIDs[execIssue] = true
			}
		}
		if q != "" && execIssue == "" {
			if task, ok := tasksByRun[run.ID]; ok && strings.TrimSpace(task.IssueID) != "" {
				issueIDs[strings.TrimSpace(task.IssueID)] = true
			}
		}
	}
	issues := map[string]domain.Issue{}
	if len(issueIDs) > 0 {
		ids := make([]string, 0, len(issueIDs))
		for id := range issueIDs {
			ids = append(ids, id)
		}
		for _, issue := range h.repo.IssueListContexts(ids) {
			issues[issue.ID] = issue
		}
	}
	visible := make([]domain.Run, 0, len(all))
	wantUser := ""
	if responsibleMe {
		wantUser = strconv.FormatInt(user.ID, 10)
	}
	for _, run := range all {
		if restricted {
			project := domain.RunProjectID(run, issues[strings.TrimSpace(run.ExecutionContext.IssueID)].ProjectID)
			if project == "" {
				if !authenticated || user == nil || user.ID <= 0 || run.ExecutionContext.ResponsibleUserID != user.ID {
					continue
				}
			} else if !allowedProjects[project] {
				continue
			}
		}
		if responsibleMe && !runListMatchesResponsible(run, wantUser, issues[strings.TrimSpace(run.ExecutionContext.IssueID)]) {
			continue
		}
		visible = append(visible, run)
	}
	return runListData{
		scoped:     visible,
		issues:     issues,
		tasksByRun: tasksByRun,
		language:   locale.Request(c.Request),
	}, true
}

func (d runListData) filtered(workflowID, query string) []domain.Run {
	workflowID = strings.TrimSpace(workflowID)
	query = strings.ToLower(strings.TrimSpace(query))
	out := make([]domain.Run, 0, len(d.scoped))
	for _, run := range d.scoped {
		if workflowID != "" && run.WorkflowID != workflowID {
			continue
		}
		if query != "" && !d.runMatchesQuery(run, query) {
			continue
		}
		out = append(out, run)
	}
	return out
}

func (d runListData) runIssue(run domain.Run) domain.Issue {
	issueID := strings.TrimSpace(run.ExecutionContext.IssueID)
	if issueID == "" {
		if task, ok := d.tasksByRun[run.ID]; ok {
			issueID = strings.TrimSpace(task.IssueID)
		}
	}
	return d.issues[issueID]
}

func (d runListData) runMatchesQuery(run domain.Run, lowerQuery string) bool {
	issue := d.runIssue(run)
	workflowName := run.WorkflowSnapshot.LocalizedTemplate(d.language).Name
	haystack := strings.ToLower(run.ID + " " + run.Input + " " + workflowName + " " + issue.Title)
	return strings.Contains(haystack, lowerQuery)
}

func runListMatchesResponsible(run domain.Run, userID string, issue domain.Issue) bool {
	if userID == "" {
		return true
	}
	if strconv.FormatInt(run.ExecutionContext.ResponsibleUserID, 10) == userID {
		return true
	}
	return issue.AssigneeUserID != 0 && strconv.FormatInt(issue.AssigneeUserID, 10) == userID
}

func runListIsGroup(run domain.Run) bool {
	return run.Kind != domain.RunKindWorkspace && run.WorkflowSnapshot.CollaborationMode == "group"
}

func runListNormalizeStatus(status string) string {
	status = strings.ToLower(strings.TrimSpace(status))
	if status == "canceled" {
		return "cancelled"
	}
	return status
}

func runListAwaitingConfirmation(run domain.Run) bool {
	if run.Kind == domain.RunKindWorkspace || runListIsGroup(run) || run.PauseRequested || run.CancelRequested {
		return false
	}
	if run.Status == "waiting" {
		return true
	}
	if run.Status != "running" {
		return false
	}
	for _, node := range run.Nodes {
		if node != nil && node.Status == "waiting_approval" {
			return true
		}
	}
	return false
}

func runListHasFailedStep(run domain.Run) bool {
	open := run.Status == "running" || (run.Status == "waiting" && runListAwaitingConfirmation(run))
	if !open || run.PauseRequested || run.CancelRequested {
		return false
	}
	for _, node := range run.Nodes {
		if node != nil && node.Status == "failed" {
			return true
		}
	}
	return false
}

func runListIsStale(run domain.Run, now time.Time) bool {
	if run.Status != "running" {
		return false
	}
	at := run.UpdatedAt
	if at.IsZero() {
		at = run.CreatedAt
	}
	if at.IsZero() {
		return true
	}
	return now.Sub(at) > 4*time.Minute
}

func runListIsGhost(run domain.Run) bool {
	status := runListNormalizeStatus(run.Status)
	if status != "failed" && status != "cancelled" {
		return false
	}
	for _, node := range run.Nodes {
		if node != nil && (node.Status == "running" || node.Status == "pending_input") {
			return true
		}
	}
	return false
}

func runListMatchesFilter(run domain.Run, key string) bool {
	key = strings.ToLower(strings.TrimSpace(key))
	switch key {
	case "", "all":
		return true
	case "active":
		return run.Status == "running" && !run.PauseRequested && !runListAwaitingConfirmation(run) && !runListHasFailedStep(run)
	case "paused":
		return run.PauseRequested || run.Status == "paused"
	case "waiting":
		return runListAwaitingConfirmation(run) && !runListHasFailedStep(run)
	case "failedstep":
		return runListHasFailedStep(run)
	default:
		return runListNormalizeStatus(run.Status) == key
	}
}

func runListIsLive(run domain.Run, now time.Time) bool {
	if run.Status == "queued" {
		return true
	}
	live := run.Status == "waiting" || (run.Status == "running" && !runListIsStale(run, now)) || runListIsGhost(run)
	if !live {
		return false
	}
	return runListHasFailedStep(run) || runListAwaitingConfirmation(run) || runListMatchesFilter(run, "active")
}

func runListCounts(runs []domain.Run) runFilterCounts {
	var counts runFilterCounts
	increment := func(key string) {
		switch key {
		case "all":
			counts.All++
		case "active":
			counts.Active++
		case "failedstep":
			counts.FailedStep++
		case "queued":
			counts.Queued++
		case "paused":
			counts.Paused++
		case "waiting":
			counts.Waiting++
		case "succeeded":
			counts.Succeeded++
		case "failed":
			counts.Failed++
		case "cancelled":
			counts.Cancelled++
		}
	}
	for _, run := range runs {
		for _, key := range runListFilterKeys {
			if runListMatchesFilter(run, key) {
				increment(key)
			}
		}
	}
	return counts
}

func (h *runsHandlers) listRunsPage(c *gin.Context) {
	projectID := strings.TrimSpace(c.Query("projectId"))
	window, ok := parseListWindow(c, runListDefaultLimit)
	if !ok {
		return
	}
	data, ok := h.loadRunListData(c, projectID)
	if !ok {
		return
	}
	base := data.filtered(strings.TrimSpace(c.Query("workflowId")), strings.TrimSpace(c.Query("q")))
	statusFilter := strings.TrimSpace(c.Query("filter"))
	filtered := base
	if statusFilter != "" && !strings.EqualFold(statusFilter, "all") {
		filtered = make([]domain.Run, 0, len(base))
		for _, run := range base {
			if runListMatchesFilter(run, statusFilter) {
				filtered = append(filtered, run)
			}
		}
	}
	total := len(filtered)
	offset := window.Offset
	if offset > total {
		offset = total
	}
	end := offset + window.Limit
	if end > total {
		end = total
	}
	page := append([]domain.Run(nil), filtered[offset:end]...)
	if page == nil {
		page = []domain.Run{}
	}
	if err := h.repo.AttachRunTiming(page); err != nil {
		respond(c, err)
		return
	}
	tasks, issues := h.runListPageContext(page)
	c.JSON(http.StatusOK, runListPage{
		Items:   runSummaries(page, locale.Request(c.Request)),
		Tasks:   tasks,
		Issues:  issues,
		Total:   total,
		Offset:  offset,
		Limit:   window.Limit,
		HasMore: end < total,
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
	data, ok := h.loadRunListData(c, projectID)
	if !ok {
		return
	}
	base := data.filtered(strings.TrimSpace(c.Query("workflowId")), strings.TrimSpace(c.Query("q")))
	out := runStats{ProjectID: projectID, Counts: runListCounts(base)}
	uid := int64(0)
	if user, ok := h.requestUser(c.Request, true); ok && user != nil && !user.IsGuest && user.ID > 0 {
		uid = user.ID
	}
	projects := map[string]domain.Project{}
	for _, project := range h.repo.Projects() {
		projects[project.ID] = project
	}
	now := time.Now().UTC()
	for _, run := range data.scoped {
		out.Total++
		switch strings.TrimSpace(run.Status) {
		case "succeeded":
			out.Succeeded++
		case "failed":
			out.Failed++
		}
		out.TotalTokens += run.Usage.TotalTokens
		if runListIsLive(run, now) {
			out.Live = true
		}
		projectID := domain.RunProjectID(run, data.issues[strings.TrimSpace(run.ExecutionContext.IssueID)].ProjectID)
		if runPendingApproval(run, uid, projects[projectID]) {
			out.PendingApprovals++
		}
	}
	c.JSON(http.StatusOK, out)
}
