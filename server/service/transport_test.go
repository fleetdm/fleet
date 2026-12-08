package service

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/fleetdm/fleet/v4/server/contexts/logging"
	"github.com/fleetdm/fleet/v4/server/ptr"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestListOptionsFromRequest(t *testing.T) {
	listOptionsTests := []struct {
		// url string to parse
		url string
		// expected list options
		listOptions fleet.ListOptions
		// should cause a BadRequest error
		shouldErr400 bool
	}{
		// both params provided
		{
			url:         "/foo?page=1&per_page=10",
			listOptions: fleet.ListOptions{Page: 1, PerPage: 10},
		},
		// only per_page (page should default to 0)
		{
			url:         "/foo?per_page=10",
			listOptions: fleet.ListOptions{Page: 0, PerPage: 10},
		},
		// only page (per_page should default to defaultPerPage
		{
			url:         "/foo?page=10",
			listOptions: fleet.ListOptions{Page: 10, PerPage: defaultPerPage},
		},
		// no params provided (defaults to empty ListOptions indicating
		// unlimited)
		{
			url:         "/foo?unrelated=foo",
			listOptions: fleet.ListOptions{},
		},

		// Both order params provided
		{
			url:         "/foo?order_key=foo&order_direction=desc",
			listOptions: fleet.ListOptions{OrderKey: "foo", OrderDirection: fleet.OrderDescending},
		},
		// Both order params provided (asc)
		{
			url:         "/foo?order_key=bar&order_direction=asc",
			listOptions: fleet.ListOptions{OrderKey: "bar", OrderDirection: fleet.OrderAscending},
		},
		// Default order direction
		{
			url:         "/foo?order_key=foo",
			listOptions: fleet.ListOptions{OrderKey: "foo", OrderDirection: fleet.OrderAscending},
		},

		// All params defined
		{
			url: "/foo?order_key=foo&order_direction=desc&page=1&per_page=100&after=bar",
			listOptions: fleet.ListOptions{
				OrderKey:       "foo",
				OrderDirection: fleet.OrderDescending,
				Page:           1,
				PerPage:        100,
				After:          "bar",
			},
		},

		// various 400 error cases
		{
			url:          "/foo?page=foo&per_page=10",
			shouldErr400: true,
		},
		{
			url:          "/foo?page=1&per_page=foo",
			shouldErr400: true,
		},
		{
			url:          "/foo?page=-1",
			shouldErr400: true,
		},
		{
			url:          "/foo?page=1&per_page=-10",
			shouldErr400: true,
		},
		// order_direction without order_key
		{
			url:          "/foo?page=1&order_direction=desc",
			shouldErr400: true,
		},
		// bad order_direction
		{
			url:          "/foo?&order_direction=foo&order_key=foo",
			shouldErr400: true,
		},
		// after without order_key
		{
			url:          "/foo?page=1&after=foo",
			shouldErr400: true,
		},
	}

	for _, tt := range listOptionsTests {
		t.Run(
			tt.url, func(t *testing.T) {
				urlStruct, _ := url.Parse(tt.url)
				req := &http.Request{URL: urlStruct}
				opt, err := listOptionsFromRequest(req)

				if tt.shouldErr400 {
					assert.NotNil(t, err)
					var be *fleet.BadRequestError
					require.ErrorAs(t, err, &be)
					return
				}

				assert.Nil(t, err)
				assert.Equal(t, tt.listOptions, opt)
			},
		)
	}
}

func TestHostListOptionsFromRequest(t *testing.T) {
	verified := fleet.OSSettingsVerified
	hostListOptionsTests := map[string]struct {
		// url string to parse
		url string
		// expected options
		hostListOptions fleet.HostListOptions
		// expected error message, if any
		errorMessage string
	}{
		"no params passed": {
			url:             "/foo",
			hostListOptions: fleet.HostListOptions{},
		},
		"embedded list options params defined": {
			url: "/foo?order_key=foo&order_direction=desc&page=1&per_page=100",
			hostListOptions: fleet.HostListOptions{
				ListOptions: fleet.ListOptions{
					OrderKey:       "foo",
					OrderDirection: fleet.OrderDescending,
					Page:           1,
					PerPage:        100,
				},
			},
		},
		"all params defined": {
			url: "/foo?order_key=foo&order_direction=asc&page=10&per_page=1&device_mapping=T&additional_info_filters" +
				"=filter1,filter2&status=new&fleet_id=2&policy_id=3&policy_response=passing&software_version_id=4&os_id=5" +
				"&os_name=osName&os_version=osVersion&os_version_id=5&disable_failing_policies=0&disable_issues=1&apple_settings=verified" +
				"&macos_settings_disk_encryption=enforcing&os_settings=pending&os_settings_disk_encryption=failed" +
				"&macos_bootstrap_package=installed&mdm_id=6&mdm_name=mdmName&mdm_enrollment_status=automatic" +
				"&munki_issue_id=7&low_disk_space=99&vulnerability=CVE-2023-42887&populate_policies=true&populate_end_users=true&profile_uuid=123-abc&profile_status=verified" +
				"&script_batch_execution_id=some-cool-batch-script-execution-id&script_batch_execution_status=pending" +
				"&dep_profile_error=true&dep_assign_profile_response=FAILED",
			hostListOptions: fleet.HostListOptions{
				ListOptions: fleet.ListOptions{
					OrderKey:       "foo",
					OrderDirection: fleet.OrderAscending,
					Page:           10,
					PerPage:        1,
				},
				DeviceMapping:                     true,
				AdditionalFilters:                 []string{"filter1", "filter2"},
				StatusFilter:                      fleet.StatusNew,
				TeamFilter:                        ptr.Uint(2),
				PolicyIDFilter:                    ptr.Uint(3),
				PolicyResponseFilter:              ptr.Bool(true),
				SoftwareVersionIDFilter:           new(uint(4)),
				OSIDFilter:                        ptr.Uint(5),
				OSVersionIDFilter:                 ptr.Uint(5),
				OSNameFilter:                      ptr.String("osName"),
				OSVersionFilter:                   ptr.String("osVersion"),
				DisableIssues:                     true,
				MacOSSettingsFilter:               fleet.OSSettingsVerified,
				MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionEnforcing,
				OSSettingsFilter:                  fleet.OSSettingsPending,
				OSSettingsDiskEncryptionFilter:    fleet.DiskEncryptionFailed,
				MDMBootstrapPackageFilter:         (*fleet.MDMBootstrapPackageStatus)(ptr.String(string(fleet.MDMBootstrapPackageInstalled))),
				MDMIDFilter:                       ptr.Uint(6),
				MDMNameFilter:                     ptr.String("mdmName"),
				MDMEnrollmentStatusFilter:         fleet.MDMEnrollStatusAutomatic,
				MunkiIssueIDFilter:                ptr.Uint(7),
				LowDiskSpaceFilter:                ptr.Int(99),
				VulnerabilityFilter:               ptr.String("CVE-2023-42887"),
				PopulatePolicies:                  true,
				PopulateEndUsers:                  true,
				ProfileUUIDFilter:                 ptr.String("123-abc"),
				ProfileStatusFilter:               &verified,
				BatchScriptExecutionStatusFilter:  fleet.BatchScriptExecutionPending,
				BatchScriptExecutionIDFilter:      ptr.String("some-cool-batch-script-execution-id"),
				DEPProfileErrorFilter:             new(true),
				DEPAssignProfileResponseFilter:    new(fleet.DEPAssignProfileResponseFailed),
			},
		},
		"all params defined (deprecated)": {
			url: "/foo?order_key=foo&order_direction=asc&page=10&per_page=1&device_mapping=T&additional_info_filters" +
				"=filter1,filter2&status=new&fleet_id=2&policy_id=3&policy_response=passing&software_version_id=4&os_id=5" +
				"&os_name=osName&os_version=osVersion&os_version_id=5&disable_failing_policies=0&disable_issues=1&apple_settings=verified" +
				"&macos_settings_disk_encryption=enforcing&os_settings=pending&os_settings_disk_encryption=failed" +
				"&macos_bootstrap_package=installed&mdm_id=6&mdm_name=mdmName&mdm_enrollment_status=automatic" +
				"&munki_issue_id=7&low_disk_space=99&vulnerability=CVE-2023-42887&populate_policies=true&profile_uuid=123-abc&profile_status=verified" +
				"&script_batch_execution_id=some-cool-batch-script-execution-id&script_batch_execution_status=pending" +
				"&dep_profile_error=true&dep_assign_profile_response=FAILED",
			hostListOptions: fleet.HostListOptions{
				ListOptions: fleet.ListOptions{
					OrderKey:       "foo",
					OrderDirection: fleet.OrderAscending,
					Page:           10,
					PerPage:        1,
				},
				DeviceMapping:                     true,
				AdditionalFilters:                 []string{"filter1", "filter2"},
				StatusFilter:                      fleet.StatusNew,
				TeamFilter:                        ptr.Uint(2),
				PolicyIDFilter:                    ptr.Uint(3),
				PolicyResponseFilter:              ptr.Bool(true),
				SoftwareVersionIDFilter:           new(uint(4)),
				OSIDFilter:                        ptr.Uint(5),
				OSVersionIDFilter:                 ptr.Uint(5),
				OSNameFilter:                      ptr.String("osName"),
				OSVersionFilter:                   ptr.String("osVersion"),
				DisableIssues:                     true,
				MacOSSettingsFilter:               fleet.OSSettingsVerified,
				MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionEnforcing,
				OSSettingsFilter:                  fleet.OSSettingsPending,
				OSSettingsDiskEncryptionFilter:    fleet.DiskEncryptionFailed,
				MDMBootstrapPackageFilter:         (*fleet.MDMBootstrapPackageStatus)(ptr.String(string(fleet.MDMBootstrapPackageInstalled))),
				MDMIDFilter:                       ptr.Uint(6),
				MDMNameFilter:                     ptr.String("mdmName"),
				MDMEnrollmentStatusFilter:         fleet.MDMEnrollStatusAutomatic,
				MunkiIssueIDFilter:                ptr.Uint(7),
				LowDiskSpaceFilter:                ptr.Int(99),
				VulnerabilityFilter:               ptr.String("CVE-2023-42887"),
				PopulatePolicies:                  true,
				ProfileUUIDFilter:                 ptr.String("123-abc"),
				ProfileStatusFilter:               &verified,
				BatchScriptExecutionStatusFilter:  fleet.BatchScriptExecutionPending,
				BatchScriptExecutionIDFilter:      ptr.String("some-cool-batch-script-execution-id"),
				DEPProfileErrorFilter:             new(true),
				DEPAssignProfileResponseFilter:    (*fleet.DEPAssignProfileResponseStatus)(ptr.String(string(fleet.DEPAssignProfileResponseFailed))),
			},
		},
		"policy_id and policy_response params (for coverage)": {
			url: "/foo?policy_id=100&policy_response=failing",
			hostListOptions: fleet.HostListOptions{
				PolicyIDFilter:       ptr.Uint(100),
				PolicyResponseFilter: ptr.Bool(false),
			},
		},
		"error in page (embedded list options)": {
			url:          "/foo?page=-1",
			errorMessage: "negative page value",
		},
		"error in status": {
			url:          "/foo?status=foo",
			errorMessage: "Invalid status",
		},
		"error in fleet_id (number too large)": {
			url:          "/foo?fleet_id=9,223,372,036,854,775,808",
			errorMessage: "Invalid fleet_id",
		},
		"error in fleet_id (not a number)": {
			url:          "/foo?fleet_id=foo",
			errorMessage: "Invalid fleet_id",
		},
		"error in policy_id": {
			url:          "/foo?policy_id=foo",
			errorMessage: "Invalid policy_id",
		},
		"error when policy_response specified without policy_id": {
			url:          "/foo?policy_response=passing",
			errorMessage: "Missing policy_id",
		},
		"error in policy_response (invalid option)": {
			url:          "/foo?policy_id=1&policy_response=foo",
			errorMessage: "Invalid policy_response",
		},
		"error in os_id": {
			url:          "/foo?os_id=foo",
			errorMessage: "Invalid os_id",
		},
		"error in disable_failing_policies": {
			url:          "/foo?disable_failing_policies=foo",
			errorMessage: "Invalid disable_failing_policies",
		},
		"error in disable_issues": {
			url:          "/foo?disable_issues=foo",
			errorMessage: "Invalid disable_issues",
		},
		"error in issues order key when disable_issues is set": {
			url:          "/foo?disable_issues=true&order_key=issues",
			errorMessage: "Invalid order_key",
		},
		"error in issues order key when disable_failing_policies is set": {
			url:          "/foo?disable_failing_policies=true&order_key=issues",
			errorMessage: "Invalid order_key",
		},
		"error in failing_policies_count order key when disable_issues is set": {
			url:          "/foo?disable_issues=true&order_key=failing_policies_count",
			errorMessage: "Invalid order_key (failing_policies_count cannot be ordered when they are disabled)",
		},
		"error in critical_vulnerabilities_count order key when disable_issues is set": {
			url:          "/foo?disable_issues=true&order_key=critical_vulnerabilities_count",
			errorMessage: "Invalid order_key (critical_vulnerabilities_count cannot be ordered when they are disabled)",
		},
		"error in total_issues_count order key when disable_issues is set": {
			url:          "/foo?disable_issues=true&order_key=total_issues_count",
			errorMessage: "Invalid order_key (total_issues_count cannot be ordered when they are disabled)",
		},
		"failing_policies_count order key allowed when disable_issues is not set": {
			url: "/foo?order_key=failing_policies_count",
			hostListOptions: fleet.HostListOptions{
				ListOptions: fleet.ListOptions{
					OrderKey: "failing_policies_count",
				},
			},
		},
		"error in device_mapping order key when device_mapping is not enabled": {
			url:          "/foo?order_key=device_mapping",
			errorMessage: "Invalid order_key (device_mapping cannot be ordered when they are disabled)",
		},
		"error in device_mapping order key when device_mapping is explicitly false": {
			url:          "/foo?device_mapping=false&order_key=device_mapping",
			errorMessage: "Invalid order_key (device_mapping cannot be ordered when they are disabled)",
		},
		"device_mapping order key allowed when device_mapping is enabled": {
			url: "/foo?device_mapping=true&order_key=device_mapping",
			hostListOptions: fleet.HostListOptions{
				ListOptions: fleet.ListOptions{
					OrderKey: "device_mapping",
				},
				DeviceMapping: true,
			},
		},
		"error in device_mapping": {
			url:          "/foo?device_mapping=foo",
			errorMessage: "Invalid device_mapping",
		},
		"error in mdm_id": {
			url:          "/foo?mdm_id=foo",
			errorMessage: "Invalid mdm_id",
		},
		"status accepts enrolled": {
			url:             "/foo?status=enrolled",
			hostListOptions: fleet.HostListOptions{StatusFilter: fleet.StatusEnrolled},
		},
		"error in mdm_enrollment_status (invalid option)": {
			url:          "/foo?mdm_enrollment_status=foo",
			errorMessage: "Invalid mdm_enrollment_status",
		},
		"error in macos_settings_disk_encryption (invalid option)": {
			url:          "/foo?macos_settings_disk_encryption=foo",
			errorMessage: "Invalid macos_settings_disk_encryption",
		},
		"error in os_settings (invalid option)": {
			url:          "/foo?os_settings=foo",
			errorMessage: "Invalid os_settings",
		},
		"error in os_settings_disk_encryption (invalid option)": {
			url:          "/foo?os_settings_disk_encryption=foo",
			errorMessage: "Invalid os_settings_disk_encryption",
		},
		"error in munki_issue_id": {
			url:          "/foo?munki_issue_id=foo",
			errorMessage: "Invalid munki_issue_id",
		},
		"error in low_disk_space (not a number)": {
			url:          "/foo?low_disk_space=foo",
			errorMessage: "Invalid low_disk_space",
		},
		"error in low_disk_space (too low)": {
			url:          "/foo?low_disk_space=0",
			errorMessage: "Invalid low_disk_space",
		},
		"error in low_disk_space (too high)": {
			url:          "/foo?low_disk_space=101",
			errorMessage: "Invalid low_disk_space",
		},
		"error in os_name/os_version (os_name missing)": {
			url:          "/foo?os_version=1.0",
			errorMessage: "Invalid os_name",
		},
		"error in os_name/os_version (os_version missing)": {
			url:          "/foo?os_name=foo",
			errorMessage: "Invalid os_version",
		},
		"error in script_batch_execution_status": {
			url:          "/foo?script_batch_execution_id=abc123&script_batch_execution_status=foo",
			errorMessage: "Invalid script_batch_execution_status: foo",
		},
		"dep_profile_error=true": {
			url: "/foo?dep_profile_error=true",
			hostListOptions: fleet.HostListOptions{
				DEPProfileErrorFilter: new(true),
			},
		},
		"dep_profile_error=false": {
			url: "/foo?dep_profile_error=false",
			hostListOptions: fleet.HostListOptions{
				DEPProfileErrorFilter: new(false),
			},
		},
		"error in dep_profile_error (not a boolean)": {
			url:          "/foo?dep_profile_error=foo",
			errorMessage: "Invalid dep_profile_error",
		},
		"dep_assign_profile_response=SUCCESS": {
			url: "/foo?dep_assign_profile_response=SUCCESS",
			hostListOptions: fleet.HostListOptions{
				DEPAssignProfileResponseFilter: (*fleet.DEPAssignProfileResponseStatus)(ptr.String(string(fleet.DEPAssignProfileResponseSuccess))),
			},
		},
		"dep_assign_profile_response=FAILED": {
			url: "/foo?dep_assign_profile_response=FAILED",
			hostListOptions: fleet.HostListOptions{
				DEPAssignProfileResponseFilter: (*fleet.DEPAssignProfileResponseStatus)(ptr.String(string(fleet.DEPAssignProfileResponseFailed))),
			},
		},
		"dep_assign_profile_response=THROTTLED": {
			url: "/foo?dep_assign_profile_response=THROTTLED",
			hostListOptions: fleet.HostListOptions{
				DEPAssignProfileResponseFilter: (*fleet.DEPAssignProfileResponseStatus)(ptr.String(string(fleet.DEPAssignProfileResponseThrottled))),
			},
		},
		"dep_assign_profile_response=NOT_ACCESSIBLE": {
			url: "/foo?dep_assign_profile_response=NOT_ACCESSIBLE",
			hostListOptions: fleet.HostListOptions{
				DEPAssignProfileResponseFilter: (*fleet.DEPAssignProfileResponseStatus)(ptr.String(string(fleet.DEPAssignProfileResponseNotAccessible))),
			},
		},
		"error in dep_assign_profile_response (invalid value)": {
			url:          "/foo?dep_assign_profile_response=INVALID",
			errorMessage: "Invalid dep_assign_profile_response",
		},
		"negative software_version_id": {
			url:          "/foo?software_version_id=-10",
			errorMessage: "Invalid software_version_id",
		},
		"negative software_title_id": {
			url:          "/foo?software_title_id=-10",
			errorMessage: "Invalid software_title_id",
		},
		"software_title_id too big": {
			url:          "/foo?software_title_id=" + fmt.Sprint(1<<33),
			errorMessage: "Invalid software_title_id",
		},
		"software_version_id can be > 32bits": {
			url: "/foo?software_version_id=" + fmt.Sprint(1<<33),
			hostListOptions: fleet.HostListOptions{
				SoftwareVersionIDFilter: ptr.Uint(1 << 33),
			},
		},
		"good software_version_id": {
			url: "/foo?software_version_id=1",
			hostListOptions: fleet.HostListOptions{
				SoftwareVersionIDFilter: ptr.Uint(1),
			},
		},
		"good software_title_id": {
			url: "/foo?software_title_id=1",
			hostListOptions: fleet.HostListOptions{
				SoftwareTitleIDFilter: ptr.Uint(1),
			},
		},
		"invalid combination software_title_id and software_version_id": {
			url:          "/foo?software_title_id=1&software_version_id=2",
			errorMessage: "The combination of software_version_id and software_title_id is not allowed",
		},
		"invalid populate_policies": {
			url:          "/foo?populate_policies=foo",
			errorMessage: "populate_policies",
		},
		"invalid combination profile_uuid wihtout profile_status": {
			url: "/foo?profile_uuid=123-abc",
			hostListOptions: fleet.HostListOptions{
				ProfileUUIDFilter: ptr.String("123-abc"),
			},
			errorMessage: "Missing profile_status (it must be present when profile_uuid is specified)",
		},
		"invalid combination profile_status wihtout profile_uuid": {
			url: "/foo?profile_status=verified",
			hostListOptions: fleet.HostListOptions{
				ProfileStatusFilter: &verified,
			},
			errorMessage: "Missing profile_uuid (it must be present when profile_status is specified)",
		},
		// New param names (aliases for deprecated params)
		"fleet_id": {
			url: "/foo?fleet_id=5",
			hostListOptions: fleet.HostListOptions{
				TeamFilter: ptr.Uint(5),
			},
		},
		"apple_settings": {
			url: "/foo?apple_settings=pending",
			hostListOptions: fleet.HostListOptions{
				MacOSSettingsFilter: fleet.OSSettingsPending,
			},
		},
		"macos_bootstrap_package": {
			url: "/foo?macos_bootstrap_package=installed",
			hostListOptions: fleet.HostListOptions{
				MDMBootstrapPackageFilter: (*fleet.MDMBootstrapPackageStatus)(ptr.String(string(fleet.MDMBootstrapPackageInstalled))),
			},
		},
		"error in populate_end_users (invalid boolean)": {
			url:          "/foo?populate_end_users=foo",
			errorMessage: "Invalid boolean parameter populate_end_users",
		},
		"error in apple_settings (invalid option)": {
			url:          "/foo?apple_settings=foo",
			errorMessage: "Invalid apple_settings",
		},
		"error in macos_bootstrap_package (invalid option)": {
			url:          "/foo?macos_bootstrap_package=foo",
			errorMessage: "Invalid macos_bootstrap_package",
		},
		"good software_installer_id with required software_title_id": {
			url: "/foo?software_title_id=1&software_installer_id=5",
			hostListOptions: fleet.HostListOptions{
				SoftwareTitleIDFilter:     new(uint(1)),
				SoftwareInstallerIDFilter: new(uint(5)),
			},
		},
		"good app_store_app_version_id with required software_title_id": {
			url: "/foo?software_title_id=1&app_store_app_version_id=7",
			hostListOptions: fleet.HostListOptions{
				SoftwareTitleIDFilter:      new(uint(1)),
				AppStoreAppVersionIDFilter: new(uint(7)),
			},
		},
		"software_installer_id requires software_title_id": {
			url:          "/foo?software_installer_id=5",
			errorMessage: "Missing software_title_id (it must be present when software_installer_id is specified)",
		},
		"app_store_app_version_id requires software_title_id": {
			url:          "/foo?app_store_app_version_id=7",
			errorMessage: "Missing software_title_id (it must be present when app_store_app_version_id is specified)",
		},
		"software_installer_id and app_store_app_version_id are mutually exclusive": {
			url:          "/foo?software_title_id=1&software_installer_id=5&app_store_app_version_id=7",
			errorMessage: "software_installer_id and app_store_app_version_id are mutually exclusive",
		},
	}

	for name, tt := range hostListOptionsTests {
		t.Run(
			name, func(t *testing.T) {
				urlStruct, _ := url.Parse(tt.url)
				req := &http.Request{URL: urlStruct}
				opt, err := hostListOptionsFromRequest(req)

				if tt.errorMessage != "" {
					assert.NotNil(t, err)
					var be *fleet.BadRequestError
					require.ErrorAs(t, err, &be)
					require.Contains(t, err.Error(), tt.errorMessage)
					return
				}
				assert.Nil(t, err)
				assert.Equal(t, tt.hostListOptions, opt)
			},
		)
	}

	removedSoftwareIDMessage := `The "software_id" parameter is not available anymore. ` +
		`What to use instead: https://fleetdm.com/learn-more-about/fleet-5-upgrade`

	// send software_id alone, the request should be rejected with the Fleet 5 message
	softwareIDURL, err := url.Parse("/foo?software_id=1")
	require.NoError(t, err)
	_, err = hostListOptionsFromRequest(&http.Request{URL: softwareIDURL})
	var invalidArgumentErr *fleet.InvalidArgumentError
	require.ErrorAs(t, err, &invalidArgumentErr)
	require.Len(t, invalidArgumentErr.Invalid(), 1)
	require.Equal(t, "software_id", invalidArgumentErr.Invalid()[0]["name"])
	require.Equal(t, removedSoftwareIDMessage, invalidArgumentErr.Invalid()[0]["reason"])

	// send software_id with software_version_id, the request should be rejected with the Fleet 5 message
	softwareIDAndVersionIDURL, err := url.Parse("/foo?software_id=1&software_version_id=2")
	require.NoError(t, err)
	_, err = hostListOptionsFromRequest(&http.Request{URL: softwareIDAndVersionIDURL})
	require.ErrorAs(t, err, &invalidArgumentErr)
	require.Equal(t, removedSoftwareIDMessage, invalidArgumentErr.Invalid()[0]["reason"])

	// send software_id with an empty value, the request should be rejected with the Fleet 5 message
	emptySoftwareIDURL, err := url.Parse("/foo?software_id=")
	require.NoError(t, err)
	_, err = hostListOptionsFromRequest(&http.Request{URL: emptySoftwareIDURL})
	require.ErrorAs(t, err, &invalidArgumentErr)
	require.Equal(t, removedSoftwareIDMessage, invalidArgumentErr.Invalid()[0]["reason"])

	for _, c := range []struct{ name, query string }{
		{"bootstrap_package", "bootstrap_package=installed"},
		{"bootstrap_package", "bootstrap_package=installed&macos_bootstrap_package=pending"},
		{"macos_settings", "macos_settings=pending"},
		{"macos_settings", "macos_settings=pending&apple_settings=verified"},
	} {
		u, err := url.Parse("/foo?" + c.query)
		require.NoError(t, err)
		_, err = hostListOptionsFromRequest(&http.Request{URL: u})
		require.ErrorAs(t, err, &invalidArgumentErr, c.query)
		require.Len(t, invalidArgumentErr.Invalid(), 1, c.query)
		require.Equal(t, c.name, invalidArgumentErr.Invalid()[0]["name"], c.query)
		require.Equal(t, `The "`+c.name+`" parameter is not available anymore. `+
			`What to use instead: https://fleetdm.com/learn-more-about/fleet-5-upgrade`, invalidArgumentErr.Invalid()[0]["reason"], c.query)
	}
}

func TestCarveListOptionsFromRequest(t *testing.T) {
	carveListOptionsTests := map[string]struct {
		// url string to parse
		url string
		// expected options
		carveListOptions fleet.CarveListOptions
		// expected error message, if any
		errorMessage string
	}{
		"no params passed": {
			url:              "/foo",
			carveListOptions: fleet.CarveListOptions{},
		},
		"embedded list options params defined": {
			url: "/foo?order_key=foo&order_direction=desc&page=1&per_page=100",
			carveListOptions: fleet.CarveListOptions{
				ListOptions: fleet.ListOptions{
					OrderKey:       "foo",
					OrderDirection: fleet.OrderDescending,
					Page:           1,
					PerPage:        100,
				},
			},
		},
		"all params defined": {
			url: "/foo?order_key=foo&order_direction=asc&page=10&per_page=1&expired=true",
			carveListOptions: fleet.CarveListOptions{
				ListOptions: fleet.ListOptions{
					OrderKey:       "foo",
					OrderDirection: fleet.OrderAscending,
					Page:           10,
					PerPage:        1,
				},
				Expired: true,
			},
		},
		"error in page (embedded list options)": {
			url:          "/foo?page=-1",
			errorMessage: "negative page value",
		},
		"error in expired": {
			url:          "/foo?expired=foo",
			errorMessage: "Invalid expired",
		},
	}

	for name, tt := range carveListOptionsTests {
		t.Run(
			name, func(t *testing.T) {
				urlStruct, _ := url.Parse(tt.url)
				req := &http.Request{URL: urlStruct}
				opt, err := carveListOptionsFromRequest(req)

				if tt.errorMessage != "" {
					assert.NotNil(t, err)
					var be *fleet.BadRequestError
					require.ErrorAs(t, err, &be)
					assert.True(
						t, strings.Contains(err.Error(), tt.errorMessage),
						"error message '%v' should contain '%v'", err.Error(), tt.errorMessage,
					)
					return
				}
				assert.Nil(t, err)
				assert.Equal(t, tt.carveListOptions, opt)
			},
		)
	}
}

func TestUserListOptionsFromRequest(t *testing.T) {
	userListOptionsTests := map[string]struct {
		// url string to parse
		url string
		// expected options
		userListOptions fleet.UserListOptions
		// expected error message, if any
		errorMessage string
	}{
		"no params passed": {
			url:             "/foo",
			userListOptions: fleet.UserListOptions{},
		},
		"embedded list options params defined": {
			url: "/foo?order_key=foo&order_direction=desc&page=1&per_page=100",
			userListOptions: fleet.UserListOptions{
				ListOptions: fleet.ListOptions{
					OrderKey:       "foo",
					OrderDirection: fleet.OrderDescending,
					Page:           1,
					PerPage:        100,
				},
			},
		},
		"all params defined": {
			url: "/foo?order_key=foo&order_direction=asc&page=10&per_page=1&fleet_id=1",
			userListOptions: fleet.UserListOptions{
				ListOptions: fleet.ListOptions{
					OrderKey:       "foo",
					OrderDirection: fleet.OrderAscending,
					Page:           10,
					PerPage:        1,
				},
				TeamID: 1,
			},
		},
		"error in page (embedded list options)": {
			url:          "/foo?page=-1",
			errorMessage: "negative page value",
		},
		"error in fleet_id (negative_number)": {
			url:          "/foo?fleet_id=-1",
			errorMessage: "Invalid fleet_id",
		},
		"error in fleet_id (not a number)": {
			url:          "/foo?fleet_id=foo",
			errorMessage: "Invalid fleet_id",
		},
	}

	for name, tt := range userListOptionsTests {
		t.Run(
			name, func(t *testing.T) {
				urlStruct, _ := url.Parse(tt.url)
				req := &http.Request{URL: urlStruct}
				opt, err := userListOptionsFromRequest(req)

				if tt.errorMessage != "" {
					assert.NotNil(t, err)
					var be *fleet.BadRequestError
					require.ErrorAs(t, err, &be)
					assert.True(
						t, strings.Contains(err.Error(), tt.errorMessage),
						"error message '%v' should contain '%v'", err.Error(), tt.errorMessage,
					)
					return
				}
				assert.Nil(t, err)
				assert.Equal(t, tt.userListOptions, opt)
			},
		)
	}
}

func TestHostListOptionsSoftwarePackageIDAlias(t *testing.T) {
	cases := []struct {
		name    string
		query   string
		wantID  *uint
		wantErr string
	}{
		{
			name:   "software_package_id alone",
			query:  "software_title_id=5&software_package_id=7",
			wantID: new(uint(7)),
		},
		{
			name:   "software_installer_id alone still works",
			query:  "software_title_id=5&software_installer_id=7",
			wantID: new(uint(7)),
		},
		{
			name:    "both names in one request",
			query:   "software_title_id=5&software_package_id=7&software_installer_id=7",
			wantErr: "Conflicting parameters: cannot specify both `software_installer_id` (deprecated) and `software_package_id`",
		},
		{
			name:    "both keys present with empty new value",
			query:   "software_title_id=5&software_installer_id=7&software_package_id=",
			wantErr: "Conflicting parameters: cannot specify both `software_installer_id` (deprecated) and `software_package_id`",
		},
		{
			name:    "both keys present with empty old value",
			query:   "software_title_id=5&software_installer_id=&software_package_id=7",
			wantErr: "Conflicting parameters: cannot specify both `software_installer_id` (deprecated) and `software_package_id`",
		},
		{
			name:    "software_package_id without software_title_id",
			query:   "software_package_id=7",
			wantErr: "Missing software_title_id (it must be present when software_package_id is specified)",
		},
		{
			name:    "software_installer_id without software_title_id keeps its own error",
			query:   "software_installer_id=7",
			wantErr: "Missing software_title_id (it must be present when software_installer_id is specified)",
		},
		{
			name:    "invalid software_package_id",
			query:   "software_title_id=5&software_package_id=abc",
			wantErr: "Invalid software_package_id: abc",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			u, err := url.Parse("/foo?" + c.query)
			require.NoError(t, err)
			opt, err := hostListOptionsFromRequest(&http.Request{URL: u})
			if c.wantErr != "" {
				require.Error(t, err)
				require.Contains(t, err.Error(), c.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, c.wantID, opt.SoftwareInstallerIDFilter)
		})
	}
}

func TestHostListOptionsDeprecationWarningFires(t *testing.T) {
	// The decoder helpers only receive *http.Request, so the deprecation
	// warning goes out through r.Context(). This test asserts that MakeDecoder
	// aligning r.Context() with the enriched ctx is actually load-bearing:
	// without it, logging.WithExtras silently drops the attach and nothing
	// logs for the hosts-filter deprecated name.
	u, err := url.Parse("/foo?software_title_id=5&software_installer_id=7")
	require.NoError(t, err)

	lc := &logging.LoggingContext{}
	ctx := logging.NewContext(t.Context(), lc)
	r := (&http.Request{URL: u}).WithContext(ctx)

	_, err = hostListOptionsFromRequest(r)
	require.NoError(t, err)

	require.Equal(t, []any{
		"deprecated_parameter", "software_installer_id",
		"deprecation_warning", `The "software_installer_id" parameter is deprecated. Use "software_package_id" instead.`,
	}, lc.Extras)
	require.NotNil(t, lc.ForceLevel)
	require.Equal(t, slog.LevelWarn, *lc.ForceLevel)
}
