import test from 'node:test';
import assert from 'node:assert/strict';
import { loadApp, settle } from '../lib/load-app.mjs';

const listCalls = (app, start = 0) => app.router.calls.slice(start)
  .filter((call) => ['/api/issues', '/api/tasks', '/api/runs', '/api/issue-stats'].includes(call.path))
  .map((call) => call.path + call.search);

const pageRoute = (call) => {
  const query = new URLSearchParams(call.search);
  const project = query.get('projectId') || 'project-1';
  const issue = { id: `issue-${project}`, projectId: project, number: 1, title: `Requirement ${project}`,
    status: 'todo', priority: 'medium', source: 'local', updatedAt: '2026-10-21T10:00:00Z' };
  if (!query.has('limit')) return [issue];
  const offset = Number(query.get('offset') || 0);
  const items = offset === 0 ? [issue] : [];
  const stats = { projectId: project, requirements: 1, active: 0, attention: 0, closed: 0,
    pendingMrs: 0, runs: 0, pendingApprovals: 1 };
  return { items, tasks: [], runs: [], related: [], stats, total: 1, offset, limit: 20, hasMore: false };
};
const statsRoute = (call) => {
  const query = new URLSearchParams(call.search);
  const project = query.get('projectId') || 'project-1';
  return { projectId: project, requirements: 1, active: 0, attention: 0, closed: 0,
    pendingMrs: 0, runs: 0, pendingApprovals: 0 };
};

test('requirement refresh loads only the active project page and its stats', async (t) => {
  const app = await loadApp({ routes: [
    { path: '/api/issues', body: pageRoute },
    { path: '/api/issue-stats', body: statsRoute },
    { path: '/api/tasks', body: [] },
    { path: '/api/runs', body: [] },
  ] });
  t.after(app.close);
  await settle(6);
  let start = app.router.calls.length;
  await app.evaluate('refreshIssues()');
  await settle(4);
  assert.deepEqual(listCalls(app, start).sort(), [
    '/api/issues?projectId=project-1&limit=20&offset=0',
  ]);
  assert.equal(app.evaluate('state.issueListPage.active'), true);
  assert.equal(app.evaluate('state.issueStats.pendingApprovals'), 1);

  // Aggregating views (project cards, command palette) still request the full
  // snapshot explicitly.
  start = app.router.calls.length;
  await app.evaluate('refreshIssues({allProjects:true})');
  await settle(4);
  assert.deepEqual(listCalls(app, start).sort(), [
    '/api/issues',
    '/api/runs',
    '/api/tasks',
  ]);
  assert.equal(app.evaluate('state.issueListPage'), null);
});

test('switching projects refetches the requirement page and stats for the new project', async (t) => {
  const app = await loadApp({ routes: [
    { path: '/api/issues', body: pageRoute },
    { path: '/api/issue-stats', body: statsRoute },
    { path: '/api/tasks', body: [] },
    { path: '/api/runs', body: [] },
  ] });
  t.after(app.close);
  await settle(6);
  app.evaluate(`state.data.projects.push({id:'project-2',name:'Two',ownerId:1,members:[{userId:1,role:'owner'}]});
    state.projectFilter='project-1'`);
  const start = app.router.calls.length;
  await app.evaluate("selectProject('project-2')");
  await settle(8);
  assert.equal(app.evaluate('state.projectFilter'), 'project-2');
  assert.deepEqual(listCalls(app, start).sort(), [
    '/api/issues?projectId=project-2&limit=20&offset=0',
  ]);
});
test('the requirement page renders server-paged rows, stats, paging and lazy detail', async (t) => {
  const project = { id: 'project-1', name: 'Atlas', key: 'ATL', ownerId: 1, members: [{ userId: 1, role: 'owner' }] };
  const issue = { id: 'issue-1', projectId: 'project-1', number: 7, kind: 'requirement', title: 'Paged requirement',
    status: 'in_progress', priority: 'high', workflowId: 'flow-1', source: 'local', updatedAt: '2026-10-21T10:00:00Z',
    summary: { health: 'active', stageKey: 'active', stageLabel: 'Server Stage', stageHint: 'computed by API',
      needsMe: false, needsConfirm: false, conversation: false, failed: false, statusBucket: 'in_progress', healthRank: 1,
      pendingMrs: 0, progress: { done: 2, total: 4, pct: 50 }, latestTaskId: 'task-1', latestRunId: 'run-1' } };
  const run = { id: 'run-1', workflowId: 'flow-1', workflowSnapshot: { id: 'flow-1', name: 'Delivery Flow' },
    status: 'running', executionContext: { projectId: 'project-1', issueId: 'issue-1' },
    nodes: { 'node-1': { nodeId: 'node-1', status: 'running' } }, createdAt: '2026-10-21T10:00:00Z' };
  const task = { id: 'task-1', issueId: 'issue-1', workflowId: 'flow-1', runId: 'run-1', status: 'running', createdAt: '2026-10-21T10:00:00Z' };
  const calls = [];
  const app = await loadApp({ hash: '/issues', routes: [
    { path: '/api/bootstrap', body: (call) => ({ projects: [project], repositories: [], workflows: [], agents: [],
      rules: [], skills: [], sandboxes: [], mcpServers: [], executors: [], runners: [], scheduleJobs: [], users: [],
      syncConfig: {}, workflowMetrics: [], bots: [], businessDomains: [] }) },
    { path: '/api/issues', body: (call) => {
      calls.push(call);
      const query = new URLSearchParams(call.search);
      if (!query.has('limit')) return [issue];
      const offset = Number(query.get('offset') || 0);
      return { items: offset === 0 ? [issue] : [], tasks: offset === 0 ? [task] : [],
        runs: offset === 0 ? [run] : [], related: [],
        stats: { projectId: 'project-1', requirements: 41, active: 3, attention: 2,
          closed: 5, pendingMrs: 4, runs: 9, pendingApprovals: 1 },
        total: 41, offset, limit: 20, hasMore: offset === 0 };
    } },
    { path: '/api/issue-stats', body: { projectId: 'project-1', requirements: 41, active: 3, attention: 2,
      closed: 5, pendingMrs: 4, runs: 9, pendingApprovals: 1 } },
    { path: '/api/issues/issue-1', body: { issue: { ...issue, deletionAllowed: true, closureAllowed: true }, comments: [] } },
    { path: '/api/issues/issue-1/requirement', body: { issue, overall: { status: 'active' }, lanes: [{ workflowId: 'flow-1', latestRunId: 'run-1' }], stages: [] } },
    { path: '/api/runs/run-1', body: run },
  ] });
  t.after(app.close);
  await settle(6);
  const doc = app.document;
  assert.equal(calls.some((call) => call.search.includes('limit=20') && call.search.includes('offset=0')), true);
  assert.equal(app.router.calls.some((call) => call.path === '/api/tasks' || call.path === '/api/runs'), false);
  assert.match(doc.querySelector('#projectContextMetrics').textContent, /41/);
  assert.match(doc.querySelector('#projectContextMetrics').textContent, /正在推进3/);
  assert.match(doc.querySelector('#projectContextMetrics').textContent, /需要介入2/);
  assert.equal(doc.querySelector('#approvalNavBadge').textContent, '1');
  assert.match(doc.querySelector('#issueBoard').textContent, /Paged requirement/);
  assert.match(doc.querySelector('#issueBoard .issue-stage-cell').textContent, /Server Stage/);
  assert.match(doc.querySelector('#issueBoard .issue-progress-cell').textContent, /50%/);
  assert.match(doc.querySelector('#issueBoard .pager-meta').textContent, /第 1–1 条 \/ 共 41 条/);

  const beforePage = calls.length;
  doc.querySelector('#issueBoard [data-page-key="issues"][data-page="2"]').click();
  await settle(5);
  assert.ok(calls.slice(beforePage).some((call) => call.search.includes('offset=20')));
  assert.equal(app.evaluate('state.listPages.issues'), 2);

  await app.evaluate("state.listPages.issues=1;state.issueListPage.offset=0;refreshIssues()");
  await settle(4);
  const beforeFilter = calls.length;
  const statusSelect = doc.querySelector('#issueStatusFilter');
  statusSelect.value = 'in_progress';
  statusSelect.dispatchEvent(new app.window.Event('change', { bubbles: true }));
  await settle(5);
  assert.ok(calls.slice(beforeFilter).some((call) => call.search.includes('statusBucket=in_progress')));

  doc.querySelector('#issueBoard [data-id="issue-1"]').click();
  await settle(6);
  assert.equal(app.router.calls.some((call) => call.path === '/api/issues/issue-1'), true);
  assert.equal(app.router.calls.some((call) => call.path === '/api/issues/issue-1/requirement'), true);
  assert.equal(app.router.calls.some((call) => call.path === '/api/runs/run-1'), true);
  assert.equal(app.evaluate('state.drawerOpen'), true);
});
