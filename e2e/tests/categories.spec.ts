/**
 * Categories journeys: the catalog tree, the category drawer, the row menus.
 *
 * The workflow builder has its own canonical journeys in workflow-builder.spec.ts
 * (S3/S8). This file still reads a workflow's effect where a category owns it: a
 * saved workflow decides the row's badge and which desk answers a ticket, and the
 * ticket detail's step checklist (#workflow-pending) shows the run. The row badge
 * states the saved state, never a version number (S9).
 */

import {
  test,
  expect,
  type Locator,
  type Page,
  type Request,
  type Response,
  type Route,
} from "@playwright/test";
import { startServer, stopServer } from "../server-lifecycle.js";
import { loginAsSeeded, base, seededCredentials } from "./helpers/auth.js";
import {
  assertNoHorizontalOverflow,
  assertCanonicalScreen,
  collectObservability,
} from "./helpers/layout.js";
import { assertHtmxSwap } from "./helpers/htmx.js";
import {
  catalogCategoryRow,
  catalogNode,
  catalogNodeId,
  createCategoryInFolder,
  createCategoryViaUi,
  createDeskViaUi,
  createFolderViaUi,
  createTicketViaUi,
  selectCatalogDesk,
  toggleCatalogNode,
} from "./helpers/navigation.js";
import { applyAssignee, currentAssignee, pickerButton } from "./helpers/ticket.js";
import {
  addStepField,
  addWorkflowStep,
  openWorkflowBuilder,
  saveWorkflow,
  setStepActor,
  setStepDesk,
  setStepInstructions,
  setStepStrategy,
} from "./helpers/workflow.js";

/** The row-level menu trigger of one catalog row (table row or tree node). */
function rowMenu(node: Locator): Locator {
  return node.locator("[data-category-menu]").first();
}

/**
 * Steps left Activity (issue #438, S9): the published run's checklist is its own
 * card that reads before the Activity card, and it is no longer a timeline
 * entry. The workflow progression checks below it stay exactly as they were.
 */
async function expectStepsCardBeforeActivity(page: Page) {
  await expect(page.locator(".detail-steps #workflow-pending")).toHaveCount(1);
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
 * The Steps card's measured accent highlight (issue #438, S4): the outline is
 * decoration a screenshot cannot be trusted for at ten percent ink, so the
 * settled computed border and ring are compared against the served `--accent`
 * token itself. `plain` asserts the opposite: an ordinary hairline card.
 */
async function stepsHighlight(page: Page): Promise<{ border: string; ring: string }> {
  return page.evaluate(() => {
    const card = document.querySelector(".detail-steps");
    if (!card) throw new Error("no Steps card at " + window.location.pathname);
    const style = getComputedStyle(card);
    const probe = document.createElement("div");
    probe.style.color = getComputedStyle(document.documentElement)
      .getPropertyValue("--accent")
      .trim();
    document.body.appendChild(probe);
    const accent = getComputedStyle(probe).color;
    probe.remove();
    return { border: style.borderTopColor, ring: `${accent}|${style.boxShadow}` };
  });
}

async function expectStepsHighlighted(page: Page) {
  const highlight = await stepsHighlight(page);
  const accent = highlight.ring.split("|")[0];
  expect(highlight.border, "the Steps card border must be the accent token").toBe(accent);
  expect(highlight.ring, "the Steps card must carry the accent ring").not.toBe(`${accent}|none`);
}

async function expectStepsPlain(page: Page) {
  const highlight = await stepsHighlight(page);
  const accent = highlight.ring.split("|")[0];
  expect(highlight.border, "a passive Steps card keeps the plain hairline").not.toBe(accent);
  expect(highlight.ring, "a passive Steps card carries no accent ring").toBe(`${accent}|none`);
}

/** The open menu panel of one tree node. */
function openRowMenu(node: Locator): Locator {
  return node.locator(".category-overflow-menu:not([hidden])");
}

async function assertDrawerHtmxSwap(
  page: Page,
  trigger: () => Promise<void>,
  options: { endpoint: (url: string) => boolean; expectedUrl: RegExp },
): Promise<Response> {
  const target = page.locator("#category-drawer-host");
  await expect(target).toHaveCount(1);
  const targetBefore = await target.innerHTML();
  const h1 = page.locator("h1").first();
  const h1Before = await h1.textContent();
  const navigations: Array<{ method: string; url: string }> = [];
  const navigationHandler = (request: Request) => {
    if (request.isNavigationRequest() && request.frame() === page.mainFrame()) {
      navigations.push({ method: request.method(), url: request.url() });
    }
  };

  try {
    page.on("request", navigationHandler);
    const responsePromise = page.waitForResponse(
      (response) =>
        response.request().headers()["hx-request"] === "true" &&
        response.request().method() === "GET" &&
        options.endpoint(response.url()),
    );
    await trigger();
    const response = await responsePromise;
    expect(response.status()).toBe(200);
    expect(response.headers()["hx-retarget"]).toBe("#category-drawer-host");
    await expect.poll(() => target.innerHTML()).not.toBe(targetBefore);
    await expect(page).toHaveURL(options.expectedUrl);
    expect(navigations).toEqual([]);
    expect(await h1.textContent()).toBe(h1Before);
    return response;
  } finally {
    page.removeListener("request", navigationHandler);
  }
}

/** Open the exact category's details, waiting for a fetch only when not cached. */
// The permanent inspector (>= 1100px) has no row pencil: selecting the row and
// pressing Enter is the public way to open and focus its properties.
async function openRowDetails(row: Locator): Promise<void> {
  await row.focus();
  await row.press("Enter");
}

async function openCategoryDetails(
  page: Page,
  row: Locator,
  expected: { name: string; description: string },
): Promise<Locator> {
  const id = await catalogNodeId(row, `category ${expected.name}`);
  const details = page.getByRole("region", { name: expected.name, exact: true });
  const responsePromise = (await details.count())
    ? null
    : page.waitForResponse(
        (response) =>
          response.request().method() === "GET" &&
          new URL(response.url()).pathname === `/categories/${id}/details`,
      );
  await openRowDetails(row);
  if (responsePromise)
    expect((await responsePromise).status(), `the details for ${expected.name}`).toBe(200);
  const drawer = details;
  await expect(drawer).toBeVisible();
  const name = drawer.getByLabel("Name", { exact: true });
  await expect(name).toBeFocused();
  await expect(name).toHaveValue(expected.name);
  await expect(drawer.getByLabel("Description", { exact: true })).toHaveValue(expected.description);
  return drawer;
}

test.describe("Categories", () => {
  test.beforeAll(async () => {
    await startServer({ seed: true });
  });
  test.afterAll(async () => {
    await stopServer();
  });

  // ---------------------------------------------------------------------------
  // The catalog folder tree (issue #484). Folders nest without limit and hold
  // categories. A category's workflow steps decide which desk handles it, so a
  // row shows the workflow, not a desk.
  // ---------------------------------------------------------------------------

  test("the catalog opens in the tree with categories and their workflows", async ({ page }) => {
    await loginAsSeeded(page);
    for (const width of [1280, 390]) {
      await page.setViewportSize({ width, height: 900 });
      const obs = collectObservability(page);
      await page.goto(base() + "/categories");
      await expect(page.locator("h1")).toHaveText("Catalog");
      // The seed's catalog: migration 0045 removed the empty General › General
      // folders the old department and desk left behind (S17), so the seeded
      // categories sit at the top level.
      await expect(catalogNode(page, "folder", "General")).toHaveCount(0);
      const general = catalogCategoryRow(page, "General");
      await expect(general).toHaveCount(1);
      await expect(general.locator(".catalog-desk-chip")).toHaveCount(0);
      await expect(general.locator(".catalog-badge").first()).toContainText("Workflow ready");
      await expect(page.locator(".catalog-folder-tree")).toBeVisible();
      await assertCanonicalScreen(page, {
        viewport: width,
        label: `catalog tree @ ${width}`,
        url: page.url(),
        role: "root",
        consoleErrors: obs.consoleErrors,
        pageErrors: obs.pageErrors,
        failedRequests: obs.failedRequests,
        failedResponses: obs.failedResponses,
      });
    }
  });

  test("folders are created and nested in the tree", async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 900 });
    await loginAsSeeded(page);
    await page.goto(base() + "/categories");
    const top = "Browse " + Date.now().toString(36);

    await page.locator('[role="tree"]').focus();
    await page.keyboard.press("Shift+F10");
    await page.getByRole("menuitem", { name: "New folder", exact: true }).click();
    const input = page.locator('.catalog-inline-create input[name="name"]');
    await input.fill(top);
    await input.press("Enter");
    const topRow = catalogNode(page, "folder", top);
    await expect(topRow).toHaveCount(1);
    await expect(page.locator("[data-catalog-create-row]")).toHaveCount(0);
    await expect(topRow).toHaveAttribute("aria-selected", "true");
    await topRow.locator(":scope > .catalog-tree-row").hover();
    await topRow.locator(":scope > .catalog-tree-row [data-catalog-add]").click();
    const nestedCreator = page.locator("[data-catalog-create-row]");
    await expect(nestedCreator).toHaveAttribute("data-folder-id", await catalogNodeId(topRow, top));
    await nestedCreator.getByRole("button", { name: "Folder", exact: true }).click();
    await input.fill("Hardware");
    await input.press("Enter");
    const child = catalogNode(page, "folder", "Hardware");
    await expect(child).toHaveCount(1);
    await expect(child).toHaveAttribute("data-parent-id", await catalogNodeId(topRow, top));
    await expect(nestedCreator).toHaveCount(0);
    await expect(child).toHaveAttribute("aria-selected", "true");
    await topRow.locator(":scope > .catalog-tree-row [data-catalog-add]").click();
    await expect(nestedCreator).toHaveAttribute("data-folder-id", await catalogNodeId(topRow, top));
    await nestedCreator.getByRole("button", { name: "Folder", exact: true }).click();
    await input.fill("HARDWARE");
    const refusal = page.waitForResponse(
      (response) => response.url().endsWith("/categories/folders") && response.status() === 409,
    );
    await input.press("Enter");
    await refusal;
    await expect(page.locator(".catalog-inline-create .catalog-inline-error")).toHaveText(
      "A folder with that name already exists here.",
    );
    await expect(input).toHaveAttribute("aria-invalid", "true");
    await input.press("Escape");
    await expect(child).toHaveCount(1);
    await expect(page).toHaveURL(/\/categories$/);
    await page.reload();
    await expect(topRow).toHaveCount(1);
    await expect(child).toHaveAttribute("data-parent-id", await catalogNodeId(topRow, top));
  });

  test("a folder never moves into itself and a folder with contents is not deleted", async ({
    page,
  }) => {
    await page.setViewportSize({ width: 1280, height: 900 });
    await loginAsSeeded(page);
    const suffix = Date.now().toString(36);
    const parentID = await createFolderViaUi(page, "Parent " + suffix);
    const childID = await createFolderViaUi(page, "Child " + suffix, parentID);

    // The move drawer offers neither the folder nor anything below it.
    await page.goto(base() + `/categories/folders/${parentID}/move`);
    const move = page.getByRole("dialog", { name: /Move/i });
    await expect(move).toBeVisible();
    await expect(move.locator(`select[name=folder_id] option[value="${parentID}"]`)).toHaveCount(0);
    await expect(move.locator(`select[name=folder_id] option[value="${childID}"]`)).toHaveCount(0);
    await expect(move).toContainText("Moving never changes workflows or existing tickets.");

    // Deleting the parent asks first and is refused while it holds the child.
    await page.goto(base() + `/categories?folder=${parentID}`);
    await catalogNode(page, "folder", "Parent " + suffix)
      .locator(":scope > .catalog-tree-row [data-category-menu]")
      .click();
    await page.getByRole("menuitem", { name: "Delete folder" }).click();
    const confirm = page.locator("#category-delete-dialog");
    await expect(confirm.locator("#category-delete-title")).toHaveText(
      `Delete the folder “Parent ${suffix}”?`,
    );
    await confirm.locator("[data-category-delete-confirm]").click();
    await expect(page.locator(".error-banner")).toHaveText(
      "This folder isn't empty. Move or delete its folders and categories first.",
    );
    await expect(page).toHaveURL(new RegExp(`/categories\\?folder=${parentID}$`));
    await expect(catalogNode(page, "folder", "Child " + suffix)).toHaveCount(1);
  });

  test("a category is created in a folder without a desk and moved without touching its workflow", async ({
    page,
  }) => {
    await page.setViewportSize({ width: 1280, height: 2000 });
    await loginAsSeeded(page);
    const suffix = Date.now().toString(36);
    const folderID = await createFolderViaUi(page, "Access " + suffix);
    const name = "Password reset " + suffix;

    await page.goto(base() + `/categories?folder=${folderID}`);
    const folder = page.locator(`li[data-level="folder"][data-catalog-id="${folderID}"]`);
    await folder.locator(":scope > .catalog-tree-row").hover();
    await folder.locator(":scope > .catalog-tree-row [data-catalog-add]").click();
    const create = page.locator(".catalog-inline-create");
    await expect(create).toHaveAttribute("data-folder-id", folderID);
    // Workflow steps name the desk (issue #491, S1), so the row asks only for a name.
    await expect(create.locator("select")).toHaveCount(0);
    await create.locator('input[name="name"]').fill(name);
    await create.locator('input[name="name"]').press("Enter");
    await expect(catalogCategoryRow(page, name)).toHaveCount(1);
    await expect(create).toHaveCount(0);
    await expect(catalogCategoryRow(page, name)).toHaveAttribute("aria-selected", "true");
    await expect(page).toHaveURL(new RegExp(`/categories\\?folder=${folderID}$`));
    const row = catalogCategoryRow(page, name);
    await expect(row.locator(".catalog-desk-chip")).toHaveCount(0);

    // Editing shows the folder the category has, and no desk.
    const editDrawer = await openCategoryDetails(page, row, { name, description: "" });
    await expect(editDrawer.locator("input[name=folder_id]")).toHaveValue(folderID);
    await expect(editDrawer.locator("select[name=desk_id]")).toHaveCount(0);
    await editDrawer.getByRole("button", { name: "Discard" }).click();
    await expect(editDrawer).toBeVisible();
    await expect(editDrawer.getByRole("button", { name: "Save changes" })).toBeDisabled();
    await expect(row).toBeFocused();

    // Moving to the top level keeps the category's id and workflow link.
    const id = await catalogNodeId(row, `category ${name}`);
    const tree = page.locator(".catalog-tree");
    const box = await tree.boundingBox();
    if (!box) throw new Error("missing catalog tree");
    await row.locator(":scope > .catalog-tree-row").hover();
    await row.locator(":scope > .catalog-tree-row > .catalog-drag-grip").dragTo(tree, {
      targetPosition: { x: box.width / 2, y: box.height - 20 },
    });
    await expect(row).toHaveAttribute("data-parent-id", "0");
    await page.goto(base() + "/categories");
    const moved = catalogCategoryRow(page, name);
    await expect(moved).toHaveCount(1);
    expect(await catalogNodeId(moved, name)).toBe(id);
    await expect(moved.getByRole("link", { name })).toHaveAttribute(
      "href",
      `/categories/${id}/workflow`,
    );
  });

  test("search and Needs attention filter the tree in place", async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 900 });
    await loginAsSeeded(page);
    const suffix = Date.now().toString(36);
    const folder = "Searchable " + suffix;
    const folderID = await createFolderViaUi(page, folder);
    await createCategoryInFolder(page, {
      name: "Inside " + suffix,
      folderID,
    });

    {
      await page.goto(base() + "/categories");
      const search = page.getByRole("searchbox", { name: "Search folders and categories" });
      await search.fill(folder);
      await search.press("Enter");
      await expect(page).toHaveURL(/q=Searchable/);
      // A folder's name reaches the categories below it.
      await expect(catalogCategoryRow(page, "Inside " + suffix)).toHaveCount(1);
      await expect(page.locator("mark", { hasText: folder })).toHaveCount(1);
      await expect(catalogCategoryRow(page, "General")).toHaveCount(0);
      await page.getByRole("link", { name: "Clear search" }).click();
      await expect(page).toHaveURL(/\/categories$/);

      const chip = page.locator(".catalog-attention-chip");
      await expect(chip).toContainText("Needs attention");
      await chip.click();
      await expect(page).toHaveURL(/attention=1/);
      await expect(chip).toHaveAttribute("aria-current", "true");
      await expect(catalogCategoryRow(page, "Inside " + suffix)).toBeVisible();
      await expect(catalogNode(page, "folder", folder)).toBeVisible();
      await expect(page.locator(".catalog-tree-row-folder .catalog-badge")).toHaveCount(0);
      await chip.click();
      await expect(page).toHaveURL(/\/categories$/);
    }
  });

  test("the Tree layout remembers collapsed folders and caps the indent past level four", async ({
    page,
  }) => {
    await page.setViewportSize({ width: 1280, height: 900 });
    await loginAsSeeded(page);
    const suffix = Date.now().toString(36);
    let parent = "";
    const ids: string[] = [];
    for (let level = 1; level <= 6; level++) {
      parent = await createFolderViaUi(page, `Deep${level} ${suffix}`, parent);
      ids.push(parent);
    }
    await page.goto(base() + "/categories");
    const level5 = page.locator(`li[data-catalog-id="${ids[4]}"]`);
    await expect(level5.locator(":scope > .catalog-tree-row .catalog-level")).toHaveText("Level 5");
    const indent = (id: string) =>
      page
        .locator(`li[data-catalog-id="${id}"] > .catalog-tree-row`)
        .evaluate((row) => row.getBoundingClientRect().left);
    expect(await indent(ids[4])).toBe(await indent(ids[3]));
    expect(await indent(ids[3])).toBeGreaterThan(await indent(ids[2]));

    const top = page.locator(`li[data-catalog-id="${ids[0]}"]`);
    await toggleCatalogNode(top);
    await expect(level5).toBeHidden();
    await page.reload();
    await expect(
      top.locator(":scope > .catalog-tree-row [data-catalog-disclosure]"),
    ).toHaveAttribute("aria-expanded", "false");
    await toggleCatalogNode(top);
    await expect(level5).toBeVisible();
    await assertNoHorizontalOverflow(page, 1280);
  });

  test("a drawer launcher that receives a 4xx shows non-retry feedback and opens no panel", async ({
    page,
  }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await loginAsSeeded(page);
    await page.goto(base() + "/categories");
    // A launcher for a folder that does not exist answers a plain 404 with no
    // HX-Retarget, the case htmx leaves unswapped and silent.
    const failedURL = "/categories/folders/999999/edit";
    await page.evaluate((href) => {
      const probe = document.createElement("a");
      probe.id = "drawer-load-4xx-probe";
      probe.className = "category-drawer-launcher";
      probe.href = href;
      probe.setAttribute("hx-get", href);
      probe.setAttribute("hx-target", "#category-drawer-host");
      probe.setAttribute("hx-swap", "outerHTML");
      probe.setAttribute("hx-push-url", href);
      probe.textContent = "Rename folder";
      document.querySelector("#categories-background")?.prepend(probe);
      (window as unknown as { htmx: { process: (el: Element) => void } }).htmx.process(probe);
    }, failedURL);

    const drawerHost = page.locator("#category-drawer-host");
    const navigations: string[] = [];
    const navigationHandler = (request: Request) => {
      if (request.isNavigationRequest() && request.frame() === page.mainFrame()) {
        navigations.push(request.url());
      }
    };
    page.on("request", navigationHandler);
    try {
      const responsePromise = page.waitForResponse(
        (response) =>
          response.request().headers()["hx-request"] === "true" &&
          new URL(response.url()).pathname === failedURL,
      );
      const urlBefore = page.url();
      await page.locator("#drawer-load-4xx-probe").click();
      const response = await responsePromise;
      expect(response.status()).toBe(404);
      expect(response.headers()["hx-retarget"]).toBeUndefined();
      await expect(drawerHost.locator(".category-drawer")).toHaveCount(0);
      const feedback = page.locator("#save-feedback");
      await expect(feedback).toBeVisible();
      await expect(feedback).toHaveAttribute("role", "alert");
      await expect(feedback.locator(".save-feedback-message")).toHaveText(
        "This panel can't be opened. It may no longer be available.",
      );
      expect(page.url()).toBe(urlBefore);
      expect(navigations).toEqual([]);
    } finally {
      page.removeListener("request", navigationHandler);
    }
  });

  test("a drawer launcher that fails in transport shows the retry copy, distinct from the 4xx copy", async ({
    page,
  }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await loginAsSeeded(page);
    const deskID = await createDeskViaUi(page, "Transport retry desk");
    const row = page.locator(`tr[data-desk-id="${deskID}"]`);
    const launcher = row.locator(".desks-launcher");
    const launcherPath = new URL((await launcher.getAttribute("hx-get")) ?? "", base()).pathname;
    const launcherMatcher = (url: URL) => url.pathname === launcherPath;
    let aborted = false;
    const abortLauncher = async (route: Route) => {
      if (route.request().headers()["hx-request"] === "true") {
        aborted = true;
        await route.abort("failed");
        return;
      }
      await route.continue();
    };
    await page.route(launcherMatcher, abortLauncher);
    try {
      await launcher.click();
      await expect.poll(() => aborted).toBe(true);
      const feedback = page.locator("#save-feedback");
      await expect(feedback).toBeVisible();
      await expect(feedback.locator(".save-feedback-message")).toHaveText(
        "Unable to open this panel. Please try again.",
      );
      await expect(page.locator("#category-drawer-host .category-drawer")).toHaveCount(0);
    } finally {
      await page.unroute(launcherMatcher, abortLauncher);
    }
  });

  test("categories show a neutral status for categories without workflows", async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await loginAsSeeded(page);
    const name = "Unconfigured " + Date.now();
    await createCategoryViaUi(page, name);
    const row = catalogCategoryRow(page, name);
    await expect(row.getByText("No workflow", { exact: true })).toBeVisible();
    await expect(row.locator(".catalog-badge-none")).toBeVisible();
  });

  test("create, clear description, and delete a category", async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    const obs = collectObservability(page);
    await loginAsSeeded(page);

    const catName = "Probe Cat " + Date.now();
    await createCategoryViaUi(page, catName);
    await expect(catalogCategoryRow(page, catName)).toBeVisible();

    const row = catalogCategoryRow(page, catName);
    await expect(row).toHaveCount(1);
    const drawer = await openCategoryDetails(page, row, {
      name: catName,
      description: "",
    });
    const description = drawer.getByLabel("Description", { exact: true });
    await expect(description).toHaveValue("");
    const renamed = catName + " Renamed";
    await drawer.getByLabel("Name", { exact: true }).fill(renamed);
    await description.fill("Temporary description");
    await drawer.getByRole("button", { name: /save changes/i }).click();

    await expect(page).toHaveURL(/\/categories/);
    await expect(catalogCategoryRow(page, renamed)).toBeVisible();

    const editedRow = catalogCategoryRow(page, renamed);
    const clearedDrawer = await openCategoryDetails(page, editedRow, {
      name: renamed,
      description: "Temporary description",
    });
    await clearedDrawer.getByLabel("Description", { exact: true }).fill("");
    await clearedDrawer.getByRole("button", { name: /save changes/i }).click();
    await expect(page).toHaveURL(/\/categories/);
    await expect(catalogCategoryRow(page, renamed)).toBeVisible();

    const delRow = catalogCategoryRow(page, renamed);
    await expect(delRow).toHaveCount(1);
    await delRow.getByRole("button", { name: /actions for/i }).click();
    await delRow.getByRole("menuitem", { name: /delete category/i }).click();
    await page.locator("#category-delete-dialog [data-category-delete-confirm]").click();
    await expect(catalogCategoryRow(page, renamed)).toHaveCount(0);
    await page.reload();
    await expect(catalogCategoryRow(page, renamed)).toHaveCount(0);

    await assertCanonicalScreen(page, {
      viewport: 1280,
      label: "categories create/rename/delete",
      url: page.url(),
      role: "root",
      consoleErrors: obs.consoleErrors,
      pageErrors: obs.pageErrors,
      failedRequests: obs.failedRequests,
      failedResponses: obs.failedResponses,
    });
  });

  test("a category's suggestion keywords are edited in the drawer and shown again", async ({
    page,
  }) => {
    // Issue #416, S4: the local engine matches what a requester writes against,
    // among other fields, the words an administrator lists per category. The
    // field belongs to the category drawer and to nobody else, and it is whoever
    // manages the catalog who fills it — the same edit the rest of the drawer has.
    await page.setViewportSize({ width: 1280, height: 800 });
    const obs = collectObservability(page);
    await loginAsSeeded(page);

    const name = "Keyword Category " + Date.now().toString(36);
    await createCategoryViaUi(page, name);

    const openEditDrawer = async () => {
      const row = catalogCategoryRow(page, name);
      await expect(row).toHaveCount(1);
      await openRowDetails(row);
      const drawer = page.getByRole("region", { name, exact: true });
      await expect(drawer).toBeVisible();
      return drawer;
    };

    const drawer = await openEditDrawer();
    const keywords = drawer.getByLabel("Keywords for suggestions", { exact: true });
    await expect(keywords).toHaveValue("");
    await expect(drawer.locator("[id^=details-keywords-help-]")).toHaveText(
      "Words people use for this category. Comma separated; accents and capitals do not matter.",
    );
    await keywords.fill("impresora, tóner");
    // The save is a fetch: wait for it to land before the reload below, or the
    // reload cancels it in flight.
    const saved = page.waitForResponse(
      (r) =>
        /^\/categories\/\d+\/edit$/.test(new URL(r.url()).pathname) &&
        r.request().method() === "POST",
    );
    await drawer.getByRole("button", { name: /save changes/i }).click();
    expect((await saved).status()).toBe(200);
    await expect(page).toHaveURL(/\/categories/);
    await expect(catalogCategoryRow(page, name)).toHaveCount(1);

    // Re-opening the drawer reads the stored words back, which is what an
    // administrator needs before editing them again. Closing it leaves the plain
    // catalog for the canonical screen assertion below.
    await page.reload();
    const reopened = await openEditDrawer();
    await expect(reopened.getByLabel("Keywords for suggestions", { exact: true })).toHaveValue(
      "impresora, tóner",
    );
    await reopened.getByRole("button", { name: "Discard", exact: true }).click();
    await expect(reopened).toBeVisible();
    await expect(reopened.getByRole("button", { name: "Save changes" })).toBeDisabled();

    await assertCanonicalScreen(page, {
      viewport: 1280,
      label: "categories suggestion keywords",
      url: page.url(),
      role: "root",
      consoleErrors: obs.consoleErrors,
      pageErrors: obs.pageErrors,
      failedRequests: obs.failedRequests,
      failedResponses: obs.failedResponses,
    });
  });

  test("category details rename refuses duplicates and keeps its folder", async ({ page }) => {
    await loginAsSeeded(page);
    const folderID = await createFolderViaUi(page, "Details rename folder");
    await createCategoryInFolder(page, { name: "Details rename taken", folderID });
    const id = await createCategoryInFolder(page, { name: "Details rename original", folderID });
    const target = page.locator(
      `[role="treeitem"][data-level="category"][data-catalog-id="${id}"]`,
    );
    await openRowDetails(target);
    const panel = page.locator("[data-catalog-inspector] .catalog-details");
    const name = panel.getByLabel("Name", { exact: true });
    await expect(name).toHaveValue("Details rename original");
    await name.fill("Details rename taken");
    const rejected = page.waitForResponse(
      (r) =>
        new URL(r.url()).pathname === `/categories/${id}/edit` && r.request().method() === "POST",
    );
    await panel.getByRole("button", { name: "Save changes" }).click();
    expect((await rejected).status()).toBe(409);
    await expect(name).toHaveAttribute("aria-invalid", "true");
    await expect(panel.locator("[data-details-error]")).toHaveText(
      "A category with that name already exists.",
    );
    await expect(name).toHaveValue("Details rename taken");
    await expect(target).toHaveAttribute("data-name", "Details rename original");
    await expect(target).toHaveAttribute("data-parent-id", folderID);
    await name.fill("Details rename saved");
    const saved = page.waitForResponse(
      (r) =>
        new URL(r.url()).pathname === `/categories/${id}/edit` && r.request().method() === "POST",
    );
    await panel.getByRole("button", { name: "Save changes" }).click();
    expect((await saved).status()).toBe(200);
    await expect(target).toHaveAttribute("data-name", "Details rename saved");
    await expect(target).toHaveAttribute("data-parent-id", folderID);
    await page.reload();
    await expect(target).toHaveAttribute("data-name", "Details rename saved");
    await expect(target).toHaveAttribute("data-parent-id", folderID);
  });

  test("category duplicate marks only name, keeps the draft, and saves after Stay", async ({
    page,
  }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await loginAsSeeded(page);
    await page.goto(base() + "/categories/new");

    const drawer = page.getByRole("dialog", { name: /New category/i });
    const name = drawer.getByLabel("Name", { exact: true });
    const description = drawer.getByLabel("Description", { exact: true });
    await expect(drawer).toHaveAttribute("aria-describedby", "category-drawer-description");
    await expect(drawer.locator("#category-drawer-description")).toHaveText(
      "Use categories to group requests that follow the same workflow.",
    );
    await expect(name).toHaveAttribute("aria-describedby", "category-name-help");
    await expect(drawer.locator("#category-name-help")).toHaveText(
      "Category names must be globally unique.",
    );
    await name.fill("General");
    await description.fill("Duplicate category draft");

    await assertHtmxSwap(
      page,
      async () => {
        await drawer.getByRole("button", { name: /create category/i }).click();
      },
      {
        endpoint: "/categories",
        method: "POST",
        expectedStatus: 409,
        hxTarget: "#category-drawer-host",
      },
    );

    await expect(name).toHaveAttribute("aria-invalid", "true");
    await expect(name).toHaveAttribute("aria-describedby", "category-name-help");
    await expect(drawer.getByLabel("Folder", { exact: true })).not.toHaveAttribute(
      "aria-invalid",
      "true",
    );
    await expect(description).not.toHaveAttribute("aria-invalid", "true");
    await expect(name).toHaveValue("General");
    await expect(description).toHaveValue("Duplicate category draft");
    await expect(name).toBeFocused();

    await description.fill("Corrected category description");
    await drawer.getByRole("button", { name: "Close catalog details", exact: true }).click();
    const confirmation = page.getByRole("dialog", {
      name: "Leave without saving?",
    });
    await expect(confirmation).toBeVisible();
    await confirmation.getByRole("button", { name: "Stay", exact: true }).click();
    await expect(description).toHaveValue("Corrected category description");
    await expect(name).toHaveValue("General");

    const categoryName = "Validated category " + Date.now();
    await name.fill(categoryName);
    await assertHtmxSwap(
      page,
      async () => {
        await drawer.getByRole("button", { name: /create category/i }).click();
      },
      {
        endpoint: "/categories",
        method: "POST",
        expectedStatus: 200,
        hxTarget: "#categories-background",
        expectedUrl: /\/categories$/,
      },
    );
    await expect(drawer).toHaveCount(0);
    await expect(catalogCategoryRow(page, categoryName)).toBeVisible();
  });

  test("dirty category drawer backdrop Stay restores the prior form control", async ({ page }) => {
    await loginAsSeeded(page);
    const drawerURL = base() + "/categories/new";
    await page.goto(drawerURL);
    const drawer = page.getByRole("dialog", { name: /New category/i });
    const name = drawer.getByLabel("Name", { exact: true });
    await name.fill("Unsaved category");
    await page.locator(".category-drawer-backdrop").click({ position: { x: 5, y: 5 } });

    const confirmation = page.getByRole("dialog", {
      name: "Leave without saving?",
    });
    await expect(confirmation).toBeVisible();
    await expect(confirmation.getByRole("heading")).toHaveText("Leave without saving?");
    await expect(confirmation).toContainText("Your changes will be lost if you leave this drawer.");
    const discard = confirmation.getByRole("button", {
      name: "Discard changes",
      exact: true,
    });
    await expect(discard).toHaveCSS("background-color", "rgb(180, 35, 24)");
    await expect(discard).toHaveCSS("border-color", "rgb(180, 35, 24)");
    await expect(discard).toHaveCSS("color", "rgb(255, 255, 255)");
    await confirmation.getByRole("button", { name: "Stay", exact: true }).click();
    await expect(confirmation).toBeHidden();
    await expect(name).toBeFocused();
    await expect(page).toHaveURL(drawerURL);
  });

  test("dirty category drawer keeps values and URL until discard", async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await loginAsSeeded(page);
    // The seed has no folder since 0045 (S17), so the test brings its own.
    const folderID = await createFolderViaUi(page, "Drawer " + Date.now().toString(36).slice(2, 7));
    const listURL = new RegExp(`/categories\\?folder=${folderID}$`);
    const drawerPath = new RegExp(`/categories/new\\?folder_id=${folderID}&folder=${folderID}$`);
    await page.goto(base() + `/categories?folder=${folderID}`);
    const addCategory = async () => {
      await page.goto(base() + `/categories/new?folder_id=${folderID}&folder=${folderID}`);
    };
    await addCategory();
    const drawer = page.getByRole("dialog", { name: /New category/i });
    const name = drawer.getByLabel("Name", { exact: true });
    const close = drawer.getByRole("button", {
      name: "Close catalog details",
      exact: true,
    });
    await expect(page).toHaveURL(drawerPath);
    let drawerURL = page.url();
    await name.fill("Unsaved category");

    await close.click();
    const confirmation = page.getByRole("dialog", {
      name: "Leave without saving?",
    });
    const stay = confirmation.getByRole("button", { name: "Stay", exact: true });
    await expect(confirmation).toBeVisible();
    await expect(stay).toBeFocused();
    await page.keyboard.press("Escape");
    await expect(confirmation).toBeHidden();
    await expect(name).toHaveValue("Unsaved category");
    await expect(page).toHaveURL(drawerURL);
    await expect(close).toBeFocused();

    await name.fill("");
    await close.click();
    await expect(drawer).toHaveCount(0);
    await expect(page).toHaveURL(listURL);
    await addCategory();
    await expect(drawer).toBeVisible();
    await expect(page).toHaveURL(drawerPath);
    drawerURL = page.url();
    await name.fill("Unsaved category");
    await page.goBack();
    await expect(confirmation).toBeVisible();
    await expect(page).toHaveURL(drawerURL);
    await confirmation.getByRole("button", { name: "Discard changes", exact: true }).click();
    await expect(drawer).toHaveCount(0);
    await expect(page).toHaveURL(listURL);
    await expect(page.locator('[role="tree"]')).toBeFocused();
  });

  test("clean category drawer close restores the launcher for Cancel, Escape and backdrop", async ({
    page,
  }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await loginAsSeeded(page);
    const name = "Focus restore " + Date.now().toString(36).slice(2, 8);
    const deskID = await createDeskViaUi(page, name);
    const structureURL = page.url();

    for (const mechanism of ["Cancel", "Escape", "backdrop"] as const) {
      await page.goto(structureURL);
      const row = page.locator(`tr[data-desk-id="${deskID}"]`);
      await expect(row).toHaveCount(1);
      const launcher = row.locator(".desks-launcher");
      const focusKey = await launcher.getAttribute("data-focus-key");
      expect(focusKey).toBeTruthy();
      await launcher.click();
      const drawer = page.getByRole("dialog", { name: /Edit desk/i });
      await expect(drawer).toBeVisible();

      if (mechanism === "Cancel") {
        await drawer.getByRole("button", { name: "Cancel", exact: true }).click();
      } else if (mechanism === "Escape") {
        await page.keyboard.press("Escape");
      } else {
        await page.locator(".category-drawer-backdrop").click({ position: { x: 5, y: 5 } });
      }
      await expect(drawer).toHaveCount(0);
      await expect(page.locator(`[data-focus-key="${focusKey}"]`)).toBeFocused();
    }
  });

  test("a clean drawer close never takes focus back once it moved elsewhere", async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await loginAsSeeded(page);
    const name = "Focus backstop " + Date.now().toString(36).slice(2, 8);
    const deskID = await createDeskViaUi(page, name);
    await page.goto(page.url());
    const row = page.locator(`tr[data-desk-id="${deskID}"]`);
    const launcher = row.locator(".desks-launcher");
    const focusKey = await launcher.getAttribute("data-focus-key");
    await launcher.click();
    const drawer = page.getByRole("dialog", { name: /Edit desk/i });
    await expect(drawer).toBeVisible();

    // Hold the close's delayed focus backstop so the test, not the machine's
    // speed, decides that focus moves before it runs (the CI race on #343).
    await page.evaluate(() => {
      const w = window as unknown as { __heldBackstops: Array<() => void> };
      const original = window.setTimeout;
      w.__heldBackstops = [];
      window.setTimeout = ((handler: () => void, delay?: number, ...rest: unknown[]) => {
        if (delay === 100) {
          w.__heldBackstops.push(handler);
          return 0;
        }
        return original(handler, delay, ...rest);
      }) as typeof window.setTimeout;
    });
    await page.keyboard.press("Escape");
    await expect(drawer).toHaveCount(0);
    await expect(page.locator(`[data-focus-key="${focusKey}"]`)).toBeFocused();

    const skip = page.locator("a.skip-link");
    await skip.focus();
    const held = await page.evaluate(() => {
      const w = window as unknown as { __heldBackstops: Array<() => void> };
      for (const handler of w.__heldBackstops) handler();
      return w.__heldBackstops.length;
    });
    expect(held, "the close schedules its delayed backstop").toBeGreaterThan(0);
    await expect(skip, "the backstop must not pull focus back from where it moved").toBeFocused();
  });

  test("clean close restores focus for every drawer launcher", async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await loginAsSeeded(page);
    const deskID = await createDeskViaUi(page, "Focus launchers " + Date.now().toString(36));
    const deskRow = () => page.locator(`tr[data-desk-id="${deskID}"]`);
    const openers = [
      async () => {
        const launcher = deskRow().locator(".desks-launcher");
        const focusKey = await launcher.getAttribute("data-focus-key");
        await launcher.click();
        return { dialog: page.getByRole("dialog", { name: /Edit desk/i }), focusKey };
      },
      async () => {
        const menu = deskRow().locator("[data-category-menu]");
        const focusKey = await menu.getAttribute("data-focus-key");
        await menu.click();
        await openRowMenu(deskRow())
          .getByRole("menuitem", { name: "Edit desk", exact: true })
          .click();
        return { dialog: page.getByRole("dialog", { name: /Edit desk/i }), focusKey };
      },
    ];
    for (const open of openers) {
      await page.goto(base() + "/desks");
      const { dialog, focusKey } = await open();
      await expect(dialog).toBeVisible();
      await dialog.getByRole("button", { name: "Cancel", exact: true }).click();
      await expect(dialog).toHaveCount(0);
      await expect(page.locator(`[data-focus-key="${focusKey}"]`)).toBeFocused();
    }
  });

  test("direct edit without a launcher falls back to the tree, never body", async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await loginAsSeeded(page);
    const name = "Vanished trigger " + Date.now().toString(36).slice(2, 8);
    const id = await createCategoryViaUi(page, name);
    // Direct edit navigation is the supported entry with no opener to restore.
    await page.goto(base() + `/categories/${id}/edit`);
    const drawer = page.getByRole("dialog", { name: /Edit category/i });
    await expect(drawer).toBeVisible();

    await drawer.getByRole("button", { name: "Cancel", exact: true }).click();
    await expect(drawer).toHaveCount(0);
    await expect(page.locator('[role="tree"]')).toBeFocused();
    await expect(page.locator("body")).not.toBeFocused();
  });

  test("direct edit without a tree falls back to the named region", async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await loginAsSeeded(page);
    const name = "Vanished region " + Date.now().toString(36).slice(2, 8);
    const id = await createCategoryViaUi(page, name);
    await page.goto(base() + `/categories/${id}/edit`);
    const drawer = page.getByRole("dialog", { name: /Edit category/i });
    await expect(drawer).toBeVisible();
    // No launcher exists for direct navigation; simulate a tree removed during the edit.
    await page.locator('[role="tree"]').evaluate((tree) => tree.remove());

    await drawer.getByRole("button", { name: "Cancel", exact: true }).click();
    await expect(drawer).toHaveCount(0);
    await expect(
      page.locator('section.catalog-tree-region[aria-labelledby="catalog-tree-title"]'),
    ).toBeFocused();
    await expect(page.locator("body")).not.toBeFocused();
  });

  test("dirty folder and desk drawers require an explicit discard", async ({ page }) => {
    await loginAsSeeded(page);
    await page.goto(base() + "/categories");
    // The seed has no folder since 0045 (S17), so the test brings its own.
    const folderID = await createFolderViaUi(page, "Drawer " + Date.now().toString(36).slice(2, 7));
    await page.goto(base() + `/categories/folders/${folderID}/edit`);

    const folder = page.getByRole("dialog", { name: /Edit folder/i });
    const folderName = folder.getByLabel("Name", { exact: true });
    await expect(folder).toHaveAttribute("aria-describedby", "folder-drawer-description");
    await expect(folder.locator("#folder-drawer-description")).toHaveText(
      "Folders group categories for requesters. Nest them as deep as you need.",
    );
    await expect(folderName).toHaveAttribute("aria-describedby", "folder-name-help");
    await expect(folder.locator("#folder-name-help")).toHaveText(
      "Names are unique inside the same folder.",
    );
    await folderName.fill("Unsaved folder");
    await folder.getByRole("button", { name: "Close catalog details" }).click();

    const confirmation = page.getByRole("dialog", { name: "Leave without saving?" });
    await expect(confirmation).toBeVisible();
    await expect(confirmation.getByRole("button", { name: "Stay", exact: true })).toBeFocused();
    await confirmation.getByRole("button", { name: "Stay", exact: true }).click();
    await expect(folderName).toHaveValue("Unsaved folder");
    await expect(page).toHaveURL(new RegExp(`/categories/folders/${folderID}/edit`));
    await folder.getByRole("button", { name: "Close catalog details" }).click();
    await confirmation.getByRole("button", { name: "Discard changes", exact: true }).click();
    await expect(folder).toHaveCount(0);

    const deskID = await selectCatalogDesk(page, "General");
    await page.goto(base() + `/desks/${deskID}/edit`);
    const desk = page.getByRole("dialog", { name: /Edit desk/i });
    await expect(desk.locator("#desk-drawer-description")).toHaveText(
      "A desk is a team: its members take the tickets of the categories that name it.",
    );
    await desk.getByLabel("Description", { exact: true }).fill("Unsaved desk description");
    await desk.getByRole("button", { name: "Cancel", exact: true }).click();
    await expect(confirmation).toBeVisible();
    await confirmation.getByRole("button", { name: "Discard changes", exact: true }).click();
    await expect(desk).toHaveCount(0);
    await expect(page).toHaveURL(/\/desks$/);
  });

  test("history restoration does not revive a stale category save confirmation", async ({
    page,
  }) => {
    test.setTimeout(30_000);
    await page.setViewportSize({ width: 1280, height: 800 });
    await loginAsSeeded(page);
    // The seed has no folder since 0045 (S17), so the test brings its own.
    const folderID = await createFolderViaUi(page, "Drawer " + Date.now().toString(36).slice(2, 7));
    const listPath = `/categories?folder=${folderID}`;
    await page.goto(base() + listPath);

    // Navigate directly to the still-supported drawer URL.
    const addCategory = async () => {
      await page.goto(base() + `/categories/new?folder_id=${folderID}&folder=${folderID}`);
    };
    await addCategory();
    const drawer = page.getByRole("dialog", { name: /New category/i });
    await expect(drawer).toBeVisible();
    const categoryName = "History confirmation " + Date.now().toString(36).slice(2, 8);
    await drawer.getByLabel("Name", { exact: true }).fill(categoryName);
    await assertHtmxSwap(
      page,
      () => drawer.getByRole("button", { name: /create category/i }).click(),
      {
        endpoint: "/categories",
        method: "POST",
        expectedStatus: 200,
        hxTarget: "#categories-background",
        expectedUrl: new RegExp(`/categories\\?folder=${folderID}$`),
      },
    );
    const feedback = page.locator("#save-feedback");
    await expect(feedback).toBeVisible();

    await addCategory();
    await expect(page).toHaveURL(
      new RegExp(`/categories/new\\?folder_id=${folderID}&folder=${folderID}$`),
    );
    await expect(drawer).toBeVisible();
    await page.waitForTimeout(5_100);

    await page.goBack();
    await expect.poll(() => new URL(page.url()).pathname).toBe("/categories");
    expect([...new URL(page.url()).searchParams.entries()].sort()).toEqual(
      [...new URL(base() + listPath).searchParams.entries()].sort(),
    );
    await expect(page.locator("h1").filter({ hasText: "Catalog" })).toBeVisible();
    await expect(page.getByRole("dialog", { name: /New category/i })).toHaveCount(0);
    await expect(catalogCategoryRow(page, categoryName)).toBeVisible();
    await expect(feedback).toBeHidden();
  });

  test("a claim step offers Claim in Steps to a desk member, and the same route takes the ticket", async ({
    page,
  }) => {
    test.setTimeout(90_000);
    await page.setViewportSize({ width: 1280, height: 800 });
    const obs = collectObservability(page);
    await loginAsSeeded(page);
    const uniq = Date.now().toString(36).slice(2, 8);
    const deskName = `Steps desk ${uniq}`;
    const catName = `Steps claim ${uniq}`;

    // A desk staffed with the reader: membership is what makes the claim theirs.
    const deskId = await createDeskViaUi(page, deskName);
    await page.goto(base() + `/desks/${deskId}/edit`);
    const editDrawer = page.getByRole("dialog", { name: /Edit desk/i });
    await expect(editDrawer).toBeVisible();
    await editDrawer.locator("select#desk-member").selectOption({ label: seededCredentials.name });
    await editDrawer.getByRole("button", { name: "Add member" }).click();
    await expect(
      editDrawer.getByRole("listitem").filter({ hasText: seededCredentials.name }),
    ).toHaveCount(1);

    // A category whose first step is the claim this desk answers.
    const catId = await createCategoryInFolder(page, { name: catName });
    // The builder edits the definition in place and saves it in ONE POST (S8):
    // one routing step, taken first-come by this desk.
    await openWorkflowBuilder(page, catId);
    const stepCard = await addWorkflowStep(page, "assign_to_desk");
    await setStepDesk(stepCard, deskName);
    await setStepStrategy(stepCard, "claim");
    await saveWorkflow(page);
    await expect(stepCard.locator("[data-workflow-summary]")).toContainText(deskName);

    const ticketTitle = `Claimable in Steps ${uniq}`;
    const ticketId = await createTicketViaUi(page, {
      title: ticketTitle,
      description: "claim from Steps probe",
      category: catName,
      priority: "high",
    });

    // The member reads the pending claim as theirs: badge, accent highlight and
    // the claim control, with the Assignment panel's own claim still offered.
    await page.goto(base() + `/tickets/${ticketId}`);
    const pending = page.locator("#workflow-pending");
    await expect(pending).toHaveClass(/workflow-pending-action/);
    await expect(pending.locator(".workflow-checklist-badge")).toHaveText("Your desk");
    const currentStep = pending.locator(".workflow-checklist-step.is-current");
    await expect(currentStep.locator(".workflow-checklist-name")).toHaveText(
      `A member of ${deskName} takes it`,
    );
    await expect(currentStep.locator(".workflow-checklist-meta")).toHaveText(
      `${deskName} has been asked to take it`,
    );
    await expect(currentStep.getByRole("button", { name: "Complete" })).toHaveCount(0);
    await expectStepsHighlighted(page);
    await expect(
      page
        .locator("#ticket-detail .detail-actions")
        .getByRole("button", { name: "Claim", exact: true }),
    ).toBeVisible();
    await expectStepsCardBeforeActivity(page);

    await assertHtmxSwap(
      page,
      async () => {
        await currentStep.getByRole("button", { name: "Claim", exact: true }).click();
      },
      {
        endpoint: `/tickets/${ticketId}/workflow/steps/1/complete`,
        method: "POST",
        expectedStatus: 200,
        hxTarget: "#ticket-detail",
      },
    );
    // The claim was the run's last step, so the workflow ends there: the card
    // stays as the read-only summary of what happened (T7, S8) instead of
    // vanishing, and it offers no control of its own.
    const finished = page.locator("#workflow-pending");
    await expect(finished).toHaveClass(/workflow-pending-finished/);
    await expect(finished.locator(".workflow-checklist-count")).toHaveText("1 of 1 done");
    await expect(finished.locator(".workflow-checklist-step.is-done")).toHaveCount(1);
    await expect(
      finished.locator(".workflow-checklist-step.is-done .workflow-checklist-meta"),
    ).toHaveText(new RegExp(`^${seededCredentials.name}`));
    await expect(finished.getByRole("button")).toHaveCount(0);
    await expect(page.locator("#timeline")).toContainText(
      `assigned the ticket to ${seededCredentials.name}`,
    );
    await expect(page.locator("#timeline")).toContainText(deskName);
    expect(await currentAssignee(page)).toBe(seededCredentials.name);

    await assertCanonicalScreen(page, {
      viewport: 1280,
      label: "claim from the Steps card",
      url: page.url(),
      role: "root",
      consoleErrors: obs.consoleErrors,
      pageErrors: obs.pageErrors,
      failedRequests: obs.failedRequests,
      failedResponses: obs.failedResponses,
    });
  });

  test("a person step's instructions name the step and appear above its fields", async ({
    page,
  }) => {
    test.setTimeout(90_000);
    await page.setViewportSize({ width: 1280, height: 800 });
    const obs = collectObservability(page);
    await loginAsSeeded(page);
    const uniq = Date.now().toString(36).slice(2, 8);
    const catName = `Instructions ticket ${uniq}`;
    const catId = await createCategoryInFolder(page, { name: catName });

    // One person step that both instructs and asks for a field: the case where
    // the card used to hide the instructions behind its canned label (L48). The
    // requester answers it, and the reader seeds the ticket, so the form is the
    // reader's own to fill in.
    await openWorkflowBuilder(page, catId);
    const step = await addWorkflowStep(page, "form");
    await setStepActor(step, "requester");
    await setStepInstructions(step, "Ship the replacement\nKeep the old one for parts");
    await addStepField(step, { label: "Serial number", required: true });
    await saveWorkflow(page);

    const ticketId = await createTicketViaUi(page, {
      title: `Instructions in Steps ${uniq}`,
      description: "instructions above the fields",
      category: catName,
      priority: "medium",
    });
    await page.goto(base() + `/tickets/${ticketId}`);
    const pending = page.locator("#workflow-pending");
    const current = pending.locator(".workflow-checklist-step.is-current");
    // The step is named by the FIRST line of its instructions, not by the
    // canned "answers the form" label.
    await expect(current.locator(".workflow-checklist-name")).toHaveText("Ship the replacement");
    await expect(pending).not.toContainText("The requester answers the form");
    // The whole instruction is the requester's to read, above the field it asks for.
    const instructions = current.locator(".workflow-pending-instructions");
    await expect(instructions).toHaveText("Ship the replacement\nKeep the old one for parts");
    await expect(current.getByLabel("Serial number")).toBeVisible();
    const order = await current.evaluate((el) => {
      const text = el.querySelector(".workflow-pending-instructions");
      const field = el.querySelector(".workflow-pending-field");
      if (!text || !field) throw new Error("instructions or field missing from the Steps card");
      return Boolean(text.compareDocumentPosition(field) & Node.DOCUMENT_POSITION_FOLLOWING);
    });
    expect(order, "the instructions must come before the fields they introduce").toBe(true);

    // Answering the step ends the run: the finished summary keeps the same name.
    await assertHtmxSwap(
      page,
      async () => {
        await current.getByLabel("Serial number").fill(`SN-${uniq}`);
        await current.getByRole("button", { name: "Complete" }).click();
      },
      {
        endpoint: `/tickets/${ticketId}/workflow/steps/1/complete`,
        method: "POST",
        expectedStatus: 200,
        hxTarget: "#ticket-detail",
      },
    );
    const finished = page.locator("#workflow-pending");
    await expect(finished).toHaveClass(/workflow-pending-finished/);
    await expect(
      finished.locator(".workflow-checklist-step.is-done .workflow-checklist-name"),
    ).toHaveText("Ship the replacement");
    await expect(finished.locator(".workflow-pending-instructions")).toHaveCount(0);

    await assertCanonicalScreen(page, {
      viewport: 1280,
      label: "person step instructions on the ticket",
      url: page.url(),
      role: "root",
      consoleErrors: obs.consoleErrors,
      pageErrors: obs.pageErrors,
      failedRequests: obs.failedRequests,
      failedResponses: obs.failedResponses,
    });
  });

  test("the delete confirmation cancels on Escape and returns focus to its trigger", async ({
    page,
  }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await loginAsSeeded(page);
    const name = "Delete confirm " + Date.now().toString(36).slice(2, 8);
    await createCategoryViaUi(page, name);
    const structureURL = page.url();
    await page.goto(structureURL);

    const row = catalogCategoryRow(page, name);
    await expect(row).toHaveCount(1);
    const menu = row.getByRole("button", { name: `Actions for ${name}`, exact: true });
    const focusKey = await menu.getAttribute("data-focus-key");
    expect(focusKey).toBeTruthy();

    await menu.click();
    await row
      .locator(".category-overflow-menu:not([hidden])")
      .getByRole("menuitem", { name: "Delete category", exact: true })
      .click();
    const confirmation = page.locator("#category-delete-dialog");
    await expect(confirmation).toBeVisible();
    await expect(confirmation.getByRole("button", { name: "Cancel", exact: true })).toBeFocused();
    // The confirmation replaces the menu, so nothing is left open behind it.
    await expect(row.locator(".category-overflow-menu:not([hidden])")).toHaveCount(0);
    await expect(menu).toHaveAttribute("aria-expanded", "false");

    await page.keyboard.press("Escape");
    await expect(confirmation, "one Escape answers the question").toBeHidden();
    await expect(page.locator(`[data-focus-key="${focusKey}"]`)).toBeFocused();
    await expect(row).toHaveCount(1);

    await menu.click();
    await row
      .locator(".category-overflow-menu:not([hidden])")
      .getByRole("menuitem", { name: "Delete category", exact: true })
      .click();
    await confirmation.getByRole("button", { name: "Delete", exact: true }).click();
    await expect(row).toHaveCount(0);
  });

  test("category SLA screen shows the materialized matrix and persists an edited target", async ({
    page,
  }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    const obs = collectObservability(page);
    await loginAsSeeded(page);
    await page.goto(base() + "/categories");

    // Resolve the exact category under test in the tree. Earlier journeys in
    // this file rename the seeded desk, so nothing here depends on desk names:
    // the category row carries its own id (issue #387 replaced the separate
    // results list with the filtered tree).
    const categoryName = "General";
    const search = page.getByRole("searchbox", {
      name: "Search folders and categories",
    });
    await search.fill(categoryName);
    await search.press("Enter");
    await expect(catalogCategoryRow(page, categoryName)).toHaveCount(1);

    const rowSelector = "the category row";
    const categoryRow = catalogCategoryRow(page, categoryName);
    if ((await categoryRow.count()) !== 1) {
      throw new Error(
        `Expected exactly one category "${categoryName}" using ${rowSelector} at ${page.url()}, found ${await categoryRow.count()}`,
      );
    }

    const categoryId = await catalogNodeId(categoryRow, `category ${categoryName}`);

    // The details popover's Configure SLA link points at THIS category.
    const slaPath = `/categories/${categoryId}/sla`;
    await openRowDetails(categoryRow);
    const configureSla = page
      .getByRole("region", { name: categoryName, exact: true })
      .getByRole("link", { name: "Configure SLA", exact: true });
    await expect(configureSla).toHaveAttribute("href", slaPath);
    await configureSla.click();

    await expect(page).toHaveURL(new RegExp(`${slaPath}$`));
    await expect(page.locator("h1")).toHaveText("Category SLA");
    await expect(page.locator(".page-breadcrumb")).toContainText(categoryName);

    // Compact inputs keep all eight exact targets; Settings retains h/m/s.
    const gridRows = page.locator(".sla-grid-row:not(.sla-grid-head)");
    await expect(gridRows).toHaveCount(4);
    await expect(page.locator(".sla-duration-input")).toHaveCount(8);
    const seededMatrix = [
      { priority: "Critical", firstResponse: "30m", resolve: "4h" },
      { priority: "High", firstResponse: "1h", resolve: "8h" },
      { priority: "Medium", firstResponse: "4h", resolve: "24h" },
      { priority: "Low", firstResponse: "8h", resolve: "72h" },
    ];
    for (const [index, row] of seededMatrix.entries()) {
      await expect(gridRows.nth(index).locator(".sla-grid-priority")).toHaveText(row.priority);
      await expect(page.getByLabel(`${row.priority} first response`, { exact: true })).toHaveValue(
        row.firstResponse,
      );
      await expect(page.getByLabel(`${row.priority} resolve`, { exact: true })).toHaveValue(
        row.resolve,
      );
    }
    const resolve = page.getByLabel("Medium resolve", { exact: true });
    await resolve.fill("1h 2m 3s");
    await expect(page.locator("#resolve_duration_medium-reading")).toHaveText("1 h 2 min 3 s");
    let posts = 0;
    const countPost = (request: import("@playwright/test").Request) => {
      if (new URL(request.url()).pathname === slaPath && request.method() === "POST") posts++;
    };
    page.on("request", countPost);
    await resolve.fill("1h junk");
    await expect(resolve).toHaveAttribute("aria-invalid", "true");
    await page.getByRole("button", { name: "Save SLA targets" }).click();
    expect(posts).toBe(0);
    await resolve.fill("59s");
    await expect(page.locator("#resolve_duration_medium-reading")).toHaveText(
      "The target must be at least 60 seconds.",
    );
    await resolve.fill("1h 2m 3s");
    await page.getByRole("button", { name: "Save SLA targets" }).click();
    await expect(page.locator("#save-feedback")).toContainText("Saved");
    expect(posts).toBe(1);
    page.off("request", countPost);
    await page.reload();
    await expect(resolve).toHaveValue("1h 2m 3s");
    await expect(page.getByLabel("Medium first response", { exact: true })).toHaveValue("4h");
    await expect(page.getByLabel("Critical first response", { exact: true })).toHaveValue("30m");
    await expect(page.getByLabel("Low resolve", { exact: true })).toHaveValue("72h");
    await expect(page.locator(".category-sla-note")).toContainText(
      "Reset replaces this category's targets with the instance defaults.",
    );
    // Reset bypasses invalid client fields, then uses the unchanged server reset.
    await resolve.fill("not a duration");
    await page.getByRole("button", { name: "Reset to the instance defaults" }).click();
    await expect(page).toHaveURL(new RegExp(`${slaPath}$`));
    await page.reload();
    await expect(resolve).toHaveValue("24h");
    await expect(page.locator(".sla-diverges")).toHaveCount(0);
    // No-script rejection preserves raw text and all other fields, atomically.
    const noScriptContext = await page
      .context()
      .browser()!
      .newContext({
        javaScriptEnabled: false,
        storageState: await page.context().storageState(),
      });
    try {
      const noScript = await noScriptContext.newPage();
      await noScript.goto(base() + slaPath);
      await noScript.getByLabel("Medium resolve", { exact: true }).fill("2h 3m 4s");
      await noScript.getByLabel("Critical first response", { exact: true }).fill("bad");
      const rejected = noScript.waitForResponse(
        (r) => r.url() === base() + slaPath && r.request().method() === "POST",
      );
      await noScript.getByRole("button", { name: "Save SLA targets" }).click();
      expect((await rejected).status()).toBe(422);
      await expect(noScript.getByLabel("Critical first response", { exact: true })).toHaveValue(
        "bad",
      );
      await expect(noScript.getByLabel("Medium resolve", { exact: true })).toHaveValue("2h 3m 4s");
      await page.reload();
      await expect(resolve).toHaveValue("24h");
      await noScript.getByLabel("Critical first response", { exact: true }).fill("90m");
      await noScript.getByRole("button", { name: "Save SLA targets" }).click();
      await noScript.reload();
      await expect(noScript.getByLabel("Critical first response", { exact: true })).toHaveValue(
        "1h 30m",
      );
      await expect(noScript.getByLabel("Medium resolve", { exact: true })).toHaveValue("2h 3m 4s");
    } finally {
      await noScriptContext.close();
    }
    await page.reload();
    await page.setViewportSize({ width: 390, height: 844 });
    await expect(resolve).toBeVisible();
    expect(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth)).toBe(
      false,
    );
    await page.setViewportSize({ width: 1280, height: 800 });

    await assertCanonicalScreen(page, {
      viewport: 1280,
      label: "category SLA persist",
      url: page.url(),
      role: "root",
      consoleErrors: obs.consoleErrors,
      pageErrors: obs.pageErrors,
      failedRequests: obs.failedRequests,
      failedResponses: obs.failedResponses,
    });
  });

  test.describe("overflow menu consistency", () => {
    const structureURL = "/categories";

    // Every tree row owns a menu: the folder row on top,
    // then the category rows. The keys keep the walk upward: "folder" is the
    // top folder row, "desk" the first category row, "category" the last one.
    const menuTargets = (page: Page) => ({
      folder: page
        .locator('li[data-level="folder"] > .catalog-tree-row [data-category-menu]')
        .first(),
      desk: page
        .locator('li[data-level="category"] > .catalog-tree-row [data-category-menu]')
        .first(),
      category: page
        .locator('li[data-level="category"] > .catalog-tree-row [data-category-menu]')
        .last(),
    });

    const menuOf = async (page: Page, trigger: Locator) => {
      const id = await trigger.getAttribute("aria-controls");
      if (!id) throw new Error(`overflow trigger has no aria-controls at ${page.url()}`);
      return page.locator(`#${id}`);
    };

    test("a menu opens alone and Cut closes it on every row", async ({ page }) => {
      await page.setViewportSize({ width: 1280, height: 800 });
      await loginAsSeeded(page);
      // The seed has no folder, so the walk brings its own.
      await createFolderViaUi(page, "Menus " + Date.now().toString(36).slice(2, 7));
      await page.goto(base() + structureURL);

      const targets = menuTargets(page);
      const folderMenu = await menuOf(page, targets.folder);
      const deskMenu = await menuOf(page, targets.desk);
      const categoryMenu = await menuOf(page, targets.category);

      // Opening one menu dismisses the previously open one: never two at once.
      // The tree stacks its rows, so the order walks UPWARD (category, desk,
      // folder): a menu always opens below its trigger, and a trigger the
      // previous menu covers could not be clicked.
      await targets.category.click();
      await expect(categoryMenu).toBeVisible();
      await expect(targets.category).toHaveAttribute("aria-expanded", "true");
      await targets.desk.click();
      await expect(deskMenu).toBeVisible();
      await expect(categoryMenu).toBeHidden();
      await expect(targets.category).toHaveAttribute("aria-expanded", "false");
      await targets.folder.click();
      await expect(folderMenu).toBeVisible();
      await expect(deskMenu).toBeHidden();
      await expect(targets.desk).toHaveAttribute("aria-expanded", "false");

      // Click-outside still closes the single open menu.
      await page.locator("h1").first().click();
      await expect(categoryMenu).toBeHidden();
      await expect(targets.category).toHaveAttribute("aria-expanded", "false");

      // Cut is a retained action for every row; it closes the menu and selects the row.
      for (const trigger of Object.values(targets)) {
        const menu = await menuOf(page, trigger);
        const row = trigger.locator('xpath=ancestor::li[@role="treeitem"][1]');
        await trigger.click();
        await expect(menu.getByRole("menuitem", { name: "Move…", exact: true })).toHaveCount(0);
        await menu.getByRole("menuitem", { name: "Cut", exact: true }).click();
        await expect(menu).toBeHidden();
        await expect(trigger).toHaveAttribute("aria-expanded", "false");
        await expect(row).toHaveClass(/catalog-cut/);
        await expect(row).toBeFocused();
        await page.keyboard.press("Escape");
        await expect(row).not.toHaveClass(/catalog-cut/);
      }
    });

    test("keyboard navigation matches role=menu on every entity across repeated cycles", async ({
      page,
    }) => {
      await page.setViewportSize({ width: 1280, height: 800 });
      await loginAsSeeded(page);
      await createFolderViaUi(page, "Keyboard menus " + Date.now().toString(36).slice(2, 7));
      await page.goto(base() + structureURL);

      const targets = menuTargets(page);
      for (const trigger of Object.values(targets)) {
        const menu = await menuOf(page, trigger);
        const items = menu.getByRole("menuitem");
        for (let cycle = 0; cycle < 2; cycle += 1) {
          await trigger.focus();
          await expect(trigger).toBeFocused();
          await page.keyboard.press("ArrowDown");
          await expect(menu).toBeVisible();
          await expect(trigger).toHaveAttribute("aria-expanded", "true");
          await expect(items.first()).toBeFocused();

          await page.keyboard.press("ArrowDown");
          await expect(items.nth(1)).toBeFocused();
          await page.keyboard.press("ArrowUp");
          await expect(items.first()).toBeFocused();
          await page.keyboard.press("End");
          await expect(items.last()).toBeFocused();
          await page.keyboard.press("Home");
          await expect(items.first()).toBeFocused();

          await page.keyboard.press("Escape");
          await expect(menu).toBeHidden();
          await expect(trigger).toBeFocused();
          await expect(trigger).toHaveAttribute("aria-expanded", "false");
        }
      }
    });

    test("Enter and Space activate the focused menu option and close the menu", async ({
      page,
    }) => {
      await page.setViewportSize({ width: 1280, height: 800 });
      await loginAsSeeded(page);
      await page.goto(base() + structureURL);

      const { category } = menuTargets(page);
      const menu = await menuOf(page, category);
      const row = category.locator('xpath=ancestor::li[@role="treeitem"][1]');
      for (const key of [" ", "Enter"]) {
        await category.focus();
        await page.keyboard.press("ArrowDown");
        const cut = menu.getByRole("menuitem", { name: "Cut", exact: true });
        await cut.focus();
        await expect(cut).toBeFocused();
        await page.keyboard.press(key);
        await expect(menu).toBeHidden();
        await expect(category).toHaveAttribute("aria-expanded", "false");
        await expect(row).toHaveClass(/catalog-cut/);
        await expect(row).toBeFocused();
        await page.keyboard.press("Escape");
        await expect(row).not.toHaveClass(/catalog-cut/);
      }
    });
  });
});
