import type { ReactNode } from "react";

// Text uses --app-text, not --ui-on-warning: the soft tint is dark in dark mode.
export function WarningBanner({
  children,
  action,
}: {
  children: ReactNode;
  action?: { label: string; disabled: boolean; onClick: () => void };
}) {
  return (
    <div
      style={{
        display: "flex",
        alignItems: "center",
        gap: "var(--pad-medium)",
        padding: "8px 10px",
        background: "var(--tint-warning-soft)",
        border: "1px solid var(--ui-warning)",
        borderRadius: "var(--radius-md)",
        fontSize: "var(--fs-xx-small)",
        color: "var(--app-text)",
      }}
    >
      <span style={{ flex: 1 }}>{children}</span>
      {action && (
        <button
          onClick={action.onClick}
          disabled={action.disabled}
          style={{ padding: "4px 12px", fontSize: "var(--fs-xx-small)", flexShrink: 0 }}
        >
          {action.label}
        </button>
      )}
    </div>
  );
}
