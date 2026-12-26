import classnames from "classnames";
import React from "react";
import { InjectedRouter } from "react-router";

import Icon from "components/Icon";

const baseClass = "arrow-link";

interface IArrowLinkProps {
  router: InjectedRouter;
  path: string;
  children: React.ReactNode;
  className?: string;
  disabled?: boolean;
}

const isPlainLeftClick = (e: React.MouseEvent) =>
  e.button === 0 && !e.metaKey && !e.altKey && !e.ctrlKey && !e.shiftKey;

/** A link to another page that looks like a subdued Button with a trailing
 * arrow, so it keeps native link actions such as opening in a new tab. */
const ArrowLink = ({
  router,
  path,
  children,
  className,
  disabled = false,
}: IArrowLinkProps) => {
  const onClick = (e: React.MouseEvent<HTMLAnchorElement>) => {
    if (disabled) {
      e.preventDefault();
      return;
    }
    // Leave modified clicks to the browser, as react-router's Link does.
    if (isPlainLeftClick(e)) {
      e.preventDefault();
      router.push(path);
    }
  };

  return (
    <a
      // Middle-click and "Open in new tab" skip onClick, so a disabled link
      // has no href; the role keeps it announced as a link without one.
      href={disabled ? undefined : path}
      role={disabled ? "link" : undefined}
      className={classnames(
        "button",
        "button--subdued",
        "button--with-icon",
        baseClass,
        className,
        { "button--disabled": disabled }
      )}
      aria-disabled={disabled || undefined}
      tabIndex={disabled ? -1 : undefined}
      onClick={onClick}
    >
      <div className="children-wrapper">
        {children}
        <Icon name="arrow" size="medium" color="ui-fleet-black-75" />
      </div>
    </a>
  );
};

export default ArrowLink;
