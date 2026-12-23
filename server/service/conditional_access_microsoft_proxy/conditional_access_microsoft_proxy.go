// Package conditional_access_microsoft_proxy is the client HTTP package to operate on Entra through Fleet's MS proxy.
package conditional_access_microsoft_proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/fleetdm/fleet/v4/pkg/fleethttp"
	"github.com/fleetdm/fleet/v4/pkg/str"
	platformhttp "github.com/fleetdm/fleet/v4/server/platform/http"
)

// Proxy holds functionality to send requests to Entra via Fleet's MS proxy.
type Proxy struct {
	uri          string
	originGetter func() (string, error)

	c *http.Client
}

// New creates a Proxy that will use the given URI.
func New(uri string, originGetter func() (string, error)) (*Proxy, error) {
	if _, err := url.Parse(uri); err != nil {
		return nil, fmt.Errorf("parse uri: %w", err)
	}
	return &Proxy{
		uri: uri,

		originGetter: originGetter,

		c: fleethttp.NewClient(fleethttp.WithNoTimeout()),
	}, nil
}

type createRequest struct {
	TenantID string `json:"entraTenantId"`
}

// CreateResponse returns the tenant ID and the secret of the created integration
// Such credentials are used to authenticate all requests.
type CreateResponse struct {
	TenantID string `json:"entra_tenant_id"`
	Secret   string `json:"fleet_server_secret"`
}

// Create creates the integration on the MS proxy and returns the consent URL.
func (p *Proxy) Create(ctx context.Context, tenantID string) (*CreateResponse, error) {
	var createResponse CreateResponse
	if err := p.post(ctx,
		"/api/v1/microsoft-compliance-partner",
		createRequest{TenantID: tenantID},
		&createResponse,
	); err != nil {
		return nil, fmt.Errorf("create integration failed: %w", err)
	}
	return &createResponse, nil
}

// GetResponse holds the settings of the current integration.
type GetResponse struct {
	TenantID        string  `json:"entra_tenant_id"`
	SetupDone       bool    `json:"setup_done"`
	AdminConsentURL string  `json:"admin_consent_url"`
	SetupError      *string `json:"setup_error"`
}

// Get returns the integration settings.
func (p *Proxy) Get(ctx context.Context, tenantID string, secret string) (*GetResponse, error) {
	var getResponse GetResponse
	if err := p.get(ctx,
		"/api/v1/microsoft-compliance-partner/settings",
		url.Values{"entraTenantId": {tenantID}, "fleetServerSecret": {secret}},
		&getResponse,
	); err != nil {
		return nil, fmt.Errorf("get integration settings failed: %w", err)
	}
	return &getResponse, nil
}

// DeleteResponse contains an error detail if any.
type DeleteResponse struct {
	Error string `json:"error"`
}

// Delete deprovisions the tenant on Microsoft and deletes the integration in the proxy service.
// Returns a fleet.IsNotFound error if the integration doesn't exist.
func (p *Proxy) Delete(ctx context.Context, tenantID string, secret string) (*DeleteResponse, error) {
	var deleteResponse DeleteResponse
	if err := p.delete(
		"/api/v1/microsoft-compliance-partner",
		url.Values{"entraTenantId": {tenantID}, "fleetServerSecret": {secret}},
		&deleteResponse,
	); err != nil {
		return nil, fmt.Errorf("delete integration failed: %w", err)
	}
	return &deleteResponse, nil
}

type createCompliancePolicyRequest struct {
	TenantID string `json:"entraTenantId"`
	Secret   string `json:"fleetServerSecret"`
	Platform string `json:"platform"`
}

type createCompliancePolicyResponse struct {
	PolicyID string `json:"policy_id"`
}

// CreateCompliancePolicy makes sure the tenant has a partner compliance policy for the platform
// ("macOS" or "iOS"), assigned to the "Fleet conditional access" group. It is safe to call again.
// A *StatusError with code 404 means the tenant has no "Fleet conditional access" group.
func (p *Proxy) CreateCompliancePolicy(ctx context.Context, tenantID, secret, platform string) error {
	var resp createCompliancePolicyResponse
	if err := p.post(ctx,
		"/api/v1/microsoft-compliance-partner/compliance-policy",
		createCompliancePolicyRequest{TenantID: tenantID, Secret: secret, Platform: platform},
		&resp,
	); err != nil {
		return fmt.Errorf("create %s compliance policy failed: %w", platform, err)
	}
	return nil
}

type setComplianceStatusRequest struct {
	TenantID string `json:"entraTenantId"`
	Secret   string `json:"fleetServerSecret"`

	DeviceID          string `json:"deviceId"`
	UserPrincipalName string `json:"userPrincipalName"`

	DeviceManagementState bool   `json:"deviceManagementState"`
	DeviceName            string `json:"deviceName"`
	OS                    string `json:"os"`
	OSVersion             string `json:"osVersion"`
	DeviceType            string `json:"deviceType,omitempty"`
	Compliant             bool   `json:"compliant"`
	LastCheckInTime       int    `json:"lastCheckInTime"`
}

// Device types the proxy requires for iOS and iPadOS hosts, which are both reported as "iOS".
const (
	DeviceTypeIPhone = "iPhone"
	DeviceTypeIPad   = "iPad"
)

// SetComplianceStatusResponse holds the MessageID to query the status of the "compliance set" operation.
type SetComplianceStatusResponse struct {
	// MessageID holds the ID to use when querying the status of the "compliance set" operation.
	MessageID string `json:"message_id"`
}

// SetComplianceStatus sets the inventory and compliance status of a host.
// Returns the message ID to query the status of the operation (MS has an asynchronous API).
// deviceType is DeviceTypeIPhone or DeviceTypeIPad for iOS and iPadOS hosts, and empty for other platforms.
func (p *Proxy) SetComplianceStatus(
	ctx context.Context,
	tenantID string, secret string,
	deviceID string,
	userPrincipalName string,
	mdmEnrolled bool,
	deviceName, osName, osVersion, deviceType string,
	compliant bool,
	lastCheckInTime time.Time,
) (*SetComplianceStatusResponse, error) {
	var setComplianceStatusResponse SetComplianceStatusResponse
	if err := p.post(ctx,
		"/api/v1/microsoft-compliance-partner/device",
		setComplianceStatusRequest{
			TenantID: tenantID,
			Secret:   secret,

			DeviceID:          deviceID,
			UserPrincipalName: userPrincipalName,

			DeviceManagementState: mdmEnrolled,
			DeviceName:            deviceName,
			OS:                    osName,
			OSVersion:             osVersion,
			DeviceType:            deviceType,
			Compliant:             compliant,
			LastCheckInTime:       int(lastCheckInTime.Unix()),
		},
		&setComplianceStatusResponse,
	); err != nil {
		return nil, fmt.Errorf("set compliance status response failed: %w", err)
	}
	return &setComplianceStatusResponse, nil
}

// MessageStatusCompleted is the value returned when a "compliance set" operation has been successfully applied.
const MessageStatusCompleted = "Completed"

// MessageStatusFailed is the value returned when Microsoft rejected a "compliance set" operation. It's final.
const MessageStatusFailed = "Failed"

// GetMessageStatusResponse returns the status of a "compliance set" operation.
type GetMessageStatusResponse struct {
	// MessageID is the ID of the operation.
	MessageID string `json:"message_id"`
	// Status of the operation.
	Status string `json:"status"`
	// Detail has some error description when Status is not "Completed".
	Detail *string `json:"detail"`
}

// GetMessageStatus returns the status of the operation (MS has an asynchronous API).
func (p *Proxy) GetMessageStatus(
	ctx context.Context,
	tenantID string, secret string,
	messageID string,
) (*GetMessageStatusResponse, error) {
	var getMessageStatusResponse GetMessageStatusResponse
	if err := p.get(ctx,
		"/api/v1/microsoft-compliance-partner/device/message",
		url.Values{"entraTenantId": {tenantID}, "fleetServerSecret": {secret}, "messageId": {messageID}},
		&getMessageStatusResponse,
	); err != nil {
		return nil, fmt.Errorf("get message status response failed: %w", err)
	}
	return &getMessageStatusResponse, nil
}

func (p *Proxy) post(ctx context.Context, path string, request any, response any) error {
	b, err := json.Marshal(request)
	if err != nil {
		return fmt.Errorf("marshal request: %w", err)
	}
	postRequest, err := http.NewRequestWithContext(ctx, "POST", p.uri+path, nil)
	if err != nil {
		return fmt.Errorf("post create request: %w", err)
	}
	if err := p.setHeaders(postRequest); err != nil {
		return fmt.Errorf("post set headers: %w", err)
	}
	postRequest.Header.Add("Content-Type", "application/json")
	postRequest.Body = io.NopCloser(bytes.NewBuffer(b))
	resp, err := p.c.Do(postRequest)
	if err != nil {
		return fmt.Errorf("post request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return newStatusError(resp)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("post read response body: %w", err)
	}
	if err := json.Unmarshal(body, response); err != nil {
		return fmt.Errorf("post unmarshal response: %w", err)
	}
	return nil
}

func (p *Proxy) get(ctx context.Context, path string, query url.Values, response any) error {
	getURL := p.uri + path
	if len(query) > 0 {
		getURL += "?" + query.Encode()
	}
	getRequest, err := http.NewRequestWithContext(ctx, "GET", getURL, nil)
	if err != nil {
		return fmt.Errorf("get create request: %w", platformhttp.MaskURLError(err))
	}
	if err := p.setHeaders(getRequest); err != nil {
		return fmt.Errorf("get set headers: %w", err)
	}
	resp, err := p.c.Do(getRequest)
	if err != nil {
		return fmt.Errorf("get request: %w", platformhttp.MaskURLError(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return newStatusError(resp)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("get read response body: %w", err)
	}
	if err := json.Unmarshal(body, response); err != nil {
		return fmt.Errorf("get unmarshal response: %w", err)
	}
	return nil
}

func (p *Proxy) delete(path string, query url.Values, response any) error {
	deleteURL := p.uri + path
	if len(query) > 0 {
		deleteURL += "?" + query.Encode()
	}
	deleteRequest, err := http.NewRequest("DELETE", deleteURL, nil)
	if err != nil {
		return fmt.Errorf("delete create request: %w", platformhttp.MaskURLError(err))
	}
	if err := p.setHeaders(deleteRequest); err != nil {
		return fmt.Errorf("delete set headers: %w", err)
	}
	resp, err := p.c.Do(deleteRequest)
	if err != nil {
		return fmt.Errorf("delete request: %w", platformhttp.MaskURLError(err))
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		// OK
	case http.StatusNotFound:
		return &notFoundError{}
	default:
		return fmt.Errorf("delete request failed: %s", resp.Status)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("delete read response body: %w", err)
	}
	if err := json.Unmarshal(body, response); err != nil {
		return fmt.Errorf("delete unmarshal response: %w", err)
	}
	return nil
}

type notFoundError struct{}

func (e *notFoundError) Error() string {
	return "not found"
}

// StatusError is returned for a non-2xx response from the MS proxy. It carries
// the HTTP status code and response body so callers can surface the remote
// error response.
type StatusError struct {
	Code    int
	RespErr string
}

func (e *StatusError) Error() string {
	if e.RespErr == "" {
		return fmt.Sprintf("%d", e.Code)
	}
	return fmt.Sprintf("%d: %s", e.Code, e.RespErr)
}

// StatusCode returns the remote HTTP status code.
func (e *StatusError) StatusCode() int { return e.Code }

// Body returns the remote response body.
func (e *StatusError) Body() string { return e.RespErr }

// newStatusError reads up to str.MaxErrorResponseBytes of the response body
// and returns a StatusError. When the body is larger the stored string ends
// with " [truncated]".
func newStatusError(resp *http.Response) *StatusError {
	lr := io.LimitReader(resp.Body, str.MaxErrorResponseBytes+1)
	bodyBytes, _ := io.ReadAll(lr)
	return &StatusError{Code: resp.StatusCode, RespErr: str.TruncateErrorResponse(string(bodyBytes))}
}

func (e *notFoundError) IsNotFound() bool {
	return true
}

func (e *notFoundError) IsClientError() bool {
	return true
}

func (p *Proxy) setHeaders(r *http.Request) error {
	origin, err := p.originGetter()
	if err != nil {
		return fmt.Errorf("get origin: %w", err)
	}
	if origin == "" {
		return fmt.Errorf("missing origin: %w", err)
	}
	r.Header.Add("Origin", origin)
	return nil
}
