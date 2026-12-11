// @ts-check
import { test, expect } from "@playwright/test";
import { readFileSync } from "node:fs";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const axeSource = readFileSync(require.resolve("axe-core/axe.min.js"), "utf8");

test.use({ baseURL: "http://127.0.0.1:5173" });

test.describe("Accessibility (axe)", () => {
  const pages = ["/", "/indexes", "/cluster"];

  for (const path of pages) {
    test(`${path} has no axe violations`, async ({ page }) => {
      await page.goto(path);
      await page.waitForLoadState("networkidle");
      await page.addScriptTag({ content: axeSource });

      const results = await page.evaluate(async () => {
        const axe = (window as any).axe;
        if (!axe) throw new Error("axe-core failed to load");
        return axe.run(document, {
          resultTypes: ["violations"],
        });
      });

      const summary = (results.violations as any[]).map(
        (violation) => `${violation.id} (${violation.nodes.length}): ${violation.help}`,
      );
      expect(summary).toEqual([]);
    });
  }
});
