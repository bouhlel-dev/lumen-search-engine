// @ts-check
import { test, expect, type Page } from "@playwright/test";

test.use({ baseURL: "http://127.0.0.1:5173" });

// Material Web controls are custom elements, so Playwright's native
// selectOption() does not apply. Set the value property and dispatch the
// change event the React adapter listens for, retrying until the adapter has
// mounted (effects attach after the first paint).
async function selectLocale(page: Page, locale: "en" | "fr" | "ja") {
  const select = page.locator("md-outlined-select.lang-select");
  await expect(select).toBeVisible();
  await expect
    .poll(
      async () => {
        await select.evaluate((el: any, value: string) => {
          el.value = value;
          el.dispatchEvent(new Event("change", { bubbles: true }));
        }, locale);
        return page.evaluate(() => document.documentElement.lang);
      },
      { timeout: 10000 },
    )
    .toBe(locale);
}

function queryInput(page: Page) {
  return page.getByRole("textbox", { name: /query|requête|クエリ/i });
}

test.describe("Lumen console E2E", () => {
  test("homepage loads and search renders results", async ({ page }) => {
    await page.goto("/");
    await expect(page.locator("h1")).toContainText(/search|recherche|検索/i);
    await expect(queryInput(page)).toBeVisible();
    await expect(page.getByRole("button", { name: /search|rechercher|検索/i })).toBeVisible();
  });

  test("search for 'distributed' returns a hit", async ({ page }) => {
    await page.goto("/");
    await queryInput(page).fill("distributed");
    await page.getByRole("button", { name: /search|rechercher|検索/i }).click();
    await expect(page.locator("text=Distributed search with Lumen")).toBeVisible({ timeout: 10000 });
  });

  test("French locale renders French UI text", async ({ page }) => {
    await page.goto("/");
    await selectLocale(page, "fr");
    await expect(page.getByRole("button", { name: /rechercher/i })).toBeVisible();
    await expect(page.locator("nav")).toContainText(/Recherche|Index|Cluster/);
  });

  test("Japanese locale renders Japanese UI text", async ({ page }) => {
    await page.goto("/");
    await selectLocale(page, "ja");
    await expect(page.getByRole("button", { name: /検索/ })).toBeVisible();
    await expect(page.locator("nav")).toContainText(/検索|インデックス|クラスタ/);
  });

  test("Indexes view loads", async ({ page }) => {
    await page.goto("/indexes");
    await expect(page.locator("h1")).toContainText(/Index|インデックス/);
  });

  test("Cluster view loads", async ({ page }) => {
    await page.goto("/cluster");
    await expect(page.locator("h1")).toContainText(/Cluster|クラスタ/);
  });

  test("tabs navigate between views", async ({ page }) => {
    await page.goto("/");
    await page.getByRole("tab", { name: /indexes|index|インデックス/i }).click();
    await expect(page).toHaveURL(/\/indexes$/);
    await expect(page.locator("h1")).toContainText(/Index|インデックス/);
    await page.getByRole("tab", { name: /cluster|クラスタ/i }).click();
    await expect(page).toHaveURL(/\/cluster$/);
  });
});

test.describe("AIP REST API", () => {
  const base = process.env.LUMEN_API ?? "http://127.0.0.1:18080";

  test("GET /v1/health returns ok", async ({ request }) => {
    const res = await request.get(`${base}/v1/health`);
    expect(res.ok()).toBeTruthy();
    const body = await res.json();
    expect(body.status).toBe("ok");
  });

  test("GET /v1/indexes lists wikipedia", async ({ request }) => {
    const res = await request.get(`${base}/v1/indexes`);
    expect(res.ok()).toBeTruthy();
    const body = await res.json();
    expect(Array.isArray(body.indexes)).toBeTruthy();
    expect(body.indexes.some((i: any) => i.name === "wikipedia")).toBeTruthy();
  });

  test("GET /v1/stats returns cluster state", async ({ request }) => {
    const res = await request.get(`${base}/v1/stats`);
    expect(res.ok()).toBeTruthy();
    const body = await res.json();
    expect(body.state).toBeDefined();
    expect(body.state.indexes.wikipedia).toBeDefined();
  });

  test("POST /v1/indexes/{name}/documents:search returns hits", async ({ request }) => {
    const res = await request.post(`${base}/v1/indexes/wikipedia/documents:search`, {
      data: { query: "distributed", size: 5 },
    });
    expect(res.ok()).toBeTruthy();
    const body = await res.json();
    expect(body.result.hits.length).toBeGreaterThan(0);
  });

  test("unknown resource returns AIP-193 NOT_FOUND", async ({ request }) => {
    const res = await request.get(`${base}/v1/nope`);
    expect(res.status()).toBe(404);
    const body = await res.json();
    expect(body.error).toBeDefined();
    expect(body.error.status).toBe("NOT_FOUND");
  });
});
