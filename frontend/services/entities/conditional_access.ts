import { IConditionalAccessGoogleStatus } from "interfaces/config";
import { IGlobalGoogleConditionalAccessIntegration } from "interfaces/integration";
import sendRequest from "services";
import endpoints from "utilities/endpoints";

export type TriggerMSConditionalStatusResponse = {
  microsoft_authentication_url: string;
};
export type ConfirmMSConditionalAccessResponse = {
  configuration_completed: boolean;
  setup_error: string;
};
export interface IConditionalAccessWindowsProfilesResponse {
  scep_profile: string;
  browser_profile: string;
}
export interface IGoogleConditionalAccessFormData {
  customer_id: string;
  admin_email: string;
  /** Omitted when the credential is managed in the server configuration. */
  service_account_key?: Record<string, unknown>;
}
export type IGoogleConditionalAccessResponse = IGlobalGoogleConditionalAccessIntegration &
  IConditionalAccessGoogleStatus;

const conditionalAccessService = {
  triggerMicrosoftConditionalAccess: (
    msTenantId: string
  ): Promise<TriggerMSConditionalStatusResponse> => {
    return sendRequest("POST", endpoints.CONDITIONAL_ACCESS_MICROSOFT, {
      microsoft_tenant_id: msTenantId,
    });
  },
  confirmMicrosoftConditionalAccess: (): Promise<ConfirmMSConditionalAccessResponse> => {
    return sendRequest("POST", endpoints.CONDITIONAL_ACCESS_MICROSOFT_CONFIRM);
  },
  deleteMicrosoftConditionalAccess: () => {
    return sendRequest("DELETE", endpoints.CONDITIONAL_ACCESS_MICROSOFT);
  },
  connectGoogleConditionalAccess: (
    formData: IGoogleConditionalAccessFormData
  ): Promise<IGoogleConditionalAccessResponse> => {
    return sendRequest("POST", endpoints.CONDITIONAL_ACCESS_GOOGLE, formData);
  },
  updateGoogleConditionalAccess: (
    formData: Partial<IGoogleConditionalAccessFormData>
  ): Promise<IGoogleConditionalAccessResponse> => {
    return sendRequest("PATCH", endpoints.CONDITIONAL_ACCESS_GOOGLE, formData);
  },
  deleteGoogleConditionalAccess: () => {
    return sendRequest("DELETE", endpoints.CONDITIONAL_ACCESS_GOOGLE);
  },
  getIdpAppleProfile: (): Promise<string> => {
    return sendRequest(
      "GET",
      endpoints.CONDITIONAL_ACCESS_IDP_APPLE_PROFILE,
      undefined,
      "text"
    );
  },
  getIdpWindowsProfiles: (): Promise<IConditionalAccessWindowsProfilesResponse> => {
    return sendRequest(
      "GET",
      endpoints.CONDITIONAL_ACCESS_IDP_WINDOWS_PROFILES
    );
  },
  getIdpSigningCert: (): Promise<Blob> => {
    return sendRequest(
      "GET",
      endpoints.CONDITIONAL_ACCESS_IDP_SIGNING_CERT,
      undefined,
      "blob"
    );
  },
};

export default conditionalAccessService;
