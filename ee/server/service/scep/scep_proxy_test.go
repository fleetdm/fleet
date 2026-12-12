package scep

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/ee/server/service/scep/sceptest"
	"github.com/fleetdm/fleet/v4/server/fleet"
	scepserver "github.com/fleetdm/fleet/v4/server/mdm/scep/server"
	"github.com/fleetdm/fleet/v4/server/mock"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateNDESSCEPAdminURL(t *testing.T) {
	t.Parallel()

	var returnPage func() []byte
	returnStatus := http.StatusOK
	wait := false
	ndesAdminServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if wait {
			time.Sleep(1 * time.Second)
		}
		w.WriteHeader(returnStatus)
		if returnStatus == http.StatusOK {
			_, err := w.Write(returnPage())
			require.NoError(t, err)
		}
	}))
	t.Cleanup(ndesAdminServer.Close)

	proxy := fleet.NDESSCEPProxyCA{
		AdminURL: ndesAdminServer.URL,
		Username: "admin",
		Password: "password",
	}

	returnStatus = http.StatusNotFound
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	svc := NewSCEPConfigService(logger, nil)
	err := svc.ValidateNDESSCEPAdminURL(context.Background(), proxy)
	assert.ErrorContains(t, err, "unexpected status code")
	returnStatus = http.StatusOK

	// Catch timeout issue
	svc = NewSCEPConfigService(logger, ptr.Duration(1*time.Microsecond))
	wait = true
	err = svc.ValidateNDESSCEPAdminURL(context.Background(), proxy)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	wait = false
	svc = NewSCEPConfigService(logger, nil)

	// We need to convert the HTML page to UTF-16 encoding, which is used by Windows servers
	returnPageFromFile := func(path string) []byte {
		dat, err := os.ReadFile(path)
		require.NoError(t, err)
		datUTF16, err := sceptest.UTF16FromString(string(dat))
		require.NoError(t, err)
		byteData := make([]byte, len(datUTF16)*2)
		for i, v := range datUTF16 {
			binary.LittleEndian.PutUint16(byteData[i*2:], v)
		}
		return byteData
	}

	// Catch ths issue when NDES password cache is full
	returnPage = func() []byte {
		return returnPageFromFile("./sceptest/testdata/mscep_admin_cache_full.html")
	}
	err = svc.ValidateNDESSCEPAdminURL(context.Background(), proxy)
	assert.ErrorContains(t, err, "the password cache is full")

	// Catch ths issue when account has insufficient permissions
	returnPage = func() []byte {
		return returnPageFromFile("./sceptest/testdata/mscep_admin_insufficient_permissions.html")
	}
	err = svc.ValidateNDESSCEPAdminURL(context.Background(), proxy)
	assert.ErrorContains(t, err, "does not have sufficient permissions")

	// Nothing returned
	returnPage = func() []byte {
		return []byte{}
	}
	err = svc.ValidateNDESSCEPAdminURL(context.Background(), proxy)
	assert.ErrorContains(t, err, "could not retrieve the enrollment challenge password")

	// All good
	returnPage = func() []byte {
		return returnPageFromFile("./sceptest/testdata/mscep_admin_password.html")
	}
	err = svc.ValidateNDESSCEPAdminURL(context.Background(), proxy)
	assert.NoError(t, err)
	// the challenge is a one-time credential and must never reach the logs
	assert.NotContains(t, logs.String(), "8CE317021F690069")

	// Test UTF-8 response (like Okta returns) - should also work with auto-detection
	returnPage = func() []byte {
		// Return UTF-8 directly without converting to UTF-16
		dat, err := os.ReadFile("./sceptest/testdata/mscep_admin_password.html")
		require.NoError(t, err)
		return dat
	}
	err = svc.ValidateNDESSCEPAdminURL(context.Background(), proxy)
	assert.NoError(t, err)
}

// TestGetNDESSCEPChallenge_BasicAuthFronted verifies that Fleet works
// against an "NDES Admin URL" fronted by Okta or another gateway that
// uses HTTP Basic auth instead of NTLM. v0.1.1 of go-ntlmssp made the
// Basic-auth fallback opt-in via AllowBasicAuth; this test fails if that
// field is unset because the upstream Negotiator returns the probe 401
// to the caller without ever sending credentials.
func TestGetNDESSCEPChallenge_BasicAuthFronted(t *testing.T) {
	t.Parallel()

	const challengeBody = `<HTML><BODY>The enrollment challenge password is: <B> ABC123XYZ </B></BODY></HTML>`

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			// Mimic Okta-fronted NDES: probe gets 401 with Basic challenge.
			w.Header().Set("WWW-Authenticate", `Basic realm=https://integrator-5691053.okta.com`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if strings.HasPrefix(r.Header.Get("Authorization"), "Basic ") {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(challengeBody))
			return
		}
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(server.Close)

	proxy := fleet.NDESSCEPProxyCA{
		AdminURL: server.URL,
		Username: "admin",
		Password: "password",
	}

	logger := slog.New(slog.DiscardHandler)
	svc := NewSCEPConfigService(logger, nil)
	challenge, err := svc.GetNDESSCEPChallenge(t.Context(), proxy)
	require.NoError(t, err, "Fleet must fall back to Basic auth when the upstream advertises only Basic; v0.1.1 made this opt-in via AllowBasicAuth")
	require.Equal(t, "ABC123XYZ", challenge)
}

func TestDecodeHTMLResponse(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name        string
		input       []byte
		contentType string
		expected    string
	}{
		{
			name:        "empty input",
			input:       []byte{},
			contentType: "",
			expected:    "",
		},
		{
			name:        "UTF-8 ASCII without content type",
			input:       []byte("<HTML><Body>The enrollment challenge password is: <B> ABC123 </B></Body></HTML>"),
			contentType: "",
			expected:    "<HTML><Body>The enrollment challenge password is: <B> ABC123 </B></Body></HTML>",
		},
		{
			name:        "UTF-8 with explicit charset",
			input:       []byte("<HTML><Body>Test</Body></HTML>"),
			contentType: "text/html; charset=utf-8",
			expected:    "<HTML><Body>Test</Body></HTML>",
		},
		{
			name: "UTF-16 LE detected by HTML pattern",
			input: func() []byte {
				// "<HTML>" in UTF-16 LE: '<' 0x00 'H' 0x00 ... detected by '<' 0x00 pattern
				s := "<HTML>"
				result := make([]byte, len(s)*2)
				for i := 0; i < len(s); i++ {
					result[i*2] = s[i]
					result[i*2+1] = 0x00
				}
				return result
			}(),
			contentType: "",
			expected:    "<HTML>",
		},
		{
			name: "UTF-16 LE detected by BOM",
			input: func() []byte {
				// BOM (FF FE) followed by "<H>" in UTF-16 LE
				return []byte{0xFF, 0xFE, '<', 0x00, 'H', 0x00, '>', 0x00}
			}(),
			contentType: "",
			expected:    "<H>",
		},
		{
			name:        "short UTF-8 input",
			input:       []byte("Hi"),
			contentType: "",
			expected:    "Hi",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			result := decodeHTMLResponse(tc.input, tc.contentType)
			assert.Equal(t, tc.expected, result)
		})
	}
}

func TestValidateSCEPURL(t *testing.T) {
	t.Parallel()
	srv := sceptest.NewTestSCEPServer(t)

	proxy := fleet.NDESSCEPProxyCA{
		URL: srv.URL + "/scep",
	}
	logger := slog.New(slog.DiscardHandler)
	svc := NewSCEPConfigService(logger, nil)
	err := svc.ValidateSCEPURL(context.Background(), proxy.URL)
	assert.NoError(t, err)

	proxy.URL = srv.URL + "/bozo"
	err = svc.ValidateSCEPURL(context.Background(), proxy.URL)
	assert.ErrorContains(t, err, "could not retrieve CA certificate")
}

func TestValidateIdentifier(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	logger := slog.New(slog.DiscardHandler)

	// Helper to create a scepProxyService with a mock datastore
	newTestService := func(ds *mock.DataStore) *scepProxyService {
		return &scepProxyService{
			ds:          ds,
			debugLogger: logger,
			Timeout:     ptr.Duration(30 * time.Second),
		}
	}

	// Helper to create a valid identifier
	makeIdentifier := func(hostUUID, profileUUID, caName, challenge string) string {
		id := hostUUID + "," + profileUUID
		if caName != "" {
			id += "," + caName
		}
		if challenge != "" {
			id += "," + challenge
		}
		return url.PathEscape(id)
	}

	t.Run("identifier parsing errors", func(t *testing.T) {
		ds := new(mock.DataStore)
		ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
			return &fleet.GroupedCertificateAuthorities{}, nil
		}
		svc := newTestService(ds)

		testCases := []struct {
			name       string
			identifier string
			errMsg     string
		}{
			{
				name:       "empty identifier",
				identifier: "",
				errMsg:     "invalid identifier in URL path",
			},
			{
				name:       "single element",
				identifier: "host-uuid-only",
				errMsg:     "invalid identifier in URL path",
			},
			{
				name:       "empty host UUID",
				identifier: makeIdentifier("", "a-profile-uuid", "", ""),
				errMsg:     "invalid identifier in URL path",
			},
			{
				name:       "empty profile UUID",
				identifier: makeIdentifier("host-uuid", "", "", ""),
				errMsg:     "invalid identifier in URL path",
			},
		}

		for _, tc := range testCases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := svc.validateIdentifier(ctx, tc.identifier, false)
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.errMsg)
			})
		}
	})

	t.Run("invalid profile UUID prefix", func(t *testing.T) {
		ds := new(mock.DataStore)
		ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
			return &fleet.GroupedCertificateAuthorities{}, nil
		}
		svc := newTestService(ds)

		// Profile UUID must start with "a" (Apple) or "w" (Windows)
		identifier := makeIdentifier("host-uuid", "invalid-profile-uuid", "NDES", "")
		_, err := svc.validateIdentifier(ctx, identifier, false)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid profile UUID")
	})

	t.Run("profile not found", func(t *testing.T) {
		ds := new(mock.DataStore)
		ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
			return &fleet.GroupedCertificateAuthorities{}, nil
		}
		ds.GetAppleHostMDMCertificateProfileFunc = func(ctx context.Context, hostUUID, profileUUID, caName string) (*fleet.HostMDMCertificateProfile, error) {
			return nil, nil // Profile not found
		}
		svc := newTestService(ds)

		identifier := makeIdentifier("host-uuid", "a-profile-uuid", "NDES", "")
		_, err := svc.validateIdentifier(ctx, identifier, false)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unknown identifier in URL path")
	})

	t.Run("profile status not pending for Apple profile", func(t *testing.T) {
		ds := new(mock.DataStore)
		ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
			return &fleet.GroupedCertificateAuthorities{
				NDESSCEP: &fleet.NDESSCEPProxyCA{URL: "https://ndes.example.com/scep"},
			}, nil
		}
		verifiedStatus := fleet.MDMDeliveryVerified
		ds.GetAppleHostMDMCertificateProfileFunc = func(ctx context.Context, hostUUID, profileUUID, caName string) (*fleet.HostMDMCertificateProfile, error) {
			return &fleet.HostMDMCertificateProfile{
				HostUUID:    hostUUID,
				ProfileUUID: profileUUID,
				Status:      &verifiedStatus,
				Type:        fleet.CAConfigNDES,
				CAName:      caName,
			}, nil
		}
		svc := newTestService(ds)

		identifier := makeIdentifier("host-uuid", "a-profile-uuid", "NDES", "")
		_, err := svc.validateIdentifier(ctx, identifier, false)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "profile status (verified) is not 'pending'")
	})

	// Windows rows go to verifying as soon as the device acknowledges the install, before the SCEP exchange is over.
	t.Run("Windows profile status check", func(t *testing.T) {
		for _, tc := range []struct {
			status *fleet.MDMDeliveryStatus
			ok     bool
		}{
			{status: new(fleet.MDMDeliveryPending), ok: true},
			{status: new(fleet.MDMDeliveryVerifying), ok: true},
			{status: nil},
			{status: new(fleet.MDMDeliveryVerified)},
			{status: new(fleet.MDMDeliveryFailed)},
		} {
			name := "null"
			if tc.status != nil {
				name = string(*tc.status)
			}
			t.Run(name, func(t *testing.T) {
				ds := new(mock.DataStore)
				ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
					return &fleet.GroupedCertificateAuthorities{
						CustomScepProxy: []fleet.CustomSCEPProxyCA{
							{Name: "test-ca", URL: "https://scep.example.com/scep"},
						},
					}, nil
				}
				ds.GetWindowsHostMDMCertificateProfileFunc = func(ctx context.Context, hostUUID, profileUUID, caName string) (*fleet.HostMDMCertificateProfile, error) {
					return &fleet.HostMDMCertificateProfile{
						HostUUID:    hostUUID,
						ProfileUUID: profileUUID,
						Status:      tc.status,
						Type:        fleet.CAConfigCustomSCEPProxy,
						CAName:      "test-ca",
					}, nil
				}
				svc := newTestService(ds)

				scepURL, err := svc.validateIdentifier(ctx, makeIdentifier("host-uuid", "w-profile-uuid", "test-ca", ""), false)
				if !tc.ok {
					var badReq *scepserver.BadRequestError
					require.ErrorAs(t, err, &badReq)
					return
				}
				require.NoError(t, err)
				assert.Equal(t, "https://scep.example.com/scep", scepURL)
			})
		}
	})

	t.Run("NDES CA not configured", func(t *testing.T) {
		ds := new(mock.DataStore)
		ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
			return &fleet.GroupedCertificateAuthorities{
				NDESSCEP: nil, // NDES not configured
			}, nil
		}
		pendingStatus := fleet.MDMDeliveryPending
		ds.GetAppleHostMDMCertificateProfileFunc = func(ctx context.Context, hostUUID, profileUUID, caName string) (*fleet.HostMDMCertificateProfile, error) {
			return &fleet.HostMDMCertificateProfile{
				HostUUID:    hostUUID,
				ProfileUUID: profileUUID,
				Status:      &pendingStatus,
				Type:        fleet.CAConfigNDES,
				CAName:      "NDES",
			}, nil
		}
		svc := newTestService(ds)

		identifier := makeIdentifier("host-uuid", "a-profile-uuid", "NDES", "")
		_, err := svc.validateIdentifier(ctx, identifier, false)
		require.Error(t, err)
		assert.Contains(t, err.Error(), MessageSCEPProxyNotConfigured)
	})

	t.Run("NDES valid request without challenge check", func(t *testing.T) {
		ds := new(mock.DataStore)
		ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
			return &fleet.GroupedCertificateAuthorities{
				NDESSCEP: &fleet.NDESSCEPProxyCA{URL: "https://ndes.example.com/scep"},
			}, nil
		}
		pendingStatus := fleet.MDMDeliveryPending
		ds.GetAppleHostMDMCertificateProfileFunc = func(ctx context.Context, hostUUID, profileUUID, caName string) (*fleet.HostMDMCertificateProfile, error) {
			return &fleet.HostMDMCertificateProfile{
				HostUUID:    hostUUID,
				ProfileUUID: profileUUID,
				Status:      &pendingStatus,
				Type:        fleet.CAConfigNDES,
				CAName:      "NDES",
			}, nil
		}
		svc := newTestService(ds)

		identifier := makeIdentifier("host-uuid", "a-profile-uuid", "NDES", "")
		scepURL, err := svc.validateIdentifier(ctx, identifier, false)
		require.NoError(t, err)
		assert.Equal(t, "https://ndes.example.com/scep", scepURL)
	})

	t.Run("NDES challenge expired triggers requeue", func(t *testing.T) {
		ds := new(mock.DataStore)
		ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
			return &fleet.GroupedCertificateAuthorities{
				NDESSCEP: &fleet.NDESSCEPProxyCA{URL: "https://ndes.example.com/scep"},
			}, nil
		}
		pendingStatus := fleet.MDMDeliveryPending
		expiredTime := time.Now().Add(-58 * time.Minute) // Expired (>57 minutes)
		ds.GetAppleHostMDMCertificateProfileFunc = func(ctx context.Context, hostUUID, profileUUID, caName string) (*fleet.HostMDMCertificateProfile, error) {
			return &fleet.HostMDMCertificateProfile{
				HostUUID:             hostUUID,
				ProfileUUID:          profileUUID,
				Status:               &pendingStatus,
				Type:                 fleet.CAConfigNDES,
				CAName:               "NDES",
				ChallengeRetrievedAt: &expiredTime,
			}, nil
		}
		// a-profile-uuid is an Apple profile, so the expired-challenge resend routes through
		// ResendHostCertificateProfile (resets retries + clears the stale command).
		ds.ResendHostCertificateProfileFunc = func(ctx context.Context, hostUUID, profileUUID string) error {
			assert.Equal(t, "host-uuid", hostUUID)
			assert.Equal(t, "a-profile-uuid", profileUUID)
			return nil
		}
		svc := newTestService(ds)

		identifier := makeIdentifier("host-uuid", "a-profile-uuid", "NDES", "")
		_, err := svc.validateIdentifier(ctx, identifier, true) // checkChallenge=true
		require.Error(t, err)
		assert.Contains(t, err.Error(), "challenge password has expired")
		assert.True(t, ds.ResendHostCertificateProfileFuncInvoked)
		ds.ResendHostCertificateProfileFuncInvoked = false
	})

	// The challenge aged out before the device reached PKIOperation, so the host never had a usable profile to install
	// and Fleet has to requeue it. This checks routing only.
	t.Run("NDES challenge expired for a Windows profile routes to the Windows resend", func(t *testing.T) {
		ds := new(mock.DataStore)
		ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
			return &fleet.GroupedCertificateAuthorities{
				NDESSCEP: &fleet.NDESSCEPProxyCA{URL: "https://ndes.example.com/scep"},
			}, nil
		}
		verifyingStatus := fleet.MDMDeliveryVerifying
		expiredTime := time.Now().Add(-58 * time.Minute)
		ds.GetWindowsHostMDMCertificateProfileFunc = func(ctx context.Context, hostUUID, profileUUID, caName string) (*fleet.HostMDMCertificateProfile, error) {
			return &fleet.HostMDMCertificateProfile{
				HostUUID:             hostUUID,
				ProfileUUID:          profileUUID,
				Status:               &verifyingStatus,
				Type:                 fleet.CAConfigNDES,
				CAName:               "NDES",
				ChallengeRetrievedAt: &expiredTime,
				CommandUUID:          "command-uuid",
			}, nil
		}
		ds.ResendWindowsHostCertificateProfileFunc = func(ctx context.Context, hostUUID, profileUUID string) error {
			assert.Equal(t, "host-uuid", hostUUID)
			assert.Equal(t, "w-profile-uuid", profileUUID)
			return nil
		}
		svc := newTestService(ds)

		identifier := makeIdentifier("host-uuid", "w-profile-uuid", "NDES", "command-uuid")
		_, err := svc.validateIdentifier(ctx, identifier, true)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "challenge password has expired")
		assert.True(t, ds.ResendWindowsHostCertificateProfileFuncInvoked)
		assert.False(t, ds.ResendHostMDMProfileFuncInvoked, "the admin-initiated resend leaves the stale detail in place and would requeue a terminal row")
	})

	t.Run("NDES challenge not expired", func(t *testing.T) {
		ds := new(mock.DataStore)
		ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
			return &fleet.GroupedCertificateAuthorities{
				NDESSCEP: &fleet.NDESSCEPProxyCA{URL: "https://ndes.example.com/scep"},
			}, nil
		}
		pendingStatus := fleet.MDMDeliveryPending
		recentTime := time.Now().Add(-30 * time.Minute) // Not expired (<57 minutes)
		ds.GetAppleHostMDMCertificateProfileFunc = func(ctx context.Context, hostUUID, profileUUID, caName string) (*fleet.HostMDMCertificateProfile, error) {
			return &fleet.HostMDMCertificateProfile{
				HostUUID:             hostUUID,
				ProfileUUID:          profileUUID,
				Status:               &pendingStatus,
				Type:                 fleet.CAConfigNDES,
				CAName:               "NDES",
				ChallengeRetrievedAt: &recentTime,
			}, nil
		}
		svc := newTestService(ds)

		identifier := makeIdentifier("host-uuid", "a-profile-uuid", "NDES", "")
		scepURL, err := svc.validateIdentifier(ctx, identifier, true)
		require.NoError(t, err)
		assert.Equal(t, "https://ndes.example.com/scep", scepURL)
	})

	t.Run("Smallstep CA not configured", func(t *testing.T) {
		ds := new(mock.DataStore)
		ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
			return &fleet.GroupedCertificateAuthorities{
				Smallstep: []fleet.SmallstepSCEPProxyCA{}, // Empty
			}, nil
		}
		pendingStatus := fleet.MDMDeliveryPending
		ds.GetAppleHostMDMCertificateProfileFunc = func(ctx context.Context, hostUUID, profileUUID, caName string) (*fleet.HostMDMCertificateProfile, error) {
			return &fleet.HostMDMCertificateProfile{
				HostUUID:    hostUUID,
				ProfileUUID: profileUUID,
				Status:      &pendingStatus,
				Type:        fleet.CAConfigSmallstep,
				CAName:      "my-smallstep",
			}, nil
		}
		svc := newTestService(ds)

		identifier := makeIdentifier("host-uuid", "a-profile-uuid", "my-smallstep", "")
		_, err := svc.validateIdentifier(ctx, identifier, false)
		require.Error(t, err)
		assert.Contains(t, err.Error(), MessageSCEPProxyNotConfigured)
	})

	t.Run("Smallstep valid request", func(t *testing.T) {
		ds := new(mock.DataStore)
		ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
			return &fleet.GroupedCertificateAuthorities{
				Smallstep: []fleet.SmallstepSCEPProxyCA{
					{Name: "my-smallstep", URL: "https://smallstep.example.com/scep"},
				},
			}, nil
		}
		pendingStatus := fleet.MDMDeliveryPending
		ds.GetAppleHostMDMCertificateProfileFunc = func(ctx context.Context, hostUUID, profileUUID, caName string) (*fleet.HostMDMCertificateProfile, error) {
			return &fleet.HostMDMCertificateProfile{
				HostUUID:    hostUUID,
				ProfileUUID: profileUUID,
				Status:      &pendingStatus,
				Type:        fleet.CAConfigSmallstep,
				CAName:      "my-smallstep",
			}, nil
		}
		svc := newTestService(ds)

		identifier := makeIdentifier("host-uuid", "a-profile-uuid", "my-smallstep", "")
		scepURL, err := svc.validateIdentifier(ctx, identifier, false)
		require.NoError(t, err)
		assert.Equal(t, "https://smallstep.example.com/scep", scepURL)
	})

	t.Run("Smallstep challenge expired triggers requeue", func(t *testing.T) {
		ds := new(mock.DataStore)
		ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
			return &fleet.GroupedCertificateAuthorities{
				Smallstep: []fleet.SmallstepSCEPProxyCA{
					{Name: "my-smallstep", URL: "https://smallstep.example.com/scep"},
				},
			}, nil
		}
		pendingStatus := fleet.MDMDeliveryPending
		expiredTime := time.Now().Add(-5 * time.Minute) // Expired (>4 minutes)
		ds.GetAppleHostMDMCertificateProfileFunc = func(ctx context.Context, hostUUID, profileUUID, caName string) (*fleet.HostMDMCertificateProfile, error) {
			return &fleet.HostMDMCertificateProfile{
				HostUUID:             hostUUID,
				ProfileUUID:          profileUUID,
				Status:               &pendingStatus,
				Type:                 fleet.CAConfigSmallstep,
				CAName:               "my-smallstep",
				ChallengeRetrievedAt: &expiredTime,
			}, nil
		}
		ds.ResendHostCertificateProfileFunc = func(ctx context.Context, hostUUID, profileUUID string) error {
			assert.Equal(t, "host-uuid", hostUUID)
			assert.Equal(t, "a-profile-uuid", profileUUID)
			return nil
		}
		svc := newTestService(ds)

		identifier := makeIdentifier("host-uuid", "a-profile-uuid", "my-smallstep", "")
		_, err := svc.validateIdentifier(ctx, identifier, true)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "challenge password has expired")
		assert.True(t, ds.ResendHostCertificateProfileFuncInvoked)
		ds.ResendHostCertificateProfileFuncInvoked = false
	})

	t.Run("Smallstep challenge not expired", func(t *testing.T) {
		ds := new(mock.DataStore)
		ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
			return &fleet.GroupedCertificateAuthorities{
				Smallstep: []fleet.SmallstepSCEPProxyCA{
					{Name: "my-smallstep", URL: "https://smallstep.example.com/scep"},
				},
			}, nil
		}
		pendingStatus := fleet.MDMDeliveryPending
		recentTime := time.Now().Add(-2 * time.Minute) // Not expired (<4 minutes)
		ds.GetAppleHostMDMCertificateProfileFunc = func(ctx context.Context, hostUUID, profileUUID, caName string) (*fleet.HostMDMCertificateProfile, error) {
			return &fleet.HostMDMCertificateProfile{
				HostUUID:             hostUUID,
				ProfileUUID:          profileUUID,
				Status:               &pendingStatus,
				Type:                 fleet.CAConfigSmallstep,
				CAName:               "my-smallstep",
				ChallengeRetrievedAt: &recentTime,
			}, nil
		}
		svc := newTestService(ds)

		identifier := makeIdentifier("host-uuid", "a-profile-uuid", "my-smallstep", "")
		scepURL, err := svc.validateIdentifier(ctx, identifier, true)
		require.NoError(t, err)
		assert.Equal(t, "https://smallstep.example.com/scep", scepURL)
	})

	t.Run("Custom SCEP CA not configured", func(t *testing.T) {
		ds := new(mock.DataStore)
		ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
			return &fleet.GroupedCertificateAuthorities{
				CustomScepProxy: []fleet.CustomSCEPProxyCA{}, // Empty
			}, nil
		}
		pendingStatus := fleet.MDMDeliveryPending
		ds.GetAppleHostMDMCertificateProfileFunc = func(ctx context.Context, hostUUID, profileUUID, caName string) (*fleet.HostMDMCertificateProfile, error) {
			return &fleet.HostMDMCertificateProfile{
				HostUUID:    hostUUID,
				ProfileUUID: profileUUID,
				Status:      &pendingStatus,
				Type:        fleet.CAConfigCustomSCEPProxy,
				CAName:      "my-custom-ca",
			}, nil
		}
		svc := newTestService(ds)

		identifier := makeIdentifier("host-uuid", "a-profile-uuid", "my-custom-ca", "test-challenge")
		_, err := svc.validateIdentifier(ctx, identifier, false)
		require.Error(t, err)
		assert.Contains(t, err.Error(), MessageSCEPProxyNotConfigured)
	})

	t.Run("Custom SCEP valid request without challenge check", func(t *testing.T) {
		ds := new(mock.DataStore)
		ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
			return &fleet.GroupedCertificateAuthorities{
				CustomScepProxy: []fleet.CustomSCEPProxyCA{
					{Name: "my-custom-ca", URL: "https://custom-scep.example.com/scep"},
				},
			}, nil
		}
		pendingStatus := fleet.MDMDeliveryPending
		ds.GetAppleHostMDMCertificateProfileFunc = func(ctx context.Context, hostUUID, profileUUID, caName string) (*fleet.HostMDMCertificateProfile, error) {
			return &fleet.HostMDMCertificateProfile{
				HostUUID:    hostUUID,
				ProfileUUID: profileUUID,
				Status:      &pendingStatus,
				Type:        fleet.CAConfigCustomSCEPProxy,
				CAName:      "my-custom-ca",
			}, nil
		}
		svc := newTestService(ds)

		identifier := makeIdentifier("host-uuid", "a-profile-uuid", "my-custom-ca", "test-challenge")
		scepURL, err := svc.validateIdentifier(ctx, identifier, false)
		require.NoError(t, err)
		assert.Equal(t, "https://custom-scep.example.com/scep", scepURL)
	})

	t.Run("Custom SCEP valid challenge consumption", func(t *testing.T) {
		ds := new(mock.DataStore)
		ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
			return &fleet.GroupedCertificateAuthorities{
				CustomScepProxy: []fleet.CustomSCEPProxyCA{
					{Name: "my-custom-ca", URL: "https://custom-scep.example.com/scep"},
				},
			}, nil
		}
		pendingStatus := fleet.MDMDeliveryPending
		ds.GetAppleHostMDMCertificateProfileFunc = func(ctx context.Context, hostUUID, profileUUID, caName string) (*fleet.HostMDMCertificateProfile, error) {
			return &fleet.HostMDMCertificateProfile{
				HostUUID:    hostUUID,
				ProfileUUID: profileUUID,
				Status:      &pendingStatus,
				Type:        fleet.CAConfigCustomSCEPProxy,
				CAName:      "my-custom-ca",
			}, nil
		}
		ds.ConsumeChallengeFunc = func(ctx context.Context, challenge string, scope fleet.ChallengeScope) error {
			assert.Equal(t, "valid-challenge", challenge)
			return nil
		}
		svc := newTestService(ds)

		identifier := makeIdentifier("host-uuid", "a-profile-uuid", "my-custom-ca", "valid-challenge")
		scepURL, err := svc.validateIdentifier(ctx, identifier, true)
		require.NoError(t, err)
		assert.Equal(t, "https://custom-scep.example.com/scep", scepURL)
		assert.True(t, ds.ConsumeChallengeFuncInvoked)
		ds.ConsumeChallengeFuncInvoked = false
	})

	t.Run("Custom SCEP invalid challenge triggers requeue", func(t *testing.T) {
		ds := new(mock.DataStore)
		ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
			return &fleet.GroupedCertificateAuthorities{
				CustomScepProxy: []fleet.CustomSCEPProxyCA{
					{Name: "my-custom-ca", URL: "https://custom-scep.example.com/scep"},
				},
			}, nil
		}
		pendingStatus := fleet.MDMDeliveryPending
		ds.GetAppleHostMDMCertificateProfileFunc = func(ctx context.Context, hostUUID, profileUUID, caName string) (*fleet.HostMDMCertificateProfile, error) {
			return &fleet.HostMDMCertificateProfile{
				HostUUID:    hostUUID,
				ProfileUUID: profileUUID,
				Status:      &pendingStatus,
				Type:        fleet.CAConfigCustomSCEPProxy,
				CAName:      "my-custom-ca",
			}, nil
		}
		ds.ConsumeChallengeFunc = func(ctx context.Context, challenge string, scope fleet.ChallengeScope) error {
			return sql.ErrNoRows // Challenge not found
		}
		ds.ResendHostCertificateProfileFunc = func(ctx context.Context, hostUUID, profileUUID string) error {
			assert.Equal(t, "host-uuid", hostUUID)
			assert.Equal(t, "a-profile-uuid", profileUUID)
			return nil
		}
		svc := newTestService(ds)

		identifier := makeIdentifier("host-uuid", "a-profile-uuid", "my-custom-ca", "invalid-challenge")
		_, err := svc.validateIdentifier(ctx, identifier, true)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "custom scep challenge failed")
		assert.True(t, ds.ConsumeChallengeFuncInvoked)
		assert.True(t, ds.ResendHostCertificateProfileFuncInvoked)
		ds.ConsumeChallengeFuncInvoked = false
		ds.ResendHostCertificateProfileFuncInvoked = false
	})

	// Windows custom SCEP profiles carry the same one-time Fleet challenge as Apple ones, so PKIOperation must consume and validate it
	// rather than forwarding to the CA on the strength of the identifier alone.
	t.Run("Custom SCEP Windows profile enforces challenge check", func(t *testing.T) {
		newDS := func() *mock.DataStore {
			ds := new(mock.DataStore)
			ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
				return &fleet.GroupedCertificateAuthorities{
					CustomScepProxy: []fleet.CustomSCEPProxyCA{
						{Name: "my-custom-ca", URL: "https://custom-scep.example.com/scep"},
					},
				}, nil
			}
			verifyingStatus := fleet.MDMDeliveryVerifying
			ds.GetWindowsHostMDMCertificateProfileFunc = func(ctx context.Context, hostUUID, profileUUID, caName string) (*fleet.HostMDMCertificateProfile, error) {
				return &fleet.HostMDMCertificateProfile{
					HostUUID:    hostUUID,
					ProfileUUID: profileUUID,
					Status:      &verifyingStatus,
					Type:        fleet.CAConfigCustomSCEPProxy,
					CAName:      "my-custom-ca",
				}, nil
			}
			return ds
		}

		t.Run("valid challenge is accepted and consumed", func(t *testing.T) {
			ds := newDS()
			ds.ConsumeChallengeFunc = func(ctx context.Context, challenge string, scope fleet.ChallengeScope) error {
				assert.Equal(t, "valid-challenge", challenge)
				return nil
			}
			svc := newTestService(ds)

			identifier := makeIdentifier("host-uuid", "w-profile-uuid", "my-custom-ca", "valid-challenge")
			scepURL, err := svc.validateIdentifier(ctx, identifier, true)
			require.NoError(t, err)
			assert.Equal(t, "https://custom-scep.example.com/scep", scepURL)
			assert.True(t, ds.ConsumeChallengeFuncInvoked)
		})

		for _, tc := range []struct {
			name       string
			identifier string
		}{
			{name: "missing challenge", identifier: makeIdentifier("host-uuid", "w-profile-uuid", "my-custom-ca", "")},
			{name: "arbitrary challenge", identifier: makeIdentifier("host-uuid", "w-profile-uuid", "my-custom-ca", "wrong123")},
		} {
			t.Run(tc.name+" is rejected", func(t *testing.T) {
				ds := newDS()
				ds.ConsumeChallengeFunc = func(ctx context.Context, challenge string, scope fleet.ChallengeScope) error {
					return sql.ErrNoRows // challenge not found
				}
				// Fleet turned this delivery away.
				ds.ResendWindowsHostCertificateProfileFunc = func(ctx context.Context, hostUUID, profileUUID string) error {
					assert.Equal(t, "host-uuid", hostUUID)
					assert.Equal(t, "w-profile-uuid", profileUUID)
					return nil
				}
				svc := newTestService(ds)

				_, err := svc.validateIdentifier(ctx, tc.identifier, true)
				require.Error(t, err)
				assert.Contains(t, err.Error(), "custom scep challenge failed")
				assert.True(t, ds.ResendWindowsHostCertificateProfileFuncInvoked)
				assert.False(t, ds.ResendHostCertificateProfileFuncInvoked, "Windows profiles must not use the Apple-only resend")
				assert.False(t, ds.ResendHostMDMProfileFuncInvoked, "the admin-initiated resend leaves the stale detail in place and would requeue a terminal row")
			})
		}

		// GetCACaps/GetCACert legitimately precede the challenge, so they must keep working.
		t.Run("non-PKIOperation requests do not require a challenge", func(t *testing.T) {
			ds := newDS()
			svc := newTestService(ds)

			identifier := makeIdentifier("host-uuid", "w-profile-uuid", "my-custom-ca", "")
			scepURL, err := svc.validateIdentifier(ctx, identifier, false)
			require.NoError(t, err)
			assert.Equal(t, "https://custom-scep.example.com/scep", scepURL)
			assert.False(t, ds.ConsumeChallengeFuncInvoked)
		})
	})

	// A profile in "remove" no longer resolves in the datastore, so the proxy rejects the identifier without contacting the CA.
	t.Run("Custom SCEP Windows removed profile is rejected", func(t *testing.T) {
		ds := new(mock.DataStore)
		ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
			return &fleet.GroupedCertificateAuthorities{
				CustomScepProxy: []fleet.CustomSCEPProxyCA{
					{Name: "my-custom-ca", URL: "https://custom-scep.example.com/scep"},
				},
			}, nil
		}
		ds.GetWindowsHostMDMCertificateProfileFunc = func(ctx context.Context, hostUUID, profileUUID, caName string) (*fleet.HostMDMCertificateProfile, error) {
			return nil, nil
		}
		svc := newTestService(ds)

		identifier := makeIdentifier("host-uuid", "w-profile-uuid", "my-custom-ca", "")
		_, err := svc.validateIdentifier(ctx, identifier, false)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unknown identifier in URL path")
		assert.NotContains(t, err.Error(), "custom-scep.example.com", "rejection must not leak the upstream CA URL")
	})

	t.Run("datastore error getting CAs", func(t *testing.T) {
		ds := new(mock.DataStore)
		ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
			return nil, errors.New("database connection failed")
		}
		svc := newTestService(ds)

		identifier := makeIdentifier("host-uuid", "a-profile-uuid", "NDES", "")
		_, err := svc.validateIdentifier(ctx, identifier, false)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "getting grouped certificate authorities")
	})

	t.Run("datastore error getting profile", func(t *testing.T) {
		ds := new(mock.DataStore)
		ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
			return &fleet.GroupedCertificateAuthorities{}, nil
		}
		ds.GetAppleHostMDMCertificateProfileFunc = func(ctx context.Context, hostUUID, profileUUID, caName string) (*fleet.HostMDMCertificateProfile, error) {
			return nil, errors.New("database query failed")
		}
		svc := newTestService(ds)

		identifier := makeIdentifier("host-uuid", "a-profile-uuid", "NDES", "")
		_, err := svc.validateIdentifier(ctx, identifier, false)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "getting host MDM profile")
	})

	t.Run("NDES resend error still returns challenge expired error", func(t *testing.T) {
		ds := new(mock.DataStore)
		ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
			return &fleet.GroupedCertificateAuthorities{
				NDESSCEP: &fleet.NDESSCEPProxyCA{URL: "https://ndes.example.com/scep"},
			}, nil
		}
		pendingStatus := fleet.MDMDeliveryPending
		expiredTime := time.Now().Add(-58 * time.Minute)
		ds.GetAppleHostMDMCertificateProfileFunc = func(ctx context.Context, hostUUID, profileUUID, caName string) (*fleet.HostMDMCertificateProfile, error) {
			return &fleet.HostMDMCertificateProfile{
				HostUUID:             hostUUID,
				ProfileUUID:          profileUUID,
				Status:               &pendingStatus,
				Type:                 fleet.CAConfigNDES,
				CAName:               "NDES",
				ChallengeRetrievedAt: &expiredTime,
			}, nil
		}
		ds.ResendHostCertificateProfileFunc = func(ctx context.Context, hostUUID, profileUUID string) error {
			return errors.New("resend failed")
		}
		svc := newTestService(ds)

		identifier := makeIdentifier("host-uuid", "a-profile-uuid", "NDES", "")
		_, err := svc.validateIdentifier(ctx, identifier, true)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "resending host profile after expired challenge")
	})

	t.Run("default CA name is NDES", func(t *testing.T) {
		ds := new(mock.DataStore)
		ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
			return &fleet.GroupedCertificateAuthorities{
				NDESSCEP: &fleet.NDESSCEPProxyCA{URL: "https://ndes.example.com/scep"},
			}, nil
		}
		pendingStatus := fleet.MDMDeliveryPending
		ds.GetAppleHostMDMCertificateProfileFunc = func(ctx context.Context, hostUUID, profileUUID, caName string) (*fleet.HostMDMCertificateProfile, error) {
			// Verify default CA name is "NDES"
			assert.Equal(t, "NDES", caName)
			return &fleet.HostMDMCertificateProfile{
				HostUUID:    hostUUID,
				ProfileUUID: profileUUID,
				Status:      &pendingStatus,
				Type:        fleet.CAConfigNDES,
				CAName:      "NDES",
			}, nil
		}
		svc := newTestService(ds)

		// Identifier with only host and profile UUID (no CA name)
		identifier := url.PathEscape("host-uuid,a-profile-uuid")
		scepURL, err := svc.validateIdentifier(ctx, identifier, false)
		require.NoError(t, err)
		assert.Equal(t, "https://ndes.example.com/scep", scepURL)
	})

	t.Run("Smallstep CA name mismatch returns not configured", func(t *testing.T) {
		ds := new(mock.DataStore)
		ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
			return &fleet.GroupedCertificateAuthorities{
				Smallstep: []fleet.SmallstepSCEPProxyCA{
					{Name: "other-smallstep", URL: "https://other.example.com/scep"},
				},
			}, nil
		}
		pendingStatus := fleet.MDMDeliveryPending
		ds.GetAppleHostMDMCertificateProfileFunc = func(ctx context.Context, hostUUID, profileUUID, caName string) (*fleet.HostMDMCertificateProfile, error) {
			return &fleet.HostMDMCertificateProfile{
				HostUUID:    hostUUID,
				ProfileUUID: profileUUID,
				Status:      &pendingStatus,
				Type:        fleet.CAConfigSmallstep,
				CAName:      "my-smallstep", // Different from configured
			}, nil
		}
		svc := newTestService(ds)

		identifier := makeIdentifier("host-uuid", "a-profile-uuid", "my-smallstep", "")
		_, err := svc.validateIdentifier(ctx, identifier, false)
		require.Error(t, err)
		assert.Contains(t, err.Error(), MessageSCEPProxyNotConfigured)
	})

	t.Run("Android request", func(t *testing.T) {
		ds := new(mock.DataStore)
		svc := newTestService(ds)

		ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
			return &fleet.GroupedCertificateAuthorities{
				CustomScepProxy: []fleet.CustomSCEPProxyCA{
					{Name: "android-ca", URL: "https://scep.example.com/scep"},
				},
			}, nil
		}

		deliveredStatus := fleet.CertificateTemplateDelivered
		ds.GetCertificateTemplateForHostFunc = func(ctx context.Context, hostUUID string, certificateTemplateID uint) (*fleet.CertificateTemplateForHost, error) {
			assert.Equal(t, "host-uuid", hostUUID)
			assert.Equal(t, uint(1), certificateTemplateID)
			return &fleet.CertificateTemplateForHost{
				HostUUID:              "host-uuid",
				CertificateTemplateID: 1,
				Status:                &deliveredStatus,
				CAType:                fleet.CAConfigCustomSCEPProxy,
				CAName:                "android-ca",
			}, nil
		}

		// Android identifier format: {hostUUID},g{certificateTemplateID},{caType},{challenge}
		identifier := makeIdentifier("host-uuid", "g1", "custom_scep_proxy", "test-challenge")
		scepURL, err := svc.validateIdentifier(ctx, identifier, false)
		require.NoError(t, err)
		assert.Equal(t, "https://scep.example.com/scep", scepURL)
		assert.True(t, ds.GetCertificateTemplateForHostFuncInvoked)
		ds.GetCertificateTemplateForHostFuncInvoked = false
	})

	t.Run("Android invalid certificate template ID", func(t *testing.T) {
		ds := new(mock.DataStore)
		ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
			return &fleet.GroupedCertificateAuthorities{}, nil
		}
		svc := newTestService(ds)

		// Invalid certificate template ID (not a number)
		identifier := makeIdentifier("host-uuid", "ginvalid", "custom_scep_proxy", "test-challenge")
		_, err := svc.validateIdentifier(ctx, identifier, false)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid Android certificate template ID")
	})

	t.Run("Android certificate template not found", func(t *testing.T) {
		ds := new(mock.DataStore)
		ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
			return &fleet.GroupedCertificateAuthorities{}, nil
		}
		ds.GetCertificateTemplateForHostFunc = func(ctx context.Context, hostUUID string, certificateTemplateID uint) (*fleet.CertificateTemplateForHost, error) {
			return nil, sql.ErrNoRows // Not found
		}
		svc := newTestService(ds)

		identifier := makeIdentifier("host-uuid", "g1", "custom_scep_proxy", "test-challenge")
		_, err := svc.validateIdentifier(ctx, identifier, false)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unknown identifier in URL path")
	})

	t.Run("Android certificate template datastore error", func(t *testing.T) {
		ds := new(mock.DataStore)
		ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
			return &fleet.GroupedCertificateAuthorities{}, nil
		}
		ds.GetCertificateTemplateForHostFunc = func(ctx context.Context, hostUUID string, certificateTemplateID uint) (*fleet.CertificateTemplateForHost, error) {
			return nil, errors.New("db down")
		}
		svc := newTestService(ds)

		identifier := makeIdentifier("host-uuid", "g1", "custom_scep_proxy", "test-challenge")
		_, err := svc.validateIdentifier(ctx, identifier, false)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "getting Android certificate template")
		_, isBadRequest := err.(*scepserver.BadRequestError)
		assert.False(t, isBadRequest)
	})

	t.Run("malformed identifier escape", func(t *testing.T) {
		ds := new(mock.DataStore)
		ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
			return &fleet.GroupedCertificateAuthorities{}, nil
		}
		svc := newTestService(ds)

		_, err := svc.validateIdentifier(ctx, "host%zz,g1,x,x", false)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unknown identifier in URL path")
	})

	t.Run("Android status not pending", func(t *testing.T) {
		ds := new(mock.DataStore)
		ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
			return &fleet.GroupedCertificateAuthorities{
				CustomScepProxy: []fleet.CustomSCEPProxyCA{
					{Name: "android-ca", URL: "https://scep.example.com/scep"},
				},
			}, nil
		}
		verifiedStatus := fleet.CertificateTemplateVerified
		ds.GetCertificateTemplateForHostFunc = func(ctx context.Context, hostUUID string, certificateTemplateID uint) (*fleet.CertificateTemplateForHost, error) {
			return &fleet.CertificateTemplateForHost{
				HostUUID:              "host-uuid",
				CertificateTemplateID: 1,
				Status:                &verifiedStatus,
				CAType:                fleet.CAConfigCustomSCEPProxy,
				CAName:                "android-ca",
			}, nil
		}
		svc := newTestService(ds)

		identifier := makeIdentifier("host-uuid", "g1", "custom_scep_proxy", "test-challenge")
		_, err := svc.validateIdentifier(ctx, identifier, false)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "profile status (verified) is not 'pending'")
	})

	t.Run("Android CA not configured", func(t *testing.T) {
		ds := new(mock.DataStore)
		ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
			return &fleet.GroupedCertificateAuthorities{
				CustomScepProxy: []fleet.CustomSCEPProxyCA{}, // Empty - no CAs configured
			}, nil
		}
		deliveredStatus := fleet.CertificateTemplateDelivered
		ds.GetCertificateTemplateForHostFunc = func(ctx context.Context, hostUUID string, certificateTemplateID uint) (*fleet.CertificateTemplateForHost, error) {
			return &fleet.CertificateTemplateForHost{
				HostUUID:              "host-uuid",
				CertificateTemplateID: 1,
				Status:                &deliveredStatus,
				CAType:                fleet.CAConfigCustomSCEPProxy,
				CAName:                "android-ca",
			}, nil
		}
		svc := newTestService(ds)

		identifier := makeIdentifier("host-uuid", "g1", "custom_scep_proxy", "test-challenge")
		_, err := svc.validateIdentifier(ctx, identifier, false)
		require.Error(t, err)
		assert.Contains(t, err.Error(), MessageSCEPProxyNotConfigured)
	})

	t.Run("Android CA name mismatch", func(t *testing.T) {
		ds := new(mock.DataStore)
		ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
			return &fleet.GroupedCertificateAuthorities{
				CustomScepProxy: []fleet.CustomSCEPProxyCA{
					{Name: "other-ca", URL: "https://other.example.com/scep"}, // Different CA name
				},
			}, nil
		}
		deliveredStatus := fleet.CertificateTemplateDelivered
		ds.GetCertificateTemplateForHostFunc = func(ctx context.Context, hostUUID string, certificateTemplateID uint) (*fleet.CertificateTemplateForHost, error) {
			return &fleet.CertificateTemplateForHost{
				HostUUID:              "host-uuid",
				CertificateTemplateID: 1,
				Status:                &deliveredStatus,
				CAType:                fleet.CAConfigCustomSCEPProxy,
				CAName:                "android-ca", // This CA is not configured
			}, nil
		}
		svc := newTestService(ds)

		identifier := makeIdentifier("host-uuid", "g1", "custom_scep_proxy", "test-challenge")
		_, err := svc.validateIdentifier(ctx, identifier, false)
		require.Error(t, err)
		assert.Contains(t, err.Error(), MessageSCEPProxyNotConfigured)
	})

	t.Run("Android with challenge validation", func(t *testing.T) {
		ds := new(mock.DataStore)
		ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
			return &fleet.GroupedCertificateAuthorities{
				CustomScepProxy: []fleet.CustomSCEPProxyCA{
					{Name: "android-ca", URL: "https://scep.example.com/scep"},
				},
			}, nil
		}
		deliveredStatus := fleet.CertificateTemplateDelivered
		ds.GetCertificateTemplateForHostFunc = func(ctx context.Context, hostUUID string, certificateTemplateID uint) (*fleet.CertificateTemplateForHost, error) {
			return &fleet.CertificateTemplateForHost{
				HostUUID:              "host-uuid",
				CertificateTemplateID: 1,
				Status:                &deliveredStatus,
				CAType:                fleet.CAConfigCustomSCEPProxy,
				CAName:                "android-ca",
			}, nil
		}
		ds.ConsumeChallengeFunc = func(ctx context.Context, challenge string, scope fleet.ChallengeScope) error {
			assert.Equal(t, "valid-challenge", challenge)
			return nil
		}
		svc := newTestService(ds)

		identifier := makeIdentifier("host-uuid", "g1", "custom_scep_proxy", "valid-challenge")
		scepURL, err := svc.validateIdentifier(ctx, identifier, true) // checkChallenge=true
		require.NoError(t, err)
		assert.Equal(t, "https://scep.example.com/scep", scepURL)
		assert.True(t, ds.ConsumeChallengeFuncInvoked)
		ds.ConsumeChallengeFuncInvoked = false
	})

	t.Run("Android invalid challenge triggers requeue", func(t *testing.T) {
		ds := new(mock.DataStore)
		ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
			return &fleet.GroupedCertificateAuthorities{
				CustomScepProxy: []fleet.CustomSCEPProxyCA{
					{Name: "android-ca", URL: "https://scep.example.com/scep"},
				},
			}, nil
		}
		deliveredStatus := fleet.CertificateTemplateDelivered
		ds.GetCertificateTemplateForHostFunc = func(ctx context.Context, hostUUID string, certificateTemplateID uint) (*fleet.CertificateTemplateForHost, error) {
			return &fleet.CertificateTemplateForHost{
				HostUUID:              "host-uuid",
				CertificateTemplateID: 1,
				Status:                &deliveredStatus,
				CAType:                fleet.CAConfigCustomSCEPProxy,
				CAName:                "android-ca",
			}, nil
		}
		ds.ConsumeChallengeFunc = func(ctx context.Context, challenge string, scope fleet.ChallengeScope) error {
			return sql.ErrNoRows // Challenge not found/expired
		}
		ds.ResendHostCertificateProfileFunc = func(ctx context.Context, hostUUID, profileUUID string) error {
			assert.Equal(t, "host-uuid", hostUUID)
			assert.Equal(t, "g1", profileUUID)
			return nil
		}
		svc := newTestService(ds)

		identifier := makeIdentifier("host-uuid", "g1", "custom_scep_proxy", "invalid-challenge")
		_, err := svc.validateIdentifier(ctx, identifier, true)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "custom scep challenge failed")
		assert.True(t, ds.ConsumeChallengeFuncInvoked)
		assert.True(t, ds.ResendHostCertificateProfileFuncInvoked)
		ds.ConsumeChallengeFuncInvoked = false
		ds.ResendHostCertificateProfileFuncInvoked = false
	})

	t.Run("Android datastore error getting templates", func(t *testing.T) {
		ds := new(mock.DataStore)
		ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
			return &fleet.GroupedCertificateAuthorities{}, nil
		}
		ds.GetCertificateTemplateForHostFunc = func(ctx context.Context, hostUUID string, certificateTemplateID uint) (*fleet.CertificateTemplateForHost, error) {
			return nil, errors.New("database connection failed")
		}
		svc := newTestService(ds)

		identifier := makeIdentifier("host-uuid", "g1", "custom_scep_proxy", "test-challenge")
		_, err := svc.validateIdentifier(ctx, identifier, false)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "getting Android certificate template")
	})

	t.Run("Android without a challenge in the identifier is rejected", func(t *testing.T) {
		ds := new(mock.DataStore)
		ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
			return &fleet.GroupedCertificateAuthorities{
				CustomScepProxy: []fleet.CustomSCEPProxyCA{
					{Name: "android-ca", URL: "https://scep.example.com/scep"},
				},
			}, nil
		}
		deliveredStatus := fleet.CertificateTemplateDelivered
		ds.GetCertificateTemplateForHostFunc = func(ctx context.Context, hostUUID string, certificateTemplateID uint) (*fleet.CertificateTemplateForHost, error) {
			return &fleet.CertificateTemplateForHost{
				HostUUID:              "host-uuid",
				CertificateTemplateID: 1,
				Status:                &deliveredStatus,
				CAType:                fleet.CAConfigCustomSCEPProxy,
				CAName:                "android-ca",
			}, nil
		}
		// Only the challenge Fleet stored for the template would be accepted.
		ds.ConsumeChallengeFunc = func(ctx context.Context, challenge string, scope fleet.ChallengeScope) error {
			if challenge == "template-challenge" {
				return nil
			}
			return sql.ErrNoRows
		}
		ds.ResendHostCertificateProfileFunc = func(ctx context.Context, hostUUID, profileUUID string) error {
			return nil
		}
		svc := newTestService(ds)

		identifier := makeIdentifier("host-uuid", "g1", "custom_scep_proxy", "")
		_, err := svc.validateIdentifier(ctx, identifier, true)
		require.ErrorContains(t, err, "custom scep challenge failed")
	})

	t.Run("Custom SCEP challenge is only accepted for the delivery it was created for", func(t *testing.T) {
		const challenge = "valid-challenge"
		for _, tc := range []struct {
			name        string
			profileUUID string
			// identifierCA is the third field of the identifier: the CA name, or the CA type on Android.
			identifierCA string
			scope        fleet.ChallengeScope
		}{
			{
				name: "Apple", profileUUID: "a-profile-uuid", identifierCA: "my-custom-ca",
				scope: fleet.ChallengeScope{HostUUID: "host-uuid", ProfileUUID: "a-profile-uuid", CAName: "my-custom-ca"},
			},
			{
				name: "Windows", profileUUID: "w-profile-uuid", identifierCA: "my-custom-ca",
				scope: fleet.ChallengeScope{HostUUID: "host-uuid", ProfileUUID: "w-profile-uuid", CAName: "my-custom-ca"},
			},
			{
				name: "Android", profileUUID: "g1", identifierCA: "custom_scep_proxy",
				scope: fleet.ChallengeScope{HostUUID: "host-uuid", ProfileUUID: "g1"},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				newDS := func() *mock.DataStore {
					ds := new(mock.DataStore)
					ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
						return &fleet.GroupedCertificateAuthorities{
							CustomScepProxy: []fleet.CustomSCEPProxyCA{
								{Name: "my-custom-ca", URL: "https://custom-scep.example.com/scep"},
								{Name: "other-ca", URL: "https://other-scep.example.com/scep"},
							},
						}, nil
					}
					pendingStatus := fleet.MDMDeliveryPending
					getProfile := func(ctx context.Context, hostUUID, profileUUID, caName string) (*fleet.HostMDMCertificateProfile, error) {
						return &fleet.HostMDMCertificateProfile{
							HostUUID:    hostUUID,
							ProfileUUID: profileUUID,
							Status:      &pendingStatus,
							Type:        fleet.CAConfigCustomSCEPProxy,
							CAName:      caName,
						}, nil
					}
					ds.GetAppleHostMDMCertificateProfileFunc = getProfile
					ds.GetWindowsHostMDMCertificateProfileFunc = getProfile
					deliveredStatus := fleet.CertificateTemplateDelivered
					ds.GetCertificateTemplateForHostFunc = func(ctx context.Context, hostUUID string, certificateTemplateID uint) (*fleet.CertificateTemplateForHost, error) {
						return &fleet.CertificateTemplateForHost{
							HostUUID:              hostUUID,
							CertificateTemplateID: certificateTemplateID,
							Status:                &deliveredStatus,
							CAType:                fleet.CAConfigCustomSCEPProxy,
							CAName:                "my-custom-ca",
						}, nil
					}
					// Stands in for the datastore, which only knows the challenge for the scope it was created with.
					ds.ConsumeChallengeFunc = func(ctx context.Context, got string, scope fleet.ChallengeScope) error {
						if got == challenge && scope == tc.scope {
							return nil
						}
						return sql.ErrNoRows
					}
					resend := func(ctx context.Context, hostUUID, profileUUID string) error { return nil }
					ds.ResendHostCertificateProfileFunc = resend
					ds.ResendWindowsHostCertificateProfileFunc = resend
					return ds
				}

				_, err := newTestService(newDS()).validateIdentifier(ctx,
					makeIdentifier("host-uuid", tc.profileUUID, tc.identifierCA, challenge), true)
				require.NoError(t, err)

				_, err = newTestService(newDS()).validateIdentifier(ctx,
					makeIdentifier("other-host-uuid", tc.profileUUID, tc.identifierCA, challenge), true)
				require.ErrorContains(t, err, "custom scep challenge failed")

				if tc.scope.CAName != "" {
					_, err = newTestService(newDS()).validateIdentifier(ctx,
						makeIdentifier("host-uuid", tc.profileUUID, "other-ca", challenge), true)
					require.ErrorContains(t, err, "custom scep challenge failed")
				}
			})
		}
	})
}

func TestClassifySCEPProxyError(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"nil", nil, "unknown error"},
		{"deadline exceeded", context.DeadlineExceeded, "timeout"},
		{"wrapped deadline", fmt.Errorf("doing PKIOperation: %w", context.DeadlineExceeded), "timeout"},
		{"net timeout", os.ErrDeadlineExceeded, "timeout"}, // implements net.Error with Timeout() == true
		{"http 500", errors.New("http request failed with status 500 Internal Server Error, msg: boom"), "HTTP 500"},
		{"http 403", errors.New("http request failed with status 403 Forbidden, msg: denied"), "HTTP 403"},
		{"connection refused", errors.New("dial tcp 10.0.0.1:80: connect: connection refused"), "connection refused"},
		{"dns", errors.New("dial tcp: lookup ca.invalid: no such host"), "DNS resolution error"},
		{"generic", errors.New("something unexpected happened"), "upstream error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, classifySCEPProxyError(tc.err))
		})
	}
}

func TestRecordWindowsSCEPProxyFailure(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	newSvc := func(ds *mock.DataStore) *scepProxyService {
		return &scepProxyService{ds: ds, debugLogger: logger}
	}
	const winID = "host-uuid,w-profile-uuid,ca,challenge"
	upstreamErr := errors.New("http request failed with status 500 Internal Server Error, msg: boom")

	t.Run("records a real upstream error for a Windows profile", func(t *testing.T) {
		ds := new(mock.DataStore)
		var gotDetail string
		ds.SetMDMWindowsHostProfileFailedOrRetryFunc = func(_ context.Context, hostUUID, profileUUID, detail string, _ bool) (bool, bool, error) {
			assert.Equal(t, "host-uuid", hostUUID)
			assert.Equal(t, "w-profile-uuid", profileUUID)
			gotDetail = detail
			return false, false, nil
		}
		newSvc(ds).recordWindowsSCEPProxyFailure(context.Background(), winID, "PKIOperation", false, upstreamErr)
		require.True(t, ds.SetMDMWindowsHostProfileFailedOrRetryFuncInvoked)
		assert.Equal(t, "SCEP PKIOperation failed: HTTP 500", gotDetail)
	})

	t.Run("records with a live context even when the request deadline is exceeded", func(t *testing.T) {
		ds := new(mock.DataStore)
		ds.SetMDMWindowsHostProfileFailedOrRetryFunc = func(ctx context.Context, _, _, _ string, _ bool) (bool, bool, error) {
			// The write must be detached from the expired request context (WithoutCancel), or it would fail to persist
			// the failure we just observed. This assertion is what actually guards that detach.
			assert.NoError(t, ctx.Err())
			return false, false, nil
		}
		// Deadline already in the past (as after an upstream timeout): ctx.Err() is DeadlineExceeded, which must NOT
		// skip recording - only true cancellation does.
		ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Hour))
		defer cancel()
		newSvc(ds).recordWindowsSCEPProxyFailure(ctx, winID, "PKIOperation", false, upstreamErr)
		require.True(t, ds.SetMDMWindowsHostProfileFailedOrRetryFuncInvoked)
	})

	for _, changed := range []bool{true, false} {
		t.Run(fmt.Sprintf("logs the failure as recorded only if the profile changed (changed=%t)", changed), func(t *testing.T) {
			ds := new(mock.DataStore)
			ds.SetMDMWindowsHostProfileFailedOrRetryFunc = func(context.Context, string, string, string, bool) (bool, bool, error) {
				return changed, false, nil
			}
			var logs bytes.Buffer
			svc := &scepProxyService{ds: ds, debugLogger: slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))}
			svc.recordWindowsSCEPProxyFailure(t.Context(), winID, "PKIOperation", false, upstreamErr)
			assert.Equal(t, changed, strings.Contains(logs.String(), "recorded Windows SCEP proxy failure"), logs.String())
		})
	}

	// Cases where the failure must NOT be recorded. t.Fatal in the mock is the assertion.
	canceledCtx, cancelFn := context.WithCancel(context.Background())
	cancelFn()
	for _, tc := range []struct {
		name string
		ctx  context.Context
		id   string
		err  error
	}{
		{"a canceled upstream error", context.Background(), winID, context.Canceled},
		{"a canceled request context", canceledCtx, winID, upstreamErr},
		{"a non-Windows profile", context.Background(), "host-uuid,a-apple-profile,ca,challenge", upstreamErr},
		{"a malformed identifier", context.Background(), "garbage-without-commas", upstreamErr},
	} {
		t.Run("skips "+tc.name, func(t *testing.T) {
			ds := new(mock.DataStore)
			ds.SetMDMWindowsHostProfileFailedOrRetryFunc = func(context.Context, string, string, string, bool) (bool, bool, error) {
				t.Fatalf("must not record a failure for %s", tc.name)
				return false, false, nil
			}
			newSvc(ds).recordWindowsSCEPProxyFailure(tc.ctx, tc.id, "PKIOperation", false, tc.err)
		})
	}
}

func TestGetCACert(t *testing.T) {
	caCert := sceptest.CACertificate(t)
	var gotQuery url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.Query()
		w.Header().Set("Content-Type", "application/x-x509-ca-cert")
		_, _ = w.Write(caCert.Raw)
	}))
	t.Cleanup(srv.Close)

	ds := new(mock.DataStore)
	ds.GetGroupedCertificateAuthoritiesFunc = func(context.Context, bool) (*fleet.GroupedCertificateAuthorities, error) {
		return &fleet.GroupedCertificateAuthorities{
			CustomScepProxy: []fleet.CustomSCEPProxyCA{{Name: "ca", URL: srv.URL + "/scep"}},
		}, nil
	}
	certProfile := func(_ context.Context, hostUUID, profileUUID, caName string) (*fleet.HostMDMCertificateProfile, error) {
		return &fleet.HostMDMCertificateProfile{
			HostUUID:    hostUUID,
			ProfileUUID: profileUUID,
			Status:      new(fleet.MDMDeliveryPending),
			Type:        fleet.CAConfigCustomSCEPProxy,
			CAName:      caName,
		}, nil
	}
	ds.GetAppleHostMDMCertificateProfileFunc = certProfile
	ds.GetWindowsHostMDMCertificateProfileFunc = certProfile
	svc := &scepProxyService{ds: ds, debugLogger: slog.New(slog.DiscardHandler)}

	t.Run("Windows drops its hard-coded message", func(t *testing.T) {
		_, _, err := svc.GetCACert(t.Context(), "default", "host-uuid,w-profile-uuid,ca")
		require.NoError(t, err)
		assert.NotContains(t, gotQuery, "message")
	})

	t.Run("Apple forwards the message", func(t *testing.T) {
		_, _, err := svc.GetCACert(t.Context(), "MyCA", "host-uuid,a-profile-uuid,ca")
		require.NoError(t, err)
		assert.Equal(t, "MyCA", gotQuery.Get("message"))
	})
}

func TestSCEPProxyRecordsWindowsFailure(t *testing.T) {
	failingCA := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(failingCA.Close)
	workingCA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ca-cert"))
	}))
	t.Cleanup(workingCA.Close)

	newDS := func(caURL string) *mock.DataStore {
		ds := new(mock.DataStore)
		ds.GetGroupedCertificateAuthoritiesFunc = func(context.Context, bool) (*fleet.GroupedCertificateAuthorities, error) {
			return &fleet.GroupedCertificateAuthorities{
				CustomScepProxy: []fleet.CustomSCEPProxyCA{{Name: "my-custom-ca", URL: caURL}},
			}, nil
		}
		profile := func(hostUUID, profileUUID string, status fleet.MDMDeliveryStatus) *fleet.HostMDMCertificateProfile {
			return &fleet.HostMDMCertificateProfile{
				HostUUID:    hostUUID,
				ProfileUUID: profileUUID,
				Status:      &status,
				Type:        fleet.CAConfigCustomSCEPProxy,
				CAName:      "my-custom-ca",
			}
		}
		ds.GetWindowsHostMDMCertificateProfileFunc = func(_ context.Context, hostUUID, profileUUID, _ string) (*fleet.HostMDMCertificateProfile, error) {
			return profile(hostUUID, profileUUID, fleet.MDMDeliveryVerifying), nil
		}
		ds.GetAppleHostMDMCertificateProfileFunc = func(_ context.Context, hostUUID, profileUUID, _ string) (*fleet.HostMDMCertificateProfile, error) {
			return profile(hostUUID, profileUUID, fleet.MDMDeliveryPending), nil
		}
		return ds
	}
	logger := slog.New(slog.DiscardHandler)

	t.Run("GetCACert on a Windows profile records the failure", func(t *testing.T) {
		ds := newDS(failingCA.URL)
		var gotHost, gotProfile, gotDetail string
		var gotOnlyIfVerifying bool
		ds.SetMDMWindowsHostProfileFailedOrRetryFunc = func(_ context.Context, hostUUID, profileUUID, detail string, onlyIfVerifying bool) (bool, bool, error) {
			gotHost, gotProfile, gotDetail, gotOnlyIfVerifying = hostUUID, profileUUID, detail, onlyIfVerifying
			return true, true, nil
		}

		_, _, err := NewSCEPProxyService(ds, logger, nil).GetCACert(t.Context(), "", "host-uuid,w-profile-uuid,my-custom-ca,challenge")
		require.ErrorContains(t, err, "Could not GetCACert from SCEP server")
		assert.Equal(t, "SCEP GetCACert failed: HTTP 404", gotDetail)
		assert.Equal(t, "host-uuid", gotHost)
		assert.Equal(t, "w-profile-uuid", gotProfile)
		assert.True(t, gotOnlyIfVerifying, "GetCACert can't tell a replayed delivery from the current one")
	})

	t.Run("PKIOperation on a Windows profile records the failure", func(t *testing.T) {
		ds := newDS(failingCA.URL)
		ds.ConsumeChallengeFunc = func(context.Context, string, fleet.ChallengeScope) error { return nil }
		var gotDetail string
		gotOnlyIfVerifying := true
		ds.SetMDMWindowsHostProfileFailedOrRetryFunc = func(_ context.Context, _, _, detail string, onlyIfVerifying bool) (bool, bool, error) {
			gotDetail, gotOnlyIfVerifying = detail, onlyIfVerifying
			return true, true, nil
		}

		_, err := NewSCEPProxyService(ds, logger, nil).PKIOperation(t.Context(), []byte("pki-message"),
			"host-uuid,w-profile-uuid,my-custom-ca,challenge")
		require.ErrorContains(t, err, "Could not do PKIOperation on SCEP server")
		assert.Equal(t, "SCEP PKIOperation failed: HTTP 404", gotDetail)
		assert.False(t, gotOnlyIfVerifying, "a PKIOperation that passed the challenge belongs to the current delivery")
	})

	t.Run("GetCACert on an Apple profile records nothing", func(t *testing.T) {
		ds := newDS(failingCA.URL)
		ds.SetMDMWindowsHostProfileFailedOrRetryFunc = func(context.Context, string, string, string, bool) (bool, bool, error) {
			t.Fatal("must not record a Windows failure for an Apple profile")
			return false, false, nil
		}

		_, _, err := NewSCEPProxyService(ds, logger, nil).GetCACert(t.Context(), "", "host-uuid,a-profile-uuid,my-custom-ca,challenge")
		require.ErrorContains(t, err, "Could not GetCACert from SCEP server")
	})

	t.Run("successful GetCACert records nothing", func(t *testing.T) {
		ds := newDS(workingCA.URL)
		ds.SetMDMWindowsHostProfileFailedOrRetryFunc = func(context.Context, string, string, string, bool) (bool, bool, error) {
			t.Fatal("must not record a failure when the CA answered")
			return false, false, nil
		}

		res, _, err := NewSCEPProxyService(ds, logger, nil).GetCACert(t.Context(), "", "host-uuid,w-profile-uuid,my-custom-ca,challenge")
		require.NoError(t, err)
		assert.Equal(t, "ca-cert", string(res))
	})
}

// The three classified failures need someone to act before Fleet could succeed, so they fail the profile against the
// host. Everything else is an unclassified failure talking to the admin URL, which clears on its own, so callers leave
// the profile queued instead. Keep this in step with TestNDESChallengeErrorToDetail below: they classify the same set.
func TestIsTerminalNDESChallengeError(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"invalid credentials", NewNDESInvalidError("invalid admin URL or credentials"), true},
		{"password cache full", NewNDESPasswordCacheFullError("the password cache is full"), true},
		{"insufficient permissions", NewNDESInsufficientPermissionsError("account lacks permissions"), true},
		{"wrapped terminal error is still terminal", fmt.Errorf("scraping challenge: %w", NewNDESPasswordCacheFullError("full")), true},
		{"connection refused", errors.New("sending request: dial tcp 10.0.0.10:80: connect: connection refused"), false},
		{"NDES answered 503", NewNDESTransientError("NDES admin URL returned status 503"), false},
		{"wrapped transient error is still transient", fmt.Errorf("scraping challenge: %w", NewNDESTransientError("status 502")), false},
		{"timeout", context.DeadlineExceeded, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, IsTerminalNDESChallengeError(tc.err))
		})
	}
}

func TestNDESChallengeErrorToDetail(t *testing.T) {
	varName := fleet.FleetVarNDESSCEPChallenge.WithPrefix()

	for _, tc := range []struct {
		name            string
		err             error
		wantContains    []string
		wantNotContains []string
	}{
		{
			name:         "invalid credentials points to Certificate authorities",
			err:          NewNDESInvalidError("invalid admin URL or credentials"),
			wantContains: []string{"Invalid NDES admin credentials", varName, "Settings > Integrations > Certificate authorities."},
			// Regression guard: must not point to the renamed/removed UI location.
			wantNotContains: []string{"Mobile Device Management", "Simple Certificate Enrollment Protocol", "Certificate enrollment"},
		},
		{
			name:         "password cache full",
			err:          NewNDESPasswordCacheFullError("the password cache is full"),
			wantContains: []string{"The NDES password cache is full", varName, "increase the number of cached passwords"},
		},
		{
			name:         "insufficient permissions",
			err:          NewNDESInsufficientPermissionsError("account lacks permissions"),
			wantContains: []string{"does not have sufficient permissions to enroll with SCEP", varName, "NDES SCEP enroll permissions"},
		},
		{
			name:         "unknown error falls through to default",
			err:          errors.New("some unexpected failure"),
			wantContains: []string{varName, "some unexpected failure"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, detail := range []string{NDESChallengeErrorToDetail(tc.err), NDESChallengeErrorToScriptDetail(tc.err)} {
				for _, want := range tc.wantContains {
					assert.Contains(t, detail, want)
				}
				for _, notWant := range tc.wantNotContains {
					assert.NotContains(t, detail, notWant)
				}
			}
		})
	}

	// only profile delivery leaves the work queued, so only its message promises a retry
	t.Run("transient", func(t *testing.T) {
		err := NewNDESTransientError("NDES admin URL returned status 503")
		assert.Equal(t, "Fleet couldn't reach NDES to populate "+varName+" and will try again. NDES admin URL returned status 503",
			NDESChallengeErrorToDetail(err))
		assert.Equal(t, "Fleet couldn't reach NDES to populate "+varName+". NDES admin URL returned status 503",
			NDESChallengeErrorToScriptDetail(err))
	})
}

// End to end through GetNDESSCEPChallenge: a 503 must come back as a transient error the classifier calls non-terminal,
// while a 401 stays terminal with the credentials message.
func TestGetNDESSCEPChallengeStatusClassification(t *testing.T) {
	for _, tc := range []struct {
		name         string
		code         int
		wantTerminal bool
	}{
		{"service unavailable is transient", http.StatusServiceUnavailable, false},
		{"unauthorized is terminal", http.StatusUnauthorized, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.code)
			}))
			defer srv.Close()

			timeout := 5 * time.Second
			svc := NewSCEPConfigService(slog.New(slog.DiscardHandler), &timeout)
			_, err := svc.GetNDESSCEPChallenge(context.Background(), fleet.NDESSCEPProxyCA{
				AdminURL: srv.URL, Username: "u", Password: "p",
			})
			require.Error(t, err)
			assert.Equal(t, tc.wantTerminal, IsTerminalNDESChallengeError(err))
		})
	}
}

// A Windows NDES request must carry the command UUID of the delivery the host is installing, because nothing else in
// the URL is secret. A request that doesn't is turned away without touching the CA or the host's profile.
func TestSCEPProxyWindowsNDESCommandBinding(t *testing.T) {
	var ndesHits int
	ndes := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ndesHits++
		if r.URL.Query().Get("operation") == "PKIOperation" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte("ndes-response"))
	}))
	t.Cleanup(ndes.Close)

	const commandUUID = "11111111-2222-4333-8444-555555555555"
	newDS := func(t *testing.T, platformPrefix string, status fleet.MDMDeliveryStatus, rowCommandUUID string,
		challengeRetrievedAt time.Time,
	) *mock.DataStore {
		ds := new(mock.DataStore)
		ds.GetGroupedCertificateAuthoritiesFunc = func(context.Context, bool) (*fleet.GroupedCertificateAuthorities, error) {
			return &fleet.GroupedCertificateAuthorities{NDESSCEP: &fleet.NDESSCEPProxyCA{URL: ndes.URL + "/scep"}}, nil
		}
		row := func(_ context.Context, hostUUID, profileUUID, caName string) (*fleet.HostMDMCertificateProfile, error) {
			p := &fleet.HostMDMCertificateProfile{
				HostUUID:             hostUUID,
				ProfileUUID:          profileUUID,
				Status:               &status,
				Type:                 fleet.CAConfigNDES,
				CAName:               caName,
				ChallengeRetrievedAt: &challengeRetrievedAt,
			}
			if platformPrefix == fleet.MDMWindowsProfileUUIDPrefix {
				p.CommandUUID = rowCommandUUID
			}
			return p, nil
		}
		ds.GetWindowsHostMDMCertificateProfileFunc = row
		ds.GetAppleHostMDMCertificateProfileFunc = row
		ds.SetMDMWindowsHostProfileFailedOrRetryFunc = func(context.Context, string, string, string, bool) (bool, bool, error) {
			return true, true, nil
		}
		ds.ResendWindowsHostCertificateProfileFunc = func(context.Context, string, string) error { return nil }
		ds.ResendHostCertificateProfileFunc = func(context.Context, string, string) error { return nil }
		ndesHits = 0
		return ds
	}
	recent := time.Now().Add(-time.Minute)
	expired := time.Now().Add(-58 * time.Minute)
	logger := slog.New(slog.DiscardHandler)

	requireRefused := func(t *testing.T, ds *mock.DataStore, err error) {
		t.Helper()
		var badReq *scepserver.BadRequestError
		require.ErrorAs(t, err, &badReq)
		require.Zero(t, ndesHits, "the request must not reach NDES")
		require.False(t, ds.SetMDMWindowsHostProfileFailedOrRetryFuncInvoked, "the request must not be charged to the host")
		require.False(t, ds.ResendWindowsHostCertificateProfileFuncInvoked, "the request must not queue a redelivery")
	}

	for _, tc := range []struct {
		name           string
		rowCommandUUID string
		identifier     string
	}{
		{name: "without a command UUID", rowCommandUUID: commandUUID, identifier: "host-uuid,w-profile-uuid,NDES"},
		{name: "with an empty command UUID", rowCommandUUID: commandUUID, identifier: "host-uuid,w-profile-uuid,NDES,"},
		{
			name: "with another command UUID", rowCommandUUID: commandUUID,
			identifier: "host-uuid,w-profile-uuid,NDES,99999999-2222-4333-8444-555555555555",
		},
		{name: "when the row has no command UUID", rowCommandUUID: "", identifier: "host-uuid,w-profile-uuid,NDES"},
		{name: "when the row has no command UUID and the URL an empty one", rowCommandUUID: "", identifier: "host-uuid,w-profile-uuid,NDES,"},
	} {
		t.Run("PKIOperation "+tc.name+" is refused", func(t *testing.T) {
			ds := newDS(t, fleet.MDMWindowsProfileUUIDPrefix, fleet.MDMDeliveryVerifying, tc.rowCommandUUID, recent)
			_, err := NewSCEPProxyService(ds, logger, nil).PKIOperation(t.Context(), []byte("junk"), url.PathEscape(tc.identifier))
			requireRefused(t, ds, err)
		})
		t.Run("GetCACaps "+tc.name+" is refused", func(t *testing.T) {
			ds := newDS(t, fleet.MDMWindowsProfileUUIDPrefix, fleet.MDMDeliveryVerifying, tc.rowCommandUUID, recent)
			_, err := NewSCEPProxyService(ds, logger, nil).GetCACaps(t.Context(), url.PathEscape(tc.identifier))
			requireRefused(t, ds, err)
		})
		t.Run("GetCACert "+tc.name+" is refused", func(t *testing.T) {
			ds := newDS(t, fleet.MDMWindowsProfileUUIDPrefix, fleet.MDMDeliveryVerifying, tc.rowCommandUUID, recent)
			_, _, err := NewSCEPProxyService(ds, logger, nil).GetCACert(t.Context(), "default", url.PathEscape(tc.identifier))
			requireRefused(t, ds, err)
		})
	}

	matching := url.PathEscape("host-uuid,w-profile-uuid,NDES," + commandUUID)

	t.Run("PKIOperation with the delivery's command UUID is forwarded and a CA failure is charged", func(t *testing.T) {
		ds := newDS(t, fleet.MDMWindowsProfileUUIDPrefix, fleet.MDMDeliveryVerifying, commandUUID, recent)
		var gotOnlyIfVerifying bool
		ds.SetMDMWindowsHostProfileFailedOrRetryFunc = func(_ context.Context, _, _, _ string, onlyIfVerifying bool) (bool, bool, error) {
			gotOnlyIfVerifying = onlyIfVerifying
			return true, true, nil
		}
		_, err := NewSCEPProxyService(ds, logger, nil).PKIOperation(t.Context(), []byte("pki-message"), matching)
		require.ErrorContains(t, err, "Could not do PKIOperation on SCEP server")
		require.NotZero(t, ndesHits)
		require.True(t, ds.SetMDMWindowsHostProfileFailedOrRetryFuncInvoked)
		require.False(t, gotOnlyIfVerifying)
	})

	t.Run("GetCACaps and GetCACert with the delivery's command UUID are forwarded", func(t *testing.T) {
		ds := newDS(t, fleet.MDMWindowsProfileUUIDPrefix, fleet.MDMDeliveryPending, commandUUID, recent)
		svc := NewSCEPProxyService(ds, logger, nil)
		res, err := svc.GetCACaps(t.Context(), matching)
		require.NoError(t, err)
		require.Equal(t, "ndes-response", string(res))
		res, _, err = svc.GetCACert(t.Context(), "default", matching)
		require.NoError(t, err)
		require.Equal(t, "ndes-response", string(res))
		require.Equal(t, 2, ndesHits)
	})

	t.Run("expired challenge is redelivered only for the delivery's command UUID", func(t *testing.T) {
		ds := newDS(t, fleet.MDMWindowsProfileUUIDPrefix, fleet.MDMDeliveryVerifying, commandUUID, expired)
		_, err := NewSCEPProxyService(ds, logger, nil).PKIOperation(t.Context(), []byte("junk"),
			url.PathEscape("host-uuid,w-profile-uuid,NDES"))
		requireRefused(t, ds, err)

		_, err = NewSCEPProxyService(ds, logger, nil).PKIOperation(t.Context(), []byte("pki-message"), matching)
		require.ErrorContains(t, err, "challenge password has expired")
		require.True(t, ds.ResendWindowsHostCertificateProfileFuncInvoked)
		require.Zero(t, ndesHits)
	})

	t.Run("Apple NDES keeps the three-field identifier", func(t *testing.T) {
		ds := newDS(t, fleet.MDMAppleProfileUUIDPrefix, fleet.MDMDeliveryPending, "", recent)
		res, err := NewSCEPProxyService(ds, logger, nil).GetCACaps(t.Context(), url.PathEscape("host-uuid,a-profile-uuid,NDES"))
		require.NoError(t, err)
		require.Equal(t, "ndes-response", string(res))
	})
}
