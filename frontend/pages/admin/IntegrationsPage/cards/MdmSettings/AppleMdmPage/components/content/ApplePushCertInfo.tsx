import React from "react";

import Button from "components/buttons/Button";
import { IMdmApple } from "interfaces/mdm";
import { readableDate } from "utilities/helpers";

interface IApplePushCertInfoProps {
  baseClass: string;
  appleAPNInfo: IMdmApple;
  orgName: string;
  serverUrl: string;
  onClickRenew: () => void;
  onClickTurnOff: () => void;
}
const ApplePushCertInfo = ({
  baseClass,
  appleAPNInfo,
  orgName,
  serverUrl,
  onClickRenew,
  onClickTurnOff,
}: IApplePushCertInfoProps) => {
  return (
    <>
      <dl className={`${baseClass}__page-content ${baseClass}__apc-info`}>
        <div>
          <dt>Common name (CN)</dt>
          <dd>{appleAPNInfo.common_name}</dd>
        </div>
        <div>
          <dt>Organization name</dt>
          <dd>{orgName}</dd>
        </div>
        <div>
          <dt>MDM server URL</dt>
          <dd>{serverUrl}</dd>
        </div>
        <div>
          <dt>Renew date</dt>
          <dd>{readableDate(appleAPNInfo.renew_date)}</dd>
        </div>
      </dl>
      {appleAPNInfo.managed_in_server_config ? (
        <p>
          This certificate is managed in the Fleet server configuration. Renew
          it in Apple Push Certificates Portal and restart Fleet with the new
          certificate.
        </p>
      ) : (
        <div className={`${baseClass}__apns-button-wrap`}>
          <Button variant="secondary" onClick={onClickTurnOff}>
            Turn off MDM
          </Button>
          <Button className="save-loading" onClick={onClickRenew}>
            Renew certificate
          </Button>
        </div>
      )}
    </>
  );
};

export default ApplePushCertInfo;
