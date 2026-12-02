import { RefObject, useEffect, useRef, useState } from "react";

// How long a tab waits for its data before fading in anyway.
const TAB_HOLD_CAP_MS = 2000;
// Quiet period after the last request so chained requests count as one wait.
const TAB_SETTLE_MS = 150;
// Queries start in the new tab's first effects; if none has started by now,
// the tab's data was cached and there's nothing to wait for.
const TAB_NO_FETCH_MS = 100;
const TAB_FADE_MS = 300;

// react-tabs panels toggle this class on an existing element; tab pages that
// route their tabs, and side navs, remount a keyed wrapper matching the selector.
const SELECTED_PANEL_CLASS = "react-tabs__tab-panel--selected";
const ROUTED_TAB_SELECTOR =
  ".tab-nav-routed-content, .tab-nav-routed-content__fade, .side-nav__card-container";

interface IHeldTab {
  el: HTMLElement;
  sawFetch: boolean;
}

/**
 * After the page entrance, keeps newly selected tab content invisible until
 * its data settles, then fades it in (opacity only), so a tab appears once
 * instead of popping in piece by piece. Returns whether a tab is being held,
 * so the caller can show the shared loading spinner.
 */
const useTabContentFade = (
  rootRef: RefObject<HTMLElement>,
  active: boolean,
  fetchingCount: number
): boolean => {
  const [holding, setHolding] = useState(false);
  const held = useRef<IHeldTab | null>(null);

  const reveal = () => {
    const tab = held.current;
    held.current = null;
    setHolding(false);
    if (!tab) return;
    tab.el.style.opacity = "";
    const reduceMotion = window.matchMedia?.("(prefers-reduced-motion: reduce)")
      ?.matches;
    if (!reduceMotion && tab.el.animate) {
      tab.el.animate([{ opacity: 0 }, { opacity: 1 }], {
        duration: TAB_FADE_MS,
        easing: "ease-out",
      });
    }
  };

  useEffect(() => {
    const root = rootRef.current;
    if (!active || !root) return undefined;

    const hold = (el: HTMLElement) => {
      if (held.current?.el === el) return;
      if (held.current) reveal();
      // Tab containers carry their own CSS fade-in, and a running animation
      // overrides inline opacity, so it would show the tab before its data.
      // Left off after reveal too, or clearing it would replay that fade.
      el.style.animation = "none";
      el.style.opacity = "0";
      held.current = { el, sawFetch: false };
      setHolding(true);
    };

    const observer = new MutationObserver((mutations) => {
      mutations.forEach((m) => {
        if (m.type === "attributes") {
          const el = m.target as HTMLElement;
          const wasSelected = (m.oldValue || "").includes(SELECTED_PANEL_CLASS);
          if (!wasSelected && el.classList.contains(SELECTED_PANEL_CLASS)) {
            hold(el);
          }
          return;
        }
        m.addedNodes.forEach((node) => {
          if (!(node instanceof HTMLElement)) return;
          const routed = node.matches(ROUTED_TAB_SELECTOR)
            ? node
            : node.querySelector<HTMLElement>(ROUTED_TAB_SELECTOR);
          if (routed) hold(routed);
        });
      });
    });
    observer.observe(root, {
      subtree: true,
      childList: true,
      attributes: true,
      attributeFilter: ["class"],
      attributeOldValue: true,
    });
    return () => {
      observer.disconnect();
      reveal();
    };
    // reveal only touches refs and a state setter.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [active, rootRef]);

  useEffect(() => {
    if (!holding || !held.current) return undefined;
    if (fetchingCount > 0) {
      held.current.sawFetch = true;
      return undefined;
    }
    const settle = setTimeout(
      reveal,
      held.current.sawFetch ? TAB_SETTLE_MS : TAB_NO_FETCH_MS
    );
    return () => clearTimeout(settle);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [fetchingCount, holding]);

  useEffect(() => {
    if (!holding) return undefined;
    const cap = setTimeout(reveal, TAB_HOLD_CAP_MS);
    return () => clearTimeout(cap);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [holding]);

  return holding;
};

export default useTabContentFade;
