-- 0051: a workflow run remembers the version it walked (issue #542).
-- Every reopen now detaches the ticket from its workflow (its
-- workflow_version_id becomes NULL), yet the Steps panel keeps the run's steps
-- as history and Activity keeps the answers its forms collected, so the run
-- records its own version.
--   1. Every existing run copies its ticket's pin. A run whose ticket was
--      already detached (a rejected resolution or a reopened cancellation,
--      issue #541) has no provable version and stays NULL: its Steps panel says
--      the workflow ended, without the step list.
--   2. A pinned ticket that was already reopened (a reopen transition in its
--      trail) is detached now, as every reopen is from this version on. Its
--      run kept the version in step 1. A ticket that never reopened keeps its
--      pin, including one whose run completed and left it open.
ALTER TABLE ticket_workflow_runs ADD COLUMN workflow_version_id INTEGER REFERENCES workflow_versions(id);

UPDATE ticket_workflow_runs
SET workflow_version_id = (SELECT t.workflow_version_id FROM tickets t WHERE t.id = ticket_workflow_runs.ticket_id);

UPDATE tickets SET workflow_version_id = NULL
WHERE workflow_version_id IS NOT NULL
  AND EXISTS (
    SELECT 1 FROM audit_events a
    WHERE a.ticket_id = tickets.id AND a.action = 'transition' AND a.field = 'state'
      AND a.to_value = 'in_progress' AND a.from_value IN ('resolved', 'closed', 'cancelled')
  );
