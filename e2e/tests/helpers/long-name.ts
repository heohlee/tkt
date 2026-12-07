/**
 * The 50-character fixture of issue #544: an agent whose name is long enough
 * to overflow every surface that prints a person, a desk that agent claims
 * from, and the tickets that put the name in the agent's queue, the staff
 * queue, the Properties picker, the header, Steps and Activity.
 *
 * Arranged through the UI an operator uses, the same way the claim journey
 * does it (`roles-agent-claim.spec.ts`), and called once per isolated server.
 */
import { expect, type Page } from "@playwright/test";
import { base, createUserAsAdmin, grantUserRole, loginAs, logout } from "./auth.js";
import { deskFixture, fixtureTicketId, seedDeskFixture } from "./desk.js";
import {
  chooseCreationPriority,
  createCategoryInFolder,
  createDeskViaUi,
  createTicketViaUi,
  pickCreationCategory,
  selectCatalogDesk,
} from "./navigation.js";
import {
  addWorkflowStep,
  openWorkflowBuilder,
  saveWorkflow,
  setStepActor,
  setStepDesk,
  setStepInstructions,
  setStepStrategy,
} from "./workflow.js";

/** Exactly 50 characters, the length the issue measures with. */
export const longAgentName = "Eva Agente Con Un Nombre Bastante Largo De Pruebas";

export interface LongNameFixture {
  agent: { name: string; email: string; password: string };
  /** The ticket the agent claimed: assigned to the long name, open. */
  assignedId: string;
  assignedTitle: string;
  /** Two tickets waiting in the agent's desk; the first has a long title. */
  claimableTitles: [string, string];
  /** A ticket the agent opened as its requester: "Opened by" the long name. */
  requestedId: string;
}

/**
 * Build the fixture as the seeded administrator and leave the page signed in
 * as that administrator. On the claimed ticket the agent writes one internal
 * and one public comment, so Activity carries the name in two card heads.
 */
export async function prepareLongNameFixture(
  page: Page,
  admin: { email: string; password: string },
): Promise<LongNameFixture> {
  expect(longAgentName).toHaveLength(50);
  const uniq = Date.now().toString(36).slice(2, 8);
  const agent = {
    name: longAgentName,
    email: `long-agent-${uniq}@example.com`,
    password: "Secret123!42",
  };
  const deskName = `Layout desk ${uniq}`;
  const categoryName = `Layout claims ${uniq}`;
  const assignedTitle = `Monitor flickers ${uniq}`;
  const claimableTitles: [string, string] = [
    `VPN drops every ten minutes when working from home and the client shows a very long certificate error ${uniq}`,
    `Design software licence ${uniq}`,
  ];

  await loginAs(page, admin.email, admin.password);
  await createUserAsAdmin(page, agent);
  await grantUserRole(page, agent.name, "agent");

  const deskId = await createDeskViaUi(page, deskName);
  await page.goto(base() + `/desks/${deskId}/edit`);
  const drawer = page.getByRole("dialog", { name: /Edit desk/i });
  await expect(drawer).toBeVisible();
  await drawer.locator("select#desk-member").selectOption({ label: agent.name });
  await drawer.getByRole("button", { name: "Add member" }).click();
  await expect(drawer.getByRole("listitem").filter({ hasText: agent.name })).toHaveCount(1);

  const categoryId = await createCategoryInFolder(page, { name: categoryName });
  await openWorkflowBuilder(page, categoryId);
  const routing = await addWorkflowStep(page, "assign_to_desk");
  await setStepDesk(routing, deskName);
  await setStepStrategy(routing, "claim");
  const task = await addWorkflowStep(page, "form");
  await setStepActor(task, "assignee");
  await setStepInstructions(task, "Handle the ticket");
  await saveWorkflow(page);
  await expect(page.locator("[data-workflow-saved-by]")).toContainText("Saved by");

  const assignedId = await createTicketViaUi(page, {
    title: assignedTitle,
    category: categoryName,
    priority: "medium",
  });
  for (const title of claimableTitles) {
    await createTicketViaUi(page, { title, category: categoryName, priority: "medium" });
  }

  // The agent claims the first ticket, which puts the long name in the
  // assignee picker, the Steps panel and Activity.
  await logout(page);
  await loginAs(page, agent.email, agent.password);
  await page.goto(base() + "/tickets");
  const row = page
    .locator("table.agent-table-claimable tr.queue-row")
    .filter({ has: page.getByRole("link", { name: assignedTitle, exact: true }) });
  await expect(row, `claimable row "${assignedTitle}" at ${page.url()}`).toHaveCount(1);
  await row.locator("form.agent-claim-form button").click();
  await expect(
    page
      .locator("table.agent-table")
      .first()
      .getByRole("link", { name: assignedTitle, exact: true }),
  ).toBeVisible();

  for (const [body, internal] of [
    [`Checking the cable first ${uniq}`, true],
    [`We are looking into it ${uniq}`, false],
  ] as const) {
    await page.goto(base() + `/tickets/${assignedId}`);
    await page.locator("#comment-body").fill(body);
    if (internal) await page.locator("#comment-internal").check();
    await page.locator("#ticket-detail .comment-submit").click();
    await expect(page.locator("#timeline")).toContainText(body);
  }
  // The agent's own request lands in no queue of theirs, so the shared create
  // helper (which reads the new row back from the list) cannot be used; the
  // id is read from the staff queue instead.
  const requestedTitle = `Printer on the second floor prints blank pages ${uniq}`;
  await page.goto(base() + "/tickets/new");
  await pickCreationCategory(page, "General");
  await page.getByLabel(/title/i).fill(requestedTitle);
  await page.getByLabel(/description/i).fill("probe");
  await chooseCreationPriority(page, "low");
  await page.getByRole("button", { name: /create ticket/i }).click();
  await expect(page).toHaveURL(/\/tickets/);

  await logout(page);
  await loginAs(page, admin.email, admin.password);
  const href = await page
    .getByRole("link", { name: requestedTitle, exact: true })
    .getAttribute("href");
  const requestedId = href?.match(/^\/tickets\/(\d+)$/)?.[1];
  if (!requestedId) throw new Error(`no ticket "${requestedTitle}" at ${page.url()}`);
  return { agent, assignedId, assignedTitle, claimableTitles, requestedId };
}

export interface LongNameTeammates {
  /** Bruno's Front Desk ticket: the long name views it as a desk teammate. */
  teammateTicketId: string;
  /** The Front Desk ticket the long name claimed: Eva lists it under the long name. */
  claimedTitle: string;
}

/**
 * Make the long name a desk teammate (issue #543): add #543's opt-in desk
 * fixture to the running server's database, put the long name in its Front
 * Desk beside Bruno and Eva, and have the long name claim the desk's waiting
 * ticket. The long name's My work then lists Bruno's ticket under Assigned to
 * teammates (and still has two tickets to claim), and Eva's lists the long
 * name as the holder of the claimed one. Leaves the page signed in as the
 * administrator.
 */
export async function joinLongNameToDeskFixture(
  page: Page,
  admin: { email: string; password: string },
  fx: LongNameFixture,
): Promise<LongNameTeammates> {
  seedDeskFixture();
  await page.context().clearCookies();
  await loginAs(page, admin.email, admin.password);
  const deskId = await selectCatalogDesk(page, "Front Desk");
  await page.goto(base() + `/desks/${deskId}/edit`);
  const drawer = page.getByRole("dialog", { name: /Edit desk/i });
  await expect(drawer).toBeVisible();
  await drawer.locator("select#desk-member").selectOption({ label: fx.agent.name });
  await drawer.getByRole("button", { name: "Add member" }).click();
  await expect(drawer.getByRole("listitem").filter({ hasText: fx.agent.name })).toHaveCount(1);
  const teammateTicketId = await fixtureTicketId(page, deskFixture.claimed);

  await logout(page);
  await loginAs(page, fx.agent.email, fx.agent.password);
  await page.goto(base() + "/tickets");
  const row = page
    .locator("table.agent-table-claimable tr.queue-row")
    .filter({ has: page.getByRole("link", { name: deskFixture.unclaimed, exact: true }) });
  await expect(row, `claimable row "${deskFixture.unclaimed}" at ${page.url()}`).toHaveCount(1);
  await row.locator("form.agent-claim-form button").click();
  await expect(
    page
      .locator("table.agent-table")
      .first()
      .getByRole("link", { name: deskFixture.unclaimed, exact: true }),
  ).toBeVisible();

  await logout(page);
  await loginAs(page, admin.email, admin.password);
  return { teammateTicketId, claimedTitle: deskFixture.unclaimed };
}
