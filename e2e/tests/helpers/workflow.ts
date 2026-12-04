/**
 * Workflow builder journeys (S3/S8).
 *
 * The builder edits the WHOLE definition in the browser and saves it in one
 * native POST: the page serializes the cards into a hidden `definition` field and
 * saving publishes the next immutable version underneath (save = publish). The
 * operator never reads a version number (S9). A journey therefore edits cards
 * and presses Save; there is no per-step request to drive, and no draft/publish
 * pair to distinguish.
 *
 * Selectors come from `web/templates/partials/workflow_builder.html`; the
 * exhaustive validation and authorization matrix stays in Go
 * (internal/adapters/http/handlers_category_workflows_test.go).
 */
import { expect, type Locator, type Page } from "@playwright/test";
import { base } from "./auth.js";

export type WorkflowStepKind = "form" | "assign_to_desk";
export type OnFinish = "leave_open" | "resolve" | "close";

/** Open one category's builder and wait for the editable surface. */
export async function openWorkflowBuilder(page: Page, categoryID: string): Promise<void> {
  await page.goto(base() + `/categories/${categoryID}/workflow`);
  await expect(page.locator("#workflow-builder")).toBeVisible({ timeout: 10_000 });
  await expect(page.locator("#workflow-form")).toBeVisible();
}

/** The step cards of the builder, in definition order. */
export function workflowCards(page: Page): Locator {
  return page.locator("#workflow-form [data-workflow-steps] [data-workflow-card]");
}

/**
 * Add a step and return its card. Adding is local: the new card is appended, it
 * is the one open, and its first control holds focus.
 */
export async function addWorkflowStep(page: Page, kind: WorkflowStepKind): Promise<Locator> {
  const cards = workflowCards(page);
  const before = await cards.count();
  await page.locator(`[data-workflow-add="${kind}"]`).click();
  await expect(cards).toHaveCount(before + 1);
  const card = cards.nth(before);
  await expect(card.locator("[data-workflow-body]")).toBeVisible();
  return card;
}

/** Open one card, collapsing whichever card was open. */
export async function openWorkflowStep(card: Locator): Promise<void> {
  const toggle = card.locator("[data-workflow-toggle]");
  if ((await toggle.getAttribute("aria-expanded")) !== "true") await toggle.click();
  await expect(card.locator("[data-workflow-body]")).toBeVisible();
}

export async function setStepInstructions(
  page: Page,
  card: Locator,
  instructions: string,
): Promise<void> {
  await openWorkflowStep(card);
  await card.locator("[data-workflow-instructions]").fill(instructions);
}

export async function setStepActor(
  card: Locator,
  actor: "requester" | "assignee",
): Promise<void> {
  await openWorkflowStep(card);
  await card.locator(`[data-workflow-actor][value="${actor}"]`).check();
}

/**
 * Add one field to a person step. A new row starts as an unlabeled short text
 * field, so the label is what makes it savable.
 */
export async function addStepField(
  page: Page,
  card: Locator,
  field: { label: string; kind?: string; required?: boolean },
): Promise<Locator> {
  await openWorkflowStep(card);
  const rows = card.locator("[data-workflow-field]");
  const before = await rows.count();
  await card.locator("[data-workflow-add-field]").click();
  await expect(rows).toHaveCount(before + 1);
  const row = rows.nth(before);
  await row.locator("[data-workflow-field-label]").fill(field.label);
  if (field.kind) await row.locator("[data-workflow-field-kind]").selectOption(field.kind);
  if (field.required) await row.locator("[data-workflow-field-required]").check();
  return row;
}

export async function setStepDesk(card: Locator, deskName: string): Promise<void> {
  await openWorkflowStep(card);
  const select = card.locator("[data-workflow-desk]");
  // The option's visible text also states the desk's member count, so the desk
  // is found by the name it carries as data and selected by its value.
  const option = select.locator(`option[data-desk-name="${deskName}"]`);
  await expect(option).toBeAttached();
  await select.selectOption((await option.getAttribute("value")) ?? "");
}

export async function setStepStrategy(
  card: Locator,
  strategy: "claim" | "least_loaded",
): Promise<void> {
  await openWorkflowStep(card);
  await card.locator(`[data-workflow-strategy][value="${strategy}"]`).check();
}

/** Choose what the workflow does when its last step completes (S5). */
export async function setOnFinish(page: Page, value: OnFinish): Promise<void> {
  await page.locator(`input[name="on_finish"][value="${value}"]`).check();
}

/**
 * The save control reads Save. It never names a version: S9 takes version
 * numbers out of the operator's view while the page keeps carrying the version
 * the save is based on underneath.
 */
export function workflowSaveButton(page: Page): Locator {
  return page.getByRole("button", { name: "Save", exact: true });
}

/**
 * The header line naming who saved the workflow and when, in one place. S9: it
 * replaces the version badge and the saved-by line with a single sentence.
 */
export function workflowSavedLine(page: Page): Locator {
  return page.locator("[data-workflow-saved-by]");
}

/**
 * S9: no version number reaches the operator anywhere on the builder, in either
 * language. The check reads the page's TEXT, so the identifiers the save
 * contract needs (`expected_version`, `data-workflow-version`) stay out of it,
 * exactly as they stay out of the operator's view.
 */
export async function expectNoVersionCopy(page: Page): Promise<void> {
  const visible = (await page.locator("body").innerText()).toLowerCase();
  expect(visible, `visible builder copy names a version: ${visible}`).not.toContain("version");
  expect(visible, `visible builder copy names a versión: ${visible}`).not.toContain("versión");
}

/**
 * Save the workflow. The form is a native POST, so saving navigates: the flash
 * toast the redirect lands on states the result.
 */
export async function saveWorkflow(page: Page): Promise<void> {
  const save = workflowSaveButton(page);
  await expect(save).toBeEnabled();
  await Promise.all([page.waitForNavigation(), save.click()]);
  await expect(page.locator("#workflow-builder")).toBeVisible();
  await expect(page.locator("#save-feedback .save-feedback-message")).toHaveText("Saved");
}

/**
 * The smallest publishable workflow: one person step that carries instructions
 * and no fields, for the assignee. Fixtures use it because it needs no desk and
 * no answers to complete.
 */
export async function configureInstructionWorkflow(
  page: Page,
  categoryID: string,
  instructions: string,
): Promise<void> {
  await openWorkflowBuilder(page, categoryID);
  const card = await addWorkflowStep(page, "form");
  await setStepActor(card, "assignee");
  await setStepInstructions(page, card, instructions);
  await saveWorkflow(page);
}
