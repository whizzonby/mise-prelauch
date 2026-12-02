import type { Metadata } from "next";
import Link from "next/link";
import { notFound } from "next/navigation";

import { EmptyState, FilterBar, PageHeader, Pager, StatusTag, Tabs } from "@/components/admin-ui";
import { DataTable, Labelled, SelectInput, TextInput } from "@/components/commerce-ui";
import { formatDateTime, humanize } from "@/lib/format";
import { api, can, requireAdmin } from "@/lib/session";

import { BASE, pct, SubNav, tt } from "./ui";

export const metadata: Metadata = { title: "Recipe intelligence" };

type Search = { tab?: string; q?: string; sort?: string; page?: string };

const TABS = [
  { key: "all", label: "All" },
  { key: "pending", label: "Pending" },
  { key: "missing_info", label: "Missing information" },
  { key: "evaluated", label: "Evaluated" },
  { key: "high_cost", label: "High cost" },
  { key: "allergens", label: "Allergen flags" },
  { key: "recommended", label: "Recommended" },
  { key: "approved", label: "Approved" },
  { key: "returned", label: "Returned or rejected" },
];

/**
 * The review workspace (brief §19). Management sees every recipe and,
 * with the matching permissions, its cost and commercial figures; a chef
 * sees only their own recipes and their findings, never money.
 */
export default async function IntelligenceQueuePage({ searchParams }: { searchParams: Promise<Search> }) {
  const { token, admin } = await requireAdmin();
  const read = can(admin, "recipe_intel.read");
  const submit = can(admin, "recipe_intel.submit");
  if (!read && !submit) notFound();
  const sp = await searchParams;
  const tab = sp.tab ?? "all";
  const page = Math.max(Number(sp.page) || 1, 1);
  const query = { tab: tab === "all" ? undefined : tab, q: sp.q, sort: sp.sort, page };
  const data = read ? await api.ci.queue(token, query) : await api.ci.myQueue(token, query);
  const costing = read && can(admin, "recipe_costing.read");
  const commercial = read && can(admin, "recipe_commercial.read");
  const head = ["", "Recipe", "Chef", "Version", "Findings", "Allergen flags"];
  if (costing) head.push("Cost / serving");
  if (commercial) head.push("Est. price", "Contribution", "Categories");
  head.push("Updated");
  return (
    <>
      <PageHeader
        title={read ? "Recipe intelligence" : "My recipe evaluations"}
        description="Evaluations are advisory. They check each recipe, cost it from recorded prices and test it against approved subscription categories. People approve recipes, prices and categories in the existing workflow."
      />
      <SubNav current={BASE} can={{ read, submit, commercial: can(admin, "recipe_commercial.read") }} />
      <Tabs tabs={TABS.map((t) => ({ ...t, label: `${t.label} (${data.counts[t.key] ?? 0})` }))} current={tab} base={BASE} />
      <div className="mt-5">
        <FilterBar>
          {tab !== "all" ? <input type="hidden" name="tab" value={tab} /> : null}
          <Labelled label="Search">
            <TextInput name="q" defaultValue={sp.q} placeholder="Recipe, code or chef" />
          </Labelled>
          <Labelled label="Sort by">
            <SelectInput name="sort" defaultValue={sp.sort ?? "updated"}>
              <option value="updated">Recently updated</option>
              <option value="findings">Most findings</option>
              {costing ? <option value="cost">Cost per serving</option> : null}
              {commercial ? <option value="contribution">Contribution margin</option> : null}
              <option value="name">Name</option>
            </SelectInput>
          </Labelled>
        </FilterBar>
      </div>
      {data.items.length === 0 ? (
        <EmptyState>Nothing here. Submitted recipes appear once they are drafted and evaluated.</EmptyState>
      ) : (
        <form action={`${BASE}/compare`} method="get">
          <DataTable head={head} label="Recipes for review" minWidth={commercial ? "72rem" : "52rem"}>
            {data.items.map((it) => (
              <tr key={it.recipe_id} className="type-body-sm border-b border-border align-top last:border-0">
                <td className="p-3">
                  {it.evaluation_id ? (
                    <input type="checkbox" name="ids" value={it.evaluation_id} aria-label={`Compare ${it.recipe_name}`} className="size-4" />
                  ) : null}
                </td>
                <td className="p-3">
                  {it.evaluation_id ? (
                    <Link className="font-semibold underline underline-offset-4" href={`${BASE}/${it.evaluation_id}${read ? "" : "?view=mine"}`}>
                      {it.recipe_name}
                    </Link>
                  ) : (
                    <span className="font-semibold">{it.recipe_name}</span>
                  )}
                  <span className="type-caption block text-muted">
                    {it.recipe_code}
                    {it.from_import ? " · imported" : ""}
                  </span>
                </td>
                <td className="p-3">{it.chef_name || "—"}</td>
                <td className="p-3">
                  v{it.version} <StatusTag status={it.version_status ?? ""} />
                  {it.last_decision ? <span className="type-caption block text-muted">Decision: {humanize(it.last_decision)}</span> : null}
                </td>
                <td className="p-3">
                  {it.blockers ? <span className="font-semibold text-error">{it.blockers} blocking</span> : <span className="text-muted">0 blocking</span>}
                  <span className="type-caption block text-muted">{it.warnings} warnings</span>
                </td>
                <td className="p-3">{it.potential_allergens?.length ? it.potential_allergens.map(humanize).join(", ") : <span className="text-muted">None found</span>}</td>
                {costing ? (
                  <td className="type-figures p-3">
                    {tt(it.per_serving_minor)}
                    {it.cost_complete === false ? <span className="type-caption block text-warning">incomplete</span> : null}
                  </td>
                ) : null}
                {commercial ? (
                  <>
                    <td className="type-figures p-3">{tt(it.selling_price_minor)}</td>
                    <td className="type-figures p-3">{pct(it.contribution_bps)}</td>
                    <td className="p-3">{it.eligible_categories?.length ? it.eligible_categories.join(", ") : <span className="text-muted">—</span>}</td>
                  </>
                ) : null}
                <td className="type-caption p-3 text-muted">{it.updated_at ? formatDateTime(it.updated_at) : ""}</td>
              </tr>
            ))}
          </DataTable>
          {read ? (
            <button type="submit" className="type-body-sm mt-3 min-h-11 rounded-md border border-foreground px-4 font-semibold hover:bg-foreground hover:text-surface">
              Compare selected
            </button>
          ) : null}
        </form>
      )}
      <Pager page={page} size={50} total={data.total} params={{ tab: tab === "all" ? undefined : tab, q: sp.q, sort: sp.sort }} />
    </>
  );
}
