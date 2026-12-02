import classnames from "classnames";
import React, { useEffect, useState } from "react";

import Spinner from "components/Spinner";

const baseClass = "page-loading-spinner";

// Only show a spinner when the wait is noticeable.
const SHOW_AFTER_MS = 400;
// A new instance that renders while another is still mounted, or soon after
// one unmounts, is the same wait handed off (route chunk → page → page data),
// so it keeps the same clock.
const HANDOFF_MS = 150;

let waitStartedAt = 0;
let lastUnmountedAt = -Infinity;
let mountedCount = 0;

/**
 * The one spinner shown while a page loads. Every stage of a page load renders
 * this same component in the same fixed spot, and consecutive instances share
 * one clock, so the hand-off between stages is invisible and only one spinner
 * is ever seen.
 */
const PageLoadingSpinner = (): JSX.Element | null => {
  const [startedAt] = useState(() => {
    const now = performance.now();
    if (mountedCount === 0 && now - lastUnmountedAt > HANDOFF_MS) {
      waitStartedAt = now;
    }
    return waitStartedAt;
  });
  const [visible, setVisible] = useState(
    () => performance.now() - startedAt >= SHOW_AFTER_MS
  );
  // A hand-off to an already visible spinner appears instantly, not faded.
  const [continued] = useState(visible);

  useEffect(() => {
    if (visible) return undefined;
    const id = setTimeout(
      () => setVisible(true),
      SHOW_AFTER_MS - (performance.now() - startedAt)
    );
    return () => clearTimeout(id);
  }, [visible, startedAt]);

  useEffect(() => {
    mountedCount += 1;
    return () => {
      mountedCount -= 1;
      lastUnmountedAt = performance.now();
    };
  }, []);

  if (!visible) return null;

  // A negative delay keeps the rotation in phase across instances.
  const elapsed = Math.round(performance.now() - startedAt);
  return (
    <div
      className={classnames(baseClass, { [`${baseClass}--fade`]: !continued })}
      style={
        { "--page-spinner-offset": `-${elapsed}ms` } as React.CSSProperties
      }
    >
      <Spinner delay={0} centered={false} />
    </div>
  );
};

export default PageLoadingSpinner;
