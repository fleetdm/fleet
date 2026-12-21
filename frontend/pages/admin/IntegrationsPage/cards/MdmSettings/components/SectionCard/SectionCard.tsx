import classnames from "classnames";
import React from "react";

import Card from "components/Card";
import Icon from "components/Icon";
import { IconNames } from "components/icons";

const baseClass = "section-card";

interface ISectionCardProps {
  children: React.ReactNode;
  header?: React.ReactNode;
  iconName?: IconNames;
  cta?: JSX.Element;
  className?: string;
}

const SectionCard = ({
  children,
  header,
  iconName,
  cta,
  className,
}: ISectionCardProps) => {
  const cardClasses = classnames(baseClass, className);

  return (
    <Card className={cardClasses} color="grey">
      <div
        className={classnames(`${baseClass}__content-wrapper`, {
          [`${baseClass}__content-wrapper--with-header`]: !!header,
        })}
      >
        {iconName && <Icon name={iconName} />}
        <div className={`${baseClass}__content`}>
          {header && <h3>{header}</h3>}
          {children}
        </div>
      </div>
      {cta && <div className={`${baseClass}__cta`}>{cta}</div>}
    </Card>
  );
};

export default SectionCard;
