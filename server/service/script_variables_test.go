package service

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/ee/server/service/scep"
	"github.com/fleetdm/fleet/v4/server/contexts/license"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mock"
	scep_mock "github.com/fleetdm/fleet/v4/server/mock/scep"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/fleetdm/fleet/v4/server/variables"
	"github.com/stretchr/testify/require"
)

func TestExpandScriptHostValues(t *testing.T) {
	newSvcAndCtx := func(tier string) (*Service, context.Context, *mock.Store) {
		ds := new(mock.Store)
		svc := &Service{ds: ds}
		ctx := license.NewContext(context.Background(), &fleet.LicenseInfo{Tier: tier})
		return svc, ctx, ds
	}

	host := &fleet.Host{
		ID:             42,
		UUID:           "ABC-123",
		HardwareSerial: "SERIAL-1",
		Platform:       "darwin",
	}

	scimUser := &fleet.ScimUser{
		UserName:   "user@example.com",
		GivenName:  new("Ada"),
		FamilyName: new("Lovelace"),
		Department: new("Engineering"),
		ExternalID: new("00u1abcd2EFGH3ijk4x7"),
		Groups:     []fleet.ScimUserGroup{{DisplayName: "g1"}, {DisplayName: "g2"}},
	}
	mockScimUser := func(ds *mock.Store, user *fleet.ScimUser) {
		ds.ScimUserByHostIDFunc = func(ctx context.Context, hostID uint) (*fleet.HostScimUser, error) {
			if user == nil {
				return nil, newNotFoundError()
			}
			return &fleet.HostScimUser{ScimUser: *user}, nil
		}
		ds.ListHostDeviceMappingFunc = func(ctx context.Context, hostID uint) ([]*fleet.HostDeviceMapping, error) {
			return nil, nil
		}
	}

	t.Run("no variables is byte-for-byte unchanged", func(t *testing.T) {
		svc, ctx, _ := newSvcAndCtx(fleet.TierPremium)
		for _, contents := range []string{
			"#!/bin/sh\necho hello\n",
			"echo $FLEET_SECRET_FOO and $FLEET_HOST_VITAL_computer_name",
			"echo $OTHER_VAR",
			"",
		} {
			expanded, failMsg, err := svc.expandScriptHostValues(ctx, host, contents)
			require.NoError(t, err)
			require.Empty(t, failMsg)
			require.Equal(t, contents, expanded)
		}
	})

	t.Run("host variables are defined, not substituted", func(t *testing.T) {
		svc, ctx, _ := newSvcAndCtx(fleet.TierPremium)
		const body = "echo $FLEET_VAR_HOST_UUID $FLEET_VAR_HOST_HARDWARE_SERIAL ${FLEET_VAR_HOST_PLATFORM}"
		expanded, failMsg, err := svc.expandScriptHostValues(ctx, host, body)
		require.NoError(t, err)
		require.Empty(t, failMsg)
		requireVarsDelivered(t, expanded, body, map[string]string{
			"HOST_UUID": "ABC-123", "HOST_HARDWARE_SERIAL": "SERIAL-1", "HOST_PLATFORM": "macos",
		})
	})

	t.Run("platform passes through for linux and windows", func(t *testing.T) {
		svc, ctx, _ := newSvcAndCtx(fleet.TierPremium)
		for platform, want := range map[string]string{"ubuntu": "ubuntu", "rhel": "rhel"} {
			h := *host
			h.Platform = platform
			expanded, failMsg, err := svc.expandScriptHostValues(ctx, &h, "echo $FLEET_VAR_HOST_PLATFORM")
			require.NoError(t, err)
			require.Empty(t, failMsg)
			requireVarsDelivered(t, expanded, "echo $FLEET_VAR_HOST_PLATFORM", map[string]string{"HOST_PLATFORM": want})
		}
	})

	t.Run("IdP variables are defined, not substituted", func(t *testing.T) {
		svc, ctx, ds := newSvcAndCtx(fleet.TierPremium)
		mockScimUser(ds, scimUser)
		const body = "user: $FLEET_VAR_HOST_END_USER_IDP_USERNAME\n" +
			"email: user_${FLEET_VAR_HOST_END_USER_IDP_USERNAME_LOCAL_PART}@corp.example.com\n" +
			"name: $FLEET_VAR_HOST_END_USER_IDP_FULL_NAME\n" +
			"groups: $FLEET_VAR_HOST_END_USER_IDP_GROUPS\n" +
			"dept: $FLEET_VAR_HOST_END_USER_IDP_DEPARTMENT\n" +
			"external id: $FLEET_VAR_HOST_END_USER_IDP_EXTERNAL_ID\n"
		expanded, failMsg, err := svc.expandScriptHostValues(ctx, host, body)
		require.NoError(t, err)
		require.Empty(t, failMsg)
		requireVarsDelivered(t, expanded, body, map[string]string{
			"HOST_END_USER_IDP_USERNAME":            "user@example.com",
			"HOST_END_USER_IDP_USERNAME_LOCAL_PART": "user",
			"HOST_END_USER_IDP_FULL_NAME":           "Ada Lovelace",
			"HOST_END_USER_IDP_GROUPS":              "g1,g2",
			"HOST_END_USER_IDP_DEPARTMENT":          "Engineering",
			"HOST_END_USER_IDP_EXTERNAL_ID":         "00u1abcd2EFGH3ijk4x7",
		})
	})

	// SCIM attributes and the host's own osquery-reported vitals both reach this
	// resolver, and neither is validated at ingestion.
	t.Run("interpreter metacharacters never reach the script body", func(t *testing.T) {
		payloads := map[string]string{
			"backtick":    "Engineering`touch /tmp/pwned`",
			"cmd-subst":   "Engineering$(touch /tmp/pwned)",
			"semicolon":   "Engineering; touch /tmp/pwned",
			"embedded-sq": "Engineering'; touch /tmp/pwned; echo '",
			"newline":     "Engineering\ntouch /tmp/pwned",
			"python":      "X\")\nimport os\nos.system(\"touch /tmp/pwned\")\nprint(\"",
		}
		for name, payload := range payloads {
			t.Run("department/"+name, func(t *testing.T) {
				svc, ctx, ds := newSvcAndCtx(fleet.TierPremium)
				u := *scimUser
				u.Department = &payload
				mockScimUser(ds, &u)
				const body = "echo \"dept: $FLEET_VAR_HOST_END_USER_IDP_DEPARTMENT\""
				expanded, failMsg, err := svc.expandScriptHostValues(ctx, host, body)
				require.NoError(t, err)
				require.Empty(t, failMsg)
				requireVarsDelivered(t, expanded, body, map[string]string{"HOST_END_USER_IDP_DEPARTMENT": payload})
			})

			t.Run("hardware-serial/"+name, func(t *testing.T) {
				svc, ctx, _ := newSvcAndCtx(fleet.TierPremium)
				h := *host
				h.HardwareSerial = payload
				const body = "echo \"serial: $FLEET_VAR_HOST_HARDWARE_SERIAL\""
				expanded, failMsg, err := svc.expandScriptHostValues(ctx, &h, body)
				require.NoError(t, err)
				require.Empty(t, failMsg)
				requireVarsDelivered(t, expanded, body, map[string]string{"HOST_HARDWARE_SERIAL": payload})
			})

			t.Run("uuid/"+name, func(t *testing.T) {
				svc, ctx, _ := newSvcAndCtx(fleet.TierPremium)
				h := *host
				h.UUID = payload
				const body = "echo \"uuid: $FLEET_VAR_HOST_UUID\""
				expanded, failMsg, err := svc.expandScriptHostValues(ctx, &h, body)
				require.NoError(t, err)
				require.Empty(t, failMsg)
				requireVarsDelivered(t, expanded, body, map[string]string{"HOST_UUID": payload})
			})
		}
	})

	t.Run("windows hosts get PowerShell assignments and keep the tokens", func(t *testing.T) {
		svc, ctx, _ := newSvcAndCtx(fleet.TierPremium)
		h := *host
		h.Platform = "windows"
		const body = "Write-Output \"$FLEET_VAR_HOST_UUID ${FLEET_VAR_HOST_UUID}\""
		expanded, failMsg, err := svc.expandScriptHostValues(ctx, &h, body)
		require.NoError(t, err)
		require.Empty(t, failMsg)
		require.Equal(t, "$FLEET_VAR_HOST_UUID = "+variables.PowerShellCharArray("ABC-123")+"\r\n"+body, expanded)
		// the documented token syntax is unchanged on Windows
		require.Contains(t, expanded, "$FLEET_VAR_HOST_UUID ${FLEET_VAR_HOST_UUID}")
		require.NotContains(t, body, "ABC-123")
	})

	t.Run("PowerShell param block keeps its place", func(t *testing.T) {
		svc, ctx, _ := newSvcAndCtx(fleet.TierPremium)
		h := *host
		h.Platform = "windows"
		const body = "param($Foo = \"bar\")\r\nWrite-Output $FLEET_VAR_HOST_UUID\r\n"
		expanded, failMsg, err := svc.expandScriptHostValues(ctx, &h, body)
		require.NoError(t, err)
		require.Empty(t, failMsg)
		require.Equal(t, "param($Foo = \"bar\")\r\n"+
			"$FLEET_VAR_HOST_UUID = "+variables.PowerShellCharArray("ABC-123")+"\r\n"+
			"Write-Output $FLEET_VAR_HOST_UUID\r\n", expanded)
	})

	t.Run("a variable in a param default fails", func(t *testing.T) {
		svc, ctx, _ := newSvcAndCtx(fleet.TierPremium)
		h := *host
		h.Platform = "windows"
		expanded, failMsg, err := svc.expandScriptHostValues(ctx, &h,
			"param($Foo = $FLEET_VAR_HOST_UUID)\r\nWrite-Output $Foo\r\n")
		require.NoError(t, err)
		require.Empty(t, expanded)
		require.Equal(t, powerShellParamBlockMsg, failMsg)
	})

	t.Run("python scripts get escaped values", func(t *testing.T) {
		svc, ctx, _ := newSvcAndCtx(fleet.TierPremium)
		for _, shebang := range []string{
			"#!/usr/bin/env python3", "#!/usr/bin/python3", "#!/opt/homebrew/bin/python3.12",
		} {
			expanded, failMsg, err := svc.expandScriptHostValues(ctx, host,
				shebang+"\nprint(\"uuid: $FLEET_VAR_HOST_UUID\")\n")
			require.NoError(t, err)
			require.Empty(t, failMsg)
			require.Equal(t, shebang+"\nprint(\"uuid: "+variables.PythonEscape("ABC-123")+"\")\n", expanded)
			require.NotContains(t, expanded, "ABC-123")
		}
	})

	// HOST_END_USER_IDP_USERNAME is a prefix of HOST_END_USER_IDP_USERNAME_LOCAL_PART,
	// so replacing the shorter name first corrupts the longer token
	t.Run("python substitution order does not corrupt overlapping names", func(t *testing.T) {
		svc, ctx, ds := newSvcAndCtx(fleet.TierPremium)
		mockScimUser(ds, scimUser)
		const body = "#!/usr/bin/env python3\n" +
			"print(\"u: $FLEET_VAR_HOST_END_USER_IDP_USERNAME\")\n" +
			"print(\"l: $FLEET_VAR_HOST_END_USER_IDP_USERNAME_LOCAL_PART\")\n"
		want := "#!/usr/bin/env python3\n" +
			"print(\"u: " + variables.PythonEscape("user@example.com") + "\")\n" +
			"print(\"l: " + variables.PythonEscape("user") + "\")\n"

		// map iteration order is unspecified, so a single pass can pass by luck
		for range 100 {
			expanded, failMsg, err := svc.expandScriptHostValues(ctx, host, body)
			require.NoError(t, err)
			require.Empty(t, failMsg)
			require.Equal(t, want, expanded)
		}
	})

	t.Run("python values carrying source stay literal", func(t *testing.T) {
		svc, ctx, ds := newSvcAndCtx(fleet.TierPremium)
		payload := "X\")\nimport os\nos.system(\"touch /tmp/pwned\")\nprint(\""
		u := *scimUser
		u.Department = &payload
		mockScimUser(ds, &u)
		expanded, failMsg, err := svc.expandScriptHostValues(ctx, host,
			"#!/usr/bin/env python3\nprint(\"$FLEET_VAR_HOST_END_USER_IDP_DEPARTMENT\")\n")
		require.NoError(t, err)
		require.Empty(t, failMsg)
		require.NotContains(t, expanded, "os.system")
		require.Contains(t, expanded, variables.PythonEscape(payload))
	})

	t.Run("python scripts without variables are unchanged", func(t *testing.T) {
		svc, ctx, _ := newSvcAndCtx(fleet.TierPremium)
		const contents = "#!/usr/bin/env python3\nprint(\"hello\")\n"
		expanded, failMsg, err := svc.expandScriptHostValues(ctx, host, contents)
		require.NoError(t, err)
		require.Empty(t, failMsg)
		require.Equal(t, contents, expanded)
	})

	t.Run("custom host vitals", func(t *testing.T) {
		mockVitals := func(ds *mock.Store, vitals ...fleet.HostCustomHostVital) {
			ds.GetHostCustomHostVitalsFunc = func(ctx context.Context, hostID uint) ([]fleet.HostCustomHostVital, error) {
				require.Equal(t, host.ID, hostID)
				return vitals, nil
			}
		}
		vitals := []fleet.HostCustomHostVital{
			{CustomHostVitalID: 1, Name: "Asset tag", Value: "Cost $100"},
			{CustomHostVitalID: 12, Name: "Desk", Value: "Desk \"A\" 12"},
			{CustomHostVitalID: 7, Name: "Owner", Value: "Brayan`s Mac"},
			{CustomHostVitalID: 9, Name: "Serial tag"},
		}

		t.Run("values are defined ahead of the body", func(t *testing.T) {
			svc, ctx, ds := newSvcAndCtx(fleet.TierPremium)
			mockVitals(ds, vitals...)
			const body = "#!/bin/sh\necho \"[$FLEET_HOST_VITAL_1]\" \"[${FLEET_HOST_VITAL_12}]\" \"[$FLEET_HOST_VITAL_7]\" $FLEET_VAR_HOST_UUID\n"
			expanded, failMsg, err := svc.expandScriptHostValues(ctx, host, body)
			require.NoError(t, err)
			require.Empty(t, failMsg)
			requireNamedVarsDelivered(t, expanded, body, map[string]string{
				"FLEET_HOST_VITAL_1":  "Cost $100",
				"FLEET_HOST_VITAL_12": "Desk \"A\" 12",
				"FLEET_HOST_VITAL_7":  "Brayan`s Mac",
				"FLEET_VAR_HOST_UUID": "ABC-123",
			})
		})

		// custom host vitals work on Free; only Fleet variables require Premium
		t.Run("vitals alone resolve without Premium", func(t *testing.T) {
			svc, ctx, ds := newSvcAndCtx(fleet.TierFree)
			mockVitals(ds, vitals...)
			const body = "echo $FLEET_HOST_VITAL_1\n"
			expanded, failMsg, err := svc.expandScriptHostValues(ctx, host, body)
			require.NoError(t, err)
			require.Empty(t, failMsg)
			requireNamedVarsDelivered(t, expanded, body, map[string]string{"FLEET_HOST_VITAL_1": "Cost $100"})
		})

		t.Run("windows hosts get PowerShell assignments", func(t *testing.T) {
			svc, ctx, ds := newSvcAndCtx(fleet.TierPremium)
			mockVitals(ds, vitals...)
			h := *host
			h.Platform = "windows"
			const body = "Write-Output \"[$FLEET_HOST_VITAL_1]\""
			expanded, failMsg, err := svc.expandScriptHostValues(ctx, &h, body)
			require.NoError(t, err)
			require.Empty(t, failMsg)
			require.Equal(t, "$FLEET_HOST_VITAL_1 = "+variables.PowerShellCharArray("Cost $100")+"\r\n"+body, expanded)
		})

		t.Run("zero-padded references get the value", func(t *testing.T) {
			svc, ctx, ds := newSvcAndCtx(fleet.TierPremium)
			mockVitals(ds, vitals...)
			const body = "echo $FLEET_HOST_VITAL_01 ${FLEET_HOST_VITAL_1}\n"
			expanded, failMsg, err := svc.expandScriptHostValues(ctx, host, body)
			require.NoError(t, err)
			require.Empty(t, failMsg)
			requireNamedVarsDelivered(t, expanded, body, map[string]string{
				"FLEET_HOST_VITAL_01": "Cost $100",
				"FLEET_HOST_VITAL_1":  "Cost $100",
			})

			expanded, failMsg, err = svc.expandScriptHostValues(ctx, host, "#!/usr/bin/env python3\nprint(\"$FLEET_HOST_VITAL_01\")\n")
			require.NoError(t, err)
			require.Empty(t, failMsg)
			require.Equal(t, "#!/usr/bin/env python3\nprint(\""+variables.PythonEscape("Cost $100")+"\")\n", expanded)
		})

		t.Run("vitals in a PowerShell param() default fail the script", func(t *testing.T) {
			svc, ctx, ds := newSvcAndCtx(fleet.TierPremium)
			mockVitals(ds, vitals...)
			h := *host
			h.Platform = "windows"
			_, failMsg, err := svc.expandScriptHostValues(ctx, &h, "param($Tag = \"$FLEET_HOST_VITAL_1\")\r\nWrite-Output $Tag\r\n")
			require.NoError(t, err)
			require.Equal(t, powerShellParamBlockMsg, failMsg)
		})

		t.Run("python gets escaped values without corrupting longer ids", func(t *testing.T) {
			svc, ctx, ds := newSvcAndCtx(fleet.TierPremium)
			mockVitals(ds, vitals...)
			expanded, failMsg, err := svc.expandScriptHostValues(ctx, host,
				"#!/usr/bin/env python3\nprint(\"$FLEET_HOST_VITAL_1 ${FLEET_HOST_VITAL_12} $FLEET_VAR_HOST_UUID\")\n")
			require.NoError(t, err)
			require.Empty(t, failMsg)
			require.Equal(t, "#!/usr/bin/env python3\nprint(\""+
				variables.PythonEscape("Cost $100")+" "+variables.PythonEscape("Desk \"A\" 12")+" "+variables.PythonEscape("ABC-123")+
				"\")\n", expanded)

			python, err := exec.LookPath("python3")
			if err != nil {
				t.Skip("python3 not installed")
			}
			out, err := exec.CommandContext(ctx, python, "-c", expanded).Output()
			require.NoError(t, err)
			require.Equal(t, "Cost $100 Desk \"A\" 12 ABC-123\n", string(out))
		})

		t.Run("missing values fail alongside Fleet variable failures", func(t *testing.T) {
			svc, ctx, ds := newSvcAndCtx(fleet.TierPremium)
			mockVitals(ds, vitals[0], fleet.HostCustomHostVital{CustomHostVitalID: 12, Name: "Desk"}, vitals[3])
			mockScimUser(ds, nil)
			expanded, failMsg, err := svc.expandScriptHostValues(ctx, host,
				"echo $FLEET_HOST_VITAL_9 $FLEET_HOST_VITAL_1 $FLEET_HOST_VITAL_12 $FLEET_VAR_HOST_END_USER_IDP_USERNAME")
			require.NoError(t, err)
			require.Empty(t, expanded)
			require.Equal(t, []string{
				"There is no IdP username for this host. Fleet couldn't populate $FLEET_VAR_HOST_END_USER_IDP_USERNAME.",
				"Couldn't populate the custom host vitals Serial tag ($FLEET_HOST_VITAL_9), Desk ($FLEET_HOST_VITAL_12) because there's no value set for this host.",
			}, strings.Split(failMsg, "\n"))
		})

		t.Run("a NUL in a value fails", func(t *testing.T) {
			svc, ctx, ds := newSvcAndCtx(fleet.TierPremium)
			mockVitals(ds, fleet.HostCustomHostVital{CustomHostVitalID: 3, Name: "Bad", Value: "a\x00b"})
			expanded, failMsg, err := svc.expandScriptHostValues(ctx, host, "echo $FLEET_HOST_VITAL_3")
			require.NoError(t, err)
			require.Empty(t, expanded)
			require.Equal(t, "The value for $FLEET_HOST_VITAL_3 contains an invalid character. Fleet couldn't populate it.", failMsg)
		})
	})

	t.Run("unknown platform fails instead of guessing an interpreter", func(t *testing.T) {
		svc, ctx, _ := newSvcAndCtx(fleet.TierPremium)
		h := *host
		h.Platform = ""
		expanded, failMsg, err := svc.expandScriptHostValues(ctx, &h, "echo $FLEET_VAR_HOST_UUID")
		require.NoError(t, err)
		require.Empty(t, expanded)
		require.Equal(t, noPlatformMsg, failMsg)
	})

	t.Run("NUL in a value is a resolution failure", func(t *testing.T) {
		svc, ctx, ds := newSvcAndCtx(fleet.TierPremium)
		u := *scimUser
		u.Department = new("Eng\x00ineering")
		mockScimUser(ds, &u)
		expanded, failMsg, err := svc.expandScriptHostValues(ctx, host,
			"echo $FLEET_VAR_HOST_END_USER_IDP_DEPARTMENT")
		require.NoError(t, err)
		require.Empty(t, expanded)
		require.Contains(t, failMsg, "contains an invalid character")
	})

	t.Run("missing IdP user is a resolution failure", func(t *testing.T) {
		svc, ctx, ds := newSvcAndCtx(fleet.TierPremium)
		mockScimUser(ds, nil)
		expanded, failMsg, err := svc.expandScriptHostValues(ctx, host,
			"echo $FLEET_VAR_HOST_END_USER_IDP_USERNAME")
		require.NoError(t, err)
		require.Empty(t, expanded)
		require.Contains(t, failMsg, "There is no IdP username for this host. Fleet couldn't populate $FLEET_VAR_HOST_END_USER_IDP_USERNAME.")
	})

	t.Run("missing IdP external ID is a resolution failure", func(t *testing.T) {
		svc, ctx, ds := newSvcAndCtx(fleet.TierPremium)
		u := *scimUser
		u.ExternalID = nil
		mockScimUser(ds, &u)
		expanded, failMsg, err := svc.expandScriptHostValues(ctx, host,
			"echo $FLEET_VAR_HOST_END_USER_IDP_EXTERNAL_ID")
		require.NoError(t, err)
		require.Empty(t, expanded)
		require.Contains(t, failMsg, "There is no IdP external ID for this host. Fleet couldn't populate $FLEET_VAR_HOST_END_USER_IDP_EXTERNAL_ID.")
	})

	t.Run("multiple failures accumulate", func(t *testing.T) {
		svc, ctx, ds := newSvcAndCtx(fleet.TierPremium)
		mockScimUser(ds, nil)
		h := *host
		h.HardwareSerial = ""
		_, failMsg, err := svc.expandScriptHostValues(ctx, &h,
			"echo $FLEET_VAR_HOST_HARDWARE_SERIAL $FLEET_VAR_HOST_END_USER_IDP_USERNAME")
		require.NoError(t, err)
		require.Contains(t, failMsg, "There is no hardware serial for this host.")
		require.Contains(t, failMsg, "There is no IdP username for this host.")
		require.Len(t, splitLines(failMsg), 2)
	})

	t.Run("unsupported variable names are left untouched", func(t *testing.T) {
		svc, ctx, _ := newSvcAndCtx(fleet.TierPremium)
		const body = "echo $FLEET_VAR_SOMETHING_ELSE and $FLEET_VAR_HOST_UUID"
		expanded, failMsg, err := svc.expandScriptHostValues(ctx, host, body)
		require.NoError(t, err)
		require.Empty(t, failMsg)
		requireVarsDelivered(t, expanded, body, map[string]string{"HOST_UUID": "ABC-123"})

		// only unsupported names means no preamble at all, on any interpreter
		const onlyUnsupported = "#!/usr/bin/env python3\nprint(\"$FLEET_VAR_SOMETHING_ELSE\")\n"
		expanded, failMsg, err = svc.expandScriptHostValues(ctx, host, onlyUnsupported)
		require.NoError(t, err)
		require.Empty(t, failMsg)
		require.Equal(t, onlyUnsupported, expanded)
	})

	t.Run("variables on free license fail instead of expanding", func(t *testing.T) {
		svc, ctx, _ := newSvcAndCtx(fleet.TierFree)
		expanded, failMsg, err := svc.expandScriptHostValues(ctx, host, "echo $FLEET_VAR_HOST_UUID")
		require.NoError(t, err)
		require.Empty(t, expanded)
		require.Contains(t, failMsg, "Fleet Premium license")

		// variable-free content is unaffected on free
		expanded, failMsg, err = svc.expandScriptHostValues(ctx, host, "echo hello")
		require.NoError(t, err)
		require.Empty(t, failMsg)
		require.Equal(t, "echo hello", expanded)
	})

	t.Run("NDES challenge", func(t *testing.T) {
		const challenge = "8CE317021F690069"
		ndesCA := &fleet.NDESSCEPProxyCA{
			URL: "https://ndes.example.com/certsrv/mscep/mscep.dll", AdminURL: "https://ndes.example.com/certsrv/mscep_admin/",
			Username: "admin", Password: "secret",
		}
		type ndesCalls struct {
			// every fetch consumes a one-time password from the NDES cache
			fetches   int
			caLookups int
		}
		newNDESSvc := func(t *testing.T, ca *fleet.NDESSCEPProxyCA, challengeErr error) (*Service, context.Context, *mock.Store, *ndesCalls) {
			svc, ctx, ds := newSvcAndCtx(fleet.TierPremium)
			calls := &ndesCalls{}
			ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
				require.True(t, includeSecrets)
				calls.caLookups++
				return &fleet.GroupedCertificateAuthorities{NDESSCEP: ca}, nil
			}
			svc.scepConfigService = &scep_mock.SCEPConfigService{
				GetNDESSCEPChallengeFunc: func(ctx context.Context, proxy fleet.NDESSCEPProxyCA) (string, error) {
					calls.fetches++
					require.Equal(t, *ndesCA, proxy)
					if challengeErr != nil {
						return "", challengeErr
					}
					return challenge, nil
				},
			}
			return svc, ctx, ds, calls
		}

		t.Run("resolves to a fresh challenge on each interpreter", func(t *testing.T) {
			const body = "challengePassword = $FLEET_VAR_NDES_SCEP_CHALLENGE"
			svc, ctx, _, calls := newNDESSvc(t, ndesCA, nil)
			h := *host
			h.Platform = "ubuntu"
			expanded, failMsg, err := svc.expandScriptHostValues(ctx, &h, body)
			require.NoError(t, err)
			require.Empty(t, failMsg)
			requireVarsDelivered(t, expanded, body, map[string]string{"NDES_SCEP_CHALLENGE": challenge})

			h.Platform = "windows"
			expanded, failMsg, err = svc.expandScriptHostValues(ctx, &h, body)
			require.NoError(t, err)
			require.Empty(t, failMsg)
			require.Equal(t, "$FLEET_VAR_NDES_SCEP_CHALLENGE = "+variables.PowerShellCharArray(challenge)+"\r\n"+body, expanded)

			// a param() block without variables keeps its place ahead of the value
			expanded, failMsg, err = svc.expandScriptHostValues(ctx, &h, "param($Foo = \"bar\")\r\n"+body)
			require.NoError(t, err)
			require.Empty(t, failMsg)
			require.Equal(t, "param($Foo = \"bar\")\r\n$FLEET_VAR_NDES_SCEP_CHALLENGE = "+variables.PowerShellCharArray(challenge)+"\r\n"+body, expanded)

			h.Platform = "ubuntu"
			expanded, failMsg, err = svc.expandScriptHostValues(ctx, &h,
				"#!/usr/bin/env python3\nprint(\"$FLEET_VAR_NDES_SCEP_CHALLENGE\")\n")
			require.NoError(t, err)
			require.Empty(t, failMsg)
			require.Equal(t, "#!/usr/bin/env python3\nprint(\""+variables.PythonEscape(challenge)+"\")\n", expanded)

			// one challenge per script fetch
			require.Equal(t, 4, calls.fetches)
		})

		t.Run("referenced twice consumes one challenge", func(t *testing.T) {
			const body = "a=$FLEET_VAR_NDES_SCEP_CHALLENGE\nb=${FLEET_VAR_NDES_SCEP_CHALLENGE}\necho $FLEET_VAR_HOST_UUID"
			svc, ctx, _, calls := newNDESSvc(t, ndesCA, nil)
			expanded, failMsg, err := svc.expandScriptHostValues(ctx, host, body)
			require.NoError(t, err)
			require.Empty(t, failMsg)
			requireVarsDelivered(t, expanded, body, map[string]string{"NDES_SCEP_CHALLENGE": challenge, "HOST_UUID": "ABC-123"})
			require.Equal(t, 1, calls.fetches)
		})

		t.Run("scripts without it never look up the CA", func(t *testing.T) {
			svc, ctx, _, calls := newNDESSvc(t, ndesCA, nil)
			for _, contents := range []string{"echo hello", "echo $FLEET_VAR_HOST_UUID", "echo $FLEET_VAR_NDES_SCEP_PROXY_URL"} {
				_, failMsg, err := svc.expandScriptHostValues(ctx, host, contents)
				require.NoError(t, err)
				require.Empty(t, failMsg)
			}
			require.Zero(t, calls.caLookups)
			require.Zero(t, calls.fetches)
		})

		t.Run("NDES not configured", func(t *testing.T) {
			svc, ctx, ds, calls := newNDESSvc(t, nil, nil)
			expanded, failMsg, err := svc.expandScriptHostValues(ctx, host, "echo $FLEET_VAR_NDES_SCEP_CHALLENGE")
			require.NoError(t, err)
			require.Empty(t, expanded)
			require.Equal(t, fleet.NDESNotConfiguredMsg, failMsg)

			// accumulates with other failures like any unresolvable variable
			mockScimUser(ds, nil)
			_, failMsg, err = svc.expandScriptHostValues(ctx, host,
				"echo $FLEET_VAR_NDES_SCEP_CHALLENGE $FLEET_VAR_HOST_END_USER_IDP_USERNAME")
			require.NoError(t, err)
			require.ElementsMatch(t, []string{
				fleet.NDESNotConfiguredMsg,
				"There is no IdP username for this host. Fleet couldn't populate $FLEET_VAR_HOST_END_USER_IDP_USERNAME.",
			}, splitLines(failMsg))
			require.Zero(t, calls.fetches)
		})

		// the message for each cause is covered by TestNDESChallengeErrorToDetail
		t.Run("challenge failure is a failed run", func(t *testing.T) {
			challengeErr := scep.NewNDESTransientError("NDES admin URL returned status 503")
			svc, ctx, _, calls := newNDESSvc(t, ndesCA, challengeErr)
			expanded, failMsg, err := svc.expandScriptHostValues(ctx, host, "echo $FLEET_VAR_NDES_SCEP_CHALLENGE")
			require.NoError(t, err)
			require.Empty(t, expanded)
			// scripts get the variant that doesn't promise a retry
			require.Equal(t, scep.NDESChallengeErrorToScriptDetail(challengeErr), failMsg)
			require.Equal(t, 1, calls.fetches)
		})

		t.Run("no challenge is consumed when the script can't run anyway", func(t *testing.T) {
			svc, ctx, ds, calls := newNDESSvc(t, ndesCA, nil)
			mockScimUser(ds, nil)
			_, failMsg, err := svc.expandScriptHostValues(ctx, host,
				"echo $FLEET_VAR_NDES_SCEP_CHALLENGE $FLEET_VAR_HOST_END_USER_IDP_USERNAME")
			require.NoError(t, err)
			require.Equal(t, "There is no IdP username for this host. Fleet couldn't populate $FLEET_VAR_HOST_END_USER_IDP_USERNAME.", failMsg)

			h := *host
			h.Platform = "windows"
			_, failMsg, err = svc.expandScriptHostValues(ctx, &h,
				"param($Foo = $FLEET_VAR_HOST_UUID)\r\nWrite-Output $FLEET_VAR_NDES_SCEP_CHALLENGE\r\n")
			require.NoError(t, err)
			require.Equal(t, powerShellParamBlockMsg, failMsg)

			require.Zero(t, calls.fetches)
		})

		t.Run("a dropped request is an infrastructure error", func(t *testing.T) {
			svc, ctx, _, _ := newNDESSvc(t, ndesCA, nil)
			ctx, cancel := context.WithCancel(ctx)
			svc.scepConfigService.(*scep_mock.SCEPConfigService).GetNDESSCEPChallengeFunc = func(ctx context.Context, proxy fleet.NDESSCEPProxyCA) (string, error) {
				cancel()
				return "", ctx.Err()
			}
			_, failMsg, err := svc.expandScriptHostValues(ctx, host, "echo $FLEET_VAR_NDES_SCEP_CHALLENGE")
			require.ErrorIs(t, err, context.Canceled)
			require.Empty(t, failMsg)
		})

		t.Run("CA lookup error is an infrastructure error", func(t *testing.T) {
			svc, ctx, ds, calls := newNDESSvc(t, ndesCA, nil)
			ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
				return nil, errors.New("db down")
			}
			_, failMsg, err := svc.expandScriptHostValues(ctx, host, "echo $FLEET_VAR_NDES_SCEP_CHALLENGE")
			require.ErrorContains(t, err, "db down")
			require.Empty(t, failMsg)
			require.Zero(t, calls.fetches)
		})
	})
}

// requireVarsDelivered asserts each variable is defined in the preamble, that
// the body still carries its tokens, and that no value leaked into the body.
func requireVarsDelivered(t *testing.T, expanded, wantBody string, vars map[string]string) {
	t.Helper()
	named := make(map[string]string, len(vars))
	for name, value := range vars {
		named[fleet.ServerVarPrefix+name] = value
	}
	requireNamedVarsDelivered(t, expanded, wantBody, named)
}

// requireNamedVarsDelivered is requireVarsDelivered keyed by the full variable
// name, for custom host vitals.
func requireNamedVarsDelivered(t *testing.T, expanded, wantBody string, vars map[string]string) {
	t.Helper()
	for name, value := range vars {
		require.Contains(t, expanded, name+"="+variables.PosixQuote(value))
	}
	body := stripPreamble(t, expanded)
	require.Equal(t, wantBody, body)
	for name, value := range vars {
		// a value the admin already wrote into the body proves nothing
		if value != "" && !strings.Contains(wantBody, value) {
			require.NotContains(t, body, value, "value for %s reached the script body", name)
		}
	}
}

// stripPreamble removes the preamble, which spans more than three lines when a
// value contains newlines.
func stripPreamble(t *testing.T, contents string) string {
	t.Helper()
	lines := strings.Split(contents, "\n")
	start := slices.IndexFunc(lines, func(l string) bool { return strings.HasPrefix(l, "__fleet_lc=") })
	require.GreaterOrEqual(t, start, 0, "no preamble found in %q", contents)
	end := slices.IndexFunc(lines[start:], func(l string) bool { return strings.HasPrefix(l, "LC_ALL=${__fleet_lc}") })
	require.GreaterOrEqual(t, end, 0, "unterminated preamble in %q", contents)
	return strings.Join(slices.Concat(lines[:start], lines[start+end+1:]), "\n")
}

func splitLines(s string) []string {
	var lines []string
	for line := range strings.SplitSeq(s, "\n") {
		if line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

func TestGetHostScriptFleetVariables(t *testing.T) {
	newSvcAndCtx := func(t *testing.T, host *fleet.Host, storedContents string, storedExitCode *int64) (fleet.Service, context.Context, *mock.Store) {
		ds := new(mock.Store)
		lic := &fleet.LicenseInfo{Tier: fleet.TierPremium, Expiration: time.Now().Add(24 * time.Hour)}
		svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{License: lic, SkipCreateTestUsers: true})
		ctx = test.HostContext(ctx, host)

		ds.GetHostScriptExecutionResultFunc = func(ctx context.Context, execID string) (*fleet.HostScriptResult, error) {
			return &fleet.HostScriptResult{
				HostID:         host.ID,
				ExecutionID:    execID,
				ScriptContents: storedContents,
				ExitCode:       storedExitCode,
			}, nil
		}
		ds.ExpandEmbeddedSecretsFunc = func(ctx context.Context, document string) (string, error) {
			return document, nil
		}
		return svc, ctx, ds
	}

	host := &fleet.Host{
		ID:             42,
		UUID:           "ABC-123",
		HardwareSerial: "SERIAL-1",
		Platform:       "ubuntu",
	}

	t.Run("variables expand for the fetching host", func(t *testing.T) {
		svc, ctx, ds := newSvcAndCtx(t, host, "echo $FLEET_VAR_HOST_UUID on $FLEET_VAR_HOST_PLATFORM", nil)

		// pin the ordering: secrets expansion runs before fleet variables, so
		// its input must still contain the unexpanded variable references
		ds.ExpandEmbeddedSecretsFunc = func(ctx context.Context, document string) (string, error) {
			require.Contains(t, document, "$FLEET_VAR_HOST_UUID")
			return document, nil
		}

		script, err := svc.GetHostScript(ctx, "exec-1")
		require.NoError(t, err)
		requireVarsDelivered(t, script.ScriptContents, "echo $FLEET_VAR_HOST_UUID on $FLEET_VAR_HOST_PLATFORM",
			map[string]string{"HOST_UUID": "ABC-123", "HOST_PLATFORM": "ubuntu"})
		require.Nil(t, script.ExitCode)
		require.True(t, ds.ExpandEmbeddedSecretsFuncInvoked)
	})

	t.Run("unresolvable variable records failed result and returns marked script", func(t *testing.T) {
		cases := map[string]struct {
			contents   string
			setup      func(ds *mock.Store)
			wantOutput string
		}{
			"missing IdP user": {
				contents: "echo $FLEET_VAR_HOST_END_USER_IDP_USERNAME",
				setup: func(ds *mock.Store) {
					ds.ScimUserByHostIDFunc = func(ctx context.Context, hostID uint) (*fleet.HostScimUser, error) {
						return nil, newNotFoundError()
					}
					ds.ListHostDeviceMappingFunc = func(ctx context.Context, hostID uint) ([]*fleet.HostDeviceMapping, error) {
						return nil, nil
					}
				},
				wantOutput: "There is no IdP username for this host. Fleet couldn't populate $FLEET_VAR_HOST_END_USER_IDP_USERNAME.",
			},
			"NDES not configured": {
				contents: "echo $FLEET_VAR_NDES_SCEP_CHALLENGE",
				setup: func(ds *mock.Store) {
					ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
						return &fleet.GroupedCertificateAuthorities{}, nil
					}
				},
				wantOutput: fleet.NDESNotConfiguredMsg,
			},
			"custom host vital without a value": {
				contents: "echo \"[$FLEET_HOST_VITAL_9]\"",
				setup: func(ds *mock.Store) {
					ds.GetHostCustomHostVitalsFunc = func(ctx context.Context, hostID uint) ([]fleet.HostCustomHostVital, error) {
						return []fleet.HostCustomHostVital{{CustomHostVitalID: 9, Name: "Serial tag"}}, nil
					}
				},
				wantOutput: "Couldn't populate the custom host vital Serial tag ($FLEET_HOST_VITAL_9) because there's no value set for this host.",
			},
		}
		for name, c := range cases {
			t.Run(name, func(t *testing.T) {
				svc, ctx, ds := newSvcAndCtx(t, host, c.contents, nil)
				c.setup(ds)
				var savedResult *fleet.HostScriptResultPayload
				ds.SetHostScriptExecutionResultFunc = func(ctx context.Context, result *fleet.HostScriptResultPayload, attemptNumber *int) (*fleet.HostScriptResult, string, error) {
					savedResult = result
					exitCode := int64(result.ExitCode)
					return &fleet.HostScriptResult{
						HostID:      result.HostID,
						ExecutionID: result.ExecutionID,
						Output:      result.Output,
						ExitCode:    &exitCode,
					}, "", nil
				}
				var setupExperienceStatus fleet.SetupExperienceStatusResultStatus
				ds.MaybeUpdateSetupExperienceScriptStatusFunc = func(ctx context.Context, hostUUID string, executionID string, status fleet.SetupExperienceStatusResultStatus) (bool, error) {
					setupExperienceStatus = status
					return false, nil
				}

				script, err := svc.GetHostScript(ctx, "exec-1")
				require.NoError(t, err)

				// the failure was recorded through the normal result-saving path
				require.NotNil(t, savedResult)
				require.Equal(t, fleet.ExitCodeFleetVarResolutionFailed, savedResult.ExitCode)
				require.Equal(t, c.wantOutput, savedResult.Output)
				require.Equal(t, host.ID, savedResult.HostID)

				// a setup experience script is marked failed so enrollment moves on
				require.Equal(t, fleet.SetupExperienceStatusFailure, setupExperienceStatus)

				// the returned script carries the exit code so fleetd skips it and
				// keeps processing its queue
				require.NotNil(t, script.ExitCode)
				require.EqualValues(t, fleet.ExitCodeFleetVarResolutionFailed, *script.ExitCode)
			})
		}
	})

	t.Run("already-completed execution is not re-recorded", func(t *testing.T) {
		svc, ctx, ds := newSvcAndCtx(t, host, "echo $FLEET_VAR_HOST_END_USER_IDP_USERNAME",
			new(int64(fleet.ExitCodeFleetVarResolutionFailed)))

		script, err := svc.GetHostScript(ctx, "exec-1")
		require.NoError(t, err)
		require.EqualValues(t, fleet.ExitCodeFleetVarResolutionFailed, *script.ExitCode)
		require.False(t, ds.SetHostScriptExecutionResultFuncInvoked)
	})

	t.Run("internal scripts without variables are unchanged", func(t *testing.T) {
		const lockScript = "#!/bin/sh\npmset displaysleepnow && shutdown -h now\n"
		svc, ctx, _ := newSvcAndCtx(t, host, lockScript, nil)
		script, err := svc.GetHostScript(ctx, "exec-1")
		require.NoError(t, err)
		require.Equal(t, lockScript, script.ScriptContents)
	})
}

func TestGetSoftwareInstallDetailsFleetVariables(t *testing.T) {
	host := &fleet.Host{
		ID:             42,
		UUID:           "ABC-123",
		HardwareSerial: "SERIAL-1",
		Platform:       "ubuntu",
		OsqueryHostID:  new("osquery-42"),
	}

	newSvcAndCtx := func(t *testing.T, details *fleet.SoftwareInstallDetails, scepConfig fleet.SCEPConfigService) (fleet.Service, context.Context, *mock.Store) {
		ds := new(mock.Store)
		lic := &fleet.LicenseInfo{Tier: fleet.TierPremium, Expiration: time.Now().Add(24 * time.Hour)}
		svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{License: lic, SkipCreateTestUsers: true, SCEPConfigService: scepConfig})
		ctx = test.HostContext(ctx, host)
		ds.GetSoftwareInstallDetailsFunc = func(ctx context.Context, executionID string) (*fleet.SoftwareInstallDetails, error) {
			// a copy, since the service expands the scripts in place
			fetched := *details
			return &fetched, nil
		}
		return svc, ctx, ds
	}

	t.Run("variables expand in all three scripts", func(t *testing.T) {
		var fetches int
		scepConfig := &scep_mock.SCEPConfigService{
			GetNDESSCEPChallengeFunc: func(ctx context.Context, proxy fleet.NDESSCEPProxyCA) (string, error) {
				fetches++
				return fmt.Sprintf("challenge-%d", fetches), nil
			},
		}
		svc, ctx, ds := newSvcAndCtx(t, &fleet.SoftwareInstallDetails{
			HostID:            host.ID,
			ExecutionID:       "install-1",
			InstallScript:     "install $FLEET_VAR_HOST_HARDWARE_SERIAL $FLEET_VAR_NDES_SCEP_CHALLENGE",
			PostInstallScript: "post ${FLEET_VAR_HOST_UUID} $FLEET_VAR_NDES_SCEP_CHALLENGE",
			UninstallScript:   "uninstall $FLEET_VAR_HOST_PLATFORM",
		}, scepConfig)
		ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
			return &fleet.GroupedCertificateAuthorities{NDESSCEP: &fleet.NDESSCEPProxyCA{AdminURL: "https://ndes.example.com/certsrv/mscep_admin/"}}, nil
		}

		details, err := svc.GetSoftwareInstallDetails(ctx, "install-1")
		require.NoError(t, err)
		requireVarsDelivered(t, details.InstallScript, "install $FLEET_VAR_HOST_HARDWARE_SERIAL $FLEET_VAR_NDES_SCEP_CHALLENGE",
			map[string]string{"HOST_HARDWARE_SERIAL": "SERIAL-1", "NDES_SCEP_CHALLENGE": "challenge-1"})
		requireVarsDelivered(t, details.PostInstallScript, "post ${FLEET_VAR_HOST_UUID} $FLEET_VAR_NDES_SCEP_CHALLENGE",
			map[string]string{"HOST_UUID": "ABC-123", "NDES_SCEP_CHALLENGE": "challenge-2"})
		requireVarsDelivered(t, details.UninstallScript, "uninstall $FLEET_VAR_HOST_PLATFORM",
			map[string]string{"HOST_PLATFORM": "ubuntu"})
		// each script gets its own challenge, since a challenge is single use
		require.Equal(t, 2, fetches)
	})

	t.Run("scripts without variables are unchanged", func(t *testing.T) {
		svc, ctx, _ := newSvcAndCtx(t, &fleet.SoftwareInstallDetails{
			HostID:        host.ID,
			ExecutionID:   "install-1",
			InstallScript: "install --flag",
		}, nil)

		details, err := svc.GetSoftwareInstallDetails(ctx, "install-1")
		require.NoError(t, err)
		require.Equal(t, "install --flag", details.InstallScript)
		require.Empty(t, details.PostInstallScript)
	})

	t.Run("unresolvable variable records failed install and returns not found", func(t *testing.T) {
		svc, ctx, ds := newSvcAndCtx(t, &fleet.SoftwareInstallDetails{
			HostID:          host.ID,
			ExecutionID:     "install-1",
			InstallScript:   "install $FLEET_VAR_HOST_END_USER_IDP_USERNAME",
			UninstallScript: "uninstall $FLEET_VAR_HOST_END_USER_IDP_USERNAME",
		}, nil)
		ds.ScimUserByHostIDFunc = func(ctx context.Context, hostID uint) (*fleet.HostScimUser, error) {
			return nil, newNotFoundError()
		}
		ds.ListHostDeviceMappingFunc = func(ctx context.Context, hostID uint) ([]*fleet.HostDeviceMapping, error) {
			return nil, nil
		}
		hsi := &fleet.HostSoftwareInstallerResult{
			InstallUUID: "install-1",
			HostID:      host.ID,
			Status:      fleet.SoftwareInstallPending,
		}
		ds.GetSoftwareInstallResultsFunc = func(ctx context.Context, installUUID string) (*fleet.HostSoftwareInstallerResult, error) {
			return hsi, nil
		}
		var savedResult *fleet.HostSoftwareInstallResultPayload
		ds.SetHostSoftwareInstallResultFunc = func(ctx context.Context, result *fleet.HostSoftwareInstallResultPayload, attemptNumber *int) (bool, error) {
			savedResult = result
			return false, nil
		}
		ds.MaybeUpdateSetupExperienceSoftwareInstallStatusFunc = func(ctx context.Context, hostUUID string, executionID string, status fleet.SetupExperienceStatusResultStatus) (bool, error) {
			return false, nil
		}

		_, err := svc.GetSoftwareInstallDetails(ctx, "install-1")
		require.Error(t, err)
		require.True(t, fleet.IsNotFound(err), "expected not-found, got: %v", err)

		// the failure was recorded through the normal result-saving path, with
		// the identical failure reported once even though two scripts hit it
		require.NotNil(t, savedResult)
		require.NotNil(t, savedResult.InstallScriptExitCode)
		require.Equal(t, fleet.ExitCodeFleetVarResolutionFailed, *savedResult.InstallScriptExitCode)
		require.NotNil(t, savedResult.InstallScriptOutput)
		require.Equal(t, "There is no IdP username for this host. Fleet couldn't populate $FLEET_VAR_HOST_END_USER_IDP_USERNAME.", *savedResult.InstallScriptOutput)
	})

	t.Run("custom host vitals resolve, and a missing value records a failed install", func(t *testing.T) {
		svc, ctx, ds := newSvcAndCtx(t, &fleet.SoftwareInstallDetails{
			HostID:            host.ID,
			ExecutionID:       "install-1",
			InstallScript:     "install \"$FLEET_HOST_VITAL_1\"",
			PostInstallScript: "post \"$FLEET_HOST_VITAL_9\"",
		}, nil)
		ds.GetHostCustomHostVitalsFunc = func(ctx context.Context, hostID uint) ([]fleet.HostCustomHostVital, error) {
			return []fleet.HostCustomHostVital{
				{CustomHostVitalID: 1, Name: "Asset tag", Value: "Cost $100"},
				{CustomHostVitalID: 9, Name: "Serial tag"},
			}, nil
		}
		ds.GetSoftwareInstallResultsFunc = func(ctx context.Context, installUUID string) (*fleet.HostSoftwareInstallerResult, error) {
			return &fleet.HostSoftwareInstallerResult{InstallUUID: installUUID, HostID: host.ID, Status: fleet.SoftwareInstallPending}, nil
		}
		var savedResult *fleet.HostSoftwareInstallResultPayload
		ds.SetHostSoftwareInstallResultFunc = func(ctx context.Context, result *fleet.HostSoftwareInstallResultPayload, attemptNumber *int) (bool, error) {
			savedResult = result
			return false, nil
		}
		ds.MaybeUpdateSetupExperienceSoftwareInstallStatusFunc = func(ctx context.Context, hostUUID string, executionID string, status fleet.SetupExperienceStatusResultStatus) (bool, error) {
			return false, nil
		}

		_, err := svc.GetSoftwareInstallDetails(ctx, "install-1")
		require.True(t, fleet.IsNotFound(err), "expected not-found, got: %v", err)
		require.NotNil(t, savedResult)
		require.Equal(t, fleet.ExitCodeFleetVarResolutionFailed, *savedResult.InstallScriptExitCode)
		require.Equal(t, "Couldn't populate the custom host vital Serial tag ($FLEET_HOST_VITAL_9) because there's no value set for this host.",
			*savedResult.InstallScriptOutput)

		// once the host has a value, every script gets it defined ahead of its body
		ds.GetHostCustomHostVitalsFunc = func(ctx context.Context, hostID uint) ([]fleet.HostCustomHostVital, error) {
			return []fleet.HostCustomHostVital{
				{CustomHostVitalID: 1, Name: "Asset tag", Value: "Cost $100"},
				{CustomHostVitalID: 9, Name: "Serial tag", Value: "Brayan`s Mac"},
			}, nil
		}
		details, err := svc.GetSoftwareInstallDetails(ctx, "install-1")
		require.NoError(t, err)
		requireNamedVarsDelivered(t, details.InstallScript, "install \"$FLEET_HOST_VITAL_1\"", map[string]string{"FLEET_HOST_VITAL_1": "Cost $100"})
		requireNamedVarsDelivered(t, details.PostInstallScript, "post \"$FLEET_HOST_VITAL_9\"", map[string]string{"FLEET_HOST_VITAL_9": "Brayan`s Mac"})
	})

	t.Run("already-recorded install failure is not re-recorded", func(t *testing.T) {
		svc, ctx, ds := newSvcAndCtx(t, &fleet.SoftwareInstallDetails{
			HostID:        host.ID,
			ExecutionID:   "install-1",
			InstallScript: "install $FLEET_VAR_HOST_END_USER_IDP_USERNAME",
		}, nil)
		ds.ScimUserByHostIDFunc = func(ctx context.Context, hostID uint) (*fleet.HostScimUser, error) {
			return nil, newNotFoundError()
		}
		ds.ListHostDeviceMappingFunc = func(ctx context.Context, hostID uint) ([]*fleet.HostDeviceMapping, error) {
			return nil, nil
		}
		ds.GetSoftwareInstallResultsFunc = func(ctx context.Context, installUUID string) (*fleet.HostSoftwareInstallerResult, error) {
			return &fleet.HostSoftwareInstallerResult{
				InstallUUID: "install-1",
				HostID:      host.ID,
				Status:      fleet.SoftwareInstallFailed,
			}, nil
		}

		_, err := svc.GetSoftwareInstallDetails(ctx, "install-1")
		require.Error(t, err)
		require.True(t, fleet.IsNotFound(err), "expected not-found, got: %v", err)
		require.False(t, ds.SetHostSoftwareInstallResultFuncInvoked)
	})
}
