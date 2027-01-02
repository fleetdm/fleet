"use client";

import Link from "next/link";
import { useMemo, useState } from "react";
import {
  CAPABILITY_MATRIX,
  CODE_ANCHORS,
  ROLES,
  countRows,
  type Permission,
} from "@/components/roles/roles";
import RoleQuiz from "@/components/roles/RoleQuiz";
import { editorLink } from "@/lib/config";

const CELL_LABEL: Record<Permission, string> = {
  yes: "✓",
  no: "✗",
  limited: "limited",
  blocked: "blocked",
};

const CELL_STYLE: Record<Permission, string> = {
  yes: "border-emerald-300 bg-emerald-50 text-emerald-800 dark:border-emerald-800 dark:bg-emerald-950/40 dark:text-emerald-200",
  no: "border-zinc-200 bg-white text-zinc-400 dark:border-zinc-800 dark:bg-zinc-950 dark:text-zinc-600",
  limited:
    "border-amber-300 bg-amber-50 text-amber-800 dark:border-amber-800 dark:bg-amber-950/40 dark:text-amber-200",
  blocked:
    "border-rose-300 bg-rose-50 text-rose-800 dark:border-rose-800 dark:bg-rose-950/40 dark:text-rose-200",
};

export default function RolesPage() {
  const [query, setQuery] = useState("");

  const categories = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return CAPABILITY_MATRIX;
    return CAPABILITY_MATRIX.map((c) => ({
      ...c,
      rows: c.rows.filter((r) => {
        return (
          r.feature.toLowerCase().includes(q) ||
          (r.note?.toLowerCase().includes(q) ?? false) ||
          c.label.toLowerCase().includes(q)
        );
      }),
    })).filter((c) => c.rows.length > 0);
  }, [query]);

  const total = countRows();

  return (
    <div className="mx-auto max-w-6xl px-10 py-10">
      <header className="mb-8 border-b border-zinc-200 pb-6 dark:border-zinc-800">
        <h1 className="text-2xl font-semibold text-zinc-900 dark:text-zinc-100">
          Fleet roles (RBAC)
        </h1>
        <p className="mt-2 text-zinc-600 dark:text-zinc-400">
          Fleet has six roles, each available as <em>global</em> (applies to
          all teams) or <em>team-scoped</em> (applies to one team). Three are
          Fleet Premium only. The {total} rows below cover the capabilities a
          backend engineer, support engineer, or customer-success rep needs to
          reason about when writing an endpoint or answering &ldquo;what can
          my customer actually do?&rdquo;
        </p>
        <p className="mt-3 text-sm text-zinc-500">
          Canonical source:{" "}
          <a
            href={editorLink(CODE_ANCHORS.policyRego.path)}
            className="font-mono text-sky-700 hover:underline dark:text-sky-300"
          >
            {CODE_ANCHORS.policyRego.path}
          </a>
          .
        </p>
      </header>

      <section className="mb-10">
        <h2 className="mb-3 text-lg font-semibold text-zinc-900 dark:text-zinc-100">
          The six roles
        </h2>
        <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
          {ROLES.map((r) => (
            <Link
              key={r.slug}
              href={`/roles/${r.slug}`}
              className="group block rounded border border-zinc-200 bg-white p-4 transition-colors hover:border-zinc-400 hover:bg-zinc-50 dark:border-zinc-800 dark:bg-zinc-950 dark:hover:border-zinc-600 dark:hover:bg-zinc-900"
            >
              <div className="flex items-center gap-2">
                <span className="text-sm font-semibold text-zinc-900 dark:text-zinc-100">
                  {r.label}
                </span>
                {r.premium ? (
                  <span className="rounded border border-violet-300 bg-violet-50 px-1.5 py-0.5 text-[10px] font-semibold uppercase tracking-wide text-violet-800 dark:border-violet-800 dark:bg-violet-950/60 dark:text-violet-200">
                    Premium
                  </span>
                ) : null}
              </div>
              <p className="mt-1 text-xs text-zinc-600 dark:text-zinc-400">
                {r.oneLine}
              </p>
              <code className="mt-2 block text-[11px] text-zinc-500">
                {r.constant}
              </code>
            </Link>
          ))}
        </div>
      </section>

      <section className="mb-10">
        <div className="mb-4 flex flex-wrap items-center gap-3">
          <input
            type="text"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder="Search capabilities..."
            className="flex-1 rounded border border-zinc-300 bg-white px-3 py-2 text-sm text-zinc-900 placeholder:text-zinc-400 focus:border-zinc-500 focus:outline-none dark:border-zinc-700 dark:bg-zinc-900 dark:text-zinc-100 dark:placeholder:text-zinc-500"
          />
        </div>

        {categories.length === 0 ? (
          <p className="text-sm text-zinc-500">No matches.</p>
        ) : (
          categories.map((c) => (
            <div key={c.slug} className="mb-8">
              <div className="mb-2">
                <h2 className="text-lg font-semibold text-zinc-900 dark:text-zinc-100">
                  {c.label}
                </h2>
                <p className="mt-1 text-sm text-zinc-600 dark:text-zinc-400">
                  {c.blurb}
                </p>
              </div>
              <div className="overflow-x-auto rounded border border-zinc-200 dark:border-zinc-800">
                <table className="w-full min-w-[720px] text-sm">
                  <thead>
                    <tr className="bg-zinc-50 text-left text-xs font-semibold uppercase tracking-wide text-zinc-500 dark:bg-zinc-900">
                      <th className="w-full px-4 py-2">Capability</th>
                      {ROLES.map((r) => (
                        <th
                          key={r.slug}
                          className="w-20 whitespace-nowrap px-3 py-2 text-center"
                        >
                          <Link
                            href={`/roles/${r.slug}`}
                            className="hover:underline"
                          >
                            {r.label}
                          </Link>
                          {r.premium ? (
                            <span
                              className="ml-1 text-violet-700 dark:text-violet-300"
                              title="Fleet Premium only"
                            >
                              ★
                            </span>
                          ) : null}
                        </th>
                      ))}
                    </tr>
                  </thead>
                  <tbody>
                    {c.rows.map((r) => (
                      <tr
                        key={r.slug}
                        className="border-t border-zinc-200 dark:border-zinc-800"
                      >
                        <td className="px-4 py-3">
                          <div className="text-zinc-900 dark:text-zinc-100">
                            {r.feature}
                          </div>
                          {r.anchor ? (
                            <a
                              href={editorLink(r.anchor.path)}
                              className="mt-0.5 block text-[11px] font-mono text-sky-700 hover:underline dark:text-sky-300"
                            >
                              {r.anchor.path}
                              {r.anchor.hint ? ` — ${r.anchor.hint}` : ""}
                            </a>
                          ) : null}
                          {r.note ? (
                            <div className="mt-1 text-xs text-zinc-500">
                              {r.note}
                            </div>
                          ) : null}
                        </td>
                        {ROLES.map((role) => {
                          const p = r.perRole[role.slug];
                          return (
                            <td
                              key={role.slug}
                              className="px-3 py-3 text-center align-top"
                            >
                              <span
                                className={`inline-flex min-w-10 justify-center rounded border px-2 py-0.5 text-xs font-semibold ${CELL_STYLE[p]}`}
                              >
                                {CELL_LABEL[p]}
                              </span>
                            </td>
                          );
                        })}
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </div>
          ))
        )}
      </section>

      <section className="mb-10 rounded border border-zinc-200 bg-white p-6 dark:border-zinc-800 dark:bg-zinc-950">
        <h2 className="text-lg font-semibold text-zinc-900 dark:text-zinc-100">
          How the role gets enforced
        </h2>
        <p className="mt-2 text-sm text-zinc-700 dark:text-zinc-300">
          Fleet uses OPA/Rego for authorization. Every endpoint in{" "}
          <code>server/service</code> calls{" "}
          <code>svc.authz.Authorize(ctx, &lt;object&gt;, &lt;action&gt;)</code>{" "}
          which evaluates the rules in{" "}
          <Link
            href={editorLink(CODE_ANCHORS.policyRego.path)}
            className="font-mono text-sky-700 hover:underline dark:text-sky-300"
          >
            {CODE_ANCHORS.policyRego.path}
          </Link>
          . The matrix above is a readable rendering of that file.
        </p>
        <p className="mt-3 text-sm text-zinc-700 dark:text-zinc-300">
          Two-stage authz for host-scoped reads: the handler first checks
          &ldquo;can you see hosts at all?&rdquo; (class-level), then loads the
          host, then re-checks with the host&apos;s <code>team_id</code>{" "}
          attached (instance-level). This prevents leaking that a host exists
          to a role that can&apos;t see it.
        </p>
        <h3 className="mt-5 text-sm font-semibold uppercase tracking-wide text-zinc-700 dark:text-zinc-300">
          Premium gates
        </h3>
        <p className="mt-1 text-sm text-zinc-700 dark:text-zinc-300">
          Observer+, Technician, and GitOps require a Fleet Premium license to
          assign. Assigning a premium role without a license returns{" "}
          <code>fleet.ErrMissingLicense</code>. The check lives in{" "}
          <Link
            href={editorLink(CODE_ANCHORS.premiumGate.path)}
            className="font-mono text-sky-700 hover:underline dark:text-sky-300"
          >
            {CODE_ANCHORS.premiumGate.path}
          </Link>{" "}
          — look for <code>PremiumRolesPresent</code>.
        </p>
      </section>

      <RoleQuiz />
    </div>
  );
}
