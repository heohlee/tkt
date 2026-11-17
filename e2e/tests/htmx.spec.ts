/**
 * HTMX interaction specs: verify partial swaps without full reload where observable.
 *
 * Each HTMX interaction uses the shared assertHtmxSwap helper which verifies:
 *  - HX-Request: true header on the request
 *  - exact expected method and status
 *  - target region innerHTML changed
 *  - zero document navigation events on the main frame
 *  - non-target chrome (h1) unchanged
 *  - URL unchanged or matched expectedUrl
 *
 * Search filter is covered in tickets.spec.ts (functional home).
 * Priority change is covered in ticket-detail.spec.ts (functional home).
 */

import { test, expect } from "@playwright/test";
import { startServer, stopServer } from "../server-lifecycle.js";
import { loginAsSeeded, base } from "./helpers/auth.js";
import { assertCanonicalScreen, collectObservability } from "./helpers/layout.js";
import { assertHtmxSwap } from "./helpers/htmx.js";
import {
  addWorkflowStep,
  setStepInstructions,
  workflowSaveButton,
} from "./helpers/workflow.js";
import { resolveWorkflowHref } from "./helpers/navigation.js";

test.describe("HTMX interactions", () => {
  test.beforeAll(async () => {
    await startServer({ seed: true });
  });
  test.afterAll(async () => {
    await stopServer();
  });

  test("users tabs HTMX swap changes #users-root without full page reload", async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    const obs = collectObservability(page);
    await loginAsSeeded(page);

    await page.goto(base() + "/users");
    await expect(page.locator(".users-root")).toBeVisible();
    const htmx = page.locator('.users-root [hx-get][hx-target="#users-root"]').first();
    await expect(htmx).toBeVisible();
    await expect(htmx).toHaveAttribute("hx-target", "#users-root");

    const deactivatedTab = page.locator('a[href="/users?status=deactivated"]');
    await expect(deactivatedTab).toBeVisible();

    await assertHtmxSwap(
      page,
      async () => {
        await deactivatedTab.click();
      },
      {
        endpoint: "/users",
        method: "GET",
        expectedStatus: 200,
        hxTarget: "#users-root",
        expectedUrl: /\/users\?status=deactivated$/,
      },
    );

    // Header must remain intact (no full reload chrome loss)
    await expect(page.locator("#users-list-title")).toBeVisible();
    // URL may gain ?status=deactivated via hx-push-url, but path stays /users
    const usersURL = new URL(page.url());
    expect(usersURL.pathname).toBe("/users");
    expect(usersURL.searchParams.get("status")).toBe("deactivated");

    await assertCanonicalScreen(page, {
      viewport: 1280,
      label: "htmx users tabs swap",
      url: page.url(),
      role: "root",
      consoleErrors: obs.consoleErrors,
      pageErrors: obs.pageErrors,
      failedRequests: obs.failedRequests,
      failedResponses: obs.failedResponses,
    });
  });

  // The builder is no longer an htmx surface: it edits the whole definition in
  // the browser and saves it in ONE native POST (S8). This journey proves the
  // request contract the Go tests cannot observe from a browser: adding a step
  // sends nothing, and Save sends exactly one POST carrying the definition, the
  // ending setting and the version the edit was based on.
  test("the workflow builder saves in one native POST", async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    const obs = collectObservability(page);
    await loginAsSeeded(page);

    await page.goto(base() + "/categories");
    const wfHref = await resolveWorkflowHref(page);
    const wfPath = new URL(wfHref, base()).pathname;
    await page.goto(base() + wfHref);
    const form = page.locator("#workflow-form");
    await expect(form).toBeVisible();
    // A native form owns the save: no hx-* attributes, no partial swap.
    await expect(form).not.toHaveAttribute("hx-post", /.*/);
    await expect(form).toHaveAttribute("method", "post");
    await expect(form).toHaveAttribute("action", wfPath);

    const posts: string[] = [];
    page.on("request", (request) => {
      if (request.method() === "POST" && new URL(request.url()).pathname === wfPath) {
        posts.push(request.postData() ?? "");
      }
    });

    const card = await addWorkflowStep(page, "form");
    await setStepInstructions(page, card, "Handle the request");
    expect(posts, "editing the definition must send no request").toHaveLength(0);

    await Promise.all([page.waitForNavigation(), workflowSaveButton(page).click()]);
    expect(posts, "saving must send exactly one POST").toHaveLength(1);
    const body = new URLSearchParams(posts[0]);
    expect(body.get("definition")).toContain('"type":"form"');
    expect(body.get("on_finish")).toBe("leave_open");
    expect(body.get("expected_version")).toMatch(/^\d+$/);
    expect(body.has("action"), "the one-shot wire format has no action field").toBe(false);
    expect(new URL(page.url()).pathname).toBe(wfPath);
    await expect(page.locator("#save-feedback .save-feedback-message")).toHaveText("Saved");

    await assertCanonicalScreen(page, {
      viewport: 1280,
      label: "workflow builder native save",
      url: page.url(),
      role: "root",
      consoleErrors: obs.consoleErrors,
      pageErrors: obs.pageErrors,
      failedRequests: obs.failedRequests,
      failedResponses: obs.failedResponses,
    });
  });
});
