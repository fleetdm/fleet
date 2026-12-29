import React, { useContext } from "react";

import { renderAndroidManualEnrollmentDisabled } from "components/AddHostsModal/helpers";
import CustomLink from "components/CustomLink";
import InputField from "components/forms/fields/InputField";
import Radio from "components/forms/fields/Radio";
import { AppContext } from "context/app";
import PATHS from "router/paths";

import EnrollQrCode from "../EnrollQrCode";

type EnrollmentType = "workProfile" | "fullyManaged";

const generateUrl = (
  serverUrl: string,
  enrollSecret: string,
  enrollType: EnrollmentType
) => {
  const url = `${serverUrl}/enroll?enroll_secret=${encodeURIComponent(
    enrollSecret
  )}`;

  if (enrollType === "fullyManaged") {
    return `${url}&fully_managed=true`;
  }

  return url;
};

const baseClass = "android-panel";

interface IAndroidPanelProps {
  enrollSecret: string;
  isZeroTouchOnly: boolean;
}

const AndroidPanel = ({
  enrollSecret,
  isZeroTouchOnly,
}: IAndroidPanelProps) => {
  const {
    config,
    isAndroidMdmEnabledAndConfigured,
    isGlobalAdmin,
  } = useContext(AppContext);

  const [enrollmentType, setEnrollmentType] = React.useState<EnrollmentType>(
    "workProfile"
  );

  if (!config) return null;

  if (!isAndroidMdmEnabledAndConfigured) {
    return (
      <p>
        <CustomLink
          url={PATHS.ADMIN_INTEGRATIONS_MDM_ANDROID}
          text="Turn on Android MDM"
          emphasized
        />{" "}
        to enroll Android hosts.
      </p>
    );
  }

  if (isZeroTouchOnly) {
    return renderAndroidManualEnrollmentDisabled(isGlobalAdmin);
  }

  const url = generateUrl(
    config.server_settings.server_url,
    enrollSecret,
    enrollmentType
  );

  return (
    <div className={baseClass}>
      <form>
        <fieldset className="form-field">
          <Radio
            name="enrollmentType"
            id="workProfile"
            label="Personal (BYOD)"
            value="workProfile"
            checked={enrollmentType === "workProfile"}
            onChange={() => setEnrollmentType("workProfile")}
          />
          <Radio
            name="enrollmentType"
            id="fullyManaged"
            label="Company-owned (fully-managed)"
            value="fullyManaged"
            checked={enrollmentType === "fullyManaged"}
            onChange={() => setEnrollmentType("fullyManaged")}
          />
        </fieldset>
        <InputField
          label="Share this link with your end users:"
          enableCopy
          enableOpenInNewTab
          readOnly
          inputWrapperClass={`${baseClass}__enroll-link`}
          name="enroll-link"
          value={url}
        />
        {enrollmentType === "workProfile" && <EnrollQrCode url={url} />}
      </form>
    </div>
  );
};

export default AndroidPanel;
