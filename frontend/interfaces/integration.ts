export type IIntegrationType = "jira" | "zendesk";

export interface IJiraIntegration {
  url: string;
  username: string;
  api_token: string;
  project_key: string;
  enable_failing_policies?: boolean;
  enable_software_vulnerabilities?: boolean;
}

export interface IZendeskIntegration {
  url: string;
  email: string;
  api_token: string;
  group_id: number;
  enable_failing_policies?: boolean;
  enable_software_vulnerabilities?: boolean;
}

export interface IIntegration {
  url: string;
  username?: string;
  email?: string;
  api_token: string;
  project_key?: string;
  group_id?: number;
  enable_failing_policies?: boolean;
  enable_software_vulnerabilities?: boolean;
  originalIndex?: number;
  type?: IIntegrationType;
  tableIndex?: number;
  dropdownIndex?: number;
  name?: string;
}

export interface IIntegrationFormData {
  url: string;
  username?: string;
  email?: string;
  apiToken: string;
  projectKey?: string;
  groupId?: number;
  enableSoftwareVulnerabilities?: boolean;
}

export interface IIntegrationTableData extends IIntegrationFormData {
  originalIndex: number;
  type: IIntegrationType;
  tableIndex?: number;
  name: string;
}

export interface IIntegrationFormErrors {
  url?: string | null;
  email?: string | null;
  username?: string | null;
  apiToken?: string | null;
  groupId?: number | null;
  projectKey?: string | null;
  enableSoftwareVulnerabilities?: boolean;
}

export interface IGlobalCalendarIntegration {
  domain: string;
  api_key_json: Record<string, string>;
}

interface ITeamCalendarSettings {
  enable_calendar_events: boolean;
  webhook_url: string;
}

// zendesk and jira fields are coupled – if one is present, the other needs to be present. If
// one is present and the other is null/missing, the other will be nullified. google_calendar is
// separated – it can be present without the other 2 without nullifying them.
// TODO:  Update these types to reflect this.
export interface IZendeskJiraIntegrations {
  zendesk: IZendeskIntegration[];
  jira: IJiraIntegration[];
}

// Google Workspace IdP integration: syncs IdP host vitals (users, groups,
// departments) from Google Workspace via the Admin SDK Directory API using a
// service account with domain-wide delegation. Mutually exclusive with SCIM.
export interface IGlobalGoogleWorkspaceIntegration {
  domain: string;
  impersonated_user_email: string;
  api_key_json: Record<string, string>;
}

export interface IAppleMobileCompliance {
  enabled: boolean;
  require_minimum_os_version: boolean;
  max_mdm_check_in_hours: number;
  require_lost_mode_disabled: boolean;
}

export interface IGlobalGoogleConditionalAccessIntegration {
  /** Includes the leading "C". */
  customer_id: string;
  admin_email: string;
}

// reality is that IZendeskJiraIntegrations are optional – should be something like `extends
// Partial<IZendeskJiraIntegrations>`, but that leads to a mess of types to resolve.
export interface IGlobalIntegrations extends IZendeskJiraIntegrations {
  google_calendar?: IGlobalCalendarIntegration[] | null;
  google_workspace?: IGlobalGoogleWorkspaceIntegration[];
  google_conditional_access?: IGlobalGoogleConditionalAccessIntegration | null;
  // whether or not conditional access is enabled for "No team"
  conditional_access_enabled?: boolean;
  apple_mobile_compliance?: IAppleMobileCompliance;
}

export interface ITeamIntegrations extends IZendeskJiraIntegrations {
  google_calendar?: ITeamCalendarSettings | null;
  // whether or not conditional access is enabled for each team other than "No team" (see `IGlobalIntegrations.conditional_access_enabled`)
  conditional_access_enabled?: boolean;
  apple_mobile_compliance?: IAppleMobileCompliance;
}
