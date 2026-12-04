// Pins the failed-request rule of collectObservability (helpers/layout.ts):
// real failures are recorded; only a read superseded by a newer main-frame
// navigation is ignored. Runs against a throwaway local HTTP server, not tkt.
import http from "node:http";
import type { AddressInfo } from "node:net";
import { expect, type Page, test } from "@playwright/test";
import { collectObservability } from "./helpers/layout";

let server: http.Server;
let base = "";
let closedPort = 0;

test.beforeAll(async () => {
  server = http.createServer((req, res) => {
    const p = new URL(req.url ?? "/", "http://x").pathname;
    if (p === "/slow") {
      setTimeout(() => res.end("late"), 8000);
      return;
    }
    res.setHeader("content-type", "text/html");
    res.end(`<!doctype html><title>${p}</title>`);
  });
  await new Promise<void>((r) => server.listen(0, "127.0.0.1", () => r()));
  base = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
  const tmp = http.createServer();
  await new Promise<void>((r) => tmp.listen(0, "127.0.0.1", () => r()));
  closedPort = (tmp.address() as AddressInfo).port;
  await new Promise<void>((r) => tmp.close(() => r()));
});

test.afterAll(async () => {
  server.closeAllConnections();
  await new Promise<void>((r) => server.close(() => r()));
});

async function inFlight(page: Page, method: string) {
  await page.evaluate((m) => {
    fetch("/slow", { method: m, body: m === "POST" ? "x" : undefined }).catch(() => {});
  }, method);
  await page.waitForTimeout(300);
}

test.describe("collectObservability", () => {
  test("records a routed network failure", async ({ page }) => {
    const obs = collectObservability(page);
    await page.goto(`${base}/`);
    await page.route("**/routed", (r) => r.abort("failed"));
    await page.evaluate(() => fetch("/routed").catch(() => {}));
    await expect
      .poll(() => obs.failedRequests)
      .toContainEqual(expect.stringContaining("/routed :: net::ERR_FAILED"));
  });

  test("records a refused loopback connection", async ({ page }) => {
    const obs = collectObservability(page);
    await page.goto(`${base}/`);
    await page.evaluate(
      (u) => fetch(u, { mode: "no-cors" }).catch(() => {}),
      `http://127.0.0.1:${closedPort}/x`,
    );
    await expect
      .poll(() => obs.failedRequests)
      .toContainEqual(expect.stringContaining("net::ERR_CONNECTION_REFUSED"));
  });

  test("records an app-side abort with no navigation", async ({ page }) => {
    const obs = collectObservability(page);
    await page.goto(`${base}/a`);
    await page.goto(`${base}/b`);
    await page.evaluate(() => history.pushState({}, "", "/pushed"));
    await page.evaluate(async () => {
      const c = new AbortController();
      const p = fetch("/slow", { signal: c.signal }).catch(() => {});
      await new Promise((r) => setTimeout(r, 300));
      c.abort();
      await p;
    });
    await expect
      .poll(() => obs.failedRequests)
      .toContainEqual(expect.stringContaining("/slow :: net::ERR_ABORTED"));
  });

  test("records an aborted navigation request", async ({ page }) => {
    const obs = collectObservability(page);
    await page.goto(`${base}/`);
    await page.route("**/next", (r) => r.abort("aborted"));
    await page.goto(`${base}/next`).catch(() => {});
    await expect
      .poll(() => obs.failedRequests)
      .toContainEqual(expect.stringContaining("/next :: net::ERR_ABORTED"));
  });

  test("ignores a read superseded by a newer navigation", async ({ page }) => {
    const obs = collectObservability(page);
    await page.goto(`${base}/`);
    await inFlight(page, "GET");
    await page.goto(`${base}/next`);
    await page.waitForTimeout(500);
    expect(obs.failedRequests).toEqual([]);
  });

  test("records a write superseded by a newer navigation (a lost save)", async ({ page }) => {
    const obs = collectObservability(page);
    await page.goto(`${base}/`);
    await inFlight(page, "POST");
    await page.goto(`${base}/next`);
    await expect.poll(() => obs.failedRequests).toContainEqual(expect.stringContaining("POST"));
  });
});
