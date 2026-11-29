/**
 * Issue #344 — the notification center's canonical journey.
 *
 * As root: create an agent, create two tickets and assign both to that agent.
 * As the agent: the rail bell carries the unread count and its accessible name,
 * opening the panel is an HTMX swap into the drawer, opening it refreshes the
 * count through the bell's own endpoint, the 45s poll asks that endpoint again,
 * clicking one notification opens the ticket and marks it read, and "Mark all as
 * read" clears the badge. The 45s poll is proven with Playwright's clock API,
 * the same deterministic clock the SLA countdown journey uses.
 *
 * Every count the bell shows is read from the fragment the browser actually
 * received, so "the badge went down" is proven by the response body, never by
 * the markup the server happened to render first.
 *
 * Exhaustive recipient policy, atomicity, cross-user write scoping and the
 * internal-comment visibility rule stay in Go:
 * internal/adapters/http/handlers_notifications_test.go.
 */

import { test, expect, type Page } from "@playwright/test";
import { startServer, stopServer } from "../server-lifecycle.js";
import { assertHtmxSwap } from "./helpers/htmx.js";
import { applyAssignee, pickerButton } from "./helpers/ticket.js";
import {
  addWorkflowStep,
  openWorkflowBuilder,
  saveWorkflow,
  setStepInstructions,
  workflowCards,
} from "./helpers/workflow.js";
import {
  assertNoHorizontalOverflow,
  assertNothingClipped,
  collectObservability,
} from "./helpers/layout.js";
import { base, createUserAsAdmin, loginAs, logout, seededCredentials } from "./helpers/auth.js";
import {
  createCategoryViaUi,
  createTicketViaUi,
  resolveUserEditHref,
} from "./helpers/navigation.js";

const uniq = Date.now().toString(36).slice(2, 8);
const agent = {
  name: "Notify Agent",
  email: `notify-agent-${uniq}@example.com`,
  password: "Secret123!42",
};
const firstTicket = `Notify first ${uniq}`;
const secondTicket = `Notify second ${uniq}`;

/** Every count fragment the browser received, in order. */
function watchBellCounts(page: Page): string[] {
  const bodies: string[] = [];
  page.on("response", (response) => {
    const url = new URL(response.url());
    if (url.pathname !== "/notifications/count") return;
    response
      .text()
      .then((body) => bodies.push(body))
      .catch(() => undefined);
  });
  return bodies;
}

async function promoteToAgent(page: Page): Promise<void> {
  await page.goto(base() + "/users");
  const editHref = await resolveUserEditHref(page, agent.name);
  await page.goto(base() + editHref);
  await page.locator('select[name="role"]').selectOption("agent");
  await page.getByRole("button", { name: /save changes/i }).click();
  await expect(page).toHaveURL(/\/users$/);
  await expect(page.locator(`tr[data-user-name="${agent.name}"]`)).toContainText("Agent");
}

async function assignToAgent(page: Page, ticketId: string): Promise<void> {
  await page.goto(base() + `/tickets/${ticketId}`);
  await expect(pickerButton(page, "assign-user")).toBeVisible();
  await assertHtmxSwap(
    page,
    async () => {
      await applyAssignee(page, agent.name);
    },
    {
      endpoint: `/tickets/${ticketId}/assign`,
      method: "POST",
      expectedStatus: 200,
      hxTarget: "#ticket-detail",
    },
  );
}

test.describe("Notification center — assigned, opened, marked read (seeded)", () => {
  test.beforeAll(async () => {
    await startServer({ seed: true });
  });
  test.afterAll(async () => {
    await stopServer();
  });

  test("the assignee reads one notification and then marks everything read", async ({
    page,
    browser,
  }) => {
    test.setTimeout(180_000);
    await page.setViewportSize({ width: 1280, height: 800 });
    await loginAs(page, seededCredentials.email, seededCredentials.password);
    await createUserAsAdmin(page, agent);
    await promoteToAgent(page);
    const firstId = await createTicketViaUi(page, {
      title: firstTicket,
      category: "General",
      priority: "high",
    });
    await assignToAgent(page, firstId);
    const secondId = await createTicketViaUi(page, {
      title: secondTicket,
      category: "General",
      priority: "low",
    });
    await assignToAgent(page, secondId);
    await logout(page);

    // The clock is installed before the agent's first navigation so the rail's
    // 45s poll can be fast-forwarded deterministically below.
    const counts = watchBellCounts(page);
    await page.clock.install({ time: new Date() });
    await loginAs(page, agent.email, agent.password);

    // S13: the bell carries the unread count in its accessible name, and the
    // number comes from the bell's own endpoint, not from the page render.
    await expect.poll(() => counts.length, { timeout: 10_000 }).toBeGreaterThan(0);
    expect(counts.at(-1)).toContain(`aria-label="Notifications, 2 unread"`);
    const counted = page.getByRole("link", { name: "Notifications, 2 unread" });
    await expect(counted).toBeVisible({ timeout: 10_000 });
    await expect(page.locator("#notification-bell .bell-badge")).toHaveText("2");

    // S13's poll: 45s of visible page time asks the count endpoint again.
    const beforePoll = counts.length;
    await page.clock.fastForward(45_000);
    await expect.poll(() => counts.length, { timeout: 10_000 }).toBeGreaterThan(beforePoll);

    // S14: the bell opens the panel as a drawer — an HTMX swap, zero navigation,
    // unchanged URL — and opening it refreshes the count through its endpoint.
    const beforeOpen = counts.length;
    await assertHtmxSwap(
      page,
      async () => {
        await counted.click();
      },
      {
        endpoint: "/notifications",
        method: "GET",
        expectedStatus: 200,
        hxTarget: "#notification-panel-host",
      },
    );
    await expect.poll(() => counts.length, { timeout: 10_000 }).toBeGreaterThan(beforeOpen);

    const panel = page.getByRole("dialog", { name: "Notifications" });
    await expect(panel).toBeVisible();
    // The drawer gets the narrow viewport's own pass: nothing overflows and
    // nothing inside it is clipped.
    await page.setViewportSize({ width: 390, height: 844 });
    await assertNoHorizontalOverflow(page, 390);
    await assertNothingClipped(page);
    await page.setViewportSize({ width: 1280, height: 800 });
    // The drawer takes focus, and Escape closes it and returns focus to the bell.
    await expect(panel).toBeFocused();
    await page.keyboard.press("Escape");
    await expect(page.getByRole("dialog", { name: "Notifications" })).toHaveCount(0);
    await expect(counted).toBeFocused();
    await counted.click();
    await expect(panel).toBeVisible();
    await expect(panel.getByText(firstTicket)).toBeVisible();
    await expect(panel.getByText(secondTicket)).toBeVisible();
    await expect(panel.getByText("Assigned to you").first()).toBeVisible();
    await expect(panel.locator(".notification-unread")).toHaveCount(2);
    // The panel names who did it: the root operator who assigned the tickets.
    await expect(panel.getByText(seededCredentials.name).first()).toBeVisible();

    // S14: clicking one notification opens its ticket and marks it read. The row
    // is a POST form, so this is an ordinary navigation, never a writing GET.
    await panel.locator(".notification-open").filter({ hasText: firstTicket }).click();
    await expect(page).toHaveURL(new RegExp(`/tickets/${firstId}$`));
    await expect(page.locator("#ticket-detail")).toBeVisible();
    await expect.poll(() => counts.at(-1) ?? "", { timeout: 10_000 }).toContain("1 unread");
    await expect(page.getByRole("link", { name: "Notifications, 1 unread" })).toBeVisible();

    // Issue #396 (S2): the full page is an open feed, not a card, and its
    // read-all action belongs to the page header above the feed. One unread row
    // is left over, so the page's own unread affordance is measurable here.
    await page.goto(base() + "/notifications");
    await expect(page.locator(".notifications-screen")).toBeVisible();
    await expect(
      page.locator(".command-header").getByRole("button", { name: "Mark all as read" }),
    ).toBeVisible();
    await expect(page.locator(".notifications-page")).toBeVisible();
    await expect(page.locator(".notifications-screen .card")).toHaveCount(0);
    await expect(page.locator(".notifications-day")).toHaveCount(1);
    await expect(page.locator(".notifications-row")).toHaveCount(2);
    await expect(page.locator(".notifications-row .notification-unread")).toHaveCount(1);
    // The unread row carries the accent dot, and the event line is quieter than
    // the ticket line: the hierarchy is measured, not looked at.
    const unreadRow = page
      .locator(".notifications-row")
      .filter({ has: page.locator(".notification-unread") });
    const marks = await unreadRow.locator(".notification-ident").evaluate((el) => ({
      dot: getComputedStyle(el, "::before").width,
      ticket: getComputedStyle(el).color,
    }));
    expect(marks.dot).toBe("6px");
    const eventInk = await unreadRow.locator(".notification-what").evaluate((el) => {
      return getComputedStyle(el).color;
    });
    expect(eventInk).not.toBe(marks.ticket);
    // The page keeps the feed's hierarchy at 390px: no overflow, nothing clipped.
    await page.setViewportSize({ width: 390, height: 844 });
    await assertNoHorizontalOverflow(page, 390);
    await assertNothingClipped(page);
    await page.setViewportSize({ width: 1280, height: 800 });

    // S14: "Mark all as read" clears the badge and the rows' marker.
    await page.getByRole("link", { name: "Notifications, 1 unread" }).click();
    const reopened = page.getByRole("dialog", { name: "Notifications" });
    await expect(reopened).toBeVisible();
    await reopened.getByRole("button", { name: "Mark all as read" }).click();
    await expect(page).toHaveURL(/\/notifications$/);
    await expect
      .poll(() => counts.at(-1) ?? "", { timeout: 10_000 })
      .toContain(`aria-label="Notifications"`);
    expect(counts.at(-1)).not.toContain("bell-badge");
    await expect(page.getByRole("link", { name: "Notifications", exact: true })).toBeVisible();
    await expect(page.locator(".notification-unread")).toHaveCount(0);
    await expect(page.getByRole("button", { name: "Mark all as read" })).toHaveCount(0);
    // Read history is kept: the rows the agent acted on are still listed.
    await expect(page.locator(".notifications-row")).toHaveCount(2);

    // Issue #396 (S5): neither screen depends on scripting. A browser with
    // JavaScript off loads the same server-rendered feed and its rows.
    const noScript = await browser.newContext({ javaScriptEnabled: false });
    try {
      const plain = await noScript.newPage();
      const plainErrors = collectObservability(plain);
      await plain.setViewportSize({ width: 390, height: 844 });
      await loginAs(plain, agent.email, agent.password);
      await plain.goto(base() + "/notifications");
      await expect(plain.locator(".notifications-screen")).toBeVisible();
      await expect(plain.locator(".notifications-day")).toHaveCount(1);
      await expect(plain.locator(".notifications-row")).toHaveCount(2);
      await assertNoHorizontalOverflow(plain, 390);
      expect(plainErrors.pageErrors).toEqual([]);
      expect(plainErrors.consoleErrors).toEqual([]);
    } finally {
      await noScript.close();
    }
  });
});

/**
 * Refresh the rail's bell the way its own trigger does and wait until htmx has
 * settled the new count, so a test can place the poll at an exact moment.
 */
async function refreshBell(page: Page): Promise<void> {
  const counted = page.waitForResponse((r) => new URL(r.url()).pathname === "/notifications/count");
  const settled = page.evaluate(
    () =>
      new Promise<void>((resolve) => {
        const bell = document.getElementById("notification-bell");
        const done = (event: Event) => {
          if ((event as CustomEvent<{ target?: Element }>).detail?.target === bell) {
            document.body.removeEventListener("htmx:afterSettle", done);
            resolve();
          }
        };
        document.body.addEventListener("htmx:afterSettle", done);
        (window as unknown as { htmx: { trigger: (e: Element, n: string) => void } }).htmx.trigger(
          document.body,
          "notifications:changed",
        );
      }),
  );
  await counted;
  await settled;
}

// The bell polls with htmx on every page, and htmx events bubble through the
// document. Page scripts that listen there must never mistake the bell's
// requests for their own (#344: a poll during a workflow save held the next
// step back behind the unsaved-changes dialog; a poll while a drawer was open
// pulled focus back to its first field).
test.describe("The bell's polling never drives the page behind it", () => {
  test.beforeAll(async () => {
    await startServer({ seed: true });
  });
  test.afterAll(async () => {
    await stopServer();
  });

  test("a poll while the builder has unsaved cards changes nothing", async ({ page }) => {
    test.setTimeout(60000);
    await page.setViewportSize({ width: 1280, height: 800 });
    await loginAs(page, seededCredentials.email, seededCredentials.password);
    const categoryId = await createCategoryViaUi(page, `Bell builder ${uniq}`);
    await openWorkflowBuilder(page, categoryId);
    const card = await addWorkflowStep(page, "form");
    await setStepInstructions(page, card, "Provision the account");
    const instructions = card.locator("[data-workflow-instructions]");
    await expect(instructions).toHaveValue("Provision the account");

    // The bell's htmx poll bubbles through the document on every page: it must
    // not open the leave dialog, drop a card, or move focus out of the field
    // the operator is editing.
    await refreshBell(page);
    await expect(instructions).toHaveValue("Provision the account");
    await expect(page.locator("#workflow-leave-dialog")).not.toBeVisible();
    await expect(page.locator("[data-workflow-save-state]")).toContainText(
      "Unsaved changes",
    );
    await expect(workflowCards(page)).toHaveCount(1);

    // A second card after the poll is added and saved like the first: the poll
    // never held the editor behind a dialog.
    const second = await addWorkflowStep(page, "form");
    await setStepInstructions(page, second, "Confirm the account works");
    await expect(page.locator("#workflow-leave-dialog")).not.toBeVisible();
    await saveWorkflow(page);
    await expect(workflowCards(page)).toHaveCount(2);
    await expect(page.locator("[data-workflow-saved-by]")).toContainText("Saved by");
  });

  test("a poll keeps focus where it is in the users drawer", async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await loginAs(page, seededCredentials.email, seededCredentials.password);
    await page.goto(base() + "/users");
    await page.getByRole("link", { name: /new user/i }).click();
    // The drawer focuses its name field once it opens; move focus after that.
    await expect(page.locator("#user-name")).toBeFocused();
    await page.locator("#user-email").focus();
    await refreshBell(page);
    await expect(page.locator("#user-email")).toBeFocused();
  });

  test("a poll keeps focus where it is in the category drawer", async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await loginAs(page, seededCredentials.email, seededCredentials.password);
    // The header button now creates in the tree (issue #487); the drawer is
    // still reached by its own URL.
    await page.goto(base() + "/categories/new");
    // The drawer focuses its name field once it settles; move focus after that.
    await expect(page.locator("#category-name")).toBeFocused();
    await page.locator("#category-description").focus();
    await refreshBell(page);
    await expect(page.locator("#category-description")).toBeFocused();
  });
});
