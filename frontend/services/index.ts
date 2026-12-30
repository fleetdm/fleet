import axios, {
  isAxiosError,
  ResponseType as AxiosResponseType,
  AxiosProgressEvent,
} from "axios";

import URL_PREFIX from "router/url_prefix";
import authToken from "utilities/auth_token";
import endpoints from "utilities/endpoints";

let onUnauthorized: (() => void) | undefined;

export const setUnauthorizedHandler = (handler?: () => void) => {
  onUnauthorized = handler;
};

const handleUnauthorized = (error: unknown) => {
  if (isAxiosError(error) && error.response?.status === 401) {
    onUnauthorized?.();
  }
};

const DOT_SEGMENT = /^(\.|%2e){1,2}$/i;

// Paths are built by interpolating values that can be attacker-chosen (route
// params, stored IDs). The browser resolves dot segments, treats "\" as "/" and
// drops tabs and newlines before sending, so such a value could retarget a
// request that carries the user's session.
const assertSafePath = (path: string) => {
  const pathname = path.split(/[?#]/, 1)[0];
  if (
    /[\\\t\n\r]/.test(pathname) ||
    pathname.split("/").some((segment) => DOT_SEGMENT.test(segment))
  ) {
    throw new Error("send request: invalid path");
  }
};

export const sendRequestWithProgress = async ({
  method,
  path,
  data,
  responseType = "json",
  timeout,
  skipParseError,
  returnRaw,
  onDownloadProgress,
  onUploadProgress,
  signal,
}: {
  method: "GET" | "POST" | "PATCH" | "DELETE" | "HEAD";
  path: string;
  data?: unknown;
  responseType?: AxiosResponseType;
  timeout?: number;
  skipParseError?: boolean;
  returnRaw?: boolean;
  onDownloadProgress?: (progressEvent: AxiosProgressEvent) => void;
  onUploadProgress?: (progressEvent: AxiosProgressEvent) => void;
  signal?: AbortSignal;
}) => {
  const { origin } = global.window.location;

  assertSafePath(path);
  const url = `${origin}${URL_PREFIX}/api${path}`;

  try {
    const response = await axios({
      method,
      url,
      data,
      responseType,
      timeout,
      headers: {
        Authorization: `Bearer ${authToken.get()}`,
      },
      onDownloadProgress,
      onUploadProgress,
      signal,
    });

    if (returnRaw) {
      return response;
    }
    return response.data;
  } catch (error) {
    handleUnauthorized(error);
    if (skipParseError) {
      return Promise.reject(error);
    }
    let reason: unknown | undefined;
    if (isAxiosError(error)) {
      reason = error.response || error.message || error.code;
    }
    return Promise.reject(
      reason || `send request: parse server error: ${error}`
    );
  }
};

export const sendRequest = async (
  method: "GET" | "POST" | "PUT" | "PATCH" | "DELETE" | "HEAD",
  path: string,
  data?: unknown,
  responseType: AxiosResponseType = "json",
  timeout?: number,
  skipParseError?: boolean,
  returnRaw?: boolean
) => {
  const { origin } = global.window.location;

  assertSafePath(path);
  const url = `${origin}${URL_PREFIX}/api${path}`;

  try {
    const response = await axios({
      method,
      url,
      data,
      responseType,
      timeout,
      headers: {
        Authorization: `Bearer ${authToken.get()}`,
      },
    });

    if (returnRaw) {
      return response;
    }
    return response.data;
  } catch (error) {
    handleUnauthorized(error);
    if (skipParseError) {
      return Promise.reject(error);
    }
    let reason: unknown | undefined;
    if (isAxiosError(error)) {
      reason = error.response || error.message || error.code;
    }
    return Promise.reject(
      reason || `send request: parse server error: ${error}`
    );
  }
};

/**
 * Send a request with custom headers. Used for requests that need to signal
 * special handling (e.g., base64-encoded scripts to bypass WAF rules).
 */
export const sendRequestWithHeaders = async (
  method: "GET" | "POST" | "PUT" | "PATCH" | "DELETE" | "HEAD",
  path: string,
  data?: unknown,
  customHeaders?: Record<string, string>,
  responseType: AxiosResponseType = "json",
  timeout?: number,
  skipParseError?: boolean,
  returnRaw?: boolean
) => {
  const { origin } = global.window.location;

  assertSafePath(path);
  const url = `${origin}${URL_PREFIX}/api${path}`;

  try {
    const response = await axios({
      method,
      url,
      data,
      responseType,
      timeout,
      headers: {
        Authorization: `Bearer ${authToken.get()}`,
        ...customHeaders,
      },
    });

    if (returnRaw) {
      return response;
    }
    return response.data;
  } catch (error) {
    handleUnauthorized(error);
    if (skipParseError) {
      return Promise.reject(error);
    }
    let reason: unknown | undefined;
    if (isAxiosError(error)) {
      reason = error.response || error.message || error.code;
    }
    return Promise.reject(
      reason || `send request: parse server error: ${error}`
    );
  }
};

/**
 * Send a request with progress tracking and custom headers. Used for file uploads
 * that need to signal special handling (e.g., base64-encoded scripts to bypass WAF rules).
 */
export const sendRequestWithProgressAndHeaders = async ({
  method,
  path,
  data,
  customHeaders,
  responseType = "json",
  timeout,
  skipParseError,
  returnRaw,
  onDownloadProgress,
  onUploadProgress,
  signal,
}: {
  method: "GET" | "POST" | "PATCH" | "DELETE" | "HEAD";
  path: string;
  data?: unknown;
  customHeaders?: Record<string, string>;
  responseType?: AxiosResponseType;
  timeout?: number;
  skipParseError?: boolean;
  returnRaw?: boolean;
  onDownloadProgress?: (progressEvent: AxiosProgressEvent) => void;
  onUploadProgress?: (progressEvent: AxiosProgressEvent) => void;
  signal?: AbortSignal;
}) => {
  const { origin } = global.window.location;

  assertSafePath(path);
  const url = `${origin}${URL_PREFIX}/api${path}`;

  try {
    const response = await axios({
      method,
      url,
      data,
      responseType,
      timeout,
      headers: {
        Authorization: `Bearer ${authToken.get()}`,
        ...customHeaders,
      },
      onDownloadProgress,
      onUploadProgress,
      signal,
    });

    if (returnRaw) {
      return response;
    }
    return response.data;
  } catch (error) {
    handleUnauthorized(error);
    if (skipParseError) {
      return Promise.reject(error);
    }
    let reason: unknown | undefined;
    if (isAxiosError(error)) {
      reason = error.response || error.message || error.code;
    }
    return Promise.reject(
      reason || `send request: parse server error: ${error}`
    );
  }
};

/**
 * Uploads a file straight to object storage through a presigned URL and returns
 * the upload id to register it with. The PUT uses bare axios so Fleet
 * credentials never reach the storage host; don't route it through the helpers
 * above.
 */
export const uploadToStorage = async ({
  target,
  file,
  teamId,
  onUploadProgress,
  signal,
}: {
  target: "software_package" | "bootstrap_package";
  file: File;
  teamId?: number;
  onUploadProgress?: (progressEvent: AxiosProgressEvent) => void;
  signal?: AbortSignal;
}): Promise<string> => {
  const { upload_id, url } = await sendRequest(
    "POST",
    endpoints.STAGED_UPLOAD,
    {
      target,
      fleet_id: teamId ?? 0,
      size: file.size,
    }
  );
  await axios.put(url, file, { onUploadProgress, signal });
  return upload_id;
};

export default sendRequest;
