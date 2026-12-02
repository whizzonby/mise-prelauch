import { ApiError } from "@mise/api-client";
import { Tag } from "@mise/ui";
import type { Metadata } from "next";
import Link from "next/link";
import { notFound } from "next/navigation";

import { PageHeader, StatusTag, Timeline } from "@/components/admin-ui";
import { DataTable, Labelled, Panel, SelectInput, TextArea, TextInput } from "@/components/commerce-ui";
import { KForm } from "@/components/kitchen-form";
import { Section } from "@/components/mi-ui";
import { formatDateTime, humanize } from "@/lib/format";
import { api, can, requireAdmin } from "@/lib/session";

import { confirmMatch, decide, evaluateRecipe, releaseDocument, saveScenario } from "../../../ci-actions";
import { BASE, type Commercial, type Costing, DriverBars, FindingList, FitTag, pct, Stat, SubNav, tt } from "../ui";

export const metadata: Metadata = { title: "Recipe evaluation" };

type Search = { view?: string; sim_price?: string; sim_ingredient?: string; sim_ingredient_price?: string; sim_unit?: string; sim_yield?: string; sim_portion?: string; sim_waste?: string; sim_side?: string; sim_packaging?: string; sim_delivery?: string; sim_labour?: string; sim_discount?: string; sim_target?: string; policy?: string };

const toCents = (v?: string) => (v && v.trim() !== "" && Number.isFinite(Number(v)) ? Math.round(Number(v) * 100) : undefined);
const toBps = (v?: string) => (v && v.trim() !== "" && Number.isFinite(Number(v)) ? Math.round(Number(v) * 100) : undefined);

/** One evaluation (brief §20). Sections are filtered by the API for the caller's permissions. */
export default async function EvaluationPage({ params, searchParams }: { params: Promise<{ id: string }>; searchParams: Promise<Search> }) {
  const { token, admin } = await requireAdmin();
  const { id } = await params;
  const sp = await searchParams;
  const read = can(admin, "recipe_intel.read");
  const mine = sp.view === "mine" || !read;
  let e;
  try {
    e = mine ? await api.ci.myEvaluation(token, id) : await api.ci.evaluation(token, id);
  } catch (err) {
    if (err instanceof ApiError && (err.status === 404 || err.status === 403)) notFound();
    throw err;
  }
  const a = e.assessment;
  const costing = (a?.costing ?? null) as unknown as Costing | null;
  const commercial = (a?.commercial ?? null) as unknown as Commercial | null;
  const canCommercial = can(admin, "recipe_commercial.read") && !mine;
  const v = e.recipe_version as unknown as { reviews?: { stage: string; decision: string; notes: string; reviewer_name: string; created_at: string; invalidated_at: string | null }[] } | null;

  // The simulator: hypothetical assumptions from the URL, recalculated by the API's engine.
  let sim: Awaited<ReturnType<typeof api.ci.simulate>> | null = null;
  const overrides = {
    selling_price_minor: toCents(sp.sim_price),
    yield_servings: sp.sim_yield ? Number(sp.sim_yield) : undefined,
    serving_size_factor_bps: toBps(sp.sim_portion),
    waste_allowance_bps: toBps(sp.sim_waste),
    side_dish_cost_minor: toCents(sp.sim_side),
    packaging_minor: toCents(sp.sim_packaging),
    delivery_allocation_minor: toCents(sp.sim_delivery),
    labour_minor: toCents(sp.sim_labour),
    supplier_discount_bps: toBps(sp.sim_discount),
    target_contribution_bps: toBps(sp.sim_target),
    ingredient_prices:
      sp.sim_ingredient && toCents(sp.sim_ingredient_price) !== undefined
        ? { [sp.sim_ingredient]: { amount_minor: toCents(sp.sim_ingredient_price)!, per_quantity: "1", unit: sp.sim_unit || "kg" } }
        : undefined,
  };
  const simulating = canCommercial && Object.values(overrides).some((x) => x !== undefined);
  let simError = "";
  if (canCommercial && (simulating || sp.policy)) {
    try {
      sim = await api.ci.simulate(token, { recipe_id: e.recipe_id, policy_id: sp.policy ?? "", overrides });
    } catch (err) {
      simError = err instanceof ApiError ? err.message : "The simulation could not run.";
    }
  }
  const policies = canCommercial ? await api.ci.policies(token).catch(() => null) : null;
  const ingredients = costing?.lines.filter((l) => l.key) ?? [];

  return (
    <>
      <PageHeader
        title={e.recipe_name}
        back={{ href: BASE, label: read ? "Review queue" : "My recipes" }}
        description={
          <>
            {e.recipe_code} · version {e.version} <StatusTag status={e.version_status} /> · chef {e.chef_name || "not set"} · evaluated {e.completed_at ? formatDateTime(e.completed_at) : "—"}.{" "}
            <Link className="underline underline-offset-4" href={`/recipes/${e.recipe_id}`}>
              Open the recipe
            </Link>
          </>
        }
        actions={
          <KForm action={evaluateRecipe} submit="Re-evaluate" pending="Evaluating…" label="Re-evaluate" variant="secondary" inline>
            <input type="hidden" name="recipe_id" value={e.recipe_id} />
            <input type="hidden" name="force" value="true" />
            {mine ? <input type="hidden" name="mine" value="true" /> : null}
          </KForm>
        }
      />
      <SubNav current="" can={{ read, submit: can(admin, "recipe_intel.submit"), commercial: can(admin, "recipe_commercial.read") }} />

      <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-5">
        <Stat label="Blocking findings" value={a?.findings.blocker ?? 0} note={`${a?.findings.warning ?? 0} warnings · ${a?.findings.info ?? 0} notes`} />
        {costing ? <Stat label="Cost per serving" value={tt(costing.per_serving_minor)} note={costing.complete ? "Complete" : "Incomplete: see missing information"} /> : null}
        {costing ? <Stat label="Batch cost" value={tt(costing.batch_minor)} note={costing.yield_servings ? `${costing.yield_servings} servings` : "Servings not stated"} /> : null}
        {commercial ? <Stat label="Estimated price" value={tt(commercial.selling_price_minor)} note={humanize(commercial.selling_price_source || "none")} /> : null}
        {commercial ? (
          <Stat label="Contribution margin" value={pct(commercial.contribution_bps)} note={commercial.contribution_is_upper_bound ? "Upper bound: some costs are missing" : "Of net sales; not profit"} />
        ) : null}
      </div>
      {a?.policy_note ? <p className="type-body-sm mt-3 border-l-2 border-warning pl-3">{a.policy_note}</p> : null}
      {a?.withheld?.length ? <p className="type-caption mt-2 text-muted">Not shown for your role: {a.withheld.map(humanize).join(", ")}.</p> : null}

      <Section title="Missing information" note="What stops a complete, reliable evaluation. Nothing missing is treated as zero.">
        {a?.missing_information.length ? (
          <ul className="type-body-sm list-disc pl-5">
            {a.missing_information.map((m) => (
              <li key={m}>{m}</li>
            ))}
          </ul>
        ) : (
          <p className="type-body-sm text-muted">Nothing missing.</p>
        )}
      </Section>

      <Section title="Validation findings" note="Rules (deterministic) and AI observations are labelled. The submission itself is never corrected: the chef answers or submits a corrected version.">
        <FindingList findings={e.findings} canRespond={can(admin, "recipe_intel.submit")} canResolve={can(admin, "recipes.review") && !mine} />
      </Section>

      {e.source ? (
        <Section title="Original submission" note={`From ${e.source.batch_code}${e.source.document ? `: ${e.source.document.original_name}` : " (pasted text)"}. Kept as submitted.`}>
          <div className="grid gap-5 lg:grid-cols-2">
            <Panel title="As written">
              <pre className="type-caption max-h-[28rem] overflow-auto whitespace-pre-wrap" data-testid="source-text">
                {e.source.source_text}
              </pre>
              {e.source.document ? (
                <div className="mt-3">
                  <p className="type-caption text-muted">
                    {humanize(e.source.document.status)}: {e.source.document.scan_result}
                  </p>
                  {e.source.document.can_download ? (
                    <a className="type-body-sm font-semibold underline underline-offset-4" href={`${BASE}/documents/${e.source.document.id}`}>
                      Download the original
                    </a>
                  ) : can(admin, "recipe_documents.release") && e.source.document.status === "quarantined" ? (
                    <KForm action={releaseDocument} submit="Release for download" pending="Releasing…" label="Release document" variant="secondary">
                      <input type="hidden" name="id" value={e.source.document.id} />
                      <Labelled label="Why it is safe">
                        <TextInput name="reason" required maxLength={300} />
                      </Labelled>
                    </KForm>
                  ) : null}
                </div>
              ) : null}
            </Panel>
            <Panel title="Ingredient matching" note="Deterministic first (names, aliases, regional names); weaker matches wait for a person. No ingredient is created automatically.">
              <DataTable head={["Written", "Catalogue", "How", "Status"]} label="Ingredient matches" minWidth="30rem">
                {e.source.matches.map((m) => (
                  <tr key={m.line_index} className="type-body-sm border-b border-border align-top last:border-0">
                    <td className="p-2">{m.raw_name}</td>
                    <td className="p-2">{m.ingredient_name ?? <span className="text-muted">None</span>}</td>
                    <td className="p-2">{humanize(m.method)}</td>
                    <td className="p-2">
                      <Tag tone={m.status === "matched" || m.status === "confirmed" ? "success" : m.status === "needs_confirmation" ? "warning" : "neutral"}>{humanize(m.status)}</Tag>
                      {m.status === "needs_confirmation" && m.candidates[0]?.ingredient_id && can(admin, "recipe_intel.submit") ? (
                        <KForm action={confirmMatch} submit={`Use ${m.candidates[0].name}`} pending="Saving…" label={`Confirm ${m.raw_name}`} variant="secondary" inline>
                          <input type="hidden" name="item_id" value={e.source!.item_id} />
                          <input type="hidden" name="line_index" value={m.line_index} />
                          <input type="hidden" name="ingredient_id" value={m.candidates[0].ingredient_id} />
                        </KForm>
                      ) : null}
                    </td>
                  </tr>
                ))}
              </DataTable>
            </Panel>
          </div>
        </Section>
      ) : null}

      {costing ? (
        <Section title="Ingredient prices and cost" note="Each line's price source, supplier and the factors applied. Trim yield and the waste allowance never both apply to a line; a discount never applies to a price already net of discount.">
          <DataTable head={["Ingredient", "Quantity", "Price source", "Price", "Factors", "Cost", "Status"]} label="Ingredient price table" minWidth="60rem">
            {[...costing.lines, ...costing.sub_recipes].map((l) => (
              <tr key={l.key + l.name} className="type-body-sm border-b border-border align-top last:border-0">
                <td className="p-3">
                  {l.name}
                  {l.kind !== "ingredient" ? <span className="type-caption block text-muted">{humanize(l.kind)}</span> : null}
                </td>
                <td className="type-figures p-3">
                  {l.net_quantity ?? "—"} {l.unit}
                  {l.purchase_quantity && l.purchase_quantity !== l.net_quantity ? <span className="type-caption block text-muted">buy {l.purchase_quantity}</span> : null}
                </td>
                <td className="p-3">
                  {l.price ? (
                    <>
                      {humanize(l.price.source)}
                      {l.price.supplier ? <span className="block">{l.price.supplier}</span> : null}
                      <span className="type-caption block text-muted">{l.price.verified ? "verified" : "unverified"}{l.price.expired ? " · expired" : ""}</span>
                    </>
                  ) : (
                    <span className="text-error">No price</span>
                  )}
                </td>
                <td className="type-figures p-3">{l.price ? `${tt(l.price.amount_minor)} / ${l.price.per_quantity} ${l.price.unit}` : "—"}</td>
                <td className="type-caption p-3">{l.factors.length ? l.factors.join(", ") : "—"}</td>
                <td className="type-figures p-3 font-semibold">{tt(l.cost_minor)}</td>
                <td className="p-3">
                  <Tag tone={l.status === "ok" ? "success" : "warning"}>{humanize(l.status)}</Tag>
                  {l.note ? <span className="type-caption block text-muted">{l.note}</span> : null}
                </td>
              </tr>
            ))}
          </DataTable>
          <div className="mt-5 grid gap-5 lg:grid-cols-2">
            <Panel title="Cost breakdown" note="Largest cost drivers, share of the batch cost.">
              <DriverBars drivers={costing.drivers} />
            </Panel>
            <Panel title="Price reliability">
              <p className="type-body-sm">{(a?.price_reliability as { summary?: string } | null)?.summary ?? "—"}</p>
            </Panel>
          </div>
        </Section>
      ) : null}

      {commercial ? (
        <Section title="Price and contribution" note={`${commercial.policy_name} (${commercial.is_test_scenario ? "test scenario" : humanize(commercial.policy_status)}). ${commercial.definitions[2] ?? ""}`}>
          <div className="grid gap-5 lg:grid-cols-2">
            <Panel title="Selling-price options">
              <DataTable head={["Basis", "Exact", "Rounded"]} label="Price recommendations" minWidth="26rem">
                {commercial.recommendations.map((r) => (
                  <tr key={r.basis} className="type-body-sm border-b border-border last:border-0">
                    <td className="p-2">
                      {r.label}
                      <span className="type-caption block text-muted">{r.note}</span>
                    </td>
                    <td className="type-figures p-2">{tt(r.exact_minor)}</td>
                    <td className="type-figures p-2 font-semibold">{tt(r.rounded_minor)}</td>
                  </tr>
                ))}
              </DataTable>
            </Panel>
            <Panel title="Per portion" note={commercial.coverage_complete ? "Every direct cost is configured." : `Missing: ${commercial.missing.join(", ")}.`}>
              <DataTable head={["Component", "Amount", ""]} label="Contribution components" minWidth="26rem">
                <tr className="type-body-sm border-b border-border">
                  <td className="p-2 font-semibold">Net sales (excl. VAT)</td>
                  <td className="type-figures p-2 font-semibold">{tt(commercial.net_sales_minor)}</td>
                  <td />
                </tr>
                {commercial.components.map((c) => (
                  <tr key={c.key} className="type-body-sm border-b border-border last:border-0">
                    <td className="p-2">{c.label}</td>
                    <td className="type-figures p-2">{c.status === "included" ? tt(c.amount_minor) : "—"}</td>
                    <td className="p-2">
                      <Tag tone={c.status === "included" ? "success" : c.status === "missing" ? "error" : "neutral"}>{humanize(c.status)}</Tag>
                    </td>
                  </tr>
                ))}
                <tr className="type-body-sm">
                  <td className="p-2 font-semibold">Contribution</td>
                  <td className="type-figures p-2 font-semibold">{tt(commercial.contribution_minor)}</td>
                  <td className="type-caption p-2">{pct(commercial.contribution_bps)} of net sales</td>
                </tr>
              </DataTable>
              <p className="type-caption mt-2 text-muted">{commercial.operating_result_note}</p>
            </Panel>
          </div>
          {commercial.checks.length ? (
            <ul className="type-body-sm mt-4 grid gap-1">
              {commercial.checks.map((c) => (
                <li key={c.key}>
                  <Tag tone={c.result === "pass" ? "success" : c.result === "fail" ? "error" : "warning"}>{humanize(c.result)}</Tag> {c.label}: {c.detail}
                </li>
              ))}
            </ul>
          ) : null}
        </Section>
      ) : null}

      {canCommercial ? (
        <Section title="Pricing and portion simulator" note="Hypothetical: change any assumption and the same costing engine recalculates. Recorded prices and the recipe are never changed.">
          <form method="get" className="grid gap-4 border border-border bg-surface p-5 sm:grid-cols-2 lg:grid-cols-4" aria-label="Simulator">
            <Labelled label="Policy">
              <SelectInput name="policy" defaultValue={sp.policy ?? ""}>
                <option value="">Approved policy</option>
                {policies?.items.map((p) => (
                  <option key={p.id} value={p.id}>
                    {p.name} ({p.is_test_scenario ? "test" : p.status})
                  </option>
                ))}
              </SelectInput>
            </Labelled>
            <Labelled label="Selling price (TT$)">
              <TextInput name="sim_price" inputMode="decimal" defaultValue={sp.sim_price} />
            </Labelled>
            <Labelled label="Servings per batch">
              <TextInput name="sim_yield" inputMode="numeric" defaultValue={sp.sim_yield} />
            </Labelled>
            <Labelled label="Portion size (% of current)">
              <TextInput name="sim_portion" inputMode="decimal" defaultValue={sp.sim_portion} placeholder="100" />
            </Labelled>
            <Labelled label="Supplier discount (%)">
              <TextInput name="sim_discount" inputMode="decimal" defaultValue={sp.sim_discount} />
            </Labelled>
            <Labelled label="Waste allowance (%)">
              <TextInput name="sim_waste" inputMode="decimal" defaultValue={sp.sim_waste} />
            </Labelled>
            <Labelled label="Side dish (TT$ / portion)">
              <TextInput name="sim_side" inputMode="decimal" defaultValue={sp.sim_side} />
            </Labelled>
            <Labelled label="Packaging (TT$ / portion)">
              <TextInput name="sim_packaging" inputMode="decimal" defaultValue={sp.sim_packaging} />
            </Labelled>
            <Labelled label="Delivery (TT$ / portion)">
              <TextInput name="sim_delivery" inputMode="decimal" defaultValue={sp.sim_delivery} />
            </Labelled>
            <Labelled label="Labour (TT$ / portion)">
              <TextInput name="sim_labour" inputMode="decimal" defaultValue={sp.sim_labour} />
            </Labelled>
            <Labelled label="Target contribution (%)">
              <TextInput name="sim_target" inputMode="decimal" defaultValue={sp.sim_target} />
            </Labelled>
            <Labelled label="Ingredient price">
              <SelectInput name="sim_ingredient" defaultValue={sp.sim_ingredient ?? ""}>
                <option value="">—</option>
                {ingredients.map((l) => (
                  <option key={l.key} value={l.key}>
                    {l.name}
                  </option>
                ))}
              </SelectInput>
            </Labelled>
            <Labelled label="New price (TT$)">
              <TextInput name="sim_ingredient_price" inputMode="decimal" defaultValue={sp.sim_ingredient_price} />
            </Labelled>
            <Labelled label="Per unit">
              <TextInput name="sim_unit" defaultValue={sp.sim_unit ?? "kg"} />
            </Labelled>
            <div className="flex items-end">
              <button type="submit" className="type-body-sm min-h-11 rounded-md border border-foreground px-4 font-semibold hover:bg-foreground hover:text-surface">
                Recalculate
              </button>
            </div>
          </form>
          {simError ? <p className="type-body-sm mt-3 text-error">{simError}</p> : null}
          {sim ? (
            <div className="mt-4" data-testid="simulation">
              <DataTable head={["", "Recorded data", "Scenario (hypothetical)", "Change"]} label="Simulation" minWidth="40rem">
                {[
                  ["Cost per serving", sim.baseline.per_serving_minor, sim.scenario.per_serving_minor, sim.changes.per_serving_minor],
                  ["Selling price", (sim.baseline.commercial as Commercial | null)?.selling_price_minor, (sim.scenario.commercial as Commercial | null)?.selling_price_minor, sim.changes.selling_price_minor],
                  ["Contribution", (sim.baseline.commercial as Commercial | null)?.contribution_minor, (sim.scenario.commercial as Commercial | null)?.contribution_minor, sim.changes.contribution_minor],
                ].map(([label, b, s, c]) => (
                  <tr key={String(label)} className="type-body-sm border-b border-border last:border-0">
                    <td className="p-3">{String(label)}</td>
                    <td className="type-figures p-3">{tt(b as number | null)}</td>
                    <td className="type-figures p-3 font-semibold">{tt(s as number | null)}</td>
                    <td className="type-figures p-3">{tt(c as number | null)}</td>
                  </tr>
                ))}
                <tr className="type-body-sm">
                  <td className="p-3">Contribution margin</td>
                  <td className="type-figures p-3">{pct((sim.baseline.commercial as Commercial | null)?.contribution_bps)}</td>
                  <td className="type-figures p-3 font-semibold">{pct((sim.scenario.commercial as Commercial | null)?.contribution_bps)}</td>
                  <td className="type-figures p-3">{sim.changes.contribution_bps !== undefined && sim.changes.contribution_bps !== null ? `${(sim.changes.contribution_bps / 100).toFixed(2)} pts` : "—"}</td>
                </tr>
              </DataTable>
              <p className="type-caption mt-2 text-muted">{sim.note}</p>
              {can(admin, "recipe_commercial.manage") ? (
                <div className="mt-3 max-w-md">
                  <KForm action={saveScenario} submit="Save scenario" pending="Saving…" label="Save scenario" variant="secondary">
                    <input type="hidden" name="recipe_id" value={e.recipe_id} />
                    <input type="hidden" name="policy_id" value={sp.policy ?? ""} />
                    <input type="hidden" name="overrides" value={JSON.stringify(overrides)} />
                    <Labelled label="Scenario name">
                      <TextInput name="name" required maxLength={100} />
                    </Labelled>
                  </KForm>
                </div>
              ) : null}
            </div>
          ) : null}
        </Section>
      ) : null}

      {a?.categories?.length ? (
        <Section title="Subscription suitability" note="Each category's own criteria; draft and test-scenario criteria are shown for analysis but are not recommendations. A category is never decided on ingredient cost alone.">
          <DataTable head={["Category", "Result", "Criteria", "Why"]} label="Subscription suitability matrix" minWidth="48rem">
            {a.categories.map((c) => (
              <tr key={c.key} className="type-body-sm border-b border-border align-top last:border-0" data-testid="category-fit">
                <td className="p-3 font-semibold">{c.label}</td>
                <td className="p-3">
                  <FitTag status={c.status ?? ""} />
                </td>
                <td className="p-3">{humanize(c.criteria_status ?? "")}</td>
                <td className="p-3">
                  {c.summary}
                  <ul className="type-caption mt-1 list-disc pl-4 text-muted">
                    {c.reasons?.map((r, i) => (
                      <li key={i}>
                        {humanize(r.outcome ?? "")}: {r.detail}
                      </li>
                    ))}
                  </ul>
                </td>
              </tr>
            ))}
          </DataTable>
        </Section>
      ) : null}

      {canCommercial ? (
        <Section title="AI commercial review" note={`Advisory. ${e.ai_note}`}>
          {e.ai_status === "completed" && e.ai_review ? (
            <AIReview review={e.ai_review as Record<string, string | string[]>} />
          ) : (
            <p className="type-body-sm border-l-2 border-border-strong pl-3 text-muted">
              {humanize(e.ai_status)}. The deterministic evaluation above is complete on its own.
            </p>
          )}
        </Section>
      ) : null}

      {a?.suggestions?.length ? (
        <Section title="Cost-saving opportunities" note="Suggestions only: none is applied. Ingredient changes need chef and nutrition review; nothing bypasses allergen or dietary controls.">
          <ul className="grid gap-2">
            {(a.suggestions as { kind: string; ingredient?: string; proposal: string; estimated_saving_per_batch_minor: number | null; required_reviews: string[]; culinary_implications?: string }[]).map((s, i) => (
              <li key={i} className="type-body-sm border border-border bg-surface p-3">
                <Tag tone="accent">{humanize(s.kind)}</Tag> {s.proposal}
                <span className="type-caption block text-muted">
                  Saving per batch: {tt(s.estimated_saving_per_batch_minor)} · review: {s.required_reviews.join(", ")}
                  {s.culinary_implications ? ` · ${s.culinary_implications}` : ""}
                </span>
              </li>
            ))}
          </ul>
        </Section>
      ) : null}

      <Section title="Commercial decision and approval history">
        <div className="grid gap-5 lg:grid-cols-2">
          <Panel title="History">
            <Timeline
              items={[
                ...(v?.reviews ?? []).map((r) => ({
                  at: r.created_at,
                  title: `${humanize(r.stage)}: ${humanize(r.decision)}${r.invalidated_at ? " (superseded by an edit)" : ""}`,
                  detail: `${r.reviewer_name}${r.notes ? `: ${r.notes}` : ""}`,
                })),
                ...e.decisions.map((d) => ({
                  at: d.created_at ?? "",
                  title: `Commercial: ${humanize(d.decision ?? "")}${d.categories?.length ? ` (${d.categories.join(", ")})` : ""}`,
                  detail: `${d.decided_by_name}: ${d.notes}`,
                })),
              ].sort((x, y) => x.at.localeCompare(y.at))}
              empty="No reviews or decisions yet."
            />
          </Panel>
          {can(admin, "recipe_commercial.approve") && !mine ? (
            <Panel title="Record a decision" note="Approving categories never publishes or reprices anything; returning sends the version back to the chef.">
              <KForm action={decide} submit="Record decision" pending="Saving…" label="Commercial decision" reset>
                <input type="hidden" name="id" value={e.id} />
                <Labelled label="Decision">
                  <SelectInput name="decision" defaultValue="hold">
                    <option value="approve_categories">Approve categories</option>
                    <option value="return_to_chef">Return to the chef for clarification</option>
                    <option value="reject">Reject</option>
                    <option value="hold">Hold</option>
                  </SelectInput>
                </Labelled>
                <fieldset className="grid gap-1">
                  <legend className="type-label">Categories (approved criteria, eligible or conditional)</legend>
                  {a?.categories
                    ?.filter((c) => c.criteria_status === "approved" && (c.status === "eligible" || c.status === "conditional"))
                    .map((c) => (
                      <label key={c.key} className="type-body-sm flex items-center gap-2">
                        <input type="checkbox" name="categories" value={c.key} className="size-4" /> {c.label}
                      </label>
                    ))}
                </fieldset>
                <Labelled label="Proposed price (TT$, optional)">
                  <TextInput name="proposed_price" inputMode="decimal" />
                </Labelled>
                <Labelled label="Notes">
                  <TextArea name="notes" rows={3} required maxLength={2000} />
                </Labelled>
              </KForm>
            </Panel>
          ) : null}
        </div>
      </Section>
    </>
  );
}

const REVIEW_SECTIONS: [string, string][] = [
  ["executive_summary", "Executive summary"],
  ["validation_findings", "Validation findings"],
  ["missing_information", "Missing information"],
  ["cost_breakdown", "Cost breakdown"],
  ["largest_cost_drivers", "Largest cost drivers"],
  ["supplier_price_reliability", "Supplier price reliability"],
  ["estimated_selling_price", "Estimated selling price"],
  ["estimated_contribution_margin", "Estimated contribution margin"],
  ["recommended_categories", "Recommended categories"],
  ["categories_requiring_review", "Categories requiring review"],
  ["cost_saving_opportunities", "Cost-saving opportunities"],
  ["production_concerns", "Production concerns"],
  ["required_approvals", "Required approvals"],
  ["supporting_evidence", "Supporting evidence"],
];

function AIReview({ review }: { review: Record<string, string | string[]> }) {
  return (
    <dl className="grid gap-3 border border-border bg-surface p-5">
      {REVIEW_SECTIONS.map(([k, label]) => {
        const v = review[k];
        if (!v || (Array.isArray(v) && !v.length)) return null;
        return (
          <div key={k}>
            <dt className="type-label">{label}</dt>
            <dd className="type-body-sm">
              {Array.isArray(v) ? (
                <ul className="list-disc pl-5">
                  {v.map((x, i) => (
                    <li key={i}>{x}</li>
                  ))}
                </ul>
              ) : (
                v
              )}
            </dd>
          </div>
        );
      })}
    </dl>
  );
}
