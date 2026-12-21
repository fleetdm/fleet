import React from "react";

import Checkbox from "components/forms/fields/Checkbox";
import GitOpsModeTooltipWrapper from "components/GitOpsModeTooltipWrapper";
import SettingsSection from "pages/admin/components/SettingsSection";

import { IAdvancedSectionProps } from "../../Advanced";

const FeaturesSection = ({
  formData,
  onInputChange,
}: IAdvancedSectionProps) => {
  const { disableLiveQuery, enableProfileValidation } = formData;
  return (
    <SettingsSection title="Features">
      <GitOpsModeTooltipWrapper
        position="left"
        renderChildren={(disableChildren) => (
          <Checkbox
            disabled={disableChildren}
            onChange={() =>
              onInputChange({
                name: "disableLiveQuery",
                value: !disableLiveQuery,
              })
            }
            name="disableLiveQuery"
            value={!disableLiveQuery}
            labelTooltipContent={
              !disableChildren && (
                <>
                  When disabled, removes the ability to run live reports (ad hoc
                  reports executed via the UI or fleetctl).
                  <br />
                  <i>
                    (Default: <strong>On</strong>)
                  </i>
                </>
              )
            }
          >
            Live reports
          </Checkbox>
        )}
      />

      <GitOpsModeTooltipWrapper
        position="left"
        renderChildren={(disableChildren) => (
          <Checkbox
            disabled={disableChildren}
            onChange={() =>
              onInputChange({
                name: "enableProfileValidation",
                value: !enableProfileValidation,
              })
            }
            name="enableProfileValidation"
            value={enableProfileValidation}
            labelTooltipContent={
              !disableChildren && (
                <>
                  Currently supported for Apple and Windows configuration
                  profiles. When disabled, Fleet does not check that each
                  setting it recognizes has a value of the expected type.
                  <br />
                  <i>
                    (Default: <strong>On</strong>)
                  </i>
                </>
              )
            }
          >
            Profile validation
          </Checkbox>
        )}
      />
    </SettingsSection>
  );
};

export default FeaturesSection;
