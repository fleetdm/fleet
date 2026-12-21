import classnames from "classnames";
import React, { useMemo, useRef, useState } from "react";
import Select, {
  GroupBase,
  SelectInstance,
  components,
  MenuProps,
} from "react-select-5";

import Icon from "components/Icon";
import Spinner from "components/Spinner";
import TooltipTruncatedText from "components/TooltipTruncatedText";
import { ILabel } from "interfaces/label";
import {
  hasPlatformTypeIcon,
  isPlatformLabelNameFromAPI,
  PLATFORM_LABEL_DISPLAY_NAMES,
  PLATFORM_TYPE_ICONS,
} from "utilities/constants";

import CustomDropdownIndicator from "../CustomDropdownIndicator";
import CustomLabelGroupHeading from "../CustomLabelGroupHeading";

import { createDropdownOptions, IEmptyOption, IGroupOption } from "./helpers";

// Extending the react-select module to add custom props we need for our custom
// group heading. More info here:
// https://react-select.com/typescript#custom-select-props
declare module "react-select-5/dist/declarations/src/Select" {
  export interface Props<
    Option,
    IsMulti extends boolean,
    Group extends GroupBase<Option>
  > {
    labelQuery?: string;
    canAddNewLabels?: boolean;
    onAddLabel?: () => void;
    onChangeLabelQuery?: (event: React.ChangeEvent<HTMLInputElement>) => void;
    onClickLabelSearchInput?: React.MouseEventHandler<HTMLInputElement>;
    onBlurLabelSearchInput?: React.FocusEventHandler<HTMLInputElement>;
  }
}

const baseClass = "label-filter-select";

/** A custom option label to show in the dropdown. Only used in this dropdown
 * component. You will find focus and blur handlers in this component to help
 * solve the problem of changing focus between the select dropdown and the
 * label search input. */
const formatOptionLabel = (data: ILabel | IEmptyOption) => {
  const isLabel = "display_text" in data;
  const isPlatform = isLabel && data.type === "platform";

  let displayText = isLabel ? data.display_text : data.label;

  // the display names for platform options are slightly different then the display_text
  // property, so we get the correct display name here
  if (isLabel && isPlatform) {
    if (isPlatformLabelNameFromAPI(data.display_text)) {
      displayText = PLATFORM_LABEL_DISPLAY_NAMES[data.display_text];
    }
  }

  return (
    <div className="option-label">
      {isLabel && hasPlatformTypeIcon(data.display_text) && (
        <Icon
          name={PLATFORM_TYPE_ICONS[data.display_text]}
          className="option-icon"
        />
      )}
      <TooltipTruncatedText
        className="option-label__text"
        value={displayText}
        fixedPositionStrategy
      />
    </div>
  );
};

const LoadingMenu = (
  props: MenuProps<ILabel | IEmptyOption, false, IGroupOption>
) => {
  return (
    <components.Menu {...props}>
      <div className={`${baseClass}__menu-loading`}>
        <Spinner />
      </div>
    </components.Menu>
  );
};

interface ILabelFilterSelectProps {
  labels: ILabel[];
  selectedLabel: ILabel | null;
  canAddNewLabels: boolean;
  className?: string;
  onChange: (labelId: ILabel) => void;
  onAddLabel: () => void;
  isLoading?: boolean;
  isDisabled?: boolean;
}

const LabelFilterSelect = ({
  labels,
  selectedLabel,
  canAddNewLabels,
  className,
  onChange,
  onAddLabel,
  isLoading = false,
  isDisabled = false,
}: ILabelFilterSelectProps) => {
  const [labelQuery, setLabelQuery] = useState("");

  // we need the Select to be a controlled component to enable our label input
  // to work correctly. menuIsOpen now becomes our single source of truth if
  // we want the menu to render open or closed.
  const [menuIsOpen, setMenuIsOpen] = useState(false);
  const isLabelSearchInputFocusedRef = useRef(false);
  const selectRef = useRef<
    SelectInstance<ILabel | IEmptyOption, false, IGroupOption>
  >(null);

  const options = useMemo(() => createDropdownOptions(labels, labelQuery), [
    labels,
    labelQuery,
  ]);

  const handleChange = (option: ILabel | IEmptyOption | null) => {
    if (option === null) return;
    if ("type" in option) {
      // typeof option === "ILabel"
      setLabelQuery("");
      selectRef.current?.blur();
      onChange(option);
    }
  };

  const toggleMenu = () => {
    menuIsOpen && selectRef.current?.blur();
    setMenuIsOpen(!menuIsOpen);
  };
  const onChangeLabelQuery = (event: React.ChangeEvent<HTMLInputElement>) => {
    // We need to stop the key presses propagation to prevent the dropdown from
    // picking up keypresses.
    event.stopPropagation();
    setLabelQuery(event.target.value);
  };

  const onBlur = () => {
    if (!isLabelSearchInputFocusedRef.current) {
      isLabelSearchInputFocusedRef.current = false;
      setMenuIsOpen(false);
    }
  };

  const onKeyDown = (e: React.KeyboardEvent) => {
    if (e.key === "Escape") {
      setMenuIsOpen(false);
      selectRef.current?.blur();
    } else if (e.key === "Tab" && !e.shiftKey) {
      // Allow tabbing out of the component
      setMenuIsOpen(false);
      selectRef.current?.blur();
    } else {
      setMenuIsOpen(true);
    }
  };

  const onClickLabelSearchInput = () => {
    isLabelSearchInputFocusedRef.current = true;
  };

  const onBlurLabelSearchInput = () => {
    isLabelSearchInputFocusedRef.current = false;
  };

  const getOptionLabel = (option: ILabel | IEmptyOption) => {
    if ("display_text" in option) {
      return option.display_text;
    }
    return option.label;
  };

  const getOptionValue = (option: ILabel | IEmptyOption) => {
    if ("id" in option) {
      return option.id.toString();
    }
    return option.label;
  };

  const classes = classnames(baseClass, className);

  const ValueContainer = ({ children, ...props }: any) => {
    return (
      components.ValueContainer && (
        <components.ValueContainer {...props}>
          {!!children && <Icon name="tag" className="filter-icon" />}
          {children}
        </components.ValueContainer>
      )
    );
  };

  return (
    <div className={classes} onClick={isDisabled ? undefined : toggleMenu}>
      <Select<ILabel | IEmptyOption, false, IGroupOption>
        ref={selectRef}
        name="input-filter-select"
        classNamePrefix={baseClass}
        defaultMenuIsOpen={false}
        placeholder="Filter by platform or label"
        aria-label="Filter by platform or label"
        value={selectedLabel}
        isSearchable={false}
        isDisabled={isDisabled}
        components={{
          GroupHeading: CustomLabelGroupHeading,
          DropdownIndicator: CustomDropdownIndicator,
          ValueContainer,
          Menu: isLoading ? LoadingMenu : components.Menu,
        }}
        onChange={handleChange}
        closeMenuOnSelect
        {...{
          menuIsOpen,
          options,
          formatOptionLabel,
          getOptionLabel,
          getOptionValue,
          labelQuery,
          canAddNewLabels,
          onKeyDown,
          onAddLabel,
          onBlur,
          onChangeLabelQuery,
          onClickLabelSearchInput,
          onBlurLabelSearchInput,
        }}
      />
    </div>
  );
};

export default LabelFilterSelect;
