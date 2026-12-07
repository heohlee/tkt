/**
 * Issue #122 — visible claim control, canonical winner/stale journey: two
 * authenticated agent contexts render the same claimable row; the winner
 * claim resets the queue, the stale duplicate swaps the friendly 422.
 * Asset gating and tickets.js guards: tickets_static_test.go (Go).
 */

import { test, expect, type Page } from "@playwright/test";
import { startServer, stopServer } from "../server-lifecycle.js";
import { assertHtmxSwap } from "./helpers/htmx.js";
import { base, createUserAsAdmin, loginAs, logout, seededCredentials } from "./helpers/auth.js";
import {
  createCategoryInFolder,
  createDeskViaUi,
  createTicketViaUi,
  resolveUserEditHref,
} from "./helpers/navigation.js";
import {
  addWorkflowStep,
  openWorkflowBuilder,
  saveWorkflow,
  setStepActor,
  setStepDesk,
  setStepInstructions,
  setStepStrategy,
  workflowCards,
} from "./helpers/workflow.js";

const uniq = Date.now().toString(36).slice(2, 8);
const agent = {
  name: "Claim Agent",
  email: `claim-agent-${uniq}@example.com`,
  password: "Secret123!42",
};
const deskName = `Claim desk ${uniq}`;
const categoryName = `Claim flow ${uniq}`;
const ticketTitle = `Claimable ticket ${uniq}`;

// Issue #410, S2: the claimable queue is the triage table, so a row is a
// queue-row inside the claimable table and its title is the ticket link.
const claimableRow = (page: Page, title: string) =>
  page.locator("table.agent-table-claimable tr.queue-row").filter({ hasText: title });

const assignedRow = (page: Page, title: string) =>
  page.locator("table.agent-table").first().locator("tr.queue-row").filter({ hasText: title });

const queueHeading = (page: Page, name: string) => page.getByRole("heading", { name, exact: true });

async function prepareFixtures(page: Page): Promise<void> {
  await loginAs(page, seededCredentials.email, seededCredentials.password);
  await createUserAsAdmin(page, agent);
  await page.goto(base() + "/users");
  const editHref = await resolveUserEditHref(page, agent.name);
  await page.goto(base() + editHref);
  const agentRow = page.locator(`tr[data-user-name="${agent.name}"]`);
  await page.locator('select[name="role"]').selectOption("agent");
  await page.getByRole("button", { name: /save changes/i }).click();
  await expect(page).toHaveURL(/\/users$/);
  await expect(agentRow).toContainText("Agent");

  const deskId = await createDeskViaUi(page, deskName);
  await page.goto(base() + `/desks/${deskId}/edit`);
  const editDrawer = page.getByRole("dialog", { name: /Edit desk/i });
  await expect(editDrawer).toBeVisible();
  await editDrawer.locator("select#desk-member").selectOption({ label: agent.name });
  await editDrawer.getByRole("button", { name: "Add member" }).click();
  await expect(editDrawer.getByRole("listitem").filter({ hasText: agent.name })).toHaveCount(1);

  const catId = await createCategoryInFolder(page, { name: categoryName });

  // Two steps, saved in ONE POST (S8): the claim this desk answers, then a
  // person step that carries the run on once the claim is taken.
  await openWorkflowBuilder(page, catId);
  const routing = await addWorkflowStep(page, "assign_to_desk");
  await setStepDesk(routing, deskName);
  await setStepStrategy(routing, "claim");
  const task = await addWorkflowStep(page, "form");
  await setStepActor(task, "assignee");
  await setStepInstructions(task, "Continue");
  await saveWorkflow(page);
  await expect(page.locator("[data-workflow-saved-by]")).toContainText("Saved by");
  await page.reload();
  await expect(workflowCards(page)).toHaveCount(2);

  await createTicketViaUi(page, { title: ticketTitle, category: categoryName });
}

test.describe("Agent claim — winner and stale journey", () => {
  test.beforeAll(async () => {
    await startServer({ seed: true });
  });
  test.afterAll(async () => {
    await stopServer();
  });

  test("winner and stale claim journey", async ({ page, browser }) => {
    await prepareFixtures(page);
    await logout(page);
    await loginAs(page, agent.email, agent.password);
    await page.goto(base() + "/tickets");
    const claimJS = page.locator('script[src^="/static/tickets.js?v="]');
    await expect(claimJS).toHaveCount(1);

    const rowA = claimableRow(page, ticketTitle);
    await expect(rowA).toHaveCount(1);
    const viewHref = await rowA.locator("a.queue-title").getAttribute("href");
    const ticketId = viewHref?.match(/^\/tickets\/(\d+)$/)?.[1];
    if (!ticketId) throw new Error(`no ticket at ${page.url()}`);
    const claimPost = await rowA.locator("form.agent-claim-form").getAttribute("hx-post");
    const claimPath = `/tickets/${ticketId}/workflow/steps/1/complete`;
    if (claimPost !== claimPath) {
      throw new Error(`bad claim endpoint ${claimPost} at ${page.url()}`);
    }
    const orderOk = await rowA.evaluate((row) => {
      const view = row.querySelector("a.queue-title");
      const claim = row.querySelector(".agent-claim-form button");
      if (!view || !claim) return false;
      const pos = view.compareDocumentPosition(claim);
      return !!(pos & Node.DOCUMENT_POSITION_FOLLOWING);
    });
    expect(orderOk, "View before Claim").toBe(true);

    const contextB = await browser.newContext();
    const pageB = await contextB.newPage();
    await loginAs(pageB, agent.email, agent.password);
    await pageB.goto(base() + "/tickets");
    const rowB = claimableRow(pageB, ticketTitle);
    await expect(rowB).toHaveCount(1);

    const claimOpts = {
      endpoint: claimPath,
      method: "POST",
      expectedStatus: 200,
      hxTarget: "#agent-ticket-list",
    };
    // Issue #544: the row's control reads "Claim" and names its ticket.
    const claimBtn = (row: typeof rowA) =>
      row.getByRole("button", { name: new RegExp(`^Claim TKT-\\d+: ${ticketTitle}$`) });
    await expect(claimBtn(rowA)).toHaveText("Claim");
    await assertHtmxSwap(page, () => claimBtn(rowA).click(), claimOpts);
    await expect(queueHeading(page, "Assigned to me · 1")).toBeVisible();
    await expect(queueHeading(page, "Available to claim · 0")).toBeVisible();
    const winnerRow = assignedRow(page, ticketTitle);
    await expect(winnerRow).toHaveCount(1);
    await expect(winnerRow.locator(".badge")).toBeVisible();
    // The section headings carry the counts; no summary line repeats them.
    await expect(page.locator("#tickets-screen .page-subtitle")).toHaveCount(0);
    await expect(page.locator(".agent-claim-error")).toHaveCount(0);
    await expect(page).toHaveURL(/\/tickets$/);

    const stale = await assertHtmxSwap(pageB, () => claimBtn(rowB).click(), {
      ...claimOpts,
      expectedStatus: 422,
    });
    expect(stale.headers()["hx-retarget"]).toBe("#agent-ticket-list");
    expect(stale.headers()["hx-reswap"]).toBe("outerHTML");
    await expect(pageB.locator(".agent-claim-error")).toHaveText(
      "This ticket is no longer available to claim.",
    );
    await expect(pageB.locator("body")).not.toContainText("workflow position conflict");
    await expect(queueHeading(pageB, "Available to claim · 0")).toBeVisible();

    await page.reload();
    await expect(queueHeading(page, "Assigned to me · 1")).toBeVisible();
    await expect(queueHeading(page, "Available to claim · 0")).toBeVisible();
    // The claimed ticket is open work, so it never lands in the collapsed
    // "Resolved and closed" disclosure (issue #410, S4).
    await expect(page.locator("details.agent-fold")).toHaveCount(0);
    await page.goto(base() + `/tickets/${ticketId}`);
    await expect(page.locator("#ticket-detail")).toContainText(agent.name);
    // Issue #542: the claim is the agent's, and the move to In Progress it sets
    // off is signed "System", with the state emphasised; no entry is unsigned.
    const started = page.locator("#timeline .timeline-event.st-in_progress");
    await expect(started.locator(".narrative")).toHaveText(
      "System moved the ticket to in progress",
    );
    await expect(started.locator(".timeline-actor")).toHaveText("System");
    await expect(started.locator(".timeline-action strong")).toHaveText("in progress");
    await expect(page.locator("#timeline .narrative:not(:has(.timeline-actor))")).toHaveCount(0);
    await pageB.reload();
    await expect(queueHeading(pageB, "Assigned to me · 1")).toBeVisible();
    await contextB.close();
  });
});
