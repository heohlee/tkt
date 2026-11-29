/**
 * Workflow builder: the canonical journeys for the single-column card editor.
 *
 * The screen edits the whole workflow definition in the browser and saves it in
 * ONE native POST; saving publishes the next immutable version underneath (S3),
 * and the operator never reads a version number (S9). These journeys prove what
 * only a browser shows: the client-side definition serialization, the one-open-card
 * editing model, keyboard reordering, the ending setting, the refusal states and
 * reuse (S3, S4, S5, S8).
 *
 * Exhaustive validation, version conflicts on the wire and authorization stay in
 * Go (internal/adapters/http/handlers_category_workflows_test.go).
 */
import { expect, test, type Page } from "@playwright/test";
import { startServer, stopServer } from "../server-lifecycle.js";
import { base, loginAsSeeded, seededCredentials } from "./helpers/auth.js";
import {
  assertCanonicalScreen,
  assertNoHorizontalOverflow,
  collectObservability,
} from "./helpers/layout.js";
import { createCategoryViaUi, createDeskViaUi } from "./helpers/navigation.js";
import {
  addStepField,
  addWorkflowStep,
  configureInstructionWorkflow,
  expectNoVersionCopy,
  openWorkflowBuilder,
  saveWorkflow,
  setOnFinish,
  setStepActor,
  setStepDesk,
  setStepInstructions,
  setStepStrategy,
  workflowCards,
  workflowSaveButton,
  workflowSavedLine,
} from "./helpers/workflow.js";

function unique(prefix: string): string {
  return `${prefix} ${Date.now().toString(36).slice(2, 8)}`;
}

/**
 * A desk the builder can route to. The seed leaves its "General Support" desk
 * without members, and the save gate refuses a routing step nobody can take
 * (S7), so a journey that publishes one staffs a desk of its own with the
 * reader first — the same arrangement the claim journey makes.
 */
async function staffedDesk(page: Page, prefix: string): Promise<string> {
  const deskName = unique(prefix);
  const deskID = await createDeskViaUi(page, deskName);
  await page.goto(base() + `/desks/${deskID}/edit`);
  const drawer = page.getByRole("dialog", { name: /Edit desk/i });
  await expect(drawer).toBeVisible();
  await drawer.locator("select#desk-member").selectOption({ label: seededCredentials.name });
  await drawer.getByRole("button", { name: "Add member" }).click();
  await expect(
    drawer.getByRole("listitem").filter({ hasText: seededCredentials.name }),
  ).toHaveCount(1);
  return deskName;
}

/** Submit the builder without expecting the save to succeed. */
async function submitWorkflow(page: Page, path: string): Promise<number> {
  const [response] = await Promise.all([
    page.waitForResponse(
      (candidate) =>
        candidate.request().method() === "POST" && new URL(candidate.url()).pathname === path,
    ),
    workflowSaveButton(page).click(),
  ]);
  await page.waitForLoadState("load");
  return response.status();
}

test.describe("Workflow builder", () => {
  test.beforeAll(async () => {
    await startServer({ seed: true });
  });
  test.afterAll(async () => {
    await stopServer();
  });

  test("the builder saves the whole definition, its fields and its ending as one new version", async ({
    page,
  }) => {
    test.setTimeout(90_000);
    await page.setViewportSize({ width: 1280, height: 900 });
    const obs = collectObservability(page);
    await loginAsSeeded(page);
    const categoryID = await createCategoryViaUi(page, unique("Laptop request"));
    // The desk is prepared before the builder opens: saving is one POST and
    // leaving the builder with unsaved cards asks first.
    const deskName = await staffedDesk(page, "Builder desk");
    const workflowPath = `/categories/${categoryID}/workflow`;
    await openWorkflowBuilder(page, categoryID);

    // A person step: the assignee answers, with two fields (one required) and a
    // single-choice field whose options are edited one per line.
    const person = await addWorkflowStep(page, "form");
    await setStepActor(person, "assignee");
    await setStepInstructions(person, "Check the model is in stock and record the asset tag.");
    await addStepField(person, { label: "Asset tag", required: true });
    await addStepField(person, { label: "Needs a dock", kind: "checkbox" });
    const day = await addStepField(person, { label: "Preferred day", kind: "single_select" });
    await expect(day.locator("[data-workflow-field-options]")).toBeVisible();
    await day.locator("[data-workflow-field-options-input]").fill("Monday\nTuesday");

    // A routing step: the desk takes it first-come.
    const routing = await addWorkflowStep(page, "assign_to_desk");
    await setStepDesk(routing, deskName);
    await setStepStrategy(routing, "claim");

    // The ending is a workflow setting, not a step.
    await setOnFinish(page, "resolve");

    // The cards summarize themselves while editing, and the save bar states the
    // unsaved edit without naming the version a press publishes.
    await expect(workflowCards(page).nth(0).locator("[data-workflow-summary]")).toHaveText(
      "Assignee · 3 fields, 1 required",
    );
    await expect(workflowCards(page).nth(1).locator("[data-workflow-summary]")).toHaveText(
      `${deskName} · Claim`,
    );
    await expect(page.locator("[data-workflow-save-state]")).toContainText("Unsaved changes");

    await saveWorkflow(page);
    await expect(workflowSavedLine(page)).toContainText("Saved by Alice Admin");
    // The save bar names the outcome only; the header already states who saved it
    // and when, and both stay free of version numbers (S9).
    await expect(page.locator("[data-workflow-save-state]")).toContainText("Saved");
    await expect(workflowSaveButton(page)).toHaveText("Save");
    await expectNoVersionCopy(page);

    // Reload proves the workflow is stored, not just rendered.
    await page.reload();
    await expect(workflowSavedLine(page)).toContainText("Saved by Alice Admin");
    await expectNoVersionCopy(page);
    await expect(workflowCards(page)).toHaveCount(2);
    await expect(workflowCards(page).nth(0).locator("[data-workflow-summary]")).toHaveText(
      "Assignee · 3 fields, 1 required",
    );
    await expect(page.locator('input[name="on_finish"][value="resolve"]')).toBeChecked();
    await expect(workflowCards(page).nth(0).getByLabel("Instructions")).toHaveValue(
      "Check the model is in stock and record the asset tag.",
    );

    await assertCanonicalScreen(page, {
      viewport: 1280,
      label: "workflow builder",
      url: page.url(),
      role: "root",
      consoleErrors: obs.consoleErrors,
      pageErrors: obs.pageErrors,
      failedRequests: obs.failedRequests,
      failedResponses: obs.failedResponses,
    });
    expect(new URL(page.url()).pathname).toBe(workflowPath);
  });

  test("a refused save keeps the posted edit and puts the finding on its step", async ({
    page,
  }) => {
    test.setTimeout(90_000);
    await page.setViewportSize({ width: 1280, height: 900 });
    await loginAsSeeded(page);
    const categoryID = await createCategoryViaUi(page, unique("Refused request"));
    await configureInstructionWorkflow(page, categoryID, "Keep this instruction");
    const path = `/categories/${categoryID}/workflow`;

    // A routing step with no desk cannot route anything, so the save is refused.
    const routing = await addWorkflowStep(page, "assign_to_desk");
    await expect(routing.locator("[data-workflow-desk]")).toHaveValue("");

    const status = await submitWorkflow(page, path);
    expect(status).toBe(422);
    await expect(page.locator("[data-workflow-card-error]")).toContainText("Step 2: choose a desk");
    await expect(workflowCards(page).nth(1)).toHaveClass(/has-error/);
    await expect(workflowCards(page).nth(1).locator("[data-workflow-toggle]")).toHaveAttribute(
      "aria-expanded",
      "true",
    );
    // The posted definition survives the refusal, and no version was created.
    await expect(workflowCards(page).nth(0).getByLabel("Instructions")).toHaveValue(
      "Keep this instruction",
    );
    await expect(workflowSavedLine(page)).toContainText("Saved by Alice Admin");
    await expect(workflowSaveButton(page)).toHaveText("Save");
  });

  test("a stale editor is refused and shown the current workflow", async ({ context, page }) => {
    test.setTimeout(90_000);
    await page.setViewportSize({ width: 1280, height: 900 });
    await loginAsSeeded(page);
    const categoryID = await createCategoryViaUi(page, unique("Stale request"));
    await configureInstructionWorkflow(page, categoryID, "Current instruction");
    const path = `/categories/${categoryID}/workflow`;

    // A second tab loads the same version before the first one saves.
    const stale = await context.newPage();
    await openWorkflowBuilder(stale, categoryID);
    await openWorkflowBuilder(page, categoryID);
    await setStepInstructions(workflowCards(page).nth(0), "Newer instruction");
    await saveWorkflow(page);
    await expect(page.locator("[data-workflow-saved-by]")).toContainText("Saved by Alice Admin");
    await expect(workflowCards(page).nth(0).getByLabel("Instructions")).toHaveValue(
      "Newer instruction",
    );

    await setStepInstructions(workflowCards(stale).nth(0), "Stale instruction");
    const status = await submitWorkflow(stale, path);
    expect(status).toBe(409);
    await expect(stale.locator("[data-workflow-conflict]")).toContainText(
      "Someone else saved this workflow while you were editing.",
    );
    await expect(stale.locator("[data-workflow-conflict]")).toContainText(
      "Your change was not saved; the latest workflow is shown below.",
    );
    // The refused page shows the CURRENT workflow, not the stale edit, and the
    // conflict notice names no version either (S9).
    await expect(stale.locator("[data-workflow-saved-by]")).toContainText("Saved by Alice Admin");
    await expectNoVersionCopy(stale);
    await expect(workflowCards(stale).nth(0).getByLabel("Instructions")).toHaveValue(
      "Newer instruction",
    );
    await stale.close();
  });

  test("keyboard move and remove reorder the definition that is saved", async ({ page }) => {
    test.setTimeout(90_000);
    await page.setViewportSize({ width: 1280, height: 900 });
    await loginAsSeeded(page);
    const categoryID = await createCategoryViaUi(page, unique("Reorder request"));
    await openWorkflowBuilder(page, categoryID);
    const first = await addWorkflowStep(page, "form");
    await setStepInstructions(first, "First step");
    const second = await addWorkflowStep(page, "form");
    await setStepInstructions(second, "Second step");

    // Alt+ArrowUp is the keyboard alternative to the drag grip.
    await workflowCards(page).nth(1).locator('[data-workflow-move="up"]').focus();
    await page.keyboard.press("Alt+ArrowUp");
    await expect(workflowCards(page).nth(0).locator("[data-workflow-summary]")).toContainText(
      "Second step",
    );
    await expect(page.locator("[data-workflow-live]")).toHaveText("Step moved to position 1.");

    // The per-card Move down control works from the keyboard too.
    await workflowCards(page).nth(0).locator('[data-workflow-move="down"]').focus();
    await page.keyboard.press("Enter");
    await expect(workflowCards(page).nth(0).locator("[data-workflow-summary]")).toContainText(
      "First step",
    );

    // Removing a card updates positions and announces the result.
    await workflowCards(page).nth(1).locator("[data-workflow-remove]").focus();
    await page.keyboard.press("Enter");
    await expect(workflowCards(page)).toHaveCount(1);
    await expect(page.locator("[data-workflow-live]")).toHaveText("Step removed.");
    await expect(workflowCards(page).nth(0).locator("[data-workflow-position]")).toHaveText("1");

    await saveWorkflow(page);
    await page.reload();
    await expect(workflowCards(page)).toHaveCount(1);
    await expect(workflowCards(page).nth(0).locator("[data-workflow-summary]")).toContainText(
      "First step",
    );
  });

  test("a real-mouse drag on the grip reorders the definition", async ({ page }) => {
    test.setTimeout(90_000);
    await page.setViewportSize({ width: 1280, height: 900 });
    await loginAsSeeded(page);
    const categoryID = await createCategoryViaUi(page, unique("Drag request"));
    await openWorkflowBuilder(page, categoryID);
    const first = await addWorkflowStep(page, "form");
    await setStepInstructions(first, "First step");
    const second = await addWorkflowStep(page, "form");
    await setStepInstructions(second, "Second step");
    await saveWorkflow(page);

    // The grip is scrolled to the middle of the viewport FIRST: the save bar is
    // sticky over the bottom edge, and a press that lands under it hits the bar
    // instead of the card.
    const grip = workflowCards(page).nth(0).locator("[data-workflow-drag]");
    await grip.evaluate((el: Element) => el.scrollIntoView({ block: "center" }));
    const from = await grip.boundingBox();
    const target = workflowCards(page).nth(1);
    const to = await target.boundingBox();
    expect(from, "the drag grip must be on screen").not.toBeNull();
    expect(to, "the card below must be on screen").not.toBeNull();

    // A REAL pointer drag, not a dispatched DragEvent: press the grip, travel in
    // steps to the lower half of the next card, release. The lower half is what
    // places the dragged card AFTER that one.
    await page.mouse.move(from!.x + from!.width / 2, from!.y + from!.height / 2);
    await page.mouse.down();
    await page.mouse.move(to!.x + to!.width / 2, to!.y + to!.height * 0.75, { steps: 12 });
    await page.mouse.up();

    // The DOM order IS the definition order, and the reorder is an unsaved edit.
    await expect(workflowCards(page).nth(0).locator("[data-workflow-summary]")).toContainText(
      "Second step",
    );
    await expect(workflowCards(page).nth(1).locator("[data-workflow-summary]")).toContainText(
      "First step",
    );
    await expect(workflowCards(page).nth(1).locator("[data-workflow-position]")).toHaveText("2");
    await expect(page.locator("[data-workflow-live]")).toHaveText("Step moved to position 2.");
    await expect(workflowSaveButton(page)).toBeEnabled();

    // The save publishes that order, and the reload proves it was stored.
    await saveWorkflow(page);
    await page.reload();
    await expect(workflowCards(page).nth(0).locator("[data-workflow-summary]")).toContainText(
      "Second step",
    );
    await expect(workflowCards(page).nth(1).locator("[data-workflow-summary]")).toContainText(
      "First step",
    );
  });

  test("the ending setting is a closing card outside the step list", async ({ page }) => {
    test.setTimeout(90_000);
    await page.setViewportSize({ width: 1280, height: 900 });
    await loginAsSeeded(page);
    const categoryID = await createCategoryViaUi(page, unique("Ending request"));
    await openWorkflowBuilder(page, categoryID);
    const only = await addWorkflowStep(page, "form");
    await setStepInstructions(only, "Do the work");

    const list = page.locator("[data-workflow-steps]");
    const ending = page.locator(".workflow-finish");
    await expect(ending).toBeVisible();
    // The ending is not a step: it sits outside the ordered list.
    await expect(list.locator(".workflow-finish")).toHaveCount(0);
    await expect(ending).toContainText("When the workflow ends");
    await setOnFinish(page, "close");
    await saveWorkflow(page);
    await page.reload();
    await expect(page.locator('input[name="on_finish"][value="close"]')).toBeChecked();
  });

  test("reuse copies another category's workflow here", async ({ page }) => {
    test.setTimeout(90_000);
    await page.setViewportSize({ width: 1280, height: 900 });
    await loginAsSeeded(page);
    const sourceName = unique("Reusable source");
    const sourceID = await createCategoryViaUi(page, sourceName);
    await configureInstructionWorkflow(page, sourceID, "Follow the source instructions");

    const targetID = await createCategoryViaUi(page, unique("Reuse target"));
    await openWorkflowBuilder(page, targetID);
    await page.locator(".workflow-reuse > summary").click();
    const cloneForm = page.locator(".workflow-reuse-body");
    await expect(cloneForm).toBeVisible();
    // Choosing a source is not a workflow edit: the bar keeps its previous
    // state, and a never-saved builder with no steps states no status text at
    // all, because the header already says nothing is saved.
    await cloneForm.locator("#clone-source").selectOption({ label: sourceName });
    await expect(page.locator("[data-workflow-save-text]")).toHaveText("");

    await Promise.all([
      page.waitForNavigation(),
      cloneForm.getByRole("button", { name: "Copy and save" }).click(),
    ]);
    await expect(page.locator("#save-feedback .save-feedback-message")).toHaveText("Saved");
    await expect(workflowSavedLine(page)).toContainText("Saved by Alice Admin");
    await expect(workflowCards(page).nth(0).locator("[data-workflow-summary]")).toContainText(
      "Follow the source instructions",
    );
  });

  test("unsaved edits guard navigation, and Discard restores the saved workflow", async ({
    page,
  }) => {
    test.setTimeout(90_000);
    await page.setViewportSize({ width: 1280, height: 900 });
    await loginAsSeeded(page);
    const categoryID = await createCategoryViaUi(page, unique("Dirty request"));
    await configureInstructionWorkflow(page, categoryID, "Saved instruction");
    const path = `/categories/${categoryID}/workflow`;
    await openWorkflowBuilder(page, categoryID);

    await setStepInstructions(workflowCards(page).nth(0), "Unsaved edit");
    await expect(page.locator("[data-workflow-save-state]")).toContainText("Unsaved changes");

    // A same-tab link asks first; Stay keeps the edit and the page.
    await page.locator(".page-breadcrumb a").click();
    const leave = page.locator("#workflow-leave-dialog");
    await expect(leave).toBeVisible();
    await leave.getByRole("button", { name: "Stay" }).click();
    await expect(leave).toBeHidden();
    await expect(page).toHaveURL(new RegExp(`${path}$`));
    await expect(workflowCards(page).nth(0).getByLabel("Instructions")).toHaveValue("Unsaved edit");

    // Discard on a link leaves through THAT link without persisting anything.
    await page.locator(".page-breadcrumb a").click();
    await expect(leave).toBeVisible();
    await Promise.all([
      page.waitForNavigation(),
      leave.getByRole("button", { name: "Discard changes" }).click(),
    ]);
    await expect(page).toHaveURL(/\/categories$/);

    // Discard changes on the builder restores the stored version instead.
    await openWorkflowBuilder(page, categoryID);
    await setStepInstructions(workflowCards(page).nth(0), "Another unsaved edit");
    await Promise.all([page.waitForNavigation(), page.locator("[data-workflow-discard]").click()]);
    await expect(workflowCards(page).nth(0).getByLabel("Instructions")).toHaveValue(
      "Saved instruction",
    );
    await expect(page.locator("[data-workflow-save-state]")).toHaveText("Saved");
    await expect(workflowSavedLine(page)).toContainText("Saved by Alice Admin");
  });

  test("the card list stacks and stays inside a phone viewport", async ({ page }) => {
    test.setTimeout(90_000);
    await page.setViewportSize({ width: 390, height: 844 });
    const obs = collectObservability(page);
    await loginAsSeeded(page);
    const categoryID = await createCategoryViaUi(page, unique("Phone request"));
    const deskName = await staffedDesk(page, "Phone desk");
    await openWorkflowBuilder(page, categoryID);
    const person = await addWorkflowStep(page, "form");
    await setStepActor(person, "assignee");
    await setStepInstructions(person, "Call the requester back");
    await addStepField(person, { label: "Phone number", required: true });
    const routing = await addWorkflowStep(page, "assign_to_desk");
    await setStepDesk(routing, deskName);
    await saveWorkflow(page);

    // One column: the open card's fields stack and the page never scrolls sideways.
    const row = workflowCards(page).nth(0).locator(".workflow-card-row");
    const columns = await row.evaluate((el) => getComputedStyle(el).gridTemplateColumns);
    expect(columns.split(" ").length, `card row columns ${columns} at 390px`).toBe(1);
    await assertNoHorizontalOverflow(page, 390);
    await assertCanonicalScreen(page, {
      viewport: 390,
      label: "workflow builder phone",
      url: page.url(),
      role: "root",
      consoleErrors: obs.consoleErrors,
      pageErrors: obs.pageErrors,
      failedRequests: obs.failedRequests,
      failedResponses: obs.failedResponses,
    });
  });
});
