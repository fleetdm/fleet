import Link from "next/link";
import { notFound } from "next/navigation";
import {
  CAPABILITY_MATRIX,
  CODE_ANCHORS,
  ROLES,
  capabilitiesForRole,
  roleBySlug,
  type Permission,
  type RoleSlug,
} from "@/components/roles/roles";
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

type Params = { slug: string };

export function generateStaticParams(): Params[] {
  return ROLES.map((r) => ({ slug: r.slug }));
}

export default async function RoleDetailPage({
  params,
}: {
  params: Promise<Params>;
}) {
  const { slug } = await params;
  const role = roleBySlug(slug);
  if (!role) return notFound();

  const { can, cannot, limited, blocked } = capabilitiesForRole(
    role.slug as RoleSlug,
  );

  return (
    <div className="mx-auto max-w-4xl px-10 py-10">
      <nav className="mb-4 text-xs text-zinc-500">
        <Link href="/roles" className="hover:underline">
          Roles
        </Link>
        <span className="mx-2">/</span>
        <span>{role.label}</span>
      </nav>

      <header className="mb-8 border-b border-zinc-200 pb-6 dark:border-zinc-800">
        <div className="flex flex-wrap items-center gap-2">
          <h1 className="text-2xl font-semibold text-zinc-900 dark:text-zinc-100">
            {role.label}
          </h1>
          {role.premium ? (
            <span className="rounded border border-violet-300 bg-violet-50 px-2 py-0.5 text-xs font-semibold uppercase tracking-wide text-violet-800 dark:border-violet-800 dark:bg-violet-950/60 dark:text-violet-200">
              Fleet Premium
            </span>
          ) : null}
        </div>
        <p className="mt-2 text-zinc-600 dark:text-zinc-400">{role.oneLine}</p>
        <code className="mt-2 block text-xs text-zinc-500">
          {role.constant} &middot; API name:{" "}
          <span className="font-mono">{role.apiName}</span>
        </code>
      </header>

      <section className="mb-8">
        <h2 className="text-lg font-semibold text-zinc-900 dark:text-zinc-100">
          What this role is for
        </h2>
        <p className="mt-2 text-sm text-zinc-700 dark:text-zinc-300">
          {role.description}
        </p>
      </section>

      <section className="mb-8 rounded border border-sky-200 bg-sky-50/40 p-5 dark:border-sky-800 dark:bg-sky-950/20">
        <h2 className="text-sm font-semibold uppercase tracking-wide text-sky-800 dark:text-sky-200">
          In practice — who gets this role at a customer
        </h2>
        <p className="mt-2 text-sm text-zinc-800 dark:text-zinc-200">
          {role.inPractice.technical}
        </p>
        <ul className="mt-3 list-disc space-y-2 pl-5 text-sm text-zinc-700 dark:text-zinc-300">
          {role.inPractice.analogies.map((a, i) => (
            <li key={i}>{a}</li>
          ))}
        </ul>
      </section>

      {role.quirks.length > 0 ? (
        <section className="mb-8 rounded border border-amber-200 bg-amber-50/40 p-5 dark:border-amber-800 dark:bg-amber-950/20">
          <h2 className="text-sm font-semibold uppercase tracking-wide text-amber-800 dark:text-amber-200">
            Quirks worth knowing
          </h2>
          <ul className="mt-2 list-disc space-y-1 pl-5 text-sm text-zinc-800 dark:text-zinc-200">
            {role.quirks.map((q, i) => (
              <li key={i}>{q}</li>
            ))}
          </ul>
        </section>
      ) : null}

      <section className="mb-8">
        <h2 className="text-lg font-semibold text-zinc-900 dark:text-zinc-100">
          Can do ({can.length})
        </h2>
        <div className="mt-3 grid gap-2 sm:grid-cols-2">
          {can.map((r) => (
            <div
              key={r.slug}
              className="flex items-center gap-2 rounded border border-emerald-200 bg-emerald-50/40 px-3 py-2 text-sm text-emerald-900 dark:border-emerald-800 dark:bg-emerald-950/20 dark:text-emerald-100"
            >
              <span
                className={`inline-flex min-w-7 justify-center rounded border px-1.5 py-0.5 text-xs font-semibold ${CELL_STYLE.yes}`}
              >
                {CELL_LABEL.yes}
              </span>
              <span>{r.feature}</span>
            </div>
          ))}
        </div>
      </section>

      {limited.length > 0 ? (
        <section className="mb-8">
          <h2 className="text-lg font-semibold text-zinc-900 dark:text-zinc-100">
            Can do with conditions ({limited.length})
          </h2>
          <div className="mt-3 space-y-2">
            {limited.map((r) => (
              <div
                key={r.slug}
                className="rounded border border-amber-200 bg-amber-50/40 px-3 py-2 text-sm dark:border-amber-800 dark:bg-amber-950/20"
              >
                <div className="flex items-center gap-2">
                  <span
                    className={`inline-flex min-w-7 justify-center rounded border px-1.5 py-0.5 text-xs font-semibold ${CELL_STYLE.limited}`}
                  >
                    {CELL_LABEL.limited}
                  </span>
                  <span className="text-amber-900 dark:text-amber-100">
                    {r.feature}
                  </span>
                </div>
                {r.note ? (
                  <p className="mt-1 text-xs text-zinc-600 dark:text-zinc-400">
                    {r.note}
                  </p>
                ) : null}
              </div>
            ))}
          </div>
        </section>
      ) : null}

      {blocked.length > 0 ? (
        <section className="mb-8">
          <h2 className="text-lg font-semibold text-zinc-900 dark:text-zinc-100">
            Explicitly blocked ({blocked.length})
          </h2>
          <div className="mt-3 space-y-2">
            {blocked.map((r) => (
              <div
                key={r.slug}
                className="rounded border border-rose-200 bg-rose-50/40 px-3 py-2 text-sm dark:border-rose-800 dark:bg-rose-950/20"
              >
                <div className="flex items-center gap-2">
                  <span
                    className={`inline-flex min-w-7 justify-center rounded border px-1.5 py-0.5 text-xs font-semibold ${CELL_STYLE.blocked}`}
                  >
                    {CELL_LABEL.blocked}
                  </span>
                  <span className="text-rose-900 dark:text-rose-100">
                    {r.feature}
                  </span>
                </div>
                {r.note ? (
                  <p className="mt-1 text-xs text-zinc-600 dark:text-zinc-400">
                    {r.note}
                  </p>
                ) : null}
              </div>
            ))}
          </div>
        </section>
      ) : null}

      <section className="mb-8">
        <h2 className="text-lg font-semibold text-zinc-900 dark:text-zinc-100">
          Cannot do ({cannot.length})
        </h2>
        <ul className="mt-3 grid gap-x-6 gap-y-1 text-sm text-zinc-500 sm:grid-cols-2">
          {cannot.map((r) => (
            <li key={r.slug}>{r.feature}</li>
          ))}
        </ul>
      </section>

      <section className="mb-10 rounded border border-zinc-200 bg-white p-6 dark:border-zinc-800 dark:bg-zinc-950">
        <h2 className="text-sm font-semibold uppercase tracking-wide text-zinc-700 dark:text-zinc-300">
          Where to read the rules
        </h2>
        <p className="mt-2 text-sm text-zinc-700 dark:text-zinc-300">
          Each row above anchors at a specific rule in the OPA policy. The
          canonical file is{" "}
          <Link
            href={editorLink(CODE_ANCHORS.policyRego.path)}
            className="font-mono text-sky-700 hover:underline dark:text-sky-300"
          >
            {CODE_ANCHORS.policyRego.path}
          </Link>
          . The role string constant &middot;{" "}
          <code>{role.constant}</code> &middot; is declared in{" "}
          <Link
            href={editorLink(CODE_ANCHORS.roleConstants.path)}
            className="font-mono text-sky-700 hover:underline dark:text-sky-300"
          >
            {CODE_ANCHORS.roleConstants.path}
          </Link>
          .
        </p>
      </section>

      <section className="mb-10">
        <h2 className="text-sm font-semibold uppercase tracking-wide text-zinc-700 dark:text-zinc-300">
          Jump to another role
        </h2>
        <div className="mt-3 flex flex-wrap gap-2">
          {ROLES.filter((r) => r.slug !== role.slug).map((r) => (
            <Link
              key={r.slug}
              href={`/roles/${r.slug}`}
              className="rounded border border-zinc-300 bg-white px-3 py-1.5 text-xs text-zinc-700 hover:border-zinc-500 hover:bg-zinc-50 dark:border-zinc-700 dark:bg-zinc-900 dark:text-zinc-300 dark:hover:border-zinc-500 dark:hover:bg-zinc-800"
            >
              {r.label}
              {r.premium ? (
                <span
                  className="ml-1 text-violet-700 dark:text-violet-300"
                  title="Fleet Premium only"
                >
                  ★
                </span>
              ) : null}
            </Link>
          ))}
        </div>
      </section>

      <section className="mb-10">
        <p className="text-xs text-zinc-500">
          Total capabilities tracked across all categories:{" "}
          {CAPABILITY_MATRIX.reduce((n, c) => n + c.rows.length, 0)}
        </p>
      </section>
    </div>
  );
}
