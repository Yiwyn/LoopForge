import test from 'node:test';
import assert from 'node:assert/strict';
import { loadApp, settle } from '../lib/load-app.mjs';

const project = { id: 'project-1', name: 'Atlas', key: 'ATL', ownerId: 1, members: [{ userId: 1, role: 'owner' }] };
const bootstrap = { projects: [project], repositories: [], workflows: [], agents: [], rules: [], skills: [],
  sandboxes: [], mcpServers: [], executors: [], runners: [], scheduleJobs: [], users: [],
  syncConfig: {}, workflowMetrics: [], bots: [], businessDomains: [] };
const issue = (id, number, title) => ({ id, projectId: 'project-1', number, title, status: 'in_progress', source: 'local' });
const run = (id, issueId, status = 'running', nodes = { step: { nodeId: 'step', status: 'running' } }) => ({
  id, workflowId: 'flow-1', status, workflowSnapshot: { id: 'flow-1', name: 'Delivery Flow' },
  executionContext: { projectId: 'project-1', issueId }, nodes, createdAt: '2026-10-21T10:00:00Z', updatedAt: '2026-10-21T10:00:00Z',
  usage: { totalTokens: 100 },
});
const task = (id, issueId, runId) => ({ id, issueId, runId, workflowId: 'flow-1', status: 'running', createdAt: '2026-10-21T10:00:00Z' });

test('runs page loads only the current page and stats, then pages and filters on the server', async (t) => {
  const runs = [];
  const app = await loadApp({ hash: '/runs', routes: [
    { path: '/api/bootstrap', body: bootstrap },
    { path: '/api/issues', body: [] },
    { path: '/api/tasks', body: [] },
    { path: '/api/runs', body: (call) => {
      runs.push(call);
      const query = new URLSearchParams(call.search);
      if (!query.has('limit')) return [run('legacy', 'issue-1')];
      const offset = Number(query.get('offset') || 0);
      if (query.get('filter') === 'waiting') {
        return { items: [run('run-wait', 'issue-wait', 'waiting', { gate: { nodeId: 'gate', status: 'waiting_approval' } })],
          tasks: [], issues: [issue('issue-wait', 9, 'Waiting requirement')], total: 1, offset: 0, limit: 20, hasMore: false };
      }
      if (offset === 20) {
        return { items: [run('run-2', 'issue-2', 'succeeded')], tasks: [task('task-2', 'issue-2', 'run-2')],
          issues: [issue('issue-2', 8, 'Second requirement')], total: 41, offset, limit: 20, hasMore: true };
      }
      return { items: [run('run-1', 'issue-1')], tasks: [task('task-1', 'issue-1', 'run-1')],
        issues: [issue('issue-1', 7, 'Paged run requirement')], total: 41, offset, limit: 20, hasMore: true };
    } },
    { path: '/api/run-stats', body: { projectId: 'project-1', total: 41, succeeded: 30, failed: 5,
      totalTokens: 50000, live: true, pendingApprovals: 1,
      counts: { all: 41, active: 2, failedstep: 1, queued: 0, paused: 0, waiting: 1, succeeded: 30, failed: 5, cancelled: 3 } } },
  ] });
  t.after(app.close);
  await settle(8);
  const doc = app.document;
  assert.equal(runs.some((call) => call.search.includes('limit=20') && call.search.includes('offset=0')), true);
  assert.equal(app.router.calls.some((call) => call.path === '/api/tasks' || call.path === '/api/issues'), false);
  assert.match(doc.querySelector('#runOverview').textContent, /86%/);
  assert.match(doc.querySelector('#runOverview').textContent, /50k/);
  assert.match(doc.querySelector('#runOverview').textContent, /41 次/);
  assert.equal(doc.querySelector('#approvalNavBadge').textContent, '1');
  assert.equal(doc.querySelector('[data-run-filter="failedstep"] .sliding-tab-count').textContent, '1');
  assert.match(doc.querySelector('#runList .run-card[data-id="run-1"]').textContent, /Paged run requirement/);
  assert.match(doc.querySelector('#runPager').textContent, /第 1–1 条 \/ 共 41 条/);

  const beforePage = runs.length;
  doc.querySelector('#runPager [data-page-key="runs"][data-page="2"]').click();
  await settle(6);
  assert.ok(runs.slice(beforePage).some((call) => call.search.includes('offset=20')));
  assert.match(doc.querySelector('#runList .run-card[data-id="run-2"]').textContent, /Second requirement/);
  assert.match(doc.querySelector('#runPager').textContent, /第 21–21 条 \/ 共 41 条/);

  const beforeFilter = runs.length;
  doc.querySelector('#runFilters [data-run-filter="waiting"]').click();
  await settle(6);
  assert.ok(runs.slice(beforeFilter).some((call) => call.search.includes('filter=waiting') && call.search.includes('offset=0')));
  assert.match(doc.querySelector('#runList .run-card[data-id="run-wait"]').textContent, /Waiting requirement/);
  assert.match(doc.querySelector('#runPager').textContent, /共 1 条/);
});

test('opening a run detail lazily loads the issue context omitted from the list', async (t) => {
  const detailRun = { ...run('run-1', 'issue-1'), workflowSnapshot: { id: 'flow-1', name: 'Delivery Flow',
    nodes: [{ id: 'step', name: 'Implement', type: 'agent', taskPrompt: 'do it' }] },
    nodes: { step: { nodeId: 'step', status: 'succeeded', attempt: 1 } }, artifacts: [] };
  const app = await loadApp({ hash: '/runs', routes: [
    { path: '/api/bootstrap', body: bootstrap },
    { path: '/api/runs', body: (call) => {
      const query = new URLSearchParams(call.search);
      if (!query.has('limit')) return [detailRun];
      return { items: [run('run-1', 'issue-1')], tasks: [task('task-1', 'issue-1', 'run-1')],
        issues: [issue('issue-1', 7, 'Lazy issue title')], total: 1, offset: 0, limit: 20, hasMore: false };
    } },
    { path: '/api/run-stats', body: { projectId: 'project-1', total: 1, succeeded: 0, failed: 0,
      totalTokens: 0, live: true, pendingApprovals: 0,
      counts: { all: 1, active: 1, failedstep: 0, queued: 0, paused: 0, waiting: 0, succeeded: 0, failed: 0, cancelled: 0 } } },
    { path: '/api/runs/run-1', body: detailRun },
    { path: '/api/issues/issue-1', body: { issue: { ...issue('issue-1', 7, 'Lazy issue title'), description: 'Full issue description' }, comments: [] } },
  ] });
  t.after(app.close);
  await settle(8);
  assert.equal(app.router.calls.some((call) => call.path === '/api/issues/issue-1'), false);
  app.document.querySelector('#runList .run-card[data-id="run-1"]').click();
  await settle(10);
  assert.equal(app.router.calls.some((call) => call.path === '/api/runs/run-1'), true);
  assert.equal(app.router.calls.some((call) => call.path === '/api/issues/issue-1'), true);
  assert.match(app.document.querySelector('#runDetail').textContent, /Lazy issue title/);
  assert.match(app.document.querySelector('#runDetail').textContent, /Full issue description/);
});
