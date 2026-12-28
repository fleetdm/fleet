import type { ReactNode } from "react";
import type { SlotUsage } from "../lib/ipc";

function basename(p: string): string {
  return p.replace(/\/+$/, "").split("/").pop() || p;
}

/// Text badges for a slot held by an agent: who reserved it and the running
/// job. Renders nothing for an unreserved slot.
export function SlotBadges({ usage }: { usage?: SlotUsage }) {
  if (!usage?.reserved_by && !usage?.job) return null;
  // inline-flex centers the text when a flex row stretches the chip to its neighbors' height.
  const chip = {
    display: "inline-flex",
    alignItems: "center",
    fontSize: "var(--fs-xxx-small)",
    padding: "1px 6px",
    borderRadius: 999,
    border: "1px solid var(--app-border)",
    background: "var(--app-surface-2)",
    color: "var(--app-text-dim)",
    whiteSpace: "nowrap" as const,
  };
  return (
    <>
      {usage.reserved_by && (
        <span style={chip} title={usage.reserved_by}>
          Reserved by {basename(usage.reserved_by)}
        </span>
      )}
      {usage.job && (
        <span style={chip} title={`job ${usage.job.id}`} role="status">
          Agent: {usage.job.action}
        </span>
      )}
    </>
  );
}

/// Note beside the worktree picker on a reserved slot; children (a Release
/// button) sit at its end.
export function SlotReservedNote({
  usage,
  children,
}: {
  usage?: SlotUsage;
  children?: ReactNode;
}) {
  if (!usage?.reserved_by) return null;
  return (
    <div
      style={{
        display: "flex",
        alignItems: "center",
        gap: 8,
        fontSize: "var(--fs-xx-small)",
        color: "var(--app-text-dim)",
      }}
    >
      <span style={{ flex: 1, minWidth: 0 }}>
        Reserved by {basename(usage.reserved_by)}
        {usage.job ? ` (Agent: ${usage.job.action})` : ""}. Its worktree, ports
        and profile are locked until the reservation is released.
      </span>
      {children}
    </div>
  );
}
