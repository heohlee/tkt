/**
 * Desk-visibility E2E support (issue #543).
 *
 * The default seed has one root and no agents, so the journeys that need two
 * agents of one desk and one of another ask for the seed command's opt-in
 * `--desk-fixture` mode against the SAME isolated database the running server
 * uses. It goes through the real services: two agents of the Front Desk (Bruno
 * and Eva), one of Networks (Hugo), a requester, a claim workflow per desk whose
 * next step is the assignee's "Handle the ticket", and three tickets — one
 * Bruno claimed, one still waiting for the Front Desk, and one Hugo claimed.
 * The per-describe temporary database is the cleanup.
 */

import { execFileSync } from "node:child_process";
import { join } from "node:path";
import { expect, type Page } from "@playwright/test";
import { PROJECT_ROOT } from "../../lifecycle-core.js";
import { activeServer } from "../../server-lifecycle.js";
import { base, loginAs } from "./auth.js";

export const deskFixture = {
  password: "Secret123!42",
  bruno: { name: "Bruno Desk", email: "bruno-desk@example.com", initials: "BD" },
  eva: { name: "Eva Desk", email: "eva-desk@example.com", initials: "ED" },
  hugo: { name: "Hugo Networks", email: "hugo-networks@example.com", initials: "HN" },
  requester: { name: "Dani Requester", email: "dani-requester@example.com" },
  /** Bruno's ticket on the Front Desk, waiting on his "Handle the ticket" step. */
  claimed: "Production server down",
  /** A Front Desk ticket nobody claimed yet. */
  unclaimed: "Design licence request",
  /** Hugo's ticket on Networks. */
  networks: "Switch offline",
} as const;

/** Add the desk fixture to the running server's seeded database. */
export function seedDeskFixture(): void {
  const server = activeServer;
  if (!server) {
    throw new Error(
      "seedDeskFixture needs a running seeded server: call startServer({ seed: true }) first",
    );
  }
  execFileSync(
    "go",
    ["run", "./e2e/cmd/seed/main.go", "--db=" + join(server.dbDir, "tkt.db"), "--desk-fixture"],
    { cwd: PROJECT_ROOT, stdio: "pipe", env: { ...process.env, GOTOOLCHAIN: "auto" } },
  );
}

/** Sign in as one of the fixture's agents. */
export async function loginAsDeskAgent(page: Page, who: "bruno" | "eva" | "hugo"): Promise<void> {
  await loginAs(page, deskFixture[who].email, deskFixture.password);
}

/**
 * Resolve a fixture ticket's id from the root's queue, failing with the title
 * and the URL when the exact row is missing (never the first row).
 */
export async function fixtureTicketId(page: Page, title: string): Promise<string> {
  await page.goto(base() + "/tickets?q=" + encodeURIComponent(title));
  const link = page.locator("a.queue-title", { hasText: title });
  await expect(link, `ticket "${title}" at ${page.url()}`).toHaveCount(1);
  const href = await link.getAttribute("href");
  const id = href?.match(/^\/tickets\/(\d+)$/)?.[1];
  if (!id) throw new Error(`no id for "${title}" (href ${href}) at ${page.url()}`);
  return id;
}
