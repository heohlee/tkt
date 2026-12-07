/**
 * Role-scoped behavior: minimal matrix with real actors root, admin, agent, user.
 *
 * - root via bootstrap (first-run setup on empty base)
 * - admin with one allowed administrative action (create a category)
 * - agent with one allowed operative action (create ticket) AND admin access forbidden (browser-visible)
 * - user with one allowed action (create ticket), internal controls hidden, admin access forbidden
 *
 * Exhaustive HTTP codes and full matrix remain covered by Go tests (handlers_admin_test, etc.).
 */

import { test, expect } from "@playwright/test";
import { startServer, stopServer, activeServer } from "../server-lifecycle.js";
import { assertCanonicalScreen, collectObservability } from "./helpers/layout.js";
import { assertHtmxSwap } from "./helpers/htmx.js";
import { applyAssignee, pickerButton, transitionTo } from "./helpers/ticket.js";
import { logout, seededCredentials, setSLAEnabled } from "./helpers/auth.js";
import {
  catalogCategoryRow,
  chooseCreationPriority,
  createCategoryViaUi,
  createTicketViaUi,
  pickCreationCategory,
} from "./helpers/navigation.js";
import { waitForExactPost } from "./helpers/network.js";
import { deskFixture, loginAsDeskAgent, seedDeskFixture } from "./helpers/desk.js";

function baseURL(): string {
  if (!activeServer) throw new Error("server not started");
  return activeServer.baseURL;
}

async function login(page: import("@playwright/test").Page, email: string, password: string) {
  await page.goto(baseURL() + "/login");
  await page.getByLabel(/email/i).fill(email);
  await page.getByLabel(/password/i).fill(password);
  await page.getByRole("button", { name: /log in|sign in/i }).click();
  await expect(page).toHaveURL(/\/tickets/);
}

async function createUserAndSetRole(
  page: import("@playwright/test").Page,
  opts: { name: string; email: string; password: string; role?: "user" | "agent" | "admin" },
) {
  await page.goto(baseURL() + "/users/new");
  await page.getByLabel(/^name$/i).fill(opts.name);
  await page.getByLabel(/^email$/i).fill(opts.email);
  await page.getByLabel(/^password$/i).fill(opts.password);
  await page.getByRole("button", { name: /create user/i }).click();
  await expect(page).toHaveURL(/\/users/);
  await expect(page.getByText(opts.name)).toBeVisible();
  if (opts.role && opts.role !== "user") {
    const row = page
      .locator("tr[data-user-name]")
      .filter({ has: page.getByText(opts.name, { exact: true }) });
    await expect(row).toHaveCount(1);
    const editLink = row.locator('a[href*="/users/"][href*="/edit"]').first();
    let href = await editLink.getAttribute("href");
    if (!href) throw new Error("edit href missing for " + opts.name);
    href = href.split("?")[0];
    await page.goto(baseURL() + href);
    await expect(page.getByRole("heading", { name: /edit user/i })).toBeVisible();
    const roleSelect = page.locator('select[name="role"]');
    await expect(roleSelect).toBeVisible();
    await roleSelect.selectOption(opts.role);
    const userID = new URL(href, page.url()).pathname.match(/^\/users\/(\d+)\/edit$/)?.[1];
    if (!userID) throw new Error(`Could not resolve exact user ID from ${href} at ${page.url()}`);
    await assertHtmxSwap(
      page,
      async () => {
        await page.getByRole("button", { name: /save changes/i }).click();
      },
      {
        endpoint: `/users/${userID}/edit`,
        method: "POST",
        expectedStatus: 200,
        hxTarget: "#users-root",
        expectedUrl: /\/users$/,
      },
    );
    const savedRow = page.locator(`tr[data-user-name="${opts.name}"]`);
    await expect(savedRow).toHaveCount(1);
    await expect(savedRow).toContainText(opts.role === "admin" ? "Admin" : "Agent");
  }
  return opts.email;
}

test.describe("Role — root via bootstrap (empty base)", () => {
  test.beforeAll(async () => {
    await startServer({ seed: false });
  });
  test.afterAll(async () => {
    await stopServer();
  });

  test("first user is root and can access admin screens", async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    const obs = collectObservability(page);
    await page.goto(baseURL() + "/setup");
    await expect(page.getByRole("heading", { name: /set up tkt/i })).toBeVisible();
    const email = "root-bootstrap@example.com";
    await page.getByLabel(/name/i).fill("Root Bootstrap");
    await page.getByLabel(/email/i).fill(email);
    await page.getByLabel(/password/i).fill("SuperSecret42!");
    await page.getByRole("button", { name: /create account/i }).click();
    await expect(page).toHaveURL(/\/login/);
    await login(page, email, "SuperSecret42!");
    for (const path of ["/users", "/desks", "/categories", "/settings"]) {
      await page.goto(baseURL() + path);
      await expect(page).not.toHaveURL(/\/login/);
      await expect(page.locator("body")).not.toContainText(/forbidden|not allowed/i);
      await expect(page.locator("h1").first()).toBeVisible();
    }
    await assertCanonicalScreen(page, {
      viewport: 1280,
      label: "root bootstrap admin access",
      url: page.url(),
      role: "root",
      consoleErrors: obs.consoleErrors,
      pageErrors: obs.pageErrors,
      failedRequests: obs.failedRequests,
      failedResponses: obs.failedResponses,
    });
  });
});

test.describe("Role — minimal matrix admin / agent / user (seeded)", () => {
  test.beforeAll(async () => {
    await startServer({ seed: true });
  });
  test.afterAll(async () => {
    await stopServer();
  });

  test("admin / agent / user minimal matrix (browser-visible)", async ({ page }) => {
    test.setTimeout(90000);
    await page.setViewportSize({ width: 1280, height: 800 });
    const obs = collectObservability(page);
    await login(page, seededCredentials.email, seededCredentials.password);
    const adminEmail = await createUserAndSetRole(page, {
      name: "Admin Adam",
      email: `admin-${Date.now().toString(36).slice(2, 8)}@example.com`,
      password: "Secret123!42",
      role: "admin",
    });
    const agentEmail = await createUserAndSetRole(page, {
      name: "Agent Ava",
      email: `agent-${Date.now().toString(36).slice(2, 8)}@example.com`,
      password: "Secret123!42",
      role: "agent",
    });
    const userEmail = await createUserAndSetRole(page, {
      name: "User Uma",
      email: `user-${Date.now().toString(36).slice(2, 8)}@example.com`,
      password: "Secret123!42",
      role: "user",
    });
    const assignedTitle = "Assigned queue ticket " + Date.now().toString(36).slice(2, 8);
    const assignedID = await createTicketViaUi(page, {
      title: assignedTitle,
      category: "General",
      priority: "low",
    });
    await page.goto(baseURL() + `/tickets/${assignedID}`);
    await expect(pickerButton(page, "assign-user")).toBeVisible();
    await assertHtmxSwap(
      page,
      async () => {
        await applyAssignee(page, "Agent Ava");
      },
      {
        endpoint: `/tickets/${assignedID}/assign`,
        method: "POST",
        expectedStatus: 200,
        hxTarget: "#ticket-detail",
      },
    );

    // Admin: one allowed admin action — create a category
    await logout(page);
    await login(page, adminEmail, "Secret123!42");
    const catName = "AdminCat " + Date.now().toString(36).slice(2, 8);
    await createCategoryViaUi(page, catName);
    // The Catalog renders one tree row per category (issue #387).
    await expect(catalogCategoryRow(page, catName)).toBeVisible();

    // Agent: one allowed operative action — create a ticket (no error, even though not in agent's own list)
    await logout(page);
    await login(page, agentEmail, "Secret123!42");
    await expect(page.getByRole("heading", { name: "My work", exact: true })).toBeVisible();
    const agentQueue = page.locator("#agent-ticket-list");
    await expect(agentQueue.getByRole("link", { name: assignedTitle, exact: true })).toBeVisible();
    await expect(
      page.getByRole("heading", { name: "Assigned to me · 1", exact: true }),
    ).toBeVisible();
    await expect(page.getByRole("heading", { name: /Available to claim/ })).toBeVisible();
    await expect(agentQueue.getByRole("button", { name: "Claim ticket", exact: true })).toHaveCount(
      0,
    );
    // Issue #410, S2/S6: the page summary carries the live counts and the
    // assigned queue is the triage table, one row per ticket.
    await expect(page.locator("#tickets-screen .page-subtitle")).toHaveText(
      "1 open · 0 available · 0 with teammates",
    );
    const assignedTable = agentQueue.locator("table.agent-table").first();
    await expect(assignedTable.locator("thead th")).toHaveCount(7);
    const assignedRow = assignedTable.locator("tr.queue-row").first();
    await expect(assignedRow).toHaveAttribute("data-href", new RegExp(`^/tickets/${assignedID}$`));
    await expect(assignedRow.locator("a.queue-title")).toHaveText(assignedTitle);
    await expect(assignedRow.locator(".queue-requester")).toHaveCSS("color", "rgba(0, 0, 0, 0.62)");
    const assignedTime = assignedRow.locator("time.card-timestamp");
    await expect(assignedTime).toHaveAttribute("title", /\d{2}:\d{2} · \d{2}-\d{2}-\d{4}/);
    // The exact instant stays reachable from the keyboard and named for
    // screen readers, as on the cards the table replaced.
    await expect(assignedTime).toHaveAttribute("tabindex", "0");
    await expect(assignedTime).toHaveAttribute("aria-label", /\d{2}:\d{2} · \d{2}-\d{2}-\d{4}/);
    await assignedTime.focus();
    await expect(assignedTime).toBeFocused();
    // The whole row opens its ticket without swallowing the title link.
    await assignedRow.locator("td.agent-desk").click();
    await expect(page).toHaveURL(new RegExp(`/tickets/${assignedID}$`));
    await page.goBack();
    await expect(agentQueue.getByRole("link", { name: assignedTitle, exact: true })).toBeVisible();
    // Under 640px the rows become cards and the page never scrolls sideways.
    await page.setViewportSize({ width: 390, height: 844 });
    await expect(assignedRow).toHaveCSS("display", "block");
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(
      390,
    );
    // Issue #410, S7: the cards hold their ladder in the dark theme too.
    await page.emulateMedia({ colorScheme: "dark" });
    await expect(assignedRow.locator(".queue-requester")).toHaveCSS(
      "color",
      "rgba(255, 255, 255, 0.66)",
    );
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(
      390,
    );
    await page.emulateMedia({ colorScheme: "light" });
    await page.setViewportSize({ width: 1280, height: 800 });
    await expect(assignedRow).toHaveCSS("display", "table-row");
    // Issue #410, S4: finished work leaves the open queue and collapses into
    // its own disclosure, with its own count and its own cursor.
    await page.goto(baseURL() + `/tickets/${assignedID}`);
    await transitionTo(page, "in_progress");
    await transitionTo(page, "resolved");
    await page.goto(baseURL() + "/tickets");
    await expect(
      page.getByRole("heading", { name: "Assigned to me · 0", exact: true }),
    ).toBeVisible();
    await expect(page.locator("#tickets-screen .page-subtitle")).toHaveText(
      "0 open · 0 available · 0 with teammates",
    );
    const doneFold = page.locator("details.agent-fold");
    await expect(doneFold.locator("summary")).toHaveText("Resolved and closed · 1");
    expect(await doneFold.evaluate((node) => (node as HTMLDetailsElement).open)).toBe(false);
    await expect(doneFold.getByRole("link", { name: assignedTitle, exact: true })).toBeHidden();
    await doneFold.locator("summary").click();
    await expect(doneFold.getByRole("link", { name: assignedTitle, exact: true })).toBeVisible();
    // A folded row opens its ticket from anywhere on the row, like every other
    // queue row: the disclosure around it must not swallow the click.
    await doneFold.locator("tr.queue-row td.agent-desk").first().click();
    await expect(page).toHaveURL(new RegExp(`/tickets/${assignedID}$`));
    await page.goBack();
    const agentTicket = "Agent ticket " + Date.now().toString(36).slice(2, 8);
    await page.goto(baseURL() + "/tickets/new");
    await pickCreationCategory(page, "General");
    await page.getByLabel(/title/i).fill(agentTicket);
    await page.getByLabel(/description/i).fill("agent probe");
    await chooseCreationPriority(page, "low");
    await page.getByRole("button", { name: /create ticket/i }).click();
    await expect(page).toHaveURL(/\/tickets/);
    await expect(page.locator(".error-banner")).toHaveCount(0);
    // Agent admin access forbidden — browser navigation shows error
    for (const path of ["/users", "/categories", "/desks", "/settings"]) {
      await page.goto(baseURL() + path);
      await expect(page.locator("body")).toContainText(/forbidden|not allowed/i, {
        timeout: 10000,
      });
      expect(page.url()).toContain(path);
    }
    // Clear session before user (403 page has no logout)
    await page.context().clearCookies();
    await page.goto(baseURL() + "/login");
    await expect(page.getByRole("heading", { name: /sign in to tkt/i })).toBeVisible();

    // User: one allowed action — create a ticket, internal controls hidden, admin forbidden
    await login(page, userEmail, "Secret123!42");
    const userTicket = "User ticket " + Date.now().toString(36).slice(2, 8);
    const userTicketId = await createTicketViaUi(page, {
      title: userTicket,
      category: "General",
      priority: "low",
    });
    await expect(page.getByText(userTicket)).toBeVisible();
    const listScreen = page.locator("#tickets-screen");
    // The page title stays outside #tickets-screen: the metrics summary sits
    // between them and is never part of an HX list swap. Only the swapped region
    // carries the live count, so the subtitle is what must track the fragment.
    // Issue #411 removed the card grid: the header counts the OPEN work and the
    // rows are one full-width hairline list.
    await expect(page.getByRole("heading", { name: "My tickets" })).toBeVisible();
    await expect(listScreen.locator(".page-subtitle")).toHaveText("1 open ticket");
    const openSection = listScreen
      .locator(".req-section")
      .filter({ has: page.locator("#open-tickets-title") });
    await expect(openSection.locator("#open-tickets-title")).toHaveText("Open · 1");
    const userRow = openSection
      .locator("li.req")
      .filter({ has: page.getByText(userTicket, { exact: true }) });
    await expect(userRow).toHaveCount(1);
    // Issue #542: one state vocabulary for every role — the requester reads
    // "New", exactly as staff do.
    await expect(userRow.locator(".badge.new")).toHaveText("New");
    await expect(userRow.locator(".req-meta")).toContainText("TKT-");
    await expect(userRow.locator(".req-meta")).toContainText("Updated");
    await expect(userRow.locator(".req-meta")).toHaveCSS("color", "rgba(0, 0, 0, 0.62)");
    // The exact instant stays reachable from the keyboard and named for
    // screen readers, as on the cards the list replaced.
    const userTime = userRow.locator("time.card-timestamp");
    await expect(userTime).toHaveAttribute("tabindex", "0");
    await expect(userTime).toHaveAttribute("aria-label", /\d{2}:\d{2} · \d{2}-\d{2}-\d{4}/);
    await userTime.focus();
    await expect(userTime).toBeFocused();
    await expect(userRow.locator(".req-title")).toHaveAttribute("href", `/tickets/${userTicketId}`);
    // The duplicated "View request" link is gone and the row itself is the
    // target; no queue table, no Needs-your-action section, no closed
    // disclosure for a brand-new open ticket.
    await expect(listScreen.getByRole("link", { name: "View request" })).toHaveCount(0);
    await expect(listScreen.locator("table")).toHaveCount(0);
    await expect(listScreen.locator(".req-waiting-list")).toHaveCount(0);
    await expect(listScreen.locator(".req-fold")).toHaveCount(0);
    // The row folds to one column on a phone and keeps two tracks above it.
    const reqColumnCount = () =>
      listScreen
        .locator(".req-list")
        .first()
        .locator(".req")
        .first()
        .evaluate((el) => getComputedStyle(el).gridTemplateColumns.split(" ").length);
    await page.setViewportSize({ width: 800, height: 900 });
    expect(await reqColumnCount()).toBe(2);
    await page.setViewportSize({ width: 390, height: 800 });
    expect(await reqColumnCount()).toBe(1);
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(
      390,
    );
    await page.setViewportSize({ width: 1280, height: 800 });
    expect(await reqColumnCount()).toBe(2);
    // A plain click anywhere on the row (never on its own link) opens the
    // ticket: the click target here is the meta line, not the title.
    const rowHref = await userRow.locator(".req-title").getAttribute("href");
    await userRow.locator(".req-meta").click();
    await expect(page).toHaveURL(new RegExp(`${rowHref}$`));
    await expect(page.locator("#ticket-detail")).toBeVisible();
    await page.goto(baseURL() + `/tickets/${userTicketId}`);
    await expect(page.locator("#ticket-detail")).toBeVisible();
    await expect(page.getByLabel("Internal comment")).toHaveCount(0);
    await expect(page.getByLabel(/comment body/i)).toBeVisible();
    // #263: a requester is not offered mutation controls the server will
    // reject. No priority form, no assign form, no transition form; the
    // read-only property values stay visible instead.
    const requesterDetail = page.locator("#ticket-detail");
    for (const selector of [
      "#ticket-priority",
      "#assign-user",
      ".detail-actions form.detail-action",
      "[data-transition-open]",
    ]) {
      await expect(requesterDetail.locator(selector)).toHaveCount(0);
    }
    await expect(requesterDetail.locator("#ticket-priority-value")).toHaveText("Low");
    await expect(requesterDetail.locator("#assign-user-value")).toHaveText("Unassigned");
    for (const path of ["/users", "/desks", "/categories", "/settings"]) {
      await page.goto(baseURL() + path);
      await expect(page.locator("body")).toContainText(/forbidden|not allowed/i, {
        timeout: 10000,
      });
    }

    // Filter expected 403 console errors from intentional forbidden navigations
    const filteredConsole = obs.consoleErrors.filter((m) => !m.includes("403"));
    await assertCanonicalScreen(page, {
      viewport: 1280,
      label: "roles admin/agent/user matrix",
      url: page.url(),
      role: "matrix",
      consoleErrors: filteredConsole,
      pageErrors: obs.pageErrors,
      failedRequests: obs.failedRequests,
      failedResponses: obs.failedResponses,
    });
  });

  test("user cannot see internal comment checkbox but can add public comment", async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    const obs = collectObservability(page);
    // Use the seeded root to create a fresh user for this isolated test
    await login(page, seededCredentials.email, seededCredentials.password);
    const uEmail = `user2-${Date.now().toString(36).slice(2, 8)}@example.com`;
    await createUserAndSetRole(page, {
      name: "User Two",
      email: uEmail,
      password: "Secret123!42",
      role: "user",
    });
    await logout(page);
    await login(page, uEmail, "Secret123!42");
    const title = "User public comment " + Date.now().toString(36).slice(2, 8);
    const id = await createTicketViaUi(page, { title, category: "General", priority: "low" });
    await page.goto(baseURL() + `/tickets/${id}`);
    await expect(page.locator("#ticket-detail")).toBeVisible();
    await expect(page.getByLabel("Internal comment")).toHaveCount(0);
    const comment = "User public " + Date.now().toString(36).slice(2, 6);
    await page.getByLabel(/comment body/i).fill(comment);
    const commentResponsePromise = waitForExactPost(page, `/tickets/${id}/comments`);
    await Promise.all([
      commentResponsePromise,
      page.getByRole("button", { name: "Reply", exact: true }).click(),
    ]);
    const commentResponse = await commentResponsePromise;
    expect(commentResponse.status()).toBe(303);
    expect(new URL(page.url()).pathname).toBe(`/tickets/${id}`);
    await expect(page.locator("#timeline")).toContainText(comment);
    await assertCanonicalScreen(page, {
      viewport: 1280,
      label: "roles user public comment",
      url: page.url(),
      role: "user",
      consoleErrors: obs.consoleErrors,
      pageErrors: obs.pageErrors,
      failedRequests: obs.failedRequests,
      failedResponses: obs.failedResponses,
    });
  });

  test("requester forbidden mutation maps to the permission message, not the retry copy", async ({
    page,
  }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    // Admin creates a fresh requester, who then creates their own ticket.
    await login(page, seededCredentials.email, seededCredentials.password);
    const uEmail = `forbidden-${Date.now().toString(36).slice(2, 8)}@example.com`;
    await createUserAndSetRole(page, {
      name: "Forbidden Fiona",
      email: uEmail,
      password: "Secret123!42",
      role: "user",
    });
    await logout(page);
    await login(page, uEmail, "Secret123!42");
    const title = "Forbidden probe " + Date.now().toString(36).slice(2, 8);
    const id = await createTicketViaUi(page, { title, category: "General", priority: "low" });
    await page.goto(baseURL() + `/tickets/${id}`);
    await expect(page.locator("#ticket-detail")).toBeVisible();

    // #263 deliberately removed the requester's transition affordance, so the
    // endpoint is only reachable through an injected probe. This is honest:
    // the layer under test is save-feedback.js's 403 branch, not a user
    // journey, and the 403 it triggers is real, through the real htmx pipeline.
    await page.evaluate((ticketID) => {
      const probe = document.createElement("button");
      probe.type = "button";
      probe.id = "forbidden-transition-probe";
      probe.textContent = "probe";
      probe.setAttribute("hx-post", `/tickets/${ticketID}/transition`);
      probe.setAttribute("hx-target", "#ticket-detail");
      probe.setAttribute("hx-swap", "outerHTML");
      probe.setAttribute("hx-vals", JSON.stringify({ to: "in_progress" }));
      document.body.appendChild(probe);
      (window as unknown as { htmx: { process: (el: Element) => void } }).htmx.process(probe);
    }, id);
    await page.locator("#forbidden-transition-probe").click();

    // The 403 maps to the permission copy, announced as an assertive alert.
    // The generic retry copy must not appear at all.
    const feedback = page.locator("#save-feedback");
    await expect(feedback.locator(".save-feedback-message")).toHaveText(
      "You do not have permission to make that change.",
    );
    await expect(feedback).toHaveAttribute("role", "alert");
    await expect(feedback).toHaveAttribute("aria-live", "assertive");
    await expect(feedback).not.toContainText("Unable to save changes. Please try again.");
  });
});

/**
 * Requester SLA blindness (issue #211, PR 4).
 *
 * A `user`-role requester must not see SLA anywhere, even on a ticket whose
 * commitment was frozen while SLA was enabled. The journey enables SLA, has
 * the requester create a committed ticket, proves both requester screens are
 * SLA-blind while still rendering their own content, and then proves the SAME
 * ticket DOES show the SLA section to staff — so the absence is role-based,
 * not an empty fixture.
 */
test.describe("Role — requester SLA blindness (seeded)", () => {
  test.beforeAll(async () => {
    await startServer({ seed: true });
  });
  test.afterAll(async () => {
    await stopServer();
  });
  test.afterEach(async ({ page }) => {
    await page.context().clearCookies();
    await login(page, seededCredentials.email, seededCredentials.password);
    await setSLAEnabled(page, false);
  });

  test("a user-role requester sees no SLA in the list or on the detail page", async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    const obs = collectObservability(page);
    await login(page, seededCredentials.email, seededCredentials.password);
    await setSLAEnabled(page, true);
    const userEmail = await createUserAndSetRole(page, {
      name: "Uma Requester",
      email: `requester-${Date.now().toString(36).slice(2, 8)}@example.com`,
      password: "Secret123!42",
      role: "user",
    });

    await page.context().clearCookies();
    await login(page, userEmail, "Secret123!42");
    // The fixture name and title deliberately avoid the literal "SLA" so the
    // absence assertions below cannot be satisfied by the fixture's own text.
    const title = "Requester probe " + Date.now().toString(36).slice(2, 8);
    const ticketID = await createTicketViaUi(page, {
      title,
      category: "General",
      priority: "high",
    });

    // Requester list: the full-width rows of issue #411, no SLA column and no
    // SLA badge.
    await expect(page.getByRole("heading", { name: "My tickets", exact: true })).toBeVisible();
    const listScreen = page.locator("#tickets-screen");
    const card = listScreen
      .locator("li.req")
      .filter({ has: page.getByText(title, { exact: true }) });
    await expect(card).toHaveCount(1);
    await expect(card.locator(".badge.new")).toHaveText("New");
    await expect(listScreen.locator("table")).toHaveCount(0);
    await expect(page.getByRole("columnheader", { name: "SLA", exact: true })).toHaveCount(0);
    await expect(listScreen).not.toContainText("SLA");
    await expect(
      listScreen.locator(".sla-dot.on_track, .sla-dot.at_risk, .sla-dot.breached, .sla-dot.met"),
    ).toHaveCount(0);

    // Requester detail: its own content renders, the SLA section does not.
    await page.goto(baseURL() + `/tickets/${ticketID}`);
    await expect(page.locator("#ticket-detail")).toBeVisible();
    await expect(page.getByText("Properties").first()).toBeVisible();
    await expect(page.getByText("Requester", { exact: true })).toBeVisible();
    await expect(page.locator("#ticket-category-value")).toContainText("General");
    await expect(page.locator("#timeline")).toBeVisible();
    await expect(page.locator("#ticket-detail")).not.toContainText("SLA");
    await expect(
      page.locator("#ticket-detail .prop-heading").filter({ hasText: /^SLA/ }),
    ).toHaveCount(0);
    await expect(
      page.locator(
        "#ticket-detail .sla-dot.on_track, #ticket-detail .sla-dot.at_risk, #ticket-detail .sla-dot.breached, #ticket-detail .sla-dot.met",
      ),
    ).toHaveCount(0);

    // Requester vocabulary (issues #334, #542): the detail carries the same
    // state label as the list and as staff ("New"), names the requester's own
    // list in the back link, and shows no support-internal blocker in the Steps
    // area.
    await expect(page.locator("#ticket-detail .detail-state .badge.new")).toHaveText("New");
    await expect(page.locator("#ticket-detail .detail-head .meta-row > a").first()).toHaveText(
      "← My tickets",
    );
    await expect(page.locator("#ticket-detail")).not.toContainText("Nobody is assigned yet.");
    await expect(
      page.locator(
        "#ticket-detail .workflow-checklist-meta-nobody, #ticket-detail .workflow-checklist-blocked",
      ),
    ).toHaveCount(0);

    // Non-vacuity control: the SAME ticket carries the frozen commitment and
    // the staff detail page shows it.
    await page.context().clearCookies();
    await login(page, seededCredentials.email, seededCredentials.password);
    await page.goto(baseURL() + `/tickets/${ticketID}`);
    await expect(
      page.locator("#ticket-detail .prop-heading").filter({ hasText: /^SLA/ }),
    ).toHaveCount(1);
    // on_track renders no badge by decision, so the countdown hooks are what
    // prove the staff page really shows the section the requester cannot see.
    await expect(page.locator("#ticket-detail [data-sla-countdown]")).toHaveCount(2);

    await assertCanonicalScreen(page, {
      viewport: 1280,
      label: "requester SLA blindness control view",
      url: page.url(),
      role: "root",
      consoleErrors: obs.consoleErrors,
      pageErrors: obs.pageErrors,
      failedRequests: obs.failedRequests,
      failedResponses: obs.failedResponses,
    });
  });
});

test.describe("Role — desk teammates (issue #543)", () => {
  test.beforeAll(async () => {
    await startServer({ seed: true });
    seedDeskFixture();
  });
  test.afterAll(async () => {
    await stopServer();
  });

  /**
   * Two agents of the Front Desk and one of Networks. Eva opens the ticket her
   * teammate Bruno holds from her own My work; Hugo, of another desk, can reach
   * it by no path: not in his list, not by its address. The exhaustive actor ×
   * action matrix is the Go policy table (desk_visibility_test.go).
   */
  test("a desk member views a teammate's ticket; an agent of another desk does not", async ({
    page,
    browser,
  }) => {
    await loginAsDeskAgent(page, "eva");
    await page.goto(baseURL() + "/tickets");
    const row = page
      .locator("table.agent-table-teammates tr.queue-row")
      .filter({ hasText: deskFixture.claimed });
    await expect(row).toHaveCount(1);
    const href = await row.locator("a.queue-title").getAttribute("href");
    const id = href?.match(/^\/tickets\/(\d+)$/)?.[1];
    if (!id) throw new Error(`no ticket link for "${deskFixture.claimed}" at ${page.url()}`);
    await row.locator("a.queue-title").click();
    await expect(page).toHaveURL(new RegExp(`/tickets/${id}$`));
    await expect(page.locator("#ticket-detail h1")).toHaveText(deskFixture.claimed);
    await expect(page.locator("#ticket-detail #assign-user-value")).toHaveText(
      deskFixture.bruno.name,
    );

    const hugoContext = await browser.newContext();
    const hugo = await hugoContext.newPage();
    await loginAsDeskAgent(hugo, "hugo");
    await hugo.goto(baseURL() + "/tickets");
    await expect(hugo.locator("#agent-ticket-list")).not.toContainText(deskFixture.claimed);
    await expect(hugo.locator("table.agent-table-teammates")).toContainText(
      "No tickets assigned to teammates.",
    );
    const response = await hugo.goto(baseURL() + `/tickets/${id}`);
    expect(response?.status()).toBe(404);
    await expect(hugo.getByRole("heading", { name: "Page not found" })).toBeVisible();
    await hugoContext.close();
  });
});
