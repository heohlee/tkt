/**
 * Ticket confirmation journeys (issue #55): requester awaits resolution
 * confirmation. Agent resolves; requester confirms (closes) or rejects
 * (returns to manual in_progress with workflow detached).
 */

import { expect, test, type Page } from "@playwright/test";
import { base, createUserAsAdmin, loginAs, loginAsSeeded, logout } from "./helpers/auth.js";
import { createCategoryViaUi, createTicketViaUi } from "./helpers/navigation.js";
import {
  assertNoHorizontalOverflow,
  assertNothingClipped,
  collectObservability,
  expectClearOfChrome,
} from "./helpers/layout.js";
import { assertHtmxSwap } from "./helpers/htmx.js";
import {
  applyAssignee,
  applyTransition,
  expectActionCard,
  pickerButton,
  transitionAction,
} from "./helpers/ticket.js";
import {
  addStepField,
  addWorkflowStep,
  openWorkflowBuilder,
  saveWorkflow,
  setOnFinish,
  setStepActor,
  setStepInstructions,
} from "./helpers/workflow.js";
import { startServer, stopServer } from "../server-lifecycle.js";

// ---------- Lifecycle ----------

test.describe("Ticket confirmation", () => {
  test.beforeAll(async () => {
    await startServer({ seed: true });
  });
  test.afterAll(async () => {
    await stopServer();
  });

  // ---------- Helpers ----------

  /**
   * Create a requester-owned ticket driven to `resolved`, then return it to the
   * requester. With a `workNote`, the admin first publishes a category whose one
   * person step asks the assignee for that note, then assigns the ticket to
   * themselves and answers the step, so the ticket carries a historical
   * completion — its answers and the person responsible — before it is resolved.
   * S4: one person step with optional fields, and the answer is the completion.
   */
  async function requesterOwnedResolvedTicket(
    page: Page,
    requesterEmail: string,
    requesterPassword: string,
    workNote: string | null = null,
  ): Promise<string> {
    // The caller is logged in as admin (to create the user); log out first so
    // the requester session is clean before they create their own ticket.
    await logout(page);
    let category = "General";
    if (workNote !== null) {
      await loginAsSeeded(page);
      category = "Confirmation notes " + Date.now().toString(36).slice(2, 8);
      const categoryID = await createCategoryViaUi(page, category);
      await openWorkflowBuilder(page, categoryID);
      const step = await addWorkflowStep(page, "form");
      await setStepActor(step, "assignee");
      await setStepInstructions(step, "Record what you changed");
      await addStepField(step, { label: "What was the fix", kind: "long_text" });
      await saveWorkflow(page);
      await logout(page);
    }
    // Requester (role user) creates the ticket → they become the requester.
    await loginAs(page, requesterEmail, requesterPassword);
    const title = "Confirmation probe " + Date.now().toString(36).slice(2, 8);
    const id = await createTicketViaUi(page, {
      title,
      description: "probe",
      category,
      priority: "high",
    });
    // Admin drives new → in_progress → resolved (the requester can't transition).
    await logout(page);
    await loginAsSeeded(page);
    if (workNote !== null) {
      // A person step asks its actor: as the assignee, the admin claims the
      // ticket first, then answers the step through its own form.
      await page.goto(base() + `/tickets/${id}`);
      await assertHtmxSwap(
        page,
        async () => {
          await applyAssignee(page, "Alice Admin");
        },
        {
          endpoint: `/tickets/${id}/assign`,
          method: "POST",
          expectedStatus: 200,
          hxTarget: "#ticket-detail",
        },
      );
      const pending = page.locator("#workflow-pending");
      await expect(pending.getByLabel("What was the fix")).toBeVisible();
      await assertHtmxSwap(
        page,
        async () => {
          await pending.getByLabel("What was the fix").fill(workNote);
          await pending.getByRole("button", { name: "Complete" }).click();
        },
        {
          endpoint: `/tickets/${id}/workflow/steps/1/complete`,
          method: "POST",
          expectedStatus: 200,
          hxTarget: "#ticket-detail",
        },
      );
      // The run ends with that step and the card stays as its read-only summary
      // (T7, S8), which is the history the rejected reopen has to keep.
      await expect(page.locator("#workflow-pending")).toHaveClass(/workflow-pending-finished/);
    }
    for (const target of ["in_progress", "resolved"] as const) {
      await page.goto(base() + `/tickets/${id}`);
      await expect(transitionAction(page, target)).toBeVisible();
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
    // Hand back to the requester for the confirmation step.
    await logout(page);
    await loginAs(page, requesterEmail, requesterPassword);
    return id;
  }

  test("requester confirms and the ticket closes with confirmation attribution", async ({
    page,
  }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await loginAsSeeded(page);
    const requesterEmail = `rose-${Date.now().toString(36).slice(2, 6)}@tkt.test`;
    const requesterPassword = "Secret123!42";
    await createUserAsAdmin(page, {
      name: "Rosa",
      email: requesterEmail,
      password: requesterPassword,
    });

    const id = await requesterOwnedResolvedTicket(page, requesterEmail, requesterPassword);
    const obs = collectObservability(page);

    // The resolved ticket awaits the requester's confirmation, so the list
    // opens it under "Needs your action" (issue #411, S8): the row names the
    // question and offers one primary Review action that lands on the existing
    // confirmation panel.
    await page.goto(base() + "/tickets");
    const listScreen = page.locator("#tickets-screen");
    await expect(listScreen.locator(".page-subtitle")).toHaveCount(0);
    const actionSection = listScreen
      .locator(".req-section")
      .filter({ has: page.locator("#action-tickets-title") });
    await expect(actionSection.locator("#action-tickets-title")).toHaveText(
      "Needs your action · 1",
    );
    const actionRow = actionSection
      .locator(".req-waiting")
      .filter({ hasText: "Confirmation probe" });
    await expect(actionRow).toHaveCount(1);
    await expect(actionRow.locator(".req-waiting-label")).toHaveText("Is your issue solved?");
    await expect(actionRow.locator(".badge")).toHaveCount(0);
    await expect(actionRow.getByRole("link", { name: "Review" })).toHaveAttribute(
      "href",
      `/tickets/${id}#resolution`,
    );
    // The section holds at the phone width like the rest of the list.
    await page.setViewportSize({ width: 390, height: 844 });
    await assertNoHorizontalOverflow(page, 390);
    await assertNothingClipped(page);
    await page.setViewportSize({ width: 1280, height: 800 });
    await actionRow.getByRole("link", { name: "Review" }).click();
    await expect(page).toHaveURL(new RegExp(`/tickets/${id}#resolution$`));
    await expect(page.locator("#resolution")).toBeVisible();
    // Issue #544: arriving at the anchor, the whole card lands below the
    // sticky top bar (and above the phone's tab bar), on a phone and on a
    // wide screen.
    for (const width of [390, 1440]) {
      // A fresh document per width: the same URL would only scroll, and the
      // phone drawer would still be sliding off canvas from the wide layout.
      await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
      await page.goto(base() + "/tickets");
      await page.goto(base() + `/tickets/${id}#resolution`);
      await expect(page.locator("#resolution")).toBeVisible();
      await expectClearOfChrome(page.locator("#resolution"), `#resolution @ ${width}px`);
    }
    await page.setViewportSize({ width: 1280, height: 800 });

    // Resolution confirmation panel visible for the requester.
    await expect(page.locator(".resolution-confirmation")).toBeVisible();
    await expect(page.getByText("Resolution confirmation")).toBeVisible();
    await expect(page.getByRole("heading", { name: /Is your issue solved/i })).toBeVisible();
    await expect(page.getByText(/Support marked this ticket as resolved/i)).toBeVisible();
    const confirmBtn = page.getByRole("button", { name: /Yes, close ticket/i });
    const rejectBtn = page.getByRole("button", { name: /No, I still need help/i });
    await expect(confirmBtn).toBeVisible();
    await expect(rejectBtn).toBeVisible();
    // A requester holds no ticket-edit capability — policy.go's RoleUser grants
    // only CapCreateTicket and CapCommentPublic — so no Move-to control can ever
    // work for them: it must be absent, not merely missing the `closed` option
    // (#263). This assertion used to pin the select as visible with `closed`
    // filtered out, which was a broken affordance that always returned 403. The
    // resolution panel above is the requester's real path.
    await expect(transitionAction(page, "in_progress")).toHaveCount(0);
    await expect(page.getByText("Reopen", { exact: true })).toHaveCount(0);

    const resp = await assertHtmxSwap(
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
    expect(resp.status()).toBe(200);

    // State `closed`; panel gone; comment hidden (closed rejects everyone).
    await expect(page.getByText("Closed").first()).toBeVisible({ timeout: 10_000 });
    await expect(page.locator(".resolution-confirmation")).toHaveCount(0);
    await expect(page.getByLabel(/comment body/i)).toHaveCount(0);
    // Refresh to prove persistence.
    await page.reload();
    await expect(page.getByText("Closed").first()).toBeVisible();

    // The closed ticket leaves the requester's open work and moves into the
    // folded "Closed" disclosure at the end of their list (issue #411,
    // S4/S8): the Needs-your-action section is gone, the header no longer
    // counts it, the disclosure names its own count, and it is collapsed until
    // the requester opens it.
    await page.goto(base() + "/tickets");
    await expect(listScreen.locator(".page-subtitle")).toHaveCount(0);
    await expect(listScreen.locator("#action-tickets-title")).toHaveCount(0);
    await expect(listScreen.locator("#open-tickets-title")).toHaveText("Open · 0");
    await expect(listScreen.locator(".req-empty")).toContainText("No requests yet");
    const closedFold = listScreen.locator("details.req-fold");
    await expect(closedFold).toHaveCount(1);
    await expect(closedFold.locator("summary")).toHaveText("Closed · 1");
    await expect(closedFold).not.toHaveAttribute("open", /.*/);
    await expect(closedFold.locator("li.req")).toBeHidden();
    await closedFold.locator("summary").click();
    const closedRow = closedFold.locator("li.req").filter({ hasText: "Confirmation probe" });
    await expect(closedRow).toHaveCount(1);
    await expect(closedRow.locator(".badge.closed")).toHaveText("Closed");
    // The disclosure and its rows hold at the phone width like the rest of the
    // list: nothing clipped, nothing pushing the page sideways.
    await page.setViewportSize({ width: 390, height: 844 });
    await assertNoHorizontalOverflow(page, 390);
    await assertNothingClipped(page);
    await page.setViewportSize({ width: 1280, height: 800 });
    // A folded row opens its ticket from anywhere on the row, like every other
    // list row: the disclosure around it must not swallow the click.
    const closedHref = await closedRow.getAttribute("data-href");
    await closedRow.locator(".req-meta").click();
    await expect(page).toHaveURL(new RegExp(`${closedHref}$`));
  });

  test("requester rejects and the ticket reopens as a detached manual in_progress", async ({
    page,
  }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await loginAsSeeded(page);
    const requesterEmail = `hugo-${Date.now().toString(36).slice(2, 6)}@tkt.test`;
    const requesterPassword = "Secret123!42";
    await createUserAsAdmin(page, {
      name: "Hugo",
      email: requesterEmail,
      password: requesterPassword,
    });

    const workNote = "Replaced the failed disk and restarted the worker";
    const id = await requesterOwnedResolvedTicket(
      page,
      requesterEmail,
      requesterPassword,
      workNote,
    );

    await page.goto(base() + `/tickets/${id}`);
    await expect(page.locator(".resolution-confirmation")).toBeVisible();
    // While the ticket still carries its workflow, the completed step's answers
    // stay in the activity under the labels the step asked them with (S4).
    const pinnedHistory = page.locator("#timeline .timeline-entry.timeline-form", {
      hasText: workNote,
    });
    await expect(pinnedHistory).toHaveCount(1);
    await expect(pinnedHistory.locator("dt")).toHaveText("What was the fix");
    await expect(pinnedHistory.locator("dd").first()).toHaveText(workNote);
    const rejectBtn = page
      .locator(".resolution-confirmation")
      .getByRole("button", { name: /No, I still need help/i });
    await expect(rejectBtn).toBeVisible();

    // Issue #541: "No, I still need help" asks for an OPTIONAL reason in a
    // dialog first; the ticket reopens only on confirm.
    await rejectBtn.click();
    const rejectDialog = page.locator("#ticket-reject-dialog");
    await expect(rejectDialog).toBeVisible();
    await expect(rejectDialog.locator("h2")).toHaveText("Return to the team");
    await expect(page.locator("#ticket-reject-dialog-copy")).toHaveText(
      "The ticket goes back to Alice Admin.",
    );
    await expect(page.locator("#ticket-reject-dialog-copy strong")).toHaveText("Alice Admin");
    await expect(page.locator('label[for="reject-reason"]')).toHaveText("Reason (optional)");
    await expect(page.locator('label[for="reject-reason"] .dialog-optional')).toHaveText(
      "(optional)",
    );
    const reason = page.locator("#reject-reason");
    await expect(reason).toBeFocused();
    await expect(reason).not.toHaveAttribute("required", /.*/);
    await expect(page.locator(".badge.resolved").first()).toBeVisible();
    const rejectReason = "Accounting still cannot invoice since 16:00.";
    await reason.fill(rejectReason);

    const resp = await assertHtmxSwap(
      page,
      async () => {
        await rejectDialog.getByRole("button", { name: /No, I still need help/i }).click();
      },
      {
        endpoint: `/tickets/${id}/confirmation`,
        method: "POST",
        expectedStatus: 200,
        hxTarget: "#ticket-detail",
      },
    );
    expect(resp.status()).toBe(200);
    // Activity: a red card whose head names the requester with their You pill
    // and whose body is their words (issue #541).
    const rejection = page.locator("#timeline .timeline-act", {
      hasText: "rejected the resolution",
    });
    await expect(rejection.locator(".narrative")).toHaveText("Hugo You rejected the resolution");
    await expect(rejection.locator(".timeline-body")).toHaveText(rejectReason);
    await expectActionCard(rejection, "red");

    // State `In Progress`; the confirmation panel is gone. Issue #542: the
    // rejection voided the workflow, so Steps stays as history and says so —
    // the step that ran ticked, no progress bar, no step to complete.
    await expect(page.getByText("In Progress").first()).toBeVisible({ timeout: 10_000 });
    await expect(page.locator(".resolution-confirmation")).toHaveCount(0);

    // Issue #264: the detached reopen must keep the historical completion row and
    // the person responsible, and the retained assignee, for the requester,
    // before and after a reload. Issue #542: the run remembers the version it
    // walked, so the step's answers stay under the labels it asked them with,
    // and the entry reads "completed the step".
    const assertReopenedHistory = async () => {
      const steps = page.locator("#workflow-pending");
      await expect(steps).toHaveClass(/workflow-pending-ended/);
      await expect(steps.locator(".workflow-checklist-count")).toHaveText(
        "Workflow ended · handled manually",
      );
      await expect(steps.getByRole("progressbar")).toHaveCount(0);
      await expect(steps.locator(".workflow-checklist-step.is-done")).toHaveCount(1);
      await expect(steps.locator("form")).toHaveCount(0);
      const completedTask = page.locator("#timeline .timeline-entry.timeline-event", {
        hasText: "completed the step",
      });
      await expect(completedTask).toHaveCount(1);
      // One grammar (issue #386, S3): the head line carries the actor and the
      // verb.
      await expect(completedTask.locator(".timeline-entry-head .narrative")).toHaveText(
        "Alice Admin completed the step",
      );
      await expect(completedTask).toHaveClass(/timeline-form/);
      await expect(completedTask.locator("dt")).toHaveText("What was the fix");
      await expect(completedTask.locator("dd").first()).toHaveText(workNote);
      await expect(page.locator("#timeline")).not.toContainText("submitted work details");
      // The requester reads the assignee, never a picker (issue #263, S6).
      await expect(page.locator("#assign-user-value")).toHaveText("Alice Admin");
    };
    await assertReopenedHistory();

    await page.reload();
    await expect(page.getByText("In Progress").first()).toBeVisible();
    await assertReopenedHistory();
  });

  test("the last step completes and resolves with a closing note the requester reads", async ({
    page,
  }) => {
    test.setTimeout(90_000);
    await page.setViewportSize({ width: 1280, height: 800 });
    await loginAsSeeded(page);
    const suffix = Date.now().toString(36).slice(2, 8);
    const requesterEmail = `dani-${suffix}@tkt.test`;
    const requesterPassword = "Secret123!42";
    await createUserAsAdmin(page, {
      name: "Dani Usuario",
      email: requesterEmail,
      password: requesterPassword,
    });
    // A workflow whose one person step belongs to the assignee and which ends
    // by resolving the ticket.
    const category = "Resolving workflow " + suffix;
    const categoryID = await createCategoryViaUi(page, category);
    await openWorkflowBuilder(page, categoryID);
    const step = await addWorkflowStep(page, "form");
    await setStepActor(step, "assignee");
    await setStepInstructions(step, "Handle the ticket");
    await setOnFinish(page, "resolve");
    await saveWorkflow(page);
    await logout(page);

    await loginAs(page, requesterEmail, requesterPassword);
    const id = await createTicketViaUi(page, {
      title: "Production server down " + suffix,
      description: "nobody can invoice",
      category,
      priority: "high",
    });
    await logout(page);
    await loginAsSeeded(page);
    await page.goto(base() + `/tickets/${id}`);
    await assertHtmxSwap(page, () => applyAssignee(page, "Alice Admin"), {
      endpoint: `/tickets/${id}/assign`,
      method: "POST",
      expectedStatus: 200,
      hxTarget: "#ticket-detail",
    });

    // The step that resolves says so, and asks for an optional closing note
    // before anything is posted.
    const pending = page.locator("#workflow-pending");
    const complete = pending.locator(".workflow-pending-complete");
    await expect(complete).toHaveText("Complete and resolve");
    await complete.click();
    const dialog = page.locator("#workflow-resolve-dialog");
    await expect(dialog).toBeVisible();
    await expect(dialog.locator("h2")).toHaveText("Complete and resolve");
    await expect(page.locator("#workflow-resolve-dialog-copy")).toHaveText(
      "This resolves the ticket; Dani Usuario will read the note and confirm the result.",
    );
    await expect(page.locator('label[for="closing-note"]')).toHaveText("Closing note (optional)");
    await expect(page.locator("#closing-note")).toBeFocused();
    // Cancel leaves the step pending and the ticket unresolved.
    await dialog.getByRole("button", { name: "Cancel" }).click();
    await expect(dialog).toBeHidden();
    await expect(page.locator(".detail-state .badge")).toHaveText("New");

    const note = "Restarted the ERP service; invoicing works again.";
    await complete.click();
    await page.locator("#closing-note").fill(note);
    await assertHtmxSwap(
      page,
      () => dialog.getByRole("button", { name: "Complete and resolve" }).click(),
      {
        endpoint: `/tickets/${id}/workflow/steps/1/complete`,
        method: "POST",
        expectedStatus: 200,
        hxTarget: "#ticket-detail",
      },
    );
    await expect(page.locator(".detail-state .badge")).toHaveText("Resolved");
    const closing = page.locator("#timeline .timeline-comment", { hasText: note });
    await expect(closing.locator(".narrative")).toContainText("resolved the ticket");
    await expect(closing.locator(".timeline-body")).toHaveText(note);
    // The closing note is a green card (issue #541).
    await expectActionCard(closing, "green");
    // One entry for the resolution: no automatic line beside the note.
    await expect(page.locator("#timeline")).not.toContainText("moved the ticket to resolved");
    // Issue #542: the assignee's step reads as what they did, signed by them.
    const stepDone = page.locator("#timeline .timeline-event", { hasText: "completed the step" });
    await expect(stepDone.locator(".narrative")).toHaveText("You completed the step");
    await expect(page.locator("#timeline")).not.toContainText("submitted work details");

    // The note is public: the requester reads it before confirming.
    await logout(page);
    await loginAs(page, requesterEmail, requesterPassword);
    await page.goto(base() + `/tickets/${id}`);
    await expect(page.locator(".resolution-confirmation")).toBeVisible();
    const seen = page.locator("#timeline .timeline-comment", { hasText: note });
    await expect(seen.locator(".narrative")).toHaveText("Alice Admin resolved the ticket");
    await expectActionCard(seen, "green");
  });

  test("requester-owned resolved ticket viewed by an agent hides the panel and blocks manual close", async ({
    page,
  }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await loginAsSeeded(page);
    const requesterEmail = `leo-${Date.now().toString(36).slice(2, 6)}@tkt.test`;
    const requesterPassword = "Secret123!42";
    await createUserAsAdmin(page, {
      name: "Leo",
      email: requesterEmail,
      password: requesterPassword,
    });

    const id = await requesterOwnedResolvedTicket(page, requesterEmail, requesterPassword);

    // View as the seeded admin (not the requester): no panel, no comment form, no `closed` in Move-to.
    await logout(page);
    await loginAsSeeded(page);
    await page.goto(base() + `/tickets/${id}`);
    await expect(page.locator(".resolution-confirmation")).toHaveCount(0);
    await expect(page.getByLabel(/comment body/i)).toHaveCount(0);
    // The closure gate keeps Close off the header; the reopen is the only action.
    await expect(
      page.locator(
        '#ticket-detail .detail-actions form.detail-action:has(input[name="to"][value="closed"])',
      ),
    ).toHaveCount(0);
    await expect(transitionAction(page, "in_progress")).toBeVisible();
  });
});
