package httpapi

import (
	"net/http"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"agentflow/internal/domain"
	"agentflow/internal/locale"

	"github.com/gin-gonic/gin"
)

type issueListSummary struct {
	Health          string            `json:"health"`
	StageKey        string            `json:"stageKey"`
	StageLabel      string            `json:"stageLabel,omitempty"`
	StageHint       string            `json:"stageHint,omitempty"`
	NeedsMe         bool              `json:"needsMe"`
	NeedsConfirm    bool              `json:"needsConfirm"`
	Conversation    bool              `json:"conversation"`
	Failed          bool              `json:"failed"`
	StatusBucket    string            `json:"statusBucket"`
	HealthRank      int               `json:"healthRank"`
	PendingMRs      int               `json:"pendingMrs,omitempty"`
	Progress        issueListProgress `json:"progress"`
	LatestTaskID    string            `json:"latestTaskId,omitempty"`
	LatestRunID     string            `json:"latestRunId,omitempty"`
	LatestRunStatus string            `json:"latestRunStatus,omitempty"`
}

type issueListProgress struct {
	Done  int `json:"done"`
	Total int `json:"total"`
	Pct   int `json:"pct"`
}

type issueListStage struct {
	Key   string
	Label string
	Hint  string
}

type issueListFilter struct {
	ProjectID    string
	Status       string
	StatusBucket string
	Source       string
	Assignee     string
	Run          string
	Query        string
}

type issueListContext struct {
	issues        []domain.Issue
	allIssues     []domain.Issue
	graph         issueListGraph
	projects      map[string]domain.Project
	tasksByIssue  map[string][]domain.Task
	runsByIssue   map[string][]domain.Run
	summaries     map[string]issueListSummary
	workflowCache map[string]domain.WorkflowDefinition
	workflow      func(string) domain.WorkflowDefinition
}

// issueListGraph indexes project-scoped parent/child and dependency lookups so
// prerequisite checks stay O(1) per edge instead of rescanning every issue.
type issueListGraph struct {
	byProjectID      map[string]map[string]domain.Issue
	childrenByParent map[string][]domain.Issue
}

func issueListGraphKey(projectID, id string) string {
	return projectID + "\x00" + id
}

func buildIssueListGraph(issues []domain.Issue) issueListGraph {
	graph := issueListGraph{
		byProjectID:      make(map[string]map[string]domain.Issue),
		childrenByParent: make(map[string][]domain.Issue),
	}
	for _, issue := range issues {
		group := graph.byProjectID[issue.ProjectID]
		if group == nil {
			group = make(map[string]domain.Issue)
			graph.byProjectID[issue.ProjectID] = group
		}
		group[issue.ID] = issue
		if parent := strings.TrimSpace(issue.ParentID); parent != "" && parent != issue.ID {
			key := issueListGraphKey(issue.ProjectID, parent)
			graph.childrenByParent[key] = append(graph.childrenByParent[key], issue)
		}
	}
	return graph
}

type issueStats struct {
	ProjectID        string                      `json:"projectId,omitempty"`
	Requirements     int                         `json:"requirements"`
	Active           int                         `json:"active"`
	Attention        int                         `json:"attention"`
	Closed           int                         `json:"closed"`
	PendingMRs       int                         `json:"pendingMrs"`
	Runs             int                         `json:"runs"`
	PendingApprovals int                         `json:"pendingApprovals"`
	Assignees        map[string]int              `json:"assignees,omitempty"`
	Unassigned       int                         `json:"unassigned,omitempty"`
	Projects         map[string]issueProjectStat `json:"projects,omitempty"`
}

type issueProjectStat struct {
	Requirements int `json:"requirements"`
	Active       int `json:"active"`
	Attention    int `json:"attention"`
	Closed       int `json:"closed"`
	PendingMRs   int `json:"pendingMrs"`
	Runs         int `json:"runs"`
}

func (h issuesHandlers) buildIssueListContext(issues []domain.Issue, allIssues []domain.Issue) (issueListContext, error) {
	ctx := issueListContext{
		issues:        issues,
		allIssues:     allIssues,
		graph:         buildIssueListGraph(allIssues),
		projects:      map[string]domain.Project{},
		tasksByIssue:  map[string][]domain.Task{},
		runsByIssue:   map[string][]domain.Run{},
		summaries:     map[string]issueListSummary{},
		workflowCache: map[string]domain.WorkflowDefinition{},
	}
	for _, project := range h.repo.Projects() {
		ctx.projects[project.ID] = project
	}
	ctx.workflow = func(id string) domain.WorkflowDefinition {
		id = strings.TrimSpace(id)
		if id == "" {
			return domain.WorkflowDefinition{}
		}
		if wf, ok := ctx.workflowCache[id]; ok {
			return wf
		}
		wf, _ := h.repo.Workflow(id)
		ctx.workflowCache[id] = wf
		return wf
	}
	ids := make([]string, 0, len(issues))
	for _, issue := range issues {
		ids = append(ids, issue.ID)
	}
	tasks := h.repo.IssueListTasks(ids)
	runIDs := make([]string, 0, len(tasks))
	for _, task := range tasks {
		if strings.TrimSpace(task.RunID) != "" {
			runIDs = append(runIDs, task.RunID)
		}
	}
	runs, err := h.repo.RunsForIssueList(ids, runIDs)
	if err != nil {
		return ctx, err
	}
	for _, task := range tasks {
		ctx.tasksByIssue[task.IssueID] = append(ctx.tasksByIssue[task.IssueID], task)
	}
	runByID := make(map[string]domain.Run, len(runs))
	for _, run := range runs {
		runByID[run.ID] = run
		if issueID := strings.TrimSpace(run.ExecutionContext.IssueID); issueID != "" {
			issueListAppendRun(&ctx.runsByIssue, issueID, run)
		}
	}
	for _, task := range tasks {
		if strings.TrimSpace(task.RunID) == "" {
			continue
		}
		if run, ok := runByID[task.RunID]; ok {
			issueListAppendRun(&ctx.runsByIssue, task.IssueID, run)
		}
	}
	for _, issue := range issues {
		ctx.summaries[issue.ID] = issueListSummarize(
			issue,
			ctx.projects[issue.ProjectID],
			ctx.graph,
			ctx.tasksByIssue[issue.ID],
			ctx.runsByIssue[issue.ID],
			ctx.workflow,
		)
	}
	return ctx, nil
}

func issueListAppendRun(byIssue *map[string][]domain.Run, issueID string, run domain.Run) {
	if issueID == "" {
		return
	}
	for _, existing := range (*byIssue)[issueID] {
		if existing.ID == run.ID {
			return
		}
	}
	(*byIssue)[issueID] = append((*byIssue)[issueID], run)
}

func issueListFilterFromRequest(r *http.Request, projectID string) issueListFilter {
	q := r.URL.Query()
	return issueListFilter{
		ProjectID:    strings.TrimSpace(projectID),
		Status:       strings.TrimSpace(q.Get("status")),
		StatusBucket: strings.TrimSpace(q.Get("statusBucket")),
		Source:       strings.TrimSpace(q.Get("source")),
		Assignee:     strings.TrimSpace(q.Get("assignee")),
		Run:          strings.TrimSpace(q.Get("run")),
		Query:        strings.TrimSpace(q.Get("q")),
	}
}

func (f issueListFilter) matches(issue domain.Issue, project domain.Project, summary issueListSummary) bool {
	if f.ProjectID != "" && issue.ProjectID != f.ProjectID {
		return false
	}
	if !csvContainsFold(f.Status, issue.Status) {
		return false
	}
	if f.StatusBucket != "" && summary.StatusBucket != f.StatusBucket {
		return false
	}
	if f.Source != "" {
		source := strings.TrimSpace(issue.Source)
		if source == "" {
			source = "local"
		}
		if !strings.EqualFold(source, f.Source) {
			return false
		}
	}
	if f.Assignee != "" && !issueListMatchesAssignee(issue, f.Assignee) {
		return false
	}
	if f.Run != "" {
		switch strings.ToLower(f.Run) {
		case "mr":
			if summary.PendingMRs <= 0 {
				return false
			}
		case "attention":
			if !summary.NeedsMe {
				return false
			}
		case "active":
			if summary.Health != "active" || summary.NeedsMe {
				return false
			}
		default:
			if summary.Health != f.Run {
				return false
			}
		}
	}
	if f.Query != "" && !issueListMatchesQuery(issue, project, f.Query) {
		return false
	}
	return true
}

func issueListMatchesAssignee(issue domain.Issue, assignee string) bool {
	if strings.EqualFold(assignee, "unassigned") {
		if issue.AssigneeUserID != 0 || strings.TrimSpace(issue.AssigneeID) != "" {
			return false
		}
		for _, binding := range issue.SOPBindings {
			if binding.AssigneeUserID != 0 {
				return false
			}
		}
		return true
	}
	if issue.AssigneeUserID > 0 && strconv.FormatInt(issue.AssigneeUserID, 10) == assignee {
		return true
	}
	if strings.EqualFold(strings.TrimSpace(issue.AssigneeID), assignee) {
		return true
	}
	for _, binding := range issue.SOPBindings {
		if binding.AssigneeUserID > 0 && strconv.FormatInt(binding.AssigneeUserID, 10) == assignee {
			return true
		}
	}
	return false
}

func issueListIssueKey(issue domain.Issue, project domain.Project) string {
	if ref := issue.ExternalRef; ref != nil {
		source := strings.ToLower(strings.TrimSpace(issue.Source))
		if (source == "gongfeng" || source == "github") && ref.ExternalIID != 0 {
			return "#" + strconv.Itoa(ref.ExternalIID)
		}
		if source == "tapd" && strings.TrimSpace(ref.ExternalID) != "" {
			return strings.TrimSpace(ref.ExternalID)
		}
	}
	key := strings.TrimSpace(project.Key)
	if key == "" {
		key = "ISS"
	}
	return key + "-" + strconv.Itoa(issue.Number)
}

func issueListMatchesQuery(issue domain.Issue, project domain.Project, query string) bool {
	raw := strings.ToLower(strings.TrimSpace(query))
	if raw == "" {
		return true
	}
	title := issue.Title
	normalizedTitle := normalizeIssueTitleSearch(title)
	normalizedQuery := normalizeIssueTitleSearch(raw)
	if normalizedQuery != "" && strings.Contains(normalizedTitle, normalizedQuery) {
		return true
	}
	tokens := strings.FieldsFunc(raw, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) })
	if len(tokens) > 0 {
		all := true
		for _, token := range tokens {
			normalized := normalizeIssueTitleSearch(token)
			if normalized == "" || !strings.Contains(normalizedTitle, normalized) {
				all = false
				break
			}
		}
		if all {
			return true
		}
	}
	external := ""
	if issue.ExternalRef != nil {
		if strings.TrimSpace(issue.ExternalRef.ExternalID) != "" {
			external = issue.ExternalRef.ExternalID
		} else if issue.ExternalRef.ExternalIID != 0 {
			external = strconv.Itoa(issue.ExternalRef.ExternalIID)
		}
	}
	hay := strings.ToLower(issueListIssueKey(issue, project) + " " + title + " " + issue.Description + " " + external)
	return strings.Contains(hay, raw)
}

func issueListSummarize(issue domain.Issue, project domain.Project, graph issueListGraph, tasks []domain.Task, runs []domain.Run, workflow func(string) domain.WorkflowDefinition) issueListSummary {
	task := issueListLatestTask(issue, tasks)
	run := issueListLatestRun(issue, task, runs)
	needsConfirm := issueListClarificationNeedsConfirm(issue)
	conversation := issueListConversationWorkspace(issue, task, run, runs)
	stage := issueListCurrentStage(issue, project, graph, task, tasks, run, runs, workflow)
	health := issueListRunHealth(issue, task, run, runs, needsConfirm, conversation)
	needsMe := stage.Key == "waiting" || stage.Key == "confirm" || health == "attention" ||
		(stage.Key != "closed" && issueListAwaitsApproval(run))
	summary := issueListSummary{
		Health:       health,
		StageKey:     stage.Key,
		StageLabel:   stage.Label,
		StageHint:    stage.Hint,
		NeedsMe:      needsMe,
		NeedsConfirm: needsConfirm,
		Conversation: conversation,
		PendingMRs:   issueListPendingMRs(issue),
	}
	if task != nil {
		summary.LatestTaskID = task.ID
	}
	if run != nil {
		summary.LatestRunID = run.ID
		summary.LatestRunStatus = issueListNormalizeRunStatus(run.Status)
		summary.Failed = !conversation && (run.Status == "failed" || issueListNormalizeRunStatus(run.Status) == "cancelled" || issueListHasFailedNode(run))
	}
	summary.Progress = issueListProgressFor(issue, run, workflow(issueListWorkflowID(issue, project)))
	summary.StatusBucket = issueListStatusBucket(issue, stage)
	summary.HealthRank = issueListHealthRank(health, needsMe)
	return summary
}

func issueListLatestTask(issue domain.Issue, tasks []domain.Task) *domain.Task {
	var latest *domain.Task
	for i := range tasks {
		if tasks[i].IssueID != issue.ID {
			continue
		}
		candidate := &tasks[i]
		if latest == nil || candidate.CreatedAt.After(latest.CreatedAt) ||
			(candidate.CreatedAt.Equal(latest.CreatedAt) && candidate.ID > latest.ID) {
			latest = candidate
		}
	}
	if latest != nil {
		return latest
	}
	if issue.LatestTaskID != "" {
		for i := range tasks {
			if tasks[i].ID == issue.LatestTaskID {
				return &tasks[i]
			}
		}
	}
	return nil
}

func issueListLatestRun(issue domain.Issue, task *domain.Task, runs []domain.Run) *domain.Run {
	if task != nil && strings.TrimSpace(task.RunID) != "" {
		for i := range runs {
			if runs[i].ID == task.RunID {
				return &runs[i]
			}
		}
	}
	var latest *domain.Run
	for i := range runs {
		run := &runs[i]
		if run.ExecutionContext.IssueID != issue.ID || strings.TrimSpace(run.ExecutionContext.ParentRunID) != "" {
			continue
		}
		if latest == nil || run.CreatedAt.After(latest.CreatedAt) ||
			(run.CreatedAt.Equal(latest.CreatedAt) && run.ID > latest.ID) {
			latest = run
		}
	}
	return latest
}

func issueListWorkflowID(issue domain.Issue, project domain.Project) string {
	workflowID := strings.TrimSpace(issue.WorkflowID)
	if workflowID == "" {
		if bindings := domain.ResolveSOPBindings(issue, project); len(bindings) > 0 {
			workflowID = strings.TrimSpace(bindings[0].WorkflowID)
		}
	}
	if workflowID == "" {
		workflowID = strings.TrimSpace(project.WorkflowID)
	}
	return workflowID
}

func issueListClarificationNeedsConfirm(issue domain.Issue) bool {
	c := issue.Clarification
	if c.Status != domain.ClarificationReady || c.WriteBackStatus != "pending" {
		return false
	}
	return (issue.Source == "tapd" || issue.Source == "gongfeng") && issue.ExternalRef != nil
}

func issueListClarifying(issue domain.Issue) bool {
	return issue.Clarification.Status == domain.ClarificationAnalyzing
}

func issueListTrackerClosed(issue domain.Issue) bool {
	if strings.EqualFold(strings.TrimSpace(issue.Status), "closed") && strings.EqualFold(strings.TrimSpace(issue.CloseSource), "external") {
		return true
	}
	if issue.TrackerClosed() {
		return true
	}
	if issue.ExternalRef != nil {
		state := strings.ToLower(strings.TrimSpace(issue.ExternalRef.ExternalState))
		if state == "closed" || state == "已关闭" {
			return true
		}
	}
	return false
}

func issueListGongfengClosed(issue domain.Issue) bool {
	return strings.EqualFold(strings.TrimSpace(issue.Source), "gongfeng") &&
		issue.ExternalRef != nil &&
		strings.EqualFold(strings.TrimSpace(issue.ExternalRef.ExternalState), "closed")
}

func issueListDeliveryMRStates(issue domain.Issue) []string {
	states := make([]string, 0, len(issue.DeliveryMRs)+1)
	for _, mr := range issue.DeliveryMRs {
		if strings.TrimSpace(mr.URL) != "" {
			states = append(states, strings.ToLower(strings.TrimSpace(mr.State)))
		}
	}
	if len(states) == 0 && strings.TrimSpace(issue.DeliveryMRURL) != "" {
		states = append(states, strings.ToLower(strings.TrimSpace(issue.DeliveryMRState)))
	}
	return states
}

func issueListPendingMRs(issue domain.Issue) int {
	n := 0
	for _, state := range issueListDeliveryMRStates(issue) {
		if state == "opened" || state == "reopened" {
			n++
		}
	}
	return n
}

func issueListDeliveryLockedLabel(issue domain.Issue) string {
	if issue.ManuallyClosed() {
		return "关闭"
	}
	state := strings.ToLower(strings.TrimSpace(issue.DeliveryMRState))
	if len(issueListDeliveryMRStates(issue)) == 0 {
		if state == "closed" {
			return "已关闭"
		}
		return "交付闭环"
	}
	switch state {
	case "merged":
		return "MR 已合入"
	case "integrated":
		return "已合入基线"
	case "closed":
		return "MR 已关闭"
	default:
		return "交付闭环"
	}
}

func issueListMergedDelivery(issue domain.Issue) bool {
	if !issue.DeliveryLocked() {
		return false
	}
	label := issueListDeliveryLockedLabel(issue)
	return label == "MR 已合入" || label == "已合入基线"
}

func issueListConversationWorkspace(issue domain.Issue, task *domain.Task, run *domain.Run, runs []domain.Run) bool {
	if task != nil {
		return false
	}
	if run != nil && run.Kind != domain.RunKindWorkspace {
		return false
	}
	topLevel := 0
	for _, candidate := range runs {
		if candidate.ExecutionContext.IssueID != issue.ID || strings.TrimSpace(candidate.ExecutionContext.ParentRunID) != "" {
			continue
		}
		topLevel++
		if candidate.Kind != domain.RunKindWorkspace {
			return false
		}
	}
	return (run != nil && run.Kind == domain.RunKindWorkspace) || topLevel > 0 || strings.TrimSpace(issue.ConversationSessionID) != ""
}

type issueListConversationStageInfo struct {
	Key   string
	Label string
	Short string
	Hint  string
	Width int
	Ended bool
}

func issueListConversationStage(issue domain.Issue) issueListConversationStageInfo {
	states := issueListDeliveryMRStates(issue)
	if len(states) > 0 {
		allMerged, allIntegrated, allClosed := true, true, true
		for _, state := range states {
			if state != "merged" {
				allMerged = false
			}
			if state != "merged" && state != "integrated" {
				allIntegrated = false
			}
			if state != "closed" {
				allClosed = false
			}
		}
		if allMerged {
			return issueListConversationStageInfo{Key: "closed", Label: "MR 已合入", Short: "已合入", Width: 100, Hint: "对话提交的 MR 已合入默认分支"}
		}
		if allIntegrated {
			return issueListConversationStageInfo{Key: "closed", Label: "已合入基线", Short: "已合入基线", Width: 100, Hint: "对话提交的 MR 已合入集成分支，尚未进默认分支"}
		}
		if allClosed {
			return issueListConversationStageInfo{Key: "closed", Ended: true, Label: "MR 已关闭", Short: "MR 已关闭", Width: 100, Hint: "MR 没有合入就关闭了，需要继续时在对话里重新提交"}
		}
		return issueListConversationStageInfo{Key: "active", Label: "MR 待合入", Short: "待合入", Width: 60, Hint: "对话已提交 MR，合入默认分支后需求自动完成"}
	}
	switch strings.ToLower(strings.TrimSpace(issue.Status)) {
	case "done":
		return issueListConversationStageInfo{Key: "closed", Label: "已完成", Short: "已完成", Width: 100, Hint: "需求已完成"}
	case "in_review":
		return issueListConversationStageInfo{Key: "active", Label: "已直推 · 待验收", Short: "待验收", Width: 60, Hint: "改动已直接推送到共享分支，没有 MR，验收后可关闭需求"}
	default:
		return issueListConversationStageInfo{Key: "active", Label: "对话开发中", Short: "开发中", Width: 15, Hint: "在对话工作区里直接改代码，提交 MR 后进入待合入"}
	}
}

func issueListNormalizeRunStatus(status string) string {
	if status == "canceled" {
		return "cancelled"
	}
	return status
}

func issueListGhostRun(run *domain.Run) bool {
	if run == nil || (run.Status != "failed" && run.Status != "cancelled") {
		return false
	}
	for _, node := range run.Nodes {
		if node != nil && (node.Status == "running" || node.Status == "pending_input") {
			return true
		}
	}
	return false
}

func issueListHasFailedNode(run *domain.Run) bool {
	if run == nil {
		return false
	}
	for _, node := range run.Nodes {
		if node != nil && node.Status == "failed" {
			return true
		}
	}
	return false
}

func issueListExecutionBlocked(issue domain.Issue) bool {
	return issue.ManuallyClosed() || issueListTrackerClosed(issue) || issue.DeliveryLocked()
}

func issueListRunHealth(issue domain.Issue, task *domain.Task, run *domain.Run, runs []domain.Run, needsConfirm, conversation bool) string {
	if issueListExecutionBlocked(issue) {
		return "closed"
	}
	if issueListTrackerClosed(issue) {
		return "closed"
	}
	if conversation {
		if issue.DeliveryLocked() || issueListConversationStage(issue).Key == "closed" {
			return "closed"
		}
		return "active"
	}
	if run != nil {
		switch run.Status {
		case "queued", "running", "waiting":
			return "active"
		}
		if issueListGhostRun(run) {
			return "active"
		}
		if run.Status == "succeeded" {
			return "closed"
		}
		if issueListNormalizeRunStatus(run.Status) == "cancelled" {
			return "not_started"
		}
		if run.Status == "failed" || issueListHasFailedNode(run) {
			return "attention"
		}
	}
	if issueListClarifying(issue) {
		return "active"
	}
	if needsConfirm {
		return "attention"
	}
	if task != nil && (task.Status == "queued" || task.Status == "dispatched" || task.Status == "running") {
		return "active"
	}
	return "not_started"
}

func issueListAwaitsApproval(run *domain.Run) bool {
	return run != nil && run.Status == "waiting" && run.Kind != domain.RunKindWorkspace &&
		run.WorkflowSnapshot.CollaborationMode != "group"
}

func issueListStatusCompleted(issue domain.Issue) bool {
	switch strings.ToLower(strings.TrimSpace(issue.Status)) {
	case "done", "closed", "completed":
		return true
	}
	return false
}

func issueListHasUnmetPrerequisites(issue domain.Issue, graph issueListGraph) bool {
	byID := graph.byProjectID[issue.ProjectID]
	for _, id := range issue.DependsOn {
		dep, ok := byID[id]
		if ok && dep.ID != issue.ID && !issueListStatusCompleted(dep) {
			return true
		}
	}
	children := graph.childrenByParent[issueListGraphKey(issue.ProjectID, issue.ID)]
	for _, child := range children {
		if child.ID == issue.ID {
			continue
		}
		if !issueListStatusCompleted(child) && !strings.EqualFold(strings.TrimSpace(child.Status), "cancelled") {
			return true
		}
	}
	return false
}

func issueListOrderedNodes(defs []domain.WorkflowNode, nodes map[string]*domain.NodeRun) []string {
	seen := map[string]bool{}
	ids := make([]string, 0, len(nodes))
	for _, def := range defs {
		if def.ID == "" || seen[def.ID] {
			continue
		}
		if _, ok := nodes[def.ID]; ok {
			ids = append(ids, def.ID)
			seen[def.ID] = true
		}
	}
	rest := make([]string, 0)
	for id := range nodes {
		if !seen[id] {
			rest = append(rest, id)
		}
	}
	sort.Strings(rest)
	return append(ids, rest...)
}

func issueListNodeStatus(run *domain.Run, node *domain.NodeRun) string {
	if run != nil && issueListNormalizeRunStatus(run.Status) == "cancelled" && node != nil && node.Status == "waiting_approval" {
		return "cancelled"
	}
	if node == nil {
		return ""
	}
	return node.Status
}

func issueListLaneStage(issue domain.Issue, project domain.Project, tasks []domain.Task, runs []domain.Run, workflow func(string) domain.WorkflowDefinition) (issueListStage, bool) {
	bindings := domain.ResolveSOPBindings(issue, project)
	type lane struct {
		workflowID string
		label      string
		status     string
		started    bool
	}
	lanes := make([]*lane, 0, len(bindings))
	byWorkflow := map[string]*lane{}
	ensure := func(workflowID, label string) *lane {
		workflowID = strings.TrimSpace(workflowID)
		if workflowID == "" {
			return nil
		}
		if existing, ok := byWorkflow[workflowID]; ok {
			return existing
		}
		if label == "" {
			if wf := workflow(workflowID); wf.Name != "" {
				label = wf.Name
			} else {
				label = workflowID
			}
		}
		item := &lane{workflowID: workflowID, label: label, status: "not_started"}
		byWorkflow[workflowID] = item
		lanes = append(lanes, item)
		return item
	}
	for _, binding := range bindings {
		ensure(binding.WorkflowID, "")
	}
	type latestLaneRun struct {
		run domain.Run
		set bool
	}
	latestByWorkflow := map[string]latestLaneRun{}
	for _, run := range runs {
		if run.ExecutionContext.IssueID != issue.ID || strings.TrimSpace(run.ExecutionContext.ParentRunID) != "" {
			continue
		}
		item := ensure(run.WorkflowID, run.WorkflowSnapshot.Name)
		if item == nil {
			continue
		}
		item.started = true
		current := latestByWorkflow[run.WorkflowID]
		if !current.set || run.CreatedAt.After(current.run.CreatedAt) {
			latestByWorkflow[run.WorkflowID] = latestLaneRun{run: run, set: true}
		}
	}
	for workflowID, latest := range latestByWorkflow {
		item := byWorkflow[workflowID]
		if item == nil {
			continue
		}
		nodeFailed, nodeWait := false, false
		for _, node := range latest.run.Nodes {
			if node == nil {
				continue
			}
			if node.Status == "failed" {
				nodeFailed = true
			}
			if node.Status == "waiting_approval" {
				nodeWait = true
			}
		}
		switch {
		case latest.run.Status == "queued":
			item.status = "active"
		case nodeFailed || latest.run.Status == "failed" || issueListNormalizeRunStatus(latest.run.Status) == "cancelled":
			item.status = "attention"
		case nodeWait || latest.run.Status == "waiting":
			item.status = "waiting"
		case latest.run.Status == "succeeded":
			item.status = "succeeded"
		default:
			item.status = "active"
		}
	}
	for _, task := range tasks {
		if task.IssueID != issue.ID || task.WorkflowID == "" {
			continue
		}
		item := ensure(task.WorkflowID, "")
		if item != nil && !item.started && (task.Status == "queued" || task.Status == "dispatched" || task.Status == "running") {
			item.started = true
			item.status = "active"
		}
	}
	started := make([]*lane, 0, len(lanes))
	for _, item := range lanes {
		if item.started {
			started = append(started, item)
		}
	}
	if len(started) < 2 {
		return issueListStage{}, false
	}
	for _, item := range started {
		if item.status == "attention" {
			return issueListStage{Key: "attention", Label: "失败 · " + item.label, Hint: item.label + "需要介入"}, true
		}
	}
	for _, item := range started {
		if item.status == "waiting" {
			return issueListStage{Key: "waiting", Label: item.label + "待确认", Hint: item.label + "等待人工判断"}, true
		}
	}
	for _, item := range started {
		if item.status == "active" {
			return issueListStage{Key: "active", Label: item.label + "进行中", Hint: item.label + "正在执行"}, true
		}
	}
	allDone := true
	labels := make([]string, 0, len(started))
	for _, item := range started {
		if item.status != "succeeded" && item.status != "closed" {
			allDone = false
		}
		labels = append(labels, item.label)
	}
	if allDone {
		return issueListStage{Key: "closed", Label: "交付闭环", Hint: "已跑过的泳道均已通过"}, true
	}
	return issueListStage{Key: "active", Label: strings.Join(labels, " / "), Hint: "多条 LOOP 并行"}, true
}

func issueListCurrentStage(issue domain.Issue, project domain.Project, graph issueListGraph, task *domain.Task, tasks []domain.Task, run *domain.Run, runs []domain.Run, workflow func(string) domain.WorkflowDefinition) issueListStage {
	if issue.ManuallyClosed() {
		return issueListStage{Key: "closed", Label: "已关闭", Hint: "需求已手动关闭，重新打开后才可再次触发 LOOP"}
	}
	if issueListTrackerClosed(issue) && !issueListMergedDelivery(issue) {
		label := "已关闭"
		if issueListGongfengClosed(issue) {
			label = "工蜂已关闭"
		}
		return issueListStage{Key: "closed", Label: label, Hint: "外部工作项已关闭"}
	}
	if issue.DeliveryLocked() {
		return issueListStage{Key: "closed", Label: issueListDeliveryLockedLabel(issue), Hint: "重新打开后才可再次触发 LOOP"}
	}
	if issueListConversationWorkspace(issue, task, run, runs) {
		stage := issueListConversationStage(issue)
		return issueListStage{Key: stage.Key, Label: stage.Label, Hint: stage.Hint}
	}
	if run == nil {
		if issueListClarifying(issue) {
			return issueListStage{Key: "active", Label: "澄清分析中", Hint: "关闭网页也不会中断，完成后可回来查看"}
		}
		if issueListClarificationNeedsConfirm(issue) {
			return issueListStage{Key: "confirm", Label: "待确认结论", Hint: "确认写回原单（追加评论）后即可开始触发需求"}
		}
		if task != nil && (task.Status == "queued" || task.Status == "dispatched" || task.Status == "running") {
			label := "运行中"
			if task.Status == "queued" {
				label = "排队中"
			}
			return issueListStage{Key: "active", Label: label, Hint: "任务已调度，正在准备执行工作区与 Agent 环境"}
		}
		if issue.Status == "done" {
			return issueListStage{Key: "closed", Label: "已完成", Hint: "需求已完成"}
		}
		if issueListHasUnmetPrerequisites(issue, graph) {
			return issueListStage{Key: "prerequisites", Label: "等待前置需求", Hint: "依赖的需求尚未完成"}
		}
		if issue.Clarification.Status == domain.ClarificationInProgress && len(issue.Clarification.Questions) > 0 {
			return issueListStage{Key: "clarifying", Label: "待澄清", Hint: "澄清问题等待回答，不影响直接触发 LOOP"}
		}
		if issue.Kind == "requirement" {
			if lane, ok := issueListLaneStage(issue, project, tasks, runs, workflow); ok {
				return lane
			}
			label := "等待执行"
			if issue.Clarification.Status == domain.ClarificationReady {
				label = "澄清已完成"
			}
			return issueListStage{Key: "not_started", Label: label, Hint: "尚未创建运行"}
		}
		return issueListStage{Key: "not_started", Label: "等待执行", Hint: "尚未创建运行"}
	}
	if run.Status == "queued" {
		return issueListStage{Key: "active", Label: "排队中", Hint: "获得项目名额后自动启动"}
	}
	if lane, ok := issueListLaneStage(issue, project, tasks, runs, workflow); ok {
		return lane
	}
	if run.Status == "succeeded" {
		if strings.EqualFold(strings.TrimSpace(issue.DeliveryState), "reopened") {
			return issueListStage{Key: "active", Label: issueStatusLabelForAPI(issue.Status), Hint: "已重新打开，当前状态以需求状态为准"}
		}
		return issueListStage{Key: "closed", Label: "交付闭环", Hint: "全部节点已通过"}
	}
	defs := run.WorkflowSnapshot.Nodes
	if len(defs) == 0 {
		defs = workflow(issueListWorkflowID(issue, project)).Nodes
	}
	names := map[string]string{}
	for _, def := range defs {
		name := def.Name
		if name == "" {
			name = def.ID
		}
		names[def.ID] = name
	}
	ordered := issueListOrderedNodes(defs, run.Nodes)
	statusCache := map[string]string{}
	for _, id := range ordered {
		statusCache[id] = issueListNodeStatus(run, run.Nodes[id])
	}
	findStatus := func(statuses ...string) (string, *domain.NodeRun, bool) {
		for _, want := range statuses {
			for _, id := range ordered {
				if statusCache[id] == want {
					return id, run.Nodes[id], true
				}
			}
		}
		return "", nil, false
	}
	var currentID string
	var currentNode *domain.NodeRun
	var found bool
	if issueListNormalizeRunStatus(run.Status) == "cancelled" {
		currentID, currentNode, found = findStatus("cancelled")
	} else {
		currentID, currentNode, found = findStatus("failed")
		if !found {
			currentID, currentNode, found = findStatus("waiting_approval")
		}
		if !found {
			currentID, currentNode, found = findStatus("running")
		}
		if !found {
			currentID, currentNode, found = findStatus("pending_input")
		}
		if !found {
			currentID, currentNode, found = findStatus("cancelled")
		}
	}
	if found {
		name := names[currentID]
		if name == "" {
			name = currentID
		}
		status := issueListNodeStatus(run, currentNode)
		switch status {
		case "failed":
			hint := ""
			if currentNode != nil {
				hint = currentNode.Error
			}
			return issueListStage{Key: "attention", Label: "失败 · " + name, Hint: clipText(hint, 120)}
		case "waiting_approval":
			label := name
			if label == currentID {
				label = "待确认"
			}
			return issueListStage{Key: "waiting", Label: label, Hint: "等待人工判断"}
		case "cancelled":
			return issueListStage{Key: "attention", Label: "已取消 · " + name, Hint: "可重新触发整条 LOOP，不能接着这次运行重试"}
		default:
			if status == "running" || status == "pending_input" {
				return issueListStage{Key: "active", Label: name, Hint: "Agent 正在执行"}
			}
		}
	}
	if run.Status == "failed" {
		return issueListStage{Key: "attention", Label: "运行失败", Hint: "打开查看失败原因"}
	}
	if issueListNormalizeRunStatus(run.Status) == "cancelled" {
		return issueListStage{Key: "attention", Label: "运行已取消", Hint: "可重新触发整条 LOOP，不能接着这次运行重试"}
	}
	// The final successful node is shown while a run is still progressing.
	for i := len(ordered) - 1; i >= 0; i-- {
		id := ordered[i]
		if statusCache[id] == "succeeded" {
			name := names[id]
			if name == "" {
				name = id
			}
			return issueListStage{Key: "not_started", Label: name, Hint: "等待下一节点"}
		}
	}
	return issueListStage{Key: "not_started", Label: "等待调度", Hint: "尚未开始"}
}

func issueStatusLabelForAPI(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "backlog":
		return "待规划"
	case "todo":
		return "待处理"
	case "in_progress":
		return "进行中"
	case "in_review":
		return "评审中"
	case "done":
		return "已完成"
	case "blocked":
		return "已阻塞"
	case "cancelled":
		return "已取消"
	case "closed":
		return "已关闭"
	}
	if strings.TrimSpace(status) == "" {
		return "—"
	}
	return status
}

func clipText(value string, limit int) string {
	runes := []rune(value)
	if limit <= 0 || len(runes) <= limit {
		return value
	}
	return string(runes[:limit])
}

func issueListProgressFor(issue domain.Issue, run *domain.Run, workflow domain.WorkflowDefinition) issueListProgress {
	done, total := 0, 0
	if run != nil {
		for _, node := range run.Nodes {
			if node == nil {
				continue
			}
			total++
			switch issueListNodeStatus(run, node) {
			case "succeeded", "skipped", "failed", "cancelled":
				done++
			}
		}
		if done > total {
			total = done
		}
	} else {
		total = len(workflow.Nodes)
	}
	if issue.DeliveryLocked() || issueListTrackerClosed(issue) || (run != nil && run.Status == "succeeded") {
		if total < done {
			total = done
		}
		done = total
	}
	pct := 0
	if total > 0 {
		pct = done * 100 / total
		if pct > 100 {
			pct = 100
		}
	}
	return issueListProgress{Done: done, Total: total, Pct: pct}
}

func issueListStatusBucket(issue domain.Issue, stage issueListStage) string {
	if (issue.Status == "closed" || issueListTrackerClosed(issue)) && !issueListMergedDelivery(issue) {
		return "closed"
	}
	if stage.Key == "closed" {
		switch stage.Label {
		case "已关闭", "关闭", "MR 已关闭", "工蜂已关闭":
			return "closed"
		case "已完成", "交付闭环", "MR 已合入", "已合入基线":
			return "done"
		}
	}
	if issue.Status == "" {
		return "backlog"
	}
	return issue.Status
}

func issueListHealthRank(health string, needsMe bool) int {
	if needsMe {
		return 0
	}
	switch health {
	case "attention":
		return 0
	case "active":
		return 1
	case "not_started":
		return 2
	case "closed":
		return 3
	default:
		return 4
	}
}

// listIssuePage applies the requirement-list filters and health ordering
// on the server, then returns only the requested page plus the tasks and
// compact runs needed to render and act on those rows.
func (h issuesHandlers) listIssuePage(c *gin.Context, allIssues []domain.Issue, limit, offset int) (issueListPage, error) {
	projectID := strings.TrimSpace(c.Query("projectId"))
	filter := issueListFilterFromRequest(c.Request, projectID)
	ctx, err := h.buildIssueListContext(allIssues, allIssues)
	if err != nil {
		return issueListPage{}, err
	}
	stats := h.issueStatsForContext(c, allIssues, ctx, projectID, false)
	filtered := make([]domain.Issue, 0, len(allIssues))
	for _, issue := range allIssues {
		if filter.matches(issue, ctx.projects[issue.ProjectID], ctx.summaries[issue.ID]) {
			filtered = append(filtered, issue)
		}
	}
	priorityRank := func(value string) int {
		switch strings.ToLower(strings.TrimSpace(value)) {
		case "urgent":
			return 0
		case "high":
			return 1
		case "medium":
			return 2
		case "low":
			return 3
		default:
			return 4
		}
	}
	// Keep the old API ordering as the stable tiebreaker before the UI health
	// order, matching the client-side filteredIssues() sort.
	sort.SliceStable(filtered, func(i, j int) bool {
		if !filtered[i].UpdatedAt.Equal(filtered[j].UpdatedAt) {
			return filtered[i].UpdatedAt.After(filtered[j].UpdatedAt)
		}
		if filtered[i].Number != filtered[j].Number {
			return filtered[i].Number > filtered[j].Number
		}
		return filtered[i].ID > filtered[j].ID
	})
	sort.SliceStable(filtered, func(i, j int) bool {
		si, sj := ctx.summaries[filtered[i].ID], ctx.summaries[filtered[j].ID]
		if si.HealthRank != sj.HealthRank {
			return si.HealthRank < sj.HealthRank
		}
		pi, pj := priorityRank(filtered[i].Priority), priorityRank(filtered[j].Priority)
		if pi != pj {
			return pi < pj
		}
		return filtered[i].Number > filtered[j].Number
	})
	total := len(filtered)
	if offset > total {
		offset = total
	}
	end := offset + limit
	if end > total {
		end = total
	}
	page := filtered[offset:end]
	if page == nil {
		page = []domain.Issue{}
	}
	pageIDs := make(map[string]bool, len(page))
	pageIDList := make([]string, 0, len(page))
	allByID := make(map[string]domain.Issue, len(allIssues))
	for _, issue := range allIssues {
		allByID[issue.ID] = issue
	}
	relatedIDs := map[string]bool{}
	for _, issue := range page {
		pageIDs[issue.ID] = true
		pageIDList = append(pageIDList, issue.ID)
	}
	relatedIDList := make([]string, 0)
	for _, issue := range page {
		addRelated := func(id string) {
			id = strings.TrimSpace(id)
			if id == "" || pageIDs[id] || relatedIDs[id] {
				return
			}
			if _, ok := allByID[id]; !ok {
				return
			}
			relatedIDs[id] = true
			relatedIDList = append(relatedIDList, id)
		}
		addRelated(issue.ParentID)
		for _, dep := range issue.DependsOn {
			addRelated(dep)
		}
		for _, child := range ctx.graph.childrenByParent[issueListGraphKey(issue.ProjectID, issue.ID)] {
			addRelated(child.ID)
		}
	}
	// Hydrate full payloads only for rows that are actually returned.
	allIDs := append(append([]string{}, pageIDList...), relatedIDList...)
	fullByID := map[string]domain.Issue{}
	for _, issue := range h.repo.IssuesByIDs(allIDs) {
		fullByID[issue.ID] = issue
	}
	fullPage := make([]domain.Issue, 0, len(page))
	for _, issue := range page {
		if full, ok := fullByID[issue.ID]; ok {
			fullPage = append(fullPage, full)
		} else {
			fullPage = append(fullPage, issue)
		}
	}
	for i := range fullPage {
		operations := make([]domain.IssueOperation, len(fullPage[i].Operations))
		copy(operations, fullPage[i].Operations)
		for j := range operations {
			operations[j].Changes = nil
		}
		fullPage[i].Operations = operations
	}
	views, err := h.issueDeletionViews(fullPage)
	if err != nil {
		return issueListPage{}, err
	}
	for i := range page {
		summary := ctx.summaries[page[i].ID]
		views[i].Summary = &summary
	}
	tasks := h.repo.TasksForIssues(pageIDList)
	sort.Slice(tasks, func(i, j int) bool {
		if !tasks[i].CreatedAt.Equal(tasks[j].CreatedAt) {
			return tasks[i].CreatedAt.After(tasks[j].CreatedAt)
		}
		return tasks[i].ID > tasks[j].ID
	})
	for i := range tasks {
		tasks[i] = publicTask(tasks[i])
	}
	runs := make([]domain.Run, 0)
	seenRuns := map[string]bool{}
	for _, issue := range page {
		for _, run := range ctx.runsByIssue[issue.ID] {
			if seenRuns[run.ID] {
				continue
			}
			seenRuns[run.ID] = true
			runs = append(runs, run)
		}
	}
	sort.Slice(runs, func(i, j int) bool {
		if !runs[i].CreatedAt.Equal(runs[j].CreatedAt) {
			return runs[i].CreatedAt.After(runs[j].CreatedAt)
		}
		return runs[i].ID > runs[j].ID
	})
	related := make([]domain.Issue, 0, len(relatedIDList))
	for _, id := range relatedIDList {
		if issue, ok := fullByID[id]; ok {
			issue.Operations = nil
			related = append(related, issue)
		}
	}
	sort.Slice(related, func(i, j int) bool { return related[i].ID < related[j].ID })
	return issueListPage{
		Items:   views,
		Tasks:   tasks,
		Runs:    runSummaries(runs, locale.Request(c.Request)),
		Related: related,
		Stats:   &stats,
		Total:   total,
		Offset:  offset,
		Limit:   limit,
		HasMore: end < total,
	}, nil
}

func (h issuesHandlers) issueStats(c *gin.Context) {
	projectID := strings.TrimSpace(c.Query("projectId"))
	allProjects := c.Query("allProjects") == "1" || strings.EqualFold(c.Query("allProjects"), "true")
	all := h.repo.IssueSyncRows(projectID)
	if allowedProjects, restricted := h.visibleProjectIDSet(c.Request); restricted {
		visible := make([]domain.Issue, 0, len(all))
		for _, issue := range all {
			if issue.ProjectID == "" || allowedProjects[issue.ProjectID] {
				visible = append(visible, issue)
			}
		}
		all = visible
	}
	ctx, err := h.buildIssueListContext(all, all)
	if err != nil {
		respond(c, err)
		return
	}
	out := h.issueStatsForContext(c, all, ctx, projectID, allProjects)
	c.JSON(http.StatusOK, out)
}

func (h issuesHandlers) issueStatsForContext(c *gin.Context, all []domain.Issue, ctx issueListContext, projectID string, allProjects bool) issueStats {
	allowedProjects, restricted := h.visibleProjectIDSet(c.Request)
	projects := h.repo.Projects()
	projectByID := make(map[string]domain.Project, len(projects))
	for _, project := range projects {
		projectByID[project.ID] = project
	}
	out := issueStats{ProjectID: projectID}
	if allProjects {
		out.Projects = map[string]issueProjectStat{}
	}
	projectStats := map[string]*issueProjectStat{}
	ensureProject := func(id string) *issueProjectStat {
		item := projectStats[id]
		if item == nil {
			item = &issueProjectStat{}
			projectStats[id] = item
		}
		return item
	}
	issueProject := make(map[string]string, len(all))
	issueIDs := make([]string, 0, len(all))
	for _, issue := range all {
		issueProject[issue.ID] = issue.ProjectID
		issueIDs = append(issueIDs, issue.ID)
		summary := ctx.summaries[issue.ID]
		out.Requirements++
		if summary.Health == "active" && !summary.NeedsMe {
			out.Active++
		}
		if summary.NeedsMe {
			out.Attention++
		}
		if summary.Health == "closed" {
			out.Closed++
		}
		out.PendingMRs += summary.PendingMRs
		if keys := issueListAssigneeKeys(issue); len(keys) == 0 {
			out.Unassigned++
		} else {
			if out.Assignees == nil {
				out.Assignees = map[string]int{}
			}
			for _, key := range keys {
				out.Assignees[key]++
			}
		}
		if issue.ProjectID != "" && (allProjects || projectID == "") {
			ps := ensureProject(issue.ProjectID)
			ps.Requirements++
			if summary.Health == "active" && !summary.NeedsMe {
				ps.Active++
			}
			if summary.NeedsMe {
				ps.Attention++
			}
			if summary.Health == "closed" {
				ps.Closed++
			}
			ps.PendingMRs += summary.PendingMRs
		}
	}
	if allProjects {
		for _, project := range projects {
			if restricted && !allowedProjects[project.ID] {
				continue
			}
			ensureProject(project.ID)
		}
	}
	uid := int64(0)
	if user, ok := h.requestUser(c.Request, true); ok && user != nil && !user.IsGuest && user.ID > 0 {
		uid = user.ID
	}
	runStats := h.repo.SOPRunStats(projectID, issueIDs)
	for pid, count := range runStats.ByProject {
		if projectID != "" && !allProjects && pid != projectID {
			continue
		}
		if restricted && pid != "" && !allowedProjects[pid] {
			continue
		}
		out.Runs += count
		if pid != "" && (allProjects || projectID == "") {
			ps := ensureProject(pid)
			ps.Runs += count
		}
	}
	for _, run := range runStats.Waiting {
		pid := domain.RunProjectID(run, issueProject[strings.TrimSpace(run.ExecutionContext.IssueID)])
		if projectID != "" && !allProjects && pid != projectID {
			continue
		}
		if restricted && pid != "" && !allowedProjects[pid] {
			continue
		}
		if runPendingApproval(run, uid, projectByID[pid]) {
			out.PendingApprovals++
		}
	}
	if allProjects {
		for id, ps := range projectStats {
			out.Projects[id] = *ps
		}
	}
	return out
}

func issueListAssigneeKeys(issue domain.Issue) []string {
	keys := make([]string, 0, 2)
	seen := map[string]bool{}
	add := func(value string) {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			return
		}
		seen[value] = true
		keys = append(keys, value)
	}
	if issue.AssigneeUserID > 0 {
		add(strconv.FormatInt(issue.AssigneeUserID, 10))
	}
	add(issue.AssigneeID)
	for _, binding := range issue.SOPBindings {
		if binding.AssigneeUserID > 0 {
			add(strconv.FormatInt(binding.AssigneeUserID, 10))
		}
	}
	return keys
}

func runPendingApproval(run domain.Run, uid int64, project domain.Project) bool {
	if run.Status != "waiting" || run.Kind == domain.RunKindWorkspace {
		return false
	}
	if run.WorkflowSnapshot.CollaborationMode == "group" {
		return false
	}
	if run.WorkflowID == "scheduled-baseline-align" || run.WorkflowSnapshot.ID == "scheduled-baseline-align" {
		return false
	}
	if uid <= 0 {
		return true
	}
	var waiting *domain.NodeRun
	for _, node := range run.Nodes {
		if node != nil && node.Status == "waiting_approval" {
			waiting = node
			break
		}
	}
	if waiting != nil && waiting.Approvers != nil && !waiting.Approvers.Empty() {
		return waiting.Approvers.Allows(uid, project, run.ExecutionContext.ResponsibleUserID)
	}
	rid := run.ExecutionContext.ResponsibleUserID
	return rid == 0 || rid == uid
}
