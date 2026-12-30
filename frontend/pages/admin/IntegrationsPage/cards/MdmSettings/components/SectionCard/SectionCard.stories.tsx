/* eslint-disable @typescript-eslint/no-explicit-any */

import { Meta, StoryObj } from "@storybook/react";
import React from "react";

import createMockConfig from "__mocks__/configMock";
import { AppContext } from "context/app";
import { IMdmApple } from "interfaces/mdm";

import AppleAutomaticEnrollmentCard from "../AppleBusinessManagerSection/AppleAutomaticEnrollmentCard";
import VppCard from "../AppleBusinessManagerSection/VppCard";
import AndroidMdmCard from "../MdmSettingsSection/AndroidMdmCard";
import AppleMdmCard from "../MdmSettingsSection/AppleMdmCard";
import WindowsMdmCard from "../MdmSettingsSection/WindowsMdmCard";
import MicrosoftGraphCard from "../MicrosoftEntraSection/MicrosoftGraphCard";
import WindowsEnrollmentCard from "../MicrosoftEntraSection/WindowsAutomaticEnrollmentCard";

const noop = () => undefined;

const withMdmEnabled = (Story: React.ComponentType) => (
  <AppContext.Provider
    value={
      {
        isAndroidMdmEnabledAndConfigured: true,
        config: createMockConfig({
          mdm: { ...createMockConfig().mdm, windows_mdm_enabled: true },
        }),
      } as any
    }
  >
    <Story />
  </AppContext.Provider>
);

const Label = ({ children }: { children: React.ReactNode }) => (
  <p style={{ margin: "16px 0 4px", fontSize: 12, color: "#8b8fa2" }}>
    {children}
  </p>
);

// Every SectionCard consumer in MDM settings, in its icon state.
const Gallery = () => (
  <div>
    <Label>Apple MDM: turned on</Label>
    <AppleMdmCard
      appleAPNSInfo={{} as IMdmApple}
      errorData={null}
      turnOnAppleMdm={noop}
      viewDetails={noop}
    />
    <Label>Windows MDM: turned on</Label>
    <WindowsMdmCard turnOnWindowsMdm={noop} editWindowsMdm={noop} />
    <Label>Android MDM: turned on</Label>
    <AndroidMdmCard turnOffAndroidMdm={noop} editAndroidMdm={noop} />
    <Label>VPP: enabled</Label>
    <VppCard isAppleMdmOn isVppOn viewDetails={noop} />
    <Label>Apple automatic enrollment: configured</Label>
    <AppleAutomaticEnrollmentCard
      isAppleMdmOn
      configured
      onlyAllowAppleBusinessEnrollment={false}
      viewDetails={noop}
    />
    <Label>Windows enrollment: tenant added</Label>
    <WindowsEnrollmentCard windowsMdmEnabled tenantAdded onViewDetails={noop} />
    <Label>Microsoft Graph: connected</Label>
    <MicrosoftGraphCard
      credentialAdded
      credentialInvalid={false}
      onViewDetails={noop}
    />
    <Label>Microsoft Graph: invalid credential (error)</Label>
    <MicrosoftGraphCard
      credentialAdded
      credentialInvalid
      onViewDetails={noop}
    />
    <Label>Microsoft Graph: status unavailable (warning)</Label>
    <MicrosoftGraphCard
      credentialAdded
      credentialInvalid={false}
      credentialStatusUnavailable
      onViewDetails={noop}
    />
  </div>
);

const meta: Meta<typeof Gallery> = {
  title: "Pages/Integrations/SectionCard icon states",
  component: Gallery,
  decorators: [withMdmEnabled],
};

export default meta;

type Story = StoryObj<typeof Gallery>;

export const MdmSettingsCards: Story = {
  name: "MDM settings cards",
};

export const MdmSettingsCardsNarrow: Story = {
  name: "MDM settings cards (narrow, text wraps)",
  decorators: [
    (Story) => (
      <div style={{ maxWidth: 520 }}>
        <Story />
      </div>
    ),
  ],
};
