# Integrated design patterns

Use these sources to extend an existing pattern, not to force every screen into the
same composition. Preserve each screen's domain and interaction contract.

## Page hierarchy and density

- Interface text earns its place only when it changes what the person does at that moment: the
  consequence of an action, why something is refused or missing when it matters, a required
  format. Do not restate what the screen already shows (an owner already listed in Properties,
  a control already visible), and do not explain how the product works: that goes in `docs/`
  and `docs-es/`. Prefer a message tied to the moment (a no-match line, a refusal under its
  field) over a permanent notice, helper line or footer.

- Start from a clear title and contextual actions, then controls and content.
  Notifications uses the command header followed by one list surface:
  `web/templates/pages/notifications.html`.
- For administrative lists, keep heading, tabs, search, and table in one readable
  flow rather than adding a permanent explanatory sidebar. Users is the example:
  `web/templates/partials/users_screen.html`.
- Group preferences by purpose with actions local to their form; do not infer a
  global save action from visual similarity:
  `web/templates/pages/preferences.html`.
- Separate compact summary metrics from detailed analysis. Reuse the existing KPI,
  panel, filter, and chart/table structures rather than inventing another card family:
  `web/templates/partials/ticket_metrics.html` and
  `web/templates/static/ticket_metrics.css`.

## Focused editing

- Users editing progresses from identity to role to account lifecycle, with save/cancel
  actions at the drawer foot. Preserve dialog labeling, errors, dirty confirmation,
  focus handling, and narrow-screen reachability:
  `web/templates/partials/user_drawer.html` and `web/templates/static/users.js`.
- Drawer geometry is scoped in `web/templates/static/users.css`. Shared
  users-prefixed classes also serve `web/templates/partials/category_drawer.html`;
  keep Users-only overrides under its host rather than altering every drawer.
- The workflow builder places version facts and clone controls above a step rail and
  selected-step editor. Preserve the separate clone form, dirty baseline, publication
  controls, and non-drag alternatives; do not turn this specialized editor into a
  mandatory two-pane form pattern:
  `web/templates/partials/workflow_builder.html`.

## Deliberate form interactions

- Reuse the ticket-property picker in `web/templates/partials/listbox.html`.
  Options are submit buttons; opening, navigating, or searching is not a save.
  Preserve the no-script option path. This does not replace ordinary form selects.
- Reuse written SLA duration fields and their per-field reading/error feedback in
  category and Settings contexts:
  `web/templates/partials/sla_duration_grid.html` and
  `web/templates/static/sla_duration.js`. Do not replace them with separate
  hour/minute/second inputs or reduce their existing precision.
- Keep labels and useful validation or consequence guidance; remove obvious repetition,
  not information necessary to operate the form.

## Save and error feedback

- One region, `#save-feedback`, reports mutation outcomes. Full renders include it from
  `web/templates/partials/save_feedback.html`; `web/templates/static/save-feedback.js`
  creates or moves it for HTMX requests. Handlers emit the outcome through the helpers in
  `internal/adapters/http/save_feedback.go`: HTMX responses carry it in the
  X-Save-Feedback header as a JSON object keyed save-feedback, native redirects in a
  short-lived flash cookie.
- Success is a polite toast that retires after five seconds. A failure becomes
  `.error-banner.save-feedback-error` with role alert, anchored after the open drawer's
  header or the page header, and is skipped when the page already shows an alert.
- Reuse the helpers for any new save; do not add a second toast or banner mechanism.

## Settings tabs

- Settings sections share one tab rail, `web/templates/partials/settings_nav.html`, styled
  in `web/templates/static/settings.css`. Tabs are native links with aria-current page;
  each `.settings-nav-link` draws its icon through the `--tab-icon` mask, set per href.
- A new section adds a nav entry and one `--tab-icon` rule; keep sections as separate pages
  with their own forms; sections that save settings reuse the `.settings-savebar`.

## Catalog tree, desks and categories

- Categories and desks render a swappable background partial inside the page's drawer
  host: `web/templates/partials/categories_background.html` and
  `web/templates/partials/desks_background.html`. Desks deliberately keep the
  categories-background id so they reuse `web/templates/static/categories.js` for the
  drawer, row menus and delete confirmation.
- The catalog is an ARIA tree edited inline by `web/templates/static/catalog-tree.js`
  (selection, rename, move, cut and paste, drag, undo toast). Selecting a row loads
  `web/templates/partials/catalog_details.html`. Search matches render as a mark element
  on the amber soft fill.
- Extend the tree through its data attributes and endpoints; keep the server-rendered
  links as the no-script path.

## Ticket detail and timeline

- `web/templates/partials/ticket_detail.html` holds the header actions, cards and
  dialogs; `web/templates/partials/timeline.html` renders history.
  `web/templates/static/ticket_detail.js` opens the dialogs with a fallback for
  browsers without modal support.
- Comments are `.timeline-comment`; `.internal` uses the configured internal comment
  colour, `.mine` and `.mentioned` tint only the head. Mentions are `.timeline-mention`,
  with `.me` for the viewer.
- Every Activity entry that carries text a person typed is an action card: the comment
  shape (`.timeline-comment.timeline-act`) with the actor's name in bold, the `.timeline-you`
  pill for the reader, the action phrase and the time in its head, and the typed text in
  full as its body. The activity colour paints only the border, the head and the rail dot,
  through one whitelisted tone class: `act-red` for a cancel reason and a rejected
  resolution's reason, `act-green` for the closing note, `act-amber` for a hold reason,
  `act-accent` for a reopen reason and an assignment change's reason. The body is never
  tinted — that is what tells an action from an internal note, whose tint covers the
  whole card behind a neutral border — and the tone replaces the `.mine` head grey while
  the pill stays. The view model decides the tone and the text
  (`ActionTone`, `ActionText`); the same action without text stays a one-line
  `.timeline-event`. A new action that records typed text joins this rule with an
  existing state token; it never gets a quote block or a reason inside its sentence.
- Every Activity entry names its actor in `.timeline-actor`: the person, "You" for the
  reader, or "System" (`tickets.timeline.system`) for what a workflow or the automatic hold
  close did; no entry starts with its verb. A value inside a sentence — a person, a state —
  is a `.timeline-value` strong at weight 600 (`msgForStrong`), and the notification sentence
  uses the same emphasis.
- Ticket states have one vocabulary for every role: the state pill (`state_badge`), the
  lists, the filters, notifications and exports all read `label.state.<state>`; there is no
  requester-only label.
- The Steps card (`web/templates/partials/workflow_pending.html`) reads four ways. Active:
  the count, the progress bar and the current step, with the `.workflow-pending-action`
  accent border only for the reader who can act. Held: the neutral `.chip` "Waiting for the
  requester" beside the heading and on the current step, no accent border, Complete still
  offered to the assignee. Finished: the read-only summary with its count. Ended
  (`.workflow-pending-ended`): "Workflow ended · handled manually" after any reopen or
  rejected resolution, "Workflow ended · ticket cancelled" for a cancelled ticket — the text
  replaces the count, there is no progress bar, the names are muted and only the steps that
  ran are ticked.
- A stopped SLA milestone (a cancelled ticket still within its target) reads the word
  "Stopped" alone: `.sla-dot.stopped` draws no dot and there is no countdown. A milestone
  already past due when the ticket was cancelled keeps its "Breached" dot and word, also
  without a countdown.
- Under 640px every comment-shaped card drops its action phrase onto its own line under
  the name and keeps the time at the top right.
- At 640px and below the header actions are a two-column grid in DOM order: equal widths,
  centred labels, 44px tall; an odd count leaves the last button at half width, and no button
  sits alone on a full-width row; every tier follows it, a desk teammate's **Reassign to me**
  and **Follow** side by side included. The editable title is a `textarea` with one-line semantics
  (Enter saves, Escape restores the last saved title, the Save button shows without
  scripting) that grows to its content through field-sizing, so a long title wraps above the
  actions at every width instead of clipping. A save normalises the title in the browser and
  on the server alike (line breaks become spaces, runs of spaces one, the edges trimmed), so a
  title of blanks is refused at the field as missing. Save takes no room on the title's row:
  it sits at the right end of the back-link line above (`position:absolute` in `.detail-head`,
  `visibility:hidden` until the title changes), so the state pill follows the title at every
  width and the first keystroke reveals Save without moving anything (issue #544). A pencil
  `.title-pencil` (`Edit title`, the muted 30px icon button of `.workflow-icon`, 44px at
  ≤640px with negative block margins so the row keeps its height) follows the field inside the
  title form, only where the title is editable; it focuses the field with the caret at the end
  and is not drawn without scripting. Title, pencil and pill read in that order; a wrapped
  title keeps the pencil at its top right and the pill wraps below.
- The composer's Internal comment checkbox switches the composer's state without script: the card and
  its field take `--internal-comment-bg` with a `--line-strong` edge, and the submit swaps
  its visible label from Reply to Add internal note (two spans stacked in one grid cell, one
  `visibility:hidden` by the stylesheet reading the checkbox), so the accessible name follows
  and the button is always as wide as its longer label: switching never rewraps the action
  row. The post is the same form either way.
- In-page anchors (`#resolution`, `#reply`, `#hold-notice`) and focused controls land clear
  of the chrome through the root's `scroll-padding`: the top bar plus 16px at the top, and on
  a phone the tab bar plus 16px and the safe area at the bottom. Do not add a per-element
  `scroll-margin-top` for the bar; it would count twice.
- The assignee picker in Properties fits the room the label leaves: the name ends in an
  ellipsis, the full name is in the button's `title` and in the open list, whose option
  labels wrap instead of truncating.
- Secondary actions (Put on hold, Resume) are visible header buttons. An overflow menu is
  used only when it would hold two or more secondary actions, never for a single one.
  Actions needing a reason or confirmation open a dialog; Escape and the dialog's own
  Cancel both close it and return focus to the control that opened it.
- The "New activity · Refresh" notice (`.activity-notice`, issue #545) is a plain row
  directly under the ticket header, first in the main column above Description, so it is
  in view without scrolling at 1440×900 and 390×844 in either Activity order; it pushes the
  content below it down and never overlays the header actions. It sits on `--accent-soft`
  with an accent dot and no border, shadow or dismiss, so it never reads as the `Saved`
  toast. Its slot is an empty, zero-height `role="status"` region rendered with the detail
  for every reader; Refresh re-renders `#ticket-detail` in place (the composer's preserve
  handles keep the draft, Internal comment and the chosen files), moves the focus to the
  Activity heading and scrolls the newest entry into view (instantly under
  `prefers-reduced-motion`). The page never refreshes by itself.
- The requester's resolution confirmation is the `.resolution-confirmation` card with
  confirm and reject choices in one ordinary form.
- The header has three tiers for staff (issue #543), decided by the change scope, not by
  hiding: the holder and admin/root get every action; an agent on a desk teammate's open ticket
  gets **Reassign to me** then **Follow**, both plain `.btn` header actions and no ownership
  notice (Properties already names the assignee); **Reassign to me** is a `data-dialog-open`
  submit button that opens the existing Reassign dialog with the reader already in To (without
  scripts it posts and the 422 answer renders the dialog open), absent while the reader can act
  on a pending claim; an agent on an unassigned ticket of their desk gets the claim and **Follow**,
  no state actions. Title, priority and the assignee picker render as plain values whenever the
  reader cannot change them. The composer stays the same in every staff tier.

## Queue rows

- Ticket lists are tables (`web/templates/partials/ticket_list.html`,
  `web/templates/partials/agent_ticket_list.html`). An agent's **My work** stacks three
  sections, each with its own count heading, page cursor and empty state, all following the
  search box and the sort control: **Assigned to me** (with its folded **Resolved and closed**, which has its own cursor),
  **Available to claim** (a small `Claim` as the row action, named `Claim TKT-n: title` for
  assistive technology), and **Assigned to teammates**
  (`.agent-table-teammates`: the assignee with its `.queue-mark` in place of the action, the
  step line "Step: <name>", and Updated). The rows share `agent_row_cells` / `agent_row_tail`;
  the section headings carry the counts, with no summary line (issue #544).
  `web/templates/static/queue.js` makes
  the whole row open its ticket while leaving links, controls, selections and modified
  clicks to the browser, and folds the filters behind a disclosure under 640px.
- Below 1100px every ticket queue table stacks (`web/templates/static/users.css`, the agent
  sections' extras in `web/templates/partials/styles.html`): each row becomes a 12px card and
  each cell a label and value grid whose label comes from the cell's data-label; a badge, chip
  or SLA state hugs its content, the On hold chip sits beside the state badge on the State row,
  and the agent's Claim fills the card's width. A new column needs its data-label and must read
  in that stacked form. The breakpoint is the table's, not the phone's (issue #544): below
  1100px the fixed columns, the staff SLA column included, left the Ticket column too narrow
  or pushed the table past its frame. From 1100px the staff queue uses one set of tight
  columns (8px cell padding) at every width, so it fits its frame with SLA on and the Ticket
  column only grows with the window. The agent's sections are tighter from 1100 to 1279px and
  take their wider widths from 1280px; a new section reuses the `agent-table` class and
  inherits those ranges. `Assigned to teammates` (issue #543, `agent-table-teammates`) adds an
  Assignee column, so it sets its own widths in both ranges and stays cards up to 1199px (a
  scoped copy of the card rules in `styles.html`): at 1100px its Ticket column got 162px, from
  1200px it gets at least 260px. A long assignee name (`.queue-assignee-name` inside
  `.queue-assignee`, in the teammates section and the staff queue alike) ends in an ellipsis in
  the column and on the card, whole in its `title`.
- A row's relative time (`.card-timestamp`) shows its full date in a tooltip; in the table
  layout (from 1100px) the tooltip opens leftwards (`right:0`) so it never widens the clipped
  `.queue-shell`.
- The queue header (title, search, Default sorting) wraps below 1000px: the title takes its
  own line and the search flexes beside the sorting control. The section headings carry the
  counts; no summary line repeats them.

## Shell on a phone

- At 640px and below the sidebar is an off-canvas drawer. Closed, it is `visibility:hidden`
  once its slide ends, which takes it out of the tab order and the accessibility tree without
  script; opening it makes it visible at once, and the shell script keeps moving focus into it
  and back to the opener. Reduced motion drops the slide.

## Polling and overlays

- The notification bell in `web/templates/base.html` polls its count with hx-trigger
  every 45s while the document is visible, and refreshes on notifications:changed.
  Poll only small fragments, never while hidden, and prefer an event when one exists.
- An open ticket's "New activity · Refresh" notice rides that same poll (issue #545):
  `web/templates/static/ticket_detail.js` adds the mark of the rendered detail (the
  `#activity-notice` slot's data attributes) to the bell's request, and the count answer
  fills the slot out of band. Add a page signal to the bell's poll this way rather than
  starting a second timer.
- Menus and popovers that must escape a clipped container use the shared positioning in
  `web/templates/static/overlay.js`; callers keep ownership of open, close and ARIA state.
- Elevation follows the token ladder: raised for menus and popovers, drawer plus a scrim
  backdrop for side sheets, modal plus a scrim backdrop for dialogs.

## Responsive and accessible proof

- Check content and footer reachability in narrow drawers, and clipping/overflow in
  lists and metric panels. Keep deliberate scrolling at the correct container;
  hiding overflow is not a layout fix.
- Preserve labels, focus visibility, keyboard operation, status/error announcements,
  and existing non-JavaScript routes when rearranging markup.
- Reuse the measured layout gates in `e2e/tests/helpers/layout.ts`; inspect the
  component's own scroll/client dimensions and computed styles in both themes.
