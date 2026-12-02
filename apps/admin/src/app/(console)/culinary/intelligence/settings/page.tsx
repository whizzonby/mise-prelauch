import { Tag } from "@mise/ui";
import type { Metadata } from "next";
import { notFound } from "next/navigation";

import { EmptyState, PageHeader, StatusTag } from "@/components/admin-ui";
import { DataTable, Labelled, Panel, SelectInput, TextInput } from "@/components/commerce-ui";
import { KForm } from "@/components/kitchen-form";
import { Section } from "@/components/mi-ui";
import { formatDateTime, humanize } from "@/lib/format";
import { api, can, requireAdmin } from "@/lib/session";

import { approveCategory, approvePolicy, archivePolicy, createCategory, createPolicy, recordEstimate, reviewEstimate, saveSettings } from "../../../ci-actions";
import { BASE, pct, SubNav, tt } from "../ui";

export const metadata: Metadata = { title: "Policies and prices" };

const soft = <T,>(p: Promise<T>) => p.catch(() => null);

/**
 * Commercial configuration (brief §8, §11, §13, §22). Nothing here is
 * approved by default: test scenarios (such as the cost plan workbook's 42%
 * target) can never become the production policy, and every approval is a
 * second person's.
 */
export default async function SettingsPage() {
  const { token, admin } = await requireAdmin();
  if (!can(admin, "recipe_commercial.read")) notFound();
  const manage = can(admin, "recipe_commercial.manage");
  const approve = can(admin, "recipe_commercial.approve");
  const [policies, categories, estimates, settings, impacts, ingredients, units] = await Promise.all([
    api.ci.policies(token),
    api.ci.categories(token),
    can(admin, "recipe_costing.read") ? soft(api.ci.estimates(token)) : null,
    api.ci.settings(token),
    can(admin, "recipe_costing.read") ? soft(api.ci.priceImpacts(token)) : null,
    can(admin, "market_prices.manage") && can(admin, "ingredients.read") ? soft(api.kitchen.ingredients(token, { page_size: 200 })) : null,
    can(admin, "market_prices.manage") ? soft(api.kitchen.units(token)) : null,
  ]);
  return (
    <>
      <PageHeader
        title="Policies and prices"
        description="Pricing policies, subscription category criteria, market price estimates and price-change monitoring. Figures left blank are reported as missing costs, never as zero."
      />
      <SubNav current={`${BASE}/settings`} can={{ read: can(admin, "recipe_intel.read"), submit: can(admin, "recipe_intel.submit"), commercial: true }} />

      <Section title="Pricing policies" note="Only one approved policy is in force. Test scenarios are for analysis and cannot be approved.">
        {policies.items.length ? (
          <DataTable head={["Policy", "Status", "Food + packaging target", "Packaging", "Labour", "Payment fee", "Waste", "Retail discount", ""]} label="Pricing policies" minWidth="64rem">
            {policies.items.map((p) => (
              <tr key={p.id} className="type-body-sm border-b border-border align-top last:border-0">
                <td className="p-3 font-semibold">
                  {p.name}
                  {p.is_test_scenario ? <Tag tone="warning">Test scenario</Tag> : null}
                  {p.description ? <span className="type-caption block font-normal text-muted">{p.description}</span> : null}
                </td>
                <td className="p-3">
                  <StatusTag status={p.status ?? "draft"} />
                  {p.approval_ref ? <span className="type-caption block text-muted">{p.approval_ref}</span> : null}
                </td>
                <td className="type-figures p-3">{pct(p.target_food_packaging_bps)}</td>
                <td className="type-figures p-3">{tt(p.packaging_minor)}</td>
                <td className="type-figures p-3">{tt(p.labour_minor)}</td>
                <td className="type-figures p-3">{p.payment_fee_bps === null || p.payment_fee_bps === undefined ? "Missing" : pct(p.payment_fee_bps)}</td>
                <td className="type-figures p-3">{pct(p.waste_allowance_bps)}</td>
                <td className="type-figures p-3">{pct(p.retail_discount_bps)}</td>
                <td className="p-3">
                  <div className="grid gap-2">
                    {approve && p.status === "draft" && !p.is_test_scenario ? (
                      <KForm action={approvePolicy} submit="Approve" pending="…" label={`Approve ${p.name}`} variant="secondary">
                        <input type="hidden" name="id" value={p.id} />
                        <TextInput name="approval_ref" placeholder="Approval reference" required aria-label="Approval reference" />
                      </KForm>
                    ) : null}
                    {manage && p.status !== "archived" ? (
                      <KForm action={archivePolicy} submit="Archive" pending="…" label={`Archive ${p.name}`} variant="secondary" inline>
                        <input type="hidden" name="id" value={p.id} />
                      </KForm>
                    ) : null}
                  </div>
                </td>
              </tr>
            ))}
          </DataTable>
        ) : (
          <EmptyState>No pricing policy yet. Without an approved one, evaluations cost recipes but recommend no price.</EmptyState>
        )}
        {manage ? (
          <details className="mt-4 border border-border bg-surface p-5">
            <summary className="type-body-sm cursor-pointer font-semibold">Draft a pricing policy</summary>
            <div className="mt-4">
              <KForm action={createPolicy} submit="Save draft" pending="Saving…" label="New pricing policy" reset>
                <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
                  <Labelled label="Name">
                    <TextInput name="name" required maxLength={100} />
                  </Labelled>
                  <Labelled label="Kind">
                    <SelectInput name="is_test_scenario" defaultValue="false">
                      <option value="false">Policy (needs approval)</option>
                      <option value="true">Test scenario (analysis only)</option>
                    </SelectInput>
                  </Labelled>
                  <Labelled label="VAT">
                    <SelectInput name="vat_treatment" defaultValue="undecided">
                      <option value="undecided">Undecided</option>
                      <option value="excluded">Prices exclude VAT</option>
                      <option value="included">Prices include VAT</option>
                    </SelectInput>
                  </Labelled>
                  <Labelled label="VAT rate (%)">
                    <TextInput name="vat_pct" inputMode="decimal" />
                  </Labelled>
                  {[
                    ["target_food_packaging_pct", "Food + packaging target (%)"],
                    ["target_food_pct", "Food cost target (%)"],
                    ["min_contribution_pct", "Minimum contribution (%)"],
                    ["target_price", "Target selling price (TT$)"],
                    ["max_ingredient_cost", "Maximum ingredient cost (TT$)"],
                    ["packaging", "Packaging per portion (TT$)"],
                    ["labour", "Labour per portion (TT$)"],
                    ["consumables", "Consumables per portion (TT$)"],
                    ["delivery_allocation", "Delivery per portion (TT$)"],
                    ["payment_fee_pct", "Payment fee (%)"],
                    ["payment_fee_fixed", "Payment fee, fixed (TT$)"],
                    ["waste_pct", "Waste allowance (%)"],
                    ["retail_discount_pct", "Discount on retail estimates (%)"],
                    ["rounding", "Round prices to (TT$)"],
                  ].map(([name, label]) => (
                    <Labelled key={name} label={label!}>
                      <TextInput name={name} inputMode="decimal" />
                    </Labelled>
                  ))}
                </div>
                <Labelled label="Description">
                  <TextInput name="description" maxLength={2000} />
                </Labelled>
              </KForm>
            </div>
          </details>
        ) : null}
      </Section>

      <Section title="Subscription category criteria" note="Results per recipe: eligible, conditional, ineligible or insufficient data. Draft criteria are evaluated and labelled, but only approved ones are recommendations.">
        {categories.items.length ? (
          <DataTable head={["Category", "Status", "Criteria", ""]} label="Category criteria" minWidth="52rem">
            {categories.items.map((c) => (
              <tr key={c.id} className="type-body-sm border-b border-border align-top last:border-0">
                <td className="p-3 font-semibold">
                  {c.label}
                  <span className="type-caption block font-normal text-muted">
                    {c.key}
                    {c.plan_name ? ` · plan ${c.plan_name}` : ""}
                  </span>
                </td>
                <td className="p-3">
                  <StatusTag status={c.status ?? "draft"} />
                  {c.is_test_scenario ? <Tag tone="warning">Test</Tag> : null}
                </td>
                <td className="type-caption p-3">
                  {Object.entries(c.criteria ?? {})
                    .filter(([, v]) => v !== null && v !== undefined && v !== "" && !(Array.isArray(v) && !v.length) && v !== false)
                    .map(([k, v]) => `${humanize(k)}: ${Array.isArray(v) ? v.join(", ") : String(v)}`)
                    .join(" · ") || "No criteria"}
                </td>
                <td className="p-3">
                  {approve && c.status === "draft" && !c.is_test_scenario ? (
                    <KForm action={approveCategory} submit="Approve" pending="…" label={`Approve ${c.label}`} variant="secondary" inline>
                      <input type="hidden" name="id" value={c.id} />
                    </KForm>
                  ) : null}
                </td>
              </tr>
            ))}
          </DataTable>
        ) : (
          <EmptyState>No category criteria yet.</EmptyState>
        )}
        {manage ? (
          <details className="mt-4 border border-border bg-surface p-5">
            <summary className="type-body-sm cursor-pointer font-semibold">Draft category criteria</summary>
            <div className="mt-4">
              <KForm action={createCategory} submit="Save draft" pending="Saving…" label="New category criteria" reset>
                <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
                  <Labelled label="Key">
                    <TextInput name="key" required placeholder="school_lunch" />
                  </Labelled>
                  <Labelled label="Label">
                    <TextInput name="label" required placeholder="School lunch" />
                  </Labelled>
                  <Labelled label="Kind">
                    <SelectInput name="is_test_scenario" defaultValue="false">
                      <option value="false">Criteria (needs approval)</option>
                      <option value="true">Test scenario</option>
                    </SelectInput>
                  </Labelled>
                  <Labelled label="Max food cost per portion (TT$)">
                    <TextInput name="max_food_cost" inputMode="decimal" />
                  </Labelled>
                  <Labelled label="Max selling price (TT$)">
                    <TextInput name="max_price" inputMode="decimal" />
                  </Labelled>
                  <Labelled label="Min contribution (%)">
                    <TextInput name="min_contribution_pct" inputMode="decimal" />
                  </Labelled>
                  <Labelled label="Portion factor (% of standard)">
                    <TextInput name="portion_factor_pct" inputMode="decimal" />
                  </Labelled>
                  <Labelled label="Required diet (comma-separated)" hint="vegan, vegetarian, gluten-free…">
                    <TextInput name="required_diet" />
                  </Labelled>
                  <Labelled label="Excluded allergens" hint="peanuts, tree-nuts…">
                    <TextInput name="excluded_allergens" />
                  </Labelled>
                  <Labelled label="Max kitchen prep (minutes)">
                    <TextInput name="max_prep_minutes" inputMode="numeric" />
                  </Labelled>
                  <Labelled label="Max ingredient lines">
                    <TextInput name="max_lines" inputMode="numeric" />
                  </Labelled>
                  <Labelled label="Min batch servings">
                    <TextInput name="min_batch" inputMode="numeric" />
                  </Labelled>
                  <Labelled label="Needs verified nutrition">
                    <SelectInput name="requires_verified_nutrition" defaultValue="false">
                      <option value="false">No</option>
                      <option value="true">Yes</option>
                    </SelectInput>
                  </Labelled>
                  <Labelled label="Every ingredient priced">
                    <SelectInput name="requires_priced" defaultValue="false">
                      <option value="false">No</option>
                      <option value="true">Yes</option>
                    </SelectInput>
                  </Labelled>
                  <Labelled label="Packaging requirement">
                    <TextInput name="packaging_requirement" />
                  </Labelled>
                  <Labelled label="Delivery requirement">
                    <TextInput name="delivery_requirement" />
                  </Labelled>
                </div>
              </KForm>
            </div>
          </details>
        ) : null}
      </Section>

      {estimates ? (
        <Section title="Market price estimates" note="Indicative prices, kept apart from supplier quotes and purchases. Unverified until reviewed; an AI suggestion is never approved automatically.">
          {estimates.items.length ? (
            <DataTable head={["Ingredient", "Price", "Source", "Observed", "Status", ""]} label="Market price estimates" minWidth="56rem">
              {estimates.items.slice(0, 100).map((e) => (
                <tr key={e.id} className="type-body-sm border-b border-border align-top last:border-0">
                  <td className="p-3">{e.ingredient_name}</td>
                  <td className="type-figures p-3">
                    {tt(e.amount_minor)} / {e.per_quantity} {e.unit}
                    {e.retail ? <span className="type-caption block text-muted">retail</span> : null}
                  </td>
                  <td className="type-caption p-3">
                    {e.source}
                    {e.origin !== "staff" ? ` (${humanize(e.origin ?? "")})` : ""}
                  </td>
                  <td className="p-3">{e.observed_on}</td>
                  <td className="p-3">
                    <StatusTag status={e.status ?? ""} />
                  </td>
                  <td className="p-3">
                    {can(admin, "market_prices.approve") && e.status !== "approved" && e.status !== "rejected" ? (
                      <KForm action={reviewEstimate} submit="Approve" pending="…" label={`Review ${e.ingredient_name}`} variant="secondary" inline secondary={{ name: "status", value: "rejected", label: "Reject" }}>
                        <input type="hidden" name="id" value={e.id} />
                        <input type="hidden" name="status" value="approved" />
                      </KForm>
                    ) : null}
                  </td>
                </tr>
              ))}
            </DataTable>
          ) : (
            <EmptyState>No estimates recorded.</EmptyState>
          )}
          {ingredients && units ? (
            <details className="mt-4 border border-border bg-surface p-5">
              <summary className="type-body-sm cursor-pointer font-semibold">Record a market price</summary>
              <div className="mt-4">
                <KForm action={recordEstimate} submit="Record" pending="Saving…" label="New market price" reset>
                  <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
                    <Labelled label="Ingredient">
                      <SelectInput name="ingredient_id" required defaultValue="">
                        <option value="" disabled>
                          Choose…
                        </option>
                        {ingredients.items.map((i) => (
                          <option key={i.id} value={i.id}>
                            {i.name}
                          </option>
                        ))}
                      </SelectInput>
                    </Labelled>
                    <Labelled label="Price (TT$)">
                      <TextInput name="price" inputMode="decimal" required />
                    </Labelled>
                    <Labelled label="For quantity">
                      <TextInput name="per_quantity" defaultValue="1" />
                    </Labelled>
                    <Labelled label="Unit">
                      <SelectInput name="unit" defaultValue="kg">
                        {units.items.map((u) => (
                          <option key={u.code} value={u.code}>
                            {u.name}
                          </option>
                        ))}
                      </SelectInput>
                    </Labelled>
                    <Labelled label="Where it was seen">
                      <TextInput name="source" required placeholder="Port of Spain Central Market" />
                    </Labelled>
                    <Labelled label="Reference (URL, survey, photo id)">
                      <TextInput name="source_reference" />
                    </Labelled>
                    <Labelled label="Observed on">
                      <TextInput type="date" name="observed_on" required />
                    </Labelled>
                    <Labelled label="Expires on (optional)">
                      <TextInput type="date" name="expires_on" />
                    </Labelled>
                    <Labelled label="Shelf price">
                      <SelectInput name="retail" defaultValue="true">
                        <option value="true">Retail (before purchasing discounts)</option>
                        <option value="false">Wholesale / already discounted</option>
                      </SelectInput>
                    </Labelled>
                  </div>
                </KForm>
              </div>
            </details>
          ) : null}
        </Section>
      ) : null}

      {impacts ? (
        <Section title="Price-change monitoring" note="When a recorded price changes, draft assessments of every affected recipe and kit are recalculated; history is kept and no customer price is changed.">
          {impacts.items.length ? (
            <DataTable head={["When", "Ingredient", "Recipe or kit", "Cost per serving", "Contribution", "Alert"]} label="Price-change assessments" minWidth="52rem">
              {impacts.items.slice(0, 50).map((p) => (
                <tr key={p.id} className="type-body-sm border-b border-border last:border-0">
                  <td className="type-caption p-3">{formatDateTime(p.created_at ?? "")}</td>
                  <td className="p-3">
                    {p.ingredient_name}
                    <span className="type-caption block text-muted">{humanize(p.trigger_kind ?? "")}</span>
                  </td>
                  <td className="p-3">{p.recipe_name ?? p.kit_name}</td>
                  <td className="type-figures p-3">
                    {tt(p.old_per_serving_minor)} → {tt(p.new_per_serving_minor)}
                  </td>
                  <td className="type-figures p-3">
                    {pct(p.old_contribution_bps)} → {pct(p.new_contribution_bps)}
                  </td>
                  <td className="p-3">{p.threshold_exceeded ? <Tag tone="warning">{p.alerted ? "Alerted" : "Over threshold"}</Tag> : "—"}</td>
                </tr>
              ))}
            </DataTable>
          ) : (
            <EmptyState>No price changes assessed yet.</EmptyState>
          )}
        </Section>
      ) : null}

      <Section title="Monitoring and documents">
        <Panel>
          {approve ? (
            <KForm action={saveSettings} submit="Save settings" pending="Saving…" label="Culinary intelligence settings">
              <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
                <Labelled label="Alert when cost per serving rises by (%)">
                  <TextInput name="cost_increase_pct" inputMode="decimal" defaultValue={String(settings.cost_increase_alert_bps / 100)} />
                </Labelled>
                <Labelled label="Alert when margin falls by (points)">
                  <TextInput name="margin_drop_pts" inputMode="decimal" defaultValue={String(settings.margin_drop_alert_bps / 100)} />
                </Labelled>
                <Labelled label="Use receipts up to (days old)">
                  <TextInput name="receipt_max_age_days" inputMode="numeric" defaultValue={String(settings.receipt_max_age_days)} />
                </Labelled>
                <Labelled label="Use estimates up to (days old)">
                  <TextInput name="estimate_max_age_days" inputMode="numeric" defaultValue={String(settings.estimate_max_age_days)} />
                </Labelled>
                <Labelled label="Keep original documents (days)">
                  <TextInput name="document_retention_days" inputMode="numeric" defaultValue={String(settings.document_retention_days)} />
                </Labelled>
                <Labelled label="AI review">
                  <SelectInput name="ai_review_enabled" defaultValue={String(settings.ai_review_enabled)}>
                    <option value="true">On (when AI is available)</option>
                    <option value="false">Off</option>
                  </SelectInput>
                </Labelled>
              </div>
            </KForm>
          ) : (
            <p className="type-body-sm">
              Alerts at +{settings.cost_increase_alert_bps / 100}% cost or −{settings.margin_drop_alert_bps / 100} margin points; documents kept {settings.document_retention_days} days.
            </p>
          )}
        </Panel>
      </Section>
    </>
  );
}
