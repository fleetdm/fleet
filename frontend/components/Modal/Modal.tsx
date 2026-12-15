import classnames from "classnames";
import React, { useCallback, useEffect, useId, useRef, useState } from "react";

import Button from "components/buttons/Button/Button";

const baseClass = "modal";
const CLOSE_ANIMATION_MS = 100;

// Shared stack of visible modal containers. Only the topmost one handles Tab,
// so stacked dialogs (two mounted at once, or one CSS-hidden under another)
// don't fight each other for focus.
const focusTrapStack: HTMLDivElement[] = [];

type ModalWidth = "medium" | "large" | "xlarge" | "auto";
//                  650px    800px      850px      auto

export interface IModalProps {
  title: string | JSX.Element;
  children: React.ReactNode;
  onExit: () => void;
  /** Called when the user presses Enter. Avoid using this on modals that
   * contain forms or other elements where Enter has
   * its own meaning — it will conflict with keyboard navigation. */
  onEnter?: () => void;
  /**     medium 650px, large 800px, xlarge 850px, auto auto-width
   * @default "medium"
   */
  width?: ModalWidth;
  /**    isHidden can be set true to hide the modal when opening another modal
   * @default false
   */
  isHidden?: boolean;
  /**    isLoading can be set true to enable targeting elements by loading state
   * @default false
   */
  isLoading?: boolean;
  /** `isContentDisabled` can be set to true to display the modal content as disabled.
   * At the moment this will place an overlay over the modal content and make it
   * unclickable. The top right will not be disabled and will still be clickable.
   *
   * @default false
   */
  isContentDisabled?: boolean;
  /** `disableClosingModal` can be set to disable the users ability to manually
   * close the modal.
   * @default false
   * */
  disableClosingModal?: boolean;
  className?: string;
}

const FOCUSABLE_SELECTOR = [
  "a[href]",
  "button:not([disabled])",
  "input:not([disabled])",
  "select:not([disabled])",
  "textarea:not([disabled])",
  '[tabindex]:not([tabindex="-1"])',
].join(",");

// Assumes visibility:hidden lives on the modal background, not the container.
// Moving it to the container would make the walker below miss the hidden
// state and report focusables as visible.
const getFocusable = (container: HTMLElement): HTMLElement[] => {
  const nodes = container.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR);
  return Array.from(nodes).filter((el) => {
    // Native controls can opt out of Tab navigation via tabIndex=-1
    // (e.g. react-select's hidden sentinel input).
    if (el.tabIndex < 0) return false;
    // Catches disabled buttons/inputs with [tabindex=0] (which match the
    // tabindex selector) and controls inside fieldset[disabled] (whose own
    // disabled attribute isn't set but inherit disabled state).
    if (el.matches(":disabled")) return false;
    // Walk ancestors up to the container: display:none / visibility:hidden
    // set higher up doesn't propagate into the element's own computed style.
    let node: HTMLElement | null = el;
    while (node) {
      const style = window.getComputedStyle(node);
      if (style.display === "none" || style.visibility === "hidden") {
        return false;
      }
      if (node === container) break;
      node = node.parentElement;
    }
    return true;
  });
};

const Modal = ({
  title,
  children,
  onExit,
  onEnter,
  width = "medium",
  isHidden = false,
  isLoading = false,
  isContentDisabled = false,
  disableClosingModal = false,
  className,
}: IModalProps): JSX.Element => {
  const isDownOnBackgroundRef = useRef(false);
  const isFormDirtyRef = useRef(false);
  const containerRef = useRef<HTMLDivElement>(null);
  // Tracks whether this modal was ever un-hidden. Hidden-only siblings
  // (ScriptModalGroup) must not restore focus on unmount.
  const wasVisibleRef = useRef(false);
  // Captured during render so we grab the opener BEFORE any descendant
  // autofocus (child mount effects) steals the active element.
  const triggerRef = useRef<HTMLElement | null>(
    document.activeElement as HTMLElement | null
  );
  const [isClosing, setIsClosing] = useState(false);
  const isClosingRef = useRef(false);
  const titleId = useId();

  const handleClose = useCallback(() => {
    if (isClosingRef.current) return;
    isClosingRef.current = true;
    setIsClosing(true);
    setTimeout(() => {
      onExit();
    }, CLOSE_ANIMATION_MS);
  }, [onExit]);

  useEffect(() => {
    // An open dropdown menu takes Escape for itself. Read its state in capture,
    // before react-select closes the menu, and close in bubble so children
    // that stop Escape still keep the modal open.
    let isMenuOpen = false;
    const readMenuState = (e: KeyboardEvent) => {
      const { target } = e;
      isMenuOpen =
        target instanceof Element &&
        !!containerRef.current?.contains(target) &&
        !!target.closest('[aria-expanded="true"]');
    };
    const closeWithEscapeKey = (e: KeyboardEvent) => {
      if (e.key === "Escape" && !isMenuOpen) {
        handleClose();
      }
    };

    if (!disableClosingModal && !isHidden) {
      document.addEventListener("keydown", readMenuState, true);
      document.addEventListener("keydown", closeWithEscapeKey);
    }

    return () => {
      if (!disableClosingModal && !isHidden) {
        document.removeEventListener("keydown", readMenuState, true);
        document.removeEventListener("keydown", closeWithEscapeKey);
      }
    };
  }, [disableClosingModal, isHidden, handleClose]);

  useEffect(() => {
    if (isHidden) return undefined;
    const closeOrSaveWithEnterKey = (event: KeyboardEvent) => {
      if (event.code !== "Enter" && event.code !== "NumpadEnter") return;
      // Holding Enter on the opener would otherwise confirm on auto-repeat.
      // A control such as react-select already handled this Enter.
      if (event.repeat || event.defaultPrevented) return;
      // Focus can still sit on the opener outside the modal.
      const control =
        event.target instanceof Element &&
        event.target.closest("button, a, textarea");
      if (control && containerRef.current?.contains(control)) return;
      if (onEnter) {
        event.preventDefault();
        onEnter();
        return;
      }
      // Fallback: close on Enter when the dialog container itself has focus
      // (the initial focus target). Preserves pre-trap muscle memory, where
      // Enter on the still-focused opener re-toggled a modal closed. Only
      // when focus is on the container, so inputs and buttons keep normal
      // Enter behavior.
      if (
        !disableClosingModal &&
        document.activeElement === containerRef.current
      ) {
        event.preventDefault();
        handleClose();
      }
    };

    document.addEventListener("keydown", closeOrSaveWithEnterKey);
    return () => {
      document.removeEventListener("keydown", closeOrSaveWithEnterKey);
    };
  }, [onEnter, isHidden, disableClosingModal, handleClose]);

  useEffect(() => {
    const onWindowBlur = () => {
      isDownOnBackgroundRef.current = false;
    };
    window.addEventListener("blur", onWindowBlur);
    return () => {
      window.removeEventListener("blur", onWindowBlur);
    };
  }, []);

  useEffect(() => {
    const { body, documentElement } = document;
    // A stacked modal would measure the already-hidden scrollbar as 0.
    if (!body.classList.contains("modal-open")) {
      const scrollbarWidth = window.innerWidth - documentElement.clientWidth;
      // Takes the place of the scrollbar that overflow: hidden removes, so the
      // page doesn't widen. Inline to win over the command palette's scroll lock.
      body.style.paddingRight = `${scrollbarWidth}px`;
      body.classList.add("modal-open");
    }
    return () => {
      // By cleanup time this modal's own background node is already
      // detached, so only unlock scroll once none remain.
      if (document.querySelectorAll(`.${baseClass}__background`).length === 0) {
        body.classList.remove("modal-open");
        body.style.removeProperty("padding-right");
      }
    };
  }, []);

  // Restore focus to the opener once, on unmount. Local copy because
  // triggerRef is set once during initial render and never reassigned,
  // but exhaustive-deps can't prove that for a ref read in cleanup.
  useEffect(() => {
    const trigger = triggerRef.current;
    return () => {
      // A hidden-only modal (ScriptModalGroup siblings) never owned focus,
      // so restoring would yank focus off the still-mounted visible dialog.
      // A visible modal (even one stacked above another) owned focus and
      // must restore to its own trigger (e.g. AutomationsModal "Preview
      // calendar event" returns to the Preview button inside Automations).
      if (!wasVisibleRef.current) return;
      if (trigger && document.body.contains(trigger)) {
        trigger.focus();
      }
    };
  }, []);

  // Initial focus: skipped while hidden (ScriptModalGroup mounts multiple
  // dialogs at once); re-applied when a hidden dialog becomes visible. Yields
  // to any descendant that has already autofocused itself (InputField,
  // Button autofocus, isContentDisabled close button).
  useEffect(() => {
    if (isHidden) return;
    const container = containerRef.current;
    if (!container) return;
    if (container.contains(document.activeElement)) return;
    // Focus the dialog container itself (tabIndex=-1). SR announces the
    // dialog via aria-labelledby. Keeps the document-level onEnter listener
    // in charge of Enter: landing on an interactive child would let native
    // Enter activation beat onEnter and, for the header Close button, close
    // the dialog instead of running the caller's CTA.
    container.focus();
    // isContentDisabled is a dep so a modal that mounts with it set still
    // yields to the close button's autofocus prop (checked via the guard
    // above), and so the effect re-evaluates if a caller ever drives the
    // flag between renders.
  }, [isHidden, isContentDisabled]);

  useEffect(() => {
    if (isHidden) return undefined;
    const container = containerRef.current;
    if (!container) return undefined;

    wasVisibleRef.current = true;
    focusTrapStack.push(container);

    const trapFocus = (e: KeyboardEvent) => {
      if (e.key !== "Tab") return;
      // Drop orphaned entries left by crashed renders or strict-mode remounts
      // so a stale node at the top doesn't make every new modal think a
      // higher dialog exists and silently stop trapping Tab.
      while (
        focusTrapStack.length > 0 &&
        !document.body.contains(focusTrapStack[focusTrapStack.length - 1])
      ) {
        focusTrapStack.pop();
      }
      // Only the topmost visible modal handles Tab, so background dialogs
      // don't pull focus out of a stacked dialog on top.
      if (focusTrapStack[focusTrapStack.length - 1] !== container) return;

      const active = document.activeElement as HTMLElement | null;

      // Focus is outside our container: yield to higher dialogs or portaled
      // menus, otherwise pull focus back in. Must run before the empty-
      // focusables fallback so a childless modal (e.g. FileProgressModal)
      // doesn't block Tab inside the command palette above it.
      if (!container.contains(active)) {
        // Another modal dialog above us (e.g. the command palette, which
        // wraps Radix Dialog with aria-modal="true").
        if (active?.closest('[aria-modal="true"]')) return;
        // react-select menus (ActionsDropdown, DropdownWrapper,
        // SingleSelectDropdown) portal their options to document.body when
        // inside tables. Let the menu's own handlers manage Tab.
        if (active?.closest('[role="listbox"], [role="option"]')) return;
        e.preventDefault();
        const focusables = getFocusable(container);
        (focusables[0] ?? container).focus();
        return;
      }

      const focusables = getFocusable(container);
      if (focusables.length === 0) {
        e.preventDefault();
        container.focus();
        return;
      }

      const first = focusables[0];
      const last = focusables[focusables.length - 1];

      // Container itself holds focus (initial focus target, tabIndex=-1):
      // native Tab won't move off it, so pick a boundary explicitly.
      // Descendants outside the Tab sequence (SR-announcement headings,
      // Chrome's auto-focusable scrollable divs) fall through so native Tab
      // advances to the next real tabbable; if that takes focus outside the
      // container, the branch above pulls it back on the next keypress.
      if (active === container) {
        e.preventDefault();
        (e.shiftKey ? last : first).focus();
        return;
      }

      if (e.shiftKey && active === first) {
        e.preventDefault();
        last.focus();
      } else if (!e.shiftKey && active === last) {
        e.preventDefault();
        first.focus();
      }
    };

    document.addEventListener("keydown", trapFocus);
    return () => {
      document.removeEventListener("keydown", trapFocus);
      const idx = focusTrapStack.indexOf(container);
      if (idx !== -1) focusTrapStack.splice(idx, 1);
    };
  }, [isHidden]);

  const backgroundClasses = classnames(`${baseClass}__background`, {
    [`${baseClass}__hidden`]: isHidden,
    [`${baseClass}__closing`]: isClosing,
  });

  const modalContainerClasses = classnames(
    className,
    `${baseClass}__modal_container`,
    `${baseClass}__modal_container__${width}`,
    {
      [`${className}__loading`]: isLoading,
      [`${baseClass}__closing`]: isClosing,
    }
  );

  const contentWrapperClasses = classnames(`${baseClass}__content-wrapper`, {
    [`${baseClass}__content-wrapper-disabled`]: isContentDisabled,
  });

  const contentClasses = classnames(`${baseClass}__content`, {
    [`${baseClass}__content-disabled`]: isContentDisabled,
  });

  const handleBackgroundMouseDown = () => {
    isDownOnBackgroundRef.current = true;
  };

  const handleBackgroundMouseUp = () => {
    if (
      !disableClosingModal &&
      isDownOnBackgroundRef.current &&
      !isFormDirtyRef.current
    ) {
      handleClose();
    }
    isDownOnBackgroundRef.current = false;
  };

  const handleContainerMouseDown = (e: React.MouseEvent) => e.stopPropagation();

  const handleContainerMouseUp = (e: React.MouseEvent) => e.stopPropagation();

  const handleContainerInput = () => {
    isFormDirtyRef.current = true;
  };

  const handleContainerClick = (e: React.MouseEvent) => {
    const target = e.target as HTMLElement;
    const isCheckbox =
      target instanceof HTMLInputElement && target.type === "checkbox";
    const isToggle = !!target.closest('button[role="switch"]');
    if (isCheckbox || isToggle) {
      isFormDirtyRef.current = true;
    }
  };

  return (
    <div
      className={backgroundClasses}
      style={
        {
          "--modal-close-duration": `${CLOSE_ANIMATION_MS}ms`,
        } as React.CSSProperties
      }
      onMouseDown={handleBackgroundMouseDown}
      onMouseUp={handleBackgroundMouseUp}
    >
      {/* Handlers here are stopPropagation shims for the click-outside-to-close
          overlay above, not user-facing interactions on the dialog itself. */}
      {/* eslint-disable-next-line jsx-a11y/no-noninteractive-element-interactions */}
      <div
        ref={containerRef}
        className={modalContainerClasses}
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
        tabIndex={-1} // Make focusable
        onMouseDown={handleContainerMouseDown}
        onMouseUp={handleContainerMouseUp}
        onInput={handleContainerInput}
        onClick={handleContainerClick}
      >
        <div className={`${baseClass}__header`}>
          <span id={titleId}>{title}</span>
          {!disableClosingModal && (
            <div className={`${baseClass}__ex`}>
              <Button
                variant="subdued"
                icon="close"
                ariaLabel="Close dialog"
                onClick={handleClose}
                autofocus={isContentDisabled}
              />
            </div>
          )}
        </div>
        <div className={contentWrapperClasses}>
          {isContentDisabled && (
            <div className={`${baseClass}__disabled-overlay`} />
          )}
          <div className={contentClasses}>{children}</div>
        </div>
      </div>
    </div>
  );
};

export default Modal;
