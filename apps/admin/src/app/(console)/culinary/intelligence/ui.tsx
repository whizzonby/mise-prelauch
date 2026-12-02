import type { OpData } from "@mise/api-client";
import { Tag } from "@mise/ui";
import Link from "next/link";
import type { ReactNode } from "react";

import { Labelled, SelectInput, TextArea } from "@/components/commerce-ui";
import { KForm } from "@/components/kitchen-form";
import { humanize } from "@/lib/format";

import { resolveFinding, respondToFinding } from "../../ci-actions";

/*
 * Sprint 10.1 culinary intelligence: shared presentation. Every figure comes
 * from the API's deterministic engine; a missing figure is shown as missing,
 * never as zero.
 */

export const BASE = "/culinary/intelligence";

export type Evaluation = OpData<"culinaryEvaluation">;
export type Finding = Evaluation["findings"][number];

export interface CostLine {
  key: string;
  name: string;
  kind: string;
  status: string;
  net_quantity: string | null;
  purchase_quantity: string | null;
  unit: string;
  price_quantity: string | null;
  price_unit?: string;
  approximate: boolean;
  price?: { source: string; supplier?: string; amount_minor: number; per_quantity: string; unit: string; verified: boolean; expired: boolean; warnings?: string[] } | null;
  cost_minor: number | null;
  factors: string[];
  note?: string;
}

export interface Costing {
  lines: CostLine[];
  sub_recipes: CostLine[];
  batch_minor: number;
  ingredients_minor: number;
  consumables_minor: number;
  per_serving_minor: number | null;
  yield_servings: number | null;
  complete: boolean;
  gaps: string[];
  drivers: { name: string; cost_minor: number; share_bps: number }[];
}

export interface Commercial {
  hypothetical: boolean;
  policy_name: string;
  policy_status: string;
  is_test_scenario: boolean;
  food_cost_minor: number | null;
  recommendations: { basis: string; label: string; exact_minor: number | null; rounded_minor: number | null; note: string }[];
  selling_price_minor: number | null;
  selling_price_source: string;
  net_sales_minor: number | null;
  components: { key: string; label: string; amount_minor: number | null; status: string; note?: string }[];
  food_cost_bps: number | null;
  food_packaging_cost_bps: number | null;
  direct_variable_minor: number | null;
  contribution_minor: number | null;
  contribution_bps: number | null;
  coverage_complete: boolean;
  contribution_is_upper_bound: boolean;
  missing: string[];
  estimated_gross_margin_minor: number | null;
  estimated_gross_margin_note: string;
  operating_result_note: string;
  checks: { key: string; label: string; result: string; detail: string }[];
  definitions: string[];
}

export function tt(minor: number | null | undefined): string {
  if (minor === null || minor === undefined) return "Missing";
  const sign = minor < 0 ? "−" : "";
  const a = Math.abs(minor);
  return `${sign}TT$${Math.floor(a / 100).toLocaleString("en-US")}.${String(a % 100).padStart(2, "0")}`;
}

export function pct(bps: number | null | undefined): string {
  if (bps === null || bps === undefined) return "Missing";
  return `${(bps / 100).toFixed(2)}%`;
}

const severityTone = { blocker: "error", warning: "warning", info: "neutral" } as const;
export function SeverityTag({ severity }: { severity: string }) {
  return <Tag tone={severityTone[severity as keyof typeof severityTone] ?? "neutral"}>{humanize(severity)}</Tag>;
}

const fitTone = { eligible: "success", conditional: "accent", ineligible: "error", insufficient_data: "warning" } as const;
export function FitTag({ status }: { status: string }) {
  return <Tag tone={fitTone[status as keyof typeof fitTone] ?? "neutral"}>{humanize(status)}</Tag>;
}

export function SourceTag({ source }: { source: string }) {
  return <Tag tone={source === "ai" ? "accent" : "neutral"}>{source === "ai" ? "AI observation" : "Rule"}</Tag>;
}

/** Findings with the chef's answer box and the reviewer's resolve box. */
export function FindingList({ findings, canRespond, canResolve }: { findings: Finding[]; canRespond: boolean; canResolve: boolean }) {
  if (!findings.length) return <p className="type-body-sm text-muted">No findings.</p>;
  return (
    <ul className="grid gap-3">
      {findings.map((f) => (
        <li key={f.id} className="border border-border bg-surface p-4" data-testid="finding" data-code={f.code}>
          <div className="flex flex-wrap items-center gap-2">
            <SeverityTag severity={f.severity} />
            <SourceTag source={f.source} />
            <span className="type-caption text-muted">
              {humanize(f.category)} · {f.code.replaceAll("_", " ")} · {humanize(f.status)}
            </span>
          </div>
          <p className="type-body-sm mt-2">{f.message}</p>
          {refsOf(f) ? <p className="type-caption mt-1 text-muted">Where: {refsOf(f)}</p> : null}
          {f.chef_response ? (
            <p className="type-body-sm mt-2 border-l-2 border-accent pl-3">
              <span className="font-semibold">Chef:</span> {f.chef_response}
            </p>
          ) : null}
          {f.resolution ? (
            <p className="type-body-sm mt-2 border-l-2 border-success pl-3">
              <span className="font-semibold">Resolution:</span> {f.resolution}
            </p>
          ) : null}
          {(f.status === "open" || f.status === "responded") && (canRespond || canResolve) ? (
            <details className="mt-2">
              <summary className="type-body-sm cursor-pointer font-semibold underline underline-offset-4">{canResolve ? "Resolve" : "Answer"}</summary>
              <div className="mt-3 grid gap-4 md:grid-cols-2">
                {canRespond ? (
                  <KForm action={respondToFinding} submit="Send answer" pending="Sending…" label={`Answer ${f.code}`}>
                    <input type="hidden" name="id" value={f.id} />
                    <Labelled label="Your answer">
                      <TextArea name="response" rows={2} maxLength={2000} required />
                    </Labelled>
                  </KForm>
                ) : null}
                {canResolve ? (
                  <KForm action={resolveFinding} submit="Close finding" pending="Saving…" label={`Resolve ${f.code}`} variant="secondary">
                    <input type="hidden" name="id" value={f.id} />
                    <Labelled label="Outcome">
                      <SelectInput name="status" defaultValue="resolved">
                        <option value="resolved">Resolved</option>
                        <option value="dismissed">Dismissed</option>
                      </SelectInput>
                    </Labelled>
                    <Labelled label="Note">
                      <TextArea name="resolution" rows={2} maxLength={1000} required />
                    </Labelled>
                  </KForm>
                ) : null}
              </div>
            </details>
          ) : null}
        </li>
      ))}
    </ul>
  );
}

function refsOf(f: Finding): string {
  const refs = (f.detail as { refs?: string[] } | undefined)?.refs;
  return refs?.length ? refs.join(", ") : "";
}

/** Horizontal bars of the largest cost drivers (money at each bar's tip). */
export function DriverBars({ drivers }: { drivers: Costing["drivers"] }) {
  if (!drivers.length) return <p className="type-body-sm text-muted">No line could be costed yet.</p>;
  const top = drivers.slice(0, 8);
  const max = Math.max(...top.map((d) => d.cost_minor), 1);
  return (
    <table className="w-full border-separate border-spacing-y-2" aria-label="Largest cost drivers">
      <thead className="sr-only">
        <tr>
          <th scope="col">Ingredient</th>
          <th scope="col">Cost</th>
          <th scope="col">Share of batch</th>
        </tr>
      </thead>
      <tbody>
        {top.map((d) => (
          <tr key={d.name}>
            <th scope="row" className="type-body-sm w-[36%] max-w-0 truncate pr-3 text-left font-normal" title={d.name}>
              {d.name}
            </th>
            <td>
              <div className="flex items-center gap-2">
                <span aria-hidden="true" className="block h-2.5 rounded-r-md bg-primary" style={{ width: `${(d.cost_minor / max) * 100}%`, minWidth: "2px", maxWidth: "calc(100% - 6rem)" }} />
                <span className="type-body-sm type-figures font-semibold">{tt(d.cost_minor)}</span>
              </div>
            </td>
            <td className="type-caption type-figures w-16 text-right text-muted">{pct(d.share_bps)}</td>
          </tr>
        ))}
      </tbody>
    </table>
  );
}

export function Stat({ label, value, note }: { label: string; value: ReactNode; note?: string }) {
  return (
    <div className="border-t-2 border-primary bg-surface p-4">
      <p className="type-caption font-semibold uppercase tracking-[0.06em] text-muted">{label}</p>
      <p className="type-figures mt-1 font-display text-[1.75rem] leading-tight">{value}</p>
      {note ? <p className="type-caption mt-1 text-muted">{note}</p> : null}
    </div>
  );
}

export function SubNav({ current, can }: { current: string; can: { read: boolean; submit: boolean; commercial: boolean } }) {
  const tabs = [
    can.read || can.submit ? { href: BASE, label: can.read ? "Review queue" : "My recipes" } : null,
    can.submit ? { href: `${BASE}/import`, label: "Submit recipes" } : null,
    can.commercial ? { href: `${BASE}/plans`, label: "Plan costing" } : null,
    can.commercial ? { href: `${BASE}/settings`, label: "Policies & prices" } : null,
  ].filter(Boolean) as { href: string; label: string }[];
  return (
    <nav aria-label="Culinary intelligence" className="mb-6 overflow-x-auto">
      <ul className="flex gap-1 border-b border-border">
        {tabs.map((t) => (
          <li key={t.href}>
            <Link
              href={t.href}
              aria-current={t.href === current ? "page" : undefined}
              className={`type-body-sm flex min-h-11 items-center border-b-2 px-3 font-semibold ${t.href === current ? "border-accent" : "border-transparent text-muted hover:text-foreground"}`}
            >
              {t.label}
            </Link>
          </li>
        ))}
      </ul>
    </nav>
  );
}
