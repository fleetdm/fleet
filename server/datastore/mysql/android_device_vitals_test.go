package mysql

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHostMDMAndroidDeviceVitals(t *testing.T) {
	ds := CreateMySQLDS(t)

	cases := []struct {
		name string
		fn   func(t *testing.T, ds *Datastore)
	}{
		{"InsertThenUpdate", testHostMDMAndroidDeviceVitalsInsertThenUpdate},
		{"NullHandling", testHostMDMAndroidDeviceVitalsNullHandling},
		{"OverwriteClearsUnreportedVitals", testHostMDMAndroidDeviceVitalsOverwriteClears},
		{"Load", testLoadHostMDMAndroidDeviceVitalsDB},
		{"LoadPartial", testLoadHostMDMAndroidDeviceVitalsDBPartial},
		{"LoadNoRow", testLoadHostMDMAndroidDeviceVitalsDBNoRow},
		{"AgentVitalsBeforeStatusReport", testHostAndroidAgentVitalsBeforeStatusReport},
		{"AgentVitalsAfterStatusReport", testHostAndroidAgentVitalsAfterStatusReport},
		{"AgentVitalsEmptyReport", testHostAndroidAgentVitalsEmptyReport},
		{"AgentVitalsCarrier", testHostAndroidAgentVitalsCarrier},
		{"AndroidHostIPs", testSetAndroidHostIPs},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			defer TruncateTables(t, ds)
			c.fn(t, ds)
		})
	}
}

func fullAndroidVitals() fleet.MDMAndroidDeviceVitals {
	return fleet.MDMAndroidDeviceVitals{
		AdbEnabled:            new(true),
		PasscodeProtected:     new(true),
		PlayProtectEnabled:    new(false),
		EncryptionType:        new("ACTIVE"),
		Manufacturer:          new("Google"),
		SecurityUpdateVersion: new("2026-05-01"),
		DeviceKernelVersion:   new("6.1.75-android14"),
		BootloaderVersion:     new("slider-1.4-12345678"),
		SystemUpdateStatus:    new("UP_TO_DATE"),
		SecurityPosture:       new("SECURE"),
		IMEI:                  new("A1000031212"),
		MEID:                  new("A00000292788E1"),
		APILevel:              new(int64(36)),
		SecurityPostureDetails: []fleet.MDMAndroidPostureDetail{
			{SecurityRisk: "UNKNOWN_OS", Advice: []string{"Update the OS"}},
		},
		TelephonyInfos: []fleet.MDMAndroidTelephonyInfo{
			{PhoneNumber: "+15555550100", CarrierName: "Acme Mobile", ICCID: "8901410321111111111"},
			{PhoneNumber: "+15555550101", CarrierName: "Acme Mobile", ActivationState: "ACTIVATED"},
		},
	}
}

func testHostMDMAndroidDeviceVitalsInsertThenUpdate(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	host := test.NewHost(t, ds, "android-vitals-host", "1.1.1.1", "android-vitals-key", "android-vitals-uuid", time.Now(),
		test.WithPlatform("android"))

	vitals := fullAndroidVitals()
	require.NoError(t, ds.SetOrUpdateHostMDMAndroidDeviceVitals(ctx, host.UUID, vitals))

	var row struct {
		Manufacturer   *string `db:"manufacturer"`
		APILevel       *int64  `db:"api_level"`
		AdbEnabled     *bool   `db:"adb_enabled"`
		IMEI           *string `db:"imei"`
		MEID           *string `db:"meid"`
		TelephonyInfos []byte  `db:"telephony_infos"`
	}
	require.NoError(t, ds.writer(ctx).Get(&row, `
		SELECT manufacturer, api_level, adb_enabled, imei, meid, telephony_infos
		FROM host_mdm_android_device_vitals WHERE host_uuid = ?`, host.UUID))
	require.Equal(t, "Google", *row.Manufacturer)
	require.Equal(t, int64(36), *row.APILevel)
	require.True(t, *row.AdbEnabled)
	require.Equal(t, "A1000031212", *row.IMEI)
	require.Equal(t, "A00000292788E1", *row.MEID)

	// Round-trip the JSON column back into the same Go type used to write it.
	var gotTelephony []fleet.MDMAndroidTelephonyInfo
	require.NoError(t, json.Unmarshal(row.TelephonyInfos, &gotTelephony))
	require.Equal(t, vitals.TelephonyInfos, gotTelephony)

	var count int
	require.NoError(t, ds.writer(ctx).Get(&count, `SELECT COUNT(*) FROM host_mdm_android_device_vitals WHERE host_uuid = ?`, host.UUID))
	require.Equal(t, 1, count)

	// A second status report for the same host must UPDATE the existing row,
	// not insert a second one. The radio identifiers change to distinct values
	// so that the UPDATE's two adjacent, identically-typed named parameters
	// can't be swapped without failing.
	vitals.Manufacturer = new("Motorola")
	vitals.IMEI = new("B2000042323")
	vitals.MEID = new("B00000383899F2")
	require.NoError(t, ds.SetOrUpdateHostMDMAndroidDeviceVitals(ctx, host.UUID, vitals))

	require.NoError(t, ds.writer(ctx).Get(&count, `SELECT COUNT(*) FROM host_mdm_android_device_vitals WHERE host_uuid = ?`, host.UUID))
	require.Equal(t, 1, count)
	require.NoError(t, ds.writer(ctx).Get(&row, `
		SELECT manufacturer, api_level, adb_enabled, imei, meid, telephony_infos
		FROM host_mdm_android_device_vitals WHERE host_uuid = ?`, host.UUID))
	require.Equal(t, "Motorola", *row.Manufacturer)
	require.Equal(t, "B2000042323", *row.IMEI)
	require.Equal(t, "B00000383899F2", *row.MEID)
}

func testHostMDMAndroidDeviceVitalsNullHandling(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	host := test.NewHost(t, ds, "android-null-host", "1.1.1.2", "android-null-key", "android-null-uuid", time.Now(),
		test.WithPlatform("android"))

	// A section the device didn't report (nil in the Go struct) must persist as
	// SQL NULL, not error and not the JSON literal "null".
	require.NoError(t, ds.SetOrUpdateHostMDMAndroidDeviceVitals(ctx, host.UUID, fleet.MDMAndroidDeviceVitals{}))

	var row struct {
		AdbEnabled             *bool   `db:"adb_enabled"`
		Manufacturer           *string `db:"manufacturer"`
		APILevel               *int64  `db:"api_level"`
		IMEI                   *string `db:"imei"`
		MEID                   *string `db:"meid"`
		SecurityPostureDetails []byte  `db:"security_posture_details"`
		TelephonyInfos         []byte  `db:"telephony_infos"`
	}
	require.NoError(t, ds.writer(ctx).Get(&row, `
		SELECT adb_enabled, manufacturer, api_level, imei, meid, security_posture_details, telephony_infos
		FROM host_mdm_android_device_vitals WHERE host_uuid = ?`, host.UUID))
	require.Nil(t, row.AdbEnabled)
	require.Nil(t, row.Manufacturer)
	require.Nil(t, row.APILevel)
	require.Nil(t, row.IMEI)
	require.Nil(t, row.MEID)
	require.Nil(t, row.SecurityPostureDetails)
	require.Nil(t, row.TelephonyInfos)
}

func testHostMDMAndroidDeviceVitalsOverwriteClears(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	host := test.NewHost(t, ds, "android-clear-host", "1.1.1.3", "android-clear-key", "android-clear-uuid", time.Now(),
		test.WithPlatform("android"))

	require.NoError(t, ds.SetOrUpdateHostMDMAndroidDeviceVitals(ctx, host.UUID, fullAndroidVitals()))

	// A status report is a full snapshot, so a section that stops being
	// reported (the policy turning deviceSettingsEnabled off, say) must clear
	// the stale values rather than leave them on the host.
	require.NoError(t, ds.SetOrUpdateHostMDMAndroidDeviceVitals(ctx, host.UUID, fleet.MDMAndroidDeviceVitals{
		Manufacturer: new("Google"),
	}))

	loaded := &fleet.Host{UUID: host.UUID}
	require.NoError(t, ds.LoadHostMDMAndroidDeviceVitals(ctx, loaded))
	require.Equal(t, "Google", *loaded.Manufacturer)
	require.Nil(t, loaded.AdbEnabled)
	require.Nil(t, loaded.EncryptionType)
	require.Nil(t, loaded.SecurityPosture)
	require.Nil(t, loaded.SecurityPostureDetails)
	require.Nil(t, loaded.TelephonyInfos)
	require.Nil(t, loaded.IMEI)
	require.Nil(t, loaded.MEID)
}

func testLoadHostMDMAndroidDeviceVitalsDB(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	host := test.NewHost(t, ds, "android-load-host", "1.1.1.4", "android-load-key", "android-load-uuid", time.Now(),
		test.WithPlatform("android"))

	vitals := fullAndroidVitals()
	require.NoError(t, ds.SetOrUpdateHostMDMAndroidDeviceVitals(ctx, host.UUID, vitals))

	require.NoError(t, ds.LoadHostMDMAndroidDeviceVitals(ctx, host))
	require.Equal(t, vitals.AdbEnabled, host.AdbEnabled)
	require.Equal(t, vitals.PasscodeProtected, host.PasscodeProtected)
	require.Equal(t, vitals.PlayProtectEnabled, host.PlayProtectEnabled)
	require.Equal(t, vitals.EncryptionType, host.EncryptionType)
	require.Equal(t, vitals.Manufacturer, host.Manufacturer)
	require.Equal(t, vitals.SecurityUpdateVersion, host.SecurityUpdateVersion)
	require.Equal(t, vitals.DeviceKernelVersion, host.DeviceKernelVersion)
	require.Equal(t, vitals.BootloaderVersion, host.BootloaderVersion)
	require.Equal(t, vitals.SystemUpdateStatus, host.SystemUpdateStatus)
	require.Equal(t, vitals.SecurityPosture, host.SecurityPosture)
	require.Equal(t, vitals.IMEI, host.IMEI)
	require.Equal(t, vitals.MEID, host.MEID)
	require.Equal(t, vitals.APILevel, host.APILevel)
	require.Equal(t, vitals.SecurityPostureDetails, host.SecurityPostureDetails)
	require.Equal(t, vitals.TelephonyInfos, host.TelephonyInfos)
}

func testLoadHostMDMAndroidDeviceVitalsDBPartial(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	host := test.NewHost(t, ds, "android-partial-host", "1.1.1.5", "android-partial-key", "android-partial-uuid", time.Now(),
		test.WithPlatform("android"))

	require.NoError(t, ds.SetOrUpdateHostMDMAndroidDeviceVitals(ctx, host.UUID, fleet.MDMAndroidDeviceVitals{
		Manufacturer: new("Samsung"),
		APILevel:     new(int64(34)),
	}))

	require.NoError(t, ds.LoadHostMDMAndroidDeviceVitals(ctx, host))
	require.Equal(t, "Samsung", *host.Manufacturer)
	require.Equal(t, int64(34), *host.APILevel)
	require.Nil(t, host.AdbEnabled)
	require.Nil(t, host.SecurityPosture)
	require.Nil(t, host.SecurityPostureDetails)
	require.Nil(t, host.TelephonyInfos)
	require.Nil(t, host.IMEI)
	require.Nil(t, host.MEID)
}

func testLoadHostMDMAndroidDeviceVitalsDBNoRow(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	host := test.NewHost(t, ds, "android-norow-host", "1.1.1.6", "android-norow-key", "android-norow-uuid", time.Now(),
		test.WithPlatform("android"))

	// A host that hasn't sent a status report yet has no row at all; that's not
	// an error, it just leaves every field nil.
	require.NoError(t, ds.LoadHostMDMAndroidDeviceVitals(ctx, host))
	require.Nil(t, host.Manufacturer)
	require.Nil(t, host.AdbEnabled)
	require.Nil(t, host.TelephonyInfos)
	require.Nil(t, host.IMEI)
	require.Nil(t, host.MEID)
}

func testHostAndroidAgentVitalsBeforeStatusReport(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	host := test.NewHost(t, ds, "android-agent-first", "1.1.1.7", "android-agent-first-key", "android-agent-first-uuid", time.Now(),
		test.WithPlatform("android"))
	otherHost := test.NewHost(t, ds, "android-agent-other", "1.1.1.8", "android-agent-other-key", "android-agent-other-uuid", time.Now(),
		test.WithPlatform("android"))

	// The agent can report before the first AMAPI status report.
	require.NoError(t, ds.SetHostAndroidAgentVitals(ctx, host.UUID, fleet.AndroidAgentVitals{IsRoaming: new(true)}))
	require.NoError(t, ds.LoadHostMDMAndroidDeviceVitals(ctx, host))
	require.NotNil(t, host.IsRoaming)
	require.True(t, *host.IsRoaming)
	require.NotNil(t, host.HostAndroidAgentVitals.ReportedAt)
	require.Nil(t, host.Manufacturer)
	firstReportedAt := *host.HostAndroidAgentVitals.ReportedAt

	// The status report's full overwrite of AMAPI vitals keeps the agent's.
	vitals := fullAndroidVitals()
	require.NoError(t, ds.SetOrUpdateHostMDMAndroidDeviceVitals(ctx, host.UUID, vitals))
	require.NoError(t, ds.LoadHostMDMAndroidDeviceVitals(ctx, host))
	require.Equal(t, vitals.Manufacturer, host.Manufacturer)
	require.NotNil(t, host.IsRoaming)
	require.True(t, *host.IsRoaming)
	require.True(t, host.HostAndroidAgentVitals.ReportedAt.Equal(firstReportedAt))

	// Reporting false records false, not NULL, and moves reported_at.
	require.NoError(t, ds.SetHostAndroidAgentVitals(ctx, host.UUID, fleet.AndroidAgentVitals{IsRoaming: new(false)}))
	require.NoError(t, ds.LoadHostMDMAndroidDeviceVitals(ctx, host))
	require.NotNil(t, host.IsRoaming)
	require.False(t, *host.IsRoaming)
	require.True(t, host.HostAndroidAgentVitals.ReportedAt.After(firstReportedAt))

	// Other hosts are unaffected.
	require.NoError(t, ds.LoadHostMDMAndroidDeviceVitals(ctx, otherHost))
	require.Nil(t, otherHost.IsRoaming)
	require.Nil(t, otherHost.HostAndroidAgentVitals.ReportedAt)

	// Deleting the host deletes its agent vitals.
	require.NoError(t, ds.DeleteHost(ctx, host.ID))
	var count int
	require.NoError(t, ds.writer(ctx).Get(&count, `SELECT COUNT(*) FROM host_android_agent_vitals WHERE host_uuid = ?`, host.UUID))
	require.Zero(t, count)
}

func testHostAndroidAgentVitalsAfterStatusReport(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	host := test.NewHost(t, ds, "android-agent-after", "1.1.1.9", "android-agent-after-key", "android-agent-after-uuid", time.Now(),
		test.WithPlatform("android"))

	vitals := fullAndroidVitals()
	require.NoError(t, ds.SetOrUpdateHostMDMAndroidDeviceVitals(ctx, host.UUID, vitals))
	require.NoError(t, ds.LoadHostMDMAndroidDeviceVitals(ctx, host))
	require.Nil(t, host.IsRoaming, "AMAPI status reports never set agent vitals")
	require.Nil(t, host.HostAndroidAgentVitals.ReportedAt)

	// Writing agent vitals leaves the AMAPI vitals in place.
	require.NoError(t, ds.SetHostAndroidAgentVitals(ctx, host.UUID, fleet.AndroidAgentVitals{IsRoaming: new(true)}))
	require.NoError(t, ds.LoadHostMDMAndroidDeviceVitals(ctx, host))
	require.NotNil(t, host.IsRoaming)
	require.True(t, *host.IsRoaming)
	require.Equal(t, vitals.Manufacturer, host.Manufacturer)
	require.Equal(t, vitals.TelephonyInfos, host.TelephonyInfos)
	require.Equal(t, vitals.APILevel, host.APILevel)
}

func testHostAndroidAgentVitalsEmptyReport(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	host := test.NewHost(t, ds, "android-agent-empty", "1.1.1.10", "android-agent-empty-key", "android-agent-empty-uuid", time.Now(),
		test.WithPlatform("android"))

	// A report with no vitals (only IPs) records when the agent reported.
	require.NoError(t, ds.SetHostAndroidAgentVitals(ctx, host.UUID, fleet.AndroidAgentVitals{}))
	require.NoError(t, ds.LoadHostMDMAndroidDeviceVitals(ctx, host))
	require.NotNil(t, host.HostAndroidAgentVitals.ReportedAt)
	require.Nil(t, host.IsRoaming)
	require.Nil(t, host.Carrier)
	first := *host.HostAndroidAgentVitals.ReportedAt

	require.NoError(t, ds.SetHostAndroidAgentVitals(ctx, host.UUID, fleet.AndroidAgentVitals{IsRoaming: new(true), Carrier: new("Fleet Mobile")}))
	require.NoError(t, ds.SetHostAndroidAgentVitals(ctx, host.UUID, fleet.AndroidAgentVitals{}))
	require.NoError(t, ds.LoadHostMDMAndroidDeviceVitals(ctx, host))
	require.True(t, host.HostAndroidAgentVitals.ReportedAt.After(first))
	require.Equal(t, new(true), host.IsRoaming, "an empty report keeps the vitals")
	require.Equal(t, new("Fleet Mobile"), host.Carrier)
}

func testHostAndroidAgentVitalsCarrier(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	host := test.NewHost(t, ds, "android-agent-carrier", "1.1.1.11", "android-agent-carrier-key", "android-agent-carrier-uuid", time.Now(),
		test.WithPlatform("android"))

	require.NoError(t, ds.SetHostAndroidAgentVitals(ctx, host.UUID, fleet.AndroidAgentVitals{IsRoaming: new(true), Carrier: new("Fleet Mobile")}))
	require.NoError(t, ds.LoadHostMDMAndroidDeviceVitals(ctx, host))
	require.Equal(t, new("Fleet Mobile"), host.Carrier)
	require.Equal(t, new(true), host.IsRoaming)

	// A report without the carrier keeps it, and one without roaming keeps roaming.
	require.NoError(t, ds.SetHostAndroidAgentVitals(ctx, host.UUID, fleet.AndroidAgentVitals{IsRoaming: new(false)}))
	require.NoError(t, ds.SetHostAndroidAgentVitals(ctx, host.UUID, fleet.AndroidAgentVitals{Carrier: new("Other Mobile")}))
	require.NoError(t, ds.LoadHostMDMAndroidDeviceVitals(ctx, host))
	require.Equal(t, new("Other Mobile"), host.Carrier)
	require.Equal(t, new(false), host.IsRoaming)

	// An empty carrier (the SIM was removed) is stored as empty, not NULL.
	require.NoError(t, ds.SetHostAndroidAgentVitals(ctx, host.UUID, fleet.AndroidAgentVitals{Carrier: new("")}))
	require.NoError(t, ds.LoadHostMDMAndroidDeviceVitals(ctx, host))
	require.NotNil(t, host.Carrier)
	require.Empty(t, *host.Carrier)
}

func testSetAndroidHostIPs(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	host := test.NewHost(t, ds, "android-ips", "", "android-ips-key", "android-ips-uuid", time.Now(), test.WithPlatform("android"))
	otherHost := test.NewHost(t, ds, "android-ips-other", "", "android-ips-other-key", "android-ips-other-uuid", time.Now(),
		test.WithPlatform("android"))

	setIPs := func(publicIP, primaryIP string, wantChanged bool, wantPublicIP, wantPrimaryIP string) {
		t.Helper()
		changed, err := ds.SetAndroidHostIPs(ctx, host.ID, publicIP, primaryIP)
		require.NoError(t, err)
		assert.Equal(t, wantChanged, changed, "changed for %q, %q", publicIP, primaryIP)
		got, err := ds.Host(ctx, host.ID)
		require.NoError(t, err)
		assert.Equal(t, wantPublicIP, got.PublicIP)
		assert.Equal(t, wantPrimaryIP, got.PrimaryIP)
	}

	setIPs("203.0.113.7", "192.168.1.20", true, "203.0.113.7", "192.168.1.20")
	setIPs("203.0.113.7", "192.168.1.20", false, "203.0.113.7", "192.168.1.20")
	// An empty IP keeps the stored one.
	setIPs("203.0.113.8", "", true, "203.0.113.8", "192.168.1.20")
	setIPs("", "192.168.1.21", true, "203.0.113.8", "192.168.1.21")
	setIPs("", "", false, "203.0.113.8", "192.168.1.21")
	setIPs("203.0.113.8", "", false, "203.0.113.8", "192.168.1.21")
	setIPs("", "192.168.1.21", false, "203.0.113.8", "192.168.1.21")

	other, err := ds.Host(ctx, otherHost.ID)
	require.NoError(t, err)
	assert.Empty(t, other.PublicIP)
	assert.Empty(t, other.PrimaryIP)

	changed, err := ds.SetAndroidHostIPs(ctx, 999999, "203.0.113.9", "10.0.0.9")
	require.NoError(t, err)
	assert.False(t, changed, "a missing host changes nothing")
}
