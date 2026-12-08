/**
 * Structural baselines for every canonical screen at 390px and 1280px.
 *
 * Each canonical route is asserted for:
 *  - URL or redirect
 *  - heading or main region
 *  - primary accessible control
 *  - no document-level horizontal overflow
 *  - zero console errors, page errors, failed own-requests, own 5xx responses
 *
 * Uses the shared layout helper — no copy-pasted viewport assertions.
 *
 * Seeded profile covers all canonical screens (anonymous + authenticated) at both viewports.
 * The screens a person's name reaches (the agent's My work, the staff queue and ticket detail)
 * are also measured at 768, 1024 and 1440px with a 50-character name (issue #544), that name
 * also being a desk teammate (issue #543) with a populated Assigned to teammates section.
 * Empty profile covers ONLY /login, /setup, and / (onboarding redirects and bootstrap).
 * Add a new route by adding one entry to the data table — not by copying a block.
 */

import { test, expect, type Locator, type Page } from "@playwright/test";
import { startServer, stopServer } from "../server-lifecycle.js";
import {
  assertCanonicalScreen,
  assertNoHorizontalOverflow,
  collectObservability,
} from "./helpers/layout.js";
import { assertHtmxSwap } from "./helpers/htmx.js";
import {
  base,
  createUserAsAdmin,
  loginAs,
  loginAsSeeded,
  seededCredentials,
} from "./helpers/auth.js";
import {
  createTicketViaUi,
  resolveCategoryEditHref,
  resolveUserEditHref,
  resolveWorkflowHref,
} from "./helpers/navigation.js";
import { deskFixture, fixtureTicketId, loginAsDeskAgent, seedDeskFixture } from "./helpers/desk.js";
import {
  joinLongNameToDeskFixture,
  longAgentName,
  prepareLongNameFixture,
  type LongNameFixture,
  type LongNameTeammates,
} from "./helpers/long-name.js";

const viewports = [
  { width: 390, height: 844, label: "390px" },
  { width: 1280, height: 800, label: "1280px" },
] as const;

interface StructuralScreen {
  /** Display label for this screen */
  label: string;
  /** Static path or async resolver */
  path: string | (() => Promise<string>);
  /** Expected URL regex after navigation (default: path contained in URL) */
  expectedUrl?: RegExp;
  /** Function returning the heading locator */
  heading: (page: Page) => Locator;
  /** Function returning the primary control locator */
  control: (page: Page) => Locator;
}

async function resolvePath(entry: StructuralScreen): Promise<string> {
  return typeof entry.path === "function" ? await entry.path() : entry.path;
}

async function assertScreen(
  page: Page,
  opts: {
    viewport: number;
    label: string;
    path: string;
    expectedUrl?: RegExp;
    role: string;
    obs: ReturnType<typeof collectObservability>;
    heading: Locator;
    control: Locator;
  },
) {
  await page.goto(base() + opts.path);
  if (opts.expectedUrl) {
    await expect(page).toHaveURL(opts.expectedUrl);
  } else {
    expect(page.url()).toContain(opts.path);
  }
  await expect(opts.heading.first()).toBeVisible({ timeout: 10_000 });
  await expect(opts.control.first()).toBeVisible({ timeout: 10_000 });
  await assertCanonicalScreen(page, {
    viewport: opts.viewport,
    label: opts.label,
    url: page.url(),
    role: opts.role,
    consoleErrors: opts.obs.consoleErrors,
    pageErrors: opts.obs.pageErrors,
    failedRequests: opts.obs.failedRequests,
    failedResponses: opts.obs.failedResponses,
  });
}

// Data-driven table — add a route here to cover a new screen
function authenticatedScreens(deps: {
  ticketId: string;
  workflowHref: string;
  categoryEditHref: string;
  categorySLAHref: string;
  userEditHref: string;
}): StructuralScreen[] {
  return [
    {
      label: `/tickets`,
      path: "/tickets",
      heading: (p) => p.locator('h1:has-text("Tickets")'),
      control: (p) =>
        p
          .getByRole("link", { name: /new ticket/i })
          .or(p.locator('input[aria-label="Search tickets"]')),
    },
    {
      // Single page is the shipped creation flow (issue #391, S1/L2): the form
      // renders directly and its category is a picker in the properties panel.
      label: `/tickets/new`,
      path: "/tickets/new",
      heading: (p) => p.getByRole("heading", { name: /create a ticket/i }),
      control: (p) => p.getByLabel("Title"),
    },
    {
      label: `/tickets/{id}`,
      path: () => Promise.resolve(`/tickets/${deps.ticketId}`),
      heading: (p) => p.locator("#ticket-detail"),
      control: (p) =>
        p
          .locator("#ticket-detail")
          .locator('textarea, [aria-label="Ticket title"], button:has-text("Reply")')
          .first(),
    },
    {
      // The metrics dashboard is a canonical screen: its charts, tables and
      // KPI cards must survive the 390px fold with no clipped content and no
      // horizontal page scroll (issue #393, S7).
      label: `/tickets/metrics`,
      path: "/tickets/metrics",
      heading: (p) => p.getByRole("heading", { name: "Ticket metrics", level: 1 }),
      control: (p) => p.getByRole("button", { name: "Apply", exact: true }),
    },
    {
      label: `/users`,
      path: "/users",
      heading: (p) => p.locator("#users-list-title"),
      control: (p) => p.getByRole("link", { name: /new user/i }),
    },
    {
      label: `/users/new`,
      path: "/users/new",
      heading: (p) => p.getByRole("heading", { name: "New user", exact: true }),
      control: (p) => p.getByRole("button", { name: /create user/i }),
    },
    {
      label: `/users/{id}/edit`,
      path: () => Promise.resolve(deps.userEditHref),
      heading: (p) => p.locator("h2").filter({ hasText: /edit user|operator details/i }),
      control: (p) => p.getByRole("button", { name: /save changes/i }),
    },
    {
      label: `/categories`,
      path: "/categories",
      heading: (p) => p.locator('h1:has-text("Catalog")'),
      // The tree is the screen's editing surface: its right-click menu creates,
      // renames and moves (issue #487).
      control: (p) => p.locator('[role="tree"]'),
    },
    {
      label: `/categories/new`,
      path: "/categories/new",
      heading: (p) => p.getByRole("heading", { name: "New category", exact: true }),
      control: (p) => p.getByRole("button", { name: /create category/i }),
    },
    {
      label: `/categories/{id}/edit`,
      path: () => Promise.resolve(deps.categoryEditHref),
      heading: (p) => p.getByRole("heading", { name: /Edit category/i }),
      control: (p) => p.getByRole("button", { name: /save changes/i }),
    },
    {
      label: `/categories/{id}/workflow`,
      path: () => Promise.resolve(deps.workflowHref),
      heading: (p) => p.locator("h1").filter({ hasText: /configure workflow/i }),
      control: (p) => p.locator("#workflow-builder"),
    },
    {
      label: `/categories/{id}/sla`,
      path: () => Promise.resolve(deps.categorySLAHref),
      heading: (p) => p.locator("h1").filter({ hasText: "Category SLA" }),
      control: (p) => p.locator(".sla-grid"),
    },
    {
      label: `/desks`,
      path: "/desks",
      expectedUrl: /\/desks$/,
      heading: (p) => p.locator('h1:has-text("Desks")'),
      control: (p) => p.getByRole("link", { name: "New desk" }),
    },
    // Settings is one section per URL since issue #383: each section is its
    // own canonical screen, and the bare /settings URL only redirects to the
    // first one.
    {
      label: `/settings (redirect)`,
      path: "/settings",
      expectedUrl: /\/settings\/organization$/,
      heading: (p) => p.locator('h1:has-text("Settings")'),
      control: (p) => p.locator("#org_name"),
    },
    {
      label: `/settings/organization`,
      path: "/settings/organization",
      heading: (p) => p.locator("h2").filter({ hasText: "Organization" }),
      control: (p) => p.locator("#org_name"),
    },
    {
      label: `/settings/instance`,
      path: "/settings/instance",
      heading: (p) => p.getByRole("heading", { name: "Instance", exact: true }),
      control: (p) => p.getByLabel("TKT address", { exact: true }),
    },
    {
      label: `/settings/tickets`,
      path: "/settings/tickets",
      heading: (p) =>
        p.locator('.settings-nav-link[aria-current="page"]').filter({ hasText: "Tickets & SLA" }),
      control: (p) => p.locator('input[name="internal_comment_bg"]'),
    },
    {
      label: `/settings/signin`,
      path: "/settings/signin",
      heading: (p) =>
        p.locator('.settings-nav-link[aria-current="page"]').filter({ hasText: "Sign-in page" }),
      control: (p) => p.locator("#signin_title"),
    },
    {
      label: `/settings/email`,
      path: "/settings/email",
      heading: (p) =>
        p
          .locator('.settings-nav-link[aria-current="page"]')
          .filter({ hasText: "Email notifications" }),
      control: (p) => p.locator("#email_host"),
    },
    {
      label: `/settings/security`,
      path: "/settings/security",
      heading: (p) =>
        p.locator('.settings-nav-link[aria-current="page"]').filter({ hasText: "Security" }),
      control: (p) => p.locator("#password_min_length"),
    },
    {
      label: `/settings/calendar`,
      path: "/settings/calendar",
      heading: (p) => p.locator("h2").filter({ hasText: "Working calendar" }),
      control: (p) => p.locator('input[name="sla_calendar_days"]'),
    },
    {
      label: `/settings/api`,
      path: "/settings/api",
      heading: (p) => p.locator("h2").filter({ hasText: "API access" }),
      control: (p) => p.locator(".api-create-user summary"),
    },
    {
      label: `/notifications`,
      path: "/notifications",
      heading: (p) => p.locator('h1:has-text("Notifications")'),
      control: (p) => p.getByRole("link", { name: /^Notifications/ }),
    },
    {
      // Saved replies is a staff screen of its own (issue #418): the operator's
      // own texts and the ones a desk shares, one screen with one tab per set.
      label: `/replies`,
      path: "/replies",
      heading: (p) => p.locator('h1:has-text("Saved replies")'),
      control: (p) => p.getByRole("link", { name: "New reply", exact: true }),
    },
    {
      label: `/preferences`,
      path: "/preferences",
      heading: (p) => p.locator('h1:has-text("Preferences")'),
      control: (p) => p.getByLabel("Default activity order", { exact: true }),
    },
  ];
}

let fixture:
  | {
      ticketId: string;
      workflowHref: string;
      categoryEditHref: string;
      categorySLAHref: string;
      userEditHref: string;
      seededUserName: string;
      seededUserEmail: string;
    }
  | undefined;

test.describe("Structural — seeded canonical screens", () => {
  test.beforeAll(async ({ browser }) => {
    await startServer({ seed: true });
    // Prepare dynamic IDs once in an isolated page
    const ctx = await browser.newContext();
    const page = await ctx.newPage();
    try {
      await page.goto(base() + "/login", { waitUntil: "networkidle" });
      await expect(page.getByLabel(/email/i)).toBeVisible({ timeout: 10_000 });
      await page.getByLabel(/email/i).fill(seededCredentials.email);
      await page.getByLabel(/password/i).fill(seededCredentials.password);
      await page.getByRole("button", { name: /log in|sign in/i }).click();
      await expect(page).toHaveURL(/\/tickets/);

      // Long on purpose: the title field is only exercised when its value exceeds the
      // column, and a short fixture is what let the truncated title (#199) pass every
      // baseline. Real ticket titles run to ~70 characters.
      const ticketTitle =
        "Structural ticket with a title long enough that the field must fit all of it " +
        Date.now() +
        Math.random().toString(36).slice(2, 6);
      const ticketId = await createTicketViaUi(page, {
        title: ticketTitle,
        description: "probe",
        category: "General",
        priority: "high",
      });

      await page.goto(base() + "/categories");
      const workflowHref = await resolveWorkflowHref(page);
      const categoryEditHref = await resolveCategoryEditHref(page, "General");
      const categorySLAHref = categoryEditHref.split("?")[0].replace(/\/edit$/, "/sla");

      const seededUserName = "StructUser " + Date.now().toString(36).slice(2, 6);
      const seededUserEmail = `struct-${Date.now().toString(36).slice(2, 8)}@example.com`;
      await page.goto(base() + "/users/new");
      await page.getByLabel(/^name$/i).fill(seededUserName);
      await page.getByLabel(/^email$/i).fill(seededUserEmail);
      await page.getByLabel(/^password$/i).fill("Secret123!42");
      await assertHtmxSwap(
        page,
        async () => {
          await page.getByRole("button", { name: /create user/i }).click();
        },
        {
          endpoint: "/users",
          method: "POST",
          expectedStatus: 200,
          hxTarget: "#users-root",
          expectedUrl: /\/users$/,
        },
      );

      await page.goto(base() + "/users");
      const userEditHref = await resolveUserEditHref(page, seededUserName);

      fixture = {
        ticketId,
        workflowHref,
        categoryEditHref,
        categorySLAHref,
        userEditHref,
        seededUserName,
        seededUserEmail,
      };
    } finally {
      await ctx.close();
    }
  });
  test.afterAll(async () => {
    await stopServer();
  });

  for (const vp of viewports) {
    test(`seeded structural baselines at ${vp.label}`, async ({ page }) => {
      await page.setViewportSize({ width: vp.width, height: vp.height });
      const obs = collectObservability(page);
      const deps = fixture!;

      // --- Anonymous screens (seeded) ---
      await page.goto(base() + "/login");
      await expect(page).toHaveURL(/\/login/);
      await expect(page.getByRole("heading", { name: /sign in to tkt/i })).toBeVisible();
      await expect(page.getByLabel(/email/i)).toBeVisible();
      await expect(page.getByRole("button", { name: /sign in/i })).toBeVisible();
      await assertCanonicalScreen(page, {
        viewport: vp.width,
        label: `/login (seeded, anonymous) @ ${vp.label}`,
        url: page.url(),
        role: "anonymous",
        consoleErrors: obs.consoleErrors,
        pageErrors: obs.pageErrors,
        failedRequests: obs.failedRequests,
        failedResponses: obs.failedResponses,
      });

      // /setup when users already exist — anonymous redirects to /login
      await page.goto(base() + "/setup");
      await expect(page).toHaveURL(/\/login/);
      await expect(page.getByRole("heading", { name: /sign in to tkt/i })).toBeVisible();
      await assertCanonicalScreen(page, {
        viewport: vp.width,
        label: `/setup with users (anonymous redirect) @ ${vp.label}`,
        url: page.url(),
        role: "anonymous",
        consoleErrors: obs.consoleErrors,
        pageErrors: obs.pageErrors,
        failedRequests: obs.failedRequests,
        failedResponses: obs.failedResponses,
      });

      // / unauthenticated — redirects to /login when users exist
      await page.goto(base() + "/");
      await expect(page).toHaveURL(/\/login/);
      await assertCanonicalScreen(page, {
        viewport: vp.width,
        label: `/ (anonymous redirect) @ ${vp.label}`,
        url: page.url(),
        role: "anonymous",
        consoleErrors: obs.consoleErrors,
        pageErrors: obs.pageErrors,
        failedRequests: obs.failedRequests,
        failedResponses: obs.failedResponses,
      });

      // After anonymous screens, re-login for authenticated section
      await page.goto(base() + "/login", { waitUntil: "networkidle" });
      await expect(page.getByLabel(/email/i)).toBeVisible({ timeout: 10_000 });
      await page.getByLabel(/email/i).fill(seededCredentials.email);
      await page.getByLabel(/password/i).fill(seededCredentials.password);
      await page.getByRole("button", { name: /log in|sign in/i }).click();
      await expect(page).toHaveURL(/\/tickets/);

      // / when authenticated — redirects to /tickets
      await page.goto(base() + "/");
      await expect(page).toHaveURL(/\/tickets/);
      await expect(page.locator('h1:has-text("Tickets")').first()).toBeVisible();
      await assertCanonicalScreen(page, {
        viewport: vp.width,
        label: `/ (authenticated redirect) @ ${vp.label}`,
        url: page.url(),
        role: "root",
        consoleErrors: obs.consoleErrors,
        pageErrors: obs.pageErrors,
        failedRequests: obs.failedRequests,
        failedResponses: obs.failedResponses,
      });

      // /setup when already authenticated with users — redirects to /tickets
      await page.goto(base() + "/setup");
      await expect(page).toHaveURL(/\/tickets/);
      await assertCanonicalScreen(page, {
        viewport: vp.width,
        label: `/setup with users (authenticated redirect) @ ${vp.label}`,
        url: page.url(),
        role: "root",
        consoleErrors: obs.consoleErrors,
        pageErrors: obs.pageErrors,
        failedRequests: obs.failedRequests,
        failedResponses: obs.failedResponses,
      });

      // --- Data-driven authenticated screens ---

      for (const entry of authenticatedScreens(deps)) {
        const path = await resolvePath(entry);
        await assertScreen(page, {
          viewport: vp.width,
          label: `${entry.label} @ ${vp.label}`,
          path,
          expectedUrl: entry.expectedUrl,
          role: "root",
          obs,
          heading: entry.heading(page),
          control: entry.control(page),
        });
      }
    });
  }
});

test.describe("Structural — empty base", () => {
  for (const vp of viewports) {
    test(`empty base structural baselines at ${vp.label}`, async ({ page }) => {
      await startServer({ seed: false });
      try {
        await page.setViewportSize({ width: vp.width, height: vp.height });
        const obs = collectObservability(page);

        // /login with empty DB — redirects to /setup
        await page.goto(base() + "/login");
        await expect(page).toHaveURL(/\/setup/);
        await expect(page.getByRole("heading", { name: /set up tkt/i })).toBeVisible();
        await assertCanonicalScreen(page, {
          viewport: vp.width,
          label: `/login (empty redirect) @ ${vp.label}`,
          url: page.url(),
          role: "anonymous",
          consoleErrors: obs.consoleErrors,
          pageErrors: obs.pageErrors,
          failedRequests: obs.failedRequests,
          failedResponses: obs.failedResponses,
        });

        // /setup with empty DB — bootstrap form is reachable
        await page.goto(base() + "/setup");
        await expect(page).toHaveURL(/\/setup/);
        await expect(page.getByRole("heading", { name: /set up tkt/i })).toBeVisible();
        await expect(page.getByLabel(/name/i)).toBeVisible();
        await expect(page.getByRole("button", { name: /create account/i })).toBeVisible();
        await assertCanonicalScreen(page, {
          viewport: vp.width,
          label: `/setup (empty) @ ${vp.label}`,
          url: page.url(),
          role: "anonymous",
          consoleErrors: obs.consoleErrors,
          pageErrors: obs.pageErrors,
          failedRequests: obs.failedRequests,
          failedResponses: obs.failedResponses,
        });

        // / with empty DB — anonymous redirects to /setup
        await page.goto(base() + "/");
        await expect(page).toHaveURL(/\/setup/);
        await assertCanonicalScreen(page, {
          viewport: vp.width,
          label: `/(empty anonymous redirect) @ ${vp.label}`,
          url: page.url(),
          role: "anonymous",
          consoleErrors: obs.consoleErrors,
          pageErrors: obs.pageErrors,
          failedRequests: obs.failedRequests,
          failedResponses: obs.failedResponses,
        });

        // Perform first-user bootstrap via UI
        const name = "Empty Root";
        const email = "empty-root@example.com";
        const password = "SuperSecret42!";
        await page.goto(base() + "/setup");
        await page.getByLabel(/name/i).fill(name);
        await page.getByLabel(/email/i).fill(email);
        await page.getByLabel(/password/i).fill(password);
        await page.getByRole("button", { name: /create account|set up|sign up|create/i }).click();
        await expect(page).toHaveURL(/\/login/);
        await page.getByLabel(/email/i).fill(email);
        await page.getByLabel(/password/i).fill(password);
        await page.getByRole("button", { name: /log in|sign in/i }).click();
        await expect(page).toHaveURL(/\/tickets/);

        // After bootstrap, /setup must redirect to /tickets when authenticated
        await page.goto(base() + "/setup");
        await expect(page).toHaveURL(/\/tickets/);
        await assertCanonicalScreen(page, {
          viewport: vp.width,
          label: `/setup with users (authenticated redirect, empty bootstrapped) @ ${vp.label}`,
          url: page.url(),
          role: "root",
          consoleErrors: obs.consoleErrors,
          pageErrors: obs.pageErrors,
          failedRequests: obs.failedRequests,
          failedResponses: obs.failedResponses,
        });
      } finally {
        await stopServer();
      }
    });
  }
});

test.describe("Structural — requester list (issue #411)", () => {
  /**
   * The requester's "My tickets" list is a canonical screen of its own since
   * issue #411: a full-width list with the Needs-your-action section, an open
   * section and a folded closed section. It has to survive the 390px fold and both themes
   * with nothing clipped, no horizontal scroll, and a single active nav mark,
   * exactly like every other canonical screen.
   */
  test("requester /tickets at 390px and 1280px in both themes", async ({ page }) => {
    await startServer({ seed: true });
    try {
      const email = `requester-baseline-${Date.now().toString(36).slice(2, 8)}@example.com`;
      await loginAsSeeded(page);
      // The instance minimum is 12 characters (issue #414, S4), so this fixture
      // uses the same length every other generated user does.
      await createUserAsAdmin(page, {
        name: "Requester Baseline",
        email,
        password: "Secret123!42",
      });
      await page.context().clearCookies();
      await loginAs(page, email, "Secret123!42");
      await createTicketViaUi(page, {
        title: `Requester baseline ${Date.now().toString(36).slice(2, 8)}`,
        description: "baseline probe",
        category: "General",
        priority: "high",
      });
      await page.goto(base() + "/tickets");
      await expect(page.getByRole("heading", { name: "My tickets" })).toBeVisible();
      await expect(page.locator("#open-tickets-title")).toHaveText("Open · 1");

      const obs = collectObservability(page);
      // Each pass loads the page AT its viewport: the shell's sidebar slides
      // off canvas with a transition, so a resized page measured mid-animation
      // would read a half-hidden rail rather than the settled layout.
      for (const theme of ["light", "dark"] as const) {
        await page.emulateMedia({ colorScheme: theme });
        for (const viewport of [390, 1280] as const) {
          await page.setViewportSize({ width: viewport, height: viewport === 390 ? 844 : 800 });
          await page.goto(base() + "/tickets");
          await expect(page.getByRole("heading", { name: "My tickets" })).toBeVisible();
          await expect(page.locator("#open-tickets-title")).toHaveText("Open · 1");
          await assertCanonicalScreen(page, {
            viewport,
            label: `requester /tickets (${theme}) @ ${viewport}px`,
            url: page.url(),
            role: "user",
            consoleErrors: obs.consoleErrors,
            pageErrors: obs.pageErrors,
            failedRequests: obs.failedRequests,
            failedResponses: obs.failedResponses,
          });
        }
      }
    } finally {
      await stopServer();
    }
  });
});

test.describe("Structural — a 50-character name at every width (issue #544)", () => {
  /**
   * The agent's My work turned into cards only on phones, so between 641 and 999px its fixed
   * columns squeezed the Ticket column to nothing; and a 50-character assignee pushed the
   * Properties picker 100px past the page. These screens are measured at the five widths the
   * issue names, in both themes, with that name assigned, requesting and commenting: no
   * horizontal page scroll, nothing clipped (the assignee picker's ellipsis is the one
   * declared affordance), and the shell at each width. The long name is also a desk teammate
   * (issue #543, the opt-in desk fixture): its My work carries a populated Assigned to teammates
   * section, it views Bruno's ticket in the teammate tier, and Eva lists it as a holder.
   */
  const widths = [390, 768, 1024, 1280, 1440] as const;
  let fx: LongNameFixture;
  let mates: LongNameTeammates;

  test.beforeAll(async ({ browser }) => {
    test.setTimeout(120_000);
    await startServer({ seed: true });
    const page = await browser.newPage();
    try {
      fx = await prepareLongNameFixture(page, seededCredentials);
      mates = await joinLongNameToDeskFixture(page, seededCredentials, fx);
    } finally {
      await page.close();
    }
  });
  test.afterAll(async () => {
    await stopServer();
  });

  async function sweep(
    page: Page,
    role: string,
    screens: { label: string; path: string; ready: (page: Page) => Locator }[],
  ) {
    const obs = collectObservability(page);
    for (const theme of ["light", "dark"] as const) {
      await page.emulateMedia({ colorScheme: theme });
      for (const width of widths) {
        // Each pass loads the page AT its viewport: the phone drawer slides off canvas
        // with a transition, so a resized page would be measured mid-animation.
        await page.setViewportSize({ width, height: width <= 640 ? 844 : 900 });
        for (const screen of screens) {
          await page.goto(base() + screen.path);
          await expect(screen.ready(page).first()).toBeVisible();
          await assertCanonicalScreen(page, {
            viewport: width,
            label: `${screen.label} (${theme}) @ ${width}px`,
            url: page.url(),
            role,
            consoleErrors: obs.consoleErrors,
            pageErrors: obs.pageErrors,
            failedRequests: obs.failedRequests,
            failedResponses: obs.failedResponses,
          });
        }
      }
    }
  }

  test("the agent's My work and ticket", async ({ page }) => {
    await loginAs(page, fx.agent.email, fx.agent.password);
    await sweep(page, "agent", [
      {
        label: "My work",
        path: "/tickets",
        ready: (p) => p.getByRole("heading", { name: "Assigned to teammates · 1", exact: true }),
      },
      {
        label: "assigned ticket",
        path: `/tickets/${fx.assignedId}`,
        ready: (p) => p.locator("#ticket-detail"),
      },
      {
        label: "a teammate's ticket",
        path: `/tickets/${mates.teammateTicketId}`,
        ready: (p) => p.locator(".detail-actions").getByRole("button", { name: "Reassign to me" }),
      },
    ]);
  });

  test("My work's sections are cards below 1100px, teammates below 1200px, and tables from there", async ({
    page,
  }) => {
    // Issue #544 turned My work into cards below 1100px; issue #543 added Assigned to
    // teammates, whose Assignee column the card must carry too. The long name sees all three
    // sections populated: two tickets assigned, two to claim, Bruno's with a teammate.
    // 1100px is the first table width, where the sections take their tight columns; the
    // teammates table, one column wider, starts at 1200px with a Ticket column of 260px.
    await loginAs(page, fx.agent.email, fx.agent.password);
    for (const width of [...widths, 1100, 1199, 1200]) {
      await page.setViewportSize({ width, height: width <= 640 ? 844 : 900 });
      await page.goto(base() + "/tickets");
      await expect(page.locator("#agent-ticket-list h2.agent-queue-title")).toHaveText([
        "Assigned to me · 2",
        "Available to claim · 2",
        "Assigned to teammates · 1",
      ]);
      await assertNoHorizontalOverflow(page, width);
      for (const [table, firstTable] of [
        ["table.agent-table:not(.agent-table-claimable):not(.agent-table-teammates)", 1100],
        ["table.agent-table-claimable", 1100],
        ["table.agent-table-teammates", 1200],
      ] as const) {
        const cards = width < firstTable;
        const fit = await page
          .locator(table)
          .first()
          .evaluate((el) => {
            const shell = el.closest(".queue-shell") as HTMLElement;
            const row = el.querySelector("tbody tr.queue-row") as HTMLElement;
            const rowBox = row.getBoundingClientRect();
            const cells = [...row.querySelectorAll("td")].map((td) => {
              const box = td.getBoundingClientRect();
              return {
                label: td.dataset.label ?? "",
                left: box.left,
                right: box.right,
                width: box.width,
                // Content wider than its cell spills into the next column (the Desk cell's
                // ellipsis is a declared affordance, not a spill).
                spills:
                  getComputedStyle(td).textOverflow !== "ellipsis" &&
                  td.scrollWidth > td.clientWidth + 1,
              };
            });
            return {
              display: getComputedStyle(el).display,
              frame: shell.clientWidth,
              content: shell.scrollWidth,
              row: { left: rowBox.left, right: rowBox.right },
              cells,
            };
          });
        const where = `${table} @ ${width}px at ${page.url()}`;
        expect(fit.display, `cards below ${firstTable}px, a table from there: ${where}`).toBe(
          cards ? "block" : "table",
        );
        expect(fit.content, `the section fits its frame: ${where}`).toBeLessThanOrEqual(fit.frame);
        for (const cell of fit.cells) {
          if (!cell.label) continue; // the claim control has no label
          expect(cell.width, `${cell.label} is not squeezed: ${where}`).toBeGreaterThanOrEqual(
            cards ? 120 : 40,
          );
          expect(cell.right, `${cell.label} ends inside its row: ${where}`).toBeLessThanOrEqual(
            fit.row.right + 0.5,
          );
          expect(cell.spills, `${cell.label} fits its cell: ${where}`).toBe(false);
        }
        if (!cards) {
          const ticket = fit.cells.find((c) => c.label === "Ticket");
          expect(
            ticket?.width ?? 0,
            `the Ticket column is readable: ${where}`,
          ).toBeGreaterThanOrEqual(width === firstTable && firstTable === 1200 ? 260 : 100);
        }
      }
      // The teammates card carries every fact of its row, Step and Assignee included.
      const row = page
        .locator("table.agent-table-teammates tr.queue-row")
        .filter({ has: page.getByRole("link", { name: "Production server down", exact: true }) });
      await expect(row, `@ ${width}px at ${page.url()}`).toHaveCount(1);
      await expect(row.locator("td[data-label]")).toHaveCount(8);
      for (const label of ["ID", "Assignee", "Desk", "Priority", "State", "SLA", "Updated"]) {
        await expect(
          row.locator(`td[data-label="${label}"]`),
          `${label} @ ${width}px`,
        ).toBeVisible();
      }
      await expect(row.locator(".queue-requester")).toBeVisible();
      await expect(row.locator(".agent-task")).toHaveText("Step: Handle the ticket");
      await expect(row.locator(".queue-assignee")).toHaveText("BDBruno Desk");
    }
  });

  test("a teammate's long name ends in an ellipsis in Assigned to teammates", async ({ page }) => {
    // Eva, the long name's desk-mate, lists the ticket the long name claimed: the holder's
    // name ends in an ellipsis inside its column or card at every width, whole in its title.
    await page.context().clearCookies();
    await loginAsDeskAgent(page, "eva");
    for (const width of widths) {
      await page.setViewportSize({ width, height: width <= 640 ? 844 : 900 });
      await page.goto(base() + "/tickets");
      const row = page
        .locator("table.agent-table-teammates tr.queue-row")
        .filter({ has: page.getByRole("link", { name: mates.claimedTitle, exact: true }) });
      await expect(row, `@ ${width}px at ${page.url()}`).toHaveCount(1);
      const name = row.locator(".queue-assignee-name");
      await expect(name).toHaveText(longAgentName);
      await expect(name).toHaveAttribute("title", longAgentName);
      const fit = await name.evaluate((el) => {
        const cell = el.closest("td") as HTMLElement;
        const box = el.getBoundingClientRect();
        return {
          ellipsis: getComputedStyle(el).textOverflow,
          cut: el.scrollWidth > el.clientWidth,
          right: box.right,
          cellRight: cell.getBoundingClientRect().right,
        };
      });
      expect(fit.ellipsis, `the name ends in an ellipsis @ ${width}px`).toBe("ellipsis");
      if (width <= 640 || width >= 1100) {
        expect(fit.cut, `a 50-character name is cut @ ${width}px`).toBe(true);
      }
      expect(fit.right, `the name stays inside its cell @ ${width}px`).toBeLessThanOrEqual(
        fit.cellRight + 0.5,
      );
      await assertNoHorizontalOverflow(page, width);
    }
  });

  test("the staff queue's long assignee ends in an ellipsis in its cell and card", async ({
    page,
  }) => {
    // The staff queue's Assignee cell cut the 50-character name mid-letter at 1100px and up
    // (issue #544): like Assigned to teammates, the name ends in an ellipsis, whole in its title.
    await loginAsSeeded(page);
    for (const width of [...widths, 1100]) {
      await page.setViewportSize({ width, height: width <= 640 ? 844 : 900 });
      await page.goto(base() + "/tickets");
      const row = page
        .locator("#queue-results tr.queue-row")
        .filter({ has: page.getByRole("link", { name: fx.assignedTitle, exact: true }) });
      await expect(row, `@ ${width}px at ${page.url()}`).toHaveCount(1);
      const name = row.locator(".queue-assignee-name");
      await expect(name).toHaveText(longAgentName);
      await expect(name).toHaveAttribute("title", longAgentName);
      const fit = await name.evaluate((el) => {
        const holder = el.closest(".queue-assignee") as HTMLElement;
        const cell = el.closest("td") as HTMLElement;
        return {
          ellipsis: getComputedStyle(el).textOverflow,
          // The holder clips nothing itself: the name shrinks and ends in its ellipsis.
          clipped: holder.scrollWidth > holder.clientWidth + 1,
          right: el.getBoundingClientRect().right,
          cellRight: cell.getBoundingClientRect().right,
        };
      });
      expect(fit.ellipsis, `the name ends in an ellipsis @ ${width}px`).toBe("ellipsis");
      expect(fit.clipped, `the cell clips no letter @ ${width}px`).toBe(false);
      expect(fit.right, `the name stays inside its cell @ ${width}px`).toBeLessThanOrEqual(
        fit.cellRight + 0.5,
      );
      await assertNoHorizontalOverflow(page, width);
    }
  });

  test("a teammate's header at 390px is Reassign to me and Follow side by side", async ({
    page,
  }) => {
    // Issue #544's two-column header grid covers issue #543's teammate tier: two equal
    // 44px buttons on one row, in DOM order, inside the viewport.
    await loginAs(page, fx.agent.email, fx.agent.password);
    await page.setViewportSize({ width: 390, height: 844 });
    await page.goto(base() + `/tickets/${mates.teammateTicketId}`);
    const actions = page.locator("#ticket-detail .detail-actions");
    await expect(actions.getByRole("button")).toHaveText(["Reassign to me", "Follow"]);
    const boxes = await actions.getByRole("button").evaluateAll((buttons) =>
      buttons.map((b) => {
        const r = b.getBoundingClientRect();
        return { left: r.left, right: r.right, top: r.top, width: r.width, height: r.height };
      }),
    );
    const [reassign, follow] = boxes;
    expect(Math.abs(reassign.top - follow.top), "side by side on one row").toBeLessThanOrEqual(1);
    expect(follow.left, "Follow after Reassign to me").toBeGreaterThan(reassign.right);
    expect(Math.abs(reassign.width - follow.width), "equal widths").toBeLessThanOrEqual(1);
    for (const box of boxes) {
      expect(box.height, "44px tall").toBeGreaterThanOrEqual(44);
      expect(box.height, "44px tall").toBeLessThanOrEqual(45);
      expect(box.right, "inside the viewport").toBeLessThanOrEqual(390);
    }
    await assertNoHorizontalOverflow(page, 390);
  });

  test("the staff queue and the details the name reaches", async ({ page }) => {
    await loginAsSeeded(page);
    await sweep(page, "root", [
      {
        label: "staff queue",
        path: "/tickets",
        ready: (p) => p.getByRole("link", { name: fx.assignedTitle, exact: true }),
      },
      {
        label: "assigned to the long name",
        path: `/tickets/${fx.assignedId}`,
        ready: (p) => p.locator("#ticket-detail"),
      },
      {
        label: "opened by the long name",
        path: `/tickets/${fx.requestedId}`,
        ready: (p) =>
          p.locator("#ticket-detail .detail-meta-requester").filter({ hasText: longAgentName }),
      },
    ]);
  });

  test("the assignee picker cuts the name inside Properties and the list shows all of it", async ({
    page,
  }) => {
    await loginAsSeeded(page);
    for (const width of widths) {
      await page.setViewportSize({ width, height: width <= 640 ? 844 : 900 });
      await page.goto(base() + `/tickets/${fx.assignedId}`);
      const properties = page.locator("#detail-properties");
      if (!(await properties.evaluate((el) => (el as HTMLDetailsElement).open))) {
        await properties.locator("summary").click();
      }
      const button = page.locator("#assign-user");
      await expect(button, `@ ${width}px`).toHaveAttribute("title", longAgentName);
      const fit = await button.evaluate((el) => {
        const name = el.querySelector(".listbox-current") as HTMLElement;
        const panel = el.closest(".detail-properties") as HTMLElement;
        return {
          ellipsis: getComputedStyle(name).textOverflow,
          cut: name.scrollWidth > name.clientWidth,
          right: el.getBoundingClientRect().right,
          panelRight: panel.getBoundingClientRect().right,
        };
      });
      expect(fit.ellipsis, `the name ends in an ellipsis @ ${width}px`).toBe("ellipsis");
      expect(fit.cut, `a 50-character name is cut @ ${width}px`).toBe(true);
      expect(fit.right, `the picker stays inside Properties @ ${width}px`).toBeLessThanOrEqual(
        fit.panelRight,
      );
      await button.click();
      const option = page
        .locator("#assign-user-options .listbox-option-label")
        .filter({ hasText: longAgentName });
      await expect(option).toHaveText(longAgentName);
      const whole = await option.evaluate(
        (el) =>
          el.scrollWidth <= el.clientWidth && getComputedStyle(el).textOverflow !== "ellipsis",
      );
      expect(whole, `the open list shows the whole name @ ${width}px`).toBe(true);
      await page.keyboard.press("Escape");
    }
  });
});

test.describe("Structural — desk teammate screens (issue #543)", () => {
  /**
   * An agent's My work with its third section, and the teammate tier of the
   * ticket detail (the ownership notice and its "Reassign to me"), at 390px and
   * 1280px in both themes: nothing clipped, no horizontal scroll, the tokens,
   * and zero console or network errors.
   */
  test("teammate My work and ticket detail at 390px and 1280px in both themes", async ({
    page,
  }) => {
    await startServer({ seed: true });
    try {
      seedDeskFixture();
      await loginAsSeeded(page);
      const id = await fixtureTicketId(page, deskFixture.claimed);
      await page.context().clearCookies();
      await loginAsDeskAgent(page, "eva");
      const obs = collectObservability(page);
      const screens = [
        {
          path: "/tickets",
          ready: () =>
            expect(page.locator("#teammates-tickets-title")).toHaveText(
              "Assigned to teammates · 1",
            ),
        },
        {
          path: `/tickets/${id}`,
          ready: () =>
            expect(
              page.locator(".detail-actions").getByRole("button", { name: "Reassign to me" }),
            ).toBeVisible(),
        },
      ];
      for (const theme of ["light", "dark"] as const) {
        await page.emulateMedia({ colorScheme: theme });
        for (const viewport of [390, 1280] as const) {
          await page.setViewportSize({ width: viewport, height: viewport === 390 ? 844 : 800 });
          for (const screen of screens) {
            await page.goto(base() + screen.path);
            await screen.ready();
            await assertCanonicalScreen(page, {
              viewport,
              label: `agent teammate ${screen.path} (${theme}) @ ${viewport}px`,
              url: page.url(),
              role: "agent",
              consoleErrors: obs.consoleErrors,
              pageErrors: obs.pageErrors,
              failedRequests: obs.failedRequests,
              failedResponses: obs.failedResponses,
            });
          }
        }
      }
    } finally {
      await stopServer();
    }
  });
});
