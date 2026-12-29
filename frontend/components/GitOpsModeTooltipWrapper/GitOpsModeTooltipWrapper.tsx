import classnames from "classnames";
import { uniqueId } from "lodash";
import React, { useLayoutEffect, useMemo, useRef, useState } from "react";
import { Tooltip as ReactTooltip5 } from "react-tooltip-5";

import { ITooltipWrapper } from "components/TooltipWrapper/TooltipWrapper";
import useGitOpsMode from "hooks/useGitOpsMode";
import { IGitOpsExceptions } from "interfaces/config";
import { getGitOpsModeTipContent } from "utilities/helpers";

interface IGitOpsModeTooltipWrapper {
  renderChildren: (disableChildren?: boolean) => React.ReactNode;
  /** Position left is used for forms partially disabled by gitops mode (e.g. settings/organization/advanced) */
  position?: ITooltipWrapper["position"];
  tipOffset?: ITooltipWrapper["tipOffset"];
  fixedPositionStrategy?: ITooltipWrapper["fixedPositionStrategy"];
  // When specified, the wrapper checks the exception for this entity type.
  // If the entity is excepted, children remain enabled even in GitOps mode.
  entityType?: keyof IGitOpsExceptions;
  /** Set to true when wrapping an input/dropdown or a group of them that must stretch to the
   *  full form width. By default the wrapper hugs its content so the tooltip centers on the
   *  control; inputs opt back into full width. */
  isInputField?: boolean;
  /** Keeps the children disabled in GitOps mode but hides this tooltip, for controls that
   *  already explain a more basic reason they're disabled (e.g. MDM is off). */
  disableTooltip?: boolean;
  /** Same as TooltipWrapper's: positions the tooltip against the first descendant matching
   *  this selector, while hovering anywhere in the wrapped content opens it. */
  anchorChildSelector?: string;
  /** Rendered below the standard GitOps mode tip content. */
  additionalTipContent?: React.ReactNode;
}

const baseClass = "gitops-mode-tooltip-wrapper";

// The label/control row of a wrapped FormField. FormField renders the label as a
// direct-child <label> for inputs/dropdowns, and a checkbox's control row is also a
// direct-child <label>. The help text is a <span class="form-field__help-text"> and is
// intentionally never matched, so the tooltip anchors at the label rather than the
// geometric center of label + input + help text.
const FIRST_ROW_PARTS = [".form-field__label", ".form-field > label"];

const GitOpsModeTooltipWrapper = ({
  position = "top",
  tipOffset,
  renderChildren,
  fixedPositionStrategy,
  entityType,
  isInputField = false,
  disableTooltip = false,
  anchorChildSelector,
  additionalTipContent,
}: IGitOpsModeTooltipWrapper) => {
  const { gitOpsModeEnabled, repoURL } = useGitOpsMode(entityType);

  const wrapperRef = useRef<HTMLSpanElement>(null);
  const [hasSingleFieldRow, setHasSingleFieldRow] = useState(false);
  // Prefix makes this a valid CSS id selector (lodash uniqueId returns a bare number).
  const wrapperId = useMemo(() => uniqueId(`${baseClass}-`), []);
  const [isGroupHovered, setIsGroupHovered] = useState(false);
  const groupHoverTimer = useRef<number>();

  useLayoutEffect(() => {
    // Only re-anchor when the wrapped content is a single FormField (its root element is the
    // `.form-field`, as rendered by Checkbox/InputField/Dropdown) with exactly one label
    // row. Groups (e.g. a fieldset of radios + a checkbox wrapped in a div) and non-field
    // content (buttons, icon rows) keep whole-wrapper anchoring so hovering anywhere still
    // shows the tooltip.
    const root = wrapperRef.current?.firstElementChild;
    const rows = wrapperRef.current?.querySelectorAll(
      FIRST_ROW_PARTS.join(", ")
    );
    setHasSingleFieldRow(!!root?.matches(".form-field") && rows?.length === 1);
  }, []);

  if (!gitOpsModeEnabled) {
    return <>{renderChildren()}</>;
  }

  if (disableTooltip) {
    return <>{renderChildren(true)}</>;
  }

  const tipContent = (
    <div className={`${baseClass}__tooltip-content`}>
      {repoURL && getGitOpsModeTipContent(repoURL)}
      {additionalTipContent && (
        <span className={`${baseClass}__additional-tip-content`}>
          {additionalTipContent}
        </span>
      )}
    </div>
  );

  // Hug the wrapped content (buttons, checkboxes, groups) so the tooltip centers on the visible
  // control instead of the full-width form row. Inputs/dropdowns opt back into full width.
  const wrapperClass = classnames(baseClass, {
    [`${baseClass}--inputfield`]: isInputField,
    [`${baseClass}--hug`]: !isInputField,
  });

  // Anchor to the field's first row so the arrow points at the label regardless of input,
  // help-text, or tooltip-content height. Falls back to the whole wrapper otherwise,
  // preserving the previous centered, hover-anywhere behavior.
  let anchorSelect = `#${wrapperId}`;
  if (anchorChildSelector) {
    anchorSelect = anchorChildSelector
      .split(",")
      .map((s) => `#${wrapperId} ${s.trim()}`)
      .join(", ");
  } else if (hasSingleFieldRow) {
    anchorSelect = FIRST_ROW_PARTS.map((part) => `#${wrapperId} ${part}`).join(
      ", "
    );
  }

  const onGroupHover = (open: boolean) => {
    window.clearTimeout(groupHoverTimer.current);
    groupHoverTimer.current = window.setTimeout(
      () => setIsGroupHovered(open),
      250
    );
  };

  return (
    <span
      ref={wrapperRef}
      id={wrapperId}
      className={wrapperClass}
      onMouseEnter={anchorChildSelector ? () => onGroupHover(true) : undefined}
      onMouseLeave={anchorChildSelector ? () => onGroupHover(false) : undefined}
    >
      {renderChildren(true)}
      <ReactTooltip5
        className={`${baseClass}__tip-text`}
        anchorSelect={anchorSelect}
        place={position}
        // This wrapper always renders an arrow. A 5px offset leaves no gap between the
        // arrow and a button (e.g. "Add certificate authority"), so non-field content
        // gets extra clearance. Field tooltips anchor to the label row and read fine at 5.
        offset={tipOffset ?? (hasSingleFieldRow ? 5 : 8)}
        opacity={1}
        disableStyleInjection
        clickable
        delayShow={250}
        delayHide={250}
        isOpen={anchorChildSelector ? isGroupHovered : undefined}
        // Without this, hovering another matching row re-anchors the tooltip there.
        imperativeModeOnly={!!anchorChildSelector}
        positionStrategy={fixedPositionStrategy ? "fixed" : "absolute"}
      >
        {tipContent}
      </ReactTooltip5>
    </span>
  );
};

export default GitOpsModeTooltipWrapper;
