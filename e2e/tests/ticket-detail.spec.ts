/**
 * Ticket detail journeys: Properties sidebar, closed-state comment rejection, priority change.
 *
 * The canonical public-comment journey lives in tickets.spec.ts (native POST 303 + timeline + persistence).
 * Here: structural detail contract (Properties, state, category, description, timeline),
 * browser-visible comment-form rejection on closed states, and priority change via HTMX swap.
 *
 * Exhaustive HTTP rejection (403/422) for direct POSTs is covered by Go tests
 * (internal/adapters/http/handlers_comment_test.go).
 */

import { expectPopoverInView } from "./helpers/popover.js";
import { test, expect, type Page, type Request, type Route } from "@playwright/test";
import { startServer, stopServer } from "../server-lifecycle.js";
import {
  loginAsSeeded,
  base,
  createUserAsAdmin,
  grantUserRole,
  loginAs,
  logout,
  seededCredentials,
  setSLAEnabled,
} from "./helpers/auth.js";
import {
  assertCanonicalScreen,
  collectObservability,
  expectClearOfChrome,
  expectHairlineBorder,
} from "./helpers/layout.js";
import { assertHtmxSwap } from "./helpers/htmx.js";
import { isHtmxPost } from "./helpers/save-feedback.js";
import { createTicketViaUi, resolveUserEditHref } from "./helpers/navigation.js";
import { waitForExactPost } from "./helpers/network.js";
import { deskFixture, fixtureTicketId, loginAsDeskAgent, seedDeskFixture } from "./helpers/desk.js";
import {
  applyAssignee,
  pickAssignee,
  pickPriority,
  applyHold,
  applyPriority,
  applyResume,
  applyTransition,
  composer,
  currentAssignee,
  expectActionCard,
  currentPriority,
  openPicker,
  picker,
  pickerButton,
  pickerOption,
  ticketId,
  transitionAction,
  transitionTo,
} from "./helpers/ticket.js";

/** The staff-only SLA panel of the ticket detail page. */
// Issue #541: a reopen refused for its missing reason (whitespace passes the
// browser's own required check) reopens the Reopen dialog as the modal with the
// server's sentence inside it; Escape then closes it without a request. The
// browser logs that deliberate 422 as a console error: when the journey
// collects consoleErrors for its baseline, exactly that one entry is removed.
async function expectReopenRefusedInDialog(
  page: Page,
  id: string | number,
  consoleErrors?: string[],
) {
  const deliberate = (text: string) => text.includes("status of 422");
  const logged = consoleErrors ? consoleErrors.filter(deliberate).length : 0;
  const opener = transitionAction(page, "in_progress");
  await opener.click();
  const dialog = page.locator("#ticket-transition-dialog");
  await expect(dialog).toBeVisible();
  await page.locator("#state-reason").fill("   ");
  await assertHtmxSwap(page, () => dialog.locator('button[type="submit"]').click(), {
    endpoint: `/tickets/${id}/transition`,
    method: "POST",
    expectedStatus: 422,
    hxTarget: "#ticket-detail",
  });
  const refused = page.locator("#ticket-transition-dialog");
  await expect(refused).toBeVisible();
  await expect.poll(() => refused.evaluate((el) => el.matches(":modal"))).toBe(true);
  await expect(page.locator("#state-reason")).toBeFocused();
  await expect(refused.locator(".hold-dialog-error")).toHaveText(
    "A reason is required to reopen the ticket.",
  );
  await page.keyboard.press("Escape");
  await expect(refused).toBeHidden();
  if (consoleErrors) {
    await expect.poll(() => consoleErrors.filter(deliberate).length).toBe(logged + 1);
    consoleErrors.splice(consoleErrors.findIndex(deliberate), 1);
  }
}

function slaPanel(page: Page) {
  return page
    .locator("#ticket-detail .prop-section")
    .filter({ has: page.locator(".prop-heading", { hasText: /^SLA/ }) });
}

/**
 * Steps left Activity (issue #438, S9): the step checklist is its own card that
 * reads before the Activity card, and it is not a timeline entry any more. The
 * workflow journeys keep asserting the checklist's own state; this proves where
 * it lives and that Activity stays a feed of entries.
 */
async function expectStepsCardBeforeActivity(page: Page) {
  await expect(page.locator(".detail-steps #workflow-pending")).toHaveCount(1);
  await expect(page.locator(".detail-activity #workflow-pending")).toHaveCount(0);
  await expect(page.locator("#timeline #workflow-pending")).toHaveCount(0);
  const stepsFirst = await page.evaluate(() => {
    const stepsCard = document.querySelector(".detail-steps");
    const activityCard = document.querySelector(".detail-activity");
    if (!stepsCard || !activityCard) return false;
    return Boolean(
      stepsCard.compareDocumentPosition(activityCard) & Node.DOCUMENT_POSITION_FOLLOWING,
    );
  });
  expect(stepsFirst).toBe(true);
}

/**
 * Create a user through the managed-users screen and promote them to agent, so
 * they join the instance-wide assignee candidates. Returns the edit href so a
 * journey can deactivate the same operator later.
 */
async function createAssignableAgent(
  page: Page,
  name: string,
): Promise<{ name: string; editHref: string }> {
  const slug = name.replace(/\s+/g, "-").toLowerCase();
  const unique = Math.random().toString(36).slice(2, 8);
  await createUserAsAdmin(page, {
    name,
    email: `${slug}-${unique}@tkt.test`,
    password: "Secret123!42",
  });
  await page.goto(base() + "/users");
  const editHref = await resolveUserEditHref(page, name);
  await page.goto(base() + editHref);
  await page.locator('select[name="role"]').selectOption("agent");
  await page.getByRole("button", { name: /save changes/i }).click();
  await expect(page).toHaveURL(/\/users$/);
  return { name, editHref };
}

/**
 * Create an account for one journey. The name carries the caller's unique
 * token, so the account resolves to exactly one row; the role is the one the
 * journey needs, granted the way an operator grants it.
 */
async function createAccount(
  page: Page,
  name: string,
  role?: "agent" | "admin",
): Promise<{ name: string; email: string; password: string }> {
  const suffix = Math.random().toString(36).slice(2, 8);
  const account = {
    name,
    email: `${name.replace(/\s+/g, "-").toLowerCase()}-${suffix}@example.com`,
    password: "Secret123!42",
  };
  await createUserAsAdmin(page, account);
  if (role) await grantUserRole(page, name, role);
  return account;
}

test.describe("Ticket detail", () => {
  test.beforeAll(async () => {
    await startServer({ seed: true });
  });
  test.afterAll(async () => {
    await stopServer();
  });

  for (const field of ["assign-user", "ticket-priority"] as const) {
    test(`detail ${field} picker stays in the phone viewport`, async ({ page }) => {
      await loginAsSeeded(page);
      const id = await createTicketViaUi(page, { title: `Overlay ${field}`, category: "General" });
      await page.setViewportSize({ width: 390, height: 844 });
      await page.goto(base() + `/tickets/${id}`);
      await page.locator(".detail-properties-summary").click();
      const button = pickerButton(page, field);
      const popover = picker(page, field).locator(".listbox-popover");
      const value = await button.textContent();
      const posts: string[] = [];
      page.on("request", (request) => {
        if (request.method() === "POST") posts.push(request.url());
      });
      await openPicker(page, field);
      await expectPopoverInView(popover);
      for (const theme of ["light", "dark"]) {
        await page.evaluate((value) => {
          document.documentElement.dataset.theme = value;
        }, theme);
        await page.evaluate(() => window.scrollBy(0, 20));
        await expectPopoverInView(popover);
      }
      await page.setViewportSize({ width: 390, height: 600 });
      await expectPopoverInView(popover);
      await page.keyboard.press("ArrowDown");
      await expect(popover.locator('[role="option"]:focus')).toHaveCount(1);
      await page.keyboard.press("Escape");
      await expect(popover).toBeHidden();
      await expect(popover).not.toHaveAttribute("style");
      await expect(button).toBeFocused();
      await expect(button).toHaveAttribute("aria-expanded", "false");
      await expect(button).toHaveText(value || "");
      expect(posts).toEqual([]);
    });
  }

  test("mention search Enter never publishes an unmatched draft and keeps keyboard editing", async ({
    page,
  }) => {
    const obs = collectObservability(page);
    await loginAsSeeded(page);
    const name = "Mention Keyboard Admin";
    await createUserAsAdmin(page, {
      name,
      email: "mention-keyboard@example.com",
      password: "KeyboardSecret42!",
    });
    await page.goto(base() + (await resolveUserEditHref(page, name)));
    await page.locator('select[name="role"]').selectOption("admin");
    await page.getByRole("button", { name: /save changes/i }).click();
    await expect(page).toHaveURL(/\/users$/);
    const id = await createTicketViaUi(page, {
      title: "Mention keyboard draft",
      category: "General",
    });
    await page.goto(base() + `/tickets/${id}`);
    const body = page.locator("#comment-body");
    const form = page.locator("form.comment-form");
    const search = page.getByRole("searchbox", { name: "Search people" });
    const draft = "This draft must remain unpublished";
    const commentPath = `/tickets/${id}/comments`;
    const posts: string[] = [];
    let navigations = 0;
    page.on("request", (request) => {
      if (request.method() === "POST") posts.push(new URL(request.url()).pathname);
    });
    page.on("framenavigated", (frame) => {
      if (frame === page.mainFrame()) navigations++;
    });
    await body.fill(draft);
    await page.getByRole("button", { name: "Mention", exact: true }).click();
    await search.fill("zzzz-unmatched-person");
    await expect(page.locator(".comment-mentions-option:visible")).toHaveCount(0);
    await page.evaluate(() => {
      document.addEventListener("keydown", (event) => {
        if (event.key === "Enter")
          document.body.dataset.enterPrevented = String(event.defaultPrevented);
      });
    });
    await search.press("Enter");
    await expect(page.locator("body")).toHaveAttribute("data-enter-prevented", "true");
    await expect(body).toHaveValue(draft);
    expect(posts).toEqual([]);
    expect(navigations).toBe(0);
    await expect(page.locator("#timeline")).not.toContainText(draft);
    // A fresh document proves the failed search did not persist a comment.
    await page.reload();
    await expect(page.locator("#timeline")).not.toContainText(draft);
    await body.fill(draft);
    await page.getByRole("button", { name: "Mention", exact: true }).click();
    await search.fill(name);
    await expect(page.getByRole("option", { name: new RegExp(name) })).toBeVisible();
    await search.press("ArrowDown");
    await search.press("Enter");
    await expect(body).toHaveValue(`${draft}@${name} `);
    expect(posts).toEqual([]);
    // A textarea with no matching completion still owns its newline.
    await body.fill("@zzzz-unmatched-person");
    await body.press("End");
    await body.press("Enter");
    await expect(body).toHaveValue("@zzzz-unmatched-person\n");
    const published = "Keyboard editing stays native\nSecond line";
    await body.fill("Keyboard editing stays native");
    await body.press("End");
    await body.press("Enter");
    await body.pressSequentially("Second line");
    await expect(body).toHaveValue(published);
    expect(posts).toEqual([]);
    const response = page.waitForResponse(
      (response) =>
        response.request().method() === "POST" && new URL(response.url()).pathname === commentPath,
    );
    await form.locator('button[type="submit"]').click();
    const submitted = await response;
    expect(submitted.status()).toBe(303);
    expect(submitted.request().headers()["hx-request"]).toBeUndefined();
    await expect(page.locator("#timeline")).toContainText("Keyboard editing stays native");
    await page.reload();
    await expect(page.locator("#timeline")).toContainText("Second line");
    expect(posts).toEqual([commentPath]);
    expect(obs.consoleErrors).toEqual([]);
    expect(obs.pageErrors).toEqual([]);
    expect(obs.failedRequests).toEqual([]);
    expect(obs.failedResponses).toEqual([]);
  });

  test("detail keeps Properties and Steps while Preferences and Activity share the persistent timeline order", async ({
    page,
  }) => {
    test.setTimeout(120_000);
    await page.setViewportSize({ width: 1280, height: 800 });
    const obs = collectObservability(page);
    await loginAsSeeded(page);
    const title = "Detail probe " + Date.now().toString(36).slice(2, 8);
    const id = await createTicketViaUi(page, {
      title,
      description: "detail probe",
      category: "General",
      priority: "high",
    });

    await page.goto(base() + `/tickets/${id}`);
    await expect(page.locator("#ticket-detail")).toBeVisible();
    await expect(page.getByText("Properties").first()).toBeVisible();
    await expect(page.getByText("Requester", { exact: true })).toBeVisible();
    await expect(page.getByText("Category")).toBeVisible();
    await expect(page.locator("#ticket-category-value")).toContainText("General");
    // Issue #386 (S1): the state badge moved to the header, beside the title.
    await expect(page.locator("#ticket-detail .detail-state .badge")).toHaveText("New");
    await expect(page.locator("#timeline")).toBeVisible();
    await expect(page.getByText("Description")).toBeVisible();

    // Requester-owned, unassigned ticket with a pending manual step: the
    // requester reads the step checklist, but the current step offers no
    // control and states honestly that nobody owns it yet.
    const passiveChecklist = page.locator("#workflow-pending");
    await expect(passiveChecklist).toBeVisible();
    await expect(passiveChecklist).toHaveClass(/workflow-pending-info/);
    await expect(passiveChecklist.locator("h3")).toHaveText("Steps");
    await expect(passiveChecklist.locator(".workflow-checklist-count")).toHaveText("0 of 1 done");
    const passiveStep = passiveChecklist.locator(".workflow-checklist-step.is-current");
    await expect(passiveStep.locator(".workflow-checklist-name")).toHaveText("Handle the ticket");
    await expect(passiveStep.locator(".workflow-checklist-meta")).toHaveText(
      "Nobody is assigned yet.",
    );
    // Issue #438 (S4, S8): nothing to act on here, so no badge and no accent
    // highlight — the mark belongs to the actor who can complete the step.
    await expect(passiveChecklist.locator(".workflow-checklist-badge")).toHaveCount(0);
    const stepsRing = await page.evaluate(() => {
      const card = document.querySelector(".detail-steps");
      if (!card) throw new Error("no Steps card at " + window.location.pathname);
      return getComputedStyle(card).boxShadow;
    });
    expect(stepsRing).toBe("none");
    // Issue #438 (S9): Steps is its own card above Activity, never a timeline
    // entry with a dot.
    await expectStepsCardBeforeActivity(page);
    await expect(page.locator("#timeline .timeline-entry").first()).not.toHaveClass(
      /workflow-pending/,
    );
    await expect(page.locator(".current-task-card")).toHaveCount(0);
    await expect(page.locator('form[action*="/workflow/steps/"]')).toHaveCount(0);

    // The compact passive projection must not introduce horizontal overflow
    // on the mobile breakpoint.
    await page.setViewportSize({ width: 390, height: 844 });
    const mobileOverflow = await page.evaluate(
      () => document.documentElement.scrollWidth > window.innerWidth,
    );
    expect(mobileOverflow).toBe(false);
    await page.setViewportSize({ width: 1280, height: 800 });

    // Issue #438, S1: this is the canonical preference/detail journey. The
    // seeded user has never chosen an Activity order, so newest is the default.
    const activityOrder = page.locator(".detail-order button");
    const bodies = page.locator("#timeline .timeline-comment .timeline-body");
    const first = "Earlier public response";
    const second = "Later public response";
    for (const body of [first, second]) {
      await page.locator("#comment-body").fill(body);
      const navigation = page.waitForEvent("framenavigated", (frame) => frame === page.mainFrame());
      const posted = waitForExactPost(page, `/tickets/${id}/comments`);
      await page.getByRole("button", { name: "Reply", exact: true }).click();
      const response = await posted;
      expect(response.status()).toBe(303);
      expect(response.request().headers()["hx-request"]).toBeUndefined();
      await navigation;
      await expect(page).toHaveURL(base() + `/tickets/${id}`);
      await expect(page.locator("#timeline")).toContainText(body);
    }

    const expectOrder = async (order: "newest" | "oldest") => {
      const newest = order === "newest";
      await expect(activityOrder).toHaveAccessibleName(
        newest
          ? "Activity order: Newest first. Switch to Oldest first."
          : "Activity order: Oldest first. Switch to Newest first.",
      );
      await expect(bodies).toHaveText(newest ? [second, first] : [first, second]);
      for (const width of [1280, 390]) {
        await page.setViewportSize({ width, height: 844 });
        await expectStepsCardBeforeActivity(page);
        const layout = await page.evaluate(() => {
          const steps = document.querySelector(".detail-steps");
          const reply = document.querySelector("#reply");
          const activity = document.querySelector(".detail-activity");
          if (!steps || !reply || !activity)
            throw new Error("missing Steps/composer/Activity at " + location.href);
          return {
            stepsBeforeReply: Boolean(
              steps.compareDocumentPosition(reply) & Node.DOCUMENT_POSITION_FOLLOWING,
            ),
            replyBeforeActivity: Boolean(
              reply.compareDocumentPosition(activity) & Node.DOCUMENT_POSITION_FOLLOWING,
            ),
            stepsBottom: steps.getBoundingClientRect().bottom,
            replyTop: reply.getBoundingClientRect().top,
            replyBottom: reply.getBoundingClientRect().bottom,
            activityTop: activity.getBoundingClientRect().top,
            activityBottom: activity.getBoundingClientRect().bottom,
            replyDisplay: getComputedStyle(reply).display,
          };
        });
        expect(layout.stepsBeforeReply).toBe(true);
        expect(layout.replyBeforeActivity).toBe(newest);
        expect(layout.replyDisplay).not.toBe("none");
        expect(layout.stepsBottom).toBeLessThanOrEqual(layout.replyTop);
        if (newest) expect(layout.replyBottom).toBeLessThanOrEqual(layout.activityTop);
        else expect(layout.activityBottom).toBeLessThanOrEqual(layout.replyTop);
        await expect(page.locator(".detail-properties-summary")).toHaveText("Properties");
        await expect(page.locator("#ticket-category-value")).toHaveText("General");
      }
      await page.setViewportSize({ width: 1280, height: 800 });
    };
    const toggleWithDraft = async (order: "newest" | "oldest") => {
      const draft = `Authored internal draft before ${order}`;
      const attachment = {
        name: `draft-${order}.txt`,
        mimeType: "text/plain",
        buffer: Buffer.from(draft),
      };
      await page.locator("#comment-body").fill(draft);
      await page.locator("#comment-internal").check();
      await page.locator("#comment-attachments").setInputFiles(attachment);
      const response = await assertHtmxSwap(page, () => activityOrder.click(), {
        endpoint: `/tickets/${id}/timeline-order`,
        method: "POST",
        expectedStatus: 200,
        hxTarget: "#ticket-detail",
      });
      expect(new URLSearchParams(response.request().postData() ?? "").get("order")).toBe(order);
      await expectOrder(order);
      await expect(page.locator("#comment-body")).toHaveValue(draft);
      await expect(page.locator("#comment-internal")).toBeChecked();
      await expect(page.locator("#timeline")).not.toContainText(draft);
      // Soft only to collect both directions and the remaining persistence
      // evidence; any lost attachment still fails this journey.
      const files = await page.locator("#comment-attachments").evaluate(async (element) => {
        const input = element as HTMLInputElement;
        return Promise.all(
          Array.from(input.files ?? []).map(async (file) => ({
            name: file.name,
            text: await file.text(),
          })),
        );
      });
      expect
        .soft(files, `selected attachment must survive the ${order} Activity swap`)
        .toEqual([{ name: attachment.name, text: draft }]);
      await expect.soft(page.locator("[data-dropzone-files]")).toHaveText(attachment.name);
      await page.reload();
      await expectOrder(order);
    };
    const savePreference = async (order: "newest" | "oldest") => {
      const select = page.getByLabel("Default activity order", { exact: true });
      await select.selectOption(order);
      const navigation = page.waitForEvent("framenavigated", (frame) => frame === page.mainFrame());
      const posted = waitForExactPost(page, "/preferences/timeline-order");
      await page.getByRole("button", { name: "Save activity order", exact: true }).click();
      const response = await posted;
      expect(response.status()).toBe(303);
      expect(response.request().headers()["hx-request"]).toBeUndefined();
      expect(new URLSearchParams(response.request().postData() ?? "").get("timeline_order")).toBe(
        order,
      );
      await navigation;
      await expect(page).toHaveURL(base() + "/preferences");
      await expect(page.locator("#save-feedback")).toContainText("Saved");
      await page.reload();
      await expect(select).toHaveValue(order);
      await page.goto(base() + `/tickets/${id}`);
      await expectOrder(order);
    };

    await expectOrder("newest");
    await toggleWithDraft("oldest");
    await page.goto(base() + "/preferences");
    await expect(page.getByLabel("Default activity order", { exact: true })).toHaveValue("oldest");
    await savePreference("newest");
    await page.goto(base() + "/preferences");
    await savePreference("oldest");
    await toggleWithDraft("newest");
    await page.goto(base() + "/preferences");
    await expect(page.getByLabel("Default activity order", { exact: true })).toHaveValue("newest");
    await page.goto(base() + `/tickets/${id}`);

    await assertCanonicalScreen(page, {
      viewport: 1280,
      label: "ticket detail properties",
      url: page.url(),
      role: "root",
      consoleErrors: obs.consoleErrors,
      pageErrors: obs.pageErrors,
      failedRequests: obs.failedRequests,
      failedResponses: obs.failedResponses,
    });
  });

  test("the detail names the ticket in one h1 and keeps the description's line breaks", async ({
    page,
  }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await loginAsSeeded(page);
    const title = "VPN drops on the corporate network " + Date.now().toString(36).slice(2, 8);
    const description = "Steps to reproduce:\n1. Connect\n2. Wait";
    const id = await createTicketViaUi(page, {
      title,
      description,
      category: "General",
      priority: "high",
    });

    // The defect was measured at the phone breakpoint, so the assertions run
    // there: the title has 362px, not a desktop column.
    await page.setViewportSize({ width: 390, height: 844 });
    await page.goto(base() + `/tickets/${id}`);
    await expect(page.locator("#ticket-detail")).toBeVisible();

    // S2: exactly one h1, and it names the ticket, so the browser tab, the
    // outline and the heading all agree about which ticket this is.
    const heading = page.locator("#ticket-detail h1");
    await expect(heading).toHaveCount(1);
    await expect(heading).toHaveText(title);
    const number = (await page.locator("#ticket-detail .meta-row .num").first().innerText()).trim();
    expect(number).toMatch(/^TKT-\d+$/);
    // Since issue #383 the title ends with the help desk name, "Help desk" until
    // an administrator configures the organization.
    await expect(page).toHaveTitle(`${number} · ${title} · Help desk`);

    // The editable title never clips silently: since issue #544 it is a
    // textarea that wraps a long title, and it keeps the whole value in its
    // title attribute.
    const input = page.locator("#ticket-title");
    await expect(input).toHaveJSProperty("tagName", "TEXTAREA");
    await expect(input).toHaveValue(title);
    await expect(input).toHaveAttribute("title", title);
    const fits = await input.evaluate(
      (el) => el.scrollWidth <= el.clientWidth + 1 && el.scrollHeight <= el.clientHeight + 1,
    );
    expect(fits, "the whole title shows inside its field").toBe(true);
    // The wrapped title keeps its pencil at the top right of the title block.
    const titleBox = await input.boundingBox();
    const pencilBox = await page.getByRole("button", { name: "Edit title" }).boundingBox();
    if (!titleBox || !pencilBox) throw new Error(`no title or pencil box at ${page.url()}`);
    expect(titleBox.height, "the long title wraps").toBeGreaterThan(40);
    expect(
      pencilBox.x - (titleBox.x + titleBox.width),
      "the pencil follows the title",
    ).toBeLessThanOrEqual(12);
    expect(
      pencilBox.x - (titleBox.x + titleBox.width),
      "the pencil follows the title",
    ).toBeGreaterThanOrEqual(0);
    expect(pencilBox.y, "the pencil sits on the title's first line").toBeLessThan(titleBox.y + 20);

    // Issue #544: the first keystroke reveals Save in a place kept for it, so
    // the field keeps its width and nothing below the title moves.
    const below = page.locator("#ticket-detail .detail-meta");
    const field = await input.boundingBox();
    const meta = await below.boundingBox();
    await input.press("End");
    await input.pressSequentially("x");
    await expect(page.locator("#ticket-detail .title-save")).toBeVisible();
    expect(await input.boundingBox(), "the title field keeps its box").toEqual(field);
    expect(await below.boundingBox(), "the line under the title stays put").toEqual(meta);
    await input.press("Escape");
    await expect(input).toHaveValue(title);

    // S3: the description keeps the breaks the author typed.
    const rendered = page.locator("#ticket-detail .ticket-description");
    await expect(rendered).toHaveText(description);
    const metrics = await rendered.evaluate((el) => {
      const style = getComputedStyle(el);
      return {
        whiteSpace: style.whiteSpace,
        lineHeight: Number.parseFloat(style.lineHeight),
        height: el.getBoundingClientRect().height,
      };
    });
    expect(metrics.whiteSpace, "the description must render its authored line breaks").toBe(
      "pre-line",
    );
    expect(Number.isFinite(metrics.lineHeight), "the line height must be a length").toBe(true);
    expect(
      metrics.height,
      `three authored lines must occupy at least three line boxes, got ${metrics.height}px at ${metrics.lineHeight}px each`,
    ).toBeGreaterThanOrEqual(metrics.lineHeight * 2.5);
  });

  test("a short title keeps its pencil and state pill beside it, and Save takes no room on its row", async ({
    page,
    browser,
  }) => {
    // Issue #544: the hidden Save once kept its width inline, leaving a gap of about 60px
    // between a short title and its state pill. Save now sits at the end of the line above
    // the title, so the pill follows the title at every width and the first keystroke
    // moves neither the title's row, the pill's nor the line under them. The pencil that
    // says the title is editable sits between them: title, pencil, pill, each 0-12px
    // after the previous one, and it focuses the field with the caret at the end.
    await page.setViewportSize({ width: 1280, height: 800 });
    await loginAsSeeded(page);
    const title = "Battery swollen " + Date.now().toString(36).slice(-4);
    const id = await createTicketViaUi(page, {
      title,
      description: "short title probe",
      category: "General",
      priority: "high",
    });
    for (const width of [1440, 390]) {
      await page.setViewportSize({ width, height: width <= 640 ? 844 : 900 });
      await page.goto(base() + `/tickets/${id}`);
      const field = page.locator("#ticket-title");
      const pencil = page.getByRole("button", { name: "Edit title", exact: true });
      const pill = page.locator("#ticket-detail .detail-state");
      const save = page.locator("#ticket-detail .title-save");
      await expect(field).toHaveValue(title);
      await expect(save).toBeHidden();
      const fieldBox = await field.boundingBox();
      const pencilBox = await pencil.boundingBox();
      const pillBox = await pill.boundingBox();
      if (!fieldBox || !pencilBox || !pillBox) {
        throw new Error(`no title, pencil or pill box @ ${width}px`);
      }
      const hit = width <= 640 ? 44 : 24;
      expect(pencilBox.width, `the pencil's hit area @ ${width}px`).toBeGreaterThanOrEqual(hit);
      expect(pencilBox.height, `the pencil's hit area @ ${width}px`).toBeGreaterThanOrEqual(hit);
      for (const [name, gap] of [
        ["the pencil follows the title", pencilBox.x - (fieldBox.x + fieldBox.width)],
        ["the pill follows the pencil", pillBox.x - (pencilBox.x + pencilBox.width)],
      ] as const) {
        expect(gap, `${name} @ ${width}px`).toBeGreaterThanOrEqual(0);
        expect(gap, `${name} @ ${width}px`).toBeLessThanOrEqual(12);
      }
      for (const [name, box] of [
        ["pencil", pencilBox],
        ["pill", pillBox],
      ] as const) {
        const middle = box.y + box.height / 2;
        expect(middle, `the ${name} shares the title's row @ ${width}px`).toBeGreaterThan(
          fieldBox.y,
        );
        expect(middle, `the ${name} shares the title's row @ ${width}px`).toBeLessThan(
          fieldBox.y + fieldBox.height,
        );
      }
      await pencil.click();
      await expect(field).toBeFocused();
      expect(
        await field.evaluate((el: HTMLTextAreaElement) => [el.selectionStart, el.selectionEnd]),
        `the pencil puts the caret at the end @ ${width}px`,
      ).toEqual([title.length, title.length]);

      const meta = await page.locator("#ticket-detail .detail-meta").boundingBox();
      await field.press("End");
      await field.pressSequentially("x");
      await expect(save, `Save shows on the first keystroke @ ${width}px`).toBeVisible();
      // The field grows by one letter and the pill with it; neither changes row.
      const typed = await field.boundingBox();
      expect(typed?.y, `the title keeps its row @ ${width}px`).toBe(fieldBox.y);
      expect(typed?.height, `the title keeps its height @ ${width}px`).toBe(fieldBox.height);
      expect((await pill.boundingBox())?.y, `the pill keeps its row @ ${width}px`).toBe(pillBox.y);
      expect(
        await page.locator("#ticket-detail .detail-meta").boundingBox(),
        `the line under the title stays put @ ${width}px`,
      ).toEqual(meta);
      const saveBox = await save.boundingBox();
      expect(
        saveBox && saveBox.x + saveBox.width,
        `Save inside the viewport @ ${width}px`,
      ).toBeLessThanOrEqual(width);
      expect(
        saveBox && saveBox.y + saveBox.height,
        `Save stays above the title text @ ${width}px`,
      ).toBeLessThanOrEqual(fieldBox.y + 8);
      await field.press("Escape");
      await expect(save).toBeHidden();
    }

    // Without scripting the pencil would do nothing, so it is not drawn; the
    // field is still reachable by itself.
    const noScript = await browser.newContext({
      javaScriptEnabled: false,
      storageState: await page.context().storageState(),
    });
    const plain = await noScript.newPage();
    await plain.goto(base() + `/tickets/${id}`);
    await expect(plain.locator("#ticket-title")).toBeVisible();
    await expect(plain.locator("#ticket-detail .title-pencil")).toBeHidden();
    await noScript.close();
  });

  test("comment form hidden on closed states; requester-owned close blocked", async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    const obs = collectObservability(page);
    await loginAsSeeded(page);
    const title = "Closed comment probe " + Date.now().toString(36).slice(2, 8);
    const id = await createTicketViaUi(page, {
      title,
      description: "detail probe",
      category: "General",
      priority: "high",
    });

    // Drive ticket to resolved via transitions new → in_progress → resolved
    for (const target of ["in_progress", "resolved"] as const) {
      await page.goto(base() + `/tickets/${id}`);
      await expect(page.locator("#ticket-detail")).toBeVisible();
      await expect(page.locator("#ticket-detail .detail-actions")).toBeVisible();
      const resp = await assertHtmxSwap(
        page,
        async () => {
          await applyTransition(page, target);
        },
        {
          endpoint: `/tickets/${id}/transition`,
          method: "POST",
          expectedStatus: 200,
          hxTarget: "#ticket-detail",
        },
      );
      expect(resp.status()).toBe(200);
    }
    await page.goto(base() + `/tickets/${id}`);
    await expect(page.getByText("Resolved").first()).toBeVisible({ timeout: 10_000 });
    const beforeTimeline = await page.locator("#timeline").textContent();
    // The ticket requester (the creating admin here) keeps the comment form in
    // resolved via the requester carve-out (issue #55); non-requesters do not.
    await expect(page.getByLabel(/comment body/i)).toHaveCount(1);
    await page.reload();
    const afterTimeline = await page.locator("#timeline").textContent();
    expect(afterTimeline).toEqual(beforeTimeline);

    // A requester-owned resolved ticket can no longer be closed via the
    // state transition (issue #55 closure gate): the Move-to control offers
    // only the reopen (in_progress), never `closed`, and the state stays
    // resolved until the requester confirms. Direct-POST rejection (403) is
    // exhaustively covered by Go tests (see spec header note).
    await page.goto(base() + `/tickets/${id}`);
    // The closure gate keeps the header from offering Close: the closed target
    // is dropped from the rendered actions for every actor.
    await expect(
      page.locator(
        '#ticket-detail .detail-actions form.detail-action:has(input[name="to"][value="closed"])',
      ),
    ).toHaveCount(0);
    // The requester keeps the comment form (carve-out); only the transition
    // to closed is blocked. The comment form stays for the requester.
    await expect(page.getByLabel(/comment body/i)).toHaveCount(1);
    // State badge stays resolved (no silent closure).
    await expect(page.getByText("Resolved").first()).toBeVisible({ timeout: 10_000 });

    // Cancelled state: create a fresh ticket and cancel from new
    const cancelTitle = "Cancel probe " + Date.now().toString(36).slice(2, 8);
    const cancelId = await createTicketViaUi(page, {
      title: cancelTitle,
      description: "detail probe",
      category: "General",
      priority: "high",
    });
    await page.goto(base() + `/tickets/${cancelId}`);
    // Issue #541: the header button says what it does, keeps the outlined red
    // style, and asks for confirmation with a reason before anything is posted.
    const cancelButton = transitionAction(page, "cancelled");
    await expect(cancelButton).toHaveText("Cancel ticket");
    await expect(cancelButton).toHaveClass(/\bdanger\b/);
    const cancelDialog = page.locator("#ticket-cancel-dialog");
    const cancelPosts: string[] = [];
    const recordCancelPost = (request: Request) => {
      if (request.method() === "POST" && request.url().endsWith(`/tickets/${cancelId}/transition`))
        cancelPosts.push(request.url());
    };
    page.on("request", recordCancelPost);
    await cancelButton.click();
    await expect(cancelDialog).toBeVisible();
    await expect(cancelDialog.locator("h2")).toHaveText("Cancel ticket");
    await expect(page.locator("#ticket-cancel-dialog-copy")).toHaveText(
      "The ticket closes unsolved and Alice Admin will see the reason.",
    );
    await expect(page.locator('label[for="cancel-reason"]')).toHaveText("Reason");
    await expect(page.locator("#cancel-reason")).toBeFocused();
    await expect(page.locator("#cancel-reason")).toHaveAttribute("required", "");
    // The confirm button is the solid destructive one; the way out is "Keep
    // ticket", so the dialog never shows two "Cancel" buttons.
    const confirmCancel = cancelDialog.locator("button[data-cancel-confirm]");
    await expect(confirmCancel).toHaveText("Cancel ticket");
    const confirmFill = await confirmCancel.evaluate((el) => getComputedStyle(el).backgroundColor);
    const outlinedFill = await cancelButton.evaluate((el) => getComputedStyle(el).backgroundColor);
    expect(confirmFill, "the confirm button is filled, the header one outlined").not.toBe(
      outlinedFill,
    );
    await cancelDialog.getByRole("button", { name: "Keep ticket" }).click();
    await expect(cancelDialog).toBeHidden();
    await expect(cancelButton).toBeFocused();
    page.removeListener("request", recordCancelPost);
    expect(cancelPosts, "opening and dismissing the dialog posts nothing").toEqual([]);
    const cancelReason = "Duplicate of the ERP outage ticket.";
    {
      const resp = await assertHtmxSwap(
        page,
        async () => {
          await applyTransition(page, "cancelled", cancelReason);
        },
        {
          endpoint: `/tickets/${cancelId}/transition`,
          method: "POST",
          expectedStatus: 200,
          hxTarget: "#ticket-detail",
        },
      );
      expect(resp.status()).toBe(200);
    }
    await expect(page.locator("#ticket-detail")).toBeVisible();
    await page.goto(base() + `/tickets/${cancelId}`);
    await expect(page.getByText("Cancelled").first()).toBeVisible({ timeout: 10_000 });
    await expect(page.getByLabel(/comment body/i)).toHaveCount(0);
    // Activity: a red card — the agent's name, their You pill and the action
    // in its head, the typed reason as its body (issue #541).
    const cancelledEntry = page.locator("#timeline .timeline-act", {
      hasText: "cancelled the ticket",
    });
    await expect(cancelledEntry.locator(".narrative")).toHaveText(
      `${seededCredentials.name} You cancelled the ticket`,
    );
    await expect(cancelledEntry.locator(".timeline-body")).toHaveText(cancelReason);
    await expectActionCard(cancelledEntry, "red");
    // Issue #542: the cancelled ticket's Steps panel says the workflow ended
    // because the ticket was cancelled, with no progress bar and its unrun
    // step unticked.
    const cancelledSteps = page.locator("#workflow-pending");
    await expect(cancelledSteps.locator(".workflow-checklist-count")).toHaveText(
      "Workflow ended · ticket cancelled",
    );
    await expect(cancelledSteps.getByRole("progressbar")).toHaveCount(0);
    await expect(cancelledSteps.locator(".workflow-checklist-step.is-next")).toHaveCount(1);
    // A cancelled ticket offers Reopen through the existing reason dialog.
    await expect(transitionAction(page, "in_progress")).toHaveText("Reopen");
    await expectReopenRefusedInDialog(page, cancelId, obs.consoleErrors);
    await expect(page.locator(".detail-state .badge")).toHaveText("Cancelled");
    // Read-only tickets still offer the same per-user order control, without
    // accidentally reintroducing a composer in either direction.
    for (const order of ["oldest", "newest"]) {
      await assertHtmxSwap(page, () => page.locator(".detail-order button").click(), {
        endpoint: `/tickets/${cancelId}/timeline-order`,
        method: "POST",
        expectedStatus: 200,
        hxTarget: "#ticket-detail",
      });
      await expect(page.locator('.detail-order input[name="order"]')).toHaveValue(
        order === "oldest" ? "newest" : "oldest",
      );
      await expect(page.getByLabel(/comment body/i)).toHaveCount(0);
      await expect(page.locator(".detail-state .badge")).toHaveText("Cancelled");
    }
    await assertHtmxSwap(
      page,
      async () => {
        await applyTransition(page, "in_progress", "Not a duplicate after all.");
      },
      {
        endpoint: `/tickets/${cancelId}/transition`,
        method: "POST",
        expectedStatus: 200,
        hxTarget: "#ticket-detail",
      },
    );
    await expect(page.locator(".detail-state .badge")).toHaveText("In Progress");
    await expect(transitionAction(page, "cancelled")).toHaveText("Cancel ticket");
    // Issue #542: any reopen voids the workflow; the ticket is handled by hand
    // with Resolve and Put on hold in the header.
    await expect(page.locator("#workflow-pending .workflow-checklist-count")).toHaveText(
      "Workflow ended · handled manually",
    );
    await expect(transitionAction(page, "resolved")).toHaveText("Resolve");
    await expect(
      page.locator("#ticket-detail .detail-actions").getByRole("button", { name: "Put on hold" }),
    ).toBeVisible();

    await assertCanonicalScreen(page, {
      viewport: 1280,
      label: "ticket detail comment rejection visible",
      url: page.url(),
      role: "root",
      consoleErrors: obs.consoleErrors,
      pageErrors: obs.pageErrors,
      failedRequests: obs.failedRequests,
      failedResponses: obs.failedResponses,
    });
  });

  test("a closed ticket reopens from Move to once the reason is revealed and applied", async ({
    page,
  }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await loginAsSeeded(page);
    const title = "Reopen probe " + Date.now().toString(36).slice(2, 8);
    const id = await createTicketViaUi(page, {
      title,
      description: "closed reopen reason journey",
      category: "General",
      priority: "high",
    });

    // Drive the ticket to resolved, then the requester (the creating admin)
    // confirms, which is the only UI path to `closed`.
    for (const target of ["in_progress", "resolved"] as const) {
      await page.goto(base() + `/tickets/${id}`);
      await expect(page.locator("#ticket-detail .detail-actions")).toBeVisible();
      const resp = await assertHtmxSwap(
        page,
        async () => {
          await applyTransition(page, target);
        },
        {
          endpoint: `/tickets/${id}/transition`,
          method: "POST",
          expectedStatus: 200,
          hxTarget: "#ticket-detail",
        },
      );
      expect(resp.status()).toBe(200);
    }
    // Issue #542: the reopen from Resolved needs a reason on the server too.
    await page.goto(base() + `/tickets/${id}`);
    await expectReopenRefusedInDialog(page, id);
    await expect(page.locator(".detail-state .badge")).toHaveText("Resolved");
    await page.goto(base() + `/tickets/${id}`);
    const confirmBtn = page.getByRole("button", { name: /Yes, close ticket/i });
    await expect(confirmBtn).toBeVisible();
    await assertHtmxSwap(
      page,
      async () => {
        await confirmBtn.click();
      },
      {
        endpoint: `/tickets/${id}/confirmation`,
        method: "POST",
        expectedStatus: 200,
        hxTarget: "#ticket-detail",
      },
    );
    await expect(page.getByText("Closed").first()).toBeVisible({ timeout: 10_000 });

    // On a closed ticket the only header action is the reason-requiring reopen
    // (`in_progress`). Its dialog appears and carries a REQUIRED reason: the
    // button never posts until the reason is typed and submitted.
    const reasonOpener = transitionAction(page, "in_progress");
    await expect(reasonOpener).toBeVisible();
    await expect(reasonOpener).toHaveText("Reopen");
    const dialog = page.locator("#ticket-transition-dialog");
    await expect(dialog).toBeHidden();
    await reasonOpener.click();
    await expect(dialog).toBeVisible();
    await expect(dialog.getByRole("heading", { level: 2 })).toHaveText("Reopen ticket");
    await expect(dialog.locator("#ticket-transition-dialog-copy")).toHaveText(
      "Everyone who can view the ticket will see the reason in Activity.",
    );
    const reason = dialog.getByLabel("Reason", { exact: true });
    await expect(reason).toBeFocused();
    await expect(reason).not.toHaveAttribute("placeholder");
    await expect(reason).toHaveAttribute("required", "");
    // Escape closes it and hands the focus back, without a request.
    await page.keyboard.press("Escape");
    await expect(dialog).toBeHidden();
    await expect(reasonOpener).toBeFocused();
    await expectReopenRefusedInDialog(page, id);
    await expect(page.getByText("Closed").first()).toBeVisible();

    // The reopen swap changes the header by design: a closed ticket renders an
    // h1, an editable in_progress ticket renders the title form. That is the
    // one swap where assertHtmxSwap's "unchanged h1 chrome" clause cannot
    // hold, so prove the same HTMX contract inline and assert the header change
    // as the visible domain result.
    const navigations: string[] = [];
    const navigationHandler = (request: Request) => {
      if (request.isNavigationRequest() && request.frame() === page.mainFrame()) {
        navigations.push(request.url());
      }
    };
    const reopenReason = `Customer replied ${Date.now().toString(36).slice(2, 6)}`;
    page.on("request", navigationHandler);
    try {
      const urlBefore = page.url();
      const detailBefore = await page.locator("#ticket-detail").innerHTML();
      const transitionResponse = page.waitForResponse(
        (response) =>
          response.request().method() === "POST" &&
          response.request().headers()["hx-request"] === "true" &&
          new URL(response.url()).pathname === `/tickets/${id}/transition`,
      );
      await reasonOpener.click();
      await expect(dialog).toBeVisible();
      await page.locator("#state-reason").fill(reopenReason);
      await dialog.locator('button[type="submit"]').click();
      const response = await transitionResponse;
      expect(response.status()).toBe(200);
      await expect.poll(() => page.locator("#ticket-detail").innerHTML()).not.toBe(detailBefore);
      expect(page.url()).toBe(urlBefore);
      expect(navigations, "the reopen swap must not navigate the main frame").toEqual([]);
      await expect(page.getByText("In Progress").first()).toBeVisible({ timeout: 10_000 });
      await expect(page.locator("#ticket-title")).toBeVisible();
      await expect(page.locator("#timeline")).toContainText(reopenReason);
    } finally {
      page.removeListener("request", navigationHandler);
    }

    // The reopen and its reason survive a reload, and the reopen voided the
    // workflow (issue #542).
    await page.reload();
    await expect(page.getByText("In Progress").first()).toBeVisible({ timeout: 10_000 });
    await expect(page.locator("#timeline")).toContainText(reopenReason);
    await expect(page.locator("#workflow-pending .workflow-checklist-count")).toHaveText(
      "Workflow ended · handled manually",
    );
  });

  test("priority change via HTMX swap updates #ticket-detail without full navigation", async ({
    page,
  }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    const obs = collectObservability(page);
    await loginAsSeeded(page);
    const id = await createTicketViaUi(page, {
      title: "HTMX probe " + Date.now().toString(36).slice(2, 8),
      description: "detail probe",
      category: "General",
      priority: "high",
    });
    await page.goto(base() + `/tickets/${id}`);
    await expect(page.locator("#ticket-detail")).toBeVisible();
    // Complementary evidence: hx-post targeting #ticket-detail exists
    const hxForms = page.locator('[hx-post][hx-target="#ticket-detail"]');
    await expect(hxForms.first()).toBeVisible();

    await expect(pickerButton(page, "ticket-priority")).toBeVisible();

    const prioritySwap = await assertHtmxSwap(
      page,
      async () => {
        await applyPriority(page, "critical");
      },
      {
        endpoint: `/tickets/${id}/edit`,
        method: "POST",
        expectedStatus: 200,
        hxTarget: "#ticket-detail",
      },
    );

    // Issue #386 (S5): the picker replaced the explicit Apply, and the
    // maintainer's chosen option promises the same "Saved" confirmation the
    // other explicit-save surfaces show. Assert the swapped value AND the toast.
    await expect(pickerButton(page, "ticket-priority")).toContainText("Critical");
    expect(prioritySwap.headers()["x-save-feedback"]).toContain('"message":"Saved"');
    await expect(page.locator("#save-feedback")).toBeVisible();
    await expect(page.locator("#save-feedback .save-feedback-message")).toHaveText("Saved");

    await assertCanonicalScreen(page, {
      viewport: 1280,
      label: "ticket detail HTMX swap",
      url: page.url(),
      role: "root",
      consoleErrors: obs.consoleErrors,
      pageErrors: obs.pageErrors,
      failedRequests: obs.failedRequests,
      failedResponses: obs.failedResponses,
    });
  });

  test("typed comment survives a property apply that swaps #ticket-detail", async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await loginAsSeeded(page);
    const id = await createTicketViaUi(page, {
      title: "Comment draft probe " + Date.now().toString(36).slice(2, 8),
      description: "unsent comment survives a swap",
      category: "General",
      priority: "high",
    });
    await page.goto(base() + `/tickets/${id}`);

    const comment = page.getByLabel(/comment body/i);
    await expect(comment).toBeVisible();
    const draft = "unsent draft " + Date.now().toString(36);
    await comment.fill(draft);

    // Applying a property replaces the whole #ticket-detail fragment in place,
    // so the typed comment must be carried across that outerHTML swap.
    await assertHtmxSwap(
      page,
      async () => {
        await applyPriority(page, "critical");
      },
      {
        endpoint: `/tickets/${id}/edit`,
        method: "POST",
        expectedStatus: 200,
        hxTarget: "#ticket-detail",
      },
    );

    await expect(page.locator("#ticket-detail")).toContainText(/critical/i);
    await expect(page.getByLabel(/comment body/i)).toHaveValue(draft);
  });

  test("typed comment survives an apply that fails with a non-2xx response", async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await loginAsSeeded(page);
    const id = await createTicketViaUi(page, {
      title: "Comment draft failure probe " + Date.now().toString(36).slice(2, 8),
      description: "unsent comment survives a failed apply",
      category: "General",
      priority: "high",
    });
    await page.goto(base() + `/tickets/${id}`);

    const comment = page.getByLabel(/comment body/i);
    await expect(comment).toBeVisible();
    const draft = "unsent draft " + Date.now().toString(36);
    await comment.fill(draft);

    // A non-2xx reply must not cost the operator their draft. htmx does not
    // swap on an error status, so the fragment (and the typed text) stays put.
    await page.route(`**/tickets/${id}/edit`, (route) =>
      route.fulfill({ status: 500, contentType: "text/plain", body: "boom" }),
    );
    try {
      await Promise.all([
        page.waitForResponse(
          (response) =>
            response.request().method() === "POST" &&
            new URL(response.url()).pathname === `/tickets/${id}/edit`,
        ),
        applyPriority(page, "critical"),
      ]);
    } finally {
      await page.unroute(`**/tickets/${id}/edit`);
    }

    await expect(page.getByLabel(/comment body/i)).toHaveValue(draft);
  });

  test("an internal draft keeps its visibility across a priority apply", async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await loginAsSeeded(page);
    const id = await createTicketViaUi(page, {
      title: "Internal draft priority " + Date.now().toString(36).slice(2, 8),
      description: "internal draft survives a priority apply",
      category: "General",
      priority: "high",
    });
    await page.goto(base() + `/tickets/${id}`);

    const comment = page.getByLabel(/comment body/i);
    const internal = page.getByLabel("Internal comment", { exact: true });
    await expect(comment).toBeVisible();
    // The form defaults to public and re-renders unchecked; the author opts in.
    await expect(internal).not.toBeChecked();
    const draft = "internal draft " + Date.now().toString(36);
    await internal.check();
    await comment.fill(draft);

    await assertHtmxSwap(
      page,
      async () => {
        await applyPriority(page, "critical");
      },
      {
        endpoint: `/tickets/${id}/edit`,
        method: "POST",
        expectedStatus: 200,
        hxTarget: "#ticket-detail",
      },
    );

    await expect(page.locator("#ticket-detail")).toContainText(/critical/i);
    // #261 preserved the typed text; #308 preserves the selected visibility too.
    await expect(page.getByLabel(/comment body/i)).toHaveValue(draft);
    await expect(page.getByLabel("Internal comment", { exact: true })).toBeChecked();
    // Applying a property is not posting the comment: nothing was stored.
    await expect(page.locator("#timeline")).not.toContainText(draft);
  });

  test("picking another assignee asks for a reason and Activity shows it on an accent card", async ({
    page,
  }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    const obs = collectObservability(page);
    await loginAsSeeded(page);
    const suffix = Date.now().toString(36).slice(2, 8);
    const longName = `Eva Agente Con Un Nombre Bastante Largo Para Probar ${suffix}`;
    await createUserAsAdmin(page, {
      name: longName,
      email: `eva-${suffix}@tkt.test`,
      password: "Secret123!42",
    });
    await grantUserRole(page, longName, "agent");
    const id = await createTicketViaUi(page, {
      title: "Reassign probe " + suffix,
      description: "reassignment asks why",
      category: "General",
      priority: "high",
    });
    await page.goto(base() + `/tickets/${id}`);
    const assignPath = `/tickets/${id}/assign`;

    // Assigning a ticket that has no assignee keeps saving directly.
    await assertHtmxSwap(page, () => applyAssignee(page, "Alice Admin"), {
      endpoint: assignPath,
      method: "POST",
      expectedStatus: 200,
      hxTarget: "#ticket-detail",
    });
    await expect(pickerButton(page, "assign-user")).toContainText("Alice Admin");

    // Choosing another person does not save: it opens "Reassign ticket" with
    // From / To rows and a required reason, and posts nothing.
    const assignPosts: string[] = [];
    const recordAssignPost = (request: Request) => {
      if (request.method() === "POST" && new URL(request.url()).pathname === assignPath)
        assignPosts.push(request.url());
    };
    page.on("request", recordAssignPost);
    await applyAssignee(page, longName);
    const dialog = page.locator("#ticket-reassign-dialog");
    await expect(dialog).toBeVisible();
    page.removeListener("request", recordAssignPost);
    expect(assignPosts, "picking another person must not post yet").toEqual([]);
    await expect(dialog.locator("h2")).toHaveText("Reassign ticket");
    await expect(page.locator("#ticket-reassign-dialog-copy")).toHaveText(
      "Everyone who can view the ticket will see the reason in Activity.",
    );
    const rows = dialog.locator(".reassign-row");
    await expect(rows.nth(0).locator("dt")).toHaveText("From");
    await expect(rows.nth(0).locator(".reassign-name")).toHaveText("Alice Admin");
    await expect(rows.nth(1).locator("dt")).toHaveText("To");
    const toName = rows.nth(1).locator(".reassign-name");
    await expect(toName).toHaveText(longName);
    await expect(rows.nth(1).locator(".person-mark")).toHaveText("E" + suffix[0].toUpperCase());
    // A long name stays on one line and truncates with an ellipsis.
    const truncation = await toName.evaluate((el) => {
      const style = getComputedStyle(el);
      return {
        ellipsis: style.textOverflow,
        nowrap: style.whiteSpace,
        clipped: el.scrollWidth > el.clientWidth,
      };
    });
    expect(truncation).toEqual({ ellipsis: "ellipsis", nowrap: "nowrap", clipped: true });
    const reason = page.locator("#reassign-reason");
    await expect(reason).toBeFocused();
    await expect(reason).toHaveAttribute("required", "");
    await expect(page.locator('label[for="reassign-reason"]')).toHaveText("Reason");

    // Escape behaves like Cancel: the dialog closes without a request and the
    // focus returns to the assignee picker that opened it, never the body.
    page.on("request", recordAssignPost);
    await page.keyboard.press("Escape");
    await expect(dialog).toBeHidden();
    await expect(page.locator("#assign-user")).toBeFocused();
    page.removeListener("request", recordAssignPost);
    expect(assignPosts, "Escape must not post").toEqual([]);
    await expect(pickerButton(page, "assign-user")).toContainText("Alice Admin");
    await applyAssignee(page, longName);
    await expect(dialog).toBeVisible();
    await expect(reason).toBeFocused();

    // A server refusal is shown inside the dialog with the server's message,
    // read as a sentence.
    await reason.fill("   ");
    await assertHtmxSwap(page, () => dialog.getByRole("button", { name: "Reassign" }).click(), {
      endpoint: assignPath,
      method: "POST",
      expectedStatus: 422,
      hxTarget: "#ticket-detail",
    });
    const refused = page.locator("#ticket-reassign-dialog");
    await expect(refused).toBeVisible();
    // The refusal reopens it as the modal, not as an inline open dialog.
    await expect.poll(() => refused.evaluate((el) => el.matches(":modal"))).toBe(true);
    await expect(page.locator("#reassign-reason")).toBeFocused();
    await expect(refused.locator(".hold-dialog-error")).toHaveText(
      "A reason is required to reassign the ticket.",
    );
    await expect(refused.locator(".reassign-row").nth(1).locator(".reassign-name")).toHaveText(
      longName,
    );
    await expect(pickerButton(page, "assign-user")).toContainText("Alice Admin");

    const why = "Eva covers HR onboarding this week.";
    await page.locator("#reassign-reason").fill(why);
    await assertHtmxSwap(page, () => refused.getByRole("button", { name: "Reassign" }).click(), {
      endpoint: assignPath,
      method: "POST",
      expectedStatus: 200,
      hxTarget: "#ticket-detail",
    });
    await expect(page.locator("#ticket-reassign-dialog")).toBeHidden();
    await expect(pickerButton(page, "assign-user")).toContainText(longName);
    const entry = page.locator("#timeline .timeline-act", { hasText: "reassigned the ticket" });
    await expect(entry.locator(".narrative")).toHaveText(
      `${seededCredentials.name} You reassigned the ticket to ${longName}`,
    );
    await expect(entry.locator(".timeline-value")).toHaveText(longName);
    await expect(entry.locator(".timeline-body")).toHaveText(why);
    // An accent card (issue #541): the typed text is the body, in the body's
    // ink, set apart from the muted sentence in the tinted head.
    await expectActionCard(entry, "accent");
    const colors = await entry.evaluate((el) => ({
      sentence: getComputedStyle(el.querySelector(".timeline-action") as Element).color,
      body: getComputedStyle(el.querySelector(".timeline-body") as Element).color,
    }));
    expect(colors.body).not.toBe(colors.sentence);
    // At 390px the action phrase drops to its own line under the name while
    // the time stays top right.
    await page.setViewportSize({ width: 390, height: 844 });
    const narrow = await entry.evaluate((el) => {
      const rect = (selector: string) =>
        (el.querySelector(selector) as Element).getBoundingClientRect();
      return {
        actorBottom: rect(".timeline-actor").bottom,
        actionTop: rect(".timeline-action").top,
        whenTop: rect(".when").top,
        headTop: rect(".timeline-entry-head").top,
        whenRight: rect(".when").right,
        headRight: rect(".timeline-entry-head").right,
      };
    });
    expect(
      narrow.actionTop,
      "the action phrase sits under the name at 390px",
    ).toBeGreaterThanOrEqual(narrow.actorBottom - 1);
    expect(narrow.whenTop - narrow.headTop, "the time stays at the top of the head").toBeLessThan(
      12,
    );
    expect(narrow.headRight - narrow.whenRight, "the time stays at the right").toBeLessThan(16);
    // The card itself fits the phone: no overflow inside it and no part of it
    // past the viewport (the page-wide check is left to the canonical screens,
    // because this journey's deliberately long name also sits in the picker).
    const fit = await entry.evaluate((el) => ({
      scroll: el.scrollWidth,
      client: el.clientWidth,
      right: el.getBoundingClientRect().right,
    }));
    expect(fit.scroll, "the card's content fits its box at 390px").toBeLessThanOrEqual(fit.client);
    expect(fit.right, "the card stays inside the 390px viewport").toBeLessThanOrEqual(390);
    await page.setViewportSize({ width: 1280, height: 800 });

    // The deliberate 422 above is a logged console error; only the swap
    // itself is checked here, so the baseline ignores that one response.
    expect(obs.pageErrors).toEqual([]);
  });

  test("an agent who reassigns their own ticket lands on their list without a toast", async ({
    page,
  }) => {
    // Issue #541: the reassignment takes the ticket out of the agent's reach.
    // It is committed, so the agent is never told it failed: htmx follows the
    // server's HX-Redirect to /tickets, with no toast (reserved for saving
    // configuration) and no error banner.
    await page.setViewportSize({ width: 1280, height: 800 });
    const obs = collectObservability(page);
    await loginAsSeeded(page);
    const suffix = Date.now().toString(36).slice(2, 8);
    const brunoName = `Bruno Agente ${suffix}`;
    const brunoEmail = `bruno-${suffix}@tkt.test`;
    const password = "Secret123!42";
    const evaName = `Eva Agente ${suffix}`;
    await createUserAsAdmin(page, { name: brunoName, email: brunoEmail, password });
    await grantUserRole(page, brunoName, "agent");
    await createUserAsAdmin(page, { name: evaName, email: `eva2-${suffix}@tkt.test`, password });
    await grantUserRole(page, evaName, "agent");
    const id = await createTicketViaUi(page, {
      title: "Handoff probe " + suffix,
      description: "an agent hands their ticket over",
      category: "General",
      priority: "medium",
    });
    await page.goto(base() + `/tickets/${id}`);
    await pickAssignee(page, brunoName);
    await expect(pickerButton(page, "assign-user")).toContainText(brunoName);
    await logout(page);

    await loginAs(page, brunoEmail, password);
    await page.goto(base() + `/tickets/${id}`);
    await applyAssignee(page, evaName);
    const dialog = page.locator("#ticket-reassign-dialog");
    await expect(dialog).toBeVisible();
    await page.locator("#reassign-reason").fill("Eva covers HR onboarding this week.");
    const answer = page.waitForResponse(
      (resp) =>
        resp.request().method() === "POST" &&
        new URL(resp.url()).pathname === `/tickets/${id}/assign`,
    );
    await dialog.getByRole("button", { name: "Reassign" }).click();
    const response = await answer;
    expect(response.request().headers()["hx-request"]).toBe("true");
    expect(response.status()).toBe(200);
    expect(response.headers()["hx-redirect"]).toBe("/tickets");

    // A full navigation to the agent's list, not a swap or an error.
    await expect(page).toHaveURL(new RegExp(`${base()}/tickets$`));
    await expect(page.locator("#ticket-detail")).toHaveCount(0);
    await expect(page.locator("#save-feedback")).toBeHidden();
    await expect(page.locator(".error-banner, [role='alert']")).toHaveCount(0);
    await expect(page.getByText("Unable to save changes. Please try again.")).toHaveCount(0);
    expect(obs.pageErrors).toEqual([]);

    // The change is saved: the administrator reads Eva as the assignee.
    await logout(page);
    await loginAsSeeded(page);
    await page.goto(base() + `/tickets/${id}`);
    await expect(pickerButton(page, "assign-user")).toContainText(evaName);
  });

  test("an internal draft keeps its visibility across an assignee apply", async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await loginAsSeeded(page);
    const id = await createTicketViaUi(page, {
      title: "Internal draft assignee " + Date.now().toString(36).slice(2, 8),
      description: "internal draft survives an assignee apply",
      category: "General",
      priority: "high",
    });
    await page.goto(base() + `/tickets/${id}`);

    await expect(pickerButton(page, "assign-user")).toBeVisible();
    const comment = page.getByLabel(/comment body/i);
    const internal = page.getByLabel("Internal comment", { exact: true });
    const draft = "internal draft " + Date.now().toString(36);
    await internal.check();
    await comment.fill(draft);

    // The first candidate the picker offers that the ticket does not hold yet.
    const target = (await currentAssignee(page)) === "Unassigned" ? "Alice Admin" : "Admin";
    await assertHtmxSwap(
      page,
      async () => {
        await applyAssignee(page, target);
      },
      {
        endpoint: `/tickets/${id}/assign`,
        method: "POST",
        expectedStatus: 200,
        hxTarget: "#ticket-detail",
      },
    );

    // Re-resolve after the swap: the fragment was replaced in place.
    await expect(pickerButton(page, "assign-user")).toContainText(target);
    await expect(page.getByLabel(/comment body/i)).toHaveValue(draft);
    await expect(page.getByLabel("Internal comment", { exact: true })).toBeChecked();
    await expect(page.locator("#timeline")).not.toContainText(draft);
  });

  test("a failed apply preserves the internal draft and its visibility", async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await loginAsSeeded(page);
    const id = await createTicketViaUi(page, {
      title: "Internal draft failure " + Date.now().toString(36).slice(2, 8),
      description: "internal draft survives a failed apply",
      category: "General",
      priority: "high",
    });
    await page.goto(base() + `/tickets/${id}`);

    const comment = page.getByLabel(/comment body/i);
    const internal = page.getByLabel("Internal comment", { exact: true });
    const draft = "internal draft " + Date.now().toString(36);
    await internal.check();
    await comment.fill(draft);

    // A non-2xx reply must not cost the operator their draft or its visibility.
    await page.route(`**/tickets/${id}/edit`, (route) =>
      route.fulfill({ status: 500, contentType: "text/plain", body: "boom" }),
    );
    try {
      await Promise.all([
        page.waitForResponse(
          (response) =>
            response.request().method() === "POST" &&
            new URL(response.url()).pathname === `/tickets/${id}/edit`,
        ),
        applyPriority(page, "critical"),
      ]);
    } finally {
      await page.unroute(`**/tickets/${id}/edit`);
    }

    await expect(page.getByLabel(/comment body/i)).toHaveValue(draft);
    await expect(page.getByLabel("Internal comment", { exact: true })).toBeChecked();
  });

  test("a public draft stays public after an unrelated apply", async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await loginAsSeeded(page);
    const id = await createTicketViaUi(page, {
      title: "Public draft probe " + Date.now().toString(36).slice(2, 8),
      description: "public draft survives a priority apply",
      category: "General",
      priority: "high",
    });
    await page.goto(base() + `/tickets/${id}`);

    const comment = page.getByLabel(/comment body/i);
    const internal = page.getByLabel("Internal comment", { exact: true });
    await expect(internal).not.toBeChecked();
    const draft = "public draft " + Date.now().toString(36);
    await comment.fill(draft);

    await assertHtmxSwap(
      page,
      async () => {
        await applyPriority(page, "critical");
      },
      {
        endpoint: `/tickets/${id}/edit`,
        method: "POST",
        expectedStatus: 200,
        hxTarget: "#ticket-detail",
      },
    );

    // The author never changed visibility: the draft stays public.
    await expect(page.getByLabel(/comment body/i)).toHaveValue(draft);
    await expect(page.getByLabel("Internal comment", { exact: true })).not.toBeChecked();

    const submitted = waitForExactPost(page, `/tickets/${id}/comments`);
    await Promise.all([
      submitted,
      page.locator("form:has(#comment-body)").getByRole("button", { name: "Reply" }).click(),
    ]);
    expect((await submitted).status()).toBe(303);
    await expect(page.locator("#timeline")).toContainText("added a comment");
    await expect(page.locator("#timeline .timeline-comment.internal")).toHaveCount(0);
    await expect(page.locator("#timeline .timeline-comment")).toContainText(draft);
  });

  test("a retained internal draft is stored internal and stays hidden from the requester", async ({
    page,
  }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await loginAsSeeded(page);
    const requesterEmail = `internal-visibility-${Date.now().toString(36).slice(2, 8)}@tkt.test`;
    const requesterPassword = "Secret123!42";
    await createUserAsAdmin(page, {
      name: "Rosa Requester",
      email: requesterEmail,
      password: requesterPassword,
    });
    await logout(page);
    await loginAs(page, requesterEmail, requesterPassword);
    const id = await createTicketViaUi(page, {
      title: "Internal visibility " + Date.now().toString(36).slice(2, 8),
      description: "internal draft visibility",
      category: "General",
      priority: "high",
    });
    await logout(page);
    await loginAsSeeded(page);
    await page.goto(base() + `/tickets/${id}`);

    const comment = page.getByLabel(/comment body/i);
    const internal = page.getByLabel("Internal comment", { exact: true });
    await expect(internal).toBeVisible();
    const draft = "internal note " + Date.now().toString(36);
    await internal.check();
    await comment.fill(draft);

    // Retain the draft through a real property apply, then publish it.
    await assertHtmxSwap(
      page,
      async () => {
        await applyPriority(page, "critical");
      },
      {
        endpoint: `/tickets/${id}/edit`,
        method: "POST",
        expectedStatus: 200,
        hxTarget: "#ticket-detail",
      },
    );
    await expect(page.getByLabel("Internal comment", { exact: true })).toBeChecked();
    await expect(page.getByLabel(/comment body/i)).toHaveValue(draft);

    const submitted = waitForExactPost(page, `/tickets/${id}/comments`);
    await Promise.all([
      submitted,
      page
        .locator("form:has(#comment-body)")
        .getByRole("button", { name: "Add internal note" })
        .click(),
    ]);
    expect((await submitted).status()).toBe(303);
    await expect(page.locator("#timeline .timeline-comment.internal")).toContainText(draft);
    await expect(page.locator("#timeline")).toContainText("added an internal comment");

    // The requester must never receive the internal body or its marker.
    await logout(page);
    await loginAs(page, requesterEmail, requesterPassword);
    await page.goto(base() + `/tickets/${id}`);
    await expect(page.locator("#ticket-detail")).toBeVisible();
    await expect(page.locator("#timeline")).not.toContainText(draft);
    await expect(page.locator("#timeline")).not.toContainText("added an internal comment");
    await expect(page.locator("#timeline .timeline-comment.internal")).toHaveCount(0);
  });

  test("a picker still saves with scripting disabled", async ({ browser }) => {
    // S5/L3: the options are real submit buttons, so the property changes
    // without a single line of script running. This context has JavaScript
    // switched off, which no other journey can prove.
    const context = await browser.newContext({ javaScriptEnabled: false });
    const page = await context.newPage();
    try {
      // The login form is a native POST, so signing in needs no script either.
      await page.goto(base() + "/login");
      await page.getByLabel(/email/i).fill("alice@example.com");
      await page.getByLabel(/password/i).fill("SuperSecret42!");
      await page.getByRole("button", { name: /log in|sign in/i }).click();
      await expect(page).toHaveURL(/\/tickets$/);
      // Fixture only: create the ticket over the same session with a plain form
      // post (the catalog picker page is script-only, so it cannot drive the
      // creation here). The journey itself — opening the ticket, picking, and
      // the resulting save — runs entirely through the no-script page.
      const categoryId = await page
        .goto(base() + "/tickets")
        .then(() =>
          page
            .locator('select[name="category_id"] option:not([value=""])')
            .first()
            .getAttribute("value"),
        );
      if (!categoryId) throw new Error(`no category to file the ticket under at ${page.url()}`);
      const created = await context.request.post(base() + "/tickets", {
        form: {
          title: `No-script picker ${Date.now()}`,
          description: "picked without scripts",
          category_id: categoryId,
          priority: "high",
        },
        maxRedirects: 0,
      });
      expect(created.status()).toBe(303);
      // The queue is server-rendered; its title link is the plain href a
      // no-script browser follows (the row-wide click is script-only).
      await page.goto(base() + "/tickets");
      const ticketHref = await page
        .locator('tr.queue-row a[href^="/tickets/"]')
        .first()
        .getAttribute("href");
      if (!ticketHref) throw new Error(`the created ticket is not in the queue at ${page.url()}`);
      await page.goto(new URL(ticketHref, page.url()).href);
      await expect(page.locator("#ticket-detail")).toBeVisible();
      const id = ticketId(page);

      // The picker's option list is rendered inline, so the pick is a plain
      // click on a submit button that posts its own field to the same route.
      const option = page.locator('#ticket-priority-options .listbox-option[value="low"]');
      await expect(option).toBeVisible();
      // The popover's own button is a script affordance and stays out of the way.
      await expect(pickerButton(page, "ticket-priority")).toBeHidden();
      // The script-only search field is hidden too: nothing invites typing into
      // a filter that cannot run.
      await expect(page.locator("#assign-user-options .listbox-search")).toBeHidden();

      await Promise.all([page.waitForNavigation(), option.click()]);
      await expect(page).toHaveURL(new RegExp(`/tickets/${id}$`));
      await expect(
        page.locator('#ticket-priority-options .listbox-option[aria-selected="true"]'),
      ).toContainText("Low");
      await expect(page.locator("#timeline")).toContainText("changed priority to Low");
    } finally {
      await context.close();
    }
  });

  test("a closed picker ignores the arrows and the wheel, and opening it changes nothing", async ({
    page,
  }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await loginAsSeeded(page);
    const id = await createTicketViaUi(page, {
      title: "Picker guard " + Date.now().toString(36).slice(2, 8),
      description: "a closed picker must stay inert",
      category: "General",
      priority: "high",
    });
    await page.goto(base() + `/tickets/${id}`);

    const assigneeButton = pickerButton(page, "assign-user");
    const priorityButton = pickerButton(page, "ticket-priority");
    await expect(assigneeButton).toBeVisible();
    await expect(priorityButton).toBeVisible();
    // The picker rests as a value on the card and draws its own hairline the
    // moment it is interactive (hover or expanded), so it never looks like dead
    // text. Read the computed value — no screenshot reveals a 1px border.
    await expect(priorityButton).toHaveCSS("border-top-color", "rgba(0, 0, 0, 0)");
    await priorityButton.hover();
    await expectHairlineBorder(priorityButton, "priority picker button on hover");
    await openPicker(page, "ticket-priority");
    await expectHairlineBorder(priorityButton, "priority picker button when expanded");
    await page.keyboard.press("Escape");

    // Every mutation the detail can make is recorded, so "nothing happened" is
    // evidence rather than an assumption.
    const posts: string[] = [];
    page.on("request", (request) => {
      if (request.method() === "POST") posts.push(new URL(request.url()).pathname);
    });

    // #232: no control carries a change-driven save. A bubbling `change` across
    // every input and button in the detail must not POST anything.
    await page.evaluate(() => {
      for (const control of document.querySelectorAll(
        "#ticket-detail input, #ticket-detail button",
      )) {
        control.dispatchEvent(new Event("change", { bubbles: true }));
      }
    });
    await page.waitForTimeout(300);
    expect(posts, "a change event alone must not mutate the ticket").toEqual([]);

    // The closed picker ignores the arrow keys: a native closed select moved
    // its selection on ArrowDown and fired change, which is exactly how a
    // ticket was reassigned by accident before #232.
    const assigneeBefore = await currentAssignee(page);
    const priorityBefore = await currentPriority(page);
    await assigneeButton.focus();
    await page.keyboard.press("ArrowDown");
    await page.keyboard.press("ArrowUp");
    await priorityButton.focus();
    await page.keyboard.press("ArrowDown");
    await page.waitForTimeout(300);
    expect(posts, "the arrow keys on a closed picker must not mutate the ticket").toEqual([]);
    expect(await currentAssignee(page)).toBe(assigneeBefore);
    expect(await currentPriority(page)).toBe(priorityBefore);
    await expect(picker(page, "assign-user").locator(".listbox-popover")).toBeHidden();
    await expect(picker(page, "ticket-priority").locator(".listbox-popover")).toBeHidden();

    // The wheel over a closed picker does nothing either.
    await assigneeButton.hover();
    await page.mouse.wheel(0, 240);
    await page.waitForTimeout(300);
    expect(posts, "the wheel on a closed picker must not mutate the ticket").toEqual([]);
    expect(await currentAssignee(page)).toBe(assigneeBefore);

    // Opening and closing changes nothing: no request, no value, no selection.
    await openPicker(page, "assign-user");
    await page.keyboard.press("Escape");
    await expect(picker(page, "assign-user").locator(".listbox-popover")).toBeHidden();
    await expect(assigneeButton).toHaveAttribute("aria-expanded", "false");
    await expect(assigneeButton).toBeFocused();
    await openPicker(page, "ticket-priority");
    await page.keyboard.press("Escape");
    await expect(priorityButton).toHaveAttribute("aria-expanded", "false");
    await expect(posts, "opening and closing a picker must not mutate the ticket").toEqual([]);
    expect(await currentAssignee(page)).toBe(assigneeBefore);
    expect(await currentPriority(page)).toBe(priorityBefore);

    // The pick itself is the explicit act, and it is one field of one form: the
    // priority pick posts only `priority`, the assignment only `user_id`.
    const bodies: { path: string; body: URLSearchParams }[] = [];
    page.on("request", (request) => {
      if (request.method() !== "POST") return;
      bodies.push({
        path: new URL(request.url()).pathname,
        body: new URLSearchParams(request.postData() ?? ""),
      });
    });
    await pickPriority(page, "critical");
    await expect(pickerButton(page, "ticket-priority")).toContainText("Critical");
    const [priorityPost] = bodies;
    expect(priorityPost.path).toBe(`/tickets/${id}/edit`);
    expect(priorityPost.body.get("priority")).toBe("critical");
    expect(priorityPost.body.has("title")).toBe(false);
    expect(priorityPost.body.has("user_id")).toBe(false);

    await pickAssignee(page, "Alice Admin");
    await expect(pickerButton(page, "assign-user")).toContainText("Alice Admin");
    const assignPost = bodies[bodies.length - 1];
    expect(assignPost.path).toBe(`/tickets/${id}/assign`);
    expect(assignPost.body.has("user_id")).toBe(true);
    expect(assignPost.body.has("priority")).toBe(false);
  });

  test("a dirty title guards a sibling Apply and Save and continue ships both fields", async ({
    page,
  }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    const obs = collectObservability(page);
    await loginAsSeeded(page);
    const originalTitle = "Title guard " + Date.now().toString(36).slice(2, 8);
    const id = await createTicketViaUi(page, {
      title: originalTitle,
      description: "dirty title priority guard",
      category: "General",
      priority: "high",
    });
    await page.goto(base() + `/tickets/${id}`);

    const titleInput = page.locator("#ticket-title");
    await expect(titleInput).toHaveValue(originalTitle);
    const saveButton = page.locator("form:has(#ticket-title) .title-save");
    await expect(saveButton).toBeHidden();

    // The Save button mirrors dirtiness exactly: typed value shows it, the
    // original value hides it again.
    const editedTitle = `${originalTitle} edited`;
    await titleInput.fill(editedTitle);
    await expect(saveButton).toBeVisible();
    await titleInput.fill(originalTitle);
    await expect(saveButton).toBeHidden();
    await titleInput.fill(editedTitle);
    await expect(saveButton).toBeVisible();
    await expectHairlineBorder(saveButton, "detail title Save");

    const editPath = `/tickets/${id}/edit`;
    const posts: {
      path: string;
      body: URLSearchParams;
      htmx: string | undefined;
      target: string | undefined;
    }[] = [];
    const editResponses: number[] = [];
    const navigations: { method: string; url: string }[] = [];
    const detailUrl = page.url();
    page.on("request", (request) => {
      if (request.isNavigationRequest() && request.frame() === page.mainFrame()) {
        navigations.push({ method: request.method(), url: request.url() });
      }
      if (request.method() !== "POST") return;
      posts.push({
        path: new URL(request.url()).pathname,
        body: new URLSearchParams(request.postData() ?? ""),
        htmx: request.headers()["hx-request"],
        target: request.headers()["hx-target"],
      });
    });
    page.on("response", (response) => {
      if (response.request().method() === "POST" && new URL(response.url()).pathname === editPath) {
        editResponses.push(response.status());
      }
    });

    // Issue #544: Escape restores the last saved title and hides Save, and the
    // focus stays in the field.
    await titleInput.press("Escape");
    await expect(titleInput).toHaveValue(originalTitle);
    await expect(saveButton).toBeHidden();
    await expect(titleInput).toBeFocused();
    // A save normalises the title the way the server does: a title of blanks is
    // an empty required field, refused at the field with no request (the POST
    // log is checked empty below); padding is trimmed before it is sent.
    await titleInput.fill("   ");
    await titleInput.press("Enter");
    await expect(titleInput).toHaveValue("");
    expect(
      await titleInput.evaluate((el) => (el as HTMLTextAreaElement).validity.valueMissing),
      "a title of blanks is refused as missing at the field",
    ).toBe(true);
    await titleInput.fill(`  ${editedTitle}  `);

    // A sibling pick must not silently destroy the typed title: the click is
    // intercepted and no request is issued until the user answers.
    await openPicker(page, "ticket-priority");
    await pickerOption(page, "ticket-priority", "critical").click();
    const dialog = page.locator("#ticket-title-dialog");
    await expect(dialog).toBeVisible();
    await expectHairlineBorder(
      dialog.getByRole("button", { name: "Save and continue" }),
      "title guard dialog Save and continue",
    );
    // Discard is the danger twin: a FILLED control (styles.html:195 — border and
    // background both var(--red)), whose contrast comes from its fill, so the
    // hairline-vs-own-background contract does not apply; and its border-color is
    // ID-pinned, so the .btn base mutation cannot reach it either.
    await page.waitForTimeout(300);
    expect(posts, "opening the title guard must not POST").toEqual([]);

    // Consent: two explicit HTMX requests on the same /edit endpoint. The
    // title posts only its own field first, then the remembered priority row
    // posts only its own field. Neither request carries the other form's
    // field, and both swaps stay on the main frame.
    const detailBefore = await page.locator("#ticket-detail").innerHTML();
    await dialog.getByRole("button", { name: "Save and continue" }).click();

    await expect
      .poll(() => posts.length, {
        message: "Save and continue must issue the title POST then the priority POST",
      })
      .toBe(2);
    await expect.poll(() => editResponses.length).toBe(2);
    expect(editResponses).toEqual([200, 200]);
    const [titlePost, priorityPost] = posts;
    expect(titlePost.path).toBe(editPath);
    expect(titlePost.htmx).toBe("true");
    expect(titlePost.target).toBe("ticket-detail");
    expect(titlePost.body.get("title")).toBe(editedTitle);
    expect(titlePost.body.has("priority")).toBe(false);
    expect(priorityPost.path).toBe(editPath);
    expect(priorityPost.htmx).toBe("true");
    expect(priorityPost.target).toBe("ticket-detail");
    expect(priorityPost.body.get("priority")).toBe("critical");
    expect(priorityPost.body.has("title")).toBe(false);

    // Both swaps mutated the target region in place.
    await expect.poll(() => page.locator("#ticket-detail").innerHTML()).not.toBe(detailBefore);
    expect(navigations, "the two swaps must not navigate the main frame").toEqual([]);
    expect(page.url()).toBe(detailUrl);

    await expect(dialog).toBeHidden();
    await expect(page.locator("#ticket-title")).toHaveValue(editedTitle);
    await expect(pickerButton(page, "ticket-priority")).toContainText("Critical");

    await page.reload();
    await expect(page.locator("#ticket-title")).toHaveValue(editedTitle);
    await expect(pickerButton(page, "ticket-priority")).toContainText("Critical");

    await assertCanonicalScreen(page, {
      viewport: 1280,
      label: "ticket detail dirty title guard",
      url: page.url(),
      role: "root",
      consoleErrors: obs.consoleErrors,
      pageErrors: obs.pageErrors,
      failedRequests: obs.failedRequests,
      failedResponses: obs.failedResponses,
    });
  });

  test("Save and continue ships the dirty title and the pending assignment on their own endpoints", async ({
    page,
  }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await loginAsSeeded(page);
    const originalTitle = "Assign guard " + Date.now().toString(36).slice(2, 8);
    const id = await createTicketViaUi(page, {
      title: originalTitle,
      description: "dirty title assignment guard",
      category: "General",
      priority: "high",
    });
    await page.goto(base() + `/tickets/${id}`);

    const titleInput = page.locator("#ticket-title");
    await expect(titleInput).toHaveValue(originalTitle);
    const editedTitle = `${originalTitle} edited`;
    await titleInput.fill(editedTitle);

    await expect(pickerButton(page, "assign-user")).toBeVisible();
    // The picker lists the assignable people; pick the first one the ticket
    // does not already hold. The pick is the explicit act (S5).
    const assignee = "Alice Admin";
    const attemptedAssignee = "1";

    const editPath = `/tickets/${id}/edit`;
    const assignPath = `/tickets/${id}/assign`;
    const posts: {
      path: string;
      body: URLSearchParams;
      htmx: string | undefined;
      target: string | undefined;
    }[] = [];
    page.on("request", (request) => {
      if (request.method() !== "POST") return;
      posts.push({
        path: new URL(request.url()).pathname,
        body: new URLSearchParams(request.postData() ?? ""),
        htmx: request.headers()["hx-request"],
        target: request.headers()["hx-target"],
      });
    });

    // A sibling pick with a dirty title is intercepted: nothing is posted
    // until the operator answers the guard.
    await openPicker(page, "assign-user");
    await pickerOption(page, "assign-user", attemptedAssignee).click();
    const dialog = page.locator("#ticket-title-dialog");
    await expect(dialog).toBeVisible();
    await page.waitForTimeout(300);
    expect(posts, "opening the title guard must not POST").toEqual([]);

    // Save and continue must ship the title on its own endpoint, then the
    // remembered assignment on ITS endpoint. Before the fix the /edit copy
    // loop dropped the assignment while still rendering "Saved".
    const titleResponse = page.waitForResponse(
      (response) =>
        response.request().method() === "POST" && new URL(response.url()).pathname === editPath,
    );
    await dialog.getByRole("button", { name: "Save and continue" }).click();
    expect((await titleResponse).status()).toBe(200);

    await expect(dialog).toBeHidden();
    await expect(page.locator("#ticket-title")).toHaveValue(editedTitle);
    await expect(pickerButton(page, "assign-user")).toContainText(assignee);

    await expect
      .poll(() => posts.map((post) => post.path), {
        message: "Save and continue must issue the title POST then the assignment POST",
      })
      .toEqual([editPath, assignPath]);
    const [titlePost, assignPost] = posts;
    expect(titlePost.htmx).toBe("true");
    expect(titlePost.target).toBe("ticket-detail");
    expect(titlePost.body.get("title")).toBe(editedTitle);
    expect(titlePost.body.has("user_id")).toBe(false);
    expect(assignPost.htmx).toBe("true");
    expect(assignPost.target).toBe("ticket-detail");
    expect(assignPost.body.get("user_id")).toBe(attemptedAssignee);
    expect(assignPost.body.has("title")).toBe(false);

    await page.reload();
    await expect(page.locator("#ticket-title")).toHaveValue(editedTitle);
    await expect(pickerButton(page, "assign-user")).toContainText(assignee);
  });

  test("Save and continue ships the dirty title and the pending transition on their own endpoints", async ({
    page,
  }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await loginAsSeeded(page);
    const originalTitle = "State guard " + Date.now().toString(36).slice(2, 8);
    const id = await createTicketViaUi(page, {
      title: originalTitle,
      description: "dirty title transition guard",
      category: "General",
      priority: "high",
    });
    await page.goto(base() + `/tickets/${id}`);

    const titleInput = page.locator("#ticket-title");
    await expect(titleInput).toHaveValue(originalTitle);
    const editedTitle = `${originalTitle} edited`;
    await titleInput.fill(editedTitle);

    const startAction = transitionAction(page, "in_progress");
    await expect(startAction).toBeVisible();

    const editPath = `/tickets/${id}/edit`;
    const transitionPath = `/tickets/${id}/transition`;
    const posts: {
      path: string;
      body: URLSearchParams;
      htmx: string | undefined;
      target: string | undefined;
    }[] = [];
    page.on("request", (request) => {
      if (request.method() !== "POST") return;
      posts.push({
        path: new URL(request.url()).pathname,
        body: new URLSearchParams(request.postData() ?? ""),
        htmx: request.headers()["hx-request"],
        target: request.headers()["hx-target"],
      });
    });

    await startAction.click();
    const dialog = page.locator("#ticket-title-dialog");
    await expect(dialog).toBeVisible();
    await page.waitForTimeout(300);
    expect(posts, "opening the title guard must not POST").toEqual([]);

    const titleResponse = page.waitForResponse(
      (response) =>
        response.request().method() === "POST" && new URL(response.url()).pathname === editPath,
    );
    await dialog.getByRole("button", { name: "Save and continue" }).click();
    expect((await titleResponse).status()).toBe(200);

    await expect(dialog).toBeHidden();
    await expect(page.locator("#ticket-title")).toHaveValue(editedTitle);
    await expect(page.locator("#ticket-detail .badge.in_progress")).toBeVisible();

    await expect
      .poll(() => posts.map((post) => post.path), {
        message: "Save and continue must issue the title POST then the transition POST",
      })
      .toEqual([editPath, transitionPath]);
    const [titlePost, transitionPost] = posts;
    expect(titlePost.htmx).toBe("true");
    expect(titlePost.target).toBe("ticket-detail");
    expect(titlePost.body.get("title")).toBe(editedTitle);
    expect(transitionPost.htmx).toBe("true");
    expect(transitionPost.target).toBe("ticket-detail");
    expect(transitionPost.body.get("to")).toBe("in_progress");
    expect(transitionPost.body.has("title")).toBe(false);

    await page.reload();
    await expect(page.locator("#ticket-title")).toHaveValue(editedTitle);
    await expect(page.locator("#ticket-detail .badge.in_progress")).toBeVisible();
  });

  test("Discard and continue lets the assignee Apply proceed and keeps the title", async ({
    page,
  }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    const obs = collectObservability(page);
    await loginAsSeeded(page);
    const originalTitle = "Discard guard " + Date.now().toString(36).slice(2, 8);
    const id = await createTicketViaUi(page, {
      title: originalTitle,
      description: "dirty title assign discard guard",
      category: "General",
      priority: "high",
    });
    await page.goto(base() + `/tickets/${id}`);

    const titleInput = page.locator("#ticket-title");
    await titleInput.fill(`${originalTitle} unsaved`);

    const attemptedAssignee = "Alice Admin";
    await openPicker(page, "assign-user");
    await picker(page, "assign-user")
      .locator(".listbox-option", { hasText: attemptedAssignee })
      .first()
      .click();
    const dialog = page.locator("#ticket-title-dialog");
    await expect(dialog).toBeVisible();

    // Discard restores the persisted title, then submits the pending assign
    // form exactly as the explicit Apply would have.
    await assertHtmxSwap(
      page,
      async () => {
        await dialog.getByRole("button", { name: "Discard and continue" }).click();
      },
      {
        endpoint: `/tickets/${id}/assign`,
        method: "POST",
        expectedStatus: 200,
        hxTarget: "#ticket-detail",
      },
    );

    await expect(pickerButton(page, "assign-user")).toContainText(attemptedAssignee);
    await page.reload();
    await expect(pickerButton(page, "assign-user")).toContainText(attemptedAssignee);
    await expect(page.locator("#ticket-title")).toHaveValue(originalTitle);

    await assertCanonicalScreen(page, {
      viewport: 1280,
      label: "ticket detail dirty title discard",
      url: page.url(),
      role: "root",
      consoleErrors: obs.consoleErrors,
      pageErrors: obs.pageErrors,
      failedRequests: obs.failedRequests,
      failedResponses: obs.failedResponses,
    });
  });

  test("persistent failure survives an unrelated drawer success beyond five seconds", async ({
    page,
  }) => {
    test.setTimeout(15_000);
    await page.setViewportSize({ width: 1280, height: 800 });
    await loginAsSeeded(page);
    const id = await createTicketViaUi(page, {
      title: "Failure priority " + Date.now().toString(36).slice(2, 8),
      description: "feedback priority regression",
      category: "General",
      priority: "high",
    });
    await page.goto(base() + `/tickets/${id}`);
    await expect(page.locator("#ticket-priority")).toBeVisible();

    await page.evaluate(() => {
      const emit = (name: string, detail: object) =>
        document.dispatchEvent(new CustomEvent(name, { bubbles: true, detail }));
      const pageSource = document.querySelector("#ticket-priority");
      if (!pageSource) throw new Error("Missing priority control for feedback test");
      const pageXHR = {};
      emit("htmx:beforeRequest", {
        elt: pageSource,
        xhr: pageXHR,
        target: document.querySelector("#ticket-detail"),
        requestConfig: { parameters: {} },
      });
      emit("htmx:sendError", { xhr: pageXHR });
    });

    const feedback = page.locator("#save-feedback");
    await expect(feedback).toHaveAttribute("role", "alert");
    await expect(feedback.locator(".save-feedback-message")).toHaveText(
      "Unable to save changes. Please try again.",
    );

    await page.evaluate(() => {
      const emit = (name: string, detail: object) =>
        document.dispatchEvent(new CustomEvent(name, { bubbles: true, detail }));
      const drawer = document.createElement("section");
      drawer.className = "category-drawer";
      const source = document.createElement("button");
      source.setAttribute("hx-post", "/unrelated-save");
      drawer.append(source);
      document.body.append(drawer);
      const drawerXHR = {
        getResponseHeader: (name: string) =>
          name === "X-Save-Feedback"
            ? '{"save-feedback":{"message":"Unrelated drawer save.","kind":"success","target":"drawer"}}'
            : null,
      };
      emit("htmx:beforeRequest", {
        elt: source,
        xhr: drawerXHR,
        target: drawer,
        requestConfig: { parameters: {} },
      });
      emit("htmx:afterOnLoad", { xhr: drawerXHR });
    });

    await expect(feedback).toHaveAttribute("role", "alert");
    await expect(feedback.locator(".save-feedback-message")).toHaveText(
      "Unable to save changes. Please try again.",
    );
    await page.waitForTimeout(5_100);
    await expect(feedback).toBeVisible();
    await expect(feedback).toHaveAttribute("role", "alert");
  });

  test("a later aborted assignment keeps its error and selection when an older save returns", async ({
    page,
  }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await loginAsSeeded(page);
    const id = await createTicketViaUi(page, {
      title: "Feedback race " + Date.now().toString(36).slice(2, 8),
      description: "hold the first response, then abort assignment",
      category: "General",
      priority: "high",
    });
    const detailPath = `/tickets/${id}`;
    const editPath = `${detailPath}/edit`;
    const assignPath = `${detailPath}/assign`;
    await page.goto(base() + detailPath);

    let releasePriorityResponse: () => void = () => undefined;
    let priorityRouteFulfilled!: () => void;
    const priorityRouteFulfilledPromise = new Promise<void>((resolve) => {
      priorityRouteFulfilled = resolve;
    });
    let markPriorityResponseHeld!: () => void;
    const priorityResponseHeld = new Promise<void>((resolve) => {
      markPriorityResponseHeld = resolve;
    });
    const holdPriorityResponse = async (route: Route) => {
      const request = route.request();
      if (!isHtmxPost(request, { path: editPath, target: "#ticket-detail" })) {
        await route.continue();
        return;
      }
      const response = await route.fetch();
      expect(response.status()).toBe(200);
      // The held edit response is the re-rendered #ticket-detail fragment (the
      // in-place confirmation) and, since the picker replaced the explicit
      // Apply, carries the shared save toast (issue #386, S5).
      expect(response.headers()["x-save-feedback"]).toContain('"message":"Saved"');
      expect(await response.text()).toContain('aria-selected="true">');
      markPriorityResponseHeld();
      await new Promise<void>((resolve) => {
        releasePriorityResponse = resolve;
      });
      await route.fulfill({ response });
      priorityRouteFulfilled();
    };
    await page.route((url) => url.pathname === editPath, holdPriorityResponse);
    try {
      const prioritySwapRejected = page.evaluate(
        () =>
          new Promise<boolean>((resolve) => {
            let priorityXHR: XMLHttpRequest | undefined;
            document.addEventListener("htmx:beforeRequest", (event) => {
              const detail = (event as CustomEvent).detail;
              if (
                detail?.requestConfig?.parameters?.priority === "critical" &&
                detail?.target?.id === "ticket-detail"
              ) {
                priorityXHR = detail.xhr;
              }
            });
            let swapRejected = false;
            document.addEventListener("htmx:beforeSwap", (event) => {
              const detail = (event as CustomEvent).detail;
              if (detail?.xhr === priorityXHR) swapRejected = event.defaultPrevented;
            });
            document.addEventListener("htmx:afterOnLoad", (event) => {
              const detail = (event as CustomEvent).detail;
              if (detail?.xhr === priorityXHR) {
                window.setTimeout(() => resolve(swapRejected), 0);
              }
            });
          }),
      );
      await expect(pickerButton(page, "ticket-priority")).toBeVisible();
      const priorityRequestPromise = page.waitForRequest(
        (request) =>
          isHtmxPost(request, { path: editPath, target: "#ticket-detail" }) &&
          new URLSearchParams(request.postData() ?? "").get("priority") === "critical",
      );
      await applyPriority(page, "critical");
      const priorityRequest = await priorityRequestPromise;
      expect(priorityRequest.headers()["hx-request"]).toBe("true");
      expect(priorityRequest.headers()["hx-target"]).toBe("ticket-detail");
      expect(new URLSearchParams(priorityRequest.postData() ?? "").get("priority")).toBe(
        "critical",
      );
      await priorityResponseHeld;

      const attemptedAssigneeName = "Alice Admin";
      const attemptedAssignee = "1";
      const assigneeBefore = await currentAssignee(page);
      let assignmentAborted = false;
      const abortAssignment = async (route: Route) => {
        const request = route.request();
        if (isHtmxPost(request, { path: assignPath, target: "#ticket-detail" })) {
          await route.abort("failed");
          assignmentAborted = true;
          return;
        }
        await route.continue();
      };
      await page.route((url) => url.pathname === assignPath, abortAssignment);
      try {
        const assignmentRequestPromise = page.waitForRequest(
          (request) =>
            isHtmxPost(request, { path: assignPath, target: "#ticket-detail" }) &&
            new URLSearchParams(request.postData() ?? "").get("user_id") === attemptedAssignee,
        );
        await applyAssignee(page, attemptedAssigneeName);
        const assignmentRequest = await assignmentRequestPromise;
        expect(assignmentRequest.headers()["hx-request"]).toBe("true");
        expect(assignmentRequest.headers()["hx-target"]).toBe("ticket-detail");
        expect(new URLSearchParams(assignmentRequest.postData() ?? "").get("user_id")).toBe(
          attemptedAssignee,
        );
        await expect.poll(() => assignmentAborted).toBe(true);
        const feedback = page.locator("#save-feedback");
        await expect(feedback.locator(".save-feedback-message")).toHaveText(
          "Unable to save changes. Please try again.",
        );
        await expect(feedback).toHaveAttribute("role", "alert");
        await expect(pickerButton(page, "assign-user")).toContainText(assigneeBefore);

        releasePriorityResponse();
        const [, swapRejected] = await Promise.all([
          priorityRouteFulfilledPromise,
          prioritySwapRejected,
        ]);
        expect(swapRejected).toBe(true);
        await expect(feedback.locator(".save-feedback-message")).toHaveText(
          "Unable to save changes. Please try again.",
        );
        await expect(feedback).toHaveAttribute("role", "alert");
        // The picker keeps the STORED value: a refused pick must never leave
        // the row claiming a value the ticket does not hold.
        await expect(pickerButton(page, "assign-user")).toContainText(assigneeBefore);
      } finally {
        await page.unroute((url) => url.pathname === assignPath, abortAssignment);
      }
    } finally {
      releasePriorityResponse();
      await page.unroute((url) => url.pathname === editPath, holdPriorityResponse);
    }

    await page.reload();
    await expect(pickerButton(page, "ticket-priority")).toContainText("Critical");
  });

  test("the assignee popover narrows candidates and never submits the ticket form", async ({
    page,
  }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await loginAsSeeded(page);
    const suffix = Date.now().toString(36).slice(2, 8);
    const alphaName = `Filter Alpha ${suffix}`;
    const bravoName = `Filter Bravo ${suffix}`;
    await createAssignableAgent(page, alphaName);
    await createAssignableAgent(page, bravoName);

    const id = await createTicketViaUi(page, {
      title: `Assignee filter ${suffix}`,
      description: "the assignee filter narrows candidates",
      category: "General",
      priority: "high",
    });
    await page.goto(base() + `/tickets/${id}`);

    const assigneePosts: string[] = [];
    page.on("request", (request) => {
      if (
        request.method() === "POST" &&
        new URL(request.url()).pathname === `/tickets/${id}/assign`
      ) {
        assigneePosts.push(request.url());
      }
    });

    await openPicker(page, "assign-user");
    const filter = picker(page, "assign-user").locator(".listbox-search");
    await expect(filter).toBeVisible();
    const alphaOption = picker(page, "assign-user").locator(".listbox-option", {
      hasText: alphaName,
    });
    const bravoOption = picker(page, "assign-user").locator(".listbox-option", {
      hasText: bravoName,
    });
    await expect(alphaOption).toHaveCount(1);
    await expect(bravoOption).toHaveCount(1);
    const total = await picker(page, "assign-user").locator(".listbox-option").count();
    expect(total).toBeGreaterThanOrEqual(4); // Unassigned + Alice + the two agents

    // Typing narrows the visible options; a non-matching candidate disappears.
    await filter.fill("bravo");
    await expect(alphaOption).toBeHidden();
    await expect(bravoOption).toBeVisible();

    // The search must never become a mutation path: Enter inside it cannot
    // submit the form, because it moves the highlight to the first visible
    // option instead (a closed form cannot pick anything by accident, #232).
    await filter.press("Enter");
    await page.waitForTimeout(300);
    expect(assigneePosts, "Enter in the search must not POST /assign").toEqual([]);
    await expect(page.locator("#ticket-detail")).toBeVisible();
    await expect(bravoOption).toBeFocused();

    // Clearing the search restores the exact candidate set.
    await filter.fill("");
    await expect(alphaOption).toBeVisible();
    await expect(picker(page, "assign-user").locator(".listbox-option")).toHaveCount(total);

    // Picking the narrowed candidate is the explicit act and posts one field.
    await filter.fill("bravo");
    await assertHtmxSwap(
      page,
      async () => {
        await bravoOption.click();
      },
      {
        endpoint: `/tickets/${id}/assign`,
        method: "POST",
        expectedStatus: 200,
        hxTarget: "#ticket-detail",
      },
    );
    await expect(pickerButton(page, "assign-user")).toContainText(bravoName);
  });

  test("the assignee popover never hides the inactive current assignee", async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await loginAsSeeded(page);
    const suffix = Date.now().toString(36).slice(2, 8);
    const agentName = `Inactive Filter ${suffix}`;
    const { editHref } = await createAssignableAgent(page, agentName);

    const id = await createTicketViaUi(page, {
      title: `Inactive assignee filter ${suffix}`,
      description: "the filter keeps the inactive current assignee",
      category: "General",
      priority: "high",
    });
    await page.goto(base() + `/tickets/${id}`);

    await pickAssignee(page, agentName);
    await expect(pickerButton(page, "assign-user")).toContainText(agentName);

    // Deactivate the assigned operator: the detail page now appends the
    // inactive current assignee so the person the ticket still holds stays
    // visible and labelled.
    await page.goto(base() + editHref);
    await page.locator("#user-drawer-form [data-deactivate]").click();
    const deactivateDialog = page.locator("#users-deactivate-dialog");
    await expect(deactivateDialog).toBeVisible();
    const deactivatePath = new URL(editHref, page.url()).pathname;
    const deactivateResponse = page.waitForResponse(
      (response) =>
        response.request().method() === "POST" &&
        new URL(response.url()).pathname === deactivatePath,
    );
    await deactivateDialog.locator("[data-confirm-deactivate]").click();
    expect((await deactivateResponse).status()).toBe(200);

    await page.goto(base() + `/tickets/${id}`);
    await expect(pickerButton(page, "assign-user")).toContainText(agentName);
    await openPicker(page, "assign-user");
    const inactiveOption = picker(page, "assign-user").locator(".listbox-option", {
      hasText: `${agentName} (inactive)`,
    });
    await expect(inactiveOption).toHaveCount(1);
    await expect(inactiveOption).toHaveAttribute("aria-selected", "true");

    // A non-matching query must not hide it: the current assignee always stays.
    await picker(page, "assign-user").locator(".listbox-search").fill("no-such-assignee");
    await expect(inactiveOption).toBeHidden();
    const heldByQuery = await picker(page, "assign-user")
      .locator(".listbox-option[aria-selected='true']")
      .count();
    expect(heldByQuery, "the current assignee must stay in the list").toBe(1);
  });

  test("the reply box names only the staff who can open the ticket", async ({ page }) => {
    test.setTimeout(180_000);
    await page.setViewportSize({ width: 1280, height: 800 });
    await loginAsSeeded(page);
    const unique = Date.now().toString(36).slice(2, 8);

    const requester = await createAccount(page, `Rita Requester ${unique}`);
    const assignee = await createAccount(page, `Ana Assignee ${unique}`, "agent");
    const outside = await createAccount(page, `Outside Agent ${unique}`, "agent");
    const colleague = await createAccount(page, `Beatrix Backoffice ${unique}`, "admin");

    await logout(page);
    await loginAs(page, requester.email, requester.password);
    const title = `Mention probe ${unique}`;
    const ticketID = await createTicketViaUi(page, {
      title,
      description: "mention probe",
      category: "General",
      priority: "high",
    });
    await logout(page);
    await loginAsSeeded(page);
    await page.goto(base() + `/tickets/${ticketID}`);
    await pickAssignee(page, assignee.name);
    await logout(page);

    await loginAs(page, assignee.email, assignee.password);
    await page.goto(base() + `/tickets/${ticketID}`);
    await expect(page.locator("#ticket-detail")).toBeVisible();

    // The Mention button opens the one candidate list, with a search field.
    const toggle = page.locator("#ticket-detail [data-mentions-open]");
    await expect(toggle).toBeVisible();
    await toggle.click();
    await expect(toggle).toHaveAttribute("aria-expanded", "true");
    const list = page.locator("#ticket-detail [data-mentions]");
    const search = list.locator("[data-mentions-search]");
    await expect(search).toBeFocused();
    // The colleague can open the ticket; the requester and an agent the ticket
    // is out of reach for cannot, so neither of them is in the document at all.
    await expect(list.locator(`[data-mention-name="${colleague.name}"]`)).toHaveCount(1);
    await expect(list.locator(`[data-mention-name="${requester.name}"]`)).toHaveCount(0);
    await expect(list.locator(`[data-mention-name="${outside.name}"]`)).toHaveCount(0);

    const narrowed = list.locator(".comment-mentions-option:not([hidden])");
    await search.fill(unique);
    await expect(narrowed).toHaveCount(1);
    await expect(narrowed).toHaveAttribute("data-mention-name", colleague.name);
    await page.keyboard.press("Escape");
    await expect(toggle).toHaveAttribute("aria-expanded", "false");
    const comment = page.locator("#comment-body");
    await expect(comment).toBeFocused();

    // Typing "@" and the name opens the same list, and Enter takes the person
    // the list highlights, writing the name the server's grammar matches.
    await page.keyboard.type("Thanks ");
    await page.keyboard.type("@" + colleague.name);
    await expect(narrowed).toHaveCount(1);
    await page.keyboard.press("Enter");
    const mentioned = `Thanks @${colleague.name} `;
    await expect(comment).toHaveValue(mentioned);
    const popover = list.locator(".comment-mentions-popover");
    await expect(popover).toBeHidden();

    // Writing on after the chosen name is prose, not a new search: the list
    // stays closed instead of reopening to say nobody matches.
    await page.keyboard.type("please review");
    const continued = `${mentioned}please review`;
    await expect(comment).toHaveValue(continued);
    await expect(popover).toBeHidden();
    await expect(toggle).toHaveAttribute("aria-expanded", "false");

    // A fresh "@" still opens the list, and erasing it falls back to the
    // settled text without reopening the list.
    await page.keyboard.type(" @Bea");
    await expect(popover).toBeVisible();
    await expect(narrowed).toHaveCount(1);
    for (let i = 0; i < " @Bea".length; i++) await page.keyboard.press("Backspace");
    await expect(comment).toHaveValue(continued);
    await expect(popover).toBeHidden();

    const navigation = page.waitForEvent("framenavigated", (frame) => frame === page.mainFrame());
    const posted = waitForExactPost(page, `/tickets/${ticketID}/comments`);
    await page.getByRole("button", { name: "Reply", exact: true }).click();
    await navigation;
    expect((await posted).status()).toBe(303);
    await expect(page.locator("#timeline")).toContainText(mentioned);
    await logout(page);

    // The person named in the comment is told, and the ticket's followers row
    // holds them: a mention is a subscription, never another way in.
    await loginAs(page, colleague.email, colleague.password);
    await page.goto(base() + "/notifications");
    const told = page.locator(".notifications-row").filter({ hasText: title });
    await expect(told).toHaveCount(1);
    await expect(told.locator(".notification-what")).toHaveText("Mentioned you in a comment");
    await page.goto(base() + `/tickets/${ticketID}`);
    const followers = page.locator("#ticket-detail .prop-followers");
    await expect(followers).toHaveCount(1);
    await expect(followers.locator(".prop-followers-count")).toHaveText("1");
    await expect(followers.locator(".prop-followers-person .prop-followers-name")).toHaveText(
      colleague.name,
    );
    await expect(followers.locator(".prop-followers-person .prop-followers-you")).toHaveText("You");

    // Issue #438 (S4, S2): reading the ticket names the reader back. The comment
    // that mentioned her is marked as mentioning HER, with the tag and a chip
    // drawn in the accent (a mention of somebody else stays in the soft fill),
    // and the feed keeps one card per comment.
    const mentioning = page.locator("#timeline .timeline-comment.mentioned");
    await expect(mentioning).toHaveCount(1);
    await expect(mentioning).toContainText(mentioned.trim());
    await expect(mentioning.locator(".timeline-mentions-you")).toHaveText("Mentions you");
    const ownMention = mentioning.locator(".timeline-mention.me");
    await expect(ownMention).toHaveCount(1);
    await expect(ownMention).toHaveText(`@${colleague.name}`);
    const accent = await page.evaluate(() => {
      const probe = document.createElement("span");
      probe.style.background = "var(--accent)";
      document.body.append(probe);
      const value = getComputedStyle(probe).backgroundColor;
      probe.remove();
      return value;
    });
    await expect(ownMention).toHaveCSS("background-color", accent);
    // The card that is hers own carries the You chip instead.
    await expect(page.locator("#timeline .timeline-comment.mine")).toHaveCount(0);

    const ownComment = `Reviewed, thanks for the mention ${unique}`;
    const ownNavigation = page.waitForEvent(
      "framenavigated",
      (frame) => frame === page.mainFrame(),
    );
    const ownPost = waitForExactPost(page, `/tickets/${ticketID}/comments`);
    await page.locator("#comment-body").fill(ownComment);
    await page.getByRole("button", { name: "Reply", exact: true }).click();
    await ownNavigation;
    expect((await ownPost).status()).toBe(303);
    await expect(page).toHaveURL(new RegExp(`/tickets/${ticketID}$`));
    const own = page.locator("#timeline .timeline-comment.mine").filter({ hasText: ownComment });
    await expect(own).toHaveCount(1);
    await expect(own.locator(".timeline-you")).toHaveText("You");
    // One card per comment: two comments, two cards, one body each, and the
    // marked card did not absorb the new one.
    await expect(page.locator("#timeline .timeline-comment")).toHaveCount(2);
    await expect(page.locator("#timeline .timeline-comment .timeline-body")).toHaveCount(2);
    await expect(mentioning).toHaveCount(1);
    await expect(mentioning.locator(".timeline-body")).toHaveCount(1);
  });

  test("a follower keeps a draft and hears about the ticket until they unfollow", async ({
    page,
  }) => {
    test.setTimeout(240_000);
    await page.setViewportSize({ width: 1280, height: 800 });
    await loginAsSeeded(page);
    const unique = Date.now().toString(36).slice(2, 8);

    const follower = await createAccount(page, `Fay Follower ${unique}`, "admin");
    const title = `Follow probe ${unique}`;
    const ticketID = await createTicketViaUi(page, {
      title,
      description: "follow probe",
      category: "General",
      priority: "high",
    });
    await logout(page);

    await loginAs(page, follower.email, follower.password);
    await page.goto(base() + `/tickets/${ticketID}`);
    const button = page.locator("#ticket-detail .detail-follow button");
    await expect(button).toHaveText("Follow");
    await expect(button).toHaveAttribute("aria-pressed", "false");
    const draft = `Half a reply ${unique}`;
    await page.locator("#comment-body").fill(draft);

    await assertHtmxSwap(
      page,
      async () => {
        await button.click();
      },
      {
        endpoint: `/tickets/${ticketID}/follow`,
        method: "POST",
        expectedStatus: 200,
        hxTarget: "#ticket-detail",
      },
    );
    const following = page.locator("#ticket-detail .detail-follow button");
    await expect(following).toHaveText("Following");
    await expect(following).toHaveAttribute("aria-pressed", "true");
    // The whole detail fragment was replaced, and the composer's draft and the
    // followers row both came through it.
    await expect(page.locator("#comment-body")).toHaveValue(draft);
    await expect(page.locator("#ticket-detail .prop-followers")).toContainText("You");
    await page.reload();
    await expect(page.locator("#ticket-detail .detail-follow button")).toHaveText("Following");
    await expect(page.locator("#ticket-detail .detail-follow button")).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    await logout(page);

    // Another operator changes the priority, and the follower is told.
    await loginAsSeeded(page);
    await page.goto(base() + `/tickets/${ticketID}`);
    await pickPriority(page, "critical");
    await logout(page);

    await loginAs(page, follower.email, follower.password);
    await page.goto(base() + "/notifications");
    const told = page.locator(".notifications-row").filter({ hasText: title });
    await expect(told).toHaveCount(1);
    await expect(told.locator(".notification-what")).toHaveText(
      "Priority changed from High to Critical",
    );

    // Unfollowing ends the subscription: the same change reaches nobody.
    await page.goto(base() + `/tickets/${ticketID}`);
    await assertHtmxSwap(
      page,
      async () => {
        await page.locator("#ticket-detail .detail-follow button").click();
      },
      {
        endpoint: `/tickets/${ticketID}/unfollow`,
        method: "POST",
        expectedStatus: 200,
        hxTarget: "#ticket-detail",
      },
    );
    await expect(page.locator("#ticket-detail .detail-follow button")).toHaveText("Follow");
    await expect(page.locator("#ticket-detail .detail-follow button")).toHaveAttribute(
      "aria-pressed",
      "false",
    );
    await logout(page);

    await loginAsSeeded(page);
    await page.goto(base() + `/tickets/${ticketID}`);
    await pickPriority(page, "low");
    await logout(page);

    await loginAs(page, follower.email, follower.password);
    await page.goto(base() + "/notifications");
    const stillTold = page.locator(".notifications-row").filter({ hasText: title });
    await expect(stillTold).toHaveCount(1);
    await expect(stillTold.locator(".notification-what")).toHaveText(
      "Priority changed from High to Critical",
    );
  });

  // Issue #545, S5: the bell's own poll carries the page's activity mark, and the
  // answer shows "New activity · Refresh" under the ticket header, in view at
  // 1440×900 and 390×844 in either Activity order; Refresh swaps the detail in
  // place, keeps the composer's draft, Internal and files, and brings the
  // newest entry into view.
  test("an open ticket says New activity when someone else changes it and Refresh keeps the draft", async ({
    page,
    browser,
  }) => {
    test.setTimeout(180_000);
    await page.setViewportSize({ width: 1280, height: 800 });
    await loginAsSeeded(page);
    const unique = Date.now().toString(36).slice(2, 8);
    const other = await createAccount(page, `Olga Other ${unique}`, "admin");
    const ticketID = await createTicketViaUi(page, {
      title: `Activity probe ${unique}`,
      description: "activity probe",
      category: "General",
      priority: "medium",
    });
    const path = `/tickets/${ticketID}`;
    await page.goto(base() + path);
    const slot = page.locator("#ticket-detail #activity-notice");
    await expect(slot).toHaveAttribute("role", "status");
    await expect(slot).toBeEmpty();

    // One bell poll, triggered by the event the bell already listens to.
    const poll = async (on: Page = page) => {
      const answer = on.waitForResponse(
        (r) =>
          new URL(r.url()).pathname === "/notifications/count" && r.request().method() === "GET",
      );
      await on.evaluate(() =>
        document.body.dispatchEvent(new CustomEvent("notifications:changed")),
      );
      const response = await answer;
      expect(response.status()).toBe(200);
      expect(await response.request().headerValue("HX-Request")).toBe("true");
      return new URL(response.url()).searchParams;
    };

    // Unscrolled, the shown notice lies inside the viewport under the header,
    // and every header action is still the element drawn at its centre.
    const noticeInView = async (on: Page, order: string) => {
      for (const size of [
        { width: 1440, height: 900 },
        { width: 390, height: 844 },
      ]) {
        await on.setViewportSize(size);
        // The phone's sidebar slides off after the resize; wait for it.
        if (size.width <= 640) await expect(on.locator("#sidebar")).toBeHidden();
        await on.evaluate(() => window.scrollTo(0, 0));
        const box = await on.locator("#activity-notice .activity-notice").boundingBox();
        const header = await on.locator("#ticket-detail .detail-header").boundingBox();
        if (!box || !header) throw new Error(`no notice or header box at ${on.url()}`);
        expect(box.y).toBeGreaterThanOrEqual(header.y + header.height);
        expect(box.y + box.height).toBeLessThanOrEqual(size.height);
        expect(box.x).toBeGreaterThanOrEqual(0);
        expect(box.x + box.width).toBeLessThanOrEqual(size.width);
        const actions = await on.evaluate(() =>
          [...document.querySelectorAll("#ticket-detail .detail-actions .btn")].map((b) => {
            const r = b.getBoundingClientRect();
            const hit = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2);
            return { label: b.textContent?.trim(), clickable: !!hit && b.contains(hit) };
          }),
        );
        expect(actions.length).toBeGreaterThan(0);
        expect(actions.filter((a) => !a.clickable)).toEqual([]);
      }
      await on.setViewportSize({ width: 1280, height: 800 });
    };

    const draft = `Half a reply ${unique}`;
    await page.locator("#comment-body").fill(draft);
    await page.locator("#comment-internal").check();
    await page.locator("#comment-attachments").setInputFiles({
      name: "notes.txt",
      mimeType: "text/plain",
      buffer: Buffer.from("kept"),
    });

    // The viewer's own change swaps a fresh mark in and raises nothing.
    await pickPriority(page, "high");
    expect((await poll()).get("activity_ticket")).toBe(ticketID);
    await expect(slot).toBeEmpty();

    const otherContext = await browser.newContext();
    try {
      const otherPage = await otherContext.newPage();
      await loginAs(otherPage, other.email, other.password);
      await otherPage.goto(base() + path);
      await otherPage.locator("#comment-body").fill(`Olga answers ${unique}`);
      await otherPage.locator("#ticket-detail .comment-submit").click();
      await expect(otherPage.locator("#timeline")).toContainText(`Olga answers ${unique}`);
    } finally {
      await otherContext.close();
    }

    const sent = await poll();
    expect(sent.get("activity_ticket")).toBe(ticketID);
    expect(Number(sent.get("activity_audit"))).toBeGreaterThan(0);
    const notice = slot.locator(".activity-notice");
    await expect(notice).toHaveText("New activity·Refresh");
    await expect(notice).toHaveCSS("border-top-width", "0px");
    await expect(notice).toHaveCSS("box-shadow", "none");
    // A plain row first in the main column, above Description, never the toast.
    await expect(
      page.locator(".cards > .conversation > #activity-notice:first-child + .card h2"),
    ).toHaveText("Description");
    await expect(page.locator("#save-feedback")).not.toContainText("New activity");
    await noticeInView(page, "newest-first");
    // The page never refreshes by itself, and a shown notice stops the mark.
    await expect(page.locator("#timeline")).not.toContainText(`Olga answers ${unique}`);
    expect((await poll()).has("activity_ticket")).toBe(false);

    await assertHtmxSwap(
      page,
      async () => {
        await slot.getByRole("button", { name: "Refresh" }).click();
      },
      { endpoint: path, method: "GET", expectedStatus: 200, hxTarget: "#ticket-detail" },
    );
    await expect(page.locator("#timeline")).toContainText(`Olga answers ${unique}`);
    await expect(slot).toBeEmpty();
    await expect(page.locator("#ticket-detail .detail-activity h2")).toBeFocused();
    await expect(
      page
        .locator("#timeline > .timeline-entry")
        .first()
        .filter({ hasText: `Olga answers ${unique}` }),
    ).toBeInViewport();
    await expect(page.locator("#comment-body")).toHaveValue(draft);
    await expect(page.locator("#comment-internal")).toBeChecked();
    expect(
      await page
        .locator("#comment-attachments")
        .evaluate((el) => (el as HTMLInputElement).files?.[0]?.name),
    ).toBe("notes.txt");
    expect((await poll()).get("activity_ticket")).toBe(ticketID);
    await expect(slot).toBeEmpty();

    // A poll answered for the old mark but delivered after an in-place render
    // already showing the change never puts the notice above it.
    const againContext = await browser.newContext();
    try {
      const otherPage = await againContext.newPage();
      await loginAs(otherPage, other.email, other.password);
      await otherPage.goto(base() + path);
      await otherPage.locator("#comment-body").fill(`Olga again ${unique}`);
      await otherPage.locator("#ticket-detail .comment-submit").click();
      await expect(otherPage.locator("#timeline")).toContainText(`Olga again ${unique}`);
    } finally {
      await againContext.close();
    }
    let fetched!: () => void;
    const computed = new Promise<void>((resolve) => (fetched = resolve));
    let release!: () => void;
    const held = new Promise<void>((resolve) => (release = resolve));
    let staleBody = "";
    await page.route("**/notifications/count*", async (route) => {
      const response = await route.fetch();
      staleBody = await response.text();
      fetched();
      await held;
      await route.fulfill({ response });
    });
    const swapped = page.evaluate(
      () =>
        new Promise<void>((resolve) =>
          document.addEventListener("htmx:afterRequest", (event) => {
            if ((event as CustomEvent).detail.elt.id === "notification-bell") resolve();
          }),
        ),
    );
    await page.evaluate(() =>
      document.body.dispatchEvent(new CustomEvent("notifications:changed")),
    );
    await computed;
    expect(staleBody).toContain("New activity");
    await pickPriority(page, "low");
    await expect(page.locator("#timeline")).toContainText(`Olga again ${unique}`);
    release();
    await swapped;
    await page.unroute("**/notifications/count*");
    await expect(slot).toBeEmpty();

    // Read oldest first (Olga's own preference, so no shared account changes):
    // the notice keeps its place under the header, and Refresh scrolls down to
    // the newest entry at the end of Activity.
    const olgaContext = await browser.newContext();
    try {
      const olga = await olgaContext.newPage();
      await olga.setViewportSize({ width: 1280, height: 800 });
      await loginAs(olga, other.email, other.password);
      await olga.goto(base() + path);
      await olga.locator(".detail-order button").click();
      await expect(olga.locator('.detail-order input[name="order"]')).toHaveValue("newest");
      expect((await poll(olga)).get("activity_ticket")).toBe(ticketID);
      await page.locator("#comment-body").fill(`Seeded closes in ${unique}`);
      await page.locator("#comment-internal").uncheck();
      await page.locator("#comment-attachments").setInputFiles([]);
      await page.locator("#ticket-detail .comment-submit").click();
      await expect(page.locator("#timeline")).toContainText(`Seeded closes in ${unique}`);
      await poll(olga);
      await expect(olga.locator("#activity-notice .activity-notice")).toHaveText(
        "New activity·Refresh",
      );
      await noticeInView(olga, "oldest-first");
      await olga.locator("#activity-notice").getByRole("button", { name: "Refresh" }).click();
      await expect(olga.locator("#ticket-detail .detail-activity h2")).toBeFocused();
      await expect(
        olga
          .locator("#timeline > .timeline-entry")
          .last()
          .filter({ hasText: `Seeded closes in ${unique}` }),
      ).toBeInViewport();
    } finally {
      await olgaContext.close();
    }
  });

  test("a requester's ticket offers no saved replies, mentions or following", async ({ page }) => {
    test.setTimeout(180_000);
    await page.setViewportSize({ width: 1280, height: 800 });
    await loginAsSeeded(page);
    const unique = Date.now().toString(36).slice(2, 8);

    const requester = await createAccount(page, `Rui Requester ${unique}`);
    await logout(page);
    await loginAs(page, requester.email, requester.password);
    const ticketID = await createTicketViaUi(page, {
      title: `Requester control probe ${unique}`,
      description: "requester control probe",
      category: "General",
      priority: "high",
    });
    await page.goto(base() + `/tickets/${ticketID}`);

    // The requester still writes comments, with none of the staff tools beside
    // the box and no way into a ticket's following.
    await expect(page.locator("#comment-body")).toBeVisible();
    await expect(page.getByRole("button", { name: "Reply", exact: true })).toBeVisible();
    await expect(page.locator("#ticket-detail [data-saved-replies]")).toHaveCount(0);
    await expect(page.locator("#ticket-detail [data-mentions]")).toHaveCount(0);
    await expect(page.locator("#ticket-detail .detail-follow")).toHaveCount(0);
    await expect(page.locator("#ticket-detail .prop-followers")).toHaveCount(0);
    await expect(page.locator('.sidebar-link[href="/replies"]')).toHaveCount(0);
    await logout(page);

    // The same ticket shows all of them to staff, so the absences above are the
    // role and not a missing render.
    await loginAsSeeded(page);
    await page.goto(base() + `/tickets/${ticketID}`);
    await expect(page.locator("#ticket-detail [data-saved-replies]")).toHaveCount(1);
    await expect(page.locator("#ticket-detail [data-mentions]")).toHaveCount(1);
    await expect(page.locator("#ticket-detail .detail-follow")).toHaveCount(1);
    await expect(page.locator("#ticket-detail .prop-followers")).toHaveCount(1);
    await expect(page.locator('.sidebar-link[href="/replies"]')).toHaveCount(1);
  });

  test("checking Internal tints the composer with each internal-comment colour and says Add internal note", async ({
    page,
  }) => {
    // Issue #544: the composer looked the same whether the comment was public
    // or staff-only. Checking Internal paints the card and its field with the
    // instance's internal-comment colour — the very token a published internal
    // comment wears — for each of the five colours and in both themes, and the
    // submit reads "Add internal note"; unchecking restores the card and Reply.
    test.setTimeout(120_000);
    await page.setViewportSize({ width: 1280, height: 900 });
    await loginAsSeeded(page);
    const id = await createTicketViaUi(page, {
      title: "Internal composer " + Date.now().toString(36),
      category: "General",
    });
    const detailPath = `/tickets/${id}`;
    await page.goto(base() + detailPath);
    const internal = page.getByLabel("Internal comment", { exact: true });
    const submit = page.locator("#ticket-detail .comment-submit");
    await expect(submit).toHaveText("Reply", { useInnerText: true });
    // The button keeps room for its longer label, so switching labels never
    // rewraps the action row: the composer keeps its height either way.
    const composerHeight = () =>
      page
        .locator("#ticket-detail form.comment-form")
        .evaluate((form) => form.getBoundingClientRect().height);
    for (const width of [1024, 1280]) {
      await page.setViewportSize({ width, height: 900 });
      const reply = await composerHeight();
      await internal.check();
      await expect(submit).toHaveText("Add internal note", { useInnerText: true });
      expect(await composerHeight(), `the composer keeps its height @ ${width}px`).toBe(reply);
      await internal.uncheck();
    }
    await page.getByLabel(/comment body/i).fill("Published internal reference");
    await internal.check();
    await expect(submit).toHaveText("Add internal note", { useInnerText: true });
    await expect(page.getByRole("button", { name: "Reply", exact: true })).toHaveCount(0);
    const posted = waitForExactPost(page, `${detailPath}/comments`);
    await page.getByRole("button", { name: "Add internal note", exact: true }).click();
    expect((await posted).status(), "the internal note is the same native 303 POST").toBe(303);
    await expect(page.locator("#timeline .timeline-comment.internal")).toHaveCount(1);

    const read = () =>
      page.evaluate(() => {
        const probe = document.createElement("div");
        probe.style.background = "var(--card)";
        document.body.append(probe);
        const card = getComputedStyle(probe).backgroundColor;
        probe.remove();
        const style = (selector: string) =>
          getComputedStyle(document.querySelector(selector) as Element);
        return {
          card,
          form: style("#ticket-detail form.comment-form").backgroundColor,
          border: style("#ticket-detail form.comment-form").borderTopColor,
          field: style("#comment-body").backgroundColor,
          published: style("#timeline .timeline-comment.internal").backgroundColor,
        };
      });

    await page.goto(base() + "/settings/tickets");
    const original = await page
      .locator('input[name="internal_comment_bg"]:checked')
      .getAttribute("value");
    const colours = await page
      .locator('input[name="internal_comment_bg"]')
      .evaluateAll((inputs) => inputs.map((input) => (input as HTMLInputElement).value));
    expect(colours).toHaveLength(5);
    const choose = async (colour: string) => {
      await page.goto(base() + "/settings/tickets");
      const radio = page.locator(`input[name="internal_comment_bg"][value="${colour}"]`);
      if (await radio.isChecked()) return;
      await page.locator(`label.swatch:has(input[value="${colour}"])`).click();
      await page.getByRole("button", { name: /save appearance/i }).click();
      await expect(page).toHaveURL(/\/settings\/tickets$/);
      await expect(radio).toBeChecked();
    };
    try {
      for (const colour of colours) {
        await choose(colour);
        await page.goto(base() + detailPath);
        for (const theme of ["light", "dark"] as const) {
          await page.emulateMedia({ colorScheme: theme });
          const label = `${colour} (${theme})`;
          await expect(internal).not.toBeChecked();
          const plain = await read();
          expect(plain.form, `${label}: an unchecked composer keeps the card`).toBe(plain.card);
          expect(plain.published, `${label}: the published note wears the colour`).not.toBe(
            plain.card,
          );
          await expect(submit).toHaveText("Reply", { useInnerText: true });
          await internal.check();
          const tinted = await read();
          expect(tinted.form, `${label}: the card takes the note colour`).toBe(tinted.published);
          expect(tinted.field, `${label}: the field takes the note colour`).toBe(tinted.published);
          expect(tinted.border, `${label}: the card keeps a visible edge`).not.toBe(tinted.form);
          await expect(submit).toHaveText("Add internal note", { useInnerText: true });
          await expect(
            page.getByRole("button", { name: "Add internal note", exact: true }),
          ).toBeVisible();
          await internal.uncheck();
          expect((await read()).form, `${label}: unchecking restores the card`).toBe(plain.card);
          await expect(page.getByRole("button", { name: "Reply", exact: true })).toBeVisible();
        }
      }
    } finally {
      await page.emulateMedia({ colorScheme: "light" });
      if (original) await choose(original);
    }
  });

  test("on a phone the tab bar never covers the composer's controls", async ({ page }) => {
    // Issue #544: a control that took focus while sitting under the fixed tab
    // bar stayed there, because it was inside the viewport. The scroll area
    // now reserves the bar, so focusing Saved replies, Mention, Internal comment or
    // Reply brings it clear of both bars and nothing is drawn over it.
    await loginAsSeeded(page);
    const id = await createTicketViaUi(page, {
      title: "Composer above the tab bar " + Date.now().toString(36),
      category: "General",
    });
    await page.setViewportSize({ width: 390, height: 844 });
    await page.goto(base() + `/tickets/${id}`);
    const form = page.locator("#ticket-detail form.comment-form");
    const controls: [string, ReturnType<Page["locator"]>][] = [
      ["Saved replies", form.locator(".comment-saved-replies-open")],
      ["Mention", form.locator(".comment-mentions-open")],
      ["Internal comment", form.locator("#comment-internal")],
      ["Reply", form.locator(".comment-submit")],
    ];
    for (const [label, control] of controls) {
      await expect(control, `${label} at ${page.url()}`).toHaveCount(1);
      // Park the control inside the viewport, under the tab bar, then focus it.
      await control.evaluate((el) => {
        window.scrollBy(0, el.getBoundingClientRect().bottom - (window.innerHeight - 4));
      });
      const parked = await control.evaluate((el) => el.getBoundingClientRect().bottom);
      expect(parked, `${label} starts under the tab bar`).toBeGreaterThan(844 - 56);
      await control.focus();
      await expect(control).toBeFocused();
      await expectClearOfChrome(control, `${label} @ 390px`);
    }
  });

  test("at 390px the header actions are a two-column grid of equal 44px buttons under the wrapped title", async ({
    page,
  }) => {
    // Issue #544: the header actions wrapped unevenly, Follow sat alone on a
    // full-width row and every label was off-centre. On a phone they are a
    // two-column grid in DOM order: equal widths, centred labels, 44px tall;
    // an odd count leaves the last one at half width. The title wraps above.
    await loginAsSeeded(page);
    const title = `A ticket title long enough to wrap onto more lines on a phone ${Date.now().toString(36)}`;
    const id = await createTicketViaUi(page, { title, category: "General" });
    await page.setViewportSize({ width: 390, height: 844 });
    await page.goto(base() + `/tickets/${id}`);

    const actions = page.locator("#ticket-detail .detail-actions");
    const expectGrid = async (labels: string[], state: string) => {
      await expect(actions.locator(".btn")).toHaveText(labels);
      const grid = await actions.evaluate((root) => {
        const area = root.getBoundingClientRect();
        const buttons = [...root.querySelectorAll<HTMLElement>(".btn")].map((button) => {
          const box = button.getBoundingClientRect();
          const range = document.createRange();
          range.selectNodeContents(button);
          const text = range.getBoundingClientRect();
          return {
            left: box.left,
            top: box.top,
            width: box.width,
            height: box.height,
            offCentre: Math.abs(text.left + text.width / 2 - (box.left + box.width / 2)),
          };
        });
        return { width: area.width, top: area.top, buttons };
      });
      const widths = grid.buttons.map((b) => b.width);
      expect(
        Math.max(...widths) - Math.min(...widths),
        `${state}: equal widths`,
      ).toBeLessThanOrEqual(1);
      for (const [index, button] of grid.buttons.entries()) {
        const name = `${state}: ${labels[index]}`;
        expect(button.height, `${name} is 44px tall`).toBeGreaterThanOrEqual(44);
        expect(button.offCentre, `${name} has a centred label`).toBeLessThanOrEqual(1.5);
        expect(button.width, `${name} never fills a row alone`).toBeLessThanOrEqual(grid.width / 2);
        // DOM order is reading order: left to right, then down.
        const column = index % 2;
        const row = Math.floor(index / 2);
        expect(button.left, `${name} column`).toBeCloseTo(grid.buttons[column].left, 0);
        expect(button.top, `${name} row`).toBeCloseTo(grid.buttons[row * 2].top, 0);
      }
      const field = page.locator("#ticket-title");
      if (await field.count()) {
        const wrap = await field.evaluate((el) => ({
          bottom: el.getBoundingClientRect().bottom,
          lines: el.clientHeight / Number.parseFloat(getComputedStyle(el).lineHeight),
          fits: el.scrollHeight <= el.clientHeight + 1 && el.scrollWidth <= el.clientWidth + 1,
        }));
        expect(wrap.bottom, `${state}: the title sits above the actions`).toBeLessThanOrEqual(
          grid.top,
        );
        expect(wrap.lines, `${state}: the long title wraps`).toBeGreaterThanOrEqual(2);
        expect(wrap.fits, `${state}: the whole title shows`).toBe(true);
      }
      await assertCanonicalScreen(page, {
        viewport: 390,
        label: `header grid ${state}`,
        url: page.url(),
        role: "root",
        consoleErrors: [],
        pageErrors: [],
        failedRequests: [],
        failedResponses: [],
      });
    };

    await expectGrid(
      ["Start", "Resolve", "Put on hold", "Cancel ticket", "Claim", "Follow"],
      "new",
    );
    await assertHtmxSwap(
      page,
      () => actions.getByRole("button", { name: "Claim", exact: true }).click(),
      {
        endpoint: `/tickets/${id}/assign`,
        method: "POST",
        expectedStatus: 200,
        hxTarget: "#ticket-detail",
      },
    );
    await transitionTo(page, "in_progress");
    await expectGrid(["Resolve", "Put on hold", "Cancel ticket", "Follow"], "assigned");
    await transitionTo(page, "resolved");
    await expectGrid(["Reopen", "Follow"], "resolved");
  });
});

test.describe("Ticket detail SLA panel (seeded)", () => {
  test.beforeAll(async () => {
    await startServer({ seed: true });
  });
  test.afterAll(async () => {
    await stopServer();
  });
  test.afterEach(async ({ page }) => {
    await page.context().clearCookies();
    await loginAsSeeded(page);
    await setSLAEnabled(page, false);
  });

  test("shows the overall state and one row per milestone with the time left", async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    const obs = collectObservability(page);
    await loginAsSeeded(page);
    await setSLAEnabled(page, true);
    const id = await createTicketViaUi(page, {
      title: "SLA detail " + Date.now().toString(36).slice(2, 8),
      description: "sla detail probe",
      category: "General",
      priority: "high",
    });

    await page.goto(base() + `/tickets/${id}`);
    await expect(page.locator("#ticket-detail")).toBeVisible();

    const slaSection = page
      .locator("#ticket-detail .prop-section")
      .filter({ has: page.locator(".prop-heading", { hasText: /^SLA/ }) });
    await expect(slaSection).toHaveCount(1);

    // The heading names the section and stays silent while the overall state is
    // on_track, then ONE row per milestone: its label and the time left. The
    // target, due and achieved rows are gone by decision; the frozen due
    // instant survives as the <time datetime> the countdown reads.
    const headings = slaSection.locator(".prop-heading");
    await expect(headings).toHaveCount(1);
    await expect(headings.nth(0)).toContainText("SLA");
    await expect(headings.nth(0).locator(".badge, .sla-dot")).toHaveCount(0);

    const milestoneRows = slaSection.locator(".prop-row");
    await expect(milestoneRows).toHaveCount(2);
    await expect(milestoneRows.nth(0).locator(".prop-label")).toHaveText("First response");
    await expect(milestoneRows.nth(0).locator(".badge, .sla-dot")).toHaveCount(1);
    await expect(milestoneRows.nth(1).locator(".prop-label")).toHaveText("Resolve");
    await expect(milestoneRows.nth(1).locator(".badge, .sla-dot")).toHaveCount(1);
    // on_track is the quiet default: no green pill anywhere in the section.
    await expect(slaSection.locator(".badge, .sla-dot")).toHaveCount(2);
    // Every state speaks, on_track included: an empty cell would mean the
    // ticket has no commitment at all, and the two must not look the same.
    await expect(slaSection).toContainText("On Track");

    // Both milestones are pending, so both carry the live countdown and each
    // keeps its absolute due instant in the <time datetime>.
    const dueTimes = slaSection.locator("[data-sla-countdown]");
    await expect(dueTimes).toHaveCount(2);
    for (let index = 0; index < 2; index += 1) {
      await expect(dueTimes.nth(index)).toHaveAttribute(
        "datetime",
        /\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z/,
      );
    }

    // The panel states the state and the time left, and nothing else.
    await expect(slaSection.getByText("Target", { exact: true })).toHaveCount(0);
    await expect(slaSection.getByText("Achieved", { exact: true })).toHaveCount(0);

    await assertCanonicalScreen(page, {
      viewport: 1280,
      label: "ticket detail SLA panel",
      url: page.url(),
      role: "root",
      consoleErrors: obs.consoleErrors,
      pageErrors: obs.pageErrors,
      failedRequests: obs.failedRequests,
      failedResponses: obs.failedResponses,
    });
  });
});

/**
 * Ticket detail SLA live countdown (issue #211, PR 6).
 *
 * The countdown is browser-owned: the server renders the ABSOLUTE due instant
 * in the <time datetime> and anchors the browser clock with data-server-now,
 * and the deferred /static/sla_countdown.js recomputes the remaining time from
 * that instant on every tick. Playwright's clock API installs a deterministic
 * client clock BEFORE navigation, so this journey can freeze and then
 * fast-forward the browser's "now" and prove the ticker moves while the
 * absolute instant in the markup survives.
 *
 * SLA is instance-wide: every journey enables it, creates its own committed
 * fixture, and restores it (disable) in afterEach, exactly like the panel
 * describe above.
 */
test.describe("Ticket detail SLA live countdown (seeded)", () => {
  test.beforeAll(async () => {
    await startServer({ seed: true });
  });
  test.afterAll(async () => {
    await stopServer();
  });
  test.afterEach(async ({ page }) => {
    await page.context().clearCookies();
    await loginAsSeeded(page);
    await setSLAEnabled(page, false);
  });

  test("the ticker moves with the frozen clock while the absolute due instant survives", async ({
    page,
  }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    const obs = collectObservability(page);
    await loginAsSeeded(page);
    await setSLAEnabled(page, true);
    const id = await createTicketViaUi(page, {
      title: "SLA countdown " + Date.now().toString(36).slice(2, 8),
      description: "sla countdown probe",
      category: "General",
      priority: "high",
    });

    // Install a deterministic client clock BEFORE navigating: the detail
    // page's deferred countdown script reads Date.now() during load and derives
    // its server/client offset from data-server-now. The high-priority target
    // (1 working hour) leaves the response due far ahead of the frozen instant.
    await page.clock.install({ time: new Date() });
    await page.goto(base() + `/tickets/${id}`);
    await expect(page.locator("#ticket-detail")).toBeVisible();

    const slaSection = slaPanel(page);
    await expect(slaSection).toHaveCount(1);
    const countdowns = slaSection.locator("[data-sla-countdown]");
    await expect(countdowns).toHaveCount(2);

    const response = countdowns.first();
    const resolve = countdowns.nth(1);
    const ticker = response.locator(".sla-countdown-ticker");
    const coarse = response.locator(".sla-countdown-coarse");

    // The script has run: the fast per-second value is aria-hidden, and the
    // accessible coarse span carries non-empty text for a screen reader.
    await expect(ticker).toHaveAttribute("aria-hidden", "true");
    await expect(ticker).not.toBeEmpty();
    await expect(coarse).not.toBeEmpty();

    // Freeze the browser clock at the current page instant. From here only the
    // fast-forward below can move the reading, so a changed text proves ticking
    // rather than a naturally elapsed wall clock.
    const heldAt = await page.evaluate(() => Date.now());
    await page.clock.pauseAt(heldAt + 5_000);

    const before = await ticker.textContent();
    const absoluteBefore = await response.getAttribute("datetime");
    expect(absoluteBefore).toMatch(/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z$/);

    await page.clock.fastForward(5_000);
    await expect(ticker).not.toHaveText(before ?? "");

    // The absolute truth must survive: the tick recomputed the text but never
    // rewrote the <time datetime> the server rendered.
    expect(await response.getAttribute("datetime")).toBe(absoluteBefore);

    // Fast-forward PAST the response due instant: the reading becomes the
    // stable "overdue" text, never negative time. The pending Resolve
    // milestone, seven working hours further out, is still counting down.
    const dueAt = Date.parse(absoluteBefore ?? "");
    const serverNow = Date.parse((await slaSection.getAttribute("data-server-now")) ?? "");
    await page.clock.fastForward(dueAt - serverNow + 60_000);
    await expect(ticker).toContainText("overdue");
    expect(await ticker.textContent()).not.toContain("-");
    await expect(resolve.locator(".sla-countdown-ticker")).not.toContainText("overdue");
    await expect(response).toHaveAttribute("datetime", absoluteBefore ?? "");

    // Hand the context back a running clock before afterEach restores the
    // instance-wide SLA switch.
    await page.clock.resume();

    await assertCanonicalScreen(page, {
      viewport: 1280,
      label: "ticket detail SLA live countdown",
      url: page.url(),
      role: "root",
      consoleErrors: obs.consoleErrors,
      pageErrors: obs.pageErrors,
      failedRequests: obs.failedRequests,
      failedResponses: obs.failedResponses,
    });
  });

  test("an achieved milestone drops the countdown and the list never loads the script", async ({
    page,
  }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    const obs = collectObservability(page);
    await loginAsSeeded(page);
    await setSLAEnabled(page, true);
    const id = await createTicketViaUi(page, {
      title: "SLA achieved " + Date.now().toString(36).slice(2, 8),
      description: "sla achieved probe",
      category: "General",
      priority: "high",
    });

    // A public staff comment is the FIRST-RESPONSE observation, so the Response
    // milestone becomes achieved on the detail page.
    await page.goto(base() + `/tickets/${id}`);
    await expect(page.locator("#ticket-detail")).toBeVisible();
    await page.getByLabel(/comment body/i).fill("first staff response");
    const commentPost = waitForExactPost(page, `/tickets/${id}/comments`);
    await page.getByRole("button", { name: "Reply" }).click();
    expect((await commentPost).status()).toBe(303);

    await page.goto(base() + `/tickets/${id}`);
    await expect(page.locator("#ticket-detail")).toBeVisible();
    const slaSection = slaPanel(page);
    await expect(slaSection).toHaveCount(1);

    // Response is achieved: its row carries the label and the state badge and
    // NO time at all — nothing ticks there. Only the pending Resolve milestone
    // carries the countdown.
    const rows = slaSection.locator(".prop-row");
    await expect(rows.nth(0).locator(".prop-label")).toHaveText("First response");
    await expect(rows.nth(0).locator(".sla-dot")).toHaveClass(/met/);
    await expect(rows.nth(0)).toContainText("Met");
    await expect(rows.nth(0).locator("[data-sla-countdown]")).toHaveCount(0);
    await expect(rows.nth(0).locator("time")).toHaveCount(0);
    await expect(rows.nth(1).locator(".prop-label")).toHaveText("Resolve");
    await expect(rows.nth(1).locator("[data-sla-countdown]")).toHaveCount(1);
    await expect(slaSection.locator("[data-sla-countdown]")).toHaveCount(1);

    // The list page never loads /static/sla_countdown.js: no script tag and no
    // request for it. The listener is attached after the detail render, so it
    // only observes the list navigation.
    const countdownRequests: string[] = [];
    page.on("request", (request) => {
      if (new URL(request.url()).pathname === "/static/sla_countdown.js") {
        countdownRequests.push(request.url());
      }
    });
    await page.goto(base() + "/tickets");
    await expect(page.locator("#ticket-list")).toBeVisible();
    await expect(page.locator('script[src^="/static/sla_countdown.js"]')).toHaveCount(0);
    expect(countdownRequests).toEqual([]);

    await assertCanonicalScreen(page, {
      viewport: 1280,
      label: "tickets list without the countdown script",
      url: page.url(),
      role: "root",
      consoleErrors: obs.consoleErrors,
      pageErrors: obs.pageErrors,
      failedRequests: obs.failedRequests,
      failedResponses: obs.failedResponses,
    });
  });
});

test.describe("Ticket detail — desk teammate tier (issue #543)", () => {
  test.beforeAll(async () => {
    await startServer({ seed: true });
    seedDeskFixture();
  });
  test.afterAll(async () => {
    await stopServer();
  });

  test("a teammate follows, comments and reassigns the ticket to themselves; the former holder stays", async ({
    page,
    browser,
  }) => {
    test.setTimeout(120_000);
    await page.setViewportSize({ width: 1280, height: 800 });
    await loginAsSeeded(page);
    const id = await fixtureTicketId(page, deskFixture.claimed);
    const unclaimedId = await fixtureTicketId(page, deskFixture.unclaimed);
    await logout(page);

    // Bruno, the holder: his mention list offers Eva (same desk) and never Hugo.
    const brunoContext = await browser.newContext({ viewport: { width: 1280, height: 800 } });
    const bruno = await brunoContext.newPage();
    await loginAsDeskAgent(bruno, "bruno");
    await bruno.goto(base() + `/tickets/${id}`);
    const mentions = bruno.locator("#ticket-detail [data-mentions]");
    await expect(mentions.locator(`[data-mention-name="${deskFixture.eva.name}"]`)).toHaveCount(1);
    await expect(mentions.locator(`[data-mention-name="${deskFixture.hugo.name}"]`)).toHaveCount(0);
    await expect(bruno.locator("#ticket-detail .comment-mentions-hint")).toHaveText(
      "Type @ to mention someone who can view this ticket.",
    );

    // Eva, the teammate: "Reassign to me" and Follow are the header's only
    // actions, Properties names Bruno, and nothing that changes the ticket is
    // rendered.
    await loginAsDeskAgent(page, "eva");
    await page.goto(base() + `/tickets/${id}`);
    const detail = page.locator("#ticket-detail");
    const actions = detail.locator(".detail-actions");
    await expect(actions.getByRole("button")).toHaveText(["Reassign to me", "Follow"]);
    await expect(detail.getByText("You can comment and follow")).toHaveCount(0);
    await expect(detail.locator("#ticket-title")).toHaveCount(0);
    await expect(detail.locator("#ticket-priority-value")).toHaveText("Critical");
    await expect(detail.locator("#assign-user-value")).toHaveText(deskFixture.bruno.name);
    await expect(
      detail.locator(".detail-steps").getByRole("button", { name: "Complete" }),
    ).toHaveCount(0);
    await expect(detail.getByLabel("Internal comment", { exact: true })).toBeVisible();

    // Follow swaps the detail in place.
    await assertHtmxSwap(page, () => actions.getByRole("button", { name: "Follow" }).click(), {
      endpoint: `/tickets/${id}/follow`,
      method: "POST",
      expectedStatus: 200,
      hxTarget: "#ticket-detail",
    });
    await expect(actions.getByRole("button", { name: "Following" })).toHaveAttribute(
      "aria-pressed",
      "true",
    );

    // An internal note is an ordinary native submission.
    const noteText = `db01 /var is full ${Date.now().toString(36).slice(2, 6)}`;
    await page.locator("#comment-body").fill(noteText);
    await detail.getByLabel("Internal comment", { exact: true }).check();
    const posted = waitForExactPost(page, `/tickets/${id}/comments`);
    await detail.getByRole("button", { name: "Add internal note", exact: true }).click();
    expect((await posted).status()).toBe(303);
    await expect(page.locator("#timeline")).toContainText(noteText);

    // "Reassign to me" opens Reassign ticket with Eva in To; Escape returns the
    // focus to the button, and the reason posts the reassignment in place.
    const reassign = actions.getByRole("button", { name: "Reassign to me" });
    const dialog = page.locator("#ticket-reassign-dialog");
    await reassign.click();
    await expect(dialog).toBeVisible();
    await expect(dialog.locator("#ticket-reassign-dialog-copy")).toHaveText(
      "Everyone who can view the ticket will see the reason in Activity.",
    );
    await expect(dialog.locator("[data-reassign-name]")).toHaveText(deskFixture.eva.name);
    await expect(dialog.getByLabel("Reason", { exact: true })).toBeFocused();
    await page.keyboard.press("Escape");
    await expect(dialog).toBeHidden();
    await expect(reassign).toBeFocused();
    await reassign.click();
    const reason = "Bruno is on leave today; taking it to keep the SLA.";
    await dialog.getByLabel("Reason", { exact: true }).fill(reason);
    await assertHtmxSwap(
      page,
      () => dialog.getByRole("button", { name: "Reassign", exact: true }).click(),
      {
        endpoint: `/tickets/${id}/assign`,
        method: "POST",
        expectedStatus: 200,
        hxTarget: "#ticket-detail",
      },
    );
    await expect(actions.getByRole("button", { name: "Reassign to me" })).toHaveCount(0);
    await expect(actions.getByRole("button", { name: "Resolve" })).toBeVisible();
    await expect(page.locator("#timeline")).toContainText(reason);

    // Bruno handed nothing over himself, yet he keeps viewing the ticket as a
    // teammate of its new holder.
    await bruno.reload();
    await expect(bruno.locator("#ticket-detail #assign-user-value")).toHaveText(
      deskFixture.eva.name,
    );
    await expect(
      bruno
        .locator("#ticket-detail .detail-actions")
        .getByRole("button", { name: "Reassign to me" }),
    ).toBeVisible();
    await brunoContext.close();

    // Hugo, of another desk, meets a ticket that does not exist.
    const hugoContext = await browser.newContext();
    const hugo = await hugoContext.newPage();
    await loginAsDeskAgent(hugo, "hugo");
    const missing = await hugo.goto(base() + `/tickets/${id}`);
    expect(missing?.status()).toBe(404);
    await expect(hugo.getByRole("heading", { name: "Page not found" })).toBeVisible();
    await hugoContext.close();

    // Commenting on a ticket still waiting for the desk works without claiming.
    await page.goto(base() + `/tickets/${unclaimedId}`);
    const question = "Which design tool exactly, and for how many people?";
    await page.locator("#comment-body").fill(question);
    const unclaimedPost = waitForExactPost(page, `/tickets/${unclaimedId}/comments`);
    await page
      .locator("#ticket-detail")
      .getByRole("button", { name: "Reply", exact: true })
      .click();
    expect((await unclaimedPost).status()).toBe(303);
    await expect(page.locator("#timeline")).toContainText(question);
    await expect(page.locator("#ticket-detail .error-banner")).toHaveCount(0);
    await expect(
      page
        .locator("#ticket-detail .detail-actions")
        .getByRole("button", { name: "Claim", exact: true }),
    ).toBeVisible();
    await expect(
      page.locator("#ticket-detail .detail-actions").getByRole("button", { name: "Start" }),
    ).toHaveCount(0);
  });
});
