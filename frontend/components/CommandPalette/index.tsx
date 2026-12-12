import React, {
  ComponentType,
  Suspense,
  useContext,
  useEffect,
  useState,
} from "react";

import { AppContext } from "context/app";

import { ICommandPaletteProps } from "./CommandPalette";

type CommandPaletteModule = { default: ComponentType<ICommandPaletteProps> };

let palettePromise: Promise<CommandPaletteModule> | undefined;

const loadPalette = () => {
  palettePromise =
    palettePromise ??
    import(/* webpackChunkName: "command-palette" */ "./CommandPalette").catch(
      // A missing chunk (e.g. a stale hash after a deploy) must not take the
      // layout down with it; the palette is just unavailable until reload.
      () => ({ default: () => null })
    );
  return palettePromise;
};

const LazyCommandPalette = React.lazy(loadPalette);

const isMacPlatform = () =>
  typeof navigator !== "undefined" &&
  /Mac|iPhone|iPad|iPod/i.test(navigator.platform);

const CommandPaletteLoader = () => {
  const { isNoAccess } = useContext(AppContext);
  const [requested, setRequested] = useState(false);
  const [loaded, setLoaded] = useState(false);
  const [openOnMount, setOpenOnMount] = useState(false);

  useEffect(() => {
    if (isNoAccess) return undefined;
    const request = () => setRequested(true);
    // Safari has no requestIdleCallback.
    if (typeof window.requestIdleCallback === "function") {
      const id = window.requestIdleCallback(request, { timeout: 3000 });
      return () => window.cancelIdleCallback(id);
    }
    const id = window.setTimeout(request, 1000);
    return () => window.clearTimeout(id);
  }, [isNoAccess]);

  useEffect(() => {
    if (!requested) return;
    loadPalette().then(() => setLoaded(true));
  }, [requested]);

  // Until the palette mounts and registers its own shortcuts, catch Cmd/Ctrl+K
  // here so a press while the chunk is loading still opens it.
  useEffect(() => {
    if (isNoAccess || loaded) return undefined;
    const onKeyDown = (e: KeyboardEvent) => {
      const correctModifier = isMacPlatform() ? e.metaKey : e.ctrlKey;
      if (!correctModifier || e.key.toLowerCase() !== "k") return;
      e.preventDefault();
      setOpenOnMount(true);
      setRequested(true);
    };
    document.addEventListener("keydown", onKeyDown);
    return () => document.removeEventListener("keydown", onKeyDown);
  }, [isNoAccess, loaded]);

  if (!requested) return null;

  return (
    <Suspense fallback={null}>
      <LazyCommandPalette defaultOpen={openOnMount} />
    </Suspense>
  );
};

export default CommandPaletteLoader;
