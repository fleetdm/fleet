import sendRequest from "services";
import endpoints from "utilities/endpoints";

export interface IGetSCIMDetailsResponse {
  last_request: {
    requested_at: string;
    status: string;
    details: string;
  } | null;
}

export interface IGetSCIMCustomAttributesResponse {
  /** Every custom attribute name an IdP has sent for at least one user. */
  custom_attributes: Array<{ name: string }>;
}

export default {
  getSCIMDetails: (): Promise<IGetSCIMDetailsResponse> => {
    const { SCIM_DETAILS } = endpoints;
    return sendRequest("GET", SCIM_DETAILS);
  },
  getSCIMCustomAttributes: (): Promise<IGetSCIMCustomAttributesResponse> => {
    const { SCIM_CUSTOM_ATTRIBUTES } = endpoints;
    return sendRequest("GET", SCIM_CUSTOM_ATTRIBUTES);
  },
};
