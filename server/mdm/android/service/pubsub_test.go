package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/WatchBeam/clock"
	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxdb"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/android"
	android_mock "github.com/fleetdm/fleet/v4/server/mdm/android/mock"
	"github.com/fleetdm/fleet/v4/server/mdm/android/service/androidmgmt"
	common_mysql "github.com/fleetdm/fleet/v4/server/platform/mysql"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/androidmanagement/v1"
	"google.golang.org/api/googleapi"
)

// sha256 of "TestBrand:test-serial". Will need to be updated if our test enrollment message changes
var testBrandTestSerialHashed = "9c311e05af14f958bd65188796e41fcc8a7b0ff913bfea4f11f31c96c6f052b0"

func createAndroidService(t *testing.T, opts ...ServiceOption) (android.Service, *AndroidMockDS) {
	return createAndroidServiceWithActivity(t, noopNewActivity, opts...)
}

func createAndroidServiceWithActivity(t *testing.T, newActivity fleet.NewActivityFunc, opts ...ServiceOption) (android.Service, *AndroidMockDS) {
	androidAPIClient := android_mock.Client{}
	androidAPIClient.InitCommonMocks()
	androidAPIClient.InitDeviceLookupMocks()
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))
	mockDS := InitCommonDSMocks()
	mockDS.Store.GetEnterpriseFunc = func(ctx context.Context) (*android.Enterprise, error) {
		return &android.Enterprise{EnterpriseID: "mock-enterprise-id"}, nil
	}
	svc, err := NewServiceWithClient(logger, mockDS, &androidAPIClient, &mockDS.DataStore, newActivity, config.AndroidAgentConfig{}, opts...)
	require.NoError(t, err)

	return svc, mockDS
}

func withIdPAccountEmails(t *testing.T, mockDS *AndroidMockDS) {
	prev := mockDS.GetMDMIdPAccountByUUIDFunc
	t.Cleanup(func() { mockDS.GetMDMIdPAccountByUUIDFunc = prev })
	mockDS.GetMDMIdPAccountByUUIDFunc = func(ctx context.Context, uuid string) (*fleet.MDMIdPAccount, error) {
		return &fleet.MDMIdPAccount{UUID: uuid, Email: uuid + "@example.com"}, nil
	}
}

func TestPubSubEnrollment(t *testing.T) {
	var linkActivities []fleet.ActivityTypeBoundHostToIdPAccount
	svc, mockDS := createAndroidServiceWithActivity(t, func(_ context.Context, _ *fleet.User, act fleet.ActivityDetails) error {
		if bound, ok := act.(fleet.ActivityTypeBoundHostToIdPAccount); ok {
			linkActivities = append(linkActivities, bound)
		}
		return nil
	})

	globalSecret := "global"
	teamSecret := "team"
	teamID := uint(1)

	mockDS.VerifyEnrollSecretFunc = func(ctx context.Context, secret string) (*fleet.EnrollSecret, error) {
		switch secret {
		case globalSecret:
			return &fleet.EnrollSecret{
				Secret: globalSecret,
				TeamID: nil,
			}, nil
		case teamSecret:
			return &fleet.EnrollSecret{
				Secret: teamSecret,
				TeamID: &teamID, // Remember to create the team in each test that uses it.
			}, nil
		}

		return nil, common_mysql.NotFound("enroll secret")
	}

	mockDS.AndroidHostLiteFunc = func(ctx context.Context, enterpriseSpecificID string) (*fleet.AndroidHost, error) {
		return nil, common_mysql.NotFound("android host lite mock")
	}

	t.Run("errors", func(t *testing.T) {
		t.Run("if android mdm is not configured", func(t *testing.T) {
			mockDS.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
				return &fleet.AppConfig{
					MDM: fleet.MDM{
						AndroidEnabledAndConfigured: false,
					},
				}, nil
			}

			enrollmentToken := enrollmentTokenRequest{
				EnrollSecret: "invalid",
			}
			enrollTokenData, err := json.Marshal(enrollmentToken)
			require.NoError(t, err)
			enrollmentMessage := createEnrollmentMessage(t, androidmanagement.Device{
				Name:                createAndroidDeviceId("test-android"),
				EnrollmentTokenData: string(enrollTokenData),
			})
			err = svc.ProcessPubSubPush(context.Background(), "invalid", enrollmentMessage)
			require.Equal(t, "validation failed: android Android MDM is NOT configured", err.Error())
			sc, ok := err.(interface{ Status() int })
			require.True(t, ok, "error should implement Status() interface")
			require.Equal(t, http.StatusOK, sc.Status())
		})

		t.Run("if android token is invalid", func(t *testing.T) {
			mockDS.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
				return &fleet.AppConfig{
					MDM: fleet.MDM{
						AndroidEnabledAndConfigured: true,
					},
				}, nil
			}

			enrollmentToken := enrollmentTokenRequest{
				EnrollSecret: "invalid",
			}
			enrollTokenData, err := json.Marshal(enrollmentToken)
			require.NoError(t, err)
			enrollmentMessage := createEnrollmentMessage(t, androidmanagement.Device{
				Name:                createAndroidDeviceId("test-android"),
				EnrollmentTokenData: string(enrollTokenData),
			})
			err = svc.ProcessPubSubPush(context.Background(), "invalid", enrollmentMessage)
			require.Error(t, err)
			require.Equal(t, "Authentication failed", err.Error())
		})

		t.Run("if enroll secret is invalid", func(t *testing.T) {
			mockDS.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
				return &fleet.AppConfig{
					MDM: fleet.MDM{
						AndroidEnabledAndConfigured: true,
					},
				}, nil
			}

			enrollmentToken := enrollmentTokenRequest{
				EnrollSecret: "invalid",
			}
			enrollTokenData, err := json.Marshal(enrollmentToken)
			require.NoError(t, err)
			enrollmentMessage := createEnrollmentMessage(t, androidmanagement.Device{
				Name:                createAndroidDeviceId("test-android"),
				EnrollmentTokenData: string(enrollTokenData),
			})
			err = svc.ProcessPubSubPush(context.Background(), "value", enrollmentMessage)
			require.Error(t, err)
		})
	})

	t.Run("successfully enrolls", func(t *testing.T) {
		t.Run("device into a team with valid enroll secret", func(t *testing.T) {
			mockDS.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
				return &fleet.AppConfig{
					MDM: fleet.MDM{
						AndroidEnabledAndConfigured: true,
					},
				}, nil
			}

			mockDS.NewAndroidHostFunc = func(ctx context.Context, host *fleet.AndroidHost, companyOwned bool) (*fleet.AndroidHost, error) {
				require.False(t, companyOwned)
				return &fleet.AndroidHost{Host: &fleet.Host{}}, nil
			}

			enrollmentToken := enrollmentTokenRequest{
				EnrollSecret: "global",
			}
			enrollTokenData, err := json.Marshal(enrollmentToken)
			require.NoError(t, err)
			enrollmentMessage := createEnrollmentMessage(t, androidmanagement.Device{
				Name:                createAndroidDeviceId("test-android"),
				EnrollmentTokenData: string(enrollTokenData),
			})
			err = svc.ProcessPubSubPush(context.Background(), "value", enrollmentMessage)
			require.NoError(t, err)

			require.False(t, mockDS.AssociateHostMDMIdPAccountFuncInvoked)
			require.True(t, mockDS.NewAndroidHostFuncInvoked)
		})

		t.Run("device into a team and associates idp if byod idp id is set", func(t *testing.T) {
			mockDS.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
				return &fleet.AppConfig{
					MDM: fleet.MDM{
						AndroidEnabledAndConfigured: true,
					},
				}, nil
			}

			mockDS.NewAndroidHostFunc = func(ctx context.Context, host *fleet.AndroidHost, companyOwned bool) (*fleet.AndroidHost, error) {
				require.False(t, companyOwned)
				return &fleet.AndroidHost{Host: &fleet.Host{}}, nil
			}
			var linkedHostUUID string
			mockDS.AssociateHostMDMIdPAccountFunc = func(ctx context.Context, hostUUID, accountUUID string) (string, error) {
				linkedHostUUID = hostUUID
				return "", nil
			}
			mockDS.MaybeAssociateHostWithScimUserFunc = func(ctx context.Context, hostID uint) error {
				return nil
			}
			withIdPAccountEmails(t, mockDS)
			linkActivities = nil

			enrollmentToken := enrollmentTokenRequest{
				EnrollSecret: "global",
				IdpUUID:      "mock-id",
			}
			enrollTokenData, err := json.Marshal(enrollmentToken)
			require.NoError(t, err)
			enrollmentMessage := createEnrollmentMessage(t, androidmanagement.Device{
				Name:                createAndroidDeviceId("test-android"),
				EnrollmentTokenData: string(enrollTokenData),
			})
			err = svc.ProcessPubSubPush(t.Context(), "value", enrollmentMessage)
			require.NoError(t, err)

			require.True(t, mockDS.AssociateHostMDMIdPAccountFuncInvoked)
			require.True(t, mockDS.NewAndroidHostFuncInvoked)
			require.True(t, mockDS.MaybeAssociateHostWithScimUserFuncInvoked)
			require.NotEmpty(t, linkedHostUUID)
			require.Equal(t, []fleet.ActivityTypeBoundHostToIdPAccount{{
				HostUUID: linkedHostUUID,
				IdPEmail: "mock-id@example.com",
			}}, linkActivities)
		})

		t.Run("associates scim user with correct host ID after idp association", func(t *testing.T) {
			mockDS.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
				return &fleet.AppConfig{
					MDM: fleet.MDM{
						AndroidEnabledAndConfigured: true,
					},
				}, nil
			}

			expectedHostID := uint(42)
			mockDS.NewAndroidHostFunc = func(ctx context.Context, host *fleet.AndroidHost, companyOwned bool) (*fleet.AndroidHost, error) {
				return &fleet.AndroidHost{Host: &fleet.Host{ID: expectedHostID}}, nil
			}

			var capturedIdpHostUUID, capturedIdpAcctUUID string
			mockDS.AssociateHostMDMIdPAccountFunc = func(ctx context.Context, hostUUID, accountUUID string) (string, error) {
				capturedIdpHostUUID = hostUUID
				capturedIdpAcctUUID = accountUUID
				return "", nil
			}

			var capturedScimHostID uint
			mockDS.MaybeAssociateHostWithScimUserFunc = func(ctx context.Context, hostID uint) error {
				capturedScimHostID = hostID
				return nil
			}

			idpUUID := "test-idp-uuid"
			enrollmentToken := enrollmentTokenRequest{
				EnrollSecret: "global",
				IdpUUID:      idpUUID,
			}
			enrollTokenData, err := json.Marshal(enrollmentToken)
			require.NoError(t, err)
			enrollmentMessage := createEnrollmentMessage(t, androidmanagement.Device{
				Name:                createAndroidDeviceId("test-android-scim"),
				EnrollmentTokenData: string(enrollTokenData),
			})
			err = svc.ProcessPubSubPush(t.Context(), "value", enrollmentMessage)
			require.NoError(t, err)

			require.True(t, mockDS.AssociateHostMDMIdPAccountFuncInvoked)
			require.NotEmpty(t, capturedIdpHostUUID)
			require.Equal(t, idpUUID, capturedIdpAcctUUID)

			require.True(t, mockDS.MaybeAssociateHostWithScimUserFuncInvoked)
			require.Equal(t, expectedHostID, capturedScimHostID)
		})

		t.Run("populates operating_systems with Android name and version on enrollment", func(t *testing.T) {
			// Regression test for https://github.com/fleetdm/fleet/issues/45711.
			// Without this, filtering hosts with `os_name=Android&os_version=<v>`
			// returns nothing because the operating_systems table is empty for
			// Android hosts.
			mockDS.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
				return &fleet.AppConfig{
					MDM: fleet.MDM{AndroidEnabledAndConfigured: true},
				}, nil
			}

			expectedHostID := uint(99)
			var capturedOSVersion string
			mockDS.NewAndroidHostFunc = func(ctx context.Context, host *fleet.AndroidHost, companyOwned bool) (*fleet.AndroidHost, error) {
				capturedOSVersion = host.Host.OSVersion
				return &fleet.AndroidHost{Host: &fleet.Host{ID: expectedHostID}}, nil
			}
			var capturedHostID uint
			var capturedOS fleet.OperatingSystem
			mockDS.UpdateHostOperatingSystemFunc = func(ctx context.Context, hostID uint, hostOS fleet.OperatingSystem) error {
				capturedHostID = hostID
				capturedOS = hostOS
				return nil
			}

			enrollmentToken := enrollmentTokenRequest{EnrollSecret: "global"}
			enrollTokenData, err := json.Marshal(enrollmentToken)
			require.NoError(t, err)
			deviceInfo := androidmanagement.Device{
				Name:                createAndroidDeviceId("test-android-os"),
				EnrollmentTokenData: string(enrollTokenData),
			}
			enrollmentMessage := createEnrollmentMessage(t, deviceInfo)
			// createEnrollmentMessage sets AndroidVersion="1"; override to a more
			// realistic version and add a security patch level so we verify the
			// version is folded into "16 (2026-05-01)".
			data, err := base64.StdEncoding.DecodeString(enrollmentMessage.Data)
			require.NoError(t, err)
			var decoded androidmanagement.Device
			require.NoError(t, json.Unmarshal(data, &decoded))
			decoded.SoftwareInfo.AndroidVersion = "16"
			decoded.SoftwareInfo.SecurityPatchLevel = "2026-05-01"
			reEncoded, err := json.Marshal(decoded)
			require.NoError(t, err)
			enrollmentMessage.Data = base64.StdEncoding.EncodeToString(reEncoded)

			err = svc.ProcessPubSubPush(t.Context(), "value", enrollmentMessage)
			require.NoError(t, err)

			require.True(t, mockDS.UpdateHostOperatingSystemFuncInvoked)
			require.Equal(t, expectedHostID, capturedHostID)
			require.Equal(t, "Android", capturedOS.Name)
			require.Equal(t, "16 (2026-05-01)", capturedOS.Version)
			require.Equal(t, "android", capturedOS.Platform)
			require.Equal(t, "Android 16 (2026-05-01)", capturedOSVersion)
		})

		t.Run("creates device as company-owned if specified in enrollment message", func(t *testing.T) {
			mockDS.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
				return &fleet.AppConfig{
					MDM: fleet.MDM{
						AndroidEnabledAndConfigured: true,
					},
				}, nil
			}

			mockDS.NewAndroidHostFunc = func(ctx context.Context, host *fleet.AndroidHost, companyOwned bool) (*fleet.AndroidHost, error) {
				require.True(t, companyOwned)
				require.Equal(t, testBrandTestSerialHashed, host.UUID)
				return &fleet.AndroidHost{Host: &fleet.Host{}}, nil
			}
			mockDS.AssociateHostMDMIdPAccountFunc = func(ctx context.Context, hostUUID, accountUUID string) (string, error) {
				return "", nil
			}

			enrollmentToken := enrollmentTokenRequest{
				EnrollSecret: "global",
				IdpUUID:      "mock-id",
			}
			enrollTokenData, err := json.Marshal(enrollmentToken)
			require.NoError(t, err)
			enrollmentMessage := createEnrollmentMessage(t, androidmanagement.Device{
				Name:                createAndroidDeviceId("test-android"),
				EnrollmentTokenData: string(enrollTokenData),
				Ownership:           DeviceOwnershipCompanyOwned,
			})
			err = svc.ProcessPubSubPush(context.Background(), "value", enrollmentMessage)
			require.NoError(t, err)

			require.True(t, mockDS.AssociateHostMDMIdPAccountFuncInvoked)
			require.True(t, mockDS.NewAndroidHostFuncInvoked)
		})
	})

	t.Run("re-enrollment updates IdP association", func(t *testing.T) {
		mockDS.NewAndroidHostFuncInvoked = false
		mockDS.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
			return &fleet.AppConfig{
				MDM: fleet.MDM{AndroidEnabledAndConfigured: true},
			}, nil
		}

		const existingHostUUID = "EXISTING-HOST-UUID"
		// Return an existing host so enrollHost takes the re-enrollment path
		mockDS.AndroidHostLiteFunc = func(ctx context.Context, esID string) (*fleet.AndroidHost, error) {
			return &fleet.AndroidHost{
				Host: &fleet.Host{
					ID:   10,
					UUID: existingHostUUID,
				},
				Device: &android.Device{
					HostID:               10,
					DeviceID:             "existing-device",
					EnterpriseSpecificID: new(existingHostUUID),
				},
			}, nil
		}

		mockDS.UpdateAndroidHostFunc = func(ctx context.Context, host *fleet.AndroidHost, fromEnroll, companyOwned bool) error {
			return nil
		}
		mockDS.DeleteAllHostCertificateTemplatesFunc = func(ctx context.Context, hostUUID string) error {
			return nil
		}
		mockDS.ClearHostMDMActionsFunc = func(ctx context.Context, hostID uint) error {
			return nil
		}
		mockDS.ScimUserByHostIDFunc = func(ctx context.Context, hostID uint) (*fleet.HostScimUser, error) {
			return nil, common_mysql.NotFound("scim user")
		}
		mockDS.ListHostDeviceMappingFunc = func(ctx context.Context, id uint) ([]*fleet.HostDeviceMapping, error) {
			return nil, nil
		}
		mockDS.GetMDMIdPAccountByHostUUIDFunc = func(ctx context.Context, hostUUID string) (*fleet.MDMIdPAccount, error) {
			return nil, common_mysql.NotFound("mdm idp account")
		}

		var capturedHostUUID, capturedIdpUUID string
		mockDS.AssociateHostMDMIdPAccountFuncInvoked = false
		mockDS.AssociateHostMDMIdPAccountFunc = func(ctx context.Context, hostUUID, accountUUID string) (string, error) {
			capturedHostUUID = hostUUID
			capturedIdpUUID = accountUUID
			return "old-user-idp-uuid", nil
		}
		withIdPAccountEmails(t, mockDS)
		linkActivities = nil

		enrollmentToken := enrollmentTokenRequest{
			EnrollSecret: "global",
			IdpUUID:      "new-user-idp-uuid",
		}
		enrollTokenData, err := json.Marshal(enrollmentToken)
		require.NoError(t, err)
		enrollmentMessage := createEnrollmentMessage(t, androidmanagement.Device{
			Name:                createAndroidDeviceId("test-re-enroll"),
			EnrollmentTokenData: string(enrollTokenData),
		})

		err = svc.ProcessPubSubPush(t.Context(), "value", enrollmentMessage)
		require.NoError(t, err)

		require.True(t, mockDS.AssociateHostMDMIdPAccountFuncInvoked)
		require.Equal(t, existingHostUUID, capturedHostUUID)
		require.Equal(t, "new-user-idp-uuid", capturedIdpUUID)
		// Re-enrollment should update, not create a new host
		require.False(t, mockDS.NewAndroidHostFuncInvoked)
		require.Equal(t, []fleet.ActivityTypeBoundHostToIdPAccount{{
			HostUUID:         existingHostUUID,
			IdPEmail:         "new-user-idp-uuid@example.com",
			ReplacedIdPEmail: "old-user-idp-uuid@example.com",
		}}, linkActivities)
	})

	t.Run("re-enrollment with rotated enroll secret is rejected", func(t *testing.T) {
		mockDS.NewAndroidHostFuncInvoked = false
		mockDS.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
			return &fleet.AppConfig{
				MDM: fleet.MDM{AndroidEnabledAndConfigured: true},
			}, nil
		}

		const existingHostUUID = "EXISTING-HOST-ROTATED"
		originalTeamID := uint(5)
		mockDS.AndroidHostLiteFunc = func(ctx context.Context, esID string) (*fleet.AndroidHost, error) {
			return &fleet.AndroidHost{
				Host: &fleet.Host{
					ID:     20,
					UUID:   existingHostUUID,
					TeamID: &originalTeamID,
				},
				Device: &android.Device{
					HostID:               20,
					DeviceID:             "rotated-device",
					EnterpriseSpecificID: new(existingHostUUID),
				},
			}, nil
		}

		// Enroll secret was rotated/deleted — returns not found.
		mockDS.VerifyEnrollSecretFunc = func(ctx context.Context, secret string) (*fleet.EnrollSecret, error) {
			return nil, common_mysql.NotFound("enroll secret")
		}

		mockDS.UpdateAndroidHostFunc = func(ctx context.Context, host *fleet.AndroidHost, fromEnroll, companyOwned bool) error {
			t.Error("UpdateAndroidHost should not be called when enroll secret is invalid")
			return nil
		}

		enrollmentToken := enrollmentTokenRequest{
			EnrollSecret: "deleted-secret",
		}
		enrollTokenData, err := json.Marshal(enrollmentToken)
		require.NoError(t, err)
		enrollmentMessage := createEnrollmentMessage(t, androidmanagement.Device{
			Name:                createAndroidDeviceId("test-rotated-secret"),
			EnrollmentTokenData: string(enrollTokenData),
		})

		// Device should not be allowed to re-enroll with an invalid enroll secret.
		err = svc.ProcessPubSubPush(t.Context(), "value", enrollmentMessage)
		require.Error(t, err)
	})

	t.Run("re-enrollment uses enroll secret team not last known team", func(t *testing.T) {
		mockDS.NewAndroidHostFuncInvoked = false
		mockDS.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
			return &fleet.AppConfig{
				MDM: fleet.MDM{AndroidEnabledAndConfigured: true},
			}, nil
		}

		const existingHostUUID = "EXISTING-HOST-PRIOR-TEAM"
		mockDS.AndroidHostLiteFunc = func(ctx context.Context, esID string) (*fleet.AndroidHost, error) {
			return &fleet.AndroidHost{
				Host: &fleet.Host{
					ID:   30,
					UUID: existingHostUUID,
				},
				Device: &android.Device{
					HostID:               30,
					DeviceID:             "prior-team-device",
					EnterpriseSpecificID: new(existingHostUUID),
				},
			}, nil
		}

		// Enroll secret points to team 1.
		enrollSecretTeamID := uint(1)
		mockDS.VerifyEnrollSecretFunc = func(ctx context.Context, secret string) (*fleet.EnrollSecret, error) {
			return &fleet.EnrollSecret{Secret: secret, TeamID: &enrollSecretTeamID}, nil
		}

		// "Last known team" from android_devices is team 19 (admin transferred).
		// This should NOT be used — the enroll secret's team should win.
		priorTeamID := uint(19)
		mockDS.GetAndroidDeviceLastTeamIDFunc = func(ctx context.Context, esID string) (*uint, bool, error) {
			return &priorTeamID, true, nil
		}

		var capturedTeamID *uint
		mockDS.UpdateAndroidHostFunc = func(ctx context.Context, host *fleet.AndroidHost, fromEnroll, companyOwned bool) error {
			capturedTeamID = host.TeamID
			return nil
		}
		mockDS.DeleteAllHostCertificateTemplatesFunc = func(ctx context.Context, hostUUID string) error {
			return nil
		}
		mockDS.ClearHostMDMActionsFunc = func(ctx context.Context, hostID uint) error {
			return nil
		}

		enrollmentToken := enrollmentTokenRequest{
			EnrollSecret: "team-secret",
		}
		enrollTokenData, err := json.Marshal(enrollmentToken)
		require.NoError(t, err)
		enrollmentMessage := createEnrollmentMessage(t, androidmanagement.Device{
			Name:                createAndroidDeviceId("test-prior-team"),
			EnrollmentTokenData: string(enrollTokenData),
		})

		err = svc.ProcessPubSubPush(t.Context(), "value", enrollmentMessage)
		require.NoError(t, err)

		// Should use the enroll secret's team (1), not the "last known team" (19).
		require.NotNil(t, capturedTeamID)
		require.Equal(t, enrollSecretTeamID, *capturedTeamID)
	})

	t.Run("zero-touch new device uses fleet_id from token", func(t *testing.T) {
		mockDS.NewAndroidHostFuncInvoked = false
		mockDS.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
			return &fleet.AppConfig{
				MDM: fleet.MDM{AndroidEnabledAndConfigured: true},
			}, nil
		}

		// No existing host — new device.
		mockDS.AndroidHostLiteFunc = func(ctx context.Context, esID string) (*fleet.AndroidHost, error) {
			return nil, common_mysql.NotFound("android host lite mock")
		}

		// Zero-touch token says fleet_id=7.
		tokenTeamID := uint(7)
		mockDS.DataStore.TeamExistsFunc = func(ctx context.Context, id uint) (bool, error) {
			return id == tokenTeamID, nil
		}

		// "Last known team" is team 42 — should NOT be used.
		priorTeamID := uint(42)
		mockDS.GetAndroidDeviceLastTeamIDFunc = func(ctx context.Context, esID string) (*uint, bool, error) {
			return &priorTeamID, true, nil
		}

		var capturedTeamID *uint
		mockDS.NewAndroidHostFunc = func(ctx context.Context, host *fleet.AndroidHost, companyOwned bool) (*fleet.AndroidHost, error) {
			capturedTeamID = host.TeamID
			return &fleet.AndroidHost{Host: &fleet.Host{}}, nil
		}

		enrollmentMessage := createEnrollmentMessage(t, androidmanagement.Device{ //nolint:gosec // G101: test data, not a credential
			Name:                createAndroidDeviceId("test-zt-new"),
			EnrollmentTokenData: `{"fleet_id": 7}`,
		})

		err := svc.ProcessPubSubPush(t.Context(), "value", enrollmentMessage)
		require.NoError(t, err)

		// Should use the token's fleet_id (7), not the "last known team" (42).
		require.NotNil(t, capturedTeamID)
		require.Equal(t, tokenTeamID, *capturedTeamID)
	})

	t.Run("zero-touch re-enrollment uses fleet_id from token", func(t *testing.T) {
		mockDS.NewAndroidHostFuncInvoked = false
		mockDS.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
			return &fleet.AppConfig{
				MDM: fleet.MDM{AndroidEnabledAndConfigured: true},
			}, nil
		}

		const existingHostUUID = "EXISTING-HOST-ZT"
		existingTeamID := uint(10)
		mockDS.AndroidHostLiteFunc = func(ctx context.Context, esID string) (*fleet.AndroidHost, error) {
			return &fleet.AndroidHost{
				Host: &fleet.Host{
					ID:     40,
					UUID:   existingHostUUID,
					TeamID: &existingTeamID,
				},
				Device: &android.Device{
					HostID:               40,
					DeviceID:             "zt-device",
					EnterpriseSpecificID: new(existingHostUUID),
				},
			}, nil
		}

		// Zero-touch token says fleet_id=7.
		tokenTeamID := uint(7)
		mockDS.DataStore.TeamExistsFunc = func(ctx context.Context, id uint) (bool, error) {
			return id == tokenTeamID, nil
		}

		// "Last known team" is team 42 — should NOT be used.
		priorTeamID := uint(42)
		mockDS.GetAndroidDeviceLastTeamIDFunc = func(ctx context.Context, esID string) (*uint, bool, error) {
			return &priorTeamID, true, nil
		}

		var capturedTeamID *uint
		mockDS.UpdateAndroidHostFunc = func(ctx context.Context, host *fleet.AndroidHost, fromEnroll, companyOwned bool) error {
			capturedTeamID = host.TeamID
			return nil
		}
		mockDS.DeleteAllHostCertificateTemplatesFunc = func(ctx context.Context, hostUUID string) error {
			return nil
		}
		mockDS.ClearHostMDMActionsFunc = func(ctx context.Context, hostID uint) error {
			return nil
		}
		mockDS.ScimUserByHostIDFunc = func(ctx context.Context, hostID uint) (*fleet.HostScimUser, error) {
			return nil, common_mysql.NotFound("scim user")
		}
		mockDS.ListHostDeviceMappingFunc = func(ctx context.Context, id uint) ([]*fleet.HostDeviceMapping, error) {
			return nil, nil
		}
		mockDS.GetMDMIdPAccountByHostUUIDFunc = func(ctx context.Context, hostUUID string) (*fleet.MDMIdPAccount, error) {
			return nil, common_mysql.NotFound("mdm idp account")
		}

		enrollmentMessage := createEnrollmentMessage(t, androidmanagement.Device{ //nolint:gosec // G101: test data, not a credential
			Name:                createAndroidDeviceId("test-zt-re-enroll"),
			EnrollmentTokenData: `{"fleet_id": 7}`,
		})

		err := svc.ProcessPubSubPush(t.Context(), "value", enrollmentMessage)
		require.NoError(t, err)

		// Should use the token's fleet_id (7), not the "last known team" (42).
		require.NotNil(t, capturedTeamID)
		require.Equal(t, tokenTeamID, *capturedTeamID)
	})
}

func TestStatusReportPolicyValidation(t *testing.T) {
	svc, mockDS := createAndroidService(t)

	androidDevice := &fleet.AndroidHost{
		Host: &fleet.Host{
			UUID: uuid.NewString(),
		},
		Device: &android.Device{
			DeviceID: createAndroidDeviceId("test"),
		},
	}
	hostPolicyName := "enterprises/mock-enterprise-id/policies/" + androidDevice.UUID
	mockDS.AndroidHostLiteFunc = func(ctx context.Context, enterpriseSpecificID string) (*fleet.AndroidHost, error) {
		return androidDevice, nil
	}
	mockDS.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{
			MDM: fleet.MDM{
				AndroidEnabledAndConfigured: true,
			},
		}, nil
	}
	mockDS.UpdateAndroidHostFunc = func(ctx context.Context, host *fleet.AndroidHost, fromEnroll, companyOwned bool) error {
		return nil
	}
	mockDS.ScimUserByHostIDFunc = func(ctx context.Context, hostID uint) (*fleet.HostScimUser, error) {
		return nil, common_mysql.NotFound("scim user")
	}
	mockDS.ListHostDeviceMappingFunc = func(ctx context.Context, id uint) ([]*fleet.HostDeviceMapping, error) {
		return nil, nil
	}
	mockDS.GetMDMIdPAccountByHostUUIDFunc = func(ctx context.Context, hostUUID string) (*fleet.MDMIdPAccount, error) {
		return nil, common_mysql.NotFound("mdm idp account")
	}

	t.Run("single install pending profile with empty compliance details", func(t *testing.T) {
		policyVersion := new(1)

		installPendingProfile := &fleet.MDMAndroidProfilePayload{
			ProfileUUID:             uuid.NewString(),
			ProfileName:             "a",
			HostUUID:                androidDevice.UUID,
			Status:                  &fleet.MDMDeliveryPending,
			OperationType:           fleet.MDMOperationTypeInstall,
			IncludedInPolicyVersion: policyVersion,
		}
		mockDS.ListHostMDMAndroidProfilesPendingOrFailedInstallWithVersionFunc = func(ctx context.Context, hostUUID string, version int64) ([]*fleet.MDMAndroidProfilePayload, error) {
			return []*fleet.MDMAndroidProfilePayload{
				installPendingProfile,
			}, nil
		}
		mockDS.ListHostMDMAndroidVPPAppsPendingInstallWithVersionFunc = func(ctx context.Context, hostUUID string, version int64) ([]*fleet.HostAndroidVPPSoftwareInstall, error) {
			return nil, nil
		}
		mockDS.BulkUpsertMDMAndroidHostProfilesFunc = func(ctx context.Context, payload []*fleet.MDMAndroidProfilePayload) error {
			require.Len(t, payload, 1)
			require.Equal(t, installPendingProfile.ProfileUUID, payload[0].ProfileUUID)
			require.Equal(t, fleet.MDMDeliveryVerified, *payload[0].Status)
			return nil
		}
		mockDS.BulkDeleteMDMAndroidHostProfilesFunc = func(ctx context.Context, hostUUID string, policyVersionID int64) error {
			return nil
		}

		enrollmentMessage := createStatusReportMessage(t, androidDevice.UUID, "test", hostPolicyName, policyVersion, nil)

		err := svc.ProcessPubSubPush(context.Background(), "value", &enrollmentMessage)
		require.NoError(t, err)

		require.True(t, mockDS.ListHostMDMAndroidProfilesPendingOrFailedInstallWithVersionFuncInvoked)
		require.False(t, mockDS.GetAndroidPolicyRequestByUUIDFuncInvoked)
		require.True(t, mockDS.BulkUpsertMDMAndroidHostProfilesFuncInvoked)
		require.True(t, mockDS.BulkDeleteMDMAndroidHostProfilesFuncInvoked)
		mockDS.ListHostMDMAndroidProfilesPendingOrFailedInstallWithVersionFuncInvoked = false
		mockDS.BulkDeleteMDMAndroidHostProfilesFuncInvoked = false
		mockDS.BulkUpsertMDMAndroidHostProfilesFuncInvoked = false
	})

	t.Run("compliance details has failure", func(t *testing.T) {
		policyVersion := new(1)

		policyRequestUUID := uuid.NewString()
		installPendingProfile1 := &fleet.MDMAndroidProfilePayload{
			ProfileUUID:             uuid.NewString(),
			ProfileName:             "a",
			HostUUID:                androidDevice.UUID,
			Status:                  &fleet.MDMDeliveryPending,
			OperationType:           fleet.MDMOperationTypeInstall,
			IncludedInPolicyVersion: policyVersion,
			PolicyRequestUUID:       &policyRequestUUID,
		}

		installPendingProfile2 := &fleet.MDMAndroidProfilePayload{
			ProfileUUID:             uuid.NewString(),
			ProfileName:             "b",
			HostUUID:                androidDevice.UUID,
			Status:                  &fleet.MDMDeliveryPending,
			OperationType:           fleet.MDMOperationTypeInstall,
			IncludedInPolicyVersion: policyVersion,
			PolicyRequestUUID:       &policyRequestUUID,
		}

		mockDS.GetAndroidPolicyRequestByUUIDFunc = func(ctx context.Context, id string) (*android.MDMAndroidPolicyRequest, error) {
			if id == policyRequestUUID {
				payload, err := json.Marshal(map[string]any{
					"policy": map[string]any{
						"DefaultPermissionPolicy": "invalid",
						"cameraDisabled":          true,
					},
					"metadata": map[string]any{
						"settings_origin": map[string]string{
							"DefaultPermissionPolicy": installPendingProfile1.ProfileUUID,
							"cameraDisabled":          installPendingProfile2.ProfileUUID,
						},
					},
				})
				require.NoError(t, err)
				return &android.MDMAndroidPolicyRequest{
					Payload: payload,
				}, nil
			}

			return nil, errors.New("something went wrong")
		}

		mockDS.ListHostMDMAndroidProfilesPendingOrFailedInstallWithVersionFunc = func(ctx context.Context, hostUUID string, version int64) ([]*fleet.MDMAndroidProfilePayload, error) {
			return []*fleet.MDMAndroidProfilePayload{
				installPendingProfile1,
				installPendingProfile2,
			}, nil
		}
		mockDS.ListHostMDMAndroidVPPAppsPendingInstallWithVersionFunc = func(ctx context.Context, hostUUID string, version int64) ([]*fleet.HostAndroidVPPSoftwareInstall, error) {
			return nil, nil
		}
		mockDS.BulkUpsertMDMAndroidHostProfilesFunc = func(ctx context.Context, payload []*fleet.MDMAndroidProfilePayload) error {
			require.Len(t, payload, 2)
			for _, profile := range payload {
				switch profile.ProfileUUID {
				case installPendingProfile1.ProfileUUID:
					require.Equal(t, installPendingProfile1.ProfileUUID, profile.ProfileUUID)
					require.Equal(t, fleet.MDMDeliveryFailed, *profile.Status)
				case installPendingProfile2.ProfileUUID:
					require.Equal(t, installPendingProfile2.ProfileUUID, profile.ProfileUUID)
					require.Equal(t, fleet.MDMDeliveryVerified, *profile.Status)
				default:
					require.Fail(t, "All profiles upserted should have an if statement verifying status.")
				}
			}

			return nil
		}
		mockDS.BulkDeleteMDMAndroidHostProfilesFunc = func(ctx context.Context, hostUUID string, policyVersionID int64) error {
			return nil
		}

		enrollmentMessage := createStatusReportMessage(t, androidDevice.UUID, "test", hostPolicyName, policyVersion, []*androidmanagement.NonComplianceDetail{
			{
				SettingName:         "DefaultPermissionPolicy",
				NonComplianceReason: "INVALID_VALUE",
			},
		})

		err := svc.ProcessPubSubPush(context.Background(), "value", &enrollmentMessage)
		require.NoError(t, err)

		require.True(t, mockDS.GetAndroidPolicyRequestByUUIDFuncInvoked)
		require.True(t, mockDS.ListHostMDMAndroidProfilesPendingOrFailedInstallWithVersionFuncInvoked)
		require.True(t, mockDS.BulkUpsertMDMAndroidHostProfilesFuncInvoked)
		require.True(t, mockDS.BulkDeleteMDMAndroidHostProfilesFuncInvoked)
		mockDS.ListHostMDMAndroidProfilesPendingOrFailedInstallWithVersionFuncInvoked = false
		mockDS.BulkDeleteMDMAndroidHostProfilesFuncInvoked = false
		mockDS.BulkUpsertMDMAndroidHostProfilesFuncInvoked = false
		mockDS.GetAndroidPolicyRequestByUUIDFuncInvoked = false
	})

	t.Run("profile failed due to non-compliance but is reverified", func(t *testing.T) {
		policyVersion := new(1)

		policyRequestUUID := uuid.NewString()
		installPendingProfile1 := &fleet.MDMAndroidProfilePayload{
			ProfileUUID:             uuid.NewString(),
			ProfileName:             "a",
			HostUUID:                androidDevice.UUID,
			Status:                  &fleet.MDMDeliveryPending,
			OperationType:           fleet.MDMOperationTypeInstall,
			IncludedInPolicyVersion: policyVersion,
			PolicyRequestUUID:       &policyRequestUUID,
		}

		installPendingProfile2 := &fleet.MDMAndroidProfilePayload{
			ProfileUUID:             uuid.NewString(),
			ProfileName:             "b",
			HostUUID:                androidDevice.UUID,
			Status:                  &fleet.MDMDeliveryPending,
			OperationType:           fleet.MDMOperationTypeInstall,
			IncludedInPolicyVersion: policyVersion,
			PolicyRequestUUID:       &policyRequestUUID,
		}

		installPendingProfile3 := &fleet.MDMAndroidProfilePayload{
			ProfileUUID:             uuid.NewString(),
			ProfileName:             "c",
			HostUUID:                androidDevice.UUID,
			Status:                  &fleet.MDMDeliveryPending,
			OperationType:           fleet.MDMOperationTypeInstall,
			IncludedInPolicyVersion: policyVersion,
			PolicyRequestUUID:       &policyRequestUUID,
		}

		mockDS.GetAndroidPolicyRequestByUUIDFunc = func(ctx context.Context, id string) (*android.MDMAndroidPolicyRequest, error) {
			if id == policyRequestUUID {
				payload, err := json.Marshal(map[string]any{
					"policy": map[string]any{
						"DefaultPermissionPolicy": true,
						"passwordPolicies":        []map[string]any{},
						"cameraDisabled":          true,
					},
					"metadata": map[string]any{
						"settings_origin": map[string]string{
							"DefaultPermissionPolicy": installPendingProfile1.ProfileUUID,
							"passwordPolicies":        installPendingProfile2.ProfileUUID,
							"cameraDisabled":          installPendingProfile3.ProfileUUID,
						},
					},
				})
				require.NoError(t, err)
				return &android.MDMAndroidPolicyRequest{
					Payload: payload,
				}, nil
			}

			return nil, errors.New("something went wrong")
		}

		mockDS.ListHostMDMAndroidProfilesPendingOrFailedInstallWithVersionFunc = func(ctx context.Context, hostUUID string, version int64) ([]*fleet.MDMAndroidProfilePayload, error) {
			return []*fleet.MDMAndroidProfilePayload{
				installPendingProfile1,
				installPendingProfile2,
				installPendingProfile3,
			}, nil
		}
		mockDS.ListHostMDMAndroidVPPAppsPendingInstallWithVersionFunc = func(ctx context.Context, hostUUID string, version int64) ([]*fleet.HostAndroidVPPSoftwareInstall, error) {
			return nil, nil
		}

		wantedReason1 := fleet.MDMDeliveryVerified
		wantedReason2 := fleet.MDMDeliveryFailed
		wantedReason3 := fleet.MDMDeliveryVerified

		mockDS.BulkUpsertMDMAndroidHostProfilesFunc = func(ctx context.Context, payload []*fleet.MDMAndroidProfilePayload) error {
			require.Len(t, payload, 3)
			for _, profile := range payload {
				switch profile.ProfileUUID {
				case installPendingProfile1.ProfileUUID:
					require.Equal(t, wantedReason1, *profile.Status)
				case installPendingProfile2.ProfileUUID:
					require.Equal(t, wantedReason2, *profile.Status)
				case installPendingProfile3.ProfileUUID:
					require.Equal(t, wantedReason3, *profile.Status)
				}
			}
			return nil
		}
		mockDS.BulkDeleteMDMAndroidHostProfilesFunc = func(ctx context.Context, hostUUID string, policyVersionID int64) error {
			return nil
		}

		// the two pending profiles will be set to verified, and the non-compliant profile will be set to failed
		enrollmentMessage := createStatusReportMessage(t, androidDevice.UUID, "test", hostPolicyName, policyVersion,
			[]*androidmanagement.NonComplianceDetail{{SettingName: "passwordPolicies", NonComplianceReason: "USER_ACTION"}})

		err := svc.ProcessPubSubPush(context.Background(), "value", &enrollmentMessage)
		require.NoError(t, err)

		require.True(t, mockDS.ListHostMDMAndroidProfilesPendingOrFailedInstallWithVersionFuncInvoked)
		require.True(t, mockDS.BulkUpsertMDMAndroidHostProfilesFuncInvoked)
		require.True(t, mockDS.BulkDeleteMDMAndroidHostProfilesFuncInvoked)
		mockDS.ListHostMDMAndroidProfilesPendingOrFailedInstallWithVersionFuncInvoked = false
		mockDS.BulkDeleteMDMAndroidHostProfilesFuncInvoked = false
		mockDS.BulkUpsertMDMAndroidHostProfilesFuncInvoked = false

		// the failed profile will now be verified because it is no longer in non compliance details
		enrollmentMessage = createStatusReportMessage(t, androidDevice.UUID, "test", hostPolicyName, policyVersion,
			[]*androidmanagement.NonComplianceDetail{})
		wantedReason2 = fleet.MDMDeliveryVerified

		err = svc.ProcessPubSubPush(context.Background(), "value", &enrollmentMessage)
		require.NoError(t, err)

		require.True(t, mockDS.ListHostMDMAndroidProfilesPendingOrFailedInstallWithVersionFuncInvoked)
		require.True(t, mockDS.BulkUpsertMDMAndroidHostProfilesFuncInvoked)
		require.True(t, mockDS.BulkDeleteMDMAndroidHostProfilesFuncInvoked)
	})

	t.Run("stale failure detail is cleared once a profile is verified", func(t *testing.T) {
		policyVersion := new(1)
		policyRequestUUID := uuid.NewString()

		const staleDetail = "\"passwordPolicies\" setting couldn't apply to a host.\nReason: USER_ACTION. Other settings are applied."
		// The message the status report below must produce for the profile that
		// is still failing.
		const freshDetail = "\"cameraDisabled\" setting couldn't apply to a host.\nReason: USER_ACTION. Other settings are applied."

		// Both profiles failed on an earlier status report, so the stored rows
		// still carry the failure message.
		nowCompliantProfile := &fleet.MDMAndroidProfilePayload{
			ProfileUUID:             uuid.NewString(),
			ProfileName:             "require-separate-work-lock-test",
			HostUUID:                androidDevice.UUID,
			Status:                  &fleet.MDMDeliveryFailed,
			OperationType:           fleet.MDMOperationTypeInstall,
			IncludedInPolicyVersion: policyVersion,
			PolicyRequestUUID:       &policyRequestUUID,
			Detail:                  staleDetail,
			CanReverify:             true,
		}

		stillFailingProfile := &fleet.MDMAndroidProfilePayload{
			ProfileUUID:             uuid.NewString(),
			ProfileName:             "disable-camera-test",
			HostUUID:                androidDevice.UUID,
			Status:                  &fleet.MDMDeliveryFailed,
			OperationType:           fleet.MDMOperationTypeInstall,
			IncludedInPolicyVersion: policyVersion,
			PolicyRequestUUID:       &policyRequestUUID,
			Detail:                  staleDetail,
			CanReverify:             true,
		}

		mockDS.GetAndroidPolicyRequestByUUIDFunc = func(ctx context.Context, id string) (*android.MDMAndroidPolicyRequest, error) {
			if id != policyRequestUUID {
				return nil, errors.New("something went wrong")
			}
			payload, err := json.Marshal(map[string]any{
				"policy": map[string]any{
					"passwordPolicies": []map[string]any{},
					"cameraDisabled":   true,
				},
				"metadata": map[string]any{
					"settings_origin": map[string]string{
						"passwordPolicies": nowCompliantProfile.ProfileUUID,
						"cameraDisabled":   stillFailingProfile.ProfileUUID,
					},
				},
			})
			require.NoError(t, err)
			return &android.MDMAndroidPolicyRequest{Payload: payload}, nil
		}
		mockDS.ListHostMDMAndroidProfilesPendingOrFailedInstallWithVersionFunc = func(ctx context.Context, hostUUID string, version int64) ([]*fleet.MDMAndroidProfilePayload, error) {
			return []*fleet.MDMAndroidProfilePayload{nowCompliantProfile, stillFailingProfile}, nil
		}
		mockDS.ListHostMDMAndroidVPPAppsPendingInstallWithVersionFunc = func(ctx context.Context, hostUUID string, version int64) ([]*fleet.HostAndroidVPPSoftwareInstall, error) {
			return nil, nil
		}
		mockDS.BulkDeleteMDMAndroidHostProfilesFunc = func(ctx context.Context, hostUUID string, policyVersionID int64) error {
			return nil
		}

		// The device still reports one non-compliant setting, but it no longer
		// belongs to nowCompliantProfile: that profile must be verified with an
		// empty detail, while the other one gets a fresh failure message.
		mockDS.BulkUpsertMDMAndroidHostProfilesFunc = func(ctx context.Context, payload []*fleet.MDMAndroidProfilePayload) error {
			require.Len(t, payload, 2)
			for _, profile := range payload {
				switch profile.ProfileUUID {
				case nowCompliantProfile.ProfileUUID:
					require.Equal(t, fleet.MDMDeliveryVerified, *profile.Status)
					require.Empty(t, profile.Detail)
				case stillFailingProfile.ProfileUUID:
					require.Equal(t, fleet.MDMDeliveryFailed, *profile.Status)
					// Rebuilt from the current report rather than carried over
					// from the previous failure.
					require.Equal(t, freshDetail, profile.Detail)
				default:
					require.Fail(t, "unexpected profile upserted")
				}
			}
			return nil
		}

		statusReport := createStatusReportMessage(t, androidDevice.UUID, "test", hostPolicyName, policyVersion,
			[]*androidmanagement.NonComplianceDetail{{SettingName: "cameraDisabled", NonComplianceReason: "USER_ACTION"}})
		require.NoError(t, svc.ProcessPubSubPush(context.Background(), "value", &statusReport))
		require.True(t, mockDS.BulkUpsertMDMAndroidHostProfilesFuncInvoked)
		mockDS.BulkUpsertMDMAndroidHostProfilesFuncInvoked = false

		// The device now reports no non-compliance at all, so every profile is
		// verified and no stale detail may survive.
		mockDS.BulkUpsertMDMAndroidHostProfilesFunc = func(ctx context.Context, payload []*fleet.MDMAndroidProfilePayload) error {
			require.Len(t, payload, 2)
			for _, profile := range payload {
				require.Equal(t, fleet.MDMDeliveryVerified, *profile.Status)
				require.Empty(t, profile.Detail)
			}
			return nil
		}

		statusReport = createStatusReportMessage(t, androidDevice.UUID, "test", hostPolicyName, policyVersion, nil)
		require.NoError(t, svc.ProcessPubSubPush(context.Background(), "value", &statusReport))
		require.True(t, mockDS.BulkUpsertMDMAndroidHostProfilesFuncInvoked)
	})

	t.Run("non-compliance with no pending profiles skips profile verification", func(t *testing.T) {
		mockDS.ListHostMDMAndroidProfilesPendingOrFailedInstallWithVersionFuncInvoked = false
		mockDS.GetAndroidPolicyRequestByUUIDFuncInvoked = false
		mockDS.BulkUpsertMDMAndroidHostProfilesFuncInvoked = false
		mockDS.BulkDeleteMDMAndroidHostProfilesFuncInvoked = false
		mockDS.ListHostMDMAndroidProfilesPendingOrFailedInstallWithVersionFunc = func(ctx context.Context, hostUUID string, version int64) ([]*fleet.MDMAndroidProfilePayload, error) {
			return nil, nil
		}
		mockDS.ListHostMDMAndroidVPPAppsPendingInstallWithVersionFunc = func(ctx context.Context, hostUUID string, version int64) ([]*fleet.HostAndroidVPPSoftwareInstall, error) {
			return nil, nil
		}
		mockDS.BulkDeleteMDMAndroidHostProfilesFunc = func(ctx context.Context, hostUUID string, policyVersionID int64) error {
			return nil
		}

		var logBuf bytes.Buffer
		androidSvc := svc.(*Service)
		origLogger := androidSvc.logger
		androidSvc.logger = slog.New(slog.NewTextHandler(&logBuf, nil))
		t.Cleanup(func() { androidSvc.logger = origLogger })

		// e.g. certificate delivery bumped the policy version without any profile in it
		statusReport := createStatusReportMessage(t, androidDevice.UUID, "test", hostPolicyName, new(2), []*androidmanagement.NonComplianceDetail{
			{
				SettingName:         "applications",
				NonComplianceReason: "APP_NOT_INSTALLED",
				PackageName:         "com.fleetdm.agent",
			},
		})
		require.NoError(t, svc.ProcessPubSubPush(t.Context(), "value", &statusReport))

		require.True(t, mockDS.ListHostMDMAndroidProfilesPendingOrFailedInstallWithVersionFuncInvoked)
		require.False(t, mockDS.GetAndroidPolicyRequestByUUIDFuncInvoked)
		require.False(t, mockDS.BulkUpsertMDMAndroidHostProfilesFuncInvoked)
		// pending removals are still cleaned up
		require.True(t, mockDS.BulkDeleteMDMAndroidHostProfilesFuncInvoked)
		require.NotContains(t, logBuf.String(), "no matching policy request UUID found")
		require.NotContains(t, logBuf.String(), "level=ERROR")
	})

	t.Run("non-compliance with no profile matching a policy request skips the lookup", func(t *testing.T) {
		mockDS.GetAndroidPolicyRequestByUUIDFuncInvoked = false
		mockDS.BulkUpsertMDMAndroidHostProfilesFuncInvoked = false
		mockDS.BulkDeleteMDMAndroidHostProfilesFuncInvoked = false
		mockDS.ListHostMDMAndroidProfilesPendingOrFailedInstallWithVersionFunc = func(ctx context.Context, hostUUID string, version int64) ([]*fleet.MDMAndroidProfilePayload, error) {
			return []*fleet.MDMAndroidProfilePayload{{
				ProfileUUID:   uuid.NewString(),
				ProfileName:   "a",
				HostUUID:      androidDevice.UUID,
				Status:        &fleet.MDMDeliveryPending,
				OperationType: fleet.MDMOperationTypeInstall,
			}}, nil
		}

		statusReport := createStatusReportMessage(t, androidDevice.UUID, "test", hostPolicyName, new(2), []*androidmanagement.NonComplianceDetail{
			{SettingName: "cameraDisabled", NonComplianceReason: "INVALID_VALUE"},
		})
		require.NoError(t, svc.ProcessPubSubPush(t.Context(), "value", &statusReport))

		require.False(t, mockDS.GetAndroidPolicyRequestByUUIDFuncInvoked)
		require.False(t, mockDS.BulkUpsertMDMAndroidHostProfilesFuncInvoked)
		require.True(t, mockDS.BulkDeleteMDMAndroidHostProfilesFuncInvoked)
	})

	// A device still on another policy (e.g. the default one it enrolled with) has none of
	// the host's profiles, whatever that policy's version.
	t.Run("status report for a policy other than the host policy verifies nothing", func(t *testing.T) {
		mockDS.ListHostMDMAndroidProfilesPendingOrFailedInstallWithVersionFuncInvoked = false
		mockDS.BulkUpsertMDMAndroidHostProfilesFuncInvoked = false
		mockDS.BulkDeleteMDMAndroidHostProfilesFuncInvoked = false
		mockDS.ListHostMDMAndroidProfilesPendingOrFailedInstallWithVersionFunc = func(ctx context.Context, hostUUID string, version int64) ([]*fleet.MDMAndroidProfilePayload, error) {
			return []*fleet.MDMAndroidProfilePayload{{
				ProfileUUID:             uuid.NewString(),
				ProfileName:             "a",
				HostUUID:                androidDevice.UUID,
				Status:                  &fleet.MDMDeliveryPending,
				OperationType:           fleet.MDMOperationTypeInstall,
				IncludedInPolicyVersion: new(2),
			}}, nil
		}

		statusReport := createStatusReportMessage(t, androidDevice.UUID, "test",
			fmt.Sprintf("enterprises/mock-enterprise-id/policies/%d", android.DefaultAndroidPolicyID), new(50), nil)
		require.NoError(t, svc.ProcessPubSubPush(t.Context(), "value", &statusReport))
		require.False(t, mockDS.ListHostMDMAndroidProfilesPendingOrFailedInstallWithVersionFuncInvoked)
		require.False(t, mockDS.BulkUpsertMDMAndroidHostProfilesFuncInvoked)
		require.False(t, mockDS.BulkDeleteMDMAndroidHostProfilesFuncInvoked)
	})
}

func TestUpdateHostEmptyUUIDGetsPopulated(t *testing.T) {
	svc, mockDS := createAndroidService(t)
	enterpriseSpecificID := "SHOULD-BE-THIS-UUID"
	const deviceName = "test-empty-uuid-bug"

	// Mock AppConfig
	mockDS.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{
			MDM: fleet.MDM{
				AndroidEnabledAndConfigured: true,
			},
		}, nil
	}

	// Create existing host with blank UUID
	existingHostWithEmptyUUID := &fleet.AndroidHost{
		Host: &fleet.Host{
			ID:       200,
			UUID:     "",
			Hostname: "buggy-hostname",
			TeamID:   nil,
		},
		Device: &android.Device{
			HostID:               200,
			DeviceID:             "buggy-device",
			EnterpriseSpecificID: &enterpriseSpecificID,
		},
	}
	existingHostWithEmptyUUID.SetNodeKey(enterpriseSpecificID)

	// Mock AndroidHostLite returns host with blank UUID
	mockDS.AndroidHostLiteFunc = func(ctx context.Context, esID string) (*fleet.AndroidHost, error) {
		if esID == enterpriseSpecificID {
			// Return host with empty UUID
			return &fleet.AndroidHost{
				Host: &fleet.Host{
					ID:       existingHostWithEmptyUUID.Host.ID,
					UUID:     "",
					Hostname: existingHostWithEmptyUUID.Host.Hostname,
					TeamID:   existingHostWithEmptyUUID.Host.TeamID,
				},
				Device: existingHostWithEmptyUUID.Device,
			}, nil
		}
		return nil, common_mysql.NotFound("android host")
	}

	mockDS.ScimUserByHostIDFunc = func(ctx context.Context, hostID uint) (*fleet.HostScimUser, error) {
		return nil, common_mysql.NotFound("scim user")
	}
	mockDS.ListHostDeviceMappingFunc = func(ctx context.Context, id uint) ([]*fleet.HostDeviceMapping, error) {
		return nil, nil
	}
	mockDS.GetMDMIdPAccountByHostUUIDFunc = func(ctx context.Context, hostUUID string) (*fleet.MDMIdPAccount, error) {
		return nil, common_mysql.NotFound("mdm idp account")
	}

	// Capture what gets sent to UpdateAndroidHost (and thus to the API)
	var capturedHost *fleet.AndroidHost
	mockDS.UpdateAndroidHostFunc = func(ctx context.Context, host *fleet.AndroidHost, fromEnroll, companyOwned bool) error {
		capturedHost = host
		return nil
	}

	// status report with valid EnterpriseSpecificId
	device := androidmanagement.Device{
		Name: createAndroidDeviceId(deviceName),
		HardwareInfo: &androidmanagement.HardwareInfo{
			EnterpriseSpecificId: enterpriseSpecificID,
			Brand:                "TestBrand",
			Model:                "TestModel",
		},
		SoftwareInfo: &androidmanagement.SoftwareInfo{
			AndroidVersion: "14",
		},
		MemoryInfo: &androidmanagement.MemoryInfo{
			TotalRam: int64(8 * 1024 * 1024 * 1024),
		},
		LastStatusReportTime: "2024-01-01T12:00:00Z",
	}

	android_mock.RegisterDevice(device)
	deviceBytes, err := json.Marshal(device)
	require.NoError(t, err)
	encodedData := base64.StdEncoding.EncodeToString(deviceBytes)
	message := &android.PubSubMessage{
		Attributes: map[string]string{
			"notificationType": string(android.PubSubStatusReport),
		},
		Data: encodedData,
	}

	// Process the status report
	err = svc.ProcessPubSubPush(context.Background(), "value", message)
	require.NoError(t, err)

	require.True(t, mockDS.UpdateAndroidHostFuncInvoked)
	require.NotNil(t, capturedHost)

	require.Equal(t, enterpriseSpecificID, capturedHost.Host.UUID,
		"Host UUID is properly populated from device.EnterpriseSpecificId")
}

// TestStatusReportPopulatesOperatingSystem is a regression test for
// https://github.com/fleetdm/fleet/issues/45711. Status reports for existing
// Android hosts must populate the operating_systems table so the hosts can be
// filtered via GET /api/v1/fleet/hosts?os_name=Android&os_version=<v>.
func TestStatusReportPopulatesOperatingSystem(t *testing.T) {
	svc, mockDS := createAndroidService(t)
	const enterpriseSpecificID = "ESI-OS-TEST"

	mockDS.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{
			MDM: fleet.MDM{AndroidEnabledAndConfigured: true},
		}, nil
	}
	expectedHostID := uint(321)
	mockDS.AndroidHostLiteFunc = func(ctx context.Context, esID string) (*fleet.AndroidHost, error) {
		return &fleet.AndroidHost{
			Host: &fleet.Host{
				ID:   expectedHostID,
				UUID: enterpriseSpecificID,
			},
			Device: &android.Device{
				HostID:               expectedHostID,
				DeviceID:             "device",
				EnterpriseSpecificID: new(enterpriseSpecificID),
			},
		}, nil
	}
	var capturedOSVersion string
	mockDS.UpdateAndroidHostFunc = func(ctx context.Context, host *fleet.AndroidHost, fromEnroll, companyOwned bool) error {
		capturedOSVersion = host.Host.OSVersion
		return nil
	}
	mockDS.ScimUserByHostIDFunc = func(ctx context.Context, hostID uint) (*fleet.HostScimUser, error) {
		return nil, common_mysql.NotFound("scim user")
	}
	mockDS.ListHostDeviceMappingFunc = func(ctx context.Context, id uint) ([]*fleet.HostDeviceMapping, error) {
		return nil, nil
	}
	mockDS.GetMDMIdPAccountByHostUUIDFunc = func(ctx context.Context, hostUUID string) (*fleet.MDMIdPAccount, error) {
		return nil, common_mysql.NotFound("mdm idp account")
	}

	var capturedHostID uint
	var capturedOS fleet.OperatingSystem
	mockDS.UpdateHostOperatingSystemFunc = func(ctx context.Context, hostID uint, hostOS fleet.OperatingSystem) error {
		capturedHostID = hostID
		capturedOS = hostOS
		return nil
	}

	device := androidmanagement.Device{
		Name: createAndroidDeviceId("test-android-status-os"),
		HardwareInfo: &androidmanagement.HardwareInfo{
			EnterpriseSpecificId: enterpriseSpecificID,
			Brand:                "Google",
			Model:                "Pixel 8a",
		},
		SoftwareInfo: &androidmanagement.SoftwareInfo{
			AndroidVersion:     "16",
			SecurityPatchLevel: "2026-05-01",
		},
		MemoryInfo: &androidmanagement.MemoryInfo{
			TotalRam: int64(8 * 1024 * 1024 * 1024),
		},
		LastStatusReportTime: "2024-01-01T12:00:00Z",
	}
	android_mock.RegisterDevice(device)
	deviceBytes, err := json.Marshal(device)
	require.NoError(t, err)
	message := &android.PubSubMessage{
		Attributes: map[string]string{"notificationType": string(android.PubSubStatusReport)},
		Data:       base64.StdEncoding.EncodeToString(deviceBytes),
	}

	err = svc.ProcessPubSubPush(t.Context(), "value", message)
	require.NoError(t, err)

	require.True(t, mockDS.UpdateHostOperatingSystemFuncInvoked)
	require.Equal(t, expectedHostID, capturedHostID)
	require.Equal(t, "Android", capturedOS.Name)
	require.Equal(t, "16 (2026-05-01)", capturedOS.Version)
	require.Equal(t, "android", capturedOS.Platform)
	require.Equal(t, "Android 16 (2026-05-01)", capturedOSVersion)
}

func TestAndroidOSVersion(t *testing.T) {
	for _, tc := range []struct {
		name string
		sw   *androidmanagement.SoftwareInfo
		// expected is the operating_systems.version value (androidOSVersion).
		expected string
		// expectedHost is the hosts.os_version value (androidHostOSVersion).
		expectedHost string
	}{
		{
			name:         "version with security patch level",
			sw:           &androidmanagement.SoftwareInfo{AndroidVersion: "16", SecurityPatchLevel: "2026-05-01"},
			expected:     "16 (2026-05-01)",
			expectedHost: "Android 16 (2026-05-01)",
		},
		{
			name:         "version without security patch level falls back to bare version",
			sw:           &androidmanagement.SoftwareInfo{AndroidVersion: "16"},
			expected:     "16",
			expectedHost: "Android 16",
		},
		{
			name:         "empty version with security patch level does not emit a dangling patch level",
			sw:           &androidmanagement.SoftwareInfo{SecurityPatchLevel: "2026-05-01"},
			expected:     "",
			expectedHost: "Android",
		},
		{
			name:         "no software info reported at all",
			sw:           &androidmanagement.SoftwareInfo{},
			expected:     "",
			expectedHost: "Android",
		},
		{
			name:         "nil software info does not panic",
			sw:           nil,
			expected:     "",
			expectedHost: "Android",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.expected, androidOSVersion(tc.sw))
			require.Equal(t, tc.expectedHost, androidHostOSVersion(tc.sw))
		})
	}
}

func TestHostPayloadUUIDForFrontend(t *testing.T) {
	svc, mockDS := createAndroidService(t)
	enterpriseSpecificID := "ANDROID-DEVICE-UUID-123"
	const deviceName = "test-frontend-payload"

	// Mock AppConfig
	mockDS.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{
			MDM: fleet.MDM{
				AndroidEnabledAndConfigured: true,
			},
		}, nil
	}

	testCases := []struct {
		name         string
		existingUUID string
		expectedUUID string
		description  string
	}{
		{
			name:         "empty_uuid_gets_populated",
			existingUUID: "",
			expectedUUID: enterpriseSpecificID,
			description:  "Empty UUID is properly populated from EnterpriseSpecificId",
		},
		{
			name:         "existing_uuid_gets_updated",
			existingUUID: "OLD-UUID-456",
			expectedUUID: enterpriseSpecificID,
			description:  "Existing UUID is updated to match current EnterpriseSpecificId",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			// Mock AndroidHostLite returns host with specified UUID
			mockDS.AndroidHostLiteFunc = func(ctx context.Context, esID string) (*fleet.AndroidHost, error) {
				if esID == enterpriseSpecificID {
					return &fleet.AndroidHost{
						Host: &fleet.Host{
							ID:       100,
							UUID:     tc.existingUUID,
							Hostname: "test-host",
							TeamID:   nil,
						},
						Device: &android.Device{
							HostID:               100,
							DeviceID:             "test-device",
							EnterpriseSpecificID: &enterpriseSpecificID,
						},
					}, nil
				}
				return nil, common_mysql.NotFound("android host")
			}

			mockDS.ScimUserByHostIDFunc = func(ctx context.Context, hostID uint) (*fleet.HostScimUser, error) {
				return nil, common_mysql.NotFound("scim user")
			}
			mockDS.ListHostDeviceMappingFunc = func(ctx context.Context, id uint) ([]*fleet.HostDeviceMapping, error) {
				return nil, nil
			}
			mockDS.GetMDMIdPAccountByHostUUIDFunc = func(ctx context.Context, hostUUID string) (*fleet.MDMIdPAccount, error) {
				return nil, common_mysql.NotFound("mdm idp account")
			}

			// Capture the host payload that would be sent to frontend
			var hostPayload *fleet.AndroidHost
			mockDS.UpdateAndroidHostFunc = func(ctx context.Context, host *fleet.AndroidHost, fromEnroll, companyOwned bool) error {
				hostPayload = host
				return nil
			}

			// Create status report from Google
			device := androidmanagement.Device{
				Name: createAndroidDeviceId(deviceName),
				HardwareInfo: &androidmanagement.HardwareInfo{
					EnterpriseSpecificId: enterpriseSpecificID,
					Brand:                "Google",
					Model:                "Pixel",
				},
				SoftwareInfo: &androidmanagement.SoftwareInfo{
					AndroidVersion: "14",
				},
				MemoryInfo: &androidmanagement.MemoryInfo{
					TotalRam: int64(8 * 1024 * 1024 * 1024),
				},
				LastStatusReportTime: "2024-01-01T12:00:00Z",
			}

			android_mock.RegisterDevice(device)
			deviceBytes, err := json.Marshal(device)
			require.NoError(t, err)
			encodedData := base64.StdEncoding.EncodeToString(deviceBytes)
			message := &android.PubSubMessage{
				Attributes: map[string]string{
					"notificationType": string(android.PubSubStatusReport),
				},
				Data: encodedData,
			}

			// Process the status report
			err = svc.ProcessPubSubPush(context.Background(), "value", message)
			require.NoError(t, err)

			require.NotNil(t, hostPayload)
			require.Equal(t, tc.expectedUUID, hostPayload.Host.UUID, tc.description)
		})
	}
}

func TestUpdateHost(t *testing.T) {
	svc, mockDS := createAndroidService(t)

	enterpriseSpecificID := "TEST-UUID-12345"
	const deviceName = "test-update-host"

	// Mock AppConfig
	mockDS.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{
			MDM: fleet.MDM{
				AndroidEnabledAndConfigured: true,
			},
		}, nil
	}

	// Create an existing Android host with empty UUID
	existingHost := &fleet.AndroidHost{
		Host: &fleet.Host{
			ID:       1,
			UUID:     "",
			Hostname: "old-hostname",
			TeamID:   nil,
		},
		Device: &android.Device{
			HostID:               1,
			DeviceID:             "old-device-id",
			EnterpriseSpecificID: &enterpriseSpecificID,
		},
	}
	existingHost.SetNodeKey(enterpriseSpecificID)

	// Mock AndroidHostLite returns the existing host
	mockDS.AndroidHostLiteFunc = func(ctx context.Context, esID string) (*fleet.AndroidHost, error) {
		if esID == enterpriseSpecificID {
			return existingHost, nil
		}
		return nil, common_mysql.NotFound("android host")
	}

	mockDS.ScimUserByHostIDFunc = func(ctx context.Context, hostID uint) (*fleet.HostScimUser, error) {
		return nil, common_mysql.NotFound("scim user")
	}
	mockDS.ListHostDeviceMappingFunc = func(ctx context.Context, id uint) ([]*fleet.HostDeviceMapping, error) {
		return nil, nil
	}
	mockDS.GetMDMIdPAccountByHostUUIDFunc = func(ctx context.Context, hostUUID string) (*fleet.MDMIdPAccount, error) {
		return nil, common_mysql.NotFound("mdm idp account")
	}

	// verify UUID is set correctly
	var capturedHost *fleet.AndroidHost
	mockDS.UpdateAndroidHostFunc = func(ctx context.Context, host *fleet.AndroidHost, fromEnroll, companyOwned bool) error {
		// Validate that the update always updates the label updated at value with a recent one
		require.Greater(t, host.LabelUpdatedAt, time.Now().Add(-5*time.Second))
		capturedHost = host
		return nil
	}

	t.Run("UUID gets populated from EnterpriseSpecificId", func(t *testing.T) {
		// Create status report message that triggers updateHost
		device := androidmanagement.Device{
			Name: createAndroidDeviceId(deviceName),
			HardwareInfo: &androidmanagement.HardwareInfo{
				EnterpriseSpecificId: enterpriseSpecificID,
				Brand:                "UpdatedBrand",
				Model:                "UpdatedModel",
				SerialNumber:         "updated-serial",
				Hardware:             "updated-hardware",
			},
			SoftwareInfo: &androidmanagement.SoftwareInfo{
				AndroidBuildNumber: "updated-build",
				AndroidVersion:     "15",
				SecurityPatchLevel: "2026-05-01",
			},
			MemoryInfo: &androidmanagement.MemoryInfo{
				TotalRam:             int64(16 * 1024 * 1024 * 1024),  // 16GB RAM
				TotalInternalStorage: int64(128 * 1024 * 1024 * 1024), // 128GB storage
			},
			LastStatusReportTime: "2024-01-01T12:00:00Z",
		}

		// Create message
		android_mock.RegisterDevice(device)
		deviceBytes, err := json.Marshal(device)
		require.NoError(t, err)
		encodedData := base64.StdEncoding.EncodeToString(deviceBytes)
		message := &android.PubSubMessage{
			Attributes: map[string]string{
				"notificationType": string(android.PubSubStatusReport),
			},
			Data: encodedData,
		}

		// Process the message
		err = svc.ProcessPubSubPush(context.Background(), "value", message)
		require.NoError(t, err)

		// Verify UpdateAndroidHost was called
		require.True(t, mockDS.UpdateAndroidHostFuncInvoked)
		require.NotNil(t, capturedHost)

		// UUID is properly set from device data
		require.Equal(t, enterpriseSpecificID, capturedHost.Host.UUID, "UUID is properly set from EnterpriseSpecificId")

		// Other fields were updated (no IdP account, so falls back to hardware model)
		require.Equal(t, "Updatedbrand UpdatedModel", capturedHost.Host.ComputerName)
		require.Equal(t, "Updatedbrand UpdatedModel", capturedHost.Host.Hostname)
		require.Equal(t, "Updatedbrand UpdatedModel", capturedHost.Host.HardwareModel)
		require.Equal(t, "Android 15 (2026-05-01)", capturedHost.Host.OSVersion)
	})

	t.Run("status report without MEASURED events passes not supported to the datastore", func(t *testing.T) {
		existingHost.Host.GigsTotalDiskSpace = 0
		existingHost.Host.GigsDiskSpaceAvailable = 0
		existingHost.Host.PercentDiskSpaceAvailable = 0

		device := androidmanagement.Device{
			Name: createAndroidDeviceId(deviceName),
			HardwareInfo: &androidmanagement.HardwareInfo{
				EnterpriseSpecificId: enterpriseSpecificID,
				Brand:                "UpdatedBrand",
				Model:                "UpdatedModel",
				SerialNumber:         "updated-serial",
				Hardware:             "updated-hardware",
			},
			SoftwareInfo: &androidmanagement.SoftwareInfo{AndroidBuildNumber: "updated-build", AndroidVersion: "15"},
			MemoryInfo: &androidmanagement.MemoryInfo{
				TotalRam:             int64(16 * 1024 * 1024 * 1024),
				TotalInternalStorage: int64(128 * 1024 * 1024 * 1024),
			},
		}
		android_mock.RegisterDevice(device)
		deviceBytes, err := json.Marshal(device)
		require.NoError(t, err)
		message := &android.PubSubMessage{
			Attributes: map[string]string{"notificationType": string(android.PubSubStatusReport)},
			Data:       base64.StdEncoding.EncodeToString(deviceBytes),
		}

		require.NoError(t, svc.ProcessPubSubPush(t.Context(), "value", message))

		// The service passes -1 through; UpdateAndroidHost decides whether a stored measurement wins.
		require.NotNil(t, capturedHost)
		require.InDelta(t, 128.0, capturedHost.Host.GigsTotalDiskSpace, 0.1)
		require.InDelta(t, -1, capturedHost.Host.GigsDiskSpaceAvailable, 0.01)
		require.InDelta(t, -1, capturedHost.Host.PercentDiskSpaceAvailable, 0.01)
	})

	t.Run("UUID is set from EnterpriseSpecificId", func(t *testing.T) {
		mockDS.UpdateAndroidHostFuncInvoked = false
		capturedHost = nil

		// Create a status report message
		device := androidmanagement.Device{
			Name: createAndroidDeviceId(deviceName),
			HardwareInfo: &androidmanagement.HardwareInfo{
				EnterpriseSpecificId: enterpriseSpecificID,
				Brand:                "UpdatedBrand",
				Model:                "UpdatedModel",
			},
			SoftwareInfo: &androidmanagement.SoftwareInfo{
				AndroidVersion: "15",
			},
			MemoryInfo: &androidmanagement.MemoryInfo{
				TotalRam: int64(16 * 1024 * 1024 * 1024),
			},
			LastStatusReportTime: "2024-01-01T12:00:00Z",
		}

		android_mock.RegisterDevice(device)
		deviceBytes, err := json.Marshal(device)
		require.NoError(t, err)
		encodedData := base64.StdEncoding.EncodeToString(deviceBytes)
		message := &android.PubSubMessage{
			Attributes: map[string]string{
				"notificationType": string(android.PubSubStatusReport),
			},
			Data: encodedData,
		}

		err = svc.ProcessPubSubPush(context.Background(), "value", message)
		require.NoError(t, err)

		// WITH THE FIX: UUID should be set to EnterpriseSpecificId
		require.Equal(t, enterpriseSpecificID, capturedHost.Host.UUID, "UUID should be set from device data")
	})

	t.Run("Company-owned device update should update the host", func(t *testing.T) {
		// Reset the mock invocation flag
		mockDS.UpdateAndroidHostFuncInvoked = false
		capturedHost = nil

		// Create a device with empty EnterpriseSpecificId (edge case)
		device := androidmanagement.Device{
			Name: createAndroidDeviceId(deviceName + "-empty"),
			HardwareInfo: &androidmanagement.HardwareInfo{
				EnterpriseSpecificId: "", // Empty UUID
				Brand:                "TestBrand",
				Model:                "TestModel",
				SerialNumber:         "test-serial",
			},
			SoftwareInfo: &androidmanagement.SoftwareInfo{
				AndroidBuildNumber: "test-build",
				AndroidVersion:     "14",
			},
			MemoryInfo: &androidmanagement.MemoryInfo{
				TotalRam: int64(8 * 1024 * 1024 * 1024),
			},
			LastStatusReportTime: "2024-01-01T12:00:00Z",
		}

		// Mock to return host with empty enterprise ID
		mockDS.AndroidHostLiteFunc = func(ctx context.Context, esID string) (*fleet.AndroidHost, error) {
			return &fleet.AndroidHost{
				Host: &fleet.Host{
					ID:   2,
					UUID: testBrandTestSerialHashed,
				},
				Device: &android.Device{
					HostID:               2,
					DeviceID:             "device-2",
					EnterpriseSpecificID: &testBrandTestSerialHashed,
				},
			}, nil
		}

		// Create and process message
		android_mock.RegisterDevice(device)
		deviceBytes, err := json.Marshal(device)
		require.NoError(t, err)
		encodedData := base64.StdEncoding.EncodeToString(deviceBytes)
		message := &android.PubSubMessage{
			Attributes: map[string]string{
				"notificationType": string(android.PubSubStatusReport),
			},
			Data: encodedData,
		}

		err = svc.ProcessPubSubPush(context.Background(), "value", message)
		require.NoError(t, err)

		// Verify UpdateAndroidHost was called
		require.True(t, mockDS.UpdateAndroidHostFuncInvoked)
		require.NotNil(t, capturedHost)

		require.Equal(t, testBrandTestSerialHashed, capturedHost.Host.UUID)
	})
}

func TestAndroidHostDisplayNameWithIdP(t *testing.T) {
	t.Run("updateHost uses IdP fullname when no SCIM user", func(t *testing.T) {
		svc, mockDS := createAndroidService(t)

		const enterpriseSpecificID = "IDP-TEST-UUID"

		mockDS.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
			return &fleet.AppConfig{
				MDM: fleet.MDM{AndroidEnabledAndConfigured: true},
			}, nil
		}

		mockDS.AndroidHostLiteFunc = func(ctx context.Context, esID string) (*fleet.AndroidHost, error) {
			return &fleet.AndroidHost{
				Host: &fleet.Host{
					ID:   1,
					UUID: enterpriseSpecificID,
				},
				Device: &android.Device{
					HostID:               1,
					DeviceID:             "device-1",
					EnterpriseSpecificID: new(enterpriseSpecificID),
				},
			}, nil
		}

		mockDS.ScimUserByHostIDFunc = func(ctx context.Context, hostID uint) (*fleet.HostScimUser, error) {
			return nil, common_mysql.NotFound("scim user")
		}
		mockDS.ListHostDeviceMappingFunc = func(ctx context.Context, id uint) ([]*fleet.HostDeviceMapping, error) {
			return nil, nil
		}
		mockDS.GetMDMIdPAccountByHostUUIDFunc = func(ctx context.Context, hostUUID string) (*fleet.MDMIdPAccount, error) {
			return &fleet.MDMIdPAccount{Fullname: "John Smith"}, nil
		}

		var capturedHost *fleet.AndroidHost
		mockDS.UpdateAndroidHostFunc = func(ctx context.Context, host *fleet.AndroidHost, fromEnroll, companyOwned bool) error {
			capturedHost = host
			return nil
		}

		device := androidmanagement.Device{
			Name: createAndroidDeviceId("test-idp-display"),
			HardwareInfo: &androidmanagement.HardwareInfo{
				EnterpriseSpecificId: enterpriseSpecificID,
				Brand:                "samsung",
				Model:                "SM-A176U1",
			},
			SoftwareInfo:         &androidmanagement.SoftwareInfo{AndroidVersion: "15"},
			MemoryInfo:           &androidmanagement.MemoryInfo{TotalRam: int64(8 * 1024 * 1024 * 1024)},
			LastStatusReportTime: "2024-01-01T12:00:00Z",
		}

		android_mock.RegisterDevice(device)
		deviceBytes, err := json.Marshal(device)
		require.NoError(t, err)
		message := &android.PubSubMessage{
			Attributes: map[string]string{"notificationType": string(android.PubSubStatusReport)},
			Data:       base64.StdEncoding.EncodeToString(deviceBytes),
		}

		err = svc.ProcessPubSubPush(t.Context(), "value", message)
		require.NoError(t, err)
		require.NotNil(t, capturedHost)

		require.Equal(t, "John Smith's Samsung SM-A176U1", capturedHost.Host.ComputerName)
		require.Equal(t, "John Smith's Samsung SM-A176U1", capturedHost.Host.Hostname)
		require.Equal(t, "Samsung SM-A176U1", capturedHost.Host.HardwareModel)
	})

	t.Run("updateHost uses SCIM full name over IdP account fullname", func(t *testing.T) {
		svc, mockDS := createAndroidService(t)

		const enterpriseSpecificID = "SCIM-WINS-UUID"

		mockDS.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
			return &fleet.AppConfig{
				MDM: fleet.MDM{AndroidEnabledAndConfigured: true},
			}, nil
		}

		mockDS.AndroidHostLiteFunc = func(ctx context.Context, esID string) (*fleet.AndroidHost, error) {
			return &fleet.AndroidHost{
				Host: &fleet.Host{
					ID:   3,
					UUID: enterpriseSpecificID,
				},
				Device: &android.Device{
					HostID:               3,
					DeviceID:             "device-3",
					EnterpriseSpecificID: new(enterpriseSpecificID),
				},
			}, nil
		}

		// SCIM user linked — SCIM full name (given_name + family_name) takes priority over mdm_idp_accounts fullname.
		mockDS.ScimUserByHostIDFunc = func(ctx context.Context, hostID uint) (*fleet.HostScimUser, error) {
			givenName := "Alice"
			familyName := "Smith"
			return &fleet.HostScimUser{
				UserName:   "alice.smith",
				GivenName:  &givenName,
				FamilyName: &familyName}, nil
		}
		mockDS.ListHostDeviceMappingFunc = func(ctx context.Context, id uint) ([]*fleet.HostDeviceMapping, error) {
			return nil, nil
		}
		// GetEndUsers sets IdpFullName from the SCIM user's DisplayName ("Alice Smith"),
		// so the IdP account lookup is skipped entirely.

		var capturedHost *fleet.AndroidHost
		mockDS.UpdateAndroidHostFunc = func(ctx context.Context, host *fleet.AndroidHost, fromEnroll, companyOwned bool) error {
			capturedHost = host
			return nil
		}

		device := androidmanagement.Device{
			Name: createAndroidDeviceId("test-scim-wins"),
			HardwareInfo: &androidmanagement.HardwareInfo{
				EnterpriseSpecificId: enterpriseSpecificID,
				Brand:                "samsung",
				Model:                "SM-S906U1",
			},
			SoftwareInfo:         &androidmanagement.SoftwareInfo{AndroidVersion: "14"},
			MemoryInfo:           &androidmanagement.MemoryInfo{TotalRam: int64(8 * 1024 * 1024 * 1024)},
			LastStatusReportTime: "2024-01-01T12:00:00Z",
		}

		android_mock.RegisterDevice(device)
		deviceBytes, err := json.Marshal(device)
		require.NoError(t, err)
		message := &android.PubSubMessage{
			Attributes: map[string]string{"notificationType": string(android.PubSubStatusReport)},
			Data:       base64.StdEncoding.EncodeToString(deviceBytes),
		}

		err = svc.ProcessPubSubPush(t.Context(), "value", message)
		require.NoError(t, err)
		require.NotNil(t, capturedHost)

		require.Equal(t, "Alice Smith's Samsung SM-S906U1", capturedHost.Host.ComputerName)
		require.Equal(t, "Alice Smith's Samsung SM-S906U1", capturedHost.Host.Hostname)
	})

	t.Run("updateHost falls back to IdP fullname when SCIM has no full name", func(t *testing.T) {
		svc, mockDS := createAndroidService(t)

		const enterpriseSpecificID = "SCIM-NO-GIVEN-UUID"

		mockDS.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
			return &fleet.AppConfig{
				MDM: fleet.MDM{AndroidEnabledAndConfigured: true},
			}, nil
		}

		mockDS.AndroidHostLiteFunc = func(ctx context.Context, esID string) (*fleet.AndroidHost, error) {
			return &fleet.AndroidHost{
				Host: &fleet.Host{
					ID:   4,
					UUID: enterpriseSpecificID,
				},
				Device: &android.Device{
					HostID:               4,
					DeviceID:             "device-4",
					EnterpriseSpecificID: new(enterpriseSpecificID),
				},
			}, nil
		}

		// SCIM user linked but no given_name/family_name — IdpFullName will be empty,
		// so we fall back to mdm_idp_accounts.Fullname.
		mockDS.ScimUserByHostIDFunc = func(ctx context.Context, hostID uint) (*fleet.HostScimUser, error) {
			return &fleet.HostScimUser{UserName: "maria.garcia", GivenName: nil}, nil
		}
		mockDS.ListHostDeviceMappingFunc = func(ctx context.Context, id uint) ([]*fleet.HostDeviceMapping, error) {
			return nil, nil
		}
		mockDS.GetMDMIdPAccountByHostUUIDFunc = func(ctx context.Context, hostUUID string) (*fleet.MDMIdPAccount, error) {
			return &fleet.MDMIdPAccount{Fullname: "Maria Garcia"}, nil
		}

		var capturedHost *fleet.AndroidHost
		mockDS.UpdateAndroidHostFunc = func(ctx context.Context, host *fleet.AndroidHost, fromEnroll, companyOwned bool) error {
			capturedHost = host
			return nil
		}

		device := androidmanagement.Device{
			Name: createAndroidDeviceId("test-scim-no-given"),
			HardwareInfo: &androidmanagement.HardwareInfo{
				EnterpriseSpecificId: enterpriseSpecificID,
				Brand:                "google",
				Model:                "Pixel 8",
			},
			SoftwareInfo:         &androidmanagement.SoftwareInfo{AndroidVersion: "14"},
			MemoryInfo:           &androidmanagement.MemoryInfo{TotalRam: int64(8 * 1024 * 1024 * 1024)},
			LastStatusReportTime: "2024-01-01T12:00:00Z",
		}

		android_mock.RegisterDevice(device)
		deviceBytes, err := json.Marshal(device)
		require.NoError(t, err)
		message := &android.PubSubMessage{
			Attributes: map[string]string{"notificationType": string(android.PubSubStatusReport)},
			Data:       base64.StdEncoding.EncodeToString(deviceBytes),
		}

		err = svc.ProcessPubSubPush(t.Context(), "value", message)
		require.NoError(t, err)
		require.NotNil(t, capturedHost)

		require.Equal(t, "Maria Garcia's Google Pixel 8", capturedHost.Host.ComputerName)
		require.Equal(t, "Maria Garcia's Google Pixel 8", capturedHost.Host.Hostname)
	})

	t.Run("updateHost falls back to hardware model when no IdP account and no SCIM", func(t *testing.T) {
		svc, mockDS := createAndroidService(t)

		const enterpriseSpecificID = "NO-IDP-UUID"

		mockDS.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
			return &fleet.AppConfig{
				MDM: fleet.MDM{AndroidEnabledAndConfigured: true},
			}, nil
		}

		mockDS.AndroidHostLiteFunc = func(ctx context.Context, esID string) (*fleet.AndroidHost, error) {
			return &fleet.AndroidHost{
				Host: &fleet.Host{
					ID:   2,
					UUID: enterpriseSpecificID,
				},
				Device: &android.Device{
					HostID:               2,
					DeviceID:             "device-2",
					EnterpriseSpecificID: new(enterpriseSpecificID),
				},
			}, nil
		}

		mockDS.ScimUserByHostIDFunc = func(ctx context.Context, hostID uint) (*fleet.HostScimUser, error) {
			return nil, common_mysql.NotFound("scim user")
		}
		mockDS.ListHostDeviceMappingFunc = func(ctx context.Context, id uint) ([]*fleet.HostDeviceMapping, error) {
			return nil, nil
		}

		var capturedHost *fleet.AndroidHost
		mockDS.UpdateAndroidHostFunc = func(ctx context.Context, host *fleet.AndroidHost, fromEnroll, companyOwned bool) error {
			capturedHost = host
			return nil
		}

		device := androidmanagement.Device{
			Name: createAndroidDeviceId("test-no-idp"),
			HardwareInfo: &androidmanagement.HardwareInfo{
				EnterpriseSpecificId: enterpriseSpecificID,
				Brand:                "google",
				Model:                "Pixel 7",
			},
			SoftwareInfo:         &androidmanagement.SoftwareInfo{AndroidVersion: "14"},
			MemoryInfo:           &androidmanagement.MemoryInfo{TotalRam: int64(8 * 1024 * 1024 * 1024)},
			LastStatusReportTime: "2024-01-01T12:00:00Z",
		}

		android_mock.RegisterDevice(device)
		deviceBytes, err := json.Marshal(device)
		require.NoError(t, err)
		message := &android.PubSubMessage{
			Attributes: map[string]string{"notificationType": string(android.PubSubStatusReport)},
			Data:       base64.StdEncoding.EncodeToString(deviceBytes),
		}

		err = svc.ProcessPubSubPush(t.Context(), "value", message)
		require.NoError(t, err)
		require.NotNil(t, capturedHost)

		require.Equal(t, "Google Pixel 7", capturedHost.Host.ComputerName)
		require.Equal(t, "Google Pixel 7", capturedHost.Host.Hostname)
		require.Equal(t, "Google Pixel 7", capturedHost.Host.HardwareModel)
	})

	t.Run("addNewHost uses IdP fullname when IdP UUID is present", func(t *testing.T) {
		svc, mockDS := createAndroidService(t)

		mockDS.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
			return &fleet.AppConfig{
				MDM: fleet.MDM{AndroidEnabledAndConfigured: true},
			}, nil
		}

		mockDS.AndroidHostLiteFunc = func(ctx context.Context, esID string) (*fleet.AndroidHost, error) {
			return nil, common_mysql.NotFound("android host")
		}

		mockDS.VerifyEnrollSecretFunc = func(ctx context.Context, secret string) (*fleet.EnrollSecret, error) {
			return &fleet.EnrollSecret{Secret: secret}, nil
		}

		mockDS.GetMDMIdPAccountByUUIDFunc = func(ctx context.Context, uuid string) (*fleet.MDMIdPAccount, error) {
			return &fleet.MDMIdPAccount{
				UUID:     uuid,
				Fullname: "Jane Doe",
				Username: "jane.doe",
				Email:    "jane@test.com",
			}, nil
		}

		var capturedHost *fleet.AndroidHost
		mockDS.NewAndroidHostFunc = func(ctx context.Context, host *fleet.AndroidHost, companyOwned bool) (*fleet.AndroidHost, error) {
			capturedHost = host
			return &fleet.AndroidHost{Host: &fleet.Host{}}, nil
		}

		mockDS.AssociateHostMDMIdPAccountFunc = func(ctx context.Context, hostUUID, accountUUID string) (string, error) {
			return "", nil
		}
		mockDS.MaybeAssociateHostWithScimUserFunc = func(ctx context.Context, hostID uint) error {
			return nil
		}

		enrollmentToken := enrollmentTokenRequest{
			EnrollSecret: "global",
			IdpUUID:      "jane-idp-uuid",
		}
		enrollTokenData, err := json.Marshal(enrollmentToken)
		require.NoError(t, err)

		enrollmentMessage := createEnrollmentMessage(t, androidmanagement.Device{
			Name:                createAndroidDeviceId("test-idp-enroll"),
			EnrollmentTokenData: string(enrollTokenData),
		})

		err = svc.ProcessPubSubPush(t.Context(), "value", enrollmentMessage)
		require.NoError(t, err)
		require.NotNil(t, capturedHost)

		require.Equal(t, "Jane Doe's Testbrand TestModel", capturedHost.Host.ComputerName)
		require.Equal(t, "Jane Doe's Testbrand TestModel", capturedHost.Host.Hostname)
		require.Equal(t, "Testbrand TestModel", capturedHost.Host.HardwareModel)
	})

	t.Run("addNewHost falls back to hardware model when IdP fullname is empty", func(t *testing.T) {
		svc, mockDS := createAndroidService(t)

		mockDS.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
			return &fleet.AppConfig{
				MDM: fleet.MDM{AndroidEnabledAndConfigured: true},
			}, nil
		}

		mockDS.AndroidHostLiteFunc = func(ctx context.Context, esID string) (*fleet.AndroidHost, error) {
			return nil, common_mysql.NotFound("android host")
		}

		mockDS.VerifyEnrollSecretFunc = func(ctx context.Context, secret string) (*fleet.EnrollSecret, error) {
			return &fleet.EnrollSecret{Secret: secret}, nil
		}

		mockDS.GetMDMIdPAccountByUUIDFunc = func(ctx context.Context, uuid string) (*fleet.MDMIdPAccount, error) {
			return &fleet.MDMIdPAccount{
				UUID:     uuid,
				Fullname: "",
				Username: "nofullname",
				Email:    "nofullname@test.com",
			}, nil
		}

		var capturedHost *fleet.AndroidHost
		mockDS.NewAndroidHostFunc = func(ctx context.Context, host *fleet.AndroidHost, companyOwned bool) (*fleet.AndroidHost, error) {
			capturedHost = host
			return &fleet.AndroidHost{Host: &fleet.Host{}}, nil
		}

		mockDS.AssociateHostMDMIdPAccountFunc = func(ctx context.Context, hostUUID, accountUUID string) (string, error) {
			return "", nil
		}
		mockDS.MaybeAssociateHostWithScimUserFunc = func(ctx context.Context, hostID uint) error {
			return nil
		}

		enrollmentToken := enrollmentTokenRequest{
			EnrollSecret: "global",
			IdpUUID:      "empty-name-uuid",
		}
		enrollTokenData, err := json.Marshal(enrollmentToken)
		require.NoError(t, err)

		enrollmentMessage := createEnrollmentMessage(t, androidmanagement.Device{
			Name:                createAndroidDeviceId("test-empty-name-enroll"),
			EnrollmentTokenData: string(enrollTokenData),
		})

		err = svc.ProcessPubSubPush(t.Context(), "value", enrollmentMessage)
		require.NoError(t, err)
		require.NotNil(t, capturedHost)

		require.Equal(t, "Testbrand TestModel", capturedHost.Host.ComputerName)
		require.Equal(t, "Testbrand TestModel", capturedHost.Host.Hostname)
	})

}

func TestAndroidStorageExtraction(t *testing.T) {
	svc, mockDS := createAndroidService(t)

	mockDS.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{
			MDM: fleet.MDM{AndroidEnabledAndConfigured: true},
		}, nil
	}

	mockDS.AndroidHostLiteFunc = func(ctx context.Context, enterpriseSpecificID string) (*fleet.AndroidHost, error) {
		return nil, common_mysql.NotFound("android host lite mock")
	}

	mockDS.VerifyEnrollSecretFunc = func(ctx context.Context, secret string) (*fleet.EnrollSecret, error) {
		return &fleet.EnrollSecret{Secret: "global"}, nil
	}

	var createdHost *fleet.AndroidHost
	mockDS.NewAndroidHostFunc = func(ctx context.Context, host *fleet.AndroidHost, companyOwned bool) (*fleet.AndroidHost, error) {
		createdHost = host
		return host, nil
	}

	// Mocks the re-enrollment (update) path needs on top of the create path.
	mockDS.ScimUserByHostIDFunc = func(ctx context.Context, hostID uint) (*fleet.HostScimUser, error) {
		return nil, common_mysql.NotFound("scim user")
	}
	mockDS.ListHostDeviceMappingFunc = func(ctx context.Context, id uint) ([]*fleet.HostDeviceMapping, error) {
		return nil, nil
	}
	mockDS.GetMDMIdPAccountByHostUUIDFunc = func(ctx context.Context, hostUUID string) (*fleet.MDMIdPAccount, error) {
		return nil, common_mysql.NotFound("mdm idp account")
	}
	mockDS.AndroidResetOnReenrollmentFunc = func(ctx context.Context, hostID uint, hostUUID string, preserveActivities bool) ([]*fleet.User, []fleet.ActivityDetails, error) {
		return nil, nil, nil
	}
	mockDS.ClearHostMDMActionsFunc = func(ctx context.Context, hostID uint) error {
		return nil
	}
	mockDS.DeleteAllHostCertificateTemplatesFunc = func(ctx context.Context, hostUUID string) error {
		return nil
	}
	mockDS.CreatePendingCertificateTemplatesForNewHostFunc = func(ctx context.Context, hostUUID string, teamID uint) (int64, error) {
		return 0, nil
	}
	mockDS.SetOrUpdateHostMDMAndroidDeviceVitalsFunc = func(ctx context.Context, hostUUID string, vitals fleet.MDMAndroidDeviceVitals) error {
		return nil
	}
	mockDS.UpdateTeamIDOnAndroidDevicesFunc = func(ctx context.Context, hostUUIDs []string, teamID *uint) error {
		return nil
	}
	mockDS.GetEnterpriseFunc = func(ctx context.Context) (*android.Enterprise, error) {
		return &android.Enterprise{EnterpriseID: "mock-enterprise-id"}, nil
	}

	t.Run("extracts storage data from AMAPI device", func(t *testing.T) {
		createdHost = nil // Reset

		enrollmentMessage := createEnrollmentMessage(t, androidmanagement.Device{
			Name:                createAndroidDeviceId("storage-test"),
			EnrollmentTokenData: `{"enroll_secret": "global"}`,
		})

		err := svc.ProcessPubSubPush(context.Background(), "value", enrollmentMessage)
		require.NoError(t, err)

		require.NotNil(t, createdHost)
		require.NotNil(t, createdHost.Host)

		// Total: 64GB (internal) + 64GB (external) = 128GB
		// Available: 10GB (internal free) + 25GB (external free) = 35GB
		// Percentage: 35/128 * 100 = 27.34%
		require.Equal(t, 128.0, createdHost.Host.GigsTotalDiskSpace, "should calculate total storage (64GB internal + 64GB external)")
		require.Equal(t, 35.0, createdHost.Host.GigsDiskSpaceAvailable, "should calculate total available storage (10GB + 25GB)")
		require.InDelta(t, 27.34, createdHost.Host.PercentDiskSpaceAvailable, 0.1, "should calculate percentage (35/128*100=27.34%)")
	})

	t.Run("storage not supported when missing MEASURED events", func(t *testing.T) {
		createdHost = nil // Reset

		enrollmentMessage := createEnrollmentMessageWithoutMeasuredEvents(t, androidmanagement.Device{
			Name:                createAndroidDeviceId("work-profile-test"),
			EnrollmentTokenData: `{"enroll_secret": "global"}`,
		})

		err := svc.ProcessPubSubPush(context.Background(), "value", enrollmentMessage)
		require.NoError(t, err)

		require.NotNil(t, createdHost)
		require.NotNil(t, createdHost.Host)

		// Total storage is calculated from DETECTED events
		require.Equal(t, 128.0, createdHost.Host.GigsTotalDiskSpace, "should calculate total storage from DETECTED events")

		// Available storage and percentage should be -1 (not supported) when only DETECTED events are present
		require.Equal(t, float64(-1), createdHost.Host.GigsDiskSpaceAvailable, "should set available storage to -1 when MEASURED events are missing")
		require.Equal(t, float64(-1), createdHost.Host.PercentDiskSpaceAvailable, "should set percent available to -1 when MEASURED events are missing")
	})

	t.Run("re-enrollment without MEASURED events passes not supported to the datastore", func(t *testing.T) {
		const esid = "REENROLL-TEST-ESID"
		existing := &fleet.AndroidHost{
			Host:   &fleet.Host{ID: 42, UUID: "reenroll-uuid", Platform: "android"},
			Device: &android.Device{DeviceID: createAndroidDeviceId("reenroll-test"), HostID: 42, EnterpriseSpecificID: new(esid)},
		}
		mockDS.AndroidHostLiteFunc = func(ctx context.Context, enterpriseSpecificID string) (*fleet.AndroidHost, error) {
			if enterpriseSpecificID != esid {
				return nil, common_mysql.NotFound("android host lite mock")
			}
			return existing, nil
		}
		var updatedHost *fleet.AndroidHost
		mockDS.UpdateAndroidHostFunc = func(ctx context.Context, host *fleet.AndroidHost, fromEnroll, companyOwned bool) error {
			updatedHost = host
			return nil
		}
		t.Cleanup(func() {
			mockDS.AndroidHostLiteFunc = func(ctx context.Context, enterpriseSpecificID string) (*fleet.AndroidHost, error) {
				return nil, common_mysql.NotFound("android host lite mock")
			}
		})

		// A re-enrollment payload carries no memory events at all.
		enrollmentMessage := createEnrollmentMessageWithoutMemoryEvents(t, androidmanagement.Device{
			Name:                createAndroidDeviceId("reenroll-test"),
			EnrollmentTokenData: `{"enroll_secret": "global"}`,
			HardwareInfo:        &androidmanagement.HardwareInfo{EnterpriseSpecificId: esid},
		})

		err := svc.ProcessPubSubPush(context.Background(), "value", enrollmentMessage)
		require.NoError(t, err)

		require.NotNil(t, updatedHost)
		// UpdateAndroidHost keeps the host's last real measurement over -1.
		require.InDelta(t, 64.0, updatedHost.Host.GigsTotalDiskSpace, 0.1)
		require.InDelta(t, -1, updatedHost.Host.GigsDiskSpaceAvailable, 0.01)
		require.InDelta(t, -1, updatedHost.Host.PercentDiskSpaceAvailable, 0.01)
	})

	t.Run("re-enrollment with MEASURED events still updates storage", func(t *testing.T) {
		const esid = "REENROLL-MEASURED-ESID"
		existing := &fleet.AndroidHost{
			Host:   &fleet.Host{ID: 43, UUID: "reenroll-measured-uuid", Platform: "android"},
			Device: &android.Device{DeviceID: createAndroidDeviceId("reenroll-measured"), HostID: 43, EnterpriseSpecificID: new(esid)},
		}
		mockDS.AndroidHostLiteFunc = func(ctx context.Context, enterpriseSpecificID string) (*fleet.AndroidHost, error) {
			if enterpriseSpecificID != esid {
				return nil, common_mysql.NotFound("android host lite mock")
			}
			return existing, nil
		}
		var updatedHost *fleet.AndroidHost
		mockDS.UpdateAndroidHostFunc = func(ctx context.Context, host *fleet.AndroidHost, fromEnroll, companyOwned bool) error {
			updatedHost = host
			return nil
		}
		t.Cleanup(func() {
			mockDS.AndroidHostLiteFunc = func(ctx context.Context, enterpriseSpecificID string) (*fleet.AndroidHost, error) {
				return nil, common_mysql.NotFound("android host lite mock")
			}
		})

		enrollmentMessage := createEnrollmentMessage(t, androidmanagement.Device{
			Name:                createAndroidDeviceId("reenroll-measured"),
			EnrollmentTokenData: `{"enroll_secret": "global"}`,
			HardwareInfo:        &androidmanagement.HardwareInfo{EnterpriseSpecificId: esid},
		})

		err := svc.ProcessPubSubPush(context.Background(), "value", enrollmentMessage)
		require.NoError(t, err)

		require.NotNil(t, updatedHost)
		require.InDelta(t, 128.0, updatedHost.Host.GigsTotalDiskSpace, 0.1)
		require.InDelta(t, 35.0, updatedHost.Host.GigsDiskSpaceAvailable, 0.1)
		require.InDelta(t, 27.34, updatedHost.Host.PercentDiskSpaceAvailable, 0.1)
	})

	t.Run("uses only latest EXTERNAL_STORAGE_DETECTED event", func(t *testing.T) {
		createdHost = nil // Reset

		enrollmentMessage := createEnrollmentMessageWithMultipleExternalDetectedEvents(t, androidmanagement.Device{
			Name:                createAndroidDeviceId("multiple-external-test"),
			EnrollmentTokenData: `{"enroll_secret": "global"}`,
		})

		err := svc.ProcessPubSubPush(context.Background(), "value", enrollmentMessage)
		require.NoError(t, err)

		require.NotNil(t, createdHost)
		require.NotNil(t, createdHost.Host)

		// Should use only the latest EXTERNAL_STORAGE_DETECTED event (120GB)
		// Total: 1GB (internal) + 120GB (latest external) = 121GB
		require.Equal(t, 121.0, createdHost.Host.GigsTotalDiskSpace, "should use only latest EXTERNAL_STORAGE_DETECTED event")

		// Available: 96GB (from EXTERNAL_STORAGE_MEASURED)
		require.InDelta(t, 96.0, createdHost.Host.GigsDiskSpaceAvailable, 0.1, "should calculate available storage")

		// Percentage: 96/121 * 100 = 79.34%
		require.InDelta(t, 79.34, createdHost.Host.PercentDiskSpaceAvailable, 0.1, "should calculate percentage correctly")
	})
}

func createEnrollmentMessage(t *testing.T, deviceInfo androidmanagement.Device) *android.PubSubMessage {
	var esid string
	if deviceInfo.HardwareInfo != nil {
		esid = deviceInfo.HardwareInfo.EnterpriseSpecificId
	}
	deviceInfo.HardwareInfo = &androidmanagement.HardwareInfo{
		Brand:    "TestBrand",
		Model:    "TestModel",
		Hardware: "test-hardware",
	}
	// default to personally owned for tests if not specified
	if deviceInfo.Ownership == "" {
		deviceInfo.Ownership = DeviceOwnershipPersonallyOwned
	}
	if deviceInfo.Ownership == DeviceOwnershipCompanyOwned {
		deviceInfo.HardwareInfo.SerialNumber = "test-serial"
	}
	if deviceInfo.Ownership == DeviceOwnershipPersonallyOwned {
		if esid == "" {
			esid = strings.ToUpper(uuid.New().String())
		}
		deviceInfo.HardwareInfo.EnterpriseSpecificId = esid
		deviceInfo.HardwareInfo.SerialNumber = deviceInfo.HardwareInfo.EnterpriseSpecificId
	}
	deviceInfo.SoftwareInfo = &androidmanagement.SoftwareInfo{
		AndroidBuildNumber: "test-build",
		AndroidVersion:     "1",
	}
	deviceInfo.MemoryInfo = &androidmanagement.MemoryInfo{
		TotalRam:             int64(8 * 1024 * 1024 * 1024),  // 8GB RAM in bytes
		TotalInternalStorage: int64(64 * 1024 * 1024 * 1024), // 64GB system partition
	}

	deviceInfo.MemoryEvents = []*androidmanagement.MemoryEvent{
		{
			EventType:  "EXTERNAL_STORAGE_DETECTED",
			ByteCount:  int64(64 * 1024 * 1024 * 1024), // 64GB external/built-in storage total capacity
			CreateTime: "2024-01-15T09:00:00Z",
		},
		{
			EventType:  "INTERNAL_STORAGE_MEASURED",
			ByteCount:  int64(10 * 1024 * 1024 * 1024), // 10GB free in system partition
			CreateTime: "2024-01-15T10:00:00Z",
		},
		{
			EventType:  "EXTERNAL_STORAGE_MEASURED",
			ByteCount:  int64(25 * 1024 * 1024 * 1024), // 25GB free in external/built-in storage
			CreateTime: "2024-01-15T10:00:00Z",
		},
	}

	android_mock.RegisterDevice(deviceInfo)
	data, err := json.Marshal(deviceInfo)
	require.NoError(t, err)

	encodedData := base64.StdEncoding.EncodeToString(data)

	return &android.PubSubMessage{
		Attributes: map[string]string{
			"notificationType": string(android.PubSubEnrollment),
		},
		Data: encodedData,
	}
}

func createEnrollmentMessageWithoutMeasuredEvents(t *testing.T, deviceInfo androidmanagement.Device) *android.PubSubMessage {
	deviceInfo.HardwareInfo = &androidmanagement.HardwareInfo{
		EnterpriseSpecificId: strings.ToUpper(uuid.New().String()),
		Brand:                "TestBrand",
		Model:                "TestModel",
		SerialNumber:         "test-serial",
		Hardware:             "test-hardware",
	}
	deviceInfo.SoftwareInfo = &androidmanagement.SoftwareInfo{
		AndroidBuildNumber: "test-build",
		AndroidVersion:     "1",
	}
	deviceInfo.MemoryInfo = &androidmanagement.MemoryInfo{
		TotalRam:             int64(8 * 1024 * 1024 * 1024),  // 8GB RAM in bytes
		TotalInternalStorage: int64(64 * 1024 * 1024 * 1024), // 64GB system partition
	}

	// Only DETECTED events, not MEASURED events
	deviceInfo.MemoryEvents = []*androidmanagement.MemoryEvent{
		{
			EventType:  "EXTERNAL_STORAGE_DETECTED",
			ByteCount:  int64(64 * 1024 * 1024 * 1024), // 64GB external/built-in storage total capacity
			CreateTime: "2024-01-15T09:00:00Z",
		},
		// No INTERNAL_STORAGE_MEASURED or EXTERNAL_STORAGE_MEASURED events
	}

	android_mock.RegisterDevice(deviceInfo)
	data, err := json.Marshal(deviceInfo)
	require.NoError(t, err)

	encodedData := base64.StdEncoding.EncodeToString(data)

	return &android.PubSubMessage{
		Attributes: map[string]string{
			"notificationType": string(android.PubSubEnrollment),
		},
		Data: encodedData,
	}
}

// createEnrollmentMessageWithoutMemoryEvents builds the payload AMAPI sends on enrollment:
// memory info but no memory events, which only arrive on status reports.
func createEnrollmentMessageWithoutMemoryEvents(t *testing.T, deviceInfo androidmanagement.Device) *android.PubSubMessage {
	esid := strings.ToUpper(uuid.New().String())
	if deviceInfo.HardwareInfo != nil && deviceInfo.HardwareInfo.EnterpriseSpecificId != "" {
		esid = deviceInfo.HardwareInfo.EnterpriseSpecificId
	}
	deviceInfo.HardwareInfo = &androidmanagement.HardwareInfo{
		EnterpriseSpecificId: esid,
		Brand:                "TestBrand",
		Model:                "TestModel",
		SerialNumber:         "test-serial",
		Hardware:             "test-hardware",
	}
	deviceInfo.SoftwareInfo = &androidmanagement.SoftwareInfo{
		AndroidBuildNumber: "test-build",
		AndroidVersion:     "1",
	}
	deviceInfo.MemoryInfo = &androidmanagement.MemoryInfo{
		TotalRam:             int64(8 * 1024 * 1024 * 1024),
		TotalInternalStorage: int64(64 * 1024 * 1024 * 1024),
	}

	android_mock.RegisterDevice(deviceInfo)
	data, err := json.Marshal(deviceInfo)
	require.NoError(t, err)

	return &android.PubSubMessage{
		Attributes: map[string]string{
			"notificationType": string(android.PubSubEnrollment),
		},
		Data: base64.StdEncoding.EncodeToString(data),
	}
}

func createEnrollmentMessageWithMultipleExternalDetectedEvents(t *testing.T, deviceInfo androidmanagement.Device) *android.PubSubMessage {
	deviceInfo.HardwareInfo = &androidmanagement.HardwareInfo{
		EnterpriseSpecificId: strings.ToUpper(uuid.New().String()),
		Brand:                "Google",
		Model:                "Pixel 8a",
		SerialNumber:         "test-serial",
		Hardware:             "test-hardware",
	}
	deviceInfo.SoftwareInfo = &androidmanagement.SoftwareInfo{
		AndroidBuildNumber: "test-build",
		AndroidVersion:     "16",
	}
	deviceInfo.MemoryInfo = &androidmanagement.MemoryInfo{
		TotalRam:             int64(8 * 1024 * 1024 * 1024), // 8GB RAM in bytes
		TotalInternalStorage: int64(1 * 1024 * 1024 * 1024), // 1GB work profile partition (simulates PROFILE_OWNER)
	}

	// Simulate with multiple work profile EXTERNAL_STORAGE_DETECTED events
	deviceInfo.MemoryEvents = []*androidmanagement.MemoryEvent{
		{
			EventType:  "INTERNAL_STORAGE_MEASURED",
			CreateTime: "2024-01-15T09:00:00Z",
			// No byteCount for work profiles
		},
		{
			EventType:  "EXTERNAL_STORAGE_MEASURED",
			ByteCount:  int64(96 * 1024 * 1024 * 1024), // 96GB available
			CreateTime: "2024-01-15T09:00:01Z",
		},
		// Multiple EXTERNAL_STORAGE_DETECTED events (simulating the bug scenario)
		{
			EventType:  "EXTERNAL_STORAGE_DETECTED",
			ByteCount:  int64(110 * 1024 * 1024 * 1024), // 110GB (older event)
			CreateTime: "2024-01-15T09:00:02Z",
		},
		{
			EventType:  "EXTERNAL_STORAGE_DETECTED",
			ByteCount:  int64(110 * 1024 * 1024 * 1024), // 110GB
			CreateTime: "2024-01-15T09:05:00Z",
		},
		{
			EventType:  "EXTERNAL_STORAGE_DETECTED",
			ByteCount:  int64(110 * 1024 * 1024 * 1024), // 110GB
			CreateTime: "2024-01-15T09:10:00Z",
		},
		{
			EventType:  "EXTERNAL_STORAGE_DETECTED",
			ByteCount:  int64(120 * 1024 * 1024 * 1024), // 120GB (latest, different value)
			CreateTime: "2024-01-15T09:15:00Z",
		},
		{
			EventType:  "EXTERNAL_STORAGE_DETECTED",
			ByteCount:  int64(110 * 1024 * 1024 * 1024), // 110GB (older timestamp than above)
			CreateTime: "2024-01-15T09:14:00Z",
		},
	}

	android_mock.RegisterDevice(deviceInfo)
	data, err := json.Marshal(deviceInfo)
	require.NoError(t, err)

	encodedData := base64.StdEncoding.EncodeToString(data)

	return &android.PubSubMessage{
		Attributes: map[string]string{
			"notificationType": string(android.PubSubEnrollment),
		},
		Data: encodedData,
	}
}

func createStatusReportMessage(t *testing.T, deviceId, name, policyName string, policyVersion *int, nonComplianceDetails []*androidmanagement.NonComplianceDetail) android.PubSubMessage {
	return createStatusAppReportMessage(t, deviceId, name, policyName, policyVersion, nil, nonComplianceDetails)
}

func createStatusAppReportMessage(t *testing.T, deviceId, name, policyName string, policyVersion *int, appReports []*androidmanagement.ApplicationReport, nonComplianceDetails []*androidmanagement.NonComplianceDetail) android.PubSubMessage {
	device := androidmanagement.Device{
		Name:                 createAndroidDeviceId(name),
		ApplicationReports:   appReports,
		NonComplianceDetails: nonComplianceDetails,
		HardwareInfo: &androidmanagement.HardwareInfo{
			EnterpriseSpecificId: deviceId,
			Brand:                "TestBrand",
			Model:                "TestModel",
			SerialNumber:         "test-serial",
			Hardware:             "test-hardware",
		},
		SoftwareInfo: &androidmanagement.SoftwareInfo{
			AndroidBuildNumber: "test-build",
			AndroidVersion:     "1",
		},
		MemoryInfo: &androidmanagement.MemoryInfo{
			TotalRam:             int64(8 * 1024 * 1024 * 1024),  // 8GB RAM in bytes
			TotalInternalStorage: int64(64 * 1024 * 1024 * 1024), // 64GB system partition
		},
		AppliedPolicyName:    policyName,
		AppliedPolicyVersion: int64(*policyVersion),
		LastPolicySyncTime:   "2001-01-01T00:00:00Z",
	}

	android_mock.RegisterDevice(device)
	data, err := json.Marshal(device)
	require.NoError(t, err)

	encodedData := base64.StdEncoding.EncodeToString(data)

	return android.PubSubMessage{
		Attributes: map[string]string{
			"notificationType": string(android.PubSubStatusReport),
		},
		Data: encodedData,
	}
}

func createAndroidDeviceId(name string) string {
	return "enterprises/mock-enterprise-id/devices/" + name
}

func TestBuildNonComplianceErrorMessage(t *testing.T) {
	testCases := []struct {
		name                 string
		nonCompliance        []*androidmanagement.NonComplianceDetail
		expectedErrorMessage string
	}{
		{
			name:                 "nil non-compliance detail",
			nonCompliance:        nil,
			expectedErrorMessage: "Settings couldn't apply to a host for unknown reasons.",
		},
		{
			name:                 "no non-compliance detail",
			nonCompliance:        []*androidmanagement.NonComplianceDetail{},
			expectedErrorMessage: "Settings couldn't apply to a host for unknown reasons.",
		},
		{
			name: "single non-compliance detail",
			nonCompliance: []*androidmanagement.NonComplianceDetail{
				{
					SettingName:         "bluetoothDisabled",
					NonComplianceReason: "MANAGEMENT_MODE",
				},
			},
			expectedErrorMessage: "\"bluetoothDisabled\" setting couldn't apply to a host.\nReason: MANAGEMENT_MODE. Other settings are applied.",
		},
		{
			name: "two non-compliance details",
			nonCompliance: []*androidmanagement.NonComplianceDetail{
				{
					SettingName:         "bluetoothDisabled",
					NonComplianceReason: "MANAGEMENT_MODE",
				},
				{
					SettingName:         "cameraDisabled",
					NonComplianceReason: "API_LEVEL",
				},
			},
			expectedErrorMessage: "\"bluetoothDisabled\", and \"cameraDisabled\" settings couldn't apply to a host.\nReasons: MANAGEMENT_MODE, and API_LEVEL. Other settings are applied.",
		},
		{
			name: "three non-compliance details",
			nonCompliance: []*androidmanagement.NonComplianceDetail{
				{
					SettingName:         "bluetoothDisabled",
					NonComplianceReason: "MANAGEMENT_MODE",
				},
				{
					SettingName:         "cameraDisabled",
					NonComplianceReason: "API_LEVEL",
				},
				{
					SettingName:         "someCoolNewSetting",
					NonComplianceReason: "UNSUPPORTED",
				},
			},
			expectedErrorMessage: "\"bluetoothDisabled\", \"cameraDisabled\", and \"someCoolNewSetting\" settings couldn't apply to a host.\nReasons: MANAGEMENT_MODE, API_LEVEL, and UNSUPPORTED. Other settings are applied.",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			actualMessage := buildNonComplianceErrorMessage(tc.nonCompliance)
			require.Equal(t, tc.expectedErrorMessage, actualMessage)
		})
	}
}

// fakePendingInstalls stands in for host_vpp_software_installs: as in the datastore, an install
// marked verified or failed is no longer pending, and only a failed one can still be verified.
// pending and failedInstalls are the primary's rows; set the replica fields to have reads that
// don't require the primary see a lagging replica instead.
type fakePendingInstalls struct {
	pending, failedInstalls               map[string]*fleet.HostAndroidVPPSoftwareInstall
	replicaPending, replicaFailedInstalls map[string]*fleet.HostAndroidVPPSoftwareInstall
	verified, failed                      []string
	primaryFailedLookups                  int
}

func useFakePendingInstalls(t *testing.T, mockDS *AndroidMockDS, installs ...*fleet.HostAndroidVPPSoftwareInstall) *fakePendingInstalls {
	f := &fakePendingInstalls{
		pending:        make(map[string]*fleet.HostAndroidVPPSoftwareInstall, len(installs)),
		failedInstalls: make(map[string]*fleet.HostAndroidVPPSoftwareInstall),
	}
	for _, install := range installs {
		f.pending[install.CommandUUID] = install
	}
	mockDS.ListHostMDMAndroidVPPAppsPendingInstallWithVersionFunc = func(ctx context.Context, hostUUID string, version int64) ([]*fleet.HostAndroidVPPSoftwareInstall, error) {
		pending := f.pending
		if f.replicaPending != nil && !ctxdb.IsPrimaryRequired(ctx) {
			pending = f.replicaPending
		}
		var res []*fleet.HostAndroidVPPSoftwareInstall
		for _, install := range pending {
			if v, _ := strconv.ParseInt(install.AssociatedEventID, 10, 64); v <= version {
				res = append(res, install)
			}
		}
		return res, nil
	}
	mockDS.ListHostMDMAndroidVPPAppsLatestFailedInstallFunc = func(ctx context.Context, hostID uint) ([]*fleet.HostAndroidVPPSoftwareInstall, error) {
		if ctxdb.IsPrimaryRequired(ctx) {
			f.primaryFailedLookups++
		} else if f.replicaFailedInstalls != nil {
			return slices.Collect(maps.Values(f.replicaFailedInstalls)), nil
		}
		return slices.Collect(maps.Values(f.failedInstalls)), nil
	}
	t.Cleanup(func() {
		mockDS.ListHostMDMAndroidVPPAppsLatestFailedInstallFunc = func(ctx context.Context, hostID uint) ([]*fleet.HostAndroidVPPSoftwareInstall, error) {
			return nil, nil
		}
	})
	mockDS.BulkSetVPPInstallsAsVerifiedFunc = func(ctx context.Context, hostID uint, cmdUUIDs []string) error {
		for _, cmdUUID := range cmdUUIDs {
			delete(f.pending, cmdUUID)
			delete(f.failedInstalls, cmdUUID)
		}
		f.verified = append(f.verified, cmdUUIDs...)
		return nil
	}
	mockDS.BulkSetVPPInstallsAsFailedFunc = func(ctx context.Context, hostID uint, cmdUUIDs []string) error {
		for _, cmdUUID := range cmdUUIDs {
			if install, ok := f.pending[cmdUUID]; ok {
				f.failedInstalls[cmdUUID] = install
			}
			delete(f.pending, cmdUUID)
		}
		f.failed = append(f.failed, cmdUUIDs...)
		return nil
	}
	return f
}

func TestStatusReportAppInstallVerification(t *testing.T) {
	const installReapTimeout = 24 * time.Hour
	clk := clock.NewMockClock()
	svc, mockDS := createAndroidService(t, WithClock(clk), WithInstallReapTimeout(installReapTimeout))

	androidDevice := &fleet.AndroidHost{
		Host: &fleet.Host{
			UUID: uuid.NewString(),
		},
		Device: &android.Device{
			DeviceID: createAndroidDeviceId("test"),
		},
	}
	mockDS.AndroidHostLiteFunc = func(ctx context.Context, enterpriseSpecificID string) (*fleet.AndroidHost, error) {
		return androidDevice, nil
	}
	mockDS.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{
			MDM: fleet.MDM{
				AndroidEnabledAndConfigured: true,
			},
		}, nil
	}
	mockDS.UpdateAndroidHostFunc = func(ctx context.Context, host *fleet.AndroidHost, fromEnroll, companyOwned bool) error {
		return nil
	}
	mockDS.ScimUserByHostIDFunc = func(ctx context.Context, hostID uint) (*fleet.HostScimUser, error) {
		return nil, common_mysql.NotFound("scim user")
	}
	mockDS.ListHostDeviceMappingFunc = func(ctx context.Context, id uint) ([]*fleet.HostDeviceMapping, error) {
		return nil, nil
	}
	mockDS.GetMDMIdPAccountByHostUUIDFunc = func(ctx context.Context, hostUUID string) (*fleet.MDMIdPAccount, error) {
		return nil, common_mysql.NotFound("mdm idp account")
	}
	mockDS.ListHostMDMAndroidProfilesPendingOrFailedInstallWithVersionFunc = func(ctx context.Context, hostUUID string, version int64) ([]*fleet.MDMAndroidProfilePayload, error) {
		return nil, nil
	}
	mockDS.BulkUpsertMDMAndroidHostProfilesFunc = func(ctx context.Context, payload []*fleet.MDMAndroidProfilePayload) error {
		return nil
	}
	mockDS.BulkDeleteMDMAndroidHostProfilesFunc = func(ctx context.Context, hostUUID string, policyVersionID int64) error {
		return nil
	}
	mockDS.UpdateHostSoftwareFunc = func(ctx context.Context, hostID uint, software []fleet.Software, _ ...fleet.UpdateHostSoftwareOption) (*fleet.UpdateHostSoftwareDBResult, error) {
		return &fleet.UpdateHostSoftwareDBResult{}, nil
	}
	mockDS.GetAndroidPolicyRequestByUUIDFunc = func(ctx context.Context, id string) (*android.MDMAndroidPolicyRequest, error) {
		return nil, &notFoundError{}
	}
	mockDS.GetPastActivityDataForAndroidVPPAppInstallFunc = func(ctx context.Context, cmdUUID string, status fleet.SoftwareInstallerStatus) (*fleet.User, *fleet.ActivityInstalledAppStoreApp, error) {
		return nil, nil, nil
	}

	t.Run("no pending app install", func(t *testing.T) {
		t.Cleanup(func() {
			mockDS.ListHostMDMAndroidVPPAppsPendingInstallWithVersionFuncInvoked = false
			mockDS.BulkSetVPPInstallsAsVerifiedFuncInvoked = false
			mockDS.BulkSetVPPInstallsAsFailedFuncInvoked = false
		})

		policyVersion := new(1)

		mockDS.ListHostMDMAndroidVPPAppsPendingInstallWithVersionFunc = func(ctx context.Context, hostUUID string, version int64) ([]*fleet.HostAndroidVPPSoftwareInstall, error) {
			return nil, nil
		}
		mockDS.BulkSetVPPInstallsAsVerifiedFunc = func(ctx context.Context, hostID uint, cmdUUIDs []string) error {
			return nil
		}
		mockDS.BulkSetVPPInstallsAsFailedFunc = func(ctx context.Context, hostID uint, cmdUUIDs []string) error {
			return nil
		}

		enrollmentMessage := createStatusReportMessage(t, androidDevice.UUID, "test", createAndroidDeviceId("test"), policyVersion, nil)
		err := svc.ProcessPubSubPush(context.Background(), "value", &enrollmentMessage)
		require.NoError(t, err)

		require.True(t, mockDS.ListHostMDMAndroidVPPAppsPendingInstallWithVersionFuncInvoked)
		require.False(t, mockDS.BulkSetVPPInstallsAsVerifiedFuncInvoked)
		require.False(t, mockDS.BulkSetVPPInstallsAsFailedFuncInvoked)
	})

	t.Run("pending app but in a future version", func(t *testing.T) {
		t.Cleanup(func() {
			mockDS.ListHostMDMAndroidVPPAppsPendingInstallWithVersionFuncInvoked = false
			mockDS.BulkSetVPPInstallsAsVerifiedFuncInvoked = false
			mockDS.BulkSetVPPInstallsAsFailedFuncInvoked = false
		})

		pendingApp := &fleet.HostAndroidVPPSoftwareInstall{
			AdamID:            "com.example.app",
			CommandUUID:       "a",
			AssociatedEventID: "2", // future policy version
		}
		mockDS.ListHostMDMAndroidVPPAppsPendingInstallWithVersionFunc = func(ctx context.Context, hostUUID string, version int64) ([]*fleet.HostAndroidVPPSoftwareInstall, error) {
			appVersion, _ := strconv.Atoi(pendingApp.AssociatedEventID)
			if int64(appVersion) <= version {
				return []*fleet.HostAndroidVPPSoftwareInstall{pendingApp}, nil
			}
			return nil, nil
		}
		mockDS.BulkSetVPPInstallsAsVerifiedFunc = func(ctx context.Context, hostID uint, cmdUUIDs []string) error {
			return nil
		}
		mockDS.BulkSetVPPInstallsAsFailedFunc = func(ctx context.Context, hostID uint, cmdUUIDs []string) error {
			return nil
		}

		policyVersion := new(1)
		enrollmentMessage := createStatusReportMessage(t, androidDevice.UUID, "test", createAndroidDeviceId("test"), policyVersion, nil)
		err := svc.ProcessPubSubPush(context.Background(), "value", &enrollmentMessage)
		require.NoError(t, err)

		require.True(t, mockDS.ListHostMDMAndroidVPPAppsPendingInstallWithVersionFuncInvoked)
		require.False(t, mockDS.BulkSetVPPInstallsAsVerifiedFuncInvoked)
		require.False(t, mockDS.BulkSetVPPInstallsAsFailedFuncInvoked)
	})

	t.Run("pending app verified", func(t *testing.T) {
		t.Cleanup(func() {
			mockDS.ListHostMDMAndroidVPPAppsPendingInstallWithVersionFuncInvoked = false
			mockDS.BulkSetVPPInstallsAsVerifiedFuncInvoked = false
			mockDS.BulkSetVPPInstallsAsFailedFuncInvoked = false
		})

		pendingApp := &fleet.HostAndroidVPPSoftwareInstall{
			AdamID:            "com.example.app",
			CommandUUID:       "a",
			AssociatedEventID: "2",
		}
		mockDS.ListHostMDMAndroidVPPAppsPendingInstallWithVersionFunc = func(ctx context.Context, hostUUID string, version int64) ([]*fleet.HostAndroidVPPSoftwareInstall, error) {
			appVersion, _ := strconv.Atoi(pendingApp.AssociatedEventID)
			if int64(appVersion) <= version {
				return []*fleet.HostAndroidVPPSoftwareInstall{pendingApp}, nil
			}
			return nil, nil
		}
		mockDS.BulkSetVPPInstallsAsVerifiedFunc = func(ctx context.Context, hostID uint, cmdUUIDs []string) error {
			require.Equal(t, []string{pendingApp.CommandUUID}, cmdUUIDs)
			return nil
		}
		mockDS.BulkSetVPPInstallsAsFailedFunc = func(ctx context.Context, hostID uint, cmdUUIDs []string) error {
			require.Empty(t, cmdUUIDs)
			return nil
		}

		policyVersion := new(2)
		enrollmentMessage := createStatusAppReportMessage(t, androidDevice.UUID, "test", createAndroidDeviceId("test"), policyVersion, []*androidmanagement.ApplicationReport{
			{PackageName: pendingApp.AdamID, State: "INSTALLED"},
		}, nil)
		err := svc.ProcessPubSubPush(context.Background(), "value", &enrollmentMessage)
		require.NoError(t, err)

		require.True(t, mockDS.ListHostMDMAndroidVPPAppsPendingInstallWithVersionFuncInvoked)
		require.True(t, mockDS.BulkSetVPPInstallsAsVerifiedFuncInvoked)
		require.True(t, mockDS.BulkSetVPPInstallsAsFailedFuncInvoked)
	})

	t.Run("pending app verified with unrelated non-compliance event", func(t *testing.T) {
		t.Cleanup(func() {
			mockDS.ListHostMDMAndroidVPPAppsPendingInstallWithVersionFuncInvoked = false
			mockDS.BulkSetVPPInstallsAsVerifiedFuncInvoked = false
			mockDS.BulkSetVPPInstallsAsFailedFuncInvoked = false
		})

		pendingApp := &fleet.HostAndroidVPPSoftwareInstall{
			AdamID:            "com.example.app",
			CommandUUID:       "a",
			AssociatedEventID: "2",
		}
		mockDS.ListHostMDMAndroidVPPAppsPendingInstallWithVersionFunc = func(ctx context.Context, hostUUID string, version int64) ([]*fleet.HostAndroidVPPSoftwareInstall, error) {
			appVersion, _ := strconv.Atoi(pendingApp.AssociatedEventID)
			if int64(appVersion) <= version {
				return []*fleet.HostAndroidVPPSoftwareInstall{pendingApp}, nil
			}
			return nil, nil
		}
		mockDS.BulkSetVPPInstallsAsVerifiedFunc = func(ctx context.Context, hostID uint, cmdUUIDs []string) error {
			require.Equal(t, []string{pendingApp.CommandUUID}, cmdUUIDs)
			return nil
		}
		mockDS.BulkSetVPPInstallsAsFailedFunc = func(ctx context.Context, hostID uint, cmdUUIDs []string) error {
			require.Empty(t, cmdUUIDs)
			return nil
		}

		policyVersion := new(2)
		enrollmentMessage := createStatusAppReportMessage(t, androidDevice.UUID, "test", createAndroidDeviceId("test"), policyVersion, []*androidmanagement.ApplicationReport{
			{PackageName: pendingApp.AdamID, State: "INSTALLED"},
		}, []*androidmanagement.NonComplianceDetail{
			{SettingName: "DefaultPermissionPolicy", NonComplianceReason: "INVALID_VALUE"},
		})
		err := svc.ProcessPubSubPush(context.Background(), "value", &enrollmentMessage)
		require.NoError(t, err)

		require.True(t, mockDS.ListHostMDMAndroidVPPAppsPendingInstallWithVersionFuncInvoked)
		require.True(t, mockDS.BulkSetVPPInstallsAsVerifiedFuncInvoked)
		require.True(t, mockDS.BulkSetVPPInstallsAsFailedFuncInvoked)
	})

	t.Run("pending app failed with non-compliance", func(t *testing.T) {
		t.Cleanup(func() {
			mockDS.ListHostMDMAndroidVPPAppsPendingInstallWithVersionFuncInvoked = false
			mockDS.BulkSetVPPInstallsAsVerifiedFuncInvoked = false
			mockDS.BulkSetVPPInstallsAsFailedFuncInvoked = false
		})

		pendingApp := &fleet.HostAndroidVPPSoftwareInstall{
			AdamID:            "com.example.app",
			CommandUUID:       "a",
			AssociatedEventID: "2",
		}
		mockDS.ListHostMDMAndroidVPPAppsPendingInstallWithVersionFunc = func(ctx context.Context, hostUUID string, version int64) ([]*fleet.HostAndroidVPPSoftwareInstall, error) {
			appVersion, _ := strconv.Atoi(pendingApp.AssociatedEventID)
			if int64(appVersion) <= version {
				return []*fleet.HostAndroidVPPSoftwareInstall{pendingApp}, nil
			}
			return nil, nil
		}
		mockDS.BulkSetVPPInstallsAsVerifiedFunc = func(ctx context.Context, hostID uint, cmdUUIDs []string) error {
			require.Empty(t, cmdUUIDs)
			return nil
		}
		mockDS.BulkSetVPPInstallsAsFailedFunc = func(ctx context.Context, hostID uint, cmdUUIDs []string) error {
			require.Equal(t, []string{pendingApp.CommandUUID}, cmdUUIDs)
			return nil
		}

		policyVersion := new(2)
		enrollmentMessage := createStatusAppReportMessage(t, androidDevice.UUID, "test", createAndroidDeviceId("test"), policyVersion, []*androidmanagement.ApplicationReport{
			{PackageName: pendingApp.AdamID, State: "APPLICATION_STATE_UNSPECIFIED"},
		}, []*androidmanagement.NonComplianceDetail{
			{PackageName: pendingApp.AdamID, NonComplianceReason: "APP_NOT_INSTALLED", InstallationFailureReason: "NOT_FOUND"},
		})
		err := svc.ProcessPubSubPush(context.Background(), "value", &enrollmentMessage)
		require.NoError(t, err)

		require.True(t, mockDS.ListHostMDMAndroidVPPAppsPendingInstallWithVersionFuncInvoked)
		require.True(t, mockDS.BulkSetVPPInstallsAsVerifiedFuncInvoked)
		require.True(t, mockDS.BulkSetVPPInstallsAsFailedFuncInvoked)
	})

	t.Run("pending app in progress", func(t *testing.T) {
		t.Cleanup(func() {
			mockDS.ListHostMDMAndroidVPPAppsPendingInstallWithVersionFuncInvoked = false
			mockDS.BulkSetVPPInstallsAsVerifiedFuncInvoked = false
			mockDS.BulkSetVPPInstallsAsFailedFuncInvoked = false
		})

		pendingApp := &fleet.HostAndroidVPPSoftwareInstall{
			AdamID:            "com.example.app",
			CommandUUID:       "a",
			AssociatedEventID: "2",
		}
		mockDS.ListHostMDMAndroidVPPAppsPendingInstallWithVersionFunc = func(ctx context.Context, hostUUID string, version int64) ([]*fleet.HostAndroidVPPSoftwareInstall, error) {
			appVersion, _ := strconv.Atoi(pendingApp.AssociatedEventID)
			if int64(appVersion) <= version {
				return []*fleet.HostAndroidVPPSoftwareInstall{pendingApp}, nil
			}
			return nil, nil
		}
		mockDS.BulkSetVPPInstallsAsVerifiedFunc = func(ctx context.Context, hostID uint, cmdUUIDs []string) error {
			require.Empty(t, cmdUUIDs)
			return nil
		}
		mockDS.BulkSetVPPInstallsAsFailedFunc = func(ctx context.Context, hostID uint, cmdUUIDs []string) error {
			require.Empty(t, cmdUUIDs)
			return nil
		}

		policyVersion := new(2)
		enrollmentMessage := createStatusAppReportMessage(t, androidDevice.UUID, "test", createAndroidDeviceId("test"), policyVersion, nil, []*androidmanagement.NonComplianceDetail{
			{PackageName: pendingApp.AdamID, NonComplianceReason: "PENDING", InstallationFailureReason: "IN_PROGRESS"},
		})
		err := svc.ProcessPubSubPush(context.Background(), "value", &enrollmentMessage)
		require.NoError(t, err)

		require.True(t, mockDS.ListHostMDMAndroidVPPAppsPendingInstallWithVersionFuncInvoked)
		require.True(t, mockDS.BulkSetVPPInstallsAsVerifiedFuncInvoked)
		require.True(t, mockDS.BulkSetVPPInstallsAsFailedFuncInvoked)
	})

	pushStatusReport := func(t *testing.T, apps []*androidmanagement.ApplicationReport, nonCompliance []*androidmanagement.NonComplianceDetail) {
		statusReport := createStatusAppReportMessage(t, androidDevice.UUID, "test", createAndroidDeviceId("test"), new(2), apps, nonCompliance)
		require.NoError(t, svc.ProcessPubSubPush(t.Context(), "value", &statusReport))
	}

	t.Run("pending app not reported at all stays pending until a later report", func(t *testing.T) {
		createdAt := clk.Now()
		installs := useFakePendingInstalls(t, mockDS, &fleet.HostAndroidVPPSoftwareInstall{
			AdamID: "com.example.app", CommandUUID: "a", AssociatedEventID: "2", CreatedAt: &createdAt,
		})

		// The device applied the policy but says nothing about the app, neither an
		// application report nor a non-compliance report.
		pushStatusReport(t, nil, nil)
		require.Empty(t, installs.failed)
		require.Contains(t, installs.pending, "a")

		// A later report saying the app is installed must still be able to verify it.
		pushStatusReport(t, []*androidmanagement.ApplicationReport{{PackageName: "com.example.app", State: "INSTALLED"}}, nil)
		require.Equal(t, []string{"a"}, installs.verified)
		require.Empty(t, installs.failed)
	})

	t.Run("pending app not reported fails once older than the install reap timeout", func(t *testing.T) {
		now := clk.Now()
		young, old := now.Add(-installReapTimeout+time.Hour), now.Add(-installReapTimeout-time.Hour)
		installs := useFakePendingInstalls(t, mockDS,
			&fleet.HostAndroidVPPSoftwareInstall{AdamID: "com.example.young", CommandUUID: "young", AssociatedEventID: "2", CreatedAt: &young},
			&fleet.HostAndroidVPPSoftwareInstall{AdamID: "com.example.old", CommandUUID: "old", AssociatedEventID: "2", CreatedAt: &old},
			&fleet.HostAndroidVPPSoftwareInstall{AdamID: "com.example.old.installed", CommandUUID: "old-installed", AssociatedEventID: "2", CreatedAt: &old},
			&fleet.HostAndroidVPPSoftwareInstall{AdamID: "com.example.old.inprogress", CommandUUID: "old-inprogress", AssociatedEventID: "2", CreatedAt: &old},
			&fleet.HostAndroidVPPSoftwareInstall{AdamID: "com.example.noage", CommandUUID: "no-age", AssociatedEventID: "2"},
		)
		var failedActivities []string
		mockDS.GetPastActivityDataForAndroidVPPAppInstallFunc = func(ctx context.Context, cmdUUID string, status fleet.SoftwareInstallerStatus) (*fleet.User, *fleet.ActivityInstalledAppStoreApp, error) {
			if status == fleet.SoftwareInstallFailed {
				failedActivities = append(failedActivities, cmdUUID)
			}
			return nil, nil, nil
		}
		t.Cleanup(func() {
			mockDS.GetPastActivityDataForAndroidVPPAppInstallFunc = func(ctx context.Context, cmdUUID string, status fleet.SoftwareInstallerStatus) (*fleet.User, *fleet.ActivityInstalledAppStoreApp, error) {
				return nil, nil, nil
			}
		})

		// Only the old install missing from both reports fails: a report of any kind still wins,
		// and an install whose age is unknown keeps waiting.
		pushStatusReport(t,
			[]*androidmanagement.ApplicationReport{{PackageName: "com.example.old.installed", State: "INSTALLED"}},
			[]*androidmanagement.NonComplianceDetail{{PackageName: "com.example.old.inprogress", NonComplianceReason: "PENDING", InstallationFailureReason: "IN_PROGRESS"}},
		)
		require.Equal(t, []string{"old-installed"}, installs.verified)
		require.Equal(t, []string{"old"}, installs.failed)
		require.Equal(t, []string{"old"}, failedActivities)
		require.ElementsMatch(t, []string{"young", "old-inprogress", "no-age"}, slices.Collect(maps.Keys(installs.pending)))

		// The young install fails on the first report after it too passes the timeout.
		clk.AddTime(2 * time.Hour)
		pushStatusReport(t, nil, []*androidmanagement.NonComplianceDetail{
			{PackageName: "com.example.old.inprogress", NonComplianceReason: "PENDING", InstallationFailureReason: "IN_PROGRESS"},
		})
		require.Equal(t, []string{"old", "young"}, installs.failed)
		require.ElementsMatch(t, []string{"old-inprogress", "no-age"}, slices.Collect(maps.Keys(installs.pending)))
	})

	t.Run("install reap timeout of zero keeps an unreported app pending", func(t *testing.T) {
		svc.(*Service).installReapTimeout = 0
		t.Cleanup(func() { svc.(*Service).installReapTimeout = installReapTimeout })

		old := clk.Now().Add(-10 * installReapTimeout)
		installs := useFakePendingInstalls(t, mockDS, &fleet.HostAndroidVPPSoftwareInstall{
			AdamID: "com.example.app", CommandUUID: "a", AssociatedEventID: "2", CreatedAt: &old,
		})

		pushStatusReport(t, nil, nil)
		require.Empty(t, installs.failed)
		require.Contains(t, installs.pending, "a")
	})

	t.Run("failed installs lookup error still verifies pending installs", func(t *testing.T) {
		createdAt := clk.Now()
		installs := useFakePendingInstalls(t, mockDS, &fleet.HostAndroidVPPSoftwareInstall{
			AdamID: "com.example.app", CommandUUID: "a", AssociatedEventID: "2", CreatedAt: &createdAt,
		})
		mockDS.ListHostMDMAndroidVPPAppsLatestFailedInstallFunc = func(ctx context.Context, hostID uint) ([]*fleet.HostAndroidVPPSoftwareInstall, error) {
			return nil, errors.New("lookup failed")
		}

		pushStatusReport(t, []*androidmanagement.ApplicationReport{{PackageName: "com.example.app", State: "INSTALLED"}}, nil)
		require.True(t, mockDS.ListHostMDMAndroidVPPAppsLatestFailedInstallFuncInvoked)
		require.Equal(t, []string{"a"}, installs.verified)
	})

	t.Run("failed app is verified once a later report has it installed", func(t *testing.T) {
		old := clk.Now().Add(-installReapTimeout - time.Hour)
		installs := useFakePendingInstalls(t, mockDS,
			&fleet.HostAndroidVPPSoftwareInstall{AdamID: "com.example.timedout", CommandUUID: "timed-out", AssociatedEventID: "2", CreatedAt: &old},
			&fleet.HostAndroidVPPSoftwareInstall{AdamID: "com.example.rejected", CommandUUID: "rejected", AssociatedEventID: "2", CreatedAt: &old},
		)
		activities := map[fleet.SoftwareInstallerStatus][]string{}
		mockDS.GetPastActivityDataForAndroidVPPAppInstallFunc = func(ctx context.Context, cmdUUID string, status fleet.SoftwareInstallerStatus) (*fleet.User, *fleet.ActivityInstalledAppStoreApp, error) {
			activities[status] = append(activities[status], cmdUUID)
			return nil, nil, nil
		}
		t.Cleanup(func() {
			mockDS.GetPastActivityDataForAndroidVPPAppInstallFunc = func(ctx context.Context, cmdUUID string, status fleet.SoftwareInstallerStatus) (*fleet.User, *fleet.ActivityInstalledAppStoreApp, error) {
				return nil, nil, nil
			}
		})
		notApproved := []*androidmanagement.NonComplianceDetail{
			{PackageName: "com.example.rejected", NonComplianceReason: "APP_NOT_INSTALLED", InstallationFailureReason: "NOT_APPROVED"},
		}

		pushStatusReport(t, nil, notApproved)
		require.ElementsMatch(t, []string{"timed-out", "rejected"}, installs.failed)
		require.Empty(t, installs.verified)

		// Not reported as installed, so both stay failed and neither is failed again. With no
		// app installed in the report there is nothing to override, so failures aren't read.
		mockDS.ListHostMDMAndroidVPPAppsLatestFailedInstallFuncInvoked = false
		pushStatusReport(t, []*androidmanagement.ApplicationReport{{PackageName: "com.example.timedout", State: "REMOVED"}}, notApproved)
		require.False(t, mockDS.ListHostMDMAndroidVPPAppsLatestFailedInstallFuncInvoked)
		require.Len(t, installs.failed, 2)
		require.Empty(t, installs.verified)

		pushStatusReport(t, []*androidmanagement.ApplicationReport{{PackageName: "com.example.timedout", State: "INSTALLED"}}, notApproved)
		require.True(t, mockDS.ListHostMDMAndroidVPPAppsLatestFailedInstallFuncInvoked)
		require.Equal(t, 1, installs.primaryFailedLookups, "a failure is only overridden once the primary confirms it")
		require.Equal(t, []string{"timed-out"}, installs.verified)

		// A failure from an explicit non-compliance report is overridden the same way.
		pushStatusReport(t, []*androidmanagement.ApplicationReport{
			{PackageName: "com.example.timedout", State: "INSTALLED"},
			{PackageName: "com.example.rejected", State: "INSTALLED"},
		}, nil)
		require.Equal(t, []string{"timed-out", "rejected"}, installs.verified)
		require.Empty(t, installs.failedInstalls)
		require.ElementsMatch(t, []string{"timed-out", "rejected"}, activities[fleet.SoftwareInstallFailed])
		require.Equal(t, []string{"timed-out", "rejected"}, activities[fleet.SoftwareInstalled])
	})

	recordInstalledActivities := func(t *testing.T) *[]string {
		var installed []string
		mockDS.GetPastActivityDataForAndroidVPPAppInstallFunc = func(ctx context.Context, cmdUUID string, status fleet.SoftwareInstallerStatus) (*fleet.User, *fleet.ActivityInstalledAppStoreApp, error) {
			if status == fleet.SoftwareInstalled {
				installed = append(installed, cmdUUID)
			}
			return nil, nil, nil
		}
		t.Cleanup(func() {
			mockDS.GetPastActivityDataForAndroidVPPAppInstallFunc = func(ctx context.Context, cmdUUID string, status fleet.SoftwareInstallerStatus) (*fleet.User, *fleet.ActivityInstalledAppStoreApp, error) {
				return nil, nil, nil
			}
		})
		return &installed
	}
	failInstall := func(t *testing.T, installs *fakePendingInstalls, packageName string) {
		pushStatusReport(t, nil, []*androidmanagement.NonComplianceDetail{
			{PackageName: packageName, NonComplianceReason: "APP_NOT_INSTALLED", InstallationFailureReason: "NOT_APPROVED"},
		})
		require.NotEmpty(t, installs.failedInstalls)
	}
	reportInstalled := func(t *testing.T, packageName string) {
		pushStatusReport(t, []*androidmanagement.ApplicationReport{{PackageName: packageName, State: "INSTALLED"}}, nil)
	}

	t.Run("an install the replica still lists as pending is verified once", func(t *testing.T) {
		createdAt := clk.Now()
		install := &fleet.HostAndroidVPPSoftwareInstall{AdamID: "com.example.lagging", CommandUUID: "lagging", AssociatedEventID: "2", CreatedAt: &createdAt}
		installs := useFakePendingInstalls(t, mockDS, install)
		installed := recordInstalledActivities(t)
		failInstall(t, installs, install.AdamID)

		// The replica hasn't seen the failure, so the install is both pending there and
		// failed on the primary.
		installs.replicaPending = map[string]*fleet.HostAndroidVPPSoftwareInstall{install.CommandUUID: install}
		reportInstalled(t, install.AdamID)
		require.Equal(t, []string{"lagging"}, installs.verified)
		require.Equal(t, []string{"lagging"}, *installed)
	})

	t.Run("a failure the replica still lists after a report verified it isn't verified again", func(t *testing.T) {
		createdAt := clk.Now()
		install := &fleet.HostAndroidVPPSoftwareInstall{AdamID: "com.example.verified", CommandUUID: "verified", AssociatedEventID: "2", CreatedAt: &createdAt}
		installs := useFakePendingInstalls(t, mockDS, install)
		installed := recordInstalledActivities(t)
		failInstall(t, installs, install.AdamID)
		reportInstalled(t, install.AdamID)
		require.Equal(t, []string{"verified"}, installs.verified)

		installs.replicaFailedInstalls = map[string]*fleet.HostAndroidVPPSoftwareInstall{install.CommandUUID: install}
		reportInstalled(t, install.AdamID)
		require.Equal(t, []string{"verified"}, installs.verified)
		require.Equal(t, []string{"verified"}, *installed)
	})

	t.Run("a failure the replica hasn't seen yet is recovered by a later report", func(t *testing.T) {
		createdAt := clk.Now()
		install := &fleet.HostAndroidVPPSoftwareInstall{AdamID: "com.example.unseen", CommandUUID: "unseen", AssociatedEventID: "2", CreatedAt: &createdAt}
		installs := useFakePendingInstalls(t, mockDS, install)
		failInstall(t, installs, install.AdamID)

		// No candidate on the replica, so the primary isn't read.
		installs.replicaFailedInstalls = map[string]*fleet.HostAndroidVPPSoftwareInstall{}
		reportInstalled(t, install.AdamID)
		require.Empty(t, installs.verified)
		require.Zero(t, installs.primaryFailedLookups)

		installs.replicaFailedInstalls = nil
		reportInstalled(t, install.AdamID)
		require.Equal(t, []string{"unseen"}, installs.verified)
	})

	t.Run("multiple apps in various states", func(t *testing.T) {
		t.Cleanup(func() {
			mockDS.ListHostMDMAndroidVPPAppsPendingInstallWithVersionFuncInvoked = false
			mockDS.BulkSetVPPInstallsAsVerifiedFuncInvoked = false
			mockDS.BulkSetVPPInstallsAsFailedFuncInvoked = false
			mockDS.GetPastActivityDataForAndroidVPPAppInstallFuncInvoked = false
		})

		// 4 apps installed in the same policy, so same version,
		// and 1 more in a future policy (not possible for setup experience, but
		// tests the logic)
		pendingApps := []*fleet.HostAndroidVPPSoftwareInstall{
			{
				AdamID:            "com.example.app1",
				CommandUUID:       "a",
				AssociatedEventID: "2",
			},
			{
				AdamID:            "com.example.app2",
				CommandUUID:       "b",
				AssociatedEventID: "2",
			},
			{
				AdamID:            "com.example.app3",
				CommandUUID:       "c",
				AssociatedEventID: "2",
			},
			{
				AdamID:            "com.example.app4",
				CommandUUID:       "d",
				AssociatedEventID: "2",
			},
			{
				AdamID:            "com.example.app5",
				CommandUUID:       "e",
				AssociatedEventID: "3",
			},
		}
		mockDS.ListHostMDMAndroidVPPAppsPendingInstallWithVersionFunc = func(ctx context.Context, hostUUID string, version int64) ([]*fleet.HostAndroidVPPSoftwareInstall, error) {
			switch version {
			case 0, 1:
				return nil, nil
			case 2:
				return pendingApps[:4], nil
			default:
				return pendingApps, nil
			}
		}
		commandsToStatus := map[string]fleet.SoftwareInstallerStatus{
			"a": fleet.SoftwareInstalled,
			"b": fleet.SoftwareInstalled,
			"d": fleet.SoftwareInstallFailed,
		}
		mockDS.BulkSetVPPInstallsAsVerifiedFunc = func(ctx context.Context, hostID uint, cmdUUIDs []string) error {
			require.ElementsMatch(t, []string{"a", "b"}, cmdUUIDs)
			return nil
		}
		mockDS.BulkSetVPPInstallsAsFailedFunc = func(ctx context.Context, hostID uint, cmdUUIDs []string) error {
			require.ElementsMatch(t, []string{"d"}, cmdUUIDs)
			return nil
		}
		mockDS.GetPastActivityDataForAndroidVPPAppInstallFunc = func(ctx context.Context, cmdUUID string, status fleet.SoftwareInstallerStatus) (*fleet.User, *fleet.ActivityInstalledAppStoreApp, error) {
			want, ok := commandsToStatus[cmdUUID]
			require.True(t, ok, "unexpected command UUID: %s", cmdUUID)
			require.Equal(t, want, status)
			return &fleet.User{}, &fleet.ActivityInstalledAppStoreApp{CommandUUID: cmdUUID, Status: string(status)}, nil
		}

		policyVersion := new(2)
		// app1 and app2 verified, app3 not reported at all so still pending, app4 failed with compliance report
		enrollmentMessage := createStatusAppReportMessage(t, androidDevice.UUID, "test", createAndroidDeviceId("test"), policyVersion, []*androidmanagement.ApplicationReport{
			{PackageName: pendingApps[0].AdamID, State: "INSTALLED"},
			{PackageName: pendingApps[1].AdamID, State: "INSTALLED"},
		}, []*androidmanagement.NonComplianceDetail{
			{PackageName: pendingApps[3].AdamID, NonComplianceReason: "APP_NOT_INSTALLED", InstallationFailureReason: "NOT_APPROVED"},
		})
		err := svc.ProcessPubSubPush(context.Background(), "value", &enrollmentMessage)
		require.NoError(t, err)

		require.True(t, mockDS.ListHostMDMAndroidVPPAppsPendingInstallWithVersionFuncInvoked)
		require.True(t, mockDS.BulkSetVPPInstallsAsVerifiedFuncInvoked)
		require.True(t, mockDS.BulkSetVPPInstallsAsFailedFuncInvoked)
		require.True(t, mockDS.GetPastActivityDataForAndroidVPPAppInstallFuncInvoked)
	})
}

// Status report arrives for an Android host that was deleted from Fleet: the
// handler must re-enroll the host and then read it back from primary (issue #42494).
func TestPubSubStatusReportHostDeletedFromFleet(t *testing.T) {
	svc, mockDS := createAndroidService(t)

	mockDS.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{MDM: fleet.MDM{AndroidEnabledAndConfigured: true}}, nil
	}

	// AndroidHostLite returns not-found initially (host was deleted from Fleet) and
	// returns the created host only after enrollHost has run.
	var createdHost *fleet.AndroidHost
	mockDS.AndroidHostLiteFunc = func(ctx context.Context, enterpriseSpecificID string) (*fleet.AndroidHost, error) {
		if createdHost != nil && ctxdb.IsPrimaryRequired(ctx) {
			return createdHost, nil
		}
		return nil, common_mysql.NotFound("android host lite mock")
	}
	mockDS.VerifyEnrollSecretFunc = func(ctx context.Context, secret string) (*fleet.EnrollSecret, error) {
		return &fleet.EnrollSecret{Secret: "global"}, nil
	}
	mockDS.NewAndroidHostFunc = func(ctx context.Context, host *fleet.AndroidHost, companyOwned bool) (*fleet.AndroidHost, error) {
		createdHost = host
		return host, nil
	}
	mockDS.UpdateAndroidHostFunc = func(ctx context.Context, host *fleet.AndroidHost, fromEnroll, companyOwned bool) error {
		return nil
	}
	mockDS.ScimUserByHostIDFunc = func(ctx context.Context, hostID uint) (*fleet.HostScimUser, error) {
		return nil, common_mysql.NotFound("scim user")
	}
	mockDS.ListHostDeviceMappingFunc = func(ctx context.Context, id uint) ([]*fleet.HostDeviceMapping, error) {
		return nil, nil
	}
	mockDS.GetMDMIdPAccountByHostUUIDFunc = func(ctx context.Context, hostUUID string) (*fleet.MDMIdPAccount, error) {
		return nil, common_mysql.NotFound("mdm idp account")
	}

	// Minimal device: no AppliedPolicyName / ApplicationReports, so the status report
	// handler stays on the simple path (skips policy + software verification).
	// EnrollmentTokenData is present because production AMAPI payloads include it;
	// without it, enrollHost would fail to unmarshal and never exercise the fix.
	device := androidmanagement.Device{
		Name:                createAndroidDeviceId("deleted-from-fleet"),
		EnrollmentTokenData: `{"enroll_secret": "global"}`,
		HardwareInfo: &androidmanagement.HardwareInfo{
			EnterpriseSpecificId: strings.ToUpper(uuid.New().String()),
			Brand:                "TestBrand",
			Model:                "TestModel",
			SerialNumber:         "test-serial",
			Hardware:             "test-hardware",
		},
		SoftwareInfo: &androidmanagement.SoftwareInfo{AndroidBuildNumber: "test-build", AndroidVersion: "1"},
		MemoryInfo: &androidmanagement.MemoryInfo{
			TotalRam:             int64(8 * 1024 * 1024 * 1024),
			TotalInternalStorage: int64(64 * 1024 * 1024 * 1024),
		},
	}
	android_mock.RegisterDevice(device)
	data, err := json.Marshal(device)
	require.NoError(t, err)
	statusReport := &android.PubSubMessage{
		Attributes: map[string]string{"notificationType": string(android.PubSubStatusReport)},
		Data:       base64.StdEncoding.EncodeToString(data),
	}

	err = svc.ProcessPubSubPush(context.Background(), "value", statusReport)
	require.NoError(t, err)
	require.True(t, mockDS.NewAndroidHostFuncInvoked, "re-enrollment should create the host")
	require.True(t, mockDS.UpdateAndroidHostFuncInvoked, "status report update should run against the re-enrolled host")
}

func TestPubSubStatusReport_DoesNotPanicWhenHardwareInfoMissing(t *testing.T) {
	svc, mockDS := createAndroidService(t)

	mockDS.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{MDM: fleet.MDM{AndroidEnabledAndConfigured: true}}, nil
	}

	deviceJSON := `{"name":"enterprises/E1/devices/abc123","appliedState":"ACTIVE"}`
	msg := &android.PubSubMessage{
		Attributes: map[string]string{"notificationType": string(android.PubSubStatusReport)},
		Data:       base64.StdEncoding.EncodeToString([]byte(deviceJSON)),
	}

	require.NotPanics(t, func() {
		err := svc.ProcessPubSubPush(t.Context(), "value", msg)
		require.Error(t, err)
		require.Contains(t, err.Error(), "missing hardware info")
	})
}

func TestPubSubCommand(t *testing.T) {
	const validToken = "value"
	makeMessage := func(t *testing.T, op androidmanagement.Operation) *android.PubSubMessage {
		android_mock.RegisterOperation(op)
		body, err := json.Marshal(op)
		require.NoError(t, err)
		return &android.PubSubMessage{
			Attributes: map[string]string{"notificationType": string(android.PubSubCommand)},
			Data:       base64.StdEncoding.EncodeToString(body),
		}
	}

	// newSvc builds the per-subtest fixture: a service whose mock datastore reports Android MDM as enabled. Subtests override
	// individual *Func fields on mockDS to shape the specific branch they're exercising.
	newSvc := func(t *testing.T) (android.Service, *AndroidMockDS) {
		svc, mockDS := createAndroidService(t)
		mockDS.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
			return &fleet.AppConfig{MDM: fleet.MDM{AndroidEnabledAndConfigured: true}}, nil
		}
		return svc, mockDS
	}
	// commandNotFound shapes the "unknown operation" branches: the datastore lookup by operation_name returns NotFound, simulating
	// either a race (row not yet committed) or an orphan (device deleted from Fleet).
	commandNotFound := func(mockDS *AndroidMockDS) {
		mockDS.GetMDMAndroidCommandByOperationNameFunc = func(ctx context.Context, opName string) (*android.MDMAndroidCommand, error) {
			return nil, common_mysql.NotFound("MDMAndroidCommand").WithName(opName)
		}
	}

	t.Run("pending -> acknowledged on op with no error", func(t *testing.T) {
		svc, mockDS := newSvc(t)

		stored := &android.MDMAndroidCommand{
			CommandUUID:   "cmd-uuid-ack",
			HostUUID:      "host-uuid",
			OperationName: "enterprises/E/devices/D/operations/ack-1",
			CommandType:   string(android.MDMAndroidCommandTypeLock),
			Status:        string(android.MDMAndroidCommandStatusPending),
		}
		mockDS.GetMDMAndroidCommandByOperationNameFunc = func(ctx context.Context, opName string) (*android.MDMAndroidCommand, error) {
			require.Equal(t, stored.OperationName, opName)
			return stored, nil
		}
		var capturedStatus string
		var capturedErrCode, capturedErrMsg, capturedRawResult *string
		mockDS.UpdateMDMAndroidCommandStatusFunc = func(ctx context.Context, commandUUID, status string, errorCode, errorMessage, rawResult *string) error {
			require.Equal(t, stored.CommandUUID, commandUUID)
			capturedStatus = status
			capturedErrCode = errorCode
			capturedErrMsg = errorMessage
			capturedRawResult = rawResult
			return nil
		}

		msg := makeMessage(t, androidmanagement.Operation{Name: stored.OperationName, Done: true})
		require.NoError(t, svc.ProcessPubSubPush(t.Context(), validToken, msg))

		require.True(t, mockDS.UpdateMDMAndroidCommandStatusFuncInvoked)
		require.Equal(t, string(android.MDMAndroidCommandStatusAcknowledged), capturedStatus)
		require.Nil(t, capturedErrCode)
		require.Nil(t, capturedErrMsg)
		require.NotNil(t, capturedRawResult, "raw_result should be stored on status update")
		require.Contains(t, *capturedRawResult, stored.OperationName, "raw_result should contain the operation name")
		require.Contains(t, *capturedRawResult, `"done":true`, "raw_result should contain done:true")
	})

	t.Run("newPassword is redacted from raw_result metadata", func(t *testing.T) {
		svc, mockDS := newSvc(t)

		stored := &android.MDMAndroidCommand{
			CommandUUID:   "cmd-uuid-redact",
			HostUUID:      "host-uuid",
			OperationName: "enterprises/E/devices/D/operations/redact-1",
			CommandType:   string(android.MDMAndroidCommandTypeResetPassword),
			Status:        string(android.MDMAndroidCommandStatusPending),
		}
		mockDS.GetMDMAndroidCommandByOperationNameFunc = func(ctx context.Context, opName string) (*android.MDMAndroidCommand, error) {
			return stored, nil
		}
		var capturedRawResult *string
		mockDS.UpdateMDMAndroidCommandStatusFunc = func(ctx context.Context, commandUUID, status string, errorCode, errorMessage, rawResult *string) error {
			capturedRawResult = rawResult
			return nil
		}

		op := androidmanagement.Operation{
			Name:     stored.OperationName,
			Done:     true,
			Metadata: googleapi.RawMessage(`{"@type":"type.googleapis.com/google.android.devicemanagement.v1.Command","type":"RESET_PASSWORD","newPassword":"s3cret!","userName":"enterprises/E/users/U"}`),
		}
		msg := makeMessage(t, op)
		require.NoError(t, svc.ProcessPubSubPush(t.Context(), validToken, msg))

		require.NotNil(t, capturedRawResult)
		require.NotContains(t, *capturedRawResult, "s3cret!", "newPassword value must not appear in raw_result")
		require.NotContains(t, *capturedRawResult, "newPassword", "newPassword key must not appear in raw_result")
		require.Contains(t, *capturedRawResult, "RESET_PASSWORD", "other metadata fields should be preserved")
	})

	t.Run("pending -> error on op.Error set", func(t *testing.T) {
		svc, mockDS := newSvc(t)

		stored := &android.MDMAndroidCommand{
			CommandUUID:   "cmd-uuid-err",
			HostUUID:      "host-uuid",
			OperationName: "enterprises/E/devices/D/operations/err-1",
			CommandType:   string(android.MDMAndroidCommandTypeWipe),
			Status:        string(android.MDMAndroidCommandStatusPending),
		}
		mockDS.GetMDMAndroidCommandByOperationNameFunc = func(ctx context.Context, opName string) (*android.MDMAndroidCommand, error) {
			return stored, nil
		}
		var capturedStatus, capturedCode, capturedMsg string
		var capturedRawResult *string
		mockDS.UpdateMDMAndroidCommandStatusFunc = func(ctx context.Context, commandUUID, status string, errorCode, errorMessage, rawResult *string) error {
			capturedStatus = status
			if errorCode != nil {
				capturedCode = *errorCode
			}
			if errorMessage != nil {
				capturedMsg = *errorMessage
			}
			capturedRawResult = rawResult
			return nil
		}

		msg := makeMessage(t, androidmanagement.Operation{
			Name:  stored.OperationName,
			Done:  true,
			Error: &androidmanagement.Status{Code: 13, Message: "device does not support WIPE"},
		})
		require.NoError(t, svc.ProcessPubSubPush(t.Context(), validToken, msg))

		require.Equal(t, string(android.MDMAndroidCommandStatusError), capturedStatus)
		require.Equal(t, "13", capturedCode)
		require.Equal(t, "device does not support WIPE", capturedMsg)
		require.NotNil(t, capturedRawResult, "raw_result should be stored even on error")
		require.Contains(t, *capturedRawResult, `"done":true`, "raw_result should contain done:true")
		require.Contains(t, *capturedRawResult, "device does not support WIPE", "raw_result should contain the error message")
	})

	t.Run("already-terminal status is not re-transitioned", func(t *testing.T) {
		svc, mockDS := newSvc(t)

		stored := &android.MDMAndroidCommand{
			CommandUUID:   "cmd-uuid-ack-already",
			OperationName: "enterprises/E/devices/D/operations/redelivered",
			CommandType:   string(android.MDMAndroidCommandTypeLock),
			Status:        string(android.MDMAndroidCommandStatusAcknowledged),
		}
		mockDS.GetMDMAndroidCommandByOperationNameFunc = func(ctx context.Context, opName string) (*android.MDMAndroidCommand, error) {
			return stored, nil
		}
		mockDS.UpdateMDMAndroidCommandStatusFunc = func(ctx context.Context, commandUUID, status string, errorCode, errorMessage, rawResult *string) error {
			t.Fatalf("UpdateMDMAndroidCommandStatus should not be called for terminal row")
			return nil
		}

		msg := makeMessage(t, androidmanagement.Operation{Name: stored.OperationName, Done: true})
		require.NoError(t, svc.ProcessPubSubPush(t.Context(), validToken, msg))
		require.False(t, mockDS.UpdateMDMAndroidCommandStatusFuncInvoked)
	})

	// Already-terminal WIPE+ack redelivery matrix. The new hook in handlePubSubCommand re-runs handleAndroidWipeAckUnenroll for
	// terminal rows so transient DB failures on the first delivery recover on Pub/Sub retry. Two axes exercised:
	//   - isBYO: BYO clears host_mdm_actions (wipe_ref dropped so the "Wiped" badge clears on the
	//     work-profile-only wipe); COBO leaves it intact (badge persists post-factory-reset).
	//   - priorDeliveryFlipped: when the prior delivery already flipped host_mdm.enrolled to 0,
	//     SetAndroidHostUnenrolled's WHERE enrolled=1 matches no row -> didUnenroll=false ->
	//     activity-prep lookup must short-circuit (no duplicate mdm_unenrolled in the feed).
	for _, tc := range []struct {
		name                 string
		isBYO                bool
		priorDeliveryFlipped bool
		expectClearActions   bool
		expectActivityPrep   bool
	}{
		{
			name:                 "COBO first redelivery after transient failure flips state, leaves wipe_ref, emits activity",
			isBYO:                false,
			priorDeliveryFlipped: false,
			expectClearActions:   false,
			expectActivityPrep:   true,
		},
		{
			name:                 "BYO first redelivery after transient failure flips state, clears wipe_ref, emits activity",
			isBYO:                true,
			priorDeliveryFlipped: false,
			expectClearActions:   true,
			expectActivityPrep:   true,
		},
		{
			name:                 "redelivery after successful prior delivery is idempotent: no duplicate activity",
			isBYO:                false,
			priorDeliveryFlipped: true,
			expectClearActions:   false,
			expectActivityPrep:   false,
		},
	} {
		t.Run("already-terminal WIPE+ack: "+tc.name, func(t *testing.T) {
			svc, mockDS := newSvc(t)

			const hostID uint = 77
			stored := &android.MDMAndroidCommand{
				CommandUUID:   "cmd-uuid-wipe-redelivered",
				HostUUID:      "host-uuid-wipe",
				OperationName: "enterprises/E/devices/D/operations/wipe-redelivered",
				CommandType:   string(android.MDMAndroidCommandTypeWipe),
				Status:        string(android.MDMAndroidCommandStatusAcknowledged),
			}
			mockDS.GetMDMAndroidCommandByOperationNameFunc = func(ctx context.Context, opName string) (*android.MDMAndroidCommand, error) {
				return stored, nil
			}
			mockDS.UpdateMDMAndroidCommandStatusFunc = func(ctx context.Context, commandUUID, status string, errorCode, errorMessage, rawResult *string) error {
				t.Fatalf("UpdateMDMAndroidCommandStatus must not be called for a terminal row")
				return nil
			}
			mockDS.AndroidHostLiteByHostUUIDFunc = func(ctx context.Context, hostUUID string) (*fleet.AndroidHost, error) {
				return &fleet.AndroidHost{Host: &fleet.Host{ID: hostID, UUID: hostUUID}, Device: &android.Device{HostID: hostID, DeviceID: "D"}}, nil
			}
			mockDS.GetHostMDMFunc = func(ctx context.Context, id uint) (*fleet.HostMDM, error) {
				return &fleet.HostMDM{IsPersonalEnrollment: tc.isBYO}, nil
			}
			mockDS.ClearHostMDMActionsFunc = func(ctx context.Context, id uint) error { return nil }
			mockDS.SetAndroidHostUnenrolledFunc = func(ctx context.Context, id uint) (bool, error) {
				// !priorDeliveryFlipped: first redelivery after a transient failure, WHERE enrolled=1
				// matches, returns true. priorDeliveryFlipped: prior delivery already flipped state,
				// no row matches, returns false.
				return !tc.priorDeliveryFlipped, nil
			}
			mockDS.ListHostsLiteByIDsFunc = func(ctx context.Context, ids []uint) ([]*fleet.Host, error) {
				if !tc.expectActivityPrep {
					t.Fatalf("ListHostsLiteByIDs must not be called when didUnenroll=false (activity is suppressed)")
				}
				return []*fleet.Host{{ID: hostID, Hostname: "redelivered-host"}}, nil
			}

			msg := makeMessage(t, androidmanagement.Operation{Name: stored.OperationName, Done: true})
			require.NoError(t, svc.ProcessPubSubPush(t.Context(), validToken, msg))

			require.False(t, mockDS.UpdateMDMAndroidCommandStatusFuncInvoked, "terminal row must not be re-transitioned")
			require.True(t, mockDS.SetAndroidHostUnenrolledFuncInvoked,
				"redelivery must always re-attempt the host_mdm flip (idempotent if already done)")
			require.Equal(t, tc.expectClearActions, mockDS.ClearHostMDMActionsFuncInvoked,
				"ClearHostMDMActions gating: BYO clears wipe_ref so the 'Wiped' badge drops, COBO preserves it")
			require.Equal(t, tc.expectActivityPrep, mockDS.ListHostsLiteByIDsFuncInvoked,
				"activity-prep lookup must run when state was newly flipped, and short-circuit when didUnenroll=false")
		})
	}

	t.Run("WIPE+ack transient SetAndroidHostUnenrolled failure bubbles error so Pub/Sub retries", func(t *testing.T) {
		// A transient DB failure during the unenroll work must surface as an error from ProcessPubSubPush so Pub/Sub retries the
		// notification (which then re-enters via the already-terminal branch and re-runs the work).
		svc, mockDS := newSvc(t)

		stored := &android.MDMAndroidCommand{
			CommandUUID:   "cmd-uuid-wipe-transient",
			HostUUID:      "host-uuid-wipe-transient",
			OperationName: "enterprises/E/devices/D/operations/wipe-transient",
			CommandType:   string(android.MDMAndroidCommandTypeWipe),
			Status:        string(android.MDMAndroidCommandStatusPending),
		}
		mockDS.GetMDMAndroidCommandByOperationNameFunc = func(ctx context.Context, opName string) (*android.MDMAndroidCommand, error) {
			return stored, nil
		}
		mockDS.UpdateMDMAndroidCommandStatusFunc = func(ctx context.Context, commandUUID, status string, errorCode, errorMessage, rawResult *string) error {
			return nil
		}
		mockDS.AndroidHostLiteByHostUUIDFunc = func(ctx context.Context, hostUUID string) (*fleet.AndroidHost, error) {
			return &fleet.AndroidHost{Host: &fleet.Host{ID: 100, UUID: hostUUID}, Device: &android.Device{DeviceID: "D"}}, nil
		}
		mockDS.GetHostMDMFunc = func(ctx context.Context, id uint) (*fleet.HostMDM, error) {
			return &fleet.HostMDM{IsPersonalEnrollment: false}, nil
		}
		mockDS.SetAndroidHostUnenrolledFunc = func(ctx context.Context, id uint) (bool, error) {
			return false, errors.New("simulated transient DB connection drop")
		}

		msg := makeMessage(t, androidmanagement.Operation{Name: stored.OperationName, Done: true})
		err := svc.ProcessPubSubPush(t.Context(), validToken, msg)
		require.Error(t, err, "transient DB failure must bubble so Pub/Sub retries")
		require.Contains(t, err.Error(), "simulated transient DB connection drop", "wrapped error must preserve the original cause")
	})

	t.Run("WIPE+ack for an earlier device records the result without unenrolling", func(t *testing.T) {
		svc, mockDS := newSvc(t)

		stored := &android.MDMAndroidCommand{
			CommandUUID:   "cmd-uuid-wipe-old-device",
			HostUUID:      "host-uuid-wipe-old-device",
			OperationName: "enterprises/E/devices/D/operations/wipe-old-device",
			CommandType:   string(android.MDMAndroidCommandTypeWipe),
			Status:        string(android.MDMAndroidCommandStatusPending),
		}
		mockDS.GetMDMAndroidCommandByOperationNameFunc = func(ctx context.Context, opName string) (*android.MDMAndroidCommand, error) {
			return stored, nil
		}
		var gotStatus string
		mockDS.UpdateMDMAndroidCommandStatusFunc = func(ctx context.Context, commandUUID, status string, errorCode, errorMessage, rawResult *string) error {
			gotStatus = status
			return nil
		}
		mockDS.AndroidHostLiteByHostUUIDFunc = func(ctx context.Context, hostUUID string) (*fleet.AndroidHost, error) {
			return &fleet.AndroidHost{Host: &fleet.Host{ID: 101, UUID: hostUUID}, Device: &android.Device{DeviceID: "NEW"}}, nil
		}

		msg := makeMessage(t, androidmanagement.Operation{Name: stored.OperationName, Done: true})
		require.NoError(t, svc.ProcessPubSubPush(t.Context(), validToken, msg))
		require.Equal(t, string(android.MDMAndroidCommandStatusAcknowledged), gotStatus)
		require.False(t, mockDS.SetAndroidHostUnenrolledFuncInvoked, "the host has moved to another device")
		require.False(t, mockDS.ClearHostMDMActionsFuncInvoked)
	})

	t.Run("WIPE+ack transient host lookup failure bubbles error so Pub/Sub retries", func(t *testing.T) {
		svc, mockDS := newSvc(t)

		stored := &android.MDMAndroidCommand{
			CommandUUID:   "cmd-uuid-wipe-lookup-transient",
			HostUUID:      "host-uuid-wipe-lookup-transient",
			OperationName: "enterprises/E/devices/D/operations/wipe-lookup-transient",
			CommandType:   string(android.MDMAndroidCommandTypeWipe),
			Status:        string(android.MDMAndroidCommandStatusPending),
		}
		mockDS.GetMDMAndroidCommandByOperationNameFunc = func(ctx context.Context, opName string) (*android.MDMAndroidCommand, error) {
			return stored, nil
		}
		mockDS.UpdateMDMAndroidCommandStatusFunc = func(ctx context.Context, commandUUID, status string, errorCode, errorMessage, rawResult *string) error {
			t.Fatalf("the command must stay pending when the host lookup fails transiently")
			return nil
		}
		mockDS.AndroidHostLiteByHostUUIDFunc = func(ctx context.Context, hostUUID string) (*fleet.AndroidHost, error) {
			return nil, errors.New("simulated transient DB connection drop")
		}

		msg := makeMessage(t, androidmanagement.Operation{Name: stored.OperationName, Done: true})
		err := svc.ProcessPubSubPush(t.Context(), validToken, msg)
		require.Error(t, err, "transient lookup failure must bubble so Pub/Sub retries")
		require.Contains(t, err.Error(), "simulated transient DB connection drop")
		require.False(t, mockDS.UpdateMDMAndroidCommandStatusFuncInvoked)
	})

	for _, tc := range []struct {
		name         string
		status       android.MDMAndroidCommandStatus
		expectUpdate bool
	}{
		{name: "pending", status: android.MDMAndroidCommandStatusPending, expectUpdate: true},
		{name: "already-terminal redelivery", status: android.MDMAndroidCommandStatusAcknowledged, expectUpdate: false},
	} {
		t.Run("WIPE+ack for a host deleted from Fleet is acked: "+tc.name, func(t *testing.T) {
			// The command row outlives the host (no FK), so the unenroll finds no host. That must not strand
			// the row as pending or make Pub/Sub redeliver forever.
			svc, mockDS := newSvc(t)

			stored := &android.MDMAndroidCommand{
				CommandUUID:   "cmd-uuid-wipe-host-gone",
				HostUUID:      "host-uuid-wipe-host-gone",
				OperationName: "enterprises/E/devices/D/operations/wipe-host-gone",
				CommandType:   string(android.MDMAndroidCommandTypeWipe),
				Status:        string(tc.status),
			}
			mockDS.GetMDMAndroidCommandByOperationNameFunc = func(ctx context.Context, opName string) (*android.MDMAndroidCommand, error) {
				return stored, nil
			}
			var gotStatus string
			mockDS.UpdateMDMAndroidCommandStatusFunc = func(ctx context.Context, commandUUID, status string, errorCode, errorMessage, rawResult *string) error {
				gotStatus = status
				return nil
			}
			mockDS.AndroidHostLiteByHostUUIDFunc = func(ctx context.Context, hostUUID string) (*fleet.AndroidHost, error) {
				return nil, common_mysql.NotFound("Android device").WithName(hostUUID)
			}

			msg := makeMessage(t, androidmanagement.Operation{Name: stored.OperationName, Done: true})
			require.NoError(t, svc.ProcessPubSubPush(t.Context(), validToken, msg))

			require.True(t, mockDS.AndroidHostLiteByHostUUIDFuncInvoked)
			require.False(t, mockDS.SetAndroidHostUnenrolledFuncInvoked)
			require.Equal(t, tc.expectUpdate, mockDS.UpdateMDMAndroidCommandStatusFuncInvoked)
			if tc.expectUpdate {
				require.Equal(t, string(android.MDMAndroidCommandStatusAcknowledged), gotStatus)
			}
		})
	}

	t.Run("unknown operation, host deleted from Fleet -> ack", func(t *testing.T) {
		// COBO unenroll / manual cleanup: the host is gone from Fleet, the command row is gone from mdm_android_commands, but Pub/Sub is
		// still trying to deliver the original notification. A false from AndroidDeviceExistsByDeviceID confirms the orphan; ack.
		svc, mockDS := newSvc(t)
		commandNotFound(mockDS)
		mockDS.AndroidDeviceExistsByDeviceIDFunc = func(ctx context.Context, deviceID string) (bool, error) {
			require.Equal(t, "D", deviceID, "handler should pass the AMAPI device_id parsed from op.Name")
			return false, nil
		}

		msg := makeMessage(t, androidmanagement.Operation{Name: "enterprises/E/devices/D/operations/orphan", Done: true})
		require.NoError(t, svc.ProcessPubSubPush(t.Context(), validToken, msg))
	})

	t.Run("unknown operation, host still exists in Fleet -> retry (race window)", func(t *testing.T) {
		// AMAPI delivered the COMMAND notification before our IssueCommand-then-insert sequence committed the row. The DB check confirms
		// the device is still in Fleet; returning error makes Pub/Sub retry until the row commits.
		svc, mockDS := newSvc(t)
		commandNotFound(mockDS)
		mockDS.AndroidDeviceExistsByDeviceIDFunc = func(ctx context.Context, deviceID string) (bool, error) {
			return true, nil
		}

		msg := makeMessage(t, androidmanagement.Operation{Name: "enterprises/E/devices/D/operations/racy", Done: true})
		require.Error(t, svc.ProcessPubSubPush(t.Context(), validToken, msg))
	})

	t.Run("unknown operation, malformed op.Name (no /devices/ segment) -> ack", func(t *testing.T) {
		// If we can't parse a device_id from op.Name we can't probe Fleet's DB; ack rather than retry forever.
		svc, mockDS := newSvc(t)
		commandNotFound(mockDS)
		mockDS.AndroidDeviceExistsByDeviceIDFunc = func(ctx context.Context, deviceID string) (bool, error) {
			t.Fatalf("device existence check should not run when op.Name is malformed")
			return false, nil
		}

		msg := makeMessage(t, androidmanagement.Operation{Name: "not-a-real-operation-name", Done: true})
		require.NoError(t, svc.ProcessPubSubPush(t.Context(), validToken, msg))
	})

	t.Run("non-done operation is acked without state transition", func(t *testing.T) {
		// AMAPI long-running Operations use done=false for in-progress states. The handler must not transition state on a non-terminal
		// payload.
		svc, mockDS := newSvc(t)
		mockDS.GetMDMAndroidCommandByOperationNameFunc = func(ctx context.Context, opName string) (*android.MDMAndroidCommand, error) {
			t.Fatalf("lookup should be skipped when op.Done is false")
			return nil, nil
		}
		mockDS.UpdateMDMAndroidCommandStatusFunc = func(ctx context.Context, commandUUID, status string, errorCode, errorMessage, rawResult *string) error {
			t.Fatalf("status update should be skipped when op.Done is false")
			return nil
		}

		msg := makeMessage(t, androidmanagement.Operation{Name: "enterprises/E/devices/D/operations/in-flight", Done: false})
		require.NoError(t, svc.ProcessPubSubPush(t.Context(), validToken, msg))
	})

	t.Run("empty op.Name is acked without error", func(t *testing.T) {
		svc, mockDS := newSvc(t)
		mockDS.GetMDMAndroidCommandByOperationNameFunc = func(ctx context.Context, opName string) (*android.MDMAndroidCommand, error) {
			t.Fatalf("lookup should be skipped when op.Name is empty")
			return nil, nil
		}

		msg := makeMessage(t, androidmanagement.Operation{Done: true})
		require.NoError(t, svc.ProcessPubSubPush(t.Context(), validToken, msg))
	})
}

func TestPubSubEnrollment_DoesNotPanicWhenHardwareInfoMissing(t *testing.T) {
	svc, mockDS := createAndroidService(t)

	mockDS.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{MDM: fleet.MDM{AndroidEnabledAndConfigured: true}}, nil
	}

	deviceJSON := `{"name":"enterprises/E1/devices/abc123","appliedState":"DELETED"}`
	msg := &android.PubSubMessage{
		Attributes: map[string]string{"notificationType": string(android.PubSubEnrollment)},
		Data:       base64.StdEncoding.EncodeToString([]byte(deviceJSON)),
	}

	require.NotPanics(t, func() {
		err := svc.ProcessPubSubPush(t.Context(), "value", msg)
		require.Error(t, err)
		require.Contains(t, err.Error(), "missing hardware info")
	})
}

// TestPubSubDeletedWithoutSoftwareInfoUnenrolls verifies that a DELETED notice that
// carries hardwareInfo but no softwareInfo/memoryInfo (as AMAPI sends for a wiped
// company-owned device) still flips the host to unenrolled instead of failing validation.
func TestPubSubDeletedWithoutSoftwareInfoUnenrolls(t *testing.T) {
	const existingHostID uint = 43
	const enterpriseSpecificID = "ESI-DELETED-NO-SOFTWARE-INFO"

	for _, topic := range []android.NotificationType{android.PubSubStatusReport, android.PubSubEnrollment} {
		t.Run(string(topic), func(t *testing.T) {
			svc, mockDS := createAndroidService(t)

			device := androidmanagement.Device{
				Name:         createAndroidDeviceId("nosoftware"),
				AppliedState: "DELETED",
				HardwareInfo: &androidmanagement.HardwareInfo{EnterpriseSpecificId: enterpriseSpecificID},
			}
			android_mock.RegisterDevice(device)
			data, err := json.Marshal(device)
			require.NoError(t, err)

			mockDS.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
				return &fleet.AppConfig{MDM: fleet.MDM{AndroidEnabledAndConfigured: true}}, nil
			}
			mockDS.AndroidHostLiteFunc = func(ctx context.Context, esID string) (*fleet.AndroidHost, error) {
				return &fleet.AndroidHost{
					Host: &fleet.Host{ID: existingHostID, UUID: enterpriseSpecificID},
					Device: &android.Device{
						HostID:               existingHostID,
						DeviceID:             "nosoftware",
						EnterpriseSpecificID: new(enterpriseSpecificID),
					},
				}, nil
			}
			mockDS.GetHostMDMFunc = func(ctx context.Context, hostID uint) (*fleet.HostMDM, error) {
				return &fleet.HostMDM{}, nil
			}
			var unenrolledHostIDs []uint
			mockDS.SetAndroidHostUnenrolledFunc = func(ctx context.Context, hostID uint) (bool, error) {
				unenrolledHostIDs = append(unenrolledHostIDs, hostID)
				return true, nil
			}
			mockDS.MarkAllPendingVPPInstallsAsFailedForAndroidHostFunc = func(ctx context.Context, hostID uint) ([]*fleet.User, []fleet.ActivityDetails, error) {
				return nil, nil, nil
			}
			mockDS.ListHostsLiteByIDsFunc = func(ctx context.Context, ids []uint) ([]*fleet.Host, error) {
				return []*fleet.Host{{ID: existingHostID, Hostname: "deleted-host"}}, nil
			}

			require.NoError(t, svc.ProcessPubSubPush(context.Background(), "value", &android.PubSubMessage{
				Attributes: map[string]string{"notificationType": string(topic)},
				Data:       base64.StdEncoding.EncodeToString(data),
			}))
			require.Equal(t, []uint{existingHostID}, unenrolledHostIDs)
		})
	}
}

// TestPubSubDeletedClearsWipeRefForBYO verifies that when AMAPI delivers a state=DELETED notification (via either STATUS_REPORT
// or ENROLLMENT pub/sub topic) for a BYO Android host, Fleet clears host_mdm_actions (via ClearHostMDMActions) so
// HostLockWipeStatus.IsWiped() returns false. COBO must NOT trigger this cleanup: COBO unenroll uses EnterprisesDevicesDelete (no
// wipe_ref written), and COBO Wipe legitimately leaves the row so the "Wiped" badge persists.
func TestPubSubDeletedClearsWipeRefForBYO(t *testing.T) {
	const existingHostID uint = 42
	// Deterministic ESID so a failing assertion always shows the same value.
	const enterpriseSpecificID = "ESI-BYO-CLEAR-FIXTURE"

	buildDELETEDMessage := func(t *testing.T, topic android.NotificationType) *android.PubSubMessage {
		t.Helper()
		device := androidmanagement.Device{
			Name:         createAndroidDeviceId("abc123"),
			AppliedState: "DELETED",
			HardwareInfo: &androidmanagement.HardwareInfo{
				EnterpriseSpecificId: enterpriseSpecificID,
				Brand:                "TestBrand",
				Model:                "TestModel",
			},
			SoftwareInfo: &androidmanagement.SoftwareInfo{AndroidBuildNumber: "test-build", AndroidVersion: "1"},
			MemoryInfo: &androidmanagement.MemoryInfo{
				TotalRam:             int64(8 * 1024 * 1024 * 1024),
				TotalInternalStorage: int64(64 * 1024 * 1024 * 1024),
			},
		}
		android_mock.RegisterDevice(device)
		data, err := json.Marshal(device)
		require.NoError(t, err)
		return &android.PubSubMessage{
			Attributes: map[string]string{"notificationType": string(topic)},
			Data:       base64.StdEncoding.EncodeToString(data),
		}
	}

	for _, tc := range []struct {
		name              string
		topic             android.NotificationType
		isBYO             bool
		expectClearCalled bool
	}{
		{name: "STATUS_REPORT BYO clears wipe_ref", topic: android.PubSubStatusReport, isBYO: true, expectClearCalled: true},
		{name: "STATUS_REPORT COBO leaves wipe_ref intact", topic: android.PubSubStatusReport, isBYO: false, expectClearCalled: false},
		{name: "ENROLLMENT BYO clears wipe_ref", topic: android.PubSubEnrollment, isBYO: true, expectClearCalled: true},
		{name: "ENROLLMENT COBO leaves wipe_ref intact", topic: android.PubSubEnrollment, isBYO: false, expectClearCalled: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, mockDS := createAndroidService(t)

			// Capture invocation args outside the closures so assertions run AFTER ProcessPubSubPush --
			// if a mock is never called, the test still sees the missing call instead of silently passing.
			var getHostMDMArgs []uint
			var clearActionsArgs []uint

			mockDS.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
				return &fleet.AppConfig{MDM: fleet.MDM{AndroidEnabledAndConfigured: true}}, nil
			}
			mockDS.AndroidHostLiteFunc = func(ctx context.Context, esID string) (*fleet.AndroidHost, error) {
				return &fleet.AndroidHost{
					Host: &fleet.Host{ID: existingHostID, UUID: enterpriseSpecificID},
					Device: &android.Device{
						HostID:               existingHostID,
						DeviceID:             "abc123",
						EnterpriseSpecificID: new(enterpriseSpecificID),
					},
				}, nil
			}
			mockDS.GetHostMDMFunc = func(ctx context.Context, hostID uint) (*fleet.HostMDM, error) {
				getHostMDMArgs = append(getHostMDMArgs, hostID)
				return &fleet.HostMDM{IsPersonalEnrollment: tc.isBYO}, nil
			}
			mockDS.SetAndroidHostUnenrolledFunc = func(ctx context.Context, hostID uint) (bool, error) {
				return true, nil
			}
			mockDS.MarkAllPendingVPPInstallsAsFailedForAndroidHostFunc = func(ctx context.Context, hostID uint) ([]*fleet.User, []fleet.ActivityDetails, error) {
				return nil, nil, nil
			}
			mockDS.ClearHostMDMActionsFunc = func(ctx context.Context, hostID uint) error {
				clearActionsArgs = append(clearActionsArgs, hostID)
				return nil
			}
			// DELETED handler emits mdm_unenrolled activity and looks up display_name + hardware_serial first.
			mockDS.ListHostsLiteByIDsFunc = func(ctx context.Context, ids []uint) ([]*fleet.Host, error) {
				return []*fleet.Host{{ID: existingHostID, Hostname: "deleted-host"}}, nil
			}

			require.NoError(t, svc.ProcessPubSubPush(context.Background(), "value", buildDELETEDMessage(t, tc.topic)))

			require.True(t, mockDS.SetAndroidHostUnenrolledFuncInvoked, "host_mdm flip must always run on DELETED, regardless of BYO/COBO")
			require.Equal(t, []uint{existingHostID}, getHostMDMArgs, "GetHostMDM must be called once with the host_id")
			require.Equal(t, tc.expectClearCalled, mockDS.ClearHostMDMActionsFuncInvoked,
				"ClearHostMDMActions invocation must gate on BYO so post-unenroll badge clears for BYO and persists 'Wiped' for COBO")
			if tc.expectClearCalled {
				require.Equal(t, []uint{existingHostID}, clearActionsArgs, "ClearHostMDMActions arg must match host_id")
			} else {
				require.Empty(t, clearActionsArgs)
			}
		})
	}
}

// TestPubSubEnrollment_ClearsHostMDMActionsOnReEnroll verifies the re-enrollment cleanup: when an enrollment message arrives for
// a host that already exists in Fleet (typical re-enrollment cycle: factory reset -> re-enroll on the same physical device),
// updateHost is invoked with fromEnroll=true and must clear host_mdm_actions so stale Lock/Wipe/Clear-passcode refs from the
// previous enrollment do not bleed into the new one.
func TestPubSubEnrollment_ClearsHostMDMActionsOnReEnroll(t *testing.T) {
	svc, mockDS := createAndroidService(t)

	// COBO enrollment with no EnterpriseSpecificId in HardwareInfo. getAndroidHostKey falls back to sha256(brand:serial)
	const existingHostID uint = 42

	mockDS.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{MDM: fleet.MDM{AndroidEnabledAndConfigured: true}}, nil
	}
	mockDS.VerifyEnrollSecretFunc = func(ctx context.Context, secret string) (*fleet.EnrollSecret, error) {
		return &fleet.EnrollSecret{Secret: "global"}, nil
	}
	// Existing host: AndroidHostLite returns a real host so enrollHost falls into the updateHost (fromEnroll=true) branch instead of
	// NewAndroidHost. AppliedPolicyID is seeded with the prior cycle's host-specific policy id so the regression check below
	// (re-enroll must reset it) has something stale to clear.
	stalePolicyID := testBrandTestSerialHashed
	stalePolicyVersion := int64(5)
	staleSyncTime := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	mockDS.AndroidHostLiteFunc = func(ctx context.Context, esID string) (*fleet.AndroidHost, error) {
		require.Equal(t, testBrandTestSerialHashed, esID,
			"AndroidHostLite must be called with the brand:serial hash for COBO re-enrollment")
		return &fleet.AndroidHost{
			Host: &fleet.Host{
				ID:   existingHostID,
				UUID: testBrandTestSerialHashed,
			},
			Device: &android.Device{
				HostID:               existingHostID,
				DeviceID:             "device-reenroll",
				EnterpriseSpecificID: new(testBrandTestSerialHashed),
				AppliedPolicyID:      &stalePolicyID,
				AppliedPolicyVersion: &stalePolicyVersion,
				LastPolicySyncTime:   &staleSyncTime,
			},
		}, nil
	}
	mockDS.UpdateAndroidHostFunc = func(ctx context.Context, host *fleet.AndroidHost, fromEnroll, companyOwned bool) error {
		require.True(t, fromEnroll, "re-enrollment must invoke updateHost with fromEnroll=true")
		require.Nil(t, host.Device.AppliedPolicyID, "re-enroll must reset stale applied_policy_id")
		require.Nil(t, host.Device.AppliedPolicyVersion, "re-enroll must reset stale applied_policy_version")
		require.Nil(t, host.Device.LastPolicySyncTime, "re-enroll must reset stale last_policy_sync_time")
		return nil
	}
	mockDS.ScimUserByHostIDFunc = func(ctx context.Context, hostID uint) (*fleet.HostScimUser, error) {
		return nil, common_mysql.NotFound("scim user")
	}
	mockDS.ListHostDeviceMappingFunc = func(ctx context.Context, id uint) ([]*fleet.HostDeviceMapping, error) {
		return nil, nil
	}
	mockDS.GetMDMIdPAccountByHostUUIDFunc = func(ctx context.Context, hostUUID string) (*fleet.MDMIdPAccount, error) {
		return nil, common_mysql.NotFound("mdm idp account")
	}
	mockDS.ClearHostMDMActionsFunc = func(ctx context.Context, hostID uint) error {
		require.Equal(t, existingHostID, hostID)
		return nil
	}
	mockDS.DeleteAllHostCertificateTemplatesFunc = func(ctx context.Context, hostUUID string) error {
		return nil
	}

	enrollmentToken := enrollmentTokenRequest{EnrollSecret: "global"}
	enrollTokenData, err := json.Marshal(enrollmentToken)
	require.NoError(t, err)
	// createEnrollmentMessage unconditionally overwrites HardwareInfo (brand/model/hardware) and, for COBO ownership, adds
	// serial="test-serial" without EnterpriseSpecificId. So the lookup key produced by getAndroidHostKey is
	// sha256("TestBrand:test-serial") = testBrandTestSerialHashed.
	msg := createEnrollmentMessage(t, androidmanagement.Device{
		Name:                createAndroidDeviceId("reenroll"),
		EnrollmentTokenData: string(enrollTokenData),
		Ownership:           DeviceOwnershipCompanyOwned,
	})

	require.NoError(t, svc.ProcessPubSubPush(t.Context(), "value", msg))
	require.True(t, mockDS.AndroidHostLiteFuncInvoked,
		"AndroidHostLite must be invoked to detect existing host on re-enroll")
	require.True(t, mockDS.ClearHostMDMActionsFuncInvoked,
		"ClearHostMDMActions must be called on Android re-enrollment to drop stale lock/wipe/clear-passcode refs")
}

// A re-enrolled host reuses its host-specific policy, so its previous enrollment's apps must be
// cleared before anything can move the device to it, unless the device is already on it.
func TestClearReusedHostPolicyApps(t *testing.T) {
	const (
		hostUUID       = "host-uuid"
		enterpriseName = "enterprises/test"
	)
	defaultPolicyID := fmt.Sprint(android.DefaultAndroidPolicyID)

	cases := []struct {
		name            string
		appliedPolicyID *string
		apiErr          error
		wantCleared     bool
	}{
		{name: "no applied policy", wantCleared: true},
		{name: "default policy", appliedPolicyID: &defaultPolicyID, wantCleared: true},
		{name: "fleet default policy", appliedPolicyID: new(android.FleetDefaultPolicyID(3)), wantCleared: true},
		{name: "already on host policy", appliedPolicyID: new(hostUUID)},
		{name: "AMAPI error is only logged", appliedPolicyID: &defaultPolicyID, apiErr: errors.New("quota"), wantCleared: true},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			client := android_mock.Client{}
			client.InitCommonMocks()
			var patched []string
			client.EnterprisesPoliciesPatchFunc = func(ctx context.Context, policyName string, policy *androidmanagement.Policy, opts androidmgmt.PoliciesPatchOpts) (*androidmanagement.Policy, error) {
				require.True(t, androidmgmt.RetryDisabled(ctx), "a quota error must not hold the Pub/Sub push")
				require.True(t, opts.OnlyUpdateApps)
				require.Empty(t, policy.Applications)
				patched = append(patched, policyName)
				return &androidmanagement.Policy{}, c.apiErr
			}
			mockDS := InitCommonDSMocks()
			var replacedHostIDs []uint
			mockDS.DataStore.ReplaceHostAndroidSoftwareInstallsFunc = func(ctx context.Context, hostID uint, installs []fleet.HostAndroidSoftwareInstall) error {
				require.Empty(t, installs)
				replacedHostIDs = append(replacedHostIDs, hostID)
				return nil
			}
			svc, err := NewServiceWithClient(slog.New(slog.DiscardHandler), mockDS, &client, &mockDS.DataStore, noopNewActivity, config.AndroidAgentConfig{})
			require.NoError(t, err)

			svc.(*Service).clearReusedHostPolicyApps(t.Context(), enterpriseName, 7, hostUUID, c.appliedPolicyID)

			if c.wantCleared {
				require.Equal(t, []string{enterpriseName + "/policies/" + hostUUID}, patched)
			} else {
				require.Empty(t, patched)
			}
			// check the host's rows, they should be deleted only when its policy's apps were cleared
			if c.wantCleared && c.apiErr == nil {
				require.Equal(t, []uint{7}, replacedHostIDs)
			} else {
				require.Empty(t, replacedHostIDs)
			}
		})
	}
}
