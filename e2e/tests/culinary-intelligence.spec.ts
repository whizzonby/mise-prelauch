import AxeBuilder from "@axe-core/playwright";
import { expect, test, type APIRequestContext, type Browser, type Page } from "@playwright/test";

import { urls } from "../playwright.config";
import { linkIn, signInToAdmin, uniqueEmail, waitForEmail } from "./helpers";

// Sprint 10.1: culinary intelligence in the browser. Needs the worker
// running and `misectl culinary seed-demo -email <owner>` (the supplied recipe
// document, the workbook's prices as unverified demo estimates, a
// test-scenario policy and test-scenario categories). No AI provider is
// configured, so evaluations say the AI review is unavailable.

test.describe.configure({ mode: "serial" });

const password = "breadfruit and buljol 2026";
const BASE = `${urls.admin}/culinary/intelligence`;
const shot = async (page: Page, name: string) => {
  await page.screenshot({ path: `../docs/screenshots/sprint-10-1/e2e-${name}.png`, fullPage: true });
};

async function adminToken(request: APIRequestContext): Promise<string> {
  const res = await request.post(`${urls.api}/api/v1/admin/auth/login`, {
    data: { email: process.env.E2E_ADMIN_EMAIL, password: process.env.E2E_ADMIN_PASSWORD },
  });
  expect(res.status(), await res.text()).toBe(200);
  return (await res.json()).data.token as string;
}

async function staff(browser: Browser, request: APIRequestContext, role: string) {
  const token = await adminToken(request);
  const email = uniqueEmail(`ci-${role.replace(/_/g, "-")}`);
  const inv = await request.post(`${urls.api}/api/v1/admin/staff/invitations`, {
    headers: { Authorization: `Bearer ${token}` },
    data: { email, name: `CI ${role}`, role },
  });
  expect(inv.status(), await inv.text()).toBeLessThan(300);
  const body = await waitForEmail(request, email, "You're invited to the Mise console");
  const invitation = new URL(linkIn(body, "/accept-invite")).searchParams.get("token");
  const accept = await request.post(`${urls.api}/api/v1/admin/auth/invitations/accept`, { data: { token: invitation, password } });
  expect(accept.status(), await accept.text()).toBe(200);
  const page = await (await browser.newContext({ viewport: { width: 1366, height: 850 } })).newPage();
  await page.goto(`${urls.admin}/login`);
  await page.getByLabel("Email", { exact: true }).fill(email);
  await page.getByLabel("Password").fill(password);
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByRole("navigation", { name: "Admin" })).toBeVisible();
  return page;
}

test("a chef pastes a recipe, it becomes a draft with findings, and money stays hidden", async ({ browser, request }) => {
  const chef = await staff(browser, request, "chef");
  await chef.goto(`${BASE}/import`);
  await expect(chef.getByRole("heading", { level: 1, name: "Submit recipes" })).toBeVisible();
  const title = `Callaloo Soup ${Date.now()}`;
  await chef
    .getByLabel("Or paste a recipe")
    .fill(`${title}\n2 cups Callaloo bush\n1 cup Coconut milk\n4 Whole fish\nSea salt (to taste)\nMethod:\nSimmer the callaloo with the coconut milk until soft, then add the fish and season with salt.`);
  await chef.getByRole("button", { name: "Submit for evaluation" }).click();
  await expect(chef.getByRole("heading", { level: 1, name: /Submission IMP-/ })).toBeVisible();
  // The worker extracts and evaluates in the background.
  await expect(async () => {
    await chef.reload();
    await expect(chef.getByTestId("item").filter({ hasText: title }).getByRole("link")).toBeVisible({ timeout: 2000 });
  }).toPass({ timeout: 60_000 });
  await shot(chef, "chef-submission");
  await chef.getByTestId("item").filter({ hasText: title }).getByRole("link").click();
  await expect(chef.getByRole("heading", { level: 1, name: title })).toBeVisible();
  await expect(chef.locator('[data-code="missing_yield"], [data-code="yield_not_confirmed"]').first()).toBeVisible();
  await expect(chef.locator('[data-code="missing_protein_weight"]')).toBeVisible();
  // No cost tiles or price sections (the words may appear in finding text).
  await expect(chef.getByText("Batch cost", { exact: true })).toHaveCount(0);
  await expect(chef.getByRole("heading", { name: "Ingredient prices and cost" })).toHaveCount(0);
  await expect(chef.getByRole("heading", { name: "Price and contribution" })).toHaveCount(0);
  await expect(chef.getByText(/Not shown for your role: Costing/)).toBeVisible();
  // The chef answers a finding.
  const finding = chef.locator('[data-code="missing_protein_weight"]');
  await finding.getByText("Answer", { exact: true }).click();
  await finding.getByLabel("Your answer").fill("Four red snapper of about 1.25 lb each.");
  await finding.getByRole("button", { name: "Send answer" }).click();
  await expect(finding.getByText("Response sent to the reviewers.")).toBeVisible();
  await shot(chef, "chef-evaluation");
  // Management pages are not the chef's.
  for (const path of ["/settings", "/plans"]) {
    const res = await chef.goto(`${BASE}${path}`);
    expect(res?.status()).toBe(404);
  }
  await chef.context().close();
});

test("management reviews the supplied document's recipes: findings, costs and categories", async ({ page }) => {
  await signInToAdmin(page);
  await page.getByRole("navigation", { name: "Admin" }).getByRole("link", { name: "Recipe intelligence" }).click();
  await expect(page.getByRole("heading", { level: 1, name: "Recipe intelligence" })).toBeVisible();
  await expect(page.getByRole("link", { name: "Panang Mushroom Curry" }).first()).toBeVisible();
  await shot(page, "queue");
  const axe = await new AxeBuilder({ page }).withTags(["wcag2a", "wcag2aa"]).analyze();
  expect(axe.violations.filter((v) => v.impact === "critical" || v.impact === "serious"), JSON.stringify(axe.violations.map((v) => v.id))).toEqual([]);

  await page.getByRole("link", { name: "Panang Mushroom Curry" }).first().click();
  await expect(page.getByRole("heading", { level: 1, name: "Panang Mushroom Curry" })).toBeVisible();
  await expect(page.locator('[data-code="not_vegan_as_written"]')).toContainText("Fish Sauce");
  await expect(page.locator('[data-code="missing_sub_recipe_yield"]').first()).toBeVisible();
  await expect(page.getByTestId("source-text")).toContainText("Red Curry Paste");
  await expect(page.getByText(/Unavailable\. The deterministic evaluation above is complete on its own\./)).toBeVisible();
  await shot(page, "evaluation-panang");

  await page.goto(BASE);
  await page.getByRole("link", { name: "Baked Baigan Pie" }).first().click();
  await expect(page.locator('[data-code="contradictory_specification"]')).toHaveCount(2);
  await shot(page, "evaluation-baigan");
});

test("the simulator, policies and plan costing use the test-scenario workbook policy without approving it", async ({ page }) => {
  await signInToAdmin(page);
  await page.goto(`${BASE}/settings`);
  await expect(page.getByRole("heading", { level: 1, name: "Policies and prices" })).toBeVisible();
  await expect(page.getByRole("cell", { name: /Cost plan workbook \(test scenario\)/ }).first()).toBeVisible();
  // A test scenario offers no Approve button.
  await expect(page.getByRole("row", { name: /Cost plan workbook/ }).getByRole("button", { name: "Approve" })).toHaveCount(0);
  await shot(page, "policies-and-prices");

  // Stuffing: state the yield as the workbook assumes (10), evaluate, simulate.
  await page.goto(BASE);
  await page.getByRole("link", { name: "Sweet Potato Eggplant Stuffing" }).first().click();
  await expect(page.getByRole("heading", { level: 1, name: "Sweet Potato Eggplant Stuffing" })).toBeVisible();
  const sim = page.getByRole("form", { name: "Simulator" });
  await sim.getByLabel("Policy").selectOption({ label: "Cost plan workbook (test scenario) (test)" });
  await sim.getByLabel("Servings per batch").fill("10");
  await sim.getByRole("button", { name: "Recalculate" }).click();
  await expect(page.getByTestId("simulation")).toContainText("Scenario (hypothetical)");
  await expect(page.getByTestId("simulation")).toContainText("Cost per serving");
  await shot(page, "simulator");

  await page.goto(`${BASE}/plans`);
  await expect(page.getByRole("heading", { level: 1, name: "Plan costing" })).toBeVisible();
  await shot(page, "plan-costing-form");
});
