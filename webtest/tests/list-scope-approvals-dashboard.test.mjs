import test from 'node:test';
import assert from 'node:assert/strict';
import { loadApp, settle } from '../lib/load-app.mjs';

const project = { id: 'project-1', name: 'Atlas', key: 'ATL', ownerId: 1, members: [{ userId: 1, role: 'owner' }] };
const bootstrap = { projects: [project], repositories: [], workflows: [], agents: [], rules: [], skills: [],
  sandboxes: [], mcpServers: [], executors: [], runners: [], scheduleJobs: [], users: [],
  syncConfig: {}, workflowMetrics: [], bots: [], businessDomains: [] };
const issue = (extra = {}) => ({ id: 'issue-1', projectId: 'project-1', number: 1, kind: 'requirement', title: 'Scoped requirement',
  status: 'in_progress', priority: 'medium', source: 'local', updatedAt: '2026-10-21T10:00:00Z',
  summary: { health: 'active', stageKey: 'active', stageLabel: 'Working', stageHint: 'api', needsMe: false,
    needsConfirm: false, conversation: false, failed: false, statusBucket: 'in_progress', healthRank: 1,
    pendingMrs: 0, progress: { done: 1, total: 2, pct: 50 }, latestRunId: 'run-1' }, ...extra });
const stats = { projectId: 'project-1', requirements: 1, active: 1, attention: 0, closed: 0,
  pendingMrs: 0, runs: 1, pendingApprovals: 0 };

test('dashboard loads the scoped requirement page and uses embedded stats', async (t) => {
  const app = await loadApp({ routes: [
    { path: '/api/bootstrap', body: bootstrap },
    { path: '/api/issues', body: (call) => {
      const query = new URLSearchParams(call.search);
      if (!query.has('limit')) return [issue()];
      const task = { id: 'task-1', issueId: 'issue-1', runId: 'run-1', workflowId: 'flow-1', status: 'running', createdAt: '2026-10-21T10:00:00Z' };
      const run = { id: 'run-1', workflowId: 'flow-1', status: 'running', workflowSnapshot: { id: 'flow-1', name: 'Delivery Flow' },
        executionContext: { projectId: 'project-1', issueId: 'issue-1' }, nodes: { step: { nodeId: 'step', status: 'running' } }, createdAt: '2026-10-21T10:00:00Z' };
      return { items: [issue()], tasks: [task], runs: [run], related: [], stats, total: 1, offset: 0, limit: 200, hasMore: false };
    } },
    { path: '/api/tasks', body: [] },
    { path: '/api/runs', body: [] },
    { path: '/api/run-stats', body: { projectId: 'project-1', total: 0, succeeded: 0, failed: 0, totalTokens: 0,
      live: false, pendingApprovals: 0, counts: {} } },
  ] });
  t.after(app.close);
  await settle(6);
  const start = app.router.calls.length;
  await app.evaluate('refreshDashboard()');
  await settle(6);
  const calls = app.router.calls.slice(start);
  assert.equal(calls.some((call) => call.path === '/api/issues' && call.search.includes('projectId=project-1') && call.search.includes('limit=200')), true);
  assert.equal(calls.some((call) => call.path === '/api/tasks' || call.path === '/api/runs'), false);
  const card = [...app.document.querySelectorAll('#dashStats .stat-card')].find((el) => el.textContent.includes('正在推进'));
  assert.equal(card.querySelector('.value').textContent, '1');
  assert.match(app.document.querySelector('#dashActive').textContent, /Scoped requirement/);
});

test('approvals loads waiting runs from the scoped page and hydrates only the full gate run', async (t) => {
  const summaryRun = { id: 'run-wait', workflowId: 'flow-1', status: 'waiting',
    executionContext: { projectId: 'project-1', issueId: 'issue-1' },
    workflowSnapshot: { id: 'flow-1', name: 'Delivery Flow' },
    nodes: { gate: { nodeId: 'gate', status: 'waiting_approval' } }, createdAt: '2026-10-21T10:00:00Z', updatedAt: '2026-10-21T10:00:00Z' };
  const fullRun = { ...summaryRun, workflowSnapshot: { id: 'flow-1', name: 'Delivery Flow', nodes: [{ id: 'gate', name: 'Approval gate', type: 'approval' }], edges: [] } };
  const calls = [];
  const app = await loadApp({ hash: '/approvals', routes: [
    { path: '/api/bootstrap', body: bootstrap },
    { path: '/api/runs', body: (call) => {
      calls.push(call);
      const query = new URLSearchParams(call.search);
      if (!query.has('limit')) return [summaryRun];
      return { items: [summaryRun], tasks: [{ id: 'task-1', issueId: 'issue-1', runId: 'run-wait', workflowId: 'flow-1', status: 'running', createdAt: '2026-10-21T10:00:00Z' }],
        issues: [issue()], total: 1, offset: 0, limit: 200, hasMore: false };
    } },
    { path: '/api/runs/run-wait', body: fullRun },
    { path: '/api/tasks', body: [] },
    { path: '/api/issues', body: [] },
  ] });
  t.after(app.close);
  await settle(10);
  assert.equal(calls.some((call) => call.search.includes('filter=approval') && call.search.includes('limit=200') && call.search.includes('projectId=project-1')), true);
  assert.equal(app.router.calls.some((call) => call.path === '/api/tasks' || call.path === '/api/issues'), false);
  assert.equal(app.router.calls.some((call) => call.path === '/api/runs/run-wait'), true);
  assert.match(app.document.querySelector('#approvalList').textContent, /Scoped requirement/);
  assert.match(app.document.querySelector('#approvalList').textContent, /Approval gate/);
});
