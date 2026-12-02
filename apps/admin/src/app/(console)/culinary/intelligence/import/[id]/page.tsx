import { ApiError } from "@mise/api-client";
import type { Metadata } from "next";
import Link from "next/link";
import { notFound } from "next/navigation";

import { EmptyState, PageHeader, StatusTag } from "@/components/admin-ui";
import { DataTable, Panel } from "@/components/commerce-ui";
import { KForm } from "@/components/kitchen-form";
import { formatDateTime, humanize } from "@/lib/format";
import { api, can, requireAdmin } from "@/lib/session";

import { discardItem, retryItem } from "../../../../ci-actions";
import { BASE, SubNav } from "../../ui";

export const metadata: Metadata = { title: "Submission" };

/** A submission's progress: documents, recipes found, drafts, duplicates and failures (brief §18). */
export default async function SubmissionPage({ params }: { params: Promise<{ id: string }> }) {
  const { token, admin } = await requireAdmin();
  if (!can(admin, "recipe_intel.submit")) notFound();
  const { id } = await params;
  let b;
  try {
    b = await api.ci.batch(token, id);
  } catch (e) {
    if (e instanceof ApiError && e.status === 404) notFound();
    throw e;
  }
  const read = can(admin, "recipe_intel.read");
  const p = b.progress;
  return (
    <>
      <PageHeader
        title={`Submission ${b.code}`}
        back={{ href: `${BASE}/import`, label: "Submissions" }}
        description={
          <>
            <StatusTag status={b.status} /> {b.title ? `· ${b.title} ` : ""}· submitted {formatDateTime(b.created_at)}. Extraction and evaluation run in the background; refresh to follow progress. One recipe failing never stops the others.
          </>
        }
      />
      <SubNav current="" can={{ read, submit: true, commercial: can(admin, "recipe_commercial.read") }} />
      <div className="mb-6 grid gap-3 sm:grid-cols-3 lg:grid-cols-6" data-testid="progress">
        {(["documents", "items", "drafted", "evaluated", "duplicate", "failed"] as const).map((k) => (
          <div key={k} className="border-t-2 border-primary bg-surface p-3">
            <p className="type-caption text-muted">{k === "items" ? "Recipes found" : humanize(k)}</p>
            <p className="type-figures font-display text-[1.5rem]">{p[k] ?? 0}</p>
          </div>
        ))}
      </div>
      <Panel title="Documents" note="Kept privately as uploaded. Quarantined until a scanner clears them or an authorised person releases them.">
        {b.documents?.length ? (
          <DataTable head={["File", "Type", "Status", "Extraction"]} label="Documents" minWidth="44rem">
            {b.documents.map((d) => (
              <tr key={d.id} className="type-body-sm border-b border-border align-top last:border-0">
                <td className="p-3">
                  {d.can_download ? (
                    <a className="underline underline-offset-4" href={`${BASE}/documents/${d.id}`}>
                      {d.original_name}
                    </a>
                  ) : (
                    d.original_name
                  )}
                  <span className="type-caption block text-muted">{(d.size_bytes / 1024).toFixed(0)} KB{d.duplicate_of ? " · same file as an earlier upload" : ""}</span>
                </td>
                <td className="p-3">{d.media_type.split(".").pop()?.replace("document", "Word").replace("sheet", "Excel") ?? d.media_type}</td>
                <td className="p-3">
                  <StatusTag status={d.status} />
                  <span className="type-caption block text-muted">{d.scan_result}</span>
                </td>
                <td className="type-caption p-3">{d.extraction_note || (d.text_chars ? `${d.text_chars} characters read` : "Waiting")}</td>
              </tr>
            ))}
          </DataTable>
        ) : (
          <EmptyState>Pasted text only.</EmptyState>
        )}
      </Panel>
      <h2 className="type-h3 mb-3 mt-8">Recipes found</h2>
      {b.items?.length ? (
        <DataTable head={["Recipe", "Status", "Evaluation", ""]} label="Recipes found" minWidth="44rem">
          {b.items.map((it) => (
            <tr key={it.id} className="type-body-sm border-b border-border align-top last:border-0" data-testid="item">
              <td className="p-3 font-semibold">{it.title || `Recipe ${it.position + 1}`}</td>
              <td className="p-3">
                <StatusTag status={it.status} />
                {it.error ? <span className="type-caption block text-error">{it.error}</span> : null}
                {it.status === "duplicate" ? <span className="type-caption block text-muted">Same text or name as an existing recipe.</span> : null}
              </td>
              <td className="p-3">
                {it.evaluation_id ? (
                  <Link className="underline underline-offset-4" href={`${BASE}/${it.evaluation_id}${read ? "" : "?view=mine"}`}>
                    {humanize(it.evaluation_status ?? "")}
                  </Link>
                ) : (
                  "—"
                )}
              </td>
              <td className="p-3">
                <div className="flex flex-wrap gap-2">
                  {it.status === "failed" ? (
                    <KForm action={retryItem} submit="Retry" pending="Queuing…" label={`Retry ${it.title}`} variant="secondary" inline>
                      <input type="hidden" name="id" value={it.id} />
                    </KForm>
                  ) : null}
                  {it.status === "duplicate" ? (
                    <KForm action={retryItem} submit="Import anyway" pending="Queuing…" label={`Import ${it.title}`} variant="secondary" inline>
                      <input type="hidden" name="id" value={it.id} />
                      <input type="hidden" name="force" value="true" />
                    </KForm>
                  ) : null}
                  {!it.recipe_id && it.status !== "discarded" ? (
                    <KForm action={discardItem} submit="Discard" pending="…" label={`Discard ${it.title}`} variant="secondary" inline>
                      <input type="hidden" name="id" value={it.id} />
                    </KForm>
                  ) : null}
                </div>
              </td>
            </tr>
          ))}
        </DataTable>
      ) : (
        <EmptyState>No recipe recognised yet.</EmptyState>
      )}
    </>
  );
}
