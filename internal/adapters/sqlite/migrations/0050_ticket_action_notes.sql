-- 0050: ticket actions keep what the person typed (issue #541).
-- comments.closing_note marks the public note left while completing the step
-- that resolves the ticket, so the timeline reads it as the resolution.
-- notifications.note carries the requester's optional reason for rejecting a
-- resolution, quoted in the bell and the email. Existing rows keep every value:
-- old comments are ordinary comments and old notifications carry no note.
ALTER TABLE comments ADD COLUMN closing_note INTEGER NOT NULL DEFAULT 0 CHECK (closing_note IN (0, 1));
ALTER TABLE notifications ADD COLUMN note TEXT;
