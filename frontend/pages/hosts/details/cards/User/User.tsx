import classnames from "classnames";
import React from "react";

import Button from "components/buttons/Button";
import Card from "components/Card";
import CardHeader from "components/CardHeader";
import DataSet from "components/DataSet";
import TooltipWrapper from "components/TooltipWrapper";
import { IHostEndUser } from "interfaces/host";

import UserValue from "./components/UserValue";
import {
  generateChromeProfilesValues,
  generateUsernameValues,
  generateFullNameValues,
  generateGroupsValues,
  generateOtherEmailsValues,
} from "./helpers";

const baseClass = "user-card";

interface IUserProps {
  /** There will be at most 1 end user */
  endUsers: IHostEndUser[];
  canWriteEndUser?: boolean;
  canViewMyDeviceLink?: boolean;
  className?: string;
  onClickUpdateUser?: (
    e:
      | React.MouseEvent<HTMLButtonElement>
      | React.KeyboardEvent<HTMLButtonElement>
  ) => void;
  onClickMyDevice?: (
    e:
      | React.MouseEvent<HTMLButtonElement>
      | React.KeyboardEvent<HTMLButtonElement>
  ) => void;
  /** Opens the "View all" user modal. The button only renders when this is
   * set and the end user has custom IdP attributes. */
  onClickViewAll?: () => void;
}

const User = ({
  endUsers,
  canWriteEndUser = false,
  canViewMyDeviceLink = false,
  className,
  onClickUpdateUser,
  onClickMyDevice,
  onClickViewAll,
}: IUserProps) => {
  const classNames = classnames(baseClass, className);

  // though this code implies otherwise, there will be at most 1 end user
  const userNameDisplayValues = generateUsernameValues(endUsers);
  const chromeProfilesDisplayValues = generateChromeProfilesValues(endUsers);
  const otherEmailsDisplayValues = generateOtherEmailsValues(endUsers);

  const [writeButtonText, writeButtonIcon] = userNameDisplayValues.length
    ? ["Edit user", "pencil" as const]
    : ["Add user", "plus" as const];

  const endUser = endUsers[0];
  const showChromeProfiles = chromeProfilesDisplayValues.length > 0;
  const showOtherEmails = otherEmailsDisplayValues.length > 0;
  const userDepartment = [];
  if (endUser?.idp_department) {
    userDepartment.push(endUser.idp_department);
  }
  const userExternalId = [];
  if (endUser?.idp_id) {
    userExternalId.push(endUser.idp_id);
  }

  return (
    <Card className={classNames} paddingSize="xlarge">
      <div className={`${baseClass}__header`}>
        <CardHeader header="User" />
        <div className={`${baseClass}__header-actions`}>
          {canViewMyDeviceLink && (
            <Button
              variant="secondary"
              onClick={onClickMyDevice}
              size="small"
              icon="external-link"
              iconPosition="right"
            >
              My device
            </Button>
          )}
          {onClickViewAll && !!endUser?.idp_custom_attributes?.length && (
            <Button
              variant="secondary"
              onClick={onClickViewAll}
              size="small"
              ariaLabel="View all user attributes"
            >
              View all
            </Button>
          )}
          {canWriteEndUser && (
            <Button
              className={`${baseClass}__add-user-btn`}
              variant="secondary"
              onClick={onClickUpdateUser}
              size="small"
              icon={writeButtonIcon}
            >
              {writeButtonText}
            </Button>
          )}
        </div>
      </div>

      <div className={`${baseClass}__content`}>
        <DataSet
          title="Username (IdP)"
          value={<UserValue values={userNameDisplayValues} />}
        />

        <DataSet
          title={
            <TooltipWrapper
              tipContent={`This is the "givenName + familyName" from your IdP.`}
            >
              Full name (IdP)
            </TooltipWrapper>
          }
          value={<UserValue values={generateFullNameValues(endUsers)} />}
        />
        <DataSet
          title="Groups (IdP)"
          value={<UserValue values={generateGroupsValues(endUsers)} />}
        />
        <DataSet
          title={
            <TooltipWrapper
              tipContent={`This is the "department" collected from your IdP.`}
            >
              Department (IdP)
            </TooltipWrapper>
          }
          value={<UserValue values={userDepartment} />}
        />
        <DataSet
          title="External ID (IdP)"
          value={<UserValue values={userExternalId} />}
        />
        {showChromeProfiles && (
          <DataSet
            title="Google Chrome profiles"
            value={<UserValue values={chromeProfilesDisplayValues} />}
          />
        )}
        {showOtherEmails && (
          <DataSet
            title={
              <TooltipWrapper tipContent="Custom email added to the host via custom human-device mapping API.">
                Other emails
              </TooltipWrapper>
            }
            value={<UserValue values={generateOtherEmailsValues(endUsers)} />}
          />
        )}
      </div>
    </Card>
  );
};

export default User;
