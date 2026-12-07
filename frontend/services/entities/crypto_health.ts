import sendRequest from "services";
import endpoints from "utilities/endpoints";

export interface ICryptoHealthScan {
  id: number;
  grade: string;
  total_hosts: number;
  total_certs: number;
  expired: number;
  expiring_soon_30: number;
  expiring_soon_90: number;
  weak_algorithm: number;
  weak_key: number;
  self_signed: number;
  created_at: string;
}

export default {
  getLatestScan: (): Promise<ICryptoHealthScan> => {
    const { CRYPTO_HEALTH_RESULTS } = endpoints;
    return sendRequest("GET", CRYPTO_HEALTH_RESULTS);
  },
};
