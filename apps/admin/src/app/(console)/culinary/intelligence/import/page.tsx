import type { Metadata } from "next";
import Link from "next/link";
import { notFound } from "next/navigation";

import { EmptyState, PageHeader, StatusTag } from "@/components/admin-ui";
import { DataTable, Labelled, Panel, SelectInput, TextArea, TextInput } from "@/components/commerce-ui";
import { KForm } from "@/components/kitchen-form";
import { formatDateTime } from "@/lib/format";
import { api, can, requireAdmin } from "@/lib/session";

import { submitRecipes } from "../../../ci-actions";
import { BASE, SubNav } from "../ui";

export const metadata: Metadata = { title: "Submit recipes" };

/** Recipe documents in, draft recipes out (brief §3). */
export default async function ImportPage() {
  const { token, admin } = await requireAdmin();
  if (!can(admin, "recipe_intel.submit")) notFound();
  const [batches, chefs] = await Promise.all([api.ci.batches(token), can(admin, "recipes.approve") ? api.kitchen.chefs(token).catch(() => null) : null]);
  return (
    <>
      <PageHeader
        title="Submit recipes"
        description="Upload Word, Excel, text PDF or plain-text files (several recipes per file are fine), or paste a recipe. Files are kept privately and quarantined; every recipe found becomes a draft for review. Nothing is published or priced from here."
      />
      <SubNav current={`${BASE}/import`} can={{ read: can(admin, "recipe_intel.read"), submit: true, commercial: can(admin, "recipe_commercial.read") }} />
      <div className="grid grid-cols-[minmax(0,1fr)] gap-6 xl:grid-cols-[minmax(0,1fr)_26rem]">
        <section>
          <h2 className="type-h3 mb-3">Submissions</h2>
          {batches.items.length ? (
            <DataTable head={["Submission", "Status", "Documents", "Recipes", "Drafted", "Duplicates", "Failed", "Submitted"]} label="Submissions" minWidth="52rem">
              {batches.items.map((b) => (
                <tr key={b.id} className="type-body-sm border-b border-border last:border-0">
                  <td className="p-3">
                    <Link className="font-semibold underline underline-offset-4" href={`${BASE}/import/${b.id}`}>
                      {b.code}
                    </Link>
                    {b.title ? <span className="type-caption block text-muted">{b.title}</span> : null}
                  </td>
                  <td className="p-3">
                    <StatusTag status={b.status} />
                  </td>
                  <td className="type-figures p-3">{b.progress.documents}</td>
                  <td className="type-figures p-3">{b.progress.items}</td>
                  <td className="type-figures p-3">{b.progress.drafted}</td>
                  <td className="type-figures p-3">{b.progress.duplicate}</td>
                  <td className="type-figures p-3">{b.progress.failed}</td>
                  <td className="type-caption p-3 text-muted">{formatDateTime(b.created_at)}</td>
                </tr>
              ))}
            </DataTable>
          ) : (
            <EmptyState>No submissions yet.</EmptyState>
          )}
        </section>
        <Panel title="New submission" note="Up to 20 files, 10 MB each. Files with macros are refused.">
          <KForm action={submitRecipes} submit="Submit for evaluation" pending="Uploading…" label="Submit recipes">
            <Labelled label="Title (optional)">
              <TextInput name="title" maxLength={120} />
            </Labelled>
            {chefs ? (
              <Labelled label="On behalf of (culinary director only)">
                <SelectInput name="chef_id" defaultValue="">
                  <option value="">Myself</option>
                  {chefs.items.map((c) => (
                    <option key={c.id} value={c.id}>
                      {c.display_name}
                    </option>
                  ))}
                </SelectInput>
              </Labelled>
            ) : null}
            <Labelled label="Documents" hint=".docx, .xlsx, .pdf (with a text layer) or .txt">
              <input type="file" name="files" multiple accept=".docx,.xlsx,.pdf,.txt" className="type-body-sm" />
            </Labelled>
            <Labelled label="Or paste a recipe" hint="A title, then ingredient lines with quantities, then the method.">
              <TextArea name="text" rows={8} maxLength={60000} />
            </Labelled>
          </KForm>
        </Panel>
      </div>
    </>
  );
}
