import type { Metadata } from "next";
import Link from "next/link";
import { notFound } from "next/navigation";

import { EmptyState, PageHeader } from "@/components/admin-ui";
import { DataTable } from "@/components/commerce-ui";
import { humanize } from "@/lib/format";
import { api, can, requireAdmin } from "@/lib/session";

import { BASE, type Commercial, type Costing, pct, SubNav, tt } from "../ui";

export const metadata: Metadata = { title: "Compare recipes" };

/** Two to six evaluations side by side (brief §19). */
export default async function ComparePage({ searchParams }: { searchParams: Promise<{ ids?: string | string[] }> }) {
  const { token, admin } = await requireAdmin();
  if (!can(admin, "recipe_intel.read")) notFound();
  const raw = (await searchParams).ids;
  const ids = (Array.isArray(raw) ? raw : raw ? raw.split(",") : []).filter(Boolean);
  const header = <PageHeader title="Compare recipes" back={{ href: BASE, label: "Review queue" }} />;
  const nav = <SubNav current="" can={{ read: true, submit: can(admin, "recipe_intel.submit"), commercial: can(admin, "recipe_commercial.read") }} />;
  if (ids.length < 2 || ids.length > 6) {
    return (
      <>
        {header}
        {nav}
        <EmptyState>Select two to six evaluated recipes in the review queue, then choose Compare selected.</EmptyState>
      </>
    );
  }
  const { items } = await api.ci.compare(token, ids);
  const rows: [string, (e: (typeof items)[number]) => React.ReactNode][] = [
    ["Version", (e) => `v${e.version} · ${humanize(e.version_status)}`],
    ["Blocking findings", (e) => e.assessment?.findings.blocker ?? 0],
    ["Warnings", (e) => e.assessment?.findings.warning ?? 0],
    ["Potential allergens", (e) => Object.keys((e.assessment?.analysis as { allergens?: Record<string, string[]> })?.allergens ?? {}).map(humanize).join(", ") || "None found"],
    ["Cost per serving", (e) => tt((e.assessment?.costing as unknown as Costing | null)?.per_serving_minor)],
    ["Cost complete", (e) => ((e.assessment?.costing as unknown as Costing | null)?.complete ? "Yes" : "No")],
    ["Estimated price", (e) => tt((e.assessment?.commercial as unknown as Commercial | null)?.selling_price_minor)],
    ["Contribution", (e) => tt((e.assessment?.commercial as unknown as Commercial | null)?.contribution_minor)],
    ["Contribution margin", (e) => pct((e.assessment?.commercial as unknown as Commercial | null)?.contribution_bps)],
    ["Eligible categories", (e) => e.assessment?.categories?.filter((c) => c.status === "eligible" && c.criteria_status === "approved").map((c) => c.label).join(", ") || "—"],
  ];
  return (
    <>
      {header}
      {nav}
      <DataTable head={["", ...items.map((e) => e.recipe_name)]} label="Recipes compared" minWidth={`${12 + items.length * 14}rem`}>
        <tr className="type-body-sm border-b border-border">
          <th scope="row" className="p-3 text-left font-semibold">Evaluation</th>
          {items.map((e) => (
            <td key={e.id} className="p-3">
              <Link className="underline underline-offset-4" href={`${BASE}/${e.id}`}>
                Open
              </Link>
            </td>
          ))}
        </tr>
        {rows.map(([label, f]) => (
          <tr key={label} className="type-body-sm border-b border-border last:border-0">
            <th scope="row" className="p-3 text-left font-semibold">{label}</th>
            {items.map((e) => (
              <td key={e.id} className="type-figures p-3">{f(e)}</td>
            ))}
          </tr>
        ))}
      </DataTable>
      <p className="type-caption mt-3 text-muted">Money columns show only for roles that may see them. Contribution is not profit.</p>
    </>
  );
}
