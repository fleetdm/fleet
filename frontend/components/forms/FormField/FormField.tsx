import classnames from "classnames";
import { isEmpty } from "lodash";
import React from "react";
import { PlacesType } from "react-tooltip-5";

import CustomLinkSizeContext from "components/CustomLink/CustomLinkSizeContext";
import TooltipWrapper from "components/TooltipWrapper";
import { formatFleet5RemovalMessage } from "utilities/helpers";

// all form-field styles are defined in _global.scss, which apply here and elsewhere
const baseClass = "form-field";

export interface IFormFieldProps {
  children: JSX.Element;
  label: React.ReactNode;
  name: string;
  helpText?: React.ReactNode;
  type?: string;
  error?: React.ReactNode;
  className?: string;
  tooltip?: React.ReactNode;
  labelTooltipPosition?: PlacesType;
  disabled?: boolean;
}

const FormField = ({
  children,
  className,
  error,
  helpText,
  label,
  name,
  type,
  tooltip,
  labelTooltipPosition,
  disabled,
}: IFormFieldProps): JSX.Element => {
  const renderLabel = () => {
    const labelWrapperClasses = classnames(`${baseClass}__label`, {
      [`${baseClass}__label--error`]: Boolean(error),
      [`${baseClass}__label--disabled`]: disabled,
    });

    if (!label) {
      return false;
    }

    return (
      <label
        className={labelWrapperClasses}
        htmlFor={name}
        data-has-tooltip={!!tooltip}
      >
        {(error && (formatFleet5RemovalMessage(error, "default") ?? error)) ||
          (tooltip ? (
            <TooltipWrapper
              tipContent={tooltip}
              position={labelTooltipPosition}
              clickable={false} // Not block form behind tooltip
            >
              {label as string}
            </TooltipWrapper>
          ) : (
            <>{label}</>
          ))}
      </label>
    );
  };

  const renderHelpText = () => {
    if (helpText) {
      return (
        <span className={`${baseClass}__help-text`}>
          <CustomLinkSizeContext.Provider value="small">
            {helpText}
          </CustomLinkSizeContext.Provider>
        </span>
      );
    }

    return false;
  };

  const formFieldClass = classnames(
    baseClass,
    {
      [`${baseClass}--${type}`]: !isEmpty(type),
    },
    className
  );

  return (
    <div className={formFieldClass}>
      {renderLabel()}
      {children}
      {renderHelpText()}
    </div>
  );
};

export default FormField;
