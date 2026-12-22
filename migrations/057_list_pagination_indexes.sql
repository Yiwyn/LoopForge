-- 057: indexes and generated scope columns for requirement/run list pagination.
--
-- Optional manual additive DDL for MySQL. Startup AutoMigrate adds the plain
-- composite indexes below; the two STORED generated columns and their indexes
-- are MySQL-only and must be applied here on existing installations before the
-- new list queries can use the indexed project/issue scope. The repository
-- falls back to JSON_EXTRACT when these columns are absent, so a missed script
-- degrades performance instead of breaking requests.
--
-- STORED generated columns rebuild the runs table; run this in a maintenance
-- window. Every statement checks information_schema first and is repeatable.

SET @list_ddl = IF(
 (SELECT COUNT(*) FROM information_schema.columns
  WHERE table_schema=DATABASE() AND table_name='runs' AND column_name='exec_project_id')=0,
 'ALTER TABLE runs ADD COLUMN exec_project_id VARCHAR(64) GENERATED ALWAYS AS (NULLIF(JSON_UNQUOTE(JSON_EXTRACT(execution_context, ''$.projectId'')), '''')) STORED',
 'SELECT 1');
PREPARE list_stmt FROM @list_ddl;
EXECUTE list_stmt;
DEALLOCATE PREPARE list_stmt;

SET @list_ddl = IF(
 (SELECT COUNT(*) FROM information_schema.columns
  WHERE table_schema=DATABASE() AND table_name='runs' AND column_name='exec_issue_id')=0,
 'ALTER TABLE runs ADD COLUMN exec_issue_id VARCHAR(64) GENERATED ALWAYS AS (NULLIF(JSON_UNQUOTE(JSON_EXTRACT(execution_context, ''$.issueId'')), '''')) STORED',
 'SELECT 1');
PREPARE list_stmt FROM @list_ddl;
EXECUTE list_stmt;
DEALLOCATE PREPARE list_stmt;

SET @list_ddl = IF(
 (SELECT COUNT(*) FROM information_schema.statistics
  WHERE table_schema=DATABASE() AND table_name='runs' AND index_name='idx_runs_exec_project_created')=0,
 'CREATE INDEX idx_runs_exec_project_created ON runs (exec_project_id, created_at, id)',
 'SELECT 1');
PREPARE list_stmt FROM @list_ddl;
EXECUTE list_stmt;
DEALLOCATE PREPARE list_stmt;

SET @list_ddl = IF(
 (SELECT COUNT(*) FROM information_schema.statistics
  WHERE table_schema=DATABASE() AND table_name='runs' AND index_name='idx_runs_exec_issue_created')=0,
 'CREATE INDEX idx_runs_exec_issue_created ON runs (exec_issue_id, created_at, id)',
 'SELECT 1');
PREPARE list_stmt FROM @list_ddl;
EXECUTE list_stmt;
DEALLOCATE PREPARE list_stmt;

SET @list_ddl = IF(
 (SELECT COUNT(*) FROM information_schema.statistics
  WHERE table_schema=DATABASE() AND table_name='runs' AND index_name='idx_runs_workflow_created')=0,
 'CREATE INDEX idx_runs_workflow_created ON runs (workflow_id, created_at, id)',
 'SELECT 1');
PREPARE list_stmt FROM @list_ddl;
EXECUTE list_stmt;
DEALLOCATE PREPARE list_stmt;

SET @list_ddl = IF(
 (SELECT COUNT(*) FROM information_schema.statistics
  WHERE table_schema=DATABASE() AND table_name='runs' AND index_name='idx_runs_status_created')=0,
 'CREATE INDEX idx_runs_status_created ON runs (status, created_at, id)',
 'SELECT 1');
PREPARE list_stmt FROM @list_ddl;
EXECUTE list_stmt;
DEALLOCATE PREPARE list_stmt;

SET @list_ddl = IF(
 (SELECT COUNT(*) FROM information_schema.statistics
  WHERE table_schema=DATABASE() AND table_name='issues' AND index_name='idx_issues_project_updated')=0,
 'CREATE INDEX idx_issues_project_updated ON issues (project_id, updated_at)',
 'SELECT 1');
PREPARE list_stmt FROM @list_ddl;
EXECUTE list_stmt;
DEALLOCATE PREPARE list_stmt;

SET @list_ddl = IF(
 (SELECT COUNT(*) FROM information_schema.statistics
  WHERE table_schema=DATABASE() AND table_name='tasks' AND index_name='idx_tasks_issue_created')=0,
 'CREATE INDEX idx_tasks_issue_created ON tasks (issue_id, created_at)',
 'SELECT 1');
PREPARE list_stmt FROM @list_ddl;
EXECUTE list_stmt;
DEALLOCATE PREPARE list_stmt;

SET @list_ddl = IF(
 (SELECT COUNT(*) FROM information_schema.statistics
  WHERE table_schema=DATABASE() AND table_name='tasks' AND index_name='idx_tasks_run_created')=0,
 'CREATE INDEX idx_tasks_run_created ON tasks (run_id, created_at)',
 'SELECT 1');
PREPARE list_stmt FROM @list_ddl;
EXECUTE list_stmt;
DEALLOCATE PREPARE list_stmt;

SET @list_ddl = IF(
 (SELECT COUNT(*) FROM information_schema.statistics
  WHERE table_schema=DATABASE() AND table_name='run_nodes' AND index_name='idx_run_nodes_run_status')=0,
 'CREATE INDEX idx_run_nodes_run_status ON run_nodes (run_id, status)',
 'SELECT 1');
PREPARE list_stmt FROM @list_ddl;
EXECUTE list_stmt;
DEALLOCATE PREPARE list_stmt;
