package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/pkg/optjson"
	"github.com/fleetdm/fleet/v4/server/dev_mode"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/apple/mobileconfig"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func (s *integrationMDMTestSuite) TestAutofillConfigProfiles() {
	t := s.T()
	ctx := t.Context()

	s.Do("PATCH", "/api/latest/fleet/config", json.RawMessage(`{"server_settings": {"ai_features_disabled": false}}`), http.StatusOK)

	// The suite's license has no expiration, so it counts as expired and Fleet authenticates with a registration
	// secret, which starts out unregistered and is cleaned up afterward.
	deleteSecret := func(ctx context.Context) {
		require.NoError(t, s.ds.HardDeleteMDMConfigAsset(ctx, fleet.MDMAssetProfileGeneratorFleetServerSecret))
	}
	deleteSecret(ctx)
	// t.Context() is already canceled when cleanups run.
	t.Cleanup(func() { deleteSecret(context.Background()) })

	// A stand-in for fleetdm.com that registers Fleet and answers the profile route with whatever the subtest set.
	// A generation status other than 0 replaces the answer on both generation routes.
	var mu sync.Mutex
	var contentBody string
	var calls, registrations int
	var lastRequest, lastRegistration map[string]any
	var lastAuthorization string
	var generationStatus int
	var generationBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		calls++
		if r.URL.Path == autofillConfigProfileRegisterPath {
			registrations++
			_ = json.NewDecoder(r.Body).Decode(&lastRegistration)
			_, _ = w.Write([]byte(`{"fleetServerSecret": "integration-secret"}`))
			return
		}
		lastRequest = nil
		_ = json.NewDecoder(r.Body).Decode(&lastRequest)
		lastAuthorization = r.Header.Get("Authorization")
		if generationStatus != 0 {
			w.WriteHeader(generationStatus)
			_, _ = w.Write([]byte(generationBody))
			return
		}
		if r.URL.Path == autofillConfigProfileNameDescriptionPath {
			_, _ = w.Write([]byte(`{"name": "Disable AirDrop (macOS)", "description": "Sets allowAirDrop to false."}`))
			return
		}
		_, _ = w.Write([]byte(contentBody))
	}))
	t.Cleanup(srv.Close)
	dev_mode.SetOverride(autofillConfigProfileBaseURLEnvVar, srv.URL, t)

	generate := func(profileType, profile string) {
		body, err := json.Marshal(map[string]any{"profileType": profileType, "profile": profile, "profileFilename": "generated", "deliveryNotes": "A note.", "items": []any{}, "additionalProfiles": []any{}})
		require.NoError(t, err)
		mu.Lock()
		contentBody = string(body)
		mu.Unlock()
	}
	callCount := func() int {
		mu.Lock()
		defer mu.Unlock()
		return calls
	}
	registrationCount := func() int {
		mu.Lock()
		defer mu.Unlock()
		return registrations
	}
	setGenerationResponse := func(t *testing.T, status int, body string) {
		mu.Lock()
		generationStatus, generationBody = status, body
		mu.Unlock()
		t.Cleanup(func() {
			mu.Lock()
			generationStatus, generationBody = 0, ""
			mu.Unlock()
		})
	}

	type autofillErrorBody struct {
		Message string              `json:"message"`
		Errors  []map[string]string `json:"errors"`
	}
	requireContentError := func(t *testing.T, params map[string]any, field, reasonContains string) {
		t.Helper()
		resp := s.Do("POST", "/api/latest/fleet/autofill/configuration_profile/content", params, http.StatusUnprocessableEntity)
		var body autofillErrorBody
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
		require.Equal(t, fleet.AutofillConfigProfileContentErrorMessage, body.Message)
		require.Len(t, body.Errors, 1)
		assert.Equal(t, field, body.Errors[0]["name"])
		assert.Contains(t, body.Errors[0]["reason"], reasonContains)
	}
	requireContentErrorWithout := func(t *testing.T, params map[string]any, reasonExcludes string) {
		t.Helper()
		resp := s.Do("POST", "/api/latest/fleet/autofill/configuration_profile/content", params, http.StatusUnprocessableEntity)
		var body autofillErrorBody
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
		require.Len(t, body.Errors, 1)
		assert.NotContains(t, body.Errors[0]["reason"], reasonExcludes)
	}

	team, err := s.ds.NewTeam(ctx, &fleet.Team{Name: t.Name()})
	require.NoError(t, err)
	otherTeam, err := s.ds.NewTeam(ctx, &fleet.Team{Name: t.Name() + "-other"})
	require.NoError(t, err)

	createdProfileActivities := map[string]struct{}{
		fleet.ActivityTypeCreatedMacosProfile{}.ActivityName():       {},
		fleet.ActivityTypeCreatedDeclarationProfile{}.ActivityName(): {},
		fleet.ActivityTypeCreatedWindowsProfile{}.ActivityName():     {},
	}
	countProfilesAndActivities := func() (int, int) {
		var profiles, activities int
		for _, teamID := range []uint{0, team.ID} {
			var listResp listMDMConfigProfilesResponse
			s.DoJSON("GET", "/api/latest/fleet/configuration_profiles", nil, http.StatusOK, &listResp, "fleet_id", fmt.Sprint(teamID), "per_page", "1000")
			profiles += len(listResp.Profiles)
		}
		var actResp listActivitiesResponse
		s.DoJSON("GET", "/api/latest/fleet/activities", nil, http.StatusOK, &actResp, "per_page", "10000")
		for _, a := range actResp.Activities {
			if _, ok := createdProfileActivities[a.Type]; ok {
				activities++
			}
		}
		return profiles, activities
	}
	profilesBefore, activitiesBefore := countProfilesAndActivities()

	mobileconfigWithNestedName := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>PayloadContent</key>
	<array>
		<dict>
			<key>PayloadDisplayName</key>
			<string>Restrictions</string>
			<key>PayloadIdentifier</key>
			<string>com.example.airdrop.restrictions</string>
			<key>PayloadType</key>
			<string>com.apple.applicationaccess</string>
			<key>PayloadUUID</key>
			<string>6A0E4F4C-0C3E-4E5C-9C1B-7A2B3C4D5E6F</string>
			<key>PayloadVersion</key>
			<integer>1</integer>
			<key>allowAirDrop</key>
			<false/>
		</dict>
	</array>
	<key>PayloadDisplayName</key>
	<string>AirDrop Disabled</string>
	<key>PayloadIdentifier</key>
	<string>com.example.airdrop</string>
	<key>PayloadType</key>
	<string>Configuration</string>
	<key>PayloadUUID</key>
	<string>1B2C3D4E-5F60-4718-8293-A4B5C6D7E8F9</string>
	<key>PayloadVersion</key>
	<integer>1</integer>
</dict>
</plist>`

	t.Run("Fleet Free registers once with the server URL and reuses the secret", func(t *testing.T) {
		appConfig, err := s.ds.AppConfig(ctx)
		require.NoError(t, err)
		for range 2 {
			s.Do("POST", "/api/latest/fleet/autofill/configuration_profile/name_description", map[string]any{
				"natural_language_instructions": "Turn off AirDrop", "platform": "apple",
			}, http.StatusOK)
		}
		assert.Equal(t, 1, registrationCount())
		mu.Lock()
		assert.Equal(t, map[string]any{"fleetServerUrl": appConfig.ServerSettings.ServerURL}, lastRegistration)
		assert.Equal(t, "Bearer integration-secret", lastAuthorization)
		mu.Unlock()

		assets, err := s.ds.GetAllMDMConfigAssetsByName(ctx, []fleet.MDMAssetName{fleet.MDMAssetProfileGeneratorFleetServerSecret}, nil)
		require.NoError(t, err)
		assert.Equal(t, "integration-secret", string(assets[fleet.MDMAssetProfileGeneratorFleetServerSecret].Value))
	})

	t.Run("an unexpired Premium license sends its key and never registers", func(t *testing.T) {
		// A second server on the same database, since the suite's license can't change while its server runs.
		premiumConfig := s.fleetCfg
		premiumConfig.License.Key = "integration-license-key"
		_, premiumServer := RunServerForTestsWithDS(t, s.ds, &TestServerOpts{
			License:             &fleet.LicenseInfo{Tier: fleet.TierPremium, Expiration: time.Now().Add(time.Hour)},
			FleetConfig:         &premiumConfig,
			SkipCreateTestUsers: true,
		})
		registrationsBefore := registrationCount()

		reqBody, err := json.Marshal(map[string]any{"natural_language_instructions": "Turn off AirDrop", "platform": "apple"})
		require.NoError(t, err)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, premiumServer.URL+"/api/latest/fleet/autofill/configuration_profile/name_description", bytes.NewReader(reqBody))
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+s.token)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)

		assert.Equal(t, registrationsBefore, registrationCount())
		mu.Lock()
		assert.Equal(t, map[string]any{"naturalLanguageInstructions": "Turn off AirDrop", "platform": "apple", "fleetLicenseKey": "integration-license-key"}, lastRequest)
		assert.Empty(t, lastAuthorization)
		mu.Unlock()

		// Its limit is relayed the same way, with fleetdm.com's number for a license.
		setGenerationResponse(t, http.StatusTooManyRequests, `{"error": "generationLimitReached", "resetsAt": "`+time.Now().Add(time.Hour).UTC().Format(time.RFC3339)+`", "limit": 300}`)
		for _, path := range []string{"/api/latest/fleet/autofill/configuration_profile/content", "/api/latest/fleet/autofill/configuration_profile/name_description"} {
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, premiumServer.URL+path, bytes.NewReader(reqBody))
			require.NoError(t, err)
			req.Header.Set("Authorization", "Bearer "+s.token)
			limitResp, err := http.DefaultClient.Do(req)
			require.NoError(t, err)
			var body struct {
				autofillErrorBody
				Limit int `json:"limit"`
			}
			require.NoError(t, json.NewDecoder(limitResp.Body).Decode(&body))
			limitResp.Body.Close()
			assert.Equal(t, http.StatusTooManyRequests, limitResp.StatusCode, path)
			assert.NotEmpty(t, limitResp.Header.Get("Retry-After"), path)
			assert.Equal(t, []map[string]string{{"name": "base", "reason": fleet.AutofillConfigProfileLimitReachedReason}}, body.Errors, path)
			assert.Equal(t, 300, body.Limit, path)
		}
		mu.Lock()
		assert.Equal(t, "integration-license-key", lastRequest["fleetLicenseKey"])
		mu.Unlock()
	})

	t.Run("mobileconfig named after its root PayloadDisplayName", func(t *testing.T) {
		generate("mobileconfig", mobileconfigWithNestedName)
		var resp autofillConfigProfileContentResponse
		s.DoJSON("POST", "/api/latest/fleet/autofill/configuration_profile/content", map[string]any{
			"natural_language_instructions": "Turn off AirDrop", "platform": "apple", "fleet_id": team.ID,
		}, http.StatusOK, &resp)
		require.NotNil(t, resp.AutofilledConfigProfile)
		assert.Equal(t, fleet.AutofillConfigProfileTypeMobileconfig, resp.Type)
		require.NotNil(t, resp.Name)
		assert.Equal(t, "AirDrop Disabled", *resp.Name)
		assert.Equal(t, mobileconfigWithNestedName, resp.Content)
		assert.Equal(t, "A note.", resp.DeliveryNotes)

		mu.Lock()
		assert.Equal(t, map[string]any{"naturalLanguageInstructions": "Turn off AirDrop", "platform": "apple"}, lastRequest)
		assert.Equal(t, "Bearer integration-secret", lastAuthorization)
		mu.Unlock()
	})

	t.Run("declaration and Windows profiles have a null name", func(t *testing.T) {
		generate("ddm", `{"Type": "com.apple.configuration.passcode.settings", "Identifier": "com.example.passcode", "Payload": {"RequirePasscode": true}}`)
		resp := s.Do("POST", "/api/latest/fleet/autofill/configuration_profile/content", map[string]any{
			"natural_language_instructions": "Require a passcode", "platform": "apple",
		}, http.StatusOK)
		raw, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		assert.JSONEq(t, `{"type": "declaration", "name": null, "content": "{\"Type\": \"com.apple.configuration.passcode.settings\", \"Identifier\": \"com.example.passcode\", \"Payload\": {\"RequirePasscode\": true}}", "delivery_notes": "A note."}`, string(raw))

		generate("csp", `<Replace><Item><Meta><Format xmlns="syncml:metinf">int</Format></Meta><Target><LocURI>./Device/Vendor/MSFT/Policy/Config/DeviceLock/DevicePasswordEnabled</LocURI></Target><Data>0</Data></Item></Replace>`)
		var winResp autofillConfigProfileContentResponse
		s.DoJSON("POST", "/api/latest/fleet/autofill/configuration_profile/content", map[string]any{
			"natural_language_instructions": "Require a password", "platform": "windows", "fleet_id": team.ID,
		}, http.StatusOK, &winResp)
		assert.Equal(t, fleet.AutofillConfigProfileTypeWindows, winResp.Type)
		assert.Nil(t, winResp.Name)
	})

	autofillMobileconfig := func(payloadType, keys string) string {
		return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>PayloadContent</key>
	<array>
		<dict>
			<key>PayloadIdentifier</key>
			<string>com.example.ai.payload</string>
			<key>PayloadType</key>
			<string>%s</string>
			<key>PayloadUUID</key>
			<string>3F2504E0-4F89-41D3-9A0C-0305E82C3301</string>
			<key>PayloadVersion</key>
			<integer>1</integer>
			%s
		</dict>
	</array>
	<key>PayloadDisplayName</key>
	<string>AI generated</string>
	<key>PayloadIdentifier</key>
	<string>com.example.ai</string>
	<key>PayloadType</key>
	<string>Configuration</string>
	<key>PayloadUUID</key>
	<string>3F2504E0-4F89-41D3-9A0C-0305E82C3302</string>
	<key>PayloadVersion</key>
	<integer>1</integer>
</dict>
</plist>`, payloadType, keys)
	}
	setProfileValidation := func(on bool) {
		appCfg, err := s.ds.AppConfig(ctx)
		require.NoError(t, err)
		appCfg.MDM.EnableProfileValidation = on
		require.NoError(t, s.ds.SaveAppConfig(ctx, appCfg))
	}

	t.Run("strict schema findings fail under base regardless of the setting", func(t *testing.T) {
		cases := []struct {
			name, profileType, profile, platform string
			reasons                              []string
		}{
			{
				"wrong type", "mobileconfig",
				autofillMobileconfig("com.apple.applicationaccess", `<key>allowAirDrop</key><string>no</string><key>allowCamera</key><string>no</string>`),
				"apple",
				[]string{`"allowAirDrop" expects a boolean.`, `"allowCamera" expects a boolean.`},
			},
			{
				"unknown key", "mobileconfig",
				autofillMobileconfig("com.apple.applicationaccess", `<key>allowSomethingMadeUp</key><true/>`),
				"apple",
				[]string{`"allowSomethingMadeUp" isn't valid for the "com.apple.applicationaccess" profile type.`},
			},
			{
				"unknown payload type", "mobileconfig",
				autofillMobileconfig("com.example.not.a.real.type", `<key>anything</key><string>x</string>`),
				"apple",
				[]string{`"com.example.not.a.real.type" isn't a valid profile type.`},
			},
			{
				"unknown LocURI", "csp",
				`<Replace><Item><Target><LocURI>./Device/Vendor/MSFT/Policy/Config/MadeUpArea/MadeUpSetting</LocURI></Target><Meta><Format xmlns="syncml:metinf">int</Format></Meta><Data>1</Data></Item></Replace>`,
				"windows",
				[]string{`"./Device/Vendor/MSFT/Policy/Config/MadeUpArea/MadeUpSetting" isn't a valid Windows setting.`},
			},
		}
		for _, on := range []bool{true, false} {
			setProfileValidation(on)
			for _, c := range cases {
				t.Run(fmt.Sprintf("%s setting %t", c.name, on), func(t *testing.T) {
					generate(c.profileType, c.profile)
					resp := s.Do("POST", "/api/latest/fleet/autofill/configuration_profile/content", map[string]any{
						"natural_language_instructions": "Make a profile", "platform": c.platform,
					}, http.StatusUnprocessableEntity)
					var body autofillErrorBody
					require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
					require.Equal(t, fleet.AutofillConfigProfileContentErrorMessage, body.Message)
					var reasons []string
					for _, e := range body.Errors {
						assert.Equal(t, "base", e["name"])
						reasons = append(reasons, e["reason"])
					}
					assert.Equal(t, c.reasons, reasons)
				})
			}
		}
		setProfileValidation(true)
	})

	t.Run("profiles that pass strict validation are returned", func(t *testing.T) {
		setProfileValidation(true)
		chrome := autofillMobileconfig("com.google.Chrome", `<key>HomepageLocation</key><string>https://fleetdm.com</string>`)
		generate("mobileconfig", chrome)
		var resp autofillConfigProfileContentResponse
		s.DoJSON("POST", "/api/latest/fleet/autofill/configuration_profile/content", map[string]any{
			"natural_language_instructions": "Set the Chrome homepage", "platform": "apple",
		}, http.StatusOK, &resp)
		assert.Equal(t, chrome, resp.Content)

		// built from Chrome's ADMX template, using the generator's AppName
		winChrome := `<Replace><Item><Target><LocURI>./Device/Vendor/MSFT/Policy/Config/GoogleChrome~Policy~googlechrome~Startup/HomepageLocation</LocURI></Target><Meta><Format xmlns="syncml:metinf">chr</Format></Meta><Data><![CDATA[<enabled/><data id="HomepageLocation" value="https://fleetdm.com"/>]]></Data></Item></Replace>`
		generate("csp", winChrome)
		var winResp autofillConfigProfileContentResponse
		s.DoJSON("POST", "/api/latest/fleet/autofill/configuration_profile/content", map[string]any{
			"natural_language_instructions": "Set the Chrome homepage", "platform": "windows",
		}, http.StatusOK, &winResp)
		assert.Equal(t, winChrome, winResp.Content)
	})

	t.Run("name and description", func(t *testing.T) {
		var resp autofillConfigProfileNameDescriptionResponse
		s.DoJSON("POST", "/api/latest/fleet/autofill/configuration_profile/name_description", map[string]any{
			"natural_language_instructions": "Turn off AirDrop", "platform": "apple",
		}, http.StatusOK, &resp)
		assert.Equal(t, "Disable AirDrop (macOS)", resp.Name)
		assert.Equal(t, "Sets allowAirDrop to false.", resp.Description)
	})

	t.Run("checks run against the requested fleet", func(t *testing.T) {
		// Premium accepts custom FileVault profiles.
		fileVault := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
	<key>PayloadContent</key><array><dict>
		<key>PayloadDisplayName</key><string>FileVault</string>
		<key>PayloadIdentifier</key><string>com.example.filevault.payload</string>
		<key>PayloadType</key><string>%s</string>
		<key>PayloadUUID</key><string>2B2C3D4E-5F60-4718-8293-A4B5C6D7E8F9</string>
		<key>PayloadVersion</key><integer>1</integer>
		<key>Enable</key><string>On</string>
	</dict></array>
	<key>PayloadDisplayName</key><string>FileVault</string>
	<key>PayloadIdentifier</key><string>com.example.filevault</string>
	<key>PayloadType</key><string>Configuration</string>
	<key>PayloadUUID</key><string>3B2C3D4E-5F60-4718-8293-A4B5C6D7E8F9</string>
	<key>PayloadVersion</key><integer>1</integer>
</dict></plist>`, mobileconfig.FleetFileVaultPayloadType)
		generate("mobileconfig", fileVault)
		s.Do("POST", "/api/latest/fleet/autofill/configuration_profile/content",
			map[string]any{"natural_language_instructions": "Turn on FileVault", "platform": "apple"}, http.StatusOK)

		// And custom BitLocker profiles.
		generate("csp", `<Replace><Item><Meta><Format xmlns="syncml:metinf">int</Format></Meta><Target><LocURI>./Device/Vendor/MSFT/BitLocker/RequireDeviceEncryption</LocURI></Target><Data>1</Data></Item></Replace>`)
		s.Do("POST", "/api/latest/fleet/autofill/configuration_profile/content",
			map[string]any{"natural_language_instructions": "Require BitLocker", "platform": "windows"}, http.StatusOK)

		// OS updates configured on one fleet: the same declaration passes for the other fleet and fails for this one.
		// Compared across two fleets rather than against Unassigned, whose OS updates other tests in the suite set.
		team.Config.MDM.MacOSUpdates = fleet.AppleOSUpdateSettings{MinimumVersion: optjson.SetString("26.1"), Deadline: optjson.SetString("2026-12-31")}
		team.Config.MDM.WindowsUpdates = fleet.WindowsUpdates{DeadlineDays: optjson.SetInt(1), GracePeriodDays: optjson.SetInt(1)}
		_, err := s.ds.SaveTeam(ctx, team)
		require.NoError(t, err)

		generate("ddm", `{"Type": "com.apple.configuration.softwareupdate.enforcement.specific", "Identifier": "com.example.os-update", "Payload": {"TargetOSVersion": "26.1", "TargetLocalDateTime": "2026-12-15T18:00:00"}}`)
		s.Do("POST", "/api/latest/fleet/autofill/configuration_profile/content", map[string]any{
			"natural_language_instructions": "Update Macs to 26.1", "platform": "apple", "fleet_id": otherTeam.ID,
		}, http.StatusOK)
		requireContentError(t, map[string]any{"natural_language_instructions": "Update Macs to 26.1", "platform": "apple", "fleet_id": team.ID},
			"natural_language_instructions", strings.TrimPrefix(fleet.OSUpdatesAlreadyConfiguredErrorMessage, "Couldn't add profile. "))
		requireContentErrorWithout(t, map[string]any{"natural_language_instructions": "Update Macs to 26.1", "platform": "apple", "fleet_id": team.ID}, "Couldn't add")

		generate("csp", `<Replace><Item><Meta><Format xmlns="syncml:metinf">int</Format></Meta><Target><LocURI>./Device/Vendor/MSFT/Policy/Config/Update/DeferFeatureUpdatesPeriodInDays</LocURI></Target><Data>90</Data></Item></Replace>`)
		requireContentError(t, map[string]any{"natural_language_instructions": "Defer feature updates by 90 days", "platform": "windows", "fleet_id": team.ID},
			"natural_language_instructions", strings.TrimPrefix(fleet.OSUpdatesAlreadyConfiguredErrorMessage, "Couldn't add profile. "))

		// FileVault enforced on one fleet: a setting the builder can't produce there, but fine for the other.
		team.Config.MDM.MacOSSettings.EnableDiskEncryption = optjson.SetBool(true)
		_, err = s.ds.SaveTeam(ctx, team)
		require.NoError(t, err)
		generate("mobileconfig", fileVault)
		s.Do("POST", "/api/latest/fleet/autofill/configuration_profile/content", map[string]any{
			"natural_language_instructions": "Turn on FileVault", "platform": "apple", "fleet_id": otherTeam.ID,
		}, http.StatusOK)
		requireContentError(t, map[string]any{"natural_language_instructions": "Turn on FileVault", "platform": "apple", "fleet_id": team.ID},
			"natural_language_instructions", fleet.DiskEncryptionAlreadyEnforcedReason)

		// Escrow alone rules out only an escrow payload, with its own reason.
		team.Config.MDM.MacOSSettings.EnableDiskEncryption = optjson.SetBool(false)
		team.Config.MDM.MacOSSettings.EnableEscrowDiskEncryptionKey = optjson.SetBool(true)
		_, err = s.ds.SaveTeam(ctx, team)
		require.NoError(t, err)
		escrow := strings.Replace(fileVault, "<key>Enable</key><string>On</string>", "<key>Location</key><string>Fleet</string>", 1)
		generate("mobileconfig", strings.ReplaceAll(escrow, mobileconfig.FleetFileVaultPayloadType, mobileconfig.FleetRecoveryKeyEscrowPayloadType))
		requireContentError(t, map[string]any{"natural_language_instructions": "Escrow FileVault keys", "platform": "apple", "fleet_id": team.ID},
			"natural_language_instructions", fleet.DiskEncryptionEscrowAlreadyOnReason)

		team.Config.MDM.WindowsSettings.EnableDiskEncryption = optjson.SetBool(true)
		_, err = s.ds.SaveTeam(ctx, team)
		require.NoError(t, err)
		generate("csp", `<Replace><Item><Meta><Format xmlns="syncml:metinf">int</Format></Meta><Target><LocURI>./Device/Vendor/MSFT/BitLocker/RequireDeviceEncryption</LocURI></Target><Data>1</Data></Item></Replace>`)
		requireContentError(t, map[string]any{"natural_language_instructions": "Require BitLocker", "platform": "windows", "fleet_id": team.ID},
			"natural_language_instructions", fleet.DiskEncryptionAlreadyEnforcedReason)

		// A declaration can't reference an asset that doesn't exist.
		generate("ddm", `{"Type": "com.apple.configuration.account.caldav", "Identifier": "com.example.caldav", "Payload": {"HostName": "cal.example.com", "AuthenticationCredentialsAssetReference": "com.example.missing-asset"}}`)
		requireContentError(t, map[string]any{"natural_language_instructions": "Add our calendar", "platform": "apple"},
			"natural_language_instructions", "com.example.missing-asset")
	})

	t.Run("declaration types Fleet rejects are a decline", func(t *testing.T) {
		generate("ddm", `{"Type": "com.apple.configuration.account.google", "Identifier": "com.example.google", "Payload": {}}`)
		requireContentError(t, map[string]any{"natural_language_instructions": "Add our Google accounts", "platform": "apple"},
			"natural_language_instructions", "com.apple.configuration.account.google"+fleet.MDMAppleDeclarationForbiddenTypeErrMsgSuffix)

		generate("ddm", `{"Type": "com.apple.configuration.package", "Identifier": "com.example.package", "Payload": {"ManifestURL": "https://example.com/manifest.plist"}}`)
		requireContentError(t, map[string]any{"natural_language_instructions": "Install our app", "platform": "apple"},
			"natural_language_instructions", fleet.MDMAppleDeclarationSoftwareManagementErrMsg)

		generate("ddm", `{"Type": "com.apple.configuration.management.status-subscriptions", "Identifier": "com.example.status", "Payload": {"StatusItems": [{"Name": "device.model.family"}]}}`)
		requireContentError(t, map[string]any{"natural_language_instructions": "Report each Mac's model", "platform": "apple"},
			"natural_language_instructions", fleet.MDMAppleDeclarationStatusSubscriptionErrMsg)
	})

	t.Run("output that fails a format check is an AI failure, not a decline", func(t *testing.T) {
		generate("csp", `<Replace><Item><Target><LocURI>./Device/Vendor/MSFT/Policy/Config/Storage/RemovableDiskDenyWriteAccess</LocURI></Target><Data>1</Data></Item>`)
		requireContentError(t, map[string]any{"natural_language_instructions": "Block write access to removable storage", "platform": "windows"},
			"base", "The file should include valid XML")

		generate("ddm", `{"Type": "com.apple.configuration.passcode.settings", "Identifier": "`+
			strings.Repeat("a", fleet.MDMAppleDeclarationIdentifierMaxLen+1)+`", "Payload": {"RequirePasscode": true}}`)
		requireContentError(t, map[string]any{"natural_language_instructions": "Require a passcode", "platform": "apple"},
			"base", "Identifier must be 64 bytes or fewer.")
	})

	t.Run("generator declines", func(t *testing.T) {
		// The main stand-in always answers 200, so the decline comes from a second one.
		declineSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error": "couldNotGenerateProfile", "reason": "Platform SSO isn't supported yet."}`))
		}))
		t.Cleanup(declineSrv.Close)
		dev_mode.SetOverride(autofillConfigProfileBaseURLEnvVar, declineSrv.URL)
		t.Cleanup(func() { dev_mode.SetOverride(autofillConfigProfileBaseURLEnvVar, srv.URL) })

		requireContentError(t, map[string]any{"natural_language_instructions": "Set up Platform SSO", "platform": "apple"},
			"natural_language_instructions", "Platform SSO isn't supported yet.")
	})

	t.Run("AI service failure on both endpoints", func(t *testing.T) {
		failingSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))
		t.Cleanup(failingSrv.Close)
		dev_mode.SetOverride(autofillConfigProfileBaseURLEnvVar, failingSrv.URL)
		t.Cleanup(func() { dev_mode.SetOverride(autofillConfigProfileBaseURLEnvVar, srv.URL) })

		requireContentError(t, map[string]any{"natural_language_instructions": "Turn off AirDrop", "platform": "apple"}, "base", "unavailable")

		resp := s.Do("POST", "/api/latest/fleet/autofill/configuration_profile/name_description", map[string]any{
			"natural_language_instructions": "Turn off AirDrop", "platform": "apple",
		}, http.StatusUnprocessableEntity)
		var body autofillErrorBody
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
		assert.Equal(t, fleet.AutofillConfigProfileNameDescriptionErrorMessage, body.Message)
		assert.Equal(t, "base", body.Errors[0]["name"])
	})

	t.Run("requests stopped before calling fleetdm.com", func(t *testing.T) {
		before := callCount()

		s.Do("POST", "/api/latest/fleet/autofill/configuration_profile/content", map[string]any{
			"natural_language_instructions": "Turn off the camera", "platform": "android",
		}, http.StatusBadRequest)

		s.Do("PATCH", "/api/latest/fleet/config", json.RawMessage(`{"mdm": {"windows_mdm_enabled": false}}`), http.StatusOK)
		t.Cleanup(func() {
			s.Do("PATCH", "/api/latest/fleet/config", json.RawMessage(`{"mdm": {"windows_mdm_enabled": true}}`), http.StatusOK)
		})
		requireContentError(t, map[string]any{"natural_language_instructions": "Require a password", "platform": "windows"}, "base", fleet.WindowsMDMNotConfiguredMessage)

		s.Do("PATCH", "/api/latest/fleet/config", json.RawMessage(`{"server_settings": {"ai_features_disabled": true}}`), http.StatusOK)
		t.Cleanup(func() {
			s.Do("PATCH", "/api/latest/fleet/config", json.RawMessage(`{"server_settings": {"ai_features_disabled": false}}`), http.StatusOK)
		})
		s.Do("POST", "/api/latest/fleet/autofill/configuration_profile/content", map[string]any{
			"natural_language_instructions": "Turn off AirDrop", "platform": "apple",
		}, http.StatusBadRequest)
		s.Do("POST", "/api/latest/fleet/autofill/configuration_profile/name_description", map[string]any{
			"natural_language_instructions": "Turn off AirDrop", "platform": "apple",
		}, http.StatusBadRequest)

		assert.Equal(t, before, callCount())
	})

	t.Run("fleet maintainer is limited to their fleet", func(t *testing.T) {
		u := &fleet.User{
			Name:  "autofill team maintainer",
			Email: "autofill-maintainer@example.com",
			Teams: []fleet.UserTeam{{Team: *team, Role: fleet.RoleMaintainer}},
		}
		require.NoError(t, u.SetPassword(test.GoodPassword, 10, 10))
		_, err := s.ds.NewUser(ctx, u)
		require.NoError(t, err)
		s.setTokenForTest(t, u.Email, test.GoodPassword)

		generate("mobileconfig", mobileconfigWithNestedName)
		s.Do("POST", "/api/latest/fleet/autofill/configuration_profile/content", map[string]any{
			"natural_language_instructions": "Turn off AirDrop", "platform": "apple", "fleet_id": team.ID,
		}, http.StatusOK)
		s.Do("POST", "/api/latest/fleet/autofill/configuration_profile/content", map[string]any{
			"natural_language_instructions": "Turn off AirDrop", "platform": "apple", "fleet_id": otherTeam.ID,
		}, http.StatusForbidden)
		s.Do("POST", "/api/latest/fleet/autofill/configuration_profile/name_description", map[string]any{
			"natural_language_instructions": "Turn off AirDrop", "platform": "apple",
		}, http.StatusOK)
	})

	t.Run("fleetdm.com's limit is a 429 with Retry-After on both endpoints", func(t *testing.T) {
		resetsAt := time.Now().Add(72 * time.Hour).UTC().Truncate(time.Second)
		setGenerationResponse(t, http.StatusTooManyRequests, `{"error": "generationLimitReached", "resetsAt": "`+resetsAt.Format(time.RFC3339)+`", "limit": 15}`)

		for path, message := range map[string]string{
			"/api/latest/fleet/autofill/configuration_profile/content":          fleet.AutofillConfigProfileContentErrorMessage,
			"/api/latest/fleet/autofill/configuration_profile/name_description": fleet.AutofillConfigProfileNameDescriptionErrorMessage,
		} {
			resp := s.Do("POST", path, map[string]any{"natural_language_instructions": "Turn off AirDrop", "platform": "apple"}, http.StatusTooManyRequests)
			retryAfter, err := strconv.Atoi(resp.Header.Get("Retry-After"))
			require.NoError(t, err, "Retry-After is a number of seconds")
			assert.InDelta(t, 72*60*60, retryAfter, 10)
			var body struct {
				autofillErrorBody
				Limit int `json:"limit"`
			}
			require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
			assert.Equal(t, message, body.Message)
			assert.Equal(t, []map[string]string{{"name": "base", "reason": fleet.AutofillConfigProfileLimitReachedReason}}, body.Errors)
			assert.Equal(t, 15, body.Limit)
		}

		// Other errors keep the plain envelope.
		setGenerationResponse(t, http.StatusBadRequest, `{"error": "couldNotGenerateProfile", "reason": "Platform SSO isn't supported yet."}`)
		resp := s.Do("POST", "/api/latest/fleet/autofill/configuration_profile/content", map[string]any{"natural_language_instructions": "Turn off AirDrop", "platform": "apple"}, http.StatusUnprocessableEntity)
		var raw map[string]any
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&raw))
		assert.NotContains(t, raw, "limit")
	})

	t.Run("a rejected secret is unavailable and doesn't register again", func(t *testing.T) {
		before := registrationCount()
		setGenerationResponse(t, http.StatusUnauthorized, `Unauthorized`)
		requireContentError(t, map[string]any{"natural_language_instructions": "Turn off AirDrop", "platform": "apple"}, "base", "The AI service is unavailable.")
		assert.Equal(t, before, registrationCount())
	})

	t.Run("nothing is saved and no activity is created", func(t *testing.T) {
		profilesAfter, activitiesAfter := countProfilesAndActivities()
		assert.Equal(t, profilesBefore, profilesAfter)
		assert.Equal(t, activitiesBefore, activitiesAfter)
	})

	t.Run("fleet_id requires premium license", func(t *testing.T) {
		_, freeServer := RunServerForTestsWithDS(t, s.ds, &TestServerOpts{
			License:             &fleet.LicenseInfo{Tier: fleet.TierFree},
			FleetConfig:         &s.fleetCfg,
			SkipCreateTestUsers: true,
		})
		before := registrationCount()
		reqBody, err := json.Marshal(map[string]any{"natural_language_instructions": "Turn off AirDrop", "platform": "apple", "fleet_id": 1})
		require.NoError(t, err)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, freeServer.URL+"/api/latest/fleet/autofill/configuration_profile/content", bytes.NewReader(reqBody))
		require.NoError(t, err)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, http.StatusBadRequest, resp.StatusCode)
		errText := extractServerErrorText(resp.Body)
		require.Contains(t, errText, "fleet_id requires a premium license")
		assert.Equal(t, before, registrationCount())
	})
}
