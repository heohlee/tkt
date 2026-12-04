-- 0049: workflows get one person step and an on-finish setting (feat/simplify-workflows).
--
-- Existing workflow data is dropped on purpose (product decision S2): there is
-- no real data to protect, and the definition shape changes. The order below is
-- forced by the foreign keys, which are ON during migrations (one immediate
-- transaction per file):
--
--   1. the manual-task solutions and the form answers go first: both reference
--      ticket_workflow_runs, which is emptied next;
--   2. the pins are detached before the versions they name are deleted;
--   3. category_workflows is REBUILT with only the current pointer, which is now
--      NOT NULL — a category with no saved version has no row at all;
--   4. the versions go, and the version gains its on-finish setting.

DROP TABLE ticket_manual_solutions;

DELETE FROM ticket_form_answers;
DELETE FROM ticket_workflow_runs;

UPDATE tickets SET workflow_version_id = NULL;

DROP TABLE category_workflows;

CREATE TABLE category_workflows (
  category_id INTEGER PRIMARY KEY REFERENCES categories(id) ON DELETE CASCADE,
  current_version_id INTEGER NOT NULL,
  FOREIGN KEY(category_id, current_version_id)
    REFERENCES workflow_versions(category_id, id)
);

DELETE FROM workflow_versions;

ALTER TABLE workflow_versions ADD COLUMN on_finish TEXT NOT NULL
  DEFAULT 'leave_open'
  CHECK(on_finish IN ('leave_open', 'resolve', 'close'));
