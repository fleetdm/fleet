"use client";

import { createContext, useContext, useEffect, useState } from "react";
import { useIsHydrated } from "@/hooks/use-is-hydrated";

type Theme = "light" | "dark";
type Ctx = { theme: Theme; toggle: () => void };

const KEY = "fleet-atlas:theme";
const DEFAULT_THEME: Theme = "dark";
const ThemeCtx = createContext<Ctx | null>(null);

function applyToDocument(t: Theme) {
  const el = document.documentElement;
  el.classList.toggle("dark", t === "dark");
}

export function ThemeProvider({ children }: { children: React.ReactNode }) {
  const hydrated = useIsHydrated();
  // Stored holds the user's actual preference once we can read localStorage.
  // Keep it eager-read on client mount so the useEffect below can apply it
  // the moment the component hydrates.
  const [stored, setStored] = useState<Theme>(() => {
    if (typeof window === "undefined") return DEFAULT_THEME;
    const s = localStorage.getItem(KEY) as Theme | null;
    const prefersDark = window.matchMedia(
      "(prefers-color-scheme: dark)",
    ).matches;
    return s ?? (prefersDark ? "dark" : "light");
  });

  // Display the default until hydration completes, then the stored value.
  // Both server and the very-first client render see DEFAULT_THEME, so the
  // HTML trees match and React doesn't warn. After hydration flips, the
  // component re-renders with the user's actual theme and the <html> class
  // follows via the effect below.
  const theme: Theme = hydrated ? stored : DEFAULT_THEME;

  useEffect(() => {
    if (hydrated) applyToDocument(theme);
  }, [theme, hydrated]);

  const toggle = () => {
    setStored((prev) => {
      const next: Theme = prev === "dark" ? "light" : "dark";
      localStorage.setItem(KEY, next);
      applyToDocument(next);
      return next;
    });
  };

  return (
    <ThemeCtx.Provider value={{ theme, toggle }}>{children}</ThemeCtx.Provider>
  );
}

export function useTheme() {
  const ctx = useContext(ThemeCtx);
  if (!ctx) throw new Error("useTheme outside provider");
  return ctx;
}

export function ThemeToggle() {
  const { theme, toggle } = useTheme();
  const isDark = theme === "dark";
  return (
    <button
      onClick={toggle}
      aria-label={isDark ? "Switch to light mode" : "Switch to dark mode"}
      title={isDark ? "Switch to light mode" : "Switch to dark mode"}
      className="flex h-9 w-9 shrink-0 items-center justify-center rounded-full border border-zinc-300 bg-white text-zinc-700 hover:bg-zinc-100 dark:border-zinc-700 dark:bg-zinc-900 dark:text-zinc-300 dark:hover:bg-zinc-800"
    >
      {isDark ? (
        <svg
          width="16"
          height="16"
          viewBox="0 0 24 24"
          fill="none"
          stroke="currentColor"
          strokeWidth="2"
          strokeLinecap="round"
          strokeLinejoin="round"
        >
          <circle cx="12" cy="12" r="4" />
          <path d="M12 2v2" />
          <path d="M12 20v2" />
          <path d="m4.93 4.93 1.41 1.41" />
          <path d="m17.66 17.66 1.41 1.41" />
          <path d="M2 12h2" />
          <path d="M20 12h2" />
          <path d="m6.34 17.66-1.41 1.41" />
          <path d="m19.07 4.93-1.41 1.41" />
        </svg>
      ) : (
        <svg
          width="16"
          height="16"
          viewBox="0 0 24 24"
          fill="none"
          stroke="currentColor"
          strokeWidth="2"
          strokeLinecap="round"
          strokeLinejoin="round"
        >
          <path d="M12 3a6 6 0 0 0 9 9 9 9 0 1 1-9-9Z" />
        </svg>
      )}
    </button>
  );
}
