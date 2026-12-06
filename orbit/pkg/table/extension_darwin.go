//go:build darwin

package table

import (
	"context"

	"github.com/fleetdm/fleet/v4/orbit/pkg/table/adobe_plugins"
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/app_sso_platform"
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/apple_accounts"
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/apple_hardware_info"
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/authdb"
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/codesign"
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/csrutil_info"
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/dataflattentable"
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/disk_space"
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/diskutil/apfs"
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/diskutil/corestorage"
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/dscl"
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/executable_hashes"
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/filevault_prk"
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/filevault_status"
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/find_cmd"
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/firmware_eficheck_integrity_check"
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/firmwarepasswd"
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/homebrew_outdated"
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/ioreg"
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/macos_user_profiles"
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/nvram_info"
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/pmset"
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/privaterelay"
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/pwd_policy"
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/santa"
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/software_update"
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/sshd_config"
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/sudo_info"
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/tcc_access"
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/user_login_settings"
	"github.com/macadmins/osquery-extension/tables/crowdstrike_falcon"
	"github.com/macadmins/osquery-extension/tables/filevaultusers"
	"github.com/macadmins/osquery-extension/tables/localnetworkpermissions"
	"github.com/macadmins/osquery-extension/tables/macos_profiles"
	"github.com/macadmins/osquery-extension/tables/macosrsr"
	"github.com/macadmins/osquery-extension/tables/mdm"
	"github.com/macadmins/osquery-extension/tables/munki"
	"github.com/macadmins/osquery-extension/tables/networkquality"
	"github.com/macadmins/osquery-extension/tables/privileges"
	"github.com/macadmins/osquery-extension/tables/socpower"
	"github.com/macadmins/osquery-extension/tables/sofa"
	"github.com/macadmins/osquery-extension/tables/thermalthrottling"
	"github.com/macadmins/osquery-extension/tables/touchid"
	"github.com/macadmins/osquery-extension/tables/unifiedlog"
	"github.com/macadmins/osquery-extension/tables/wifi_network"
	"github.com/osquery/osquery-go"
	"github.com/osquery/osquery-go/plugin/table"
	"github.com/rs/zerolog/log"
)

func PlatformTables(opts PluginOpts) ([]osquery.OsqueryPlugin, error) {
	plugins := []osquery.OsqueryPlugin{
		// Fleet tables
		adobe_plugins.TablePlugin(log.Logger),
		table.NewPlugin(
			"apple_hardware_info",
			apple_hardware_info.Columns(),
			func(ctx context.Context, queryContext table.QueryContext) ([]map[string]string, error) {
				return apple_hardware_info.Generate(ctx, queryContext, opts.Socket)
			},
		),
		table.NewPlugin("icloud_private_relay", privaterelay.Columns(), privaterelay.Generate),
		table.NewPlugin("user_login_settings", user_login_settings.Columns(), user_login_settings.Generate),
		table.NewPlugin("pwd_policy", pwd_policy.Columns(), pwd_policy.Generate),
		table.NewPlugin("csrutil_info", csrutil_info.Columns(), csrutil_info.Generate),
		table.NewPlugin("nvram_info", nvram_info.Columns(), nvram_info.Generate),
		table.NewPlugin("tcc_access", tcc_access.Columns(), tcc_access.Generate),
		table.NewPlugin("authdb", authdb.Columns(), authdb.Generate),
		table.NewPlugin("pmset", pmset.Columns(), pmset.Generate),
		table.NewPlugin("sudo_info", sudo_info.Columns(), sudo_info.Generate),
		table.NewPlugin("software_update", software_update.Columns(), software_update.Generate),
		table.NewPlugin("firmware_eficheck_integrity_check", firmware_eficheck_integrity_check.Columns(), firmware_eficheck_integrity_check.Generate),
		table.NewPlugin("dscl", dscl.Columns(), dscl.Generate),
		table.NewPlugin("apfs_volumes", apfs.VolumesColumns(), apfs.VolumesGenerate),
		table.NewPlugin("apfs_physical_stores", apfs.PhysicalStoresColumns(), apfs.PhysicalStoresGenerate),
		table.NewPlugin("apfs_crypto_users", apfs.CryptoUsersColumns(), apfs.CryptoUsersGenerate),
		table.NewPlugin("corestorage_logical_volumes", corestorage.LogicalVolumesColumns(), corestorage.LogicalVolumesGenerate),
		table.NewPlugin("corestorage_logical_volume_families", corestorage.LogicalVolumeFamiliesColumns(), corestorage.LogicalVolumeFamiliesGenerate),
		table.NewPlugin("filevault_prk", filevault_prk.Columns(), filevault_prk.Generate),
		table.NewPlugin("find_cmd", find_cmd.Columns(), find_cmd.Generate),
		table.NewPlugin("macos_user_profiles", macos_user_profiles.Columns(), macos_user_profiles.Generate),
		table.NewPlugin("disk_space", disk_space.Columns(), disk_space.Generate),
		table.NewPlugin("homebrew_outdated", homebrew_outdated.Columns(), homebrew_outdated.Generate),
		table.NewPlugin("fleetd_sshd_config", sshd_config.Columns(), sshd_config.Generate),

		// Macadmins extension tables
		table.NewPlugin("filevault_users", filevaultusers.FileVaultUsersColumns(), filevaultusers.FileVaultUsersGenerate),
		table.NewPlugin("macos_profiles", macos_profiles.MacOSProfilesColumns(), macos_profiles.MacOSProfilesGenerate),
		table.NewPlugin("mdm", mdm.MDMInfoColumns(), mdm.MDMInfoGenerate),
		table.NewPlugin("munki_info", munki.MunkiInfoColumns(), munki.MunkiInfoGenerate),
		table.NewPlugin("munki_installs", munki.MunkiInstallsColumns(), munki.MunkiInstallsGenerate),
		table.NewPlugin("macos_rsr", macosrsr.MacOSRsrColumns(), macosrsr.MacOSRsrGenerate),
		table.NewPlugin("crowdstrike_falcon", crowdstrike_falcon.CrowdstrikeFalconColumns(),
			func(ctx context.Context, queryContext table.QueryContext) ([]map[string]string, error) {
				return crowdstrike_falcon.CrowdstrikeFalconGenerate(ctx, queryContext, opts.Socket)
			},
		),
		// osquery version 5.5.0 and up ships a unified_log table in core
		// we are renaming the one from the macadmins extension to avoid collision
		table.NewPlugin("macadmins_unified_log", unifiedlog.UnifiedLogColumns(), unifiedlog.UnifiedLogGenerate),
		table.NewPlugin(
			"sofa_security_release_info", sofa.SofaSecurityReleaseInfoColumns(),
			func(ctx context.Context, queryContext table.QueryContext) ([]map[string]string, error) {
				return sofa.SofaSecurityReleaseInfoGenerate(ctx, queryContext, opts.Socket, sofa.WithUserAgent("fleetd"))
			},
		),
		table.NewPlugin(
			"sofa_unpatched_cves", sofa.SofaUnpatchedCVEsColumns(),
			func(ctx context.Context, queryContext table.QueryContext) ([]map[string]string, error) {
				return sofa.SofaUnpatchedCVEsGenerate(ctx, queryContext, opts.Socket, sofa.WithUserAgent("fleetd"))
			},
		),
		table.NewPlugin("local_network_permissions", localnetworkpermissions.LocalNetworkPermissionsColumns(), localnetworkpermissions.LocalNetworkPermissionsGenerate),
		table.NewPlugin("macadmins_wifi_network", wifi_network.WifiNetworkColumns(),
			func(ctx context.Context, queryContext table.QueryContext) ([]map[string]string, error) {
				return wifi_network.WifiNetworkGenerate(ctx, queryContext, opts.Socket)
			},
		),
		table.NewPlugin("macos_thermal_pressure", thermalthrottling.ThermalPressureColumns(), thermalthrottling.ThermalPressureGenerate),
		table.NewPlugin("macos_soc_power", socpower.SocPowerColumns(), socpower.SocPowerGenerate),
		table.NewPlugin("network_quality", networkquality.NetworkQualityColumns(), networkquality.NetworkQualityGenerate),
		table.NewPlugin("touchid_system_config", touchid.TouchIDSystemConfigColumns(), touchid.TouchIDSystemConfigGenerate),
		table.NewPlugin("touchid_user_config", touchid.TouchIDUserConfigColumns(), touchid.TouchIDUserConfigGenerate),
		table.NewPlugin("privileges_events", privileges.PrivilegesEventsColumns(), privileges.PrivilegesEventsGenerate),

		filevault_status.TablePlugin(log.Logger), // table name is "filevault_status"
		ioreg.TablePlugin(log.Logger),            // table name is "ioreg"

		// firmwarepasswd table. Only returns valid data on a Mac with an Intel processor. Background: https://support.apple.com/en-us/HT204455
		firmwarepasswd.TablePlugin(log.Logger), // table name is "firmwarepasswd"

		// Table for parsing Apple Property List files, which are typically stored in ~/Library/Preferences/
		dataflattentable.TablePlugin(log.Logger, dataflattentable.PlistType), // table name is "parse_plist"

		table.NewPlugin("codesign", codesign.Columns(), codesign.Generate),

		table.NewPlugin("app_sso_platform", app_sso_platform.Columns(), app_sso_platform.Generate),
		table.NewPlugin("apple_accounts", apple_accounts.Columns(), apple_accounts.Generate),

		table.NewPlugin("santa_status", santa.StatusColumns(), santa.GenerateStatus),
		table.NewPlugin("santa_allowed", santa.LogColumns(), santa.GenerateAllowed),
		table.NewPlugin("santa_denied", santa.LogColumns(), santa.GenerateDenied),
		table.NewPlugin("executable_hashes", executable_hashes.Columns(), executable_hashes.Generate),
	}

	// append platform specific tables
	plugins = appendTables(plugins)

	return plugins, nil
}
