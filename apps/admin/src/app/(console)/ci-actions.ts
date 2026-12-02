"use server";

import { ApiError } from "@mise/api-client";
import { revalidatePath } from "next/cache";
import { redirect } from "next/navigation";

import { api, requireAdmin } from "@/lib/session";

import type { CatalogState } from "./meals/actions";

/*
 * Sprint 10.1 actions: culinary intelligence. Evaluations are advisory; the
 * API checks every permission, ownership and approval rule again. Nothing
 * here changes a published price, a menu or an approved recipe.
 */

const BASE = "/culinary/intelligence";
const text = (form: FormData, key: string) => String(form.get(key) ?? "").trim();
const int = (form: FormData, key: string) => {
  const v = text(form, key);
  return v === "" ? null : Number.parseInt(v, 10);
};
/** TT$ typed in dollars ("12.50") as cents; empty = not configured (null). */
const cents = (form: FormData, key: string) => {
  const v = text(form, key).replace(/[,\s$]/g, "").replace(/^TT/i, "");
  if (v === "") return null;
  const n = Number(v);
  return Number.isFinite(n) ? Math.round(n * 100) : Number.NaN;
};
/** A percentage typed as "42" or "42.5" as basis points; empty = null. */
const bps = (form: FormData, key: string) => {
  const v = text(form, key).replace("%", "");
  if (v === "") return null;
  const n = Number(v);
  return Number.isFinite(n) ? Math.round(n * 100) : Number.NaN;
};
const list = (form: FormData, key: string) =>
  text(form, key)
    .split(/[,\n]/)
    .map((s) => s.trim())
    .filter(Boolean);

function failure(error: unknown): CatalogState {
  if (error instanceof ApiError) {
    if (error.code === "validation_failed") return { error: "Some fields need attention.", fields: error.fields };
    if (error.status === 403) return { error: error.code === "forbidden" ? "Your role does not allow this." : error.message };
    return { error: error.message };
  }
  return { error: "The Mise API could not be reached. Check your connection and try again; what you typed is kept." };
}

async function run(fn: (token: string) => Promise<unknown>, message: string): Promise<CatalogState> {
  const { token } = await requireAdmin();
  try {
    await fn(token);
  } catch (e) {
    return failure(e);
  }
  revalidatePath(BASE, "layout");
  return { message };
}

// ---------------------------------------------------------------- submissions

export async function submitRecipes(_: CatalogState, form: FormData): Promise<CatalogState> {
  const { token } = await requireAdmin();
  const body = new FormData();
  for (const k of ["title", "chef_id", "text"]) if (text(form, k)) body.set(k, text(form, k));
  for (const f of form.getAll("files")) {
    if (f instanceof File && f.size > 0) body.append("files", f, f.name);
  }
  let id: string;
  try {
    const b = await api.ci.submit(token, body);
    id = b.id;
  } catch (e) {
    return failure(e);
  }
  revalidatePath(BASE, "layout");
  redirect(`${BASE}/import/${id}`);
}

export async function retryItem(_: CatalogState, form: FormData): Promise<CatalogState> {
  return run((t) => api.ci.retry(t, text(form, "id"), text(form, "force") === "true"), "Queued again.");
}

export async function discardItem(_: CatalogState, form: FormData): Promise<CatalogState> {
  return run((t) => api.ci.discard(t, text(form, "id")), "Discarded.");
}

export async function confirmMatch(_: CatalogState, form: FormData): Promise<CatalogState> {
  const line = int(form, "line_index") ?? -1;
  return run((t) => api.ci.confirmMatch(t, text(form, "item_id"), line, text(form, "ingredient_id")), text(form, "ingredient_id") ? "Match confirmed." : "Suggestion rejected.");
}

export async function releaseDocument(_: CatalogState, form: FormData): Promise<CatalogState> {
  return run((t) => api.ci.release(t, text(form, "id"), text(form, "reason")), "Released for download.");
}

// ---------------------------------------------------------------- evaluations

export async function evaluateRecipe(_: CatalogState, form: FormData): Promise<CatalogState> {
  const { token } = await requireAdmin();
  const recipe = text(form, "recipe_id");
  const policy = text(form, "policy_id");
  let id: string;
  try {
    const e = policy ? await api.ci.evaluateWithPolicy(token, recipe, policy, true) : await api.ci.evaluate(token, recipe, text(form, "force") === "true");
    id = e.id;
  } catch (e) {
    return failure(e);
  }
  revalidatePath(BASE, "layout");
  redirect(`${BASE}/${id}${text(form, "mine") === "true" ? "?view=mine" : ""}`);
}

export async function bulkEvaluate(_: CatalogState, form: FormData): Promise<CatalogState> {
  const ids = form.getAll("recipe_id").map(String).filter(Boolean);
  return run((t) => api.ci.bulk(t, ids, text(form, "policy_id")), `${ids.length} evaluation${ids.length === 1 ? "" : "s"} queued.`);
}

export async function respondToFinding(_: CatalogState, form: FormData): Promise<CatalogState> {
  return run((t) => api.ci.respond(t, text(form, "id"), text(form, "response")), "Response sent to the reviewers.");
}

export async function resolveFinding(_: CatalogState, form: FormData): Promise<CatalogState> {
  const status = text(form, "status") === "dismissed" ? "dismissed" : "resolved";
  return run((t) => api.ci.resolve(t, text(form, "id"), status, text(form, "resolution")), status === "dismissed" ? "Dismissed." : "Resolved.");
}

export async function decide(_: CatalogState, form: FormData): Promise<CatalogState> {
  const decision = text(form, "decision") as "approve_categories" | "return_to_chef" | "reject" | "hold";
  const price = cents(form, "proposed_price");
  return run(
    (t) =>
      api.ci.decide(t, text(form, "id"), {
        decision,
        categories: form.getAll("categories").map(String),
        notes: text(form, "notes"),
        ...(price !== null ? { proposed_price_minor: price } : {}),
      }),
    "Decision recorded. Nothing was published or repriced.",
  );
}

export async function saveScenario(_: CatalogState, form: FormData): Promise<CatalogState> {
  const overrides = JSON.parse(text(form, "overrides") || "{}");
  return run(
    (t) => api.ci.simulate(t, { recipe_id: text(form, "recipe_id"), kit_id: text(form, "kit_id"), policy_id: text(form, "policy_id"), overrides, name: text(form, "name") }),
    "Scenario saved (hypothetical).",
  );
}

// ---------------------------------------------------------------- configuration

function policyInput(form: FormData) {
  return {
    name: text(form, "name"),
    description: text(form, "description"),
    is_test_scenario: text(form, "is_test_scenario") === "true",
    vat_treatment: (text(form, "vat_treatment") || "undecided") as "excluded" | "included" | "undecided",
    vat_bps: bps(form, "vat_pct"),
    target_food_cost_bps: bps(form, "target_food_pct"),
    target_food_packaging_bps: bps(form, "target_food_packaging_pct"),
    min_contribution_bps: bps(form, "min_contribution_pct"),
    target_price_minor: cents(form, "target_price"),
    max_ingredient_cost_minor: cents(form, "max_ingredient_cost"),
    packaging_minor: cents(form, "packaging"),
    labour_minor: cents(form, "labour"),
    consumables_minor: cents(form, "consumables"),
    delivery_allocation_minor: cents(form, "delivery_allocation"),
    payment_fee_bps: bps(form, "payment_fee_pct"),
    payment_fee_fixed_minor: cents(form, "payment_fee_fixed"),
    waste_allowance_bps: bps(form, "waste_pct"),
    retail_discount_bps: bps(form, "retail_discount_pct"),
    price_rounding_minor: cents(form, "rounding"),
  };
}

export async function createPolicy(_: CatalogState, form: FormData): Promise<CatalogState> {
  return run((t) => api.ci.createPolicy(t, policyInput(form)), "Draft policy saved. Someone else must approve it before it is used in production.");
}

export async function approvePolicy(_: CatalogState, form: FormData): Promise<CatalogState> {
  return run((t) => api.ci.approvePolicy(t, text(form, "id"), text(form, "approval_ref")), "Policy approved; the previous one was archived.");
}

export async function archivePolicy(_: CatalogState, form: FormData): Promise<CatalogState> {
  return run((t) => api.ci.archivePolicy(t, text(form, "id")), "Policy archived.");
}

export async function createCategory(_: CatalogState, form: FormData): Promise<CatalogState> {
  const n = (k: string) => {
    const v = int(form, k);
    return v === null ? undefined : v;
  };
  const c = (k: string) => {
    const v = cents(form, k);
    return v === null ? undefined : v;
  };
  const b = (k: string) => {
    const v = bps(form, k);
    return v === null ? undefined : v;
  };
  return run(
    (t) =>
      api.ci.createCategory(t, {
        key: text(form, "key"),
        label: text(form, "label"),
        plan_id: text(form, "plan_id"),
        is_test_scenario: text(form, "is_test_scenario") === "true",
        notes: text(form, "notes"),
        criteria: {
          max_food_cost_per_portion_minor: c("max_food_cost"),
          max_selling_price_minor: c("max_price"),
          min_contribution_bps: b("min_contribution_pct"),
          portion_factor_bps: b("portion_factor_pct"),
          required_diet: list(form, "required_diet"),
          excluded_allergens: list(form, "excluded_allergens"),
          requires_verified_nutrition: text(form, "requires_verified_nutrition") === "true",
          max_kitchen_prep_minutes: n("max_prep_minutes"),
          max_ingredient_lines: n("max_lines"),
          min_batch_servings: n("min_batch"),
          requires_priced_ingredients: text(form, "requires_priced") === "true",
          requires_available_supply: text(form, "requires_supply") === "true",
          packaging_requirement: text(form, "packaging_requirement"),
          delivery_requirement: text(form, "delivery_requirement"),
        },
      }),
    "Draft criteria saved.",
  );
}

export async function approveCategory(_: CatalogState, form: FormData): Promise<CatalogState> {
  return run((t) => api.ci.approveCategory(t, text(form, "id")), "Criteria approved.");
}

export async function recordEstimate(_: CatalogState, form: FormData): Promise<CatalogState> {
  return run(
    (t) =>
      api.ci.recordEstimate(t, {
        ingredient_id: text(form, "ingredient_id"),
        amount_minor: cents(form, "price") ?? Number.NaN,
        per_quantity: text(form, "per_quantity") || "1",
        unit: text(form, "unit"),
        source: text(form, "source"),
        source_reference: text(form, "source_reference"),
        observed_on: text(form, "observed_on"),
        expires_on: text(form, "expires_on") || undefined,
        retail: text(form, "retail") !== "false",
        note: text(form, "note"),
      }),
    "Estimate recorded as unverified.",
  );
}

export async function reviewEstimate(_: CatalogState, form: FormData): Promise<CatalogState> {
  // The pressed button (Reject) is the last "status" value; the hidden default comes first.
  const status = String(form.getAll("status").at(-1) ?? "") as "verified" | "approved" | "rejected";
  return run((t) => api.ci.reviewEstimate(t, text(form, "id"), status, text(form, "note")), `Estimate ${status}.`);
}

export async function saveSettings(_: CatalogState, form: FormData): Promise<CatalogState> {
  return run(
    (t) =>
      api.ci.updateSettings(t, {
        cost_increase_alert_bps: bps(form, "cost_increase_pct") ?? Number.NaN,
        margin_drop_alert_bps: bps(form, "margin_drop_pts") ?? Number.NaN,
        receipt_max_age_days: int(form, "receipt_max_age_days") ?? Number.NaN,
        estimate_max_age_days: int(form, "estimate_max_age_days") ?? Number.NaN,
        document_retention_days: int(form, "document_retention_days") ?? Number.NaN,
        ai_review_enabled: text(form, "ai_review_enabled") === "true",
      }),
    "Settings saved.",
  );
}
