import { ApiError } from "@mise/api-client";
import type { Metadata } from "next";
import { notFound } from "next/navigation";

import { EmptyState, PageHeader } from "@/components/admin-ui";
import { DataTable, Labelled, SelectInput, TextInput } from "@/components/commerce-ui";
import { humanize } from "@/lib/format";
import { api, can, requireAdmin } from "@/lib/session";

import { BASE, pct, SubNav, tt } from "../ui";

export const metadata: Metadata = { title: "Plan costing" };

type Search = Record<string, string | string[] | undefined>;
const one = (v: string | string[] | undefined) => (Array.isArray(v) ? v[0] : v) ?? "";
const cents = (v: string) => (v.trim() !== "" && Number.isFinite(Number(v)) ? Math.round(Number(v) * 100) : undefined);

/** Subscription plan costing with real menu mixes (brief §17). Every figure is hypothetical unless it comes from a plan's recorded price. */
export default async function PlanCostingPage({ searchParams }: { searchParams: Promise<Search> }) {
  const { token, admin } = await requireAdmin();
  if (!can(admin, "recipe_commercial.read")) notFound();
  const sp = await searchParams;
  const [queue, plans, policies] = await Promise.all([
    api.ci.queue(token, { tab: "evaluated" }).catch(() => null),
    can(admin, "plans.manage") ? api.admin.plans(token).catch(() => null) : null,
    api.ci.policies(token).catch(() => null),
  ]);
  const recipes = (queue?.items ?? []).filter((r) => r.cost_complete);
  const chosen = Array.isArray(sp.recipe) ? sp.recipe : sp.recipe ? [sp.recipe] : [];
  let result: Awaited<ReturnType<typeof api.ci.planCosting>> | null = null;
  let error = "";
  if (chosen.length && (one(sp.plan_id) || one(sp.price))) {
    try {
      result = await api.ci.planCosting(token, {
        plan_id: one(sp.plan_id),
        policy_id: one(sp.policy_id),
        meals: Number(one(sp.meals)) || 0,
        price_per_meal_minor: cents(one(sp.price)),
        delivery_fee_minor: cents(one(sp.fee)) ?? 0,
        drops: Number(one(sp.drops)) || 1,
        delivery_cost_per_drop_minor: cents(one(sp.drop_cost)),
        box_cost_per_drop_minor: cents(one(sp.box_cost)),
        packaging_per_meal_minor: cents(one(sp.packaging)),
        volume_discount_bps: Math.round((Number(one(sp.discount)) || 0) * 100),
        food_cost_factor_bps: Math.round((Number(one(sp.factor)) || 100) * 100),
        mixes: { "Selected mix": chosen.map((id) => ({ recipe_id: id, weight: 1 })) },
      });
    } catch (e) {
      error = e instanceof ApiError ? e.message : "The plan could not be costed.";
    }
  }
  const mix = result ? Object.values(result.mixes ?? {})[0] as { weeks?: { scenario: string; net_sales_minor: number; food_minor: number; packaging_minor: number | null; delivery_minor: number | null; box_minor: number | null; payment_fees_minor: number | null; contribution_minor: number; contribution_bps: number | null; food_packaging_of_meal_revenue_bps: number | null }[]; four_billing_week_month_minor?: number; five_billing_week_month_minor?: number; missing?: string[]; notes?: string[] } : null;
  return (
    <>
      <PageHeader
        title="Plan costing"
        description="Weekly economics of a plan for a real menu mix: the cheapest and dearest meals beside the mix, never one average meal. Monthly figures are four or five weekly billing cycles."
      />
      <SubNav current={`${BASE}/plans`} can={{ read: can(admin, "recipe_intel.read"), submit: can(admin, "recipe_intel.submit"), commercial: true }} />
      <form method="get" className="grid gap-4 border border-border bg-surface p-5 sm:grid-cols-2 lg:grid-cols-4" aria-label="Plan costing">
        <Labelled label="Plan">
          <SelectInput name="plan_id" defaultValue={one(sp.plan_id)}>
            <option value="">Ad hoc (enter a price)</option>
            {plans?.items.map((p) => (
              <option key={p.id} value={p.id}>
                {p.name} ({p.meals_per_week} meals)
              </option>
            ))}
          </SelectInput>
        </Labelled>
        <Labelled label="Policy">
          <SelectInput name="policy_id" defaultValue={one(sp.policy_id)}>
            <option value="">Approved policy</option>
            {policies?.items.map((p) => (
              <option key={p.id} value={p.id}>
                {p.name} ({p.is_test_scenario ? "test" : p.status})
              </option>
            ))}
          </SelectInput>
        </Labelled>
        <Labelled label="Meals per week">
          <TextInput name="meals" inputMode="numeric" defaultValue={one(sp.meals)} />
        </Labelled>
        <Labelled label="Price per meal (TT$)">
          <TextInput name="price" inputMode="decimal" defaultValue={one(sp.price)} />
        </Labelled>
        <Labelled label="Volume discount (%)">
          <TextInput name="discount" inputMode="decimal" defaultValue={one(sp.discount)} />
        </Labelled>
        <Labelled label="Portion factor (% of standard)">
          <TextInput name="factor" inputMode="decimal" defaultValue={one(sp.factor) || "100"} />
        </Labelled>
        <Labelled label="Delivery fee charged / week (TT$)">
          <TextInput name="fee" inputMode="decimal" defaultValue={one(sp.fee)} />
        </Labelled>
        <Labelled label="Drops per week">
          <TextInput name="drops" inputMode="numeric" defaultValue={one(sp.drops) || "1"} />
        </Labelled>
        <Labelled label="Delivery cost per drop (TT$)">
          <TextInput name="drop_cost" inputMode="decimal" defaultValue={one(sp.drop_cost)} />
        </Labelled>
        <Labelled label="Box, liner, ice per drop (TT$)">
          <TextInput name="box_cost" inputMode="decimal" defaultValue={one(sp.box_cost)} />
        </Labelled>
        <Labelled label="Packaging per meal (TT$)">
          <TextInput name="packaging" inputMode="decimal" defaultValue={one(sp.packaging)} />
        </Labelled>
        <fieldset className="grid gap-1 sm:col-span-2 lg:col-span-4">
          <legend className="type-label">Menu mix (recipes with a complete evaluated cost)</legend>
          {recipes.length ? (
            <div className="flex flex-wrap gap-x-5 gap-y-1">
              {recipes.map((r) => (
                <label key={r.recipe_id} className="type-body-sm flex items-center gap-2">
                  <input type="checkbox" name="recipe" value={r.recipe_id} defaultChecked={chosen.includes(r.recipe_id)} className="size-4" /> {r.recipe_name} ({tt(r.per_serving_minor)})
                </label>
              ))}
            </div>
          ) : (
            <p className="type-body-sm text-muted">No recipe has a complete cost yet.</p>
          )}
        </fieldset>
        <div>
          <button type="submit" className="type-body-sm min-h-11 rounded-md border border-foreground px-4 font-semibold hover:bg-foreground hover:text-surface">
            Calculate
          </button>
        </div>
      </form>
      {error ? <p className="type-body-sm mt-4 text-error">{error}</p> : null}
      {result && mix?.weeks ? (
        <div className="mt-6" data-testid="plan-result">
          <p className="type-body-sm mb-3">
            {result.plan_name}: {result.billing_note} {result.price_source}
          </p>
          <DataTable head={["Scenario", "Net sales", "Food", "Packaging", "Delivery + box", "Payment fees", "Contribution", "Margin", "Food + packaging of meal revenue"]} label="Weekly plan economics" minWidth="64rem">
            {mix.weeks.map((w) => (
              <tr key={w.scenario} className="type-body-sm type-figures border-b border-border last:border-0">
                <td className="p-3 font-semibold">{humanize(w.scenario)}</td>
                <td className="p-3">{tt(w.net_sales_minor)}</td>
                <td className="p-3">{tt(w.food_minor)}</td>
                <td className="p-3">{tt(w.packaging_minor)}</td>
                <td className="p-3">{w.delivery_minor === null && w.box_minor === null ? "Missing" : tt((w.delivery_minor ?? 0) + (w.box_minor ?? 0))}</td>
                <td className="p-3">{tt(w.payment_fees_minor)}</td>
                <td className="p-3 font-semibold">{tt(w.contribution_minor)}</td>
                <td className="p-3">{pct(w.contribution_bps)}</td>
                <td className="p-3">{pct(w.food_packaging_of_meal_revenue_bps)}</td>
              </tr>
            ))}
          </DataTable>
          <p className="type-body-sm mt-3">
            Charges in a four-week month {tt(mix.four_billing_week_month_minor)}; in a five-week month {tt(mix.five_billing_week_month_minor)}.
          </p>
          {mix.missing?.length ? <p className="type-body-sm mt-2 border-l-2 border-warning pl-3">Missing (not treated as zero, so contribution is an upper bound): {mix.missing.join(", ")}.</p> : null}
          <ul className="type-caption mt-2 list-disc pl-5 text-muted">
            {[...(mix.notes ?? []), ...(result.assumptions ?? []), ...(result.excluded ?? []), result.policy_note ?? ""].filter(Boolean).map((n) => (
              <li key={n}>{n}</li>
            ))}
          </ul>
        </div>
      ) : !chosen.length ? (
        <div className="mt-6">
          <EmptyState>Choose a plan or a price, and the recipes in the menu mix.</EmptyState>
        </div>
      ) : null}
    </>
  );
}
