# Design foundations and enforcement

Read alongside the design-system skill. Token declarations and executable checks remain
the source of truth for current values.

## The system

### Canvas and surfaces

Use the active theme's tokens. In light mode, `--bg`, `--surface` and `--card`
are white; in dark mode they share the dark canvas. Separate ordinary surfaces with
hairlines rather than invented neutral fills. Use the existing elevation and scrim
tokens for overlays; do not hard-code light-mode colours into a shared component.

### Theme-aware ink ladders

The table below describes the light theme. Dark mode uses its own alpha-white ladder;
read both token blocks in `web/templates/partials/styles.html` before changing either.

| Token | Light value | Role |
| --- | --- | --- |
| --ink | 92% alpha black | body text |
| --ink-soft | 76% | values, softer body |
| --ink-strong | pure black | headings |
| --muted | 62% | labels, metadata, help text |
| --faint | 56% | nonessential glyphs |
| --line, --line-strong | 10%, 18% | hairline, strong border |
| --hover, --pressed | 5%, 9% | interaction fills |

Set ink with alpha rather than the opacity property: on a container, opacity fades every
descendant and pushes supporting text below readable contrast.

The muted and faint rungs sit at 62% and 56% because the band below them does not reach
4.5:1 on white. Both carry real reading text — section labels, table headers, timestamps,
help copy. Before this system, muted measured 3.32:1 on its own tinted canvas and faint
2.43:1. Lift a rung rather than accepting the band when real content lands there.

### One accent

`--accent` is the only brand colour, for the primary action and the focus ring.
`--accent-soft` is its 10% fill and `--accent-strong` its hover. Not for decorative bars,
not for a word inside a data column, not for a second control of equal weight.
`--accent-ink` is accent-coloured text on `--accent-soft` or a plain surface (mentions,
pending counts, checklist badges), tuned per theme for reading contrast.

### Inverted surfaces carry their own ladder

The rail and the auth presentation panel are deliberately dark and use the `--rail-*`
tokens: `--rail`, `--rail-ink`, `--rail-ink-soft`, `--rail-line`, `--rail-hover` and
`--rail-surface`. Never put an alpha-black ladder on a near-black canvas; the same alpha
buys more contrast there and makes supporting text louder instead of quieter.
`--rail-edge` is the rail's outer border: transparent in light mode, `--rail-line` in dark.

### Supporting tokens

- `--elevation-raised` — menus, popovers, listbox and tooltip-like panels.
- `--elevation-drawer` — side sheets (Users and category drawers, notifications panel).
- `--elevation-modal` — dialogs, such as the ticket detail dialogs.
- `--scrim` — backdrops behind drawers, dialogs, the notifications panel and the
  narrow-screen sidebar.
- `--mono` — the monospace stack for literal values; never a second reading family.
- `--green-soft`, `--amber-soft`, `--red-soft`, `--gray-soft` (with `--gray-ink`) — the
  tinted fills paired with their state ink for badges, banners and marks.

### Semantic state survives every pass

`--green`, `--amber` and `--red` with their soft fills encode ticket outcome.
`--priority-medium` with `--green`, `--red` and `--red-strong` encode the four priority
levels. Destructive actions use `--red`. None of these are chrome: neutralising one, or
flattening a rung onto its neighbour, destroys a distinction the interface relies on.
Medium priority keeps its bright step precisely because the darker amber reads the same
as high.

`--internal-comment-bg` is an administrator's instance setting rather than chrome. It
renders a timeline affordance and must retain the configured distinction, including the existing dark-theme mapping.
The composer wears the same token while its Internal comment checkbox is checked, so a note reads as
internal before it is posted.

The Activity action cards reuse the same state pairs as their activity colour (red, green,
amber, and `--accent` with `--accent-soft`): the token paints the border and the rail dot,
its soft fill the head. Text on those heads stays on the ink ladder (`--ink`, `--muted`,
the `--gray-ink` pill); never put a state ink on its own soft fill there, since the light
`--amber` reaches only 4.38:1 on `--amber-soft`.

### Type

One family, vendored and embedded, and it must actually load: declaring a family is not
loading one. Three dead declarations once sat behind a fallback that differed per
operating system.

- Use the shared type scale: 12px metadata, 13px labels and controls, 14px body,
  and the existing heading styles. Compact rail metadata and individual screen headings
  have existing exceptions; do not treat those as a new global scale.
- 11px is a scoped exception for compact labels only: rail metadata and the brand mark,
  counters and small pills (bell badge, pending count, timeline you-tag, checklist badge),
  workflow field captions, catalog level tags, and the metrics chart tag
  (`.metrics-att-tag` in the metrics stylesheet). Person-mark initials use 9–10px.
  Never use 11px for reading text.
- Tracking: headings may tighten to -.02em or -.01em. Positive tracking (.02em) exists only
  on the initials of the brand mark and the auth mark.
- Weights: 400, 500 and 600 only.
- Headings must declare their weight. `h1` to `h4` inherit the browser's bold otherwise,
  which is a rung the ladder does not contain.
- Chrome is sentence case. No forced uppercase, and no all-lowercase chrome either. The
  source strings are already sentence case, so removing a transform publishes what the
  authors wrote; where the capitals live in the markup, fix the string.

### Shape

Three radii plus two exceptions: 8px for controls, 12px for shells and cards, 6px for
chips, 999px for pills used by badges and filters, and 50% for a person's mark. A circle
means a person; an 8px square means a control. Two shapes for one concept is the defect.

Implemented scoped exceptions; do not spread them to new surfaces:

- 10px — the auth entry mark (and its logo image) and the auth notice
  (`.auth-entry__mark`, `.auth-entry__notice`).
- 11px — inner heads of nested cards, the outer 12px minus the 1px border: timeline
  comment and comment-form heads (11px 11px 0 0) and the workflow card drag handle
  (11px 0 0 11px).
- 8px 8px 0 0 — the active Settings tab, top corners only.
- 4px — the inline `.timeline-mention` highlight.
- 2–3px — glyph-sized marks: the catalog tree search match (2px) and the metrics legend
  line (2px) and swatch (3px).
- 0 — deliberately square rows and edges, such as catalog items and the drawer error banner.

### One button contract

Every button family — `btn`, `page-action`, the `users-*-action` set, and dialog buttons —
resolves to the same metrics: 36px tall, 8px radius, 14px horizontal padding, 13px at
weight 500. The small variant is 30px with 10px padding and 12px text. Do not add a fourth
family; add a modifier to an existing one.

Existing deviations, scoped to where they live; new buttons follow the contract:

- `.btn` hover darkens through filter brightness (0.97, and 1.08 on `.btn.primary`)
  instead of a hover token.
- `.btn[disabled]` fades with opacity .5 rather than with ink alpha.
- Auth form buttons are full width and 50px tall at 14px (`.auth-entry__form-panel .btn`).
- The ticket detail header actions at 640px and below are 44px tall (min-height), full width
  of their grid cell and centre their label (`.detail-actions .btn`, issue #544); the touch
  target outranks the 36px contract there. Other phone buttons keep the contract.
- The Refresh control of the ticket's New activity notice is an underlined accent-ink text
  button at 13px weight 600 inside the 32px row, outside every button family
  (`.activity-notice-refresh`).
- Row overflow-menu items (categories, catalog folders, desks) are full-width, left-aligned
  and borderless with 8px 9px padding, outside every button family
  (`.category-overflow-menu a`, `.category-overflow-menu button`). The ticket detail header
  has no overflow menu: Put on hold and Resume are visible header buttons.

## The checks that enforce this

Point at these instead of restating them, because they change and prose does not.

| Source | What it enforces |
| --- | --- |
| `internal/adapters/http/golden_test.go` | The inline stylesheet is frozen once in `internal/adapters/http/testdata/stylesheet.golden`. A CSS change rewrites that one file and never a page snapshot, since page snapshots compare markup only. Regenerate with the update flag, then run again without it. |
| `internal/adapters/http/handlers_category_workflows_test.go` | Pins literal declarations in `web/templates/static/users.css`. A design change necessarily rewrites them: keep every assertion, re-point the values, never delete one to make the suite pass. |
| `internal/adapters/http/handlers_amendment4_test.go` | Rejects any rendered line that is whitespace-only or ends in a space or tab. |
| `e2e/tests/helpers/layout.ts` | Every canonical screen asserts that nothing is clipped and that the tokens and the vendored font are live. A new surface inherits both by being added to the baseline table. |
| `.github/workflows/` | The checks that actually run. The E2E job runs the Biome formatter first, deliberately, so an unformatted change fails in seconds rather than minutes. |

### The inline stylesheet cannot hold comments

`web/templates/partials/styles.html` is inlined into every page, and Go's template engine
strips CSS comments inside a style element, leaving the indentation behind as a
whitespace-only line — which the check above rejects. It also rejects any line ending in a
space or tab, so a trailing comment fails too. Put rationale in the external stylesheets,
in the commit message, or in the task record.

### Backticks plus a slash are read as a path

`internal/references` treats a backticked slash-shaped token as a repository path and
fails when it does not resolve. Token names are safe; a CSS value written as a ratio is
not. Keep literal values out of backticks.

## Verify by measuring, not by looking

A page-scale screenshot cannot be trusted for a mark a few pixels wide or a hairline at ten
percent ink, and downscaled captures lie. Two findings during the redesign were wrong until
the computed style was read: a metric card that looked borderless was identical to its
siblings, and three bars that looked blue were already neutral.

- Read the computed value for any state. A hover, focus or pressed rule can lose a
  specificity contest and never fire, which no screenshot reveals.
- Measure clipping as scroll dimensions against client dimensions, and only where the
  element's own overflow is hidden or clipped. With overflow visible the content spills and
  stays readable.
- Validate contrast against the surface a value actually lands on, not against the page.
- Give the narrow viewport its own pass: padding and insets written for a wide column are a
  large fraction of a phone's width.

## Remediation order

Prefer earlier moves over later ones:

1. Page flow, hierarchy, wayfinding, grouping, and the mapping from control to content.
2. Layout, when the composition blocks those goals.
3. Ornament, redundant surfaces, duplicated labels.
4. Spacing, alignment, density.
5. Type, measure, tracking, line height.
6. Tokens, borders, radii, elevation — as shared tokens, never as isolated values.
7. Control states: focus, hover, pressed, disabled, loading, empty, error.
8. Motion, and only after the static hierarchy works.

## Guardrails

- Do not decide where a feature goes, what information to show, or how it behaves. Those
  come from the governing issue or an unambiguous existing pattern; when they are
  undefined, stop and report instead of inventing them.
- Do not remove a capability to make a surface look calmer.
- Do not make destructive and neutral actions indistinguishable.
- Do not quiet a disclosure below the contrast its publisher chose.
- Before changing a token, find every consumer and check what each one uses it for. One
  value that quiets a fill can shout as a border.

## References

- `web/templates/partials/styles.html` — the shared inline stylesheet and the token block.
- `web/templates/static/users.css` — the page-foundation stylesheet: Users, drawers,
  categories, desks, the ticket queue and create screens. Loaded on those pages, not
  globally, and folded onto the same tokens.
- `web/templates/static/settings.css` — Settings tabs, forms and the save bar; loaded only
  on Settings pages.
- `web/templates/static/ticket_metrics.css` — the metrics surface.
- Behavioral requirements and design decisions live in Engram records scoped to
  `project: "tkt"`; search them before assuming behavior.
