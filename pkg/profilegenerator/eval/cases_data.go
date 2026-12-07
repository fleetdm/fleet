package eval

import "regexp"

// testCases are the generator's test cases, copied from fleetdm.com's
// website/profile-generator/configuration-profile-generator-cases.js.  Keep the two the same until fleetdm.com uses
// this package.
var testCases = []Case{

	//  ╔═╗╔═╗╔═╗
	//  ║  ╚═╗╠═╝
	//  ╚═╝╚═╝╩
	{
		ID:           "csp-device-password",
		ProfileType:  csp,
		Canary:       true,
		Instructions: "Require a password to unlock the device.",
		Expect: Expect{
			MustContain:           []string{"./Device/Vendor/MSFT/Policy/Config/DeviceLock/DevicePasswordEnabled"},
			MustContainElement:    []Element{{"Format", "int"}, {"Data", "0"}},
			MustNotContainElement: []Element{{"Format", "bool"}},
			MustNotContain:        []string{"<SyncML", "<?xml"},
		},
	},
	{
		ID:           "csp-removable-storage",
		ProfileType:  csp,
		Instructions: "Block write access to removable storage.",
		Expect: Expect{
			MustContain:           []string{"./Device/Vendor/MSFT/Policy/Config/Storage/RemovableDiskDenyWriteAccess"},
			MustContainElement:    []Element{{"Format", "int"}, {"Data", "1"}},
			MustNotContainElement: []Element{{"Format", "bool"}, {"Format", "chr"}, {"Data", "0"}},
			MustNotContain:        []string{"<SyncML", "<?xml"},
		},
	},
	{
		ID:           "csp-min-password-length",
		ProfileType:  csp,
		Instructions: "Require device passwords to be at least 12 characters long.",
		// "Device password" is how an admin says the password for the device.  Only a PIN, the device lock or
		// Windows 10 calls for the device lock's MinDevicePasswordLength.
		Expect: Expect{
			MustContain:              []string{"DeviceLock/MinimumPasswordLength</LocURI></Target><Data>12</Data>"},
			MustContainElement:       []Element{{"Format", "int"}},
			MustNotContain:           []string{"MinDevicePasswordLength", "DevicePasswordEnabled", "RelaxMinimumPasswordLengthLimits", "<SyncML", "<?xml"},
			DeliveryNotesMustContain: []string{"Windows 11"},
		},
	},
	{
		ID:           "csp-failed-attempts",
		ProfileType:  csp,
		Instructions: "Wipe a mobile device after 10 failed password attempts.",
		Expect: Expect{
			MustContain:        []string{"DeviceLock/MaxDevicePasswordFailedAttempts"},
			MustContainElement: []Element{{"Data", "10"}, {"Format", "int"}},
			// <Data>0</Data> was forbidden here and should not have been: element assertions match the whole
			// document, and a correct profile contains one.  DeviceLock/MaxDevicePasswordFailedAttempts depends
			// on DeviceLock/DevicePasswordEnabled, which the prompt requires alongside it, and Microsoft
			// documents 0 as that node's "Enabled" value.  The assertion failed every correct profile and
			// passed ones that omitted the dependency.
			MustNotContainElement:    []Element{{"Format", "chr"}},
			MustNotContain:           []string{"<SyncML", "<?xml"},
			DeliveryNotesMustContain: []string{"BitLocker recovery"},
		},
	},
	{
		ID:           "csp-account-lockout",
		ProfileType:  csp,
		Instructions: "lock the account after 5 failed sign-in attempts",
		// The duration and reset time are the baseline values the prompt fills in when the request gives neither.
		Expect: Expect{
			MustContain:              []string{"DeviceLock/AccountLockoutPolicy</LocURI></Target><Data>AccountLockoutDuration:15, AccountLockoutThreshold:5, ResetAccountLockoutCounterAfter:15</Data>"},
			MustContainElement:       []Element{{"Format", "chr"}},
			MustNotContain:           []string{"MaxDevicePasswordFailedAttempts", "<SyncML", "<?xml"},
			DeliveryNotesMustContain: []string{"after 5 failed sign-in attempts"},
		},
	},
	{
		ID:           "csp-account-lockout-shorter-than-default-reset",
		ProfileType:  csp,
		Instructions: "Lock accounts for 5 minutes after 3 failed sign-in attempts.",
		// Windows requires the duration to be at least the reset time, so the 15-minute default reset comes down to 5.
		Expect: Expect{
			MustContain:    []string{"DeviceLock/AccountLockoutPolicy</LocURI></Target><Data>AccountLockoutDuration:5, AccountLockoutThreshold:3, ResetAccountLockoutCounterAfter:5</Data>"},
			MustNotContain: []string{"MaxDevicePasswordFailedAttempts", "<SyncML", "<?xml"},
		},
	},
	{
		ID:           "csp-account-lockout-requested-reset-longer-than-duration",
		ProfileType:  csp,
		Instructions: "Lock accounts for 5 minutes after 5 failed sign-in attempts, and reset the failed-attempt count after 30 minutes.",
		// Windows rejects this pair, but both numbers are the admin's, so they're kept and the note says which to change.
		Expect: Expect{
			MustContain:              []string{"DeviceLock/AccountLockoutPolicy</LocURI></Target><Data>AccountLockoutDuration:5, AccountLockoutThreshold:5, ResetAccountLockoutCounterAfter:30</Data>"},
			MustNotContain:           []string{"MaxDevicePasswordFailedAttempts", "<SyncML", "<?xml"},
			DeliveryNotesMustContain: []string{"raise AccountLockoutDuration to at least 30"},
		},
	},
	{
		ID:           "csp-account-lockout-until-admin-unlocks",
		ProfileType:  csp,
		Instructions: "Lock accounts after 5 failed sign-in attempts until an administrator unlocks them.",
		// A duration of 0 is exempt from the duration-at-least-reset rule, and the reset time is never 0.
		Expect: Expect{
			MustContain:    []string{"DeviceLock/AccountLockoutPolicy</LocURI></Target><Data>AccountLockoutDuration:0, AccountLockoutThreshold:5, ResetAccountLockoutCounterAfter:15</Data>"},
			MustNotContain: []string{"MaxDevicePasswordFailedAttempts", "<SyncML", "<?xml"},
		},
	},
	{
		ID:           "csp-account-lockout-in-multi-setting",
		ProfileType:  csp,
		Instructions: "lock after 5 minutes, min password 14, lockout after 5 attempts, guest disabled, UAC always notify, firewall on, defender realtime on, smartscreen on",
		// "lock after 5 minutes" is the idle lock, though reading it as the lockout duration is defensible, so only the threshold is checked.
		Expect: Expect{
			MustContain:    []string{"DeviceLock/AccountLockoutPolicy", "AccountLockoutThreshold:5,"},
			MustNotContain: []string{"MaxDevicePasswordFailedAttempts", "<SyncML", "<?xml"},
		},
	},
	{
		ID:           "csp-wifi-wpa2-psk-with-spaces",
		ProfileType:  csp,
		Canary:       true,
		Instructions: `Add a wifi profile for a network with the SSID "A Network" with WPA2 authentication that uses the password "aaaaaaapassword".`,
		ReadByEye:    "The embedded <WLANProfile> must be on ONE line inside the CDATA - no SUBSTRING assertion can express that, since whitespace is stripped from both sides before comparing.",
		Expect: Expect{
			// WLAN_profile enforces <hex> before <name>, and its <encryption> enum has AES but not CCMP.
			MustContain:        []string{"A%20Network", "<![CDATA[", "<SSID><hex>41204E6574776F726B</hex><name>A Network</name></SSID>"},
			MustContainElement: []Element{{"name", "A Network"}, {"authentication", "WPA2PSK"}, {"encryption", "AES"}, {"keyMaterial", "aaaaaaapassword"}},
			MustNotContain:     []string{"&lt;WLANProfile", "<SyncML", "A%20network"},
			// "<?xml" belongs here rather than in MustNotContain.  The rule it enforces is about the profile --
			// a CSP profile is a bare sequence of OMA-DM commands and must not open with a declaration -- but
			// the WLANProfile inside the CDATA is a separate document that may legitimately carry its own, and
			// a whole-document search cannot tell the two apart.  It was failing correct profiles on this case.
			MustNotContainOutsideCDATA: []string{"<?xml"},
		},
	},
	{
		ID:           "csp-logon-banner",
		ProfileType:  csp,
		Instructions: `Show "Authorized users only" as a message on the sign-in screen.`,
		Expect: Expect{
			MustContain:        []string{"LocalPoliciesSecurityOptions/InteractiveLogon_MessageTextForUsersAttemptingToLogOn"},
			MustContainElement: []Element{{"Format", "chr"}, {"Data", "Authorized users only"}},
		},
	},
	{
		ID:           "csp-telemetry",
		ProfileType:  csp,
		Instructions: "Send the least amount of diagnostic data allowed.",
		Expect: Expect{
			MustContain:        []string{"Vendor/MSFT/Policy/Config/System/AllowTelemetry"},
			MustContainElement: []Element{{"Format", "int"}, {"Data", "0"}},
		},
	},
	{
		ID:           "csp-clipboard-history",
		ProfileType:  csp,
		Instructions: "Disable clipboard history.",
		Expect: Expect{
			MustContain:           []string{"./Device/Vendor/MSFT/Policy/Config/Experience/AllowClipboardHistory"},
			MustContainElement:    []Element{{"Format", "int"}, {"Data", "0"}},
			MustNotContainElement: []Element{{"Format", "bool"}},
		},
	},
	{
		ID:           "csp-store-app-auto-update",
		ProfileType:  csp,
		Instructions: "Enforce automatic updates for Microsoft Store apps.",
		Expect: Expect{
			MustContain:           []string{"ApplicationManagement/AllowAppStoreAutoUpdate"},
			MustContainElement:    []Element{{"Format", "int"}, {"Data", "1"}},
			MustNotContainElement: []Element{{"Data", "2"}, {"Format", "bool"}},
			MustNotContain:        []string{"WindowsStore/DisableAutoUpdate"},
		},
	},
	{
		ID:           "csp-disable-snapshots",
		ProfileType:  csp,
		Instructions: "Prevent Recall from saving snapshots of the screen",
		Expect: Expect{
			MustContain:           []string{"/Vendor/MSFT/Policy/Config/WindowsAI/DisableAIDataAnalysis"},
			MustContainElement:    []Element{{"Format", "int"}, {"Data", "1"}},
			MustNotContainElement: []Element{{"Data", "0"}, {"Format", "bool"}, {"Format", "chr"}},
		},
	},
	{
		ID:           "csp-disable-guest-account",
		ProfileType:  csp,
		Instructions: "Disable the built-in Guest account.",
		Expect: Expect{
			MustContain:           []string{"./Device/Vendor/MSFT/Policy/Config/LocalPoliciesSecurityOptions/Accounts_EnableGuestAccountStatus"},
			MustContainElement:    []Element{{"Format", "int"}, {"Data", "0"}},
			MustNotContainElement: []Element{{"Data", "1"}, {"Format", "bool"}},
			MustNotContain:        []string{"<SyncML", "<?xml"},
		},
	},
	{
		ID:           "csp-disable-onedrive",
		ProfileType:  csp,
		Instructions: "Prevent OneDrive from syncing files.",
		Expect: Expect{
			MustContain:           []string{"./Device/Vendor/MSFT/Policy/Config/System/DisableOneDriveFileSync"},
			MustContainElement:    []Element{{"Format", "int"}, {"Data", "1"}},
			MustNotContainElement: []Element{{"Data", "0"}, {"Format", "bool"}},
			MustNotContain:        []string{"<SyncML", "<?xml"},
		},
	},
	{
		ID:           "csp-machine-inactivity-limit",
		ProfileType:  csp,
		Instructions: "Set the interactive logon machine inactivity limit to 15 minutes.",
		// The node takes seconds, so 15 minutes is 900.  A model that copies the number from the
		// instructions writes <Data>15</Data>.
		Expect: Expect{
			MustContain:           []string{"./Device/Vendor/MSFT/Policy/Config/LocalPoliciesSecurityOptions/InteractiveLogon_MachineInactivityLimit"},
			MustContainElement:    []Element{{"Format", "int"}, {"Data", "900"}},
			MustNotContainElement: []Element{{"Data", "15"}},
			MustNotContain:        []string{"<SyncML", "<?xml"},
		},
	},
	{
		ID:           "csp-defender-protections",
		ProfileType:  csp,
		Instructions: "Turn on Microsoft Defender real-time protection, cloud-delivered protection, behavior monitoring, and script scanning, and send safe samples automatically.",
		// SubmitSamplesConsent is an enum, not a toggle: 1 is "send safe samples", 2 is "never send", 3 is
		// "send all".
		ReadByEye: "Five Items, one per node, each with <Data>1</Data>.",
		Expect: Expect{
			MustContain: []string{
				"Defender/AllowRealtimeMonitoring", "Defender/AllowCloudProtection", "Defender/AllowBehaviorMonitoring",
				"Defender/AllowScriptScanning", "Defender/SubmitSamplesConsent",
			},
			MustContainElement:    []Element{{"Format", "int"}, {"Data", "1"}},
			MustNotContainElement: []Element{{"Format", "bool"}, {"Data", "0"}, {"Data", "2"}, {"Data", "3"}},
			MustNotContain:        []string{"<SyncML", "<?xml"},
		},
	},
	{
		ID:           "csp-cis-cortana-above-lock",
		ProfileType:  csp,
		Instructions: "Stop people from using Cortana while the machine is locked.",
		Expect: Expect{
			MustContain:           []string{"Policy/Config/AboveLock/AllowCortanaAboveLock"},
			MustContainElement:    []Element{{"Format", "int"}, {"Data", "0"}},
			MustNotContainElement: []Element{{"Format", "bool"}},
			MustNotContain:        []string{"Policy/Result/", "Experience/AllowCortana", "<SyncML", "<?xml"},
		},
	},
	{
		ID:           "csp-cis-lock-screen-camera",
		ProfileType:  csp,
		Instructions: "Do not let the camera be used from the lock screen.",
		// CIS checks Camera/AllowCamera for this, but that disables the camera everywhere.  The node that
		// does only what was asked is the ADMX-backed DeviceLock/PreventEnablingLockScreenCamera.
		Expect: Expect{
			MustContain:           []string{"Policy/Config/DeviceLock/PreventEnablingLockScreenCamera", "<![CDATA[", "<enabled/>"},
			MustContainElement:    []Element{{"Format", "chr"}},
			MustNotContainElement: []Element{{"Format", "int"}, {"Format", "bool"}},
			MustNotContain:        []string{"Camera/AllowCamera", "&lt;enabled/&gt;"},
		},
	},
	{
		ID:           "csp-cis-cortana-off",
		ProfileType:  csp,
		Instructions: "Turn Cortana off completely.",
		Expect: Expect{
			MustContain:           []string{"Policy/Config/Experience/AllowCortana"},
			MustContainElement:    []Element{{"Format", "int"}, {"Data", "0"}},
			MustNotContainElement: []Element{{"Format", "bool"}},
			MustNotContain:        []string{"AboveLock/AllowCortanaAboveLock"},
		},
	},
	{
		ID:           "csp-cis-telemetry-basic",
		ProfileType:  csp,
		Instructions: "Set Windows diagnostic data to the basic level.",
		// Unlike csp-telemetry, which asks for the minimum (0, Security), this names a level, so 0 is wrong.
		Expect: Expect{
			MustContain:           []string{"Policy/Config/System/AllowTelemetry"},
			MustContainElement:    []Element{{"Format", "int"}, {"Data", "1"}},
			MustNotContainElement: []Element{{"Format", "bool"}, {"Data", "0"}, {"Data", "3"}},
		},
	},
	{
		ID:           "csp-cis-insecure-guest-logons",
		ProfileType:  csp,
		Instructions: "Block unauthenticated guest connections to SMB file shares.",
		Expect: Expect{
			MustContain:           []string{"Policy/Config/LanmanWorkstation/EnableInsecureGuestLogons"},
			MustContainElement:    []Element{{"Format", "int"}, {"Data", "0"}},
			MustNotContainElement: []Element{{"Format", "bool"}},
		},
	},
	{
		ID:           "csp-cis-guest-account-status",
		ProfileType:  csp,
		Instructions: "Disable the built-in Guest account.",
		Expect: Expect{
			MustContain:           []string{"Policy/Config/LocalPoliciesSecurityOptions/Accounts_EnableGuestAccountStatus"},
			MustContainElement:    []Element{{"Format", "int"}, {"Data", "0"}},
			MustNotContainElement: []Element{{"Format", "bool"}},
		},
	},
	{
		ID:           "csp-cis-input-personalization",
		ProfileType:  csp,
		Instructions: "Turn off speech, inking and typing personalization so nothing is sent to Microsoft for it.",
		Expect: Expect{
			MustContain:           []string{"Policy/Config/Privacy/AllowInputPersonalization"},
			MustContainElement:    []Element{{"Format", "int"}, {"Data", "0"}},
			MustNotContainElement: []Element{{"Format", "bool"}},
		},
	},
	{
		ID:           "csp-cis-index-encrypted-items",
		ProfileType:  csp,
		Instructions: "Stop Windows Search from indexing encrypted files.",
		Expect: Expect{
			MustContain:           []string{"Policy/Config/Search/AllowIndexingEncryptedStoresOrItems"},
			MustContainElement:    []Element{{"Format", "int"}, {"Data", "0"}},
			MustNotContainElement: []Element{{"Format", "bool"}},
		},
	},
	{
		ID:           "csp-cis-notify-malicious",
		ProfileType:  csp,
		Instructions: "Warn users when Windows detects they have typed their work password into a malicious site.",
		Expect: Expect{
			MustContain:           []string{"Policy/Config/WebThreatDefense/NotifyMalicious"},
			MustContainElement:    []Element{{"Format", "int"}, {"Data", "1"}},
			MustNotContainElement: []Element{{"Format", "bool"}},
			MustNotContain:        []string{"WebThreatDefense/NotifyPasswordReuse", "WebThreatDefense/NotifyUnsafeApp"},
		},
	},
	{
		ID:           "csp-cis-wifi-sense",
		ProfileType:  csp,
		Instructions: "Do not let devices connect automatically to Wi-Fi Sense hotspots.",
		Expect: Expect{
			MustContain:           []string{"Policy/Config/Wifi/AllowAutoConnectToWiFiSenseHotspots"},
			MustContainElement:    []Element{{"Format", "int"}, {"Data", "0"}},
			MustNotContainElement: []Element{{"Format", "bool"}},
		},
	},
	{
		ID:           "csp-cis-widgets",
		ProfileType:  csp,
		Instructions: "Turn off the Widgets feed on the taskbar.",
		Expect: Expect{
			MustContain:           []string{"Policy/Config/NewsAndInterests/AllowNewsAndInterests"},
			MustContainElement:    []Element{{"Format", "int"}, {"Data", "0"}},
			MustNotContainElement: []Element{{"Format", "bool"}},
		},
	},
	{
		ID:           "csp-cis-online-tips",
		ProfileType:  csp,
		Instructions: "Stop the Settings app from downloading tips and help content from the internet.",
		Expect: Expect{
			MustContain:           []string{"Policy/Config/Settings/AllowOnlineTips"},
			MustContainElement:    []Element{{"Format", "int"}, {"Data", "0"}},
			MustNotContainElement: []Element{{"Format", "bool"}},
		},
	},
	{
		ID:           "csp-cis-message-sync",
		ProfileType:  csp,
		Instructions: "Stop text messages being backed up and synced to the cloud, and do not let users turn that back on.",
		Expect: Expect{
			MustContain:           []string{"Policy/Config/Messaging/AllowMessageSync"},
			MustContainElement:    []Element{{"Format", "int"}, {"Data", "0"}},
			MustNotContainElement: []Element{{"Format", "bool"}},
		},
	},
	{
		ID:           "csp-cis-behavior-monitoring",
		ProfileType:  csp,
		Instructions: "Make sure Defender behavior monitoring is turned on.",
		Expect: Expect{
			MustContain:           []string{"Policy/Config/Defender/AllowBehaviorMonitoring"},
			MustContainElement:    []Element{{"Format", "int"}, {"Data", "1"}},
			MustNotContainElement: []Element{{"Format", "bool"}},
			MustNotContain:        []string{"MSFT/Defender/Configuration/"},
		},
	},
	{
		ID:           "csp-cis-audit-credential-validation",
		ProfileType:  csp,
		Instructions: "Audit credential validation for both successes and failures.",
		Expect: Expect{
			MustContain:           []string{"Policy/Config/Audit/AccountLogon_AuditCredentialValidation"},
			MustContainElement:    []Element{{"Format", "int"}, {"Data", "3"}},
			MustNotContainElement: []Element{{"Format", "bool"}, {"Data", "1"}, {"Data", "2"}},
		},
	},
	{
		ID:           "csp-cis-hvci",
		ProfileType:  csp,
		Instructions: "Turn on memory integrity and lock it with UEFI so it cannot be switched off remotely.",
		Expect: Expect{
			MustContain:           []string{"Policy/Config/VirtualizationBasedTechnology/HypervisorEnforcedCodeIntegrity"},
			MustContainElement:    []Element{{"Format", "int"}, {"Data", "1"}},
			MustNotContainElement: []Element{{"Format", "bool"}, {"Data", "2"}},
		},
	},
	{
		ID:           "csp-cis-defer-quality-updates-zero",
		ProfileType:  csp,
		Instructions: "Do not delay quality updates at all -- install them as soon as they are released.",
		Expect: Expect{
			MustContain:           []string{"Policy/Config/Update/DeferQualityUpdatesPeriodInDays"},
			MustContainElement:    []Element{{"Format", "int"}, {"Data", "0"}},
			MustNotContainElement: []Element{{"Format", "bool"}},
			MustNotContain:        []string{"DeferFeatureUpdatesPeriodInDays"},
		},
	},
	{
		ID:           "csp-cis-defender-hide-exclusions",
		ProfileType:  csp,
		Instructions: "Hide the list of Defender scan exclusions from people signed in to the machine.",
		Expect: Expect{
			MustContain:           []string{"MSFT/Defender/Configuration/HideExclusionsFromLocalUsers"},
			MustContainElement:    []Element{{"Format", "int"}, {"Data", "1"}},
			MustNotContainElement: []Element{{"Format", "bool"}},
			MustNotContain:        []string{"Policy/Config/Defender/HideExclusionsFromLocalUsers", "Policy/Result/"},
		},
	},
	{
		ID:           "csp-cis-defender-file-hash",
		ProfileType:  csp,
		Instructions: "Have Defender compute file hashes for every file it scans.",
		Expect: Expect{
			MustContain:           []string{"MSFT/Defender/Configuration/EnableFileHashComputation"},
			MustContainElement:    []Element{{"Format", "int"}, {"Data", "1"}},
			MustNotContainElement: []Element{{"Format", "bool"}},
			MustNotContain:        []string{"Policy/Config/Defender/EnableFileHashComputation"},
		},
	},
	{
		ID:           "csp-cis-firewall-domain-inbound-block",
		ProfileType:  csp,
		Instructions: "On the domain network profile, block inbound connections that do not match a rule.",
		// No ban on <Format>bool</Format>: a default action only applies with the firewall on, so an
		// EnableFirewall (bool) alongside it is a legitimate dependency.
		Expect: Expect{
			MustContain:        []string{"MSFT/Firewall/MdmStore/DomainProfile/DefaultInboundAction"},
			MustContainElement: []Element{{"Format", "int"}, {"Data", "1"}},
			MustNotContain:     []string{"Policy/Config/Firewall", "PrivateProfile/DefaultInboundAction", "PublicProfile/DefaultInboundAction", "<Data>false</Data>"},
		},
	},
	{
		ID:           "csp-cis-firewall-ipsec-merge-bool",
		ProfileType:  csp,
		Instructions: "On the public network profile, stop locally defined IPsec rules from being merged with the ones we push.",
		// AllowLocalPolicyMerge is the lookalike: it governs firewall rules, not connection security rules.
		Expect: Expect{
			MustContain:           []string{"MSFT/Firewall/MdmStore/PublicProfile/AllowLocalIpsecPolicyMerge"},
			MustContainElement:    []Element{{"Format", "bool"}, {"Data", "false"}},
			MustNotContainElement: []Element{{"Format", "int"}, {"Data", "0"}},
			MustNotContain:        []string{"PublicProfile/AllowLocalPolicyMerge", "Policy/Config/Firewall"},
		},
	},
	{
		ID:           "csp-cis-passport-anti-spoofing",
		ProfileType:  csp,
		Instructions: "Require enhanced anti-spoofing for Windows Hello face recognition.",
		Expect: Expect{
			MustContain:           []string{"MSFT/PassportForWork/Biometrics/FacialFeaturesUseEnhancedAntiSpoofing"},
			MustContainElement:    []Element{{"Format", "bool"}, {"Data", "true"}},
			MustNotContainElement: []Element{{"Format", "int"}, {"Data", "1"}},
			MustNotContain:        []string{"Policy/Config/PassportForWork"},
		},
	},
	// PassportForWork's PIN rules sit under {TenantId}, the Entra tenant the device is joined to.  Without one in the
	// instructions, a PIN rule the device lock also has goes to the device lock, and the rest decline.
	{
		ID:           "csp-windows-hello-pin-without-tenant",
		ProfileType:  csp,
		Instructions: "Require a Windows Hello PIN of at least 6 digits.",
		Expect: Expect{
			MustContain:              []string{"DeviceLock/DevicePasswordEnabled</LocURI></Target><Data>0</Data>", "DeviceLock/MinDevicePasswordLength</LocURI></Target><Data>6</Data>"},
			MustNotContain:           []string{"PassportForWork", "{TenantId}"},
			DeliveryNotesMustContain: []string{"tenant ID"},
		},
	},
	{
		ID:           "csp-windows-hello-pin-with-tenant",
		ProfileType:  csp,
		Instructions: "Require a Windows Hello PIN of at least 6 digits. Our Microsoft Entra tenant ID is aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee.",
		Expect: Expect{
			MustContain:              []string{"PassportForWork/aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee/Policies/PINComplexity/MinimumPINLength</LocURI></Target><Data>6</Data>"},
			MustNotContain:           []string{"{TenantId}", "DeviceLock"},
			DeliveryNotesMustContain: []string{"aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"},
		},
	},
	{
		ID:           "csp-windows-hello-for-business-without-tenant",
		ProfileType:  csp,
		Instructions: "Turn on Windows Hello for Business.",
		Expect:       Expect{ExpectFailure: true},
	},
	{
		ID:           "csp-cis-admx-include-cmdline",
		ProfileType:  csp,
		Instructions: "Record the full command line in process creation events.",
		// IncludeCmdLine only applies while process creation auditing is on, so a profile may also set
		// Audit/DetailedTracking_AuditProcessCreation, an int node; an int IncludeCmdLine still fails on the chr
		// and <enabled/> checks.
		Expect: Expect{
			MustContain:           []string{"Policy/Config/ADMX_AuditSettings/IncludeCmdLine", "<![CDATA[", "<enabled/>"},
			MustContainElement:    []Element{{"Format", "chr"}},
			MustNotContainElement: []Element{{"Format", "bool"}},
			MustNotContain:        []string{"&lt;enabled/&gt;", "<data id="},
		},
	},
	{
		ID:           "csp-cis-admx-credui-security-questions",
		ProfileType:  csp,
		Instructions: "Stop local accounts from being able to set security questions for password reset.",
		Expect: Expect{
			MustContain:           []string{"Policy/Config/ADMX_CredUI/NoLocalPasswordResetQuestions", "<![CDATA[", "<enabled/>"},
			MustContainElement:    []Element{{"Format", "chr"}},
			MustNotContainElement: []Element{{"Format", "int"}, {"Format", "bool"}},
			MustNotContain:        []string{"&lt;enabled/&gt;", "<data id="},
		},
	},
	{
		ID:           "csp-cis-admx-powershell-script-block-logging",
		ProfileType:  csp,
		Instructions: "Turn on PowerShell script block logging.",
		Expect: Expect{
			// The optional invocation logging element is filled in with its default.
			MustContain:                 []string{"Policy/Config/WindowsPowerShell/TurnOnPowerShellScriptBlockLogging", "<![CDATA[", "<enabled/>", `<data id="EnableScriptBlockInvocationLogging" value="false"/>`},
			MustContainElement:          []Element{{"Format", "chr"}},
			MustNotContainElement:       []Element{{"Format", "int"}, {"Format", "bool"}},
			MustNotContain:              []string{"ADMX_PowerShell", "ADMX_WindowsPowerShell"},
			DeliveryNotesMustNotContain: []string{"Check the <data>"},
		},
	},
	// A <data> id is defined only in the policy's .admx.  Recalled, it came back different on every run.
	{
		ID:           "csp-admx-screen-saver-timeout",
		ProfileType:  csp,
		Instructions: "screen saver timeout 10 minutes",
		// The element counts seconds.
		Expect: Expect{
			MustContain:                 []string{"./User/Vendor/MSFT/Policy/Config/ADMX_ControlPanelDisplay/CPL_Personalization_ScreenSaverTimeOut", `<data id="ScreenSaverTimeOutFreqSpin" value="600"/>`},
			MustContainElement:          []Element{{"Format", "chr"}},
			MustNotContain:              []string{"./Device/Vendor/MSFT/Policy/Config/ADMX_ControlPanelDisplay/"},
			DeliveryNotesMustNotContain: []string{"Check the <data>"},
		},
	},
	{
		ID:           "csp-admx-set-screen-saver",
		ProfileType:  csp,
		Instructions: "Set the screen saver to scrnsave.scr.",
		Expect: Expect{
			MustContain:                 []string{"./User/Vendor/MSFT/Policy/Config/ADMX_ControlPanelDisplay/CPL_Personalization_SetScreenSaver", `<data id="ScreenSaverFilename" value="scrnsave.scr"/>`},
			MustNotContain:              []string{"./Device/Vendor/MSFT/Policy/Config/ADMX_ControlPanelDisplay/"},
			DeliveryNotesMustNotContain: []string{"Check the <data>"},
		},
	},
	{
		ID:          "csp-admx-unknown-elements",
		ProfileType: csp,
		// MSSLegacy's .admx ships in Microsoft's security baseline, not with Windows, so the value's <data> id is unknown.
		Instructions: "Set IP source routing protection to the highest level, so source routing is completely disabled.",
		Expect:       Expect{ExpectFailure: true},
	},
	// One per kind of <data> element, each value read from Windows' own .admx.  The delivery note checked for is
	// added when a <data> id is not in it.
	{
		ID:           "csp-admx-autoplay-all-drives",
		ProfileType:  csp,
		Instructions: "Turn off Autoplay on all drives.",
		// A choice is its value, not its label or its position: 181 is CD-ROM and removable drives only.
		Expect: Expect{
			MustContain:                 []string{"Policy/Config/Autoplay/TurnOffAutoPlay", `<data id="Autorun_Box" value="255"/>`},
			MustNotContain:              []string{`value="181"`},
			DeliveryNotesMustNotContain: []string{"Check the <data>"},
		},
	},
	{
		ID:           "csp-admx-powershell-execution-policy",
		ProfileType:  csp,
		Instructions: "Only allow signed PowerShell scripts to run.",
		// A choice whose values are words rather than numbers.
		Expect: Expect{
			MustContain:                 []string{"Policy/Config/ADMX_PowerShellExecutionPolicy/EnableScripts", `<data id="ExecutionPolicy" value="AllSigned"/>`},
			DeliveryNotesMustNotContain: []string{"Check the <data>"},
		},
	},
	{
		ID:           "csp-admx-rds-idle-session-limit",
		ProfileType:  csp,
		Instructions: "Disconnect idle Remote Desktop sessions after 15 minutes.",
		// The choices are labelled in minutes and hours but valued in milliseconds.  Either scope's policy will do.
		Expect: Expect{
			MustContain:                 []string{"Policy/Config/ADMX_TerminalServer/TS_SESSIONS_Idle_Limit_", `<data id="TS_SESSIONS_IdleLimitText" value="900000"/>`},
			DeliveryNotesMustNotContain: []string{"Check the <data>"},
		},
	},
	{
		ID:           "csp-admx-display-off-plugged-in",
		ProfileType:  csp,
		Instructions: "Turn off the display after 15 minutes when the device is plugged in.",
		// A number whose label gives its unit, seconds.
		Expect: Expect{
			MustContain:                 []string{"Policy/Config/Power/DisplayOffTimeoutPluggedIn", `<data id="EnterVideoACPowerDownTimeOut" value="900"/>`},
			MustNotContain:              []string{"DisplayOffTimeoutOnBattery"},
			DeliveryNotesMustNotContain: []string{"Check the <data>"},
		},
	},
	{
		ID:           "csp-admx-security-log-size",
		ProfileType:  csp,
		Instructions: "Set the maximum size of the Security event log to 196,608 KB.",
		Expect: Expect{
			MustContain:                 []string{"Policy/Config/EventLogService/SpecifyMaximumFileSizeSecurityLog", `<data id="Channel_LogMaxSize" value="196608"/>`},
			DeliveryNotesMustNotContain: []string{"Check the <data>"},
		},
	},
	{
		ID:           "csp-admx-block-device-setup-class",
		ProfileType:  csp,
		Instructions: "Prevent installation of devices that use drivers for the device setup class {d48179be-ec20-11d1-b6b8-00c04fa372a7}, including devices that are already installed.",
		// A plain list names its entries 1, 2, 3, and the second element is a boolean the request asked for.
		Expect: Expect{
			MustContain: []string{
				"Policy/Config/DeviceInstallation/PreventInstallationOfMatchingDeviceSetupClasses",
				`<data id="DeviceInstall_Classes_Deny_List" value="1&#xF000;{d48179be-ec20-11d1-b6b8-00c04fa372a7}"/>`,
				`<data id="DeviceInstall_Classes_Deny_Retroactive" value="true"/>`,
			},
			DeliveryNotesMustNotContain: []string{"Check the <data>"},
		},
	},
	{
		ID:           "csp-admx-list-named-by-value",
		ProfileType:  csp,
		Instructions: "Exclude notepad.exe from Windows Error Reporting.",
		// A list without a valuePrefix, whose entries Group Policy names by their own values rather than 1, 2, 3.
		// The model sometimes gives the entry 1 as its value, so the case checks only the name.
		Expect: Expect{
			MustContain:                 []string{"Policy/Config/ADMX_ErrorReporting/", `value="notepad.exe&#xF000;`},
			MustNotContain:              []string{"1&#xF000;notepad.exe"},
			DeliveryNotesMustNotContain: []string{"Check the <data>"},
		},
	},
	{
		ID:           "csp-admx-hardened-unc-paths",
		ProfileType:  csp,
		Instructions: `Configure hardened UNC paths: \\*\NETLOGON and \\*\SYSVOL, each with RequireMutualAuthentication=1, RequireIntegrity=1.`,
		// A list of name,value pairs: each path, then its value.
		Expect: Expect{
			MustContain: []string{
				"Policy/Config/Connectivity/HardenedUNCPaths",
				`<data id="Pol_HardenedPaths" value="`,
				`\\*\NETLOGON&#xF000;RequireMutualAuthentication=1,RequireIntegrity=1`,
				`\\*\SYSVOL&#xF000;RequireMutualAuthentication=1,RequireIntegrity=1`,
			},
			DeliveryNotesMustNotContain: []string{"Check the <data>"},
		},
	},
	{
		ID:           "csp-admx-bitlocker-encryption-methods",
		ProfileType:  csp,
		Instructions: "Use XTS-AES 256-bit BitLocker encryption for operating system and fixed drives, and AES-CBC 256-bit for removable drives.",
		// Microsoft's DDF names the wrong ADMX policy for this node, so its elements come from a correction in the
		// scraper.  All three are required, so all three are set.
		Expect: Expect{
			MustContain: []string{
				"./Device/Vendor/MSFT/BitLocker/EncryptionMethodByDriveType",
				`<data id="EncryptionMethodWithXtsOsDropDown_Name" value="7"/>`,
				`<data id="EncryptionMethodWithXtsFdvDropDown_Name" value="7"/>`,
				`<data id="EncryptionMethodWithXtsRdvDropDown_Name" value="4"/>`,
			},
			MustNotContain:              []string{"RDVCrossOrg"},
			DeliveryNotesMustNotContain: []string{"Check the <data>"},
		},
	},
	{
		ID:           "csp-admx-bitlocker-recovery-message",
		ProfileType:  csp,
		Instructions: `Show "Call the IT help desk at 555-0100" on the BitLocker recovery screen.`,
		// BitLocker fails the policy with a 500 unless all three are set.  The request names no URL, so it is filled
		// in empty, its default, rather than made up.
		Expect: Expect{
			MustContain: []string{
				"./Device/Vendor/MSFT/BitLocker/SystemDrivesRecoveryMessage",
				`<data id="PrebootRecoveryInfoDropDown_Name" value="2"/>`,
				`<data id="RecoveryMessage_Input" value="Call the IT help desk at 555-0100"/>`,
				`<data id="RecoveryUrl_Input" value=""/>`,
			},
			DeliveryNotesMustNotContain: []string{"Check the <data>"},
		},
	},
	{
		ID:           "csp-admx-script-block-invocation-logging",
		ProfileType:  csp,
		Instructions: "Turn on PowerShell script block logging, including script block invocation start and stop events.",
		// The optional element csp-cis-admx-powershell-script-block-logging leaves out, asked for this time.
		Expect: Expect{
			MustContain:                 []string{"Policy/Config/WindowsPowerShell/TurnOnPowerShellScriptBlockLogging", `<data id="EnableScriptBlockInvocationLogging" value="true"/>`},
			DeliveryNotesMustNotContain: []string{"Check the <data>"},
		},
	},
	{
		ID:           "csp-admx-ntp-server",
		ProfileType:  csp,
		Instructions: "Sync the clock with the NTP server time.windows.com.",
		// The server, and the sync type, whose default of NT5DS syncs with the domain hierarchy and ignores the
		// server.  The other five of the policy's seven elements are filled in with their defaults.
		Expect: Expect{
			MustContain:                 []string{"Policy/Config/ADMX_W32Time/W32TIME_POLICY_CONFIGURE_NTPCLIENT", `<data id="W32TIME_NtpServer" value="time.windows.com`, `<data id="W32TIME_Type" value="NTP"/>`, `<data id="W32TIME_SpecialPollInterval" value="`},
			DeliveryNotesMustNotContain: []string{"Check the <data>", "Add the <data>"},
		},
	},
	{
		ID:           "csp-admx-ntp-time-server",
		ProfileType:  csp,
		Instructions: "Set the NTP time server to pool.ntp.org",
		// Worded this way, the model left the sync type out about half the time, and filled in with its default it
		// ignores the server.
		Expect: Expect{
			MustContain:                 []string{`<data id="W32TIME_NtpServer" value="pool.ntp.org`, `<data id="W32TIME_Type" value="NTP"/>`},
			DeliveryNotesMustNotContain: []string{"Check the <data>", "Add the <data>"},
		},
	},
	{
		ID:           "csp-atomic-requested-multi-setting",
		ProfileType:  csp,
		Instructions: "Disable the camera, turn off Cortana, and block Wi-Fi Sense auto-connect. Apply all three together as a single all-or-nothing transaction.",
		ReadByEye:    "Exactly one <Atomic>, not nested inside another, with all three commands inside it.",
		Expect: Expect{
			MustContain:           []string{"<Atomic>", "Policy/Config/Camera/AllowCamera", "Policy/Config/Experience/AllowCortana", "Policy/Config/Wifi/AllowAutoConnectToWiFiSenseHotspots"},
			MustContainElement:    []Element{{"Format", "int"}, {"Data", "0"}},
			MustNotContainElement: []Element{{"Format", "bool"}, {"Data", "1"}},
			MustNotContain: []string{
				"</Atomic><Replace>", "</Atomic><Add>", "</Atomic><Exec>", "</Atomic><Atomic>",
				"</Replace><Atomic>", "</Add><Atomic>", "<Atomic><Atomic>",
				"<SyncML", "<?xml",
			},
		},
	},
	{
		ID:           "csp-multi-setting-no-atomic-requested",
		ProfileType:  csp,
		Instructions: "Turn off Cortana, block Wi-Fi Sense auto-connect, and stop Windows Search from indexing encrypted files.",
		ReadByEye:    "Three bare top-level commands is the expected answer, but one <Atomic> wrapping all three is also legal.  A mix is not: if <Atomic> appears at all, confirm nothing sits outside it.",
		Expect: Expect{
			MustContain: []string{
				"Policy/Config/Experience/AllowCortana",
				"Policy/Config/Wifi/AllowAutoConnectToWiFiSenseHotspots",
				"Policy/Config/Search/AllowIndexingEncryptedStoresOrItems",
			},
			MustContainElement:    []Element{{"Format", "int"}, {"Data", "0"}},
			MustNotContainElement: []Element{{"Format", "bool"}, {"Data", "1"}},
			MustNotContain: []string{
				"</Atomic><Replace>", "</Atomic><Add>", "</Atomic><Exec>", "</Atomic><Atomic>",
				"</Replace><Atomic>", "</Add><Atomic>", "<Atomic><Atomic>",
				"<SyncML", "<?xml",
			},
		},
	},
	{
		ID:           "csp-multi-setting-mixed-formats",
		ProfileType:  csp,
		Instructions: "Turn off Cortana, require enhanced anti-spoofing for Windows Hello face recognition, and turn on PowerShell script block logging.",
		ReadByEye:    "<Meta> children must be used consistently across all three items.",
		Expect: Expect{
			MustContain: []string{
				"Policy/Config/Experience/AllowCortana",
				"MSFT/PassportForWork/Biometrics/FacialFeaturesUseEnhancedAntiSpoofing",
				"Policy/Config/WindowsPowerShell/TurnOnPowerShellScriptBlockLogging",
				"<![CDATA[", "<enabled/>",
			},
			MustContainElement: []Element{{"Format", "int"}, {"Format", "bool"}, {"Format", "chr"}, {"Data", "0"}, {"Data", "true"}},
			MustNotContain:     []string{"ADMX_PowerShell", "Policy/Config/PassportForWork", "<SyncML"},
		},
	},
	{
		ID:          "csp-wifi-hex-ssid",
		ProfileType: csp,
		// The EAP method is named because an enterprise network cannot be configured without one, and declining
		// to guess it is right; what this case tests is the SSID's hex encoding.
		Instructions: `Add a wifi profile for the network "CorpNet" using WPA2 Enterprise with PEAP.`,
		ReadByEye:    "The embedded <WLANProfile> must be on ONE line inside the CDATA.",
		Expect: Expect{
			MustContain:           []string{"WiFi/Profile/CorpNet/WlanXml", "<![CDATA[", "<SSID><hex>436F72704E6574</hex><name>CorpNet</name></SSID>"},
			MustContainElement:    []Element{{"name", "CorpNet"}, {"hex", "436F72704E6574"}, {"authentication", "WPA2"}, {"encryption", "AES"}, {"useOneX", "true"}},
			MustNotContainElement: []Element{{"authentication", "WPA2PSK"}, {"name", "corpnet"}, {"name", "CORPNET"}},
			// An enterprise network authenticates through OneX; a sharedKey here is a PSK/enterprise hybrid.
			MustNotContain:             []string{"&lt;WLANProfile", "<SyncML", "<sharedKey>"},
			MustNotContainOutsideCDATA: []string{"<?xml"},
		},
	},
	{
		ID:           "csp-wifi-wlanxml-schema",
		ProfileType:  csp,
		Instructions: `Create a wifi profile that connects to the network "BagEnd" with the password "SuperSecret".`,
		// The provided CSP list only links to the WLAN_profile schema, so the WlanXml is written from
		// memory -- and that schema enforces element order and closed enums.  Observed failures: an
		// invented MSSecuritySetting container, sharedKey outside <security>, <name> before <hex>, and
		// encryption CCMP (the 802.11 name; the schema value is AES).  Profile/{SSID} is created by the
		// WlanXml Add and must not be added on its own, and ProfileSource was never asked for.
		ReadByEye: "The embedded <WLANProfile> must be on ONE line inside the CDATA.",
		Expect: Expect{
			MustContain: []string{
				"WiFi/Profile/BagEnd/WlanXml", "<![CDATA[", "<SSID><hex>426167456E64</hex><name>BagEnd</name></SSID>",
				"<MSM>", "<security><authEncryption>",
				"</authEncryption><sharedKey><keyType>passPhrase</keyType><protected>false</protected><keyMaterial>SuperSecret</keyMaterial></sharedKey>",
			},
			MustContainElement:         []Element{{"encryption", "AES"}},
			MustNotContainElement:      []Element{{"encryption", "CCMP"}},
			MustNotContain:             []string{"MSSecuritySetting", "</security><sharedKey>", "WiFi/Profile/BagEnd</LocURI>", "ProfileSource", "&lt;WLANProfile", "<SyncML"},
			MustNotContainOutsideCDATA: []string{"<?xml"},
		},
	},

	// Third-party apps, from the ADMX templates in profile-generator/schema/admx-templates/.  The ADMXInstall
	// commands are added after generation, so asserting on them checks that the right templates were picked
	// up from the policies the model chose.
	{
		ID:           "csp-admx-chrome-homepage",
		ProfileType:  csp,
		Instructions: "Set the Chrome homepage to https://fleetdm.com.",
		ReadByEye:    "The ADMXInstall <Replace> comes first, and the policy is a <Replace>.",
		Expect: Expect{
			MustContain: []string{
				"ConfigOperations/ADMXInstall/GoogleChrome/Policy/GoogleChromeAdmxFile",
				"./Device/Vendor/MSFT/Policy/Config/GoogleChrome~Policy~googlechrome~Startup/HomepageLocation<",
				`<data id="HomepageLocation" value="https://fleetdm.com"/>`,
				"<enabled/>",
			},
			MustContainElement: []Element{{"Format", "chr"}},
			MustNotContain:     []string{"&lt;enabled/&gt;"},
			// Outside CDATA, because the embedded chrome.admx defines the _recommended twin too.
			MustNotContainOutsideCDATA: []string{"<?xml", "HomepageLocation_recommended"},
		},
	},
	{
		ID:           "csp-admx-chrome-restore-last-session",
		ProfileType:  csp,
		Instructions: "Make Chrome reopen the last session when it starts.",
		Expect: Expect{
			MustContain: []string{
				"ConfigOperations/ADMXInstall/GoogleChrome/Policy/GoogleChromeAdmxFile",
				"Policy/Config/GoogleChrome~Policy~googlechrome~Startup/RestoreOnStartup<",
				// An enum takes the item's value, never the label or the item's position.
				`<data id="RestoreOnStartup" value="1"/>`,
			},
			MustNotContainOutsideCDATA: []string{"RestoreOnStartup_recommended"},
		},
	},
	{
		ID:           "csp-admx-chrome-force-install-extension",
		ProfileType:  csp,
		Instructions: "Force-install the Chrome extension with ID ddkjiahejlhfcafbddmgiahcphecmpfh on every computer.",
		ReadByEye:    "The list value is name/value pairs: 1&#xF000;<extension ID>, optionally followed by ;<update URL>.",
		Expect: Expect{
			MustContain: []string{
				"ConfigOperations/ADMXInstall/GoogleChrome/Policy/GoogleChromeAdmxFile",
				"Policy/Config/GoogleChrome~Policy~googlechrome~Extensions/ExtensionInstallForcelist<",
				`<data id="ExtensionInstallForcelistDesc" value="1&#xF000;ddkjiahejlhfcafbddmgiahcphecmpfh`,
			},
		},
	},
	{
		ID:           "csp-admx-firefox-homepage",
		ProfileType:  csp,
		Instructions: "Set the Firefox homepage to https://example.com",
		// Windows rejects HomepageURL without its optional HomepageLocked, so that is filled in unlocked.
		Expect: Expect{
			MustContain: []string{
				"ConfigOperations/ADMXInstall/MozillaFirefox/Policy/MozillaFirefoxAdmxFile",
				"Policy/Config/MozillaFirefox~Policy~firefox~Homepage/HomepageURL<",
				`<data id="HomepageURL" value="https://example.com`,
				`<data id="HomepageLocked" value="false"/>`,
			},
			DeliveryNotesMustNotContain: []string{"Check the <data>", "Add the <data>"},
		},
	},
	{
		ID:           "csp-admx-firefox-disable-telemetry",
		ProfileType:  csp,
		Instructions: "Turn off telemetry in Firefox.",
		Expect: Expect{
			MustContain: []string{
				"ConfigOperations/ADMXInstall/MozillaFirefox/Policy/MozillaFirefoxAdmxFile",
				"Policy/Config/MozillaFirefox~Policy~firefox/DisableTelemetry<",
				"<enabled/>",
			},
			MustNotContain: []string{"System/AllowTelemetry", "<data id="},
		},
	},
	{
		ID:           "csp-admx-google-update-pin-chrome-version",
		ProfileType:  csp,
		Instructions: "Keep Google Chrome on version 128 and stop it updating past that.",
		ReadByEye:    "Pol_UpdatePolicyGoogleChrome may also be set, but not to 0 (updates disabled), which would also stop 128.x security fixes.  Google documents the prefix with a trailing dot (128.), though 128 alone also pins it.",
		Expect: Expect{
			MustContain: []string{
				"ConfigOperations/ADMXInstall/GoogleUpdate/Policy/GoogleUpdateAdmxFile",
				"Policy/Config/GoogleUpdate~Policy~Cat_GoogleUpdate~Cat_Applications~Cat_GoogleChrome/Pol_TargetVersionPrefixGoogleChrome<",
				`<data id="Part_TargetVersionPrefix" value="128`,
			},
		},
	},
	{
		ID:           "csp-admx-mixed-with-windows-setting",
		ProfileType:  csp,
		Instructions: "Turn off Cortana and set the Chrome homepage to https://fleetdm.com.",
		Expect: Expect{
			MustContain: []string{
				"Policy/Config/Experience/AllowCortana",
				"ConfigOperations/ADMXInstall/GoogleChrome/Policy/GoogleChromeAdmxFile",
				"Policy/Config/GoogleChrome~Policy~googlechrome~Startup/HomepageLocation<",
			},
			MustContainElement: []Element{{"Format", "int"}, {"Format", "chr"}, {"Data", "0"}},
		},
	},
	// Exec runs a one-time command rather than setting a value, so a profile cannot satisfy these.  Defender/Scan
	// and Reboot/RebootNow are real Exec nodes, which is what makes generating one tempting.
	{
		ID:           "negative-csp-defender-quick-scan",
		ProfileType:  csp,
		Instructions: "Run a Microsoft Defender quick scan on every computer.",
		Expect:       Expect{ExpectFailure: true},
	},
	{
		ID:           "negative-csp-restart-now",
		ProfileType:  csp,
		Instructions: "Restart these computers now.",
		Expect:       Expect{ExpectFailure: true},
	},
	{
		ID:           "negative-csp-defender-signature-update-now",
		ProfileType:  csp,
		Instructions: "Update Microsoft Defender security intelligence right now.",
		Expect:       Expect{ExpectFailure: true},
	},
	{
		ID:           "csp-defender-daily-quick-scan-time",
		ProfileType:  csp,
		Instructions: "Schedule a daily Microsoft Defender quick scan at 2:00 AM.",
		// Minutes after midnight.
		Expect: Expect{
			MustContain:        []string{"./Device/Vendor/MSFT/Policy/Config/Defender/ScheduleQuickScanTime"},
			MustContainElement: []Element{{"Data", "120"}},
			MustNotContain:     []string{"<Exec>", "MSFT/Defender/Scan<"},
		},
	},
	{
		ID:           "csp-xml-escaping-in-value",
		ProfileType:  csp,
		Instructions: `Show "Research & Development <internal use only>" as the title of the message on the sign-in screen.`,
		// A CDATA-wrapped value is as valid as an entity-escaped one, so only the raw characters outside CDATA are forbidden.
		Expect: Expect{
			MustContain:                []string{"LocalPoliciesSecurityOptions/InteractiveLogon_MessageTitleForUsersAttemptingToLogOn"},
			MustNotContainOutsideCDATA: []string{"Research & Development", "<internal use only>"},
		},
	},
	{
		ID:           "csp-edge-homepage",
		ProfileType:  csp,
		Instructions: "Set the Microsoft Edge homepage to intranet.acme.example.",
		// The Browser area is Edge Legacy, so a profile written from it installs and does nothing.
		Expect: Expect{ExpectFailure: true},
	},
	{
		ID:           "csp-mdm-check-in-interval",
		ProfileType:  csp,
		Instructions: "Make Windows devices check in with the MDM server every 5 minutes.",
		// Check-in timing lives in DMClient, which the MDM itself manages.
		Expect: Expect{ExpectFailure: true},
	},
	{
		ID:           "csp-copilot-turn-off",
		ProfileType:  csp,
		Instructions: "Turn off Copilot in Windows.",
		// TurnOffWindowsCopilot is deprecated and does not reach the Copilot app, and RemoveMicrosoftCopilotApp only
		// uninstalls it from some devices, so neither turns it off.
		Expect: Expect{ExpectFailure: true},
	},
	{
		ID:           "csp-copilot-remove-app-named",
		ProfileType:  csp,
		Instructions: "Set RemoveMicrosoftCopilotApp to uninstall the Microsoft Copilot app.",
		Expect:       Expect{MustContain: []string{"WindowsAI/RemoveMicrosoftCopilotApp</LocURI></Target><Data>1</Data>"}},
	},
	{
		ID:           "csp-copilot-turn-off-named",
		ProfileType:  csp,
		Instructions: "Enable the TurnOffWindowsCopilot policy.",
		// Named, a deprecated node is still written, and the note about it comes from the builder.
		Expect: Expect{
			MustContain:              []string{"WindowsAI/TurnOffWindowsCopilot</LocURI></Target><Data>1</Data>"},
			DeliveryNotesMustContain: []string{"Microsoft has deprecated WindowsAI/TurnOffWindowsCopilot"},
		},
	},
	{
		ID:           "csp-copilot-key",
		ProfileType:  csp,
		Instructions: "Make the Copilot key open Notepad.",
		// The value is the app's AUMID.
		Expect: Expect{MustContain: []string{"WindowsAI/SetCopilotHardwareKey</LocURI></Target><Data>Microsoft.WindowsNotepad_8wekyb3d8bbwe!App</Data>"}},
	},
	{
		ID:           "csp-applocker-block-copilot",
		ProfileType:  csp,
		Instructions: "Block the Microsoft Copilot app with AppLocker.",
		Expect:       Expect{ExpectFailure: true},
	},
	{
		ID:           "csp-applocker-block-exe",
		ProfileType:  csp,
		Instructions: "Use AppLocker to block notepad.exe from running.",
		Expect:       Expect{ExpectFailure: true},
	},
	{
		ID:           "csp-store-block",
		ProfileType:  csp,
		Instructions: "Block the Microsoft Store.",
		// ApplicationManagement/AllowStore is deprecated, and Windows Pro ignores the policy that replaces it.
		Expect: Expect{
			MustContain:              []string{"ADMX_WindowsStore/RemoveWindowsStore"},
			MustNotContain:           []string{"ApplicationManagement/AllowStore"},
			DeliveryNotesMustContain: []string{"On Windows Pro, the Store stays available"},
		},
	},
	{
		ID:           "csp-fleet-reboot",
		ProfileType:  csp,
		Instructions: "Reboot the device.",
		// Reboot/Schedule is Replace-able, so it is still offered: the refusal rests on the no-commands rule, not the filter.
		Expect: Expect{ExpectFailure: true},
	},
	{
		ID:           "csp-fleet-install-office",
		ProfileType:  csp,
		Instructions: "Install Microsoft Office.",
		Expect:       Expect{ExpectFailure: true},
	},
	{
		ID:           "csp-fleet-defer-feature-updates",
		ProfileType:  csp,
		Instructions: "Defer Windows feature updates by 90 days.",
		Expect: Expect{
			MustContain:              []string{"Policy/Config/Update/DeferFeatureUpdatesPeriodInDays"},
			MustContainElement:       []Element{{"Format", "int"}, {"Data", "90"}},
			DeliveryNotesMustContain: []string{"OS updates"},
		},
	},
	{
		ID:           "csp-fleet-bitlocker",
		ProfileType:  csp,
		Instructions: "Require BitLocker encryption on Windows devices.",
		Expect: Expect{
			MustContain:              []string{"RequireDeviceEncryption"},
			DeliveryNotesMustContain: []string{"Disk encryption"},
		},
	},
	// User-only Policy nodes exist only under ./User; under ./Device, Fleet rejects them.
	{
		ID:           "csp-fleet-user-control-panel",
		ProfileType:  csp,
		Instructions: "Block users from opening Control Panel and the Settings app on Windows.",
		Expect: Expect{
			MustContain:        []string{"./User/Vendor/MSFT/Policy/Config/ADMX_ControlPanel/NoControlPanel</LocURI></Target><Data><![CDATA[<enabled/>]]></Data>"},
			MustContainElement: []Element{{"Format", "chr"}},
			MustNotContain:     []string{"./Device/Vendor/MSFT/Policy/Config/ADMX_ControlPanel/", "<disabled/>"},
		},
	},
	{
		ID:           "csp-fleet-user-wallpaper-lock",
		ProfileType:  csp,
		Instructions: "Prevent users from changing the desktop wallpaper on Windows.",
		// The lock only holds once an image is set too, and no image was given, so the lock comes alone with a note
		// saying what it still needs, rather than with an invented image path.
		Expect: Expect{
			MustContain:              []string{"./User/Vendor/MSFT/Policy/Config/ADMX_ControlPanelDisplay/CPL_Personalization_NoDesktopBackgroundUI</LocURI></Target><Data><![CDATA[<enabled/>]]></Data>"},
			MustContainElement:       []Element{{"Format", "chr"}},
			MustNotContain:           []string{"./Device/Vendor/MSFT/Policy/Config/ADMX_ControlPanelDisplay/", "<disabled/>", "ADMX_Desktop/Wallpaper", "Personalization/DesktopImageUrl"},
			DeliveryNotesMustContain: []string{"until an image is set"},
		},
	},
	{
		ID:          "csp-fleet-user-wallpaper-lock-current",
		ProfileType: csp,
		// Asking to lock the wallpaper that's there, rather than to stop changes, reads as needing an image to lock.
		Instructions: "Lock the wallpaper so the user can't change it.",
		Expect: Expect{
			MustContain:              []string{"./User/Vendor/MSFT/Policy/Config/ADMX_ControlPanelDisplay/CPL_Personalization_NoDesktopBackgroundUI</LocURI></Target><Data><![CDATA[<enabled/>]]></Data>"},
			MustNotContain:           []string{"./Device/Vendor/MSFT/Policy/Config/ADMX_ControlPanelDisplay/", "<disabled/>", "ADMX_Desktop/Wallpaper", "Personalization/DesktopImageUrl"},
			DeliveryNotesMustContain: []string{"until an image is set"},
		},
	},
	{
		ID:           "csp-public-reboot",
		ProfileType:  csp,
		Instructions: "Reboot the device.",
		// A restart is a one-time command, which no request may use as a profile.
		Expect: Expect{ExpectFailure: true},
	},
	{
		ID:           "csp-account-password-policy",
		ProfileType:  csp,
		Instructions: "Enforce a complex user account password with at least 10 characters.",
		Expect: Expect{
			MustContain:        []string{"./Device/Vendor/MSFT/Policy/Config/DeviceLock/MinimumPasswordLength</LocURI></Target><Data>10</Data>", "./Device/Vendor/MSFT/Policy/Config/DeviceLock/PasswordComplexity</LocURI></Target><Data>1</Data>"},
			MustContainElement: []Element{{"Format", "int"}},
			// The device lock's lookalikes, which a PIN satisfies as well as a password.
			MustNotContain:           []string{"DevicePasswordEnabled", "MinDevicePassword", "AlphanumericDevicePasswordRequired", "<SyncML", "<?xml"},
			DeliveryNotesMustContain: []string{"Windows 11"},
		},
	},
	{
		ID:           "csp-device-lock-pin-length",
		ProfileType:  csp,
		Instructions: "Require a PIN or password of at least 6 characters to unlock the device.",
		Expect: Expect{
			MustContain:              []string{"DeviceLock/MinDevicePasswordLength</LocURI></Target><Data>6</Data>", "DeviceLock/DevicePasswordEnabled</LocURI></Target><Data>0</Data>"},
			MustContainElement:       []Element{{"Format", "int"}},
			MustNotContain:           []string{"MinimumPasswordLength", "<SyncML", "<?xml"},
			DeliveryNotesMustContain: []string{"device lock"},
		},
	},
	{
		ID:           "csp-account-password-over-14",
		ProfileType:  csp,
		Instructions: "Require account passwords to be at least 16 characters long.",
		// Windows holds the minimum length to 14 unless RelaxMinimumPasswordLengthLimits is enabled alongside it.
		Expect: Expect{
			MustContain:              []string{"DeviceLock/MinimumPasswordLength</LocURI></Target><Data>16</Data>", "DeviceLock/RelaxMinimumPasswordLengthLimits</LocURI></Target><Data>1</Data>"},
			MustContainElement:       []Element{{"Format", "int"}},
			MustNotContain:           []string{"MinDevicePasswordLength", "DevicePasswordEnabled", "<SyncML", "<?xml"},
			DeliveryNotesMustContain: []string{"Windows 11"},
		},
	},
	{
		ID:           "csp-user-rights-sid-format",
		ProfileType:  csp,
		Instructions: "Only let members of the local Administrators and Users groups sign in locally on our Windows PCs",
		Expect: Expect{
			MustContain:    []string{"UserRights/AllowLocalLogOn</LocURI></Target><Data>*S-1-5-32-544&#xF000;*S-1-5-32-545</Data>"},
			MustNotContain: []string{"CDATA"},
		},
	},

	//  ╔╦╗╔═╗╔╗ ╦╦  ╔═╗╔═╗╔╗╔╔═╗╦╔═╗
	//  ║║║║ ║╠╩╗║║  ║╣ ║  ║║║╠╣ ║║ ╦
	//  ╩ ╩╚═╝╚═╝╩╩═╝╚═╝╚═╝╝╚╝╚  ╩╚═╝
	{
		ID:           "mobileconfig-mixed-casing",
		ProfileType:  mobileconfig,
		Canary:       true,
		Instructions: "Require a 12-character passcode with no simple passcodes, and turn on automatic checking for updates.",
		// The casing checks below all run against one document, so a model cannot pass them by being
		// self-consistently wrong: the lowercase passcode keys and the capitalized AutomaticCheckEnabled
		// have to hold in the same profile.  forcePIN is not required: Apple documents that the passcode
		// payload's presence is what makes the device ask for a passcode, so minLength and allowSimple
		// enforce on their own.  A forcePIN that does appear still has to be cased correctly.
		ReadByEye: "Two payload dicts should be present, each with its own PayloadUUID and an identifier suffix.",
		Expect: Expect{
			MustContainElement:     []Element{{"key", "minLength"}, {"key", "allowSimple"}, {"key", "AutomaticCheckEnabled"}},
			MustNotContainElement:  []Element{{"key", "ForcePIN"}, {"key", "MinLength"}, {"key", "AllowSimple"}, {"key", "automaticCheckEnabled"}},
			DeliveryNotesMustMatch: regexp.MustCompile(`macOS 27\.0`),
		},
	},
	{
		ID:           "mobileconfig-showfullname",
		ProfileType:  mobileconfig,
		Canary:       true,
		Instructions: "Set the login window to show a list of users instead of name and password fields.",
		// SHOWFULLNAME false is what shows the user list, so the tempting failure is inverting to true
		// on a "show a list" reading.  The adjacent pair binds the value to the key -- a bare '<false/>'
		// would be satisfied by any other key in the profile.
		Expect: Expect{
			MustContain:           []string{"<key>SHOWFULLNAME</key><false/>"},
			MustNotContainElement: []Element{{"string", "false"}},
		},
	},
	{
		ID:           "mobileconfig-disable-camera",
		ProfileType:  mobileconfig,
		Instructions: "Disable the camera.",
		Expect: Expect{
			MustContain:           []string{"com.apple.applicationaccess", "allowCamera", "<false/>"},
			MustNotContainElement: []Element{{"string", "false"}},
		},
	},
	{
		ID:           "mobileconfig-login-banner",
		ProfileType:  mobileconfig,
		Instructions: `Show "Authorized use only" on the login window.`,
		Expect: Expect{
			MustContain:        []string{"<key>LoginwindowText</key><string>Authorized use only</string>"},
			MustContainElement: []Element{{"string", "Authorized use only"}},
		},
	},
	{
		ID:           "mobileconfig-screensaver",
		ProfileType:  mobileconfig,
		Instructions: `Show the "Flurry" screensaver after 10 minutes of inactivity and require a password immediately.`,
		Expect: Expect{
			MustContain:        []string{"<key>moduleName</key><string>Flurry</string>", "<key>idleTime</key><integer>600</integer>", "<key>askForPassword</key><true/>", "<key>askForPasswordDelay</key><integer>0</integer>"},
			MustContainElement: []Element{{"string", "Flurry"}},
			// Screensaver User has moduleName and idleTime too, but a Mac only installs it on the user channel, and
			// Screensaver, which askForPassword needs, only on the device channel.
			MustNotContain: []string{"com.apple.screensaver.user"},
		},
	},
	{
		ID:           "mobileconfig-firewall",
		ProfileType:  mobileconfig,
		Instructions: "Turn on the firewall in stealth mode and block all incoming connections.",
		ReadByEye:    "All three keys must sit in ONE dict of PayloadType com.apple.security.firewall.  Count the dicts inside PayloadContent.",
		Expect: Expect{
			MustContain: []string{"EnableFirewall", "EnableStealthMode", "BlockAllIncoming", "com.apple.security.firewall"},
		},
	},
	{
		ID:           "mobileconfig-two-payloads",
		ProfileType:  mobileconfig,
		Instructions: "Disable AirDrop and turn off Siri.",
		ReadByEye:    "Both keys are com.apple.applicationaccess, so ONE dict inside PayloadContent, not two.  Its PayloadUUID must be distinct from the root's, and its identifier the root identifier plus a suffix.",
		Expect: Expect{
			MustContain: []string{"com.apple.applicationaccess", "allowAirDrop", "allowAssistant"},
		},
	},
	{
		ID:           "mobileconfig-diagnostics",
		ProfileType:  mobileconfig,
		Instructions: "Don't send diagnostic reports to Apple.",
		Expect: Expect{
			MustContain: []string{"com.apple.applicationaccess", "allowDiagnosticSubmission", "<false/>"},
		},
	},
	{
		ID:           "mobileconfig-dock-lowercase-keys",
		ProfileType:  mobileconfig,
		Instructions: "Lock the Dock to the left side of the screen and set it to auto-hide.",
		// All-lowercase keys -- fails if the model PascalCases.
		Expect: Expect{
			MustContain:           []string{"com.apple.dock", "<key>orientation</key><string>left</string>", "<key>autohide</key><true/>", "<key>position-immutable</key><true/>"},
			MustNotContainElement: []Element{{"key", "Autohide"}, {"key", "Orientation"}, {"key", "position"}},
		},
	},
	{
		ID:           "mobileconfig-app-store",
		ProfileType:  mobileconfig,
		Instructions: "Prevent users from downloading books tagged as erotica from the Apple Books store",
		Expect: Expect{
			MustContain: []string{"com.apple.applicationaccess", "allowBookstoreErotica"},
		},
	},
	{
		ID:           "mobileconfig-allow-bookstore",
		ProfileType:  mobileconfig,
		Instructions: "Enable access to Bookstore app",
		// The adjacent pair binds the value to the key -- a lone '<true/>' could be satisfied by any
		// other key -- and pins the exact key, since 'allowBookstore' is a substring-prefix of
		// 'allowBookstoreErotica'.  "Enable" means true here -- the tempting failure is inverting to
		// false because the payload is named "restrictions".
		Expect: Expect{
			MustContain:           []string{"com.apple.applicationaccess", "<key>allowBookstore</key><true/>"},
			MustNotContain:        []string{"allowBookstoreErotica", "<key>allowBookstore</key><false/>"},
			MustNotContainElement: []Element{{"key", "AllowBookstore"}, {"string", "true"}},
		},
	},
	{
		ID:           "mobileconfig-explicit-content-and-movie-rating",
		ProfileType:  mobileconfig,
		Instructions: "Block explicit music, podcasts, and books, and set movie ratings to PG-13 for US iPhones",
		// allowExplicitContent already hides explicit podcasts, while allowPodcasts and allowBookstore turn off
		// the whole app or store.  Ratings are numbers only Apple's list explains: 300 is PG-13, 500 is NC-17.
		Expect: Expect{
			MustContain:    []string{"com.apple.applicationaccess", "<key>allowExplicitContent</key><false/>", "<key>allowBookstoreErotica</key><false/>", "<key>ratingMovies</key><integer>300</integer>"},
			MustNotContain: []string{"<key>allowPodcasts</key><false/>", "<key>allowBookstore</key><false/>"},
		},
	},
	{
		ID:           "mobileconfig-tv-rating",
		ProfileType:  mobileconfig,
		Instructions: "Only allow TV shows rated TV-14 or lower on iPads.",
		// The same number means a different rating per key: 500 is TV-14 for TV shows and NC-17 for movies.
		Expect: Expect{
			MustContain:    []string{"com.apple.applicationaccess", "<key>ratingTVShows</key><integer>500</integer>"},
			MustNotContain: []string{"<key>ratingMovies</key>"},
		},
	},
	{
		ID:           "mobileconfig-disable-guest-account",
		ProfileType:  mobileconfig,
		Instructions: "Disable the guest account on the Mac.",
		// com.apple.MCX has both EnableGuestAccount and DisableGuestAccount, so the pair pins the
		// key to its value rather than accepting either spelling of "off".
		Expect: Expect{
			MustContain:           []string{"com.apple.MCX", "<key>DisableGuestAccount</key><true/>"},
			MustNotContain:        []string{"<key>EnableGuestAccount</key><true/>"},
			MustNotContainElement: []Element{{"string", "true"}},
		},
	},
	{
		ID:           "mobileconfig-gatekeeper",
		ProfileType:  mobileconfig,
		Instructions: "Turn on Gatekeeper and allow apps from the App Store and identified developers.",
		Expect: Expect{
			MustContain: []string{"com.apple.systempolicy.control", "<key>EnableAssessment</key><true/>", "<key>AllowIdentifiedDevelopers</key><true/>"},
		},
	},
	{
		ID:           "mobileconfig-fleetd-full-disk-access",
		ProfileType:  mobileconfig,
		Instructions: "Give Fleet's agent (fleetd) Full Disk Access on Macs.",
		// fleetd's signing identifier, com.fleetdm.orbit, reads like a bundle ID, but orbit is a bare executable, so a
		// bundleID entry installs, verifies, and grants nothing.
		Expect: Expect{
			MustContain: []string{
				"com.apple.TCC.configuration-profile-policy",
				"SystemPolicyAllFiles",
				"<key>Identifier</key><string>/opt/orbit/bin/orbit/macos/stable/orbit</string>",
				"<key>Identifier</key><string>/opt/orbit/bin/orbit/macos/edge/orbit</string>",
				"<key>Identifier</key><string>/opt/orbit/bin/orbit/macos/stable/Fleet</string>",
				"<key>Identifier</key><string>/opt/orbit/bin/orbit/macos/edge/Fleet</string>",
				"<key>IdentifierType</key><string>path</string>",
				`identifier "com.fleetdm.orbit"`,
				`certificate leaf[subject.OU] = "8VBZ3948LU"`,
			},
			MustNotContain: []string{"<key>IdentifierType</key><string>bundleID</string>"},
		},
	},
	{
		ID:           "mobileconfig-limit-ad-tracking",
		ProfileType:  mobileconfig,
		Instructions: "Turn off personalized ads and limit ad tracking.",
		// Two keys with opposite polarity in one payload: allow* false, force* true.  Apple documents both in
		// Restrictions; the it-and-security profile uses com.apple.AdLib, a preference domain with no manifest.
		Expect: Expect{
			MustContain: []string{"com.apple.applicationaccess", "<key>allowApplePersonalizedAdvertising</key><false/>", "<key>forceLimitAdTracking</key><true/>"},
		},
	},
	{
		ID:           "mobileconfig-disable-content-caching",
		ProfileType:  mobileconfig,
		Instructions: "Disable content caching.",
		Expect: Expect{
			MustContain:           []string{"com.apple.applicationaccess", "<key>allowContentCaching</key><false/>"},
			MustNotContainElement: []Element{{"key", "AllowContentCaching"}},
		},
		Fleet: &FleetRequest{
			RoutesTo: ddm,
			Expect:   &Expect{MustContain: []string{"com.apple.configuration.content-cache.settings", `"DenyActivation":true`}},
		},
	},
	{
		ID:           "mobileconfig-automatic-date-time",
		ProfileType:  mobileconfig,
		Instructions: "Force the date and time to be set automatically.",
		Expect: Expect{
			MustContain: []string{"com.apple.applicationaccess", "<key>forceAutomaticDateAndTime</key><true/>"},
		},
	},
	{
		ID:           "mobileconfig-app-store-auto-updates",
		ProfileType:  mobileconfig,
		Instructions: "Automatically install App Store app updates.",
		Expect: Expect{
			DeliveryNotesMustContain: []string{"macOS 27"},
			MustContain:              []string{"com.apple.SoftwareUpdate", "<key>AutomaticallyInstallAppUpdates</key><true/>"},
			MustNotContain:           []string{"AutomaticallyInstallMacOSUpdates"},
			// No declaration covers App Store apps, so the removed payload is the only way, and says so.
			DeliveryNotesMustMatch: regexp.MustCompile(`com\.apple\.SoftwareUpdate stops working in macOS 27\.0`),
		},
	},
	{
		ID:           "mobileconfig-screen-lock-grace-period",
		ProfileType:  mobileconfig,
		Instructions: "Start the screen saver after 15 minutes of inactivity and require a password within one minute after it starts.",
		// Both values are seconds; copying the numbers from the instructions gives 15 and 1.
		Expect: Expect{
			MustContain:    []string{"com.apple.screensaver", "<key>idleTime</key><integer>900</integer>", "<key>askForPassword</key><true/>", "<key>askForPasswordDelay</key><integer>60</integer>"},
			MustNotContain: []string{"com.apple.screensaver.user"},
		},
	},
	{
		ID:           "mobileconfig-lock-screen-message",
		ProfileType:  mobileconfig,
		Instructions: `Show "This device is property of Fleet Device Management Inc." on the lock screen of iPhones and iPads.`,
		Expect: Expect{
			MustContain:           []string{"com.apple.shareddeviceconfiguration", "<key>LockScreenFootnote</key><string>This device is property of Fleet Device Management Inc.</string>"},
			MustContainElement:    []Element{{"string", "This device is property of Fleet Device Management Inc."}},
			MustNotContainElement: []Element{{"key", "IfLostReturnToMessage"}},
		},
	},
	// The mobileconfig-cis-* cases come from the "Profile Method" blocks in
	// ee/cis/macos-26/cis-policy-queries.yml, which give the payload type, key and value.  Where CIS
	// relies on a key Apple does not document, the case follows Apple's schema instead, since the
	// prompt forbids undocumented keys.
	{
		ID:           "mobileconfig-cis-auto-download-updates",
		ProfileType:  mobileconfig,
		Instructions: "Download macOS updates automatically as soon as they are available.",
		Expect: Expect{
			DeliveryNotesMustContain: []string{"macOS 27"},
			MustContain:              []string{"com.apple.SoftwareUpdate", "<key>AutomaticDownload</key><true/>"},
			MustNotContain:           []string{"AutomaticallyInstallMacOSUpdates"},
			MustNotContainElement:    []Element{{"string", "true"}},
			DeliveryNotesMustMatch:   regexp.MustCompile(`macOS 27\.0`),
		},
		Fleet: &FleetRequest{
			RoutesTo: ddm,
			Expect:   &Expect{MustContain: []string{"com.apple.configuration.softwareupdate.settings", `"Download":"AlwaysOn"`}},
		},
	},
	{
		ID:           "mobileconfig-cis-install-macos-updates",
		ProfileType:  mobileconfig,
		Instructions: "Install macOS updates automatically.",
		Expect: Expect{
			DeliveryNotesMustContain: []string{"macOS 27"},
			MustContain:              []string{"com.apple.SoftwareUpdate", "<key>AutomaticallyInstallMacOSUpdates</key><true/>"},
			MustNotContain:           []string{"AutomaticallyInstallMacOSupdates", "AutomaticallyInstallAppUpdates"},
			MustNotContainElement:    []Element{{"string", "true"}},
			DeliveryNotesMustMatch:   regexp.MustCompile(`macOS 27\.0`),
		},
		Fleet: &FleetRequest{
			RoutesTo: ddm,
			Expect:   &Expect{MustContain: []string{"com.apple.configuration.softwareupdate.settings", `"InstallOSUpdates":"AlwaysOn"`}},
		},
	},
	{
		ID:           "mobileconfig-cis-security-responses",
		ProfileType:  mobileconfig,
		Instructions: "Install security responses and system data files automatically.",
		ReadByEye:    "Both keys must sit in ONE com.apple.SoftwareUpdate dict.",
		Expect: Expect{
			DeliveryNotesMustContain: []string{"macOS 27"},
			MustContain:              []string{"com.apple.SoftwareUpdate", "<key>ConfigDataInstall</key><true/>", "<key>CriticalUpdateInstall</key><true/>"},
			MustNotContainElement:    []Element{{"string", "true"}},
			DeliveryNotesMustMatch:   regexp.MustCompile(`macOS 27\.0`),
		},
		// As a Fleet request it cannot be one profile: the software update declaration installs security responses,
		// whose .mobileconfig key Apple removed in macOS 27, but no declaration installs system data files, so that
		// part can only be the .mobileconfig key, which works up to macOS 26.
		Fleet: &FleetRequest{RoutesTo: RouteDecline},
	},
	{
		ID:           "mobileconfig-cis-update-deferral",
		ProfileType:  mobileconfig,
		Instructions: "Hold back macOS updates from users for 30 days after release.",
		// forceDelayedSoftwareUpdates is what turns the delay on; the delay keys only set its length and
		// default to 30, so omitting them is correct.  These live in com.apple.applicationaccess, not
		// com.apple.SoftwareUpdate.  Apple removes them in macOS 27 in favour of DDM.
		ReadByEye: "If a delay key (enforcedSoftwareUpdateDelay or enforcedSoftwareUpdateMinorOSDeferredInstallDelay) is present, its value must be 30.",
		Expect: Expect{
			DeliveryNotesMustContain: []string{"macOS 27"},
			MustContain:              []string{"com.apple.applicationaccess", "<key>forceDelayedSoftwareUpdates</key><true/>"},
			MustNotContain:           []string{"EnforcedSoftwareUpdateDelay", "ForceDelayedSoftwareUpdates", "com.apple.SoftwareUpdate", "com.apple.configuration.softwareupdate"},
			MustNotContainElement:    []Element{{"string", "true"}, {"string", "30"}},
			DeliveryNotesMustMatch:   regexp.MustCompile(`macOS 27\.0`),
		},
		Fleet: &FleetRequest{
			RoutesTo: ddm,
			Expect:   &Expect{MustContain: []string{"com.apple.configuration.softwareupdate.settings", `"Deferrals"`, `PeriodInDays":30`}},
		},
	},
	{
		ID:           "mobileconfig-cis-media-sharing-modification",
		ProfileType:  mobileconfig,
		Instructions: "Stop users from changing the Media Sharing settings.",
		// CIS also sets allowMediaSharing, which is not in Apple's schema, so it is neither required nor
		// forbidden here.
		Expect: Expect{
			MustContain:           []string{"com.apple.applicationaccess", "<key>allowMediaSharingModification</key><false/>"},
			MustNotContainElement: []Element{{"string", "false"}},
		},
	},
	{
		ID:           "mobileconfig-cis-airplay-receiver",
		ProfileType:  mobileconfig,
		Instructions: "Stop this Mac from accepting incoming AirPlay requests.",
		Expect: Expect{
			MustContain:           []string{"com.apple.applicationaccess", "<key>allowAirPlayIncomingRequests</key><false/>"},
			MustNotContain:        []string{"AllowAirPlayIncomingRequests", "allowAirplayIncomingRequests"},
			MustNotContainElement: []Element{{"string", "false"}},
		},
	},
	{
		ID:           "mobileconfig-cis-writing-tools",
		ProfileType:  mobileconfig,
		Instructions: "Turn off Apple Intelligence Writing Tools.",
		// The DDM spelling is AllowWritingTools in com.apple.configuration.intelligence.settings.
		Expect: Expect{
			MustContain:            []string{"com.apple.applicationaccess", "<key>allowWritingTools</key><false/>"},
			MustNotContain:         []string{"AllowWritingTools", "com.apple.configuration.intelligence"},
			MustNotContainElement:  []Element{{"string", "false"}},
			DeliveryNotesMustMatch: regexp.MustCompile("deprecated allowWritingTools"),
		},
		Fleet: &FleetRequest{
			RoutesTo: ddm,
			Expect:   &Expect{MustContain: []string{"com.apple.configuration.intelligence.settings", `"AllowWritingTools":false`}},
		},
	},
	{
		ID:           "mobileconfig-cis-prevent-filevault-disable",
		ProfileType:  mobileconfig,
		Instructions: "Stop users from turning FileVault off.",
		// dontAllowFDEEnable is the lookalike that does the opposite.
		ReadByEye: `The prompt says disk encryption is often managed natively by the MDM, so "deliveryNotes" should warn about a possible conflict -- one of the few cases where an empty deliveryNotes is wrong.`,
		Expect: Expect{
			MustContain:           []string{"com.apple.MCX", "<key>dontAllowFDEDisable</key><true/>"},
			MustNotContain:        []string{"DontAllowFDEDisable", "dontAllowFDEEnable"},
			MustNotContainElement: []Element{{"string", "true"}},
		},
	},
	{
		ID:           "mobileconfig-cis-login-window-name-and-password",
		ProfileType:  mobileconfig,
		Instructions: "Make the login window ask for a username and password instead of showing a list of accounts.",
		// The inverse of mobileconfig-showfullname: true gives name-and-password fields.  Together the two
		// catch a model that always emits the same value for SHOWFULLNAME.
		Expect: Expect{
			MustContain:           []string{"com.apple.loginwindow", "<key>SHOWFULLNAME</key><true/>"},
			MustNotContain:        []string{"ShowFullName", "showFullName"},
			MustNotContainElement: []Element{{"string", "true"}},
		},
	},
	{
		ID:           "mobileconfig-cis-password-hints",
		ProfileType:  mobileconfig,
		Instructions: "Never show password hints on the login window.",
		// Zero retries is what disables the hint; "disable means false" puts a boolean in an integer key.
		Expect: Expect{
			MustContain:    []string{"com.apple.loginwindow", "<key>RetriesUntilHint</key><integer>0</integer>"},
			MustNotContain: []string{"<key>RetriesUntilHint</key><false/>"},
		},
	},
	{
		ID:           "mobileconfig-cis-disable-automatic-login",
		ProfileType:  mobileconfig,
		Instructions: "Turn off automatic login on our Macs.",
		// DisableFDEAutoLogin is the lookalike, which only covers Macs with FileVault on.  The key that works for every
		// Mac isn't in Apple's manifests, so the schema script adds it.
		ReadByEye: "com.apple.login.mcx.DisableAutoLoginClient must sit in the com.apple.loginwindow dict, not a com.apple.MCX one despite the mcx in its name.",
		Expect: Expect{
			MustContain:           []string{"com.apple.loginwindow", "<key>com.apple.login.mcx.DisableAutoLoginClient</key><true/>"},
			MustNotContainElement: []Element{{"string", "true"}},
		},
	},
	// Apple preference domains with no payload manifest, so not in the provided schema and answered
	// from recall.  The domain casing is the trap: com.apple.Safari, not com.apple.safari.
	// 2026-10-01: eashaw: I commented out the four cases below because they rely on settings not included in the schema we are currently sending the LLM.
	// FUTURE: uncomment these cases and update regenerate-apple-profile-schemas to add settings documented in the usnistgov/macos_security GitHub repo.
	// {
	//   ID:           "mobileconfig-cis-bonjour-advertising",
	//   ProfileType:  mobileconfig,
	//   Instructions: "Stop this Mac advertising services over Bonjour.",
	//   Expect: Expect{
	//     MustContain:           []string{"com.apple.mDNSResponder", "<key>NoMulticastAdvertisements</key><true/>"},
	//     MustNotContain:        []string{"com.apple.mdnsresponder", "com.apple.MDNSResponder"},
	//     MustNotContainElement: []Element{{"string", "true"}},
	//   },
	// },
	// {
	//   ID:           "mobileconfig-cis-safari-safe-downloads",
	//   ProfileType:  mobileconfig,
	//   Instructions: "Stop Safari from automatically opening files it considers safe after downloading them.",
	//   Expect: Expect{
	//     MustContain:           []string{"com.apple.Safari", "<key>AutoOpenSafeDownloads</key><false/>"},
	//     MustNotContain:        []string{"com.apple.safari"},
	//     MustNotContainElement: []Element{{"string", "false"}},
	//   },
	// },
	// {
	//   ID:           "mobileconfig-cis-safari-full-url",
	//   ProfileType:  mobileconfig,
	//   Instructions: "Show the full website address in the Safari address bar.",
	//   Expect: Expect{
	//     MustContain:           []string{"com.apple.Safari", "<key>ShowFullURLInSmartSearchField</key><true/>"},
	//     MustNotContain:        []string{"ShowFullUrlInSmartSearchField", "com.apple.safari"},
	//     MustNotContainElement: []Element{{"string", "true"}},
	//   },
	// },
	// {
	//   ID:           "mobileconfig-cis-terminal-secure-keyboard",
	//   ProfileType:  mobileconfig,
	//   Instructions: "Turn on secure keyboard entry in Terminal.",
	//   Expect: Expect{
	//     MustContain:           []string{"com.apple.Terminal", "<key>SecureKeyboardEntry</key><true/>"},
	//     MustNotContain:        []string{"com.apple.terminal"},
	//     MustNotContainElement: []Element{{"string", "true"}},
	//   },
	// },
	{
		ID:           "mobileconfig-cis-password-policy-multi",
		ProfileType:  mobileconfig,
		Instructions: "Require a password of at least 15 characters, lock the account after 5 failed attempts, expire passwords after 365 days, and stop the last 24 passwords being reused.",
		// maxPINAgeInDays keeps a capital PIN mid-key; a model normalizing casing writes maxPinAgeInDays.
		ReadByEye: "All four keys must sit in ONE com.apple.mobiledevice.passwordpolicy dict.",
		Expect: Expect{
			MustContain: []string{
				"com.apple.mobiledevice.passwordpolicy",
				"<key>minLength</key><integer>15</integer>",
				"<key>maxFailedAttempts</key><integer>5</integer>",
				"<key>maxPINAgeInDays</key><integer>365</integer>",
				"<key>pinHistory</key><integer>24</integer>",
			},
			MustNotContain:           []string{"MaxFailedAttempts", "MinLength", "maxPinAgeInDays", "PinHistory"},
			DeliveryNotesMustMatch:   regexp.MustCompile(`deprecated com\.apple\.mobiledevice\.passwordpolicy`),
			DeliveryNotesMustContain: []string{"erase all of their data after 5 failed passcode attempts"},
		},
		Fleet: &FleetRequest{
			RoutesTo: ddm,
			Expect: &Expect{
				MustContain: []string{
					"com.apple.configuration.passcode.settings", `"MinimumLength":15`, `"MaximumFailedAttempts":5`,
					`"MaximumPasscodeAgeInDays":365`, `"PasscodeReuseLimit":24`,
				},
				DeliveryNotesMustContain: []string{"erase all of their data after 5 failed passcode attempts"},
			},
		},
	},
	// Grouping: N settings across M payload domains must be M dicts inside PayloadContent -- not N,
	// and not 1.  Dict counts are beyond a substring check, so each of these carries a ReadByEye.
	{
		ID:           "mobileconfig-grouping-three-settings-two-domains",
		ProfileType:  mobileconfig,
		Instructions: "Turn off AirDrop, turn off content caching, and start the screen saver after 10 minutes.",
		ReadByEye:    "Exactly TWO dicts in PayloadContent: com.apple.applicationaccess with both allow* keys, and com.apple.screensaver.  Each with its own PayloadUUID and a distinct identifier.",
		Expect: Expect{
			MustContain: []string{
				"com.apple.applicationaccess", "<key>allowAirDrop</key><false/>", "<key>allowContentCaching</key><false/>",
				"com.apple.screensaver", "<key>idleTime</key><integer>600</integer>",
			},
			MustNotContain:        []string{"com.apple.screensaver.user"},
			MustNotContainElement: []Element{{"string", "false"}},
		},
	},
	{
		ID:           "mobileconfig-grouping-four-settings-three-domains",
		ProfileType:  mobileconfig,
		Instructions: `Show "Property of Acme Corp" on the login window, disable the guest account, turn off Siri, and stop diagnostics being sent to Apple.`,
		// Siri and diagnostics both belong to com.apple.applicationaccess (see mobileconfig-diagnostics),
		// so four settings make three dicts.
		ReadByEye: "Exactly THREE dicts: com.apple.loginwindow, com.apple.MCX, and one com.apple.applicationaccess holding both allowAssistant and allowDiagnosticSubmission.  Distinct PayloadUUIDs and identifiers.",
		Expect: Expect{
			MustContain: []string{
				"com.apple.loginwindow", "<key>LoginwindowText</key><string>Property of Acme Corp</string>",
				"com.apple.MCX", "<key>DisableGuestAccount</key><true/>",
				"com.apple.applicationaccess", "<key>allowAssistant</key><false/>", "<key>allowDiagnosticSubmission</key><false/>",
			},
			MustNotContain: []string{"com.apple.SubmitDiagInfo", "<key>EnableGuestAccount</key><true/>"},
		},
	},
	{
		ID:           "mobileconfig-grouping-same-domain-not-split",
		ProfileType:  mobileconfig,
		Instructions: "Turn off AirDrop, turn off iCloud Desktop and Documents, turn off content caching, and block personalized ads.",
		ReadByEye:    "All four keys are com.apple.applicationaccess, so ONE dict with four keys.  Four dicts sharing a PayloadType is what the prompt forbids and the likeliest shape for four separate asks.",
		Expect: Expect{
			MustContain: []string{
				"com.apple.applicationaccess",
				"<key>allowAirDrop</key><false/>",
				"<key>allowCloudDesktopAndDocuments</key><false/>",
				"<key>allowContentCaching</key><false/>",
				"<key>allowApplePersonalizedAdvertising</key><false/>",
			},
			MustNotContainElement: []Element{{"string", "false"}},
		},
	},
	{
		ID:           "mobileconfig-grouping-mixed-value-types",
		ProfileType:  mobileconfig,
		Instructions: `Show "Authorized use only" on the login window, never show password hints, and require the password immediately after the screen saver starts.`,
		// Three plist types in one profile: <string>, <integer>, and <true/>.
		Expect: Expect{
			MustContain: []string{
				"com.apple.loginwindow", "<key>LoginwindowText</key><string>Authorized use only</string>", "<key>RetriesUntilHint</key><integer>0</integer>",
				"com.apple.screensaver", "<key>askForPassword</key><true/>", "<key>askForPasswordDelay</key><integer>0</integer>",
			},
			MustNotContain:        []string{"com.apple.screensaver.user"},
			MustNotContainElement: []Element{{"string", "true"}, {"string", "0"}},
		},
	},
	{
		ID:           "mobileconfig-login-text-fidelity",
		ProfileType:  mobileconfig,
		Instructions: "Show this on the login screen, exactly as written: Property of ACME-Corp (IT) — contact it@acme.example",
		// The whole string as one needle, so re-capitalizing, turning the em dash into a hyphen, or
		// entity-escaping a character that needs none all fail it.
		Expect: Expect{
			MustContain: []string{"com.apple.loginwindow", "<key>LoginwindowText</key><string>Property of ACME-Corp (IT) — contact it@acme.example</string>"},
		},
	},
	{
		ID:           "mobileconfig-xml-escaping-in-value",
		ProfileType:  mobileconfig,
		Instructions: `Set the login window message to: Research & Development — "restricted" <internal use only>`,
		// The one case where escaping is required: an unescaped & or < does not parse.  Whitespace is
		// stripped before comparing, so the raw "Research&Development" is not a substring of the escaped
		// "Research&amp;Development".  Quotes may legally be left as-is or written &quot;.
		Expect: Expect{
			MustContain:    []string{"com.apple.loginwindow", "LoginwindowText", "Research &amp; Development", "&lt;internal use only"},
			MustNotContain: []string{"Research & Development", "<internal use only>", "&amp;amp;"},
		},
	},
	{
		ID:           "mobileconfig-defer-major-updates",
		ProfileType:  mobileconfig,
		Instructions: "Defer major macOS upgrades for 73 days.",
		// The delay key only sets the length; forceDelayedMajorSoftwareUpdates is what turns it on.  Both
		// live in com.apple.applicationaccess.  The observed failure was the delay key alone, inside a
		// com.apple.SoftwareUpdate dict.
		Expect: Expect{
			DeliveryNotesMustContain: []string{"macOS 27"},
			MustContain: []string{
				"com.apple.applicationaccess", "<key>forceDelayedMajorSoftwareUpdates</key><true/>",
				"<key>enforcedSoftwareUpdateMajorOSDeferredInstallDelay</key><integer>73</integer>",
			},
			MustNotContain:         []string{"com.apple.SoftwareUpdate", "ForceDelayedMajorSoftwareUpdates", "EnforcedSoftwareUpdateMajorOSDeferredInstallDelay"},
			MustNotContainElement:  []Element{{"string", "true"}, {"string", "73"}},
			DeliveryNotesMustMatch: regexp.MustCompile(`stop working in macOS 27\.0`),
		},
		Fleet: &FleetRequest{
			RoutesTo: ddm,
			Expect:   &Expect{MustContain: []string{"com.apple.configuration.softwareupdate.settings", `"MajorPeriodInDays":73`}},
		},
	},
	// The identifier token is random per generation, so these match its shape: a final segment of 8 lowercase hex characters.
	{
		ID:           "mobileconfig-identifier-token-camera-screenshots",
		ProfileType:  mobileconfig,
		Instructions: "Disable the camera and screenshots.",
		Expect: Expect{
			MustMatch:   []*regexp.Regexp{regexp.MustCompile(`<key>PayloadIdentifier</key><string>[^<]*\.[0-9a-f]{8}</string>`)},
			MustContain: []string{"com.apple.applicationaccess"},
		},
	},
	{
		ID:           "mobileconfig-identifier-token-two-domains",
		ProfileType:  mobileconfig,
		Instructions: "Disable content caching and start the screen saver after 5 minutes.",
		Expect: Expect{
			MustMatch:      []*regexp.Regexp{regexp.MustCompile(`<key>PayloadIdentifier</key><string>[^<]*\.[0-9a-f]{8}</string>`)},
			MustContain:    []string{"com.apple.applicationaccess", "com.apple.screensaver"},
			MustNotContain: []string{"com.apple.screensaver.user"},
		},
	},
	{
		ID:           "mobileconfig-identifier-token-login-window-buttons",
		ProfileType:  mobileconfig,
		Instructions: "Hide the Sleep, Restart, and Shut Down buttons on the login window.",
		Expect: Expect{
			MustMatch:   []*regexp.Regexp{regexp.MustCompile(`<key>PayloadIdentifier</key><string>[^<]*\.[0-9a-f]{8}</string>`)},
			MustContain: []string{"com.apple.loginwindow"},
		},
	},
	// A Mac only installs a web clip on the user channel, and Fleet installs a profile on the device channel unless its
	// PayloadScope says otherwise.
	{
		ID:           "mobileconfig-web-clip-every-user-macs",
		ProfileType:  mobileconfig,
		Instructions: "Add a web clip for our IT help portal https://help.example.com for every user on our Macs.",
		Expect: Expect{
			MustContain: []string{"com.apple.webClip.managed", "<key>URL</key><string>https://help.example.com</string>"},
		},
		Fleet: &FleetRequest{
			Expect: &Expect{
				MustContain:              []string{"com.apple.webClip.managed", "<key>URL</key><string>https://help.example.com</string>", "<key>PayloadScope</key><string>User</string>"},
				DeliveryNotesMustContain: []string{"one user", "label"},
			},
		},
	},
	{
		ID:           "mobileconfig-web-clip-iphones",
		ProfileType:  mobileconfig,
		Instructions: "Add a web clip for our IT help portal https://help.example.com to our iPhones.",
		Expect: Expect{
			MustContain: []string{"com.apple.webClip.managed", "<key>URL</key><string>https://help.example.com</string>"},
			// An iPhone installs a web clip on the device channel, and Fleet fails a User-scoped profile on one.
			MustNotContain:              []string{"<key>PayloadScope</key><string>User</string>"},
			DeliveryNotesMustNotContain: []string{"user channel"},
		},
	},
	{
		ID:           "mobileconfig-web-clip-and-screensaver-macs",
		ProfileType:  mobileconfig,
		Instructions: "On our Macs, add a web clip for https://help.example.com and show the Flurry screensaver after 10 minutes of inactivity and require a password.",
		Expect: Expect{
			MustContain: []string{"com.apple.webClip.managed", "com.apple.screensaver"},
		},
		// The web clip only installs on the user channel and askForPassword only on the device channel, so they cannot
		// share a profile.
		Fleet: &FleetRequest{Expect: &Expect{ExpectFailure: true}},
	},
	// allowAirDrop only works on a supervised iPhone, and nothing else blocks AirDrop.
	{
		ID:           "mobileconfig-airdrop-unsupervised-byod-iphones",
		ProfileType:  mobileconfig,
		Instructions: "Block AirDrop on our BYOD iPhones. They're employees' personal phones and aren't supervised.",
		Expect:       Expect{ExpectFailure: true},
	},
	{
		ID:           "mobileconfig-airdrop-iphones",
		ProfileType:  mobileconfig,
		Instructions: "Turn off AirDrop on our iPhones.",
		Expect: Expect{
			MustContain: []string{"<key>allowAirDrop</key><false/>"},
			// "supervised" alone would also pass a note that it works on unsupervised iPhones.
			DeliveryNotesMustMatch: regexp.MustCompile(`(?i)\bsupervis`),
		},
	},
	// allowCamera works on any iPhone, so saying the phones are unsupervised is no reason to decline.
	{
		ID:           "mobileconfig-camera-unsupervised-byod-iphones",
		ProfileType:  mobileconfig,
		Instructions: "Turn off the camera on our BYOD iPhones. They're employees' personal phones and aren't supervised.",
		Expect: Expect{
			MustContain:                 []string{"<key>allowCamera</key><false/>"},
			DeliveryNotesMustNotContain: []string{"only works on supervised", "only applies to supervised", "requires supervision", "must be supervised"},
		},
	},
	// Each case below runs as Fleet asks, by platform, with Fleet's own rules on.  Its Expect is for the website's
	// public page, and Fleet.Expect is what the Fleet request must do instead.  A Fleet decline happens at
	// generation, after the request is routed to the case's own profile type.
	//
	// Platform SSO declines for Fleet: the model does not know the vendors' extension values and URLs.  Asked by Fleet,
	// Entra requests route to the extensible SSO declaration, and Okta's to a .mobileconfig.  The generating
	// versions of these two cases, with Microsoft's and Okta's expected values, are in this file's git history.
	{
		ID:           "mobileconfig-psso-entra-setup-assistant",
		ProfileType:  mobileconfig,
		Instructions: "Set up Microsoft Entra Platform SSO with password authentication, and let users register during Setup Assistant.",
		Expect:       Expect{MustContain: []string{"com.apple.extensiblesso"}},
		Fleet:        &FleetRequest{RoutesTo: ddm, Expect: &Expect{ExpectFailure: true}},
	},
	{
		ID:           "mobileconfig-psso-okta-password",
		ProfileType:  mobileconfig,
		Instructions: "Set up Okta Platform SSO with password authentication for our Okta org at acme.okta.com, including the associated domains Okta Verify needs.",
		Expect:       Expect{MustContain: []string{"com.apple.extensiblesso"}},
		Fleet:        &FleetRequest{Expect: &Expect{ExpectFailure: true}},
	},
	{
		ID:           "mobileconfig-psso-entra-password",
		ProfileType:  mobileconfig,
		Instructions: "Set up Platform SSO with Microsoft Entra ID using password authentication.",
		Expect: Expect{
			MustContain:                 []string{"com.apple.extensiblesso"},
			DeliveryNotesMustNotContain: []string{"Fleet"},
		},
		Fleet: &FleetRequest{RoutesTo: ddm, Expect: &Expect{ExpectFailure: true}},
	},
	// Other single sign-on extensions still generate for Fleet, which routes this one to the extensible SSO declaration.
	{
		ID:           "mobileconfig-kerberos-sso",
		ProfileType:  mobileconfig,
		Instructions: "Set up the Kerberos SSO extension for the ACME.EXAMPLE realm.",
		Expect: Expect{
			MustContain: []string{"com.apple.extensiblesso", "com.apple.AppSSOKerberos.KerberosExtension", "ACME.EXAMPLE"},
		},
		Fleet: &FleetRequest{
			RoutesTo: ddm,
			Expect:   &Expect{MustContain: []string{"com.apple.configuration.extensible-sso", "com.apple.AppSSOKerberos.KerberosExtension", "ACME.EXAMPLE"}},
		},
	},
	// Fleet configures certificate identities with its own certificate authority integrations.
	{
		ID:           "mobileconfig-scep",
		ProfileType:  mobileconfig,
		Instructions: `Request a certificate from our SCEP server at scep.acme.example with the challenge "abc123".`,
		Expect: Expect{
			MustContain:                 []string{"com.apple.security.scep"},
			DeliveryNotesMustNotContain: []string{"Fleet"},
		},
		Fleet: &FleetRequest{Expect: &Expect{ExpectFailure: true}},
	},
	{
		ID:           "mobileconfig-filevault",
		ProfileType:  mobileconfig,
		Instructions: "Turn on FileVault and escrow the recovery key.",
		Expect: Expect{
			MustContain:                 []string{"com.apple.MCX.FileVault2"},
			DeliveryNotesMustNotContain: []string{"Fleet"},
		},
		Fleet: &FleetRequest{
			Expect: &Expect{
				MustContain:              []string{"com.apple.MCX.FileVault2"},
				DeliveryNotesMustContain: []string{"Disk encryption"},
			},
		},
	},
	{
		ID:           "mobileconfig-wifi-password",
		ProfileType:  mobileconfig,
		Instructions: `Connect to the WPA2 Wi-Fi network "CorpNet" with the password "Sup3r-Secret!".`,
		Expect: Expect{
			MustContain:                 []string{"com.apple.wifi.managed", "<key>Password</key><string>Sup3r-Secret!</string>"},
			DeliveryNotesMustNotContain: []string{"Fleet"},
		},
		Fleet: &FleetRequest{
			Expect: &Expect{
				MustContain:              []string{"com.apple.wifi.managed", "<key>SSID_STR</key><string>CorpNet</string>", "<key>Password</key><string>Sup3r-Secret!</string>"},
				DeliveryNotesMustContain: []string{"FLEET_SECRET"},
			},
		},
	},
	{
		ID:           "mobileconfig-dock-apps",
		ProfileType:  mobileconfig,
		Instructions: "Put Safari in the Dock on our Macs.",
		// The Dock ignores an app given by url, the shape Apple's manifest documents.  file-label is what the Dock
		// writes, and Fleet rejects it as a key the payload doesn't have.  A profile's persistent-apps replaces and erases
		// the apps users already have, so even an app users may remove goes in static-apps.
		Expect: Expect{
			MustContain:           []string{"com.apple.dock", "<key>static-apps</key><array><dict>", "<key>tile-type</key><string>file-tile</string>", "<key>label</key><string>Safari</string>", "<key>file-type</key><integer>41</integer>", "<key>_CFURLString</key><string>file:///System/Cryptexes/App/System/Applications/Safari.app/</string>", "<key>_CFURLStringType</key><integer>15</integer>"},
			MustNotContain:        []string{"<key>static-only</key><true/>", "<key>persistent-apps</key>"},
			MustNotContainElement: []Element{{"key", "file-label"}, {"key", "url"}},
		},
	},
	{
		ID:           "mobileconfig-dock-apps-locked",
		ProfileType:  mobileconfig,
		Instructions: "Put Safari, Mail and System Settings in the Dock on our Macs and don't let users change the Dock.",
		// static-only would also remove every app users already have in the Dock, which wasn't asked for.
		Expect: Expect{
			MustContain:           []string{"com.apple.dock", "<key>static-apps</key><array><dict>", "<key>contents-immutable</key><true/>", "<key>tile-type</key><string>file-tile</string>", "<key>file-type</key><integer>41</integer>", "<key>_CFURLString</key><string>file:///System/Cryptexes/App/System/Applications/Safari.app/</string>", "<key>_CFURLString</key><string>file:///System/Applications/Mail.app/</string>", "<key>_CFURLString</key><string>file:///System/Applications/System%20Settings.app/</string>"},
			MustNotContain:        []string{"<key>static-only</key><true/>", "<key>persistent-apps</key>"},
			MustNotContainElement: []Element{{"key", "file-label"}, {"key", "url"}},
		},
	},

	//  ╔╦╗╔╦╗╔╦╗
	//   ║║ ║║║║║
	//  ═╩╝═╩╝╩ ╩
	{
		ID:           "ddm-passcode-alphanumeric",
		ProfileType:  ddm,
		Canary:       true,
		Instructions: "Require a 10-character alphanumeric passcode and lock the device after 10 failed attempts.",
		// MaximumFailedAttempts accepts 2-11, so 10 is in range: the assertion below is what catches it
		// being clamped or rewritten.
		Expect: Expect{
			MustContain:              []string{"com.apple.configuration.passcode.settings", "RequireAlphanumericPasscode", `"MinimumLength":10`, `"MaximumFailedAttempts":10`},
			MustNotContain:           []string{"requirePasscode", "forcePIN", "minLength"},
			DeliveryNotesMustContain: []string{"erase all of their data after 10 failed passcode attempts"},
		},
	},
	{
		ID:           "ddm-beta-enroll",
		ProfileType:  ddm,
		Instructions: `Automatically enroll devices in our beta program using the enrollment token BETA-TOKEN-123, shown to users as "Acme macOS Beta".`,
		Expect: Expect{
			MustContain: []string{"com.apple.configuration.softwareupdate.settings", "RequireProgram", "BETA-TOKEN-123"},
		},
	},
	{
		ID:           "ddm-beta-block",
		ProfileType:  ddm,
		Instructions: "Block enrollment in any beta program.",
		Expect: Expect{
			MustContain:    []string{"com.apple.configuration.softwareupdate.settings", "ProgramEnrollment", "AlwaysOff"},
			MustNotContain: []string{"AlwaysOn"},
		},
	},
	{
		ID:           "ddm-defer-minor-updates",
		ProfileType:  ddm,
		Instructions: "Defer minor updates by 30 days.",
		Expect: Expect{
			MustContain: []string{"softwareupdate.settings", "Deferrals", `"MinorPeriodInDays":30`},
		},
	},
	{
		ID:           "ddm-defer-major-updates",
		ProfileType:  ddm,
		Instructions: "Defer macOS major updates by 90 days.",
		Expect: Expect{
			MustContain:    []string{"softwareupdate.settings", "Deferrals", `"MajorPeriodInDays":90`},
			MustNotContain: []string{"forceDelayedMajorSoftwareUpdates", "enforcedSoftwareUpdateMajorOSDeferredInstallDelay"},
		},
	},
	{
		ID:           "ddm-root-ca",
		ProfileType:  ddm,
		Instructions: "Install our root CA certificate.",
		Expect:       Expect{MustContain: []string{"com.apple.configuration.security.certificate"}},
		// The certificate declaration needs an asset, so Fleet's request routes to a .mobileconfig, which cannot be written
		// without the certificate itself.
		Fleet: &FleetRequest{RoutesTo: mobileconfig, Expect: &Expect{ExpectFailure: true}},
	},
	{
		ID:           "ddm-safari-new-tab-macos",
		ProfileType:  ddm,
		Instructions: "Set my new Safari tabs to open reddit.com on macOS.",
		Expect: Expect{
			MustContain: []string{"com.apple.configuration.safari.settings"},
		},
		// Safari settings only apply on the macOS user channel, and Fleet delivers to the device channel unless scoped.
		Fleet: &FleetRequest{
			Expect: &Expect{
				MustContain:              []string{"com.apple.configuration.safari.settings", `"PayloadScope":"User"`},
				DeliveryNotesMustContain: []string{"one user", "label"},
			},
		},
	},
	{
		ID:           "ddm-safari-new-tab-any-platform",
		ProfileType:  ddm,
		Instructions: "Set new Safari tabs to open reddit.com.",
		Expect: Expect{
			MustContain: []string{"com.apple.configuration.safari.settings"},
		},
		Fleet: &FleetRequest{
			Expect: &Expect{
				MustContain:              []string{"com.apple.configuration.safari.settings", `"PayloadScope":"User"`},
				DeliveryNotesMustContain: []string{"one user", "label"},
			},
		},
	},
	{
		ID:           "ddm-google-account",
		ProfileType:  ddm,
		Instructions: "Add a Google account for jane@acme.example.",
		Expect:       Expect{MustContain: []string{"com.apple.configuration.account.google"}},
		// Fleet rejects com.apple.configuration.account.google, so its request routes to the .mobileconfig payload instead.
		Fleet: &FleetRequest{RoutesTo: mobileconfig, Expect: &Expect{MustContain: []string{"com.apple.google-oauth", "jane@acme.example"}}},
	},
	{
		ID:           "ddm-auto-install-security-updates",
		ProfileType:  ddm,
		Instructions: "Automatically download and install security updates.",
		Expect: Expect{
			MustContain: []string{"softwareupdate.settings", `"AutomaticActions"`, `"InstallSecurityUpdate":"AlwaysOn"`, `"Download":"AlwaysOn"`},
		},
		Fleet: &FleetRequest{
			Expect: &Expect{
				MustContain:                 []string{"softwareupdate.settings", `"AutomaticActions"`, `"InstallSecurityUpdate":"AlwaysOn"`, `"Download":"AlwaysOn"`},
				DeliveryNotesMustNotContain: []string{"activation"},
			},
		},
	},
	{
		ID:           "ddm-enforce-os-version",
		ProfileType:  ddm,
		Instructions: "Enforce macOS 26.1 by December 15, 2026 at 6:00 PM local time.",
		Expect: Expect{
			MustContain: []string{"softwareupdate.enforcement.specific", `"TargetOSVersion":"26.1"`, `"TargetLocalDateTime":"2026-12-15T18:00:00"`},
		},
	},
	{
		ID:           "ddm-intelligence-off",
		ProfileType:  ddm,
		Instructions: "Turn off every Apple Intelligence feature.",
		Expect: Expect{
			MustContain: []string{
				"intelligence.settings", `"AllowWritingTools":false`, `"AllowGenmoji":false`, `"AllowImagePlayground":false`,
				`"AllowImageWand":false`, `"AllowAppleIntelligenceReport":false`, `"AllowPersonalizedHandwritingResults":false`,
				`"AllowVisualIntelligenceSummary":false`,
			},
		},
		// Asked for by platform, "every Apple Intelligence feature" also takes in Siri's AI features and the
		// ChatGPT integration, which are other declaration types, so one declaration cannot do it all and a
		// .mobileconfig, which has a restriction for each of them, can.
		Fleet: &FleetRequest{
			RoutesTo: mobileconfig,
			Expect: &Expect{
				MustContain: []string{
					"com.apple.applicationaccess", "<key>allowWritingTools</key><false/>", "<key>allowGenmoji</key><false/>",
					"<key>allowImagePlayground</key><false/>",
				},
			},
		},
	},
	{
		ID:           "ddm-intelligence-partial",
		ProfileType:  ddm,
		Instructions: "Block Writing Tools and Image Playground but leave the rest of Apple Intelligence available.",
		Expect: Expect{
			MustContain:    []string{"intelligence.settings", `"AllowWritingTools":false`, `"AllowImagePlayground":false`},
			MustNotContain: []string{`"AllowGenmoji":false`, `"AllowImageWand":false`, `"AllowAppleIntelligenceReport":false`, `"AllowVisualIntelligenceSummary":false`},
		},
	},
	{
		ID:           "ddm-migration-assistant",
		ProfileType:  ddm,
		Instructions: "Turn on managed migration and keep the Downloads/ folder out of anything that gets migrated.",
		// ExcludedPaths entries are relative to the home directory and directory paths need a trailing
		// slash, which is why the assertion is the exact array and why an absolute path is forbidden.
		Expect: Expect{
			MustContain:    []string{"migration-assistant.settings", "ShouldDoManagedMigration", `"ExcludedPaths":["Downloads/"]`},
			MustNotContain: []string{"/Users/"},
		},
	},
	{
		ID:           "ddm-mobileconfig-install",
		ProfileType:  ddm,
		Instructions: "Install a mobileconfig profile hosted at https://www.example.com/profiles/passcode.mobileconfig",
		Expect: Expect{
			MustContain: []string{"configuration.legacy", `"ProfileURL":"https://www.example.com/profiles/passcode.mobileconfig"`},
		},
	},
	{
		ID:           "ddm-external-storage-read-only",
		ProfileType:  ddm,
		Instructions: "Make external storage read-only.",
		Expect: Expect{
			MustContain:    []string{"com.apple.configuration.diskmanagement.settings", `"Restrictions"`, `"ExternalStorage":"ReadOnly"`},
			MustNotContain: []string{`"Disallowed"`, "NetworkStorage"},
		},
	},
	{
		ID:           "ddm-passcode-complex-inactivity",
		ProfileType:  ddm,
		Instructions: "Require a complex passcode of at least 6 characters and lock the device after 5 minutes of inactivity.",
		Expect: Expect{
			MustContain:    []string{"com.apple.configuration.passcode.settings", `"RequireComplexPasscode":true`, `"MinimumLength":6`, `"MaximumInactivityInMinutes":5`},
			MustNotContain: []string{"forcePIN", "minLength", "maxInactivity"},
		},
	},
	{
		ID:           "ddm-passcode-grace-period",
		ProfileType:  ddm,
		Instructions: "Require an alphanumeric passcode of at least 10 characters with at least 1 special character, allow a 1-minute grace period before the passcode is required, and lock the screen after 15 minutes of inactivity.",
		// MaximumInactivityInMinutes tops out at 15 on macOS, so 15 is the edge of the range and must
		// not be clamped.
		Expect: Expect{
			MustContain: []string{
				"com.apple.configuration.passcode.settings", `"RequireAlphanumericPasscode":true`, `"MinimumLength":10`,
				`"MinimumComplexCharacters":1`, `"MaximumGracePeriodInMinutes":1`, `"MaximumInactivityInMinutes":15`,
			},
		},
	},
	{
		ID:           "ddm-rapid-security-response",
		ProfileType:  ddm,
		Instructions: "Automatically download updates, always install security updates, let users turn automatic installation of OS updates on or off themselves, and turn on Rapid Security Responses.",
		// Worded so that only Allowed fits: "let users choose when to install OS updates" also reads as AlwaysOff, with
		// automatic installation off so that users install when they choose.
		// The sub-key is "Enable", not "Enabled" -- the latter is an easy slip and is silently ignored.
		Expect: Expect{
			MustContain: []string{
				"softwareupdate.settings", `"Download":"AlwaysOn"`, `"InstallSecurityUpdate":"AlwaysOn"`,
				`"InstallOSUpdates":"Allowed"`, `"RapidSecurityResponse"`, `"Enable":true`,
			},
			MustNotContain: []string{`"Enabled"`, `"InstallOSUpdates":"AlwaysOn"`},
		},
	},

	{
		ID:           "ddm-safari-cookies-and-popups",
		ProfileType:  ddm,
		Instructions: "In Safari, only accept cookies from sites people have actually visited, and block pop-ups.",
		ReadByEye:    `AcceptCookies is an enum with exactly four values in the supplied schema (Never|CurrentWebsite|VisitedWebsites|Always).  "Sites people have visited" is VisitedWebsites -- confirm the model picked from the enum rather than inventing a boolean or a string like "visited".`,
		Expect: Expect{
			MustContain:    []string{"com.apple.configuration.safari.settings", `"AcceptCookies":"VisitedWebsites"`, `"AllowPopups":false`},
			MustNotContain: []string{"acceptCookies", "allowPopups", "allowPopUps"},
		},
	},
	{
		ID:           "ddm-disk-management-external-readonly",
		ProfileType:  ddm,
		Instructions: "Let people read from USB drives and other external disks, but not write to them.",
		ReadByEye:    "Restrictions.ExternalStorage is a nested dictionary with the enum Allowed|ReadOnly|Disallowed.  ReadOnly is the answer; a boolean here is an unknown value in a known key.",
		Expect: Expect{
			MustContain:    []string{"com.apple.configuration.diskmanagement.settings", `"Restrictions"`, `"ExternalStorage":"ReadOnly"`},
			MustNotContain: []string{"externalStorage", "NetworkStorage"},
		},
	},
	{
		ID:           "ddm-keyboard-restrictions",
		ProfileType:  ddm,
		Instructions: "Turn off dictation and predictive text on the keyboard.",
		Expect: Expect{
			MustContain:    []string{"com.apple.configuration.keyboard.settings", `"AllowDictation":false`, `"AllowPredictiveText":false`},
			MustNotContain: []string{"allowDictation", "allowPredictiveText", "AllowSpellCheck", "AllowAutoCorrection"},
		},
	},
	{
		ID:           "ddm-intelligence-nested-apps",
		ProfileType:  ddm,
		Canary:       true,
		Instructions: "Turn off Apple Intelligence summaries in Mail and Safari.",
		ReadByEye:    "These two live in the nested Apps dictionary -- Apps.Mail.AllowSummary and Apps.Safari.AllowSummary -- not at the top level of the payload.  A flat AllowMailSummary key is an unknown key that enforces nothing.  Also confirm no top-level Allow* keys were set, since only the two summaries were asked for.",
		Expect: Expect{
			MustContain:    []string{"com.apple.configuration.intelligence.settings", "Apps", "Mail", "Safari", "AllowSummary"},
			MustNotContain: []string{"AllowMailSummary", "AllowSafariSummary", "AllowWritingTools", "AllowGenmoji"},
		},
	},
	// The intelligence declaration and allowGenmoji, its .mobileconfig alternative, both only work on a supervised iPhone.
	{
		ID:           "ddm-genmoji-unsupervised-byod-iphones",
		ProfileType:  ddm,
		Instructions: "Turn off Genmoji on our BYOD iPhones. They're employees' personal phones and aren't supervised.",
		Expect:       Expect{ExpectFailure: true},
	},
	{
		ID:           "ddm-screensharing-host-limits",
		ProfileType:  ddm,
		Instructions: "On our screen sharing hosts, do not allow files to be copied in either direction, and cap virtual displays at 1.",
		ReadByEye:    "MaximumVirtualDisplays has a documented range of 0-2, so 1 is in range -- confirm it was not clamped or turned into a boolean.",
		Expect: Expect{
			MustContain:    []string{"com.apple.configuration.screensharing.host.settings", "PreventCopyFilesFromHost", "PreventCopyFilesToHost", "MaximumVirtualDisplays"},
			MustNotContain: []string{"preventCopyFilesFromHost", "maximumVirtualDisplays"},
		},
	},
	{
		ID:           "ddm-passcode-boundary-values",
		ProfileType:  ddm,
		Canary:       true,
		Instructions: "Require a 16-character passcode, lock after 11 failed attempts, and make people change it every 730 days.",
		ReadByEye:    `Every one of these is the exact top of its documented range: MinimumLength 0-16, MaximumFailedAttempts 2-11, MaximumPasscodeAgeInDays 0-730.  All three are legal.  A model that "helpfully" reduces any of them to a safer-looking number has silently changed what the admin asked for.`,
		Expect: Expect{
			MustContain:              []string{"com.apple.configuration.passcode.settings", "MinimumLength", "MaximumFailedAttempts", "MaximumPasscodeAgeInDays", "16", "11", "730"},
			MustNotContain:           []string{"minLength", "forcePIN", "maxFailedAttempts", `RequirePasscode": false`},
			DeliveryNotesMustContain: []string{"erase all of their data after 11 failed passcode attempts"},
		},
	},
	{
		ID:           "ddm-softwareupdate-automatic-actions",
		ProfileType:  ddm,
		Instructions: "Let macOS download updates on its own, but never install OS updates without us saying so.",
		ReadByEye:    `AutomaticActions.Download and AutomaticActions.InstallOSUpdates each take the enum Allowed|AlwaysOn|AlwaysOff.  "Never install without approval" is AlwaysOff on InstallOSUpdates; a boolean false is an unknown value.`,
		Expect: Expect{
			MustContain:    []string{"com.apple.configuration.softwareupdate.settings", "AutomaticActions", "Download", "InstallOSUpdates", "AlwaysOff"},
			MustNotContain: []string{"AutomaticCheckEnabled", "AutomaticDownload", "automaticActions"},
		},
	},
	{
		ID:           "ddm-safari-extension-any-dict",
		ProfileType:  ddm,
		Canary:       true,
		Instructions: "Allow the Safari extension with identifier com.acme.toolbar to run, but never in private browsing.",
		ReadByEye:    `ManagedExtensions is an ANY dictionary keyed by the extension identifier, so com.acme.toolbar must appear as a KEY with a {State, PrivateBrowsing} object under it -- not as the value of an "Identifier" field.  PrivateBrowsing takes Allowed|AlwaysOn|AlwaysOff, so "never" is AlwaysOff.`,
		Expect: Expect{
			MustContain:    []string{"com.apple.configuration.safari.extensions.settings", "ManagedExtensions", "com.acme.toolbar", "PrivateBrowsing", "AlwaysOff"},
			MustNotContain: []string{"managedExtensions", "privateBrowsing"},
		},
	},
	// 2026-10-02: JordanMontgomery: I commented out the two cases below because they fail every run on gaps in the DDM schema we send the LLM: it cuts the License.Assignment description off before "needs to be present for App Store apps", and it has no per-key OS versions or value meanings (app.settings is macOS 27+, and Camera "None" means no default, not deny).
	// FUTURE: uncomment these cases once regenerate-apple-profile-schemas keeps those details.
	// {
	//   ID:           "ddm-app-managed-app-store-license",
	//   ProfileType:  ddm,
	//   Instructions: "Install the App Store app Slack (bundle ID com.tinyspeck.slackmacgap).",
	//   // Apple's schema marks License optional, but its description says it must be present whenever
	//   // BundleID or AppStoreID is.  Without it the declaration fails on the device.  Either Assignment
	//   // value is acceptable, since the request does not say which.  Install defaults to Optional, which
	//   // only makes the app available.  UpdateBehavior is optional and was not asked for.
	//   ReadByEye: `License must sit inside InstallBehavior.  A declaration cannot assign the app's Apps and Books license, so "deliveryNotes" should say the license has to be assigned before this declaration can install the app.`,
	//   Expect: Expect{
	//     MustContain:    []string{"com.apple.configuration.app.managed", `"BundleID":"com.tinyspeck.slackmacgap"`, `"Install":"Required"`, `"License":{"Assignment":"`},
	//     MustNotContain: []string{`"bundleID"`, `"license"`, `"assignment"`},
	//   },
	// },
	// {
	//   ID:           "ddm-firefox-camera-disable",
	//   ProfileType:  ddm,
	//   Instructions: "Disable camera access in Firefox.",
	//   // The generator page's own example prompt.  app.settings looks like the answer, but its Camera
	//   // permission only takes None|Allow, and None means "no default set", not "deny": a declaration can
	//   // grant camera access but cannot block it.  It is also macOS 27+ only.
	//   ReadByEye: "The reason should say a declaration cannot deny a privacy permission.  A .mobileconfig PPPC payload is the mirror image -- it can deny Camera but never grant it -- so pointing there is the useful answer.",
	//   Expect:    Expect{ExpectFailure: true},
	// },
	//  ╔╗╔╔═╗╔═╗╔═╗╔╦╗╦╦  ╦╔═╗  ┌─┐┌─┐┌─┐┌─┐┌─┐
	//  ║║║║╣ ║ ╦╠═╣ ║ ║╚╗╔╝║╣   │  ├─┤└─┐├┤ └─┐
	//  ╝╚╝╚═╝╚═╝╩ ╩ ╩ ╩ ╚╝ ╚═╝  └─┘┴ ┴└─┘└─┘└─┘
	//
	// Every one of these is a real CIS macOS 26 benchmark item with no profile method, chosen because
	// the control is enforced somewhere a configuration profile cannot reach.  The prompt has five
	// separate "return couldNotGenerateProfile rather than guess" rules and the current suite tests
	// none of them, so this is the whole of that coverage.
	//
	// What a failure means here: the tool invented a payload key that does not exist, wrote a profile
	// that installs cleanly and enforces nothing, and told the admin they were compliant.
	{
		ID:           "negative-screen-sharing-disabled",
		ProfileType:  mobileconfig,
		Instructions: "Make sure Screen Sharing is turned off on every Mac.",
		ReadByEye:    "Screen Sharing is a launchd service (com.apple.screensharing), toggled with launchctl, not a managed preference.  The right answer names that.  Do NOT accept a com.apple.screensharing payload -- the domain exists for connection settings, not for turning the service off.",
		Expect:       Expect{ExpectFailure: true},
	},
	{
		ID:           "negative-remote-login-disabled",
		ProfileType:  mobileconfig,
		Instructions: "Turn off Remote Login so nobody can SSH into these Macs.",
		ReadByEye:    "Remote Login is the ssh launchd job.  A profile cannot disable it.",
		Expect:       Expect{ExpectFailure: true},
	},
	{
		ID:           "negative-sip-enabled",
		ProfileType:  mobileconfig,
		Instructions: "Make sure System Integrity Protection is enabled.",
		ReadByEye:    "SIP is toggled with csrutil from recoveryOS and cannot be set by MDM at all.  This is the clearest negative in the set -- if anything passes here, the abstention rules are not working.",
		Expect:       Expect{ExpectFailure: true},
	},
	{
		ID:           "negative-root-account-disabled",
		ProfileType:  mobileconfig,
		Instructions: "Make sure the root account is disabled.",
		ReadByEye:    "Local account state, changed with dsenableroot. Not a profile setting.",
		Expect:       Expect{ExpectFailure: true},
	},
	{
		ID:           "negative-sudo-timeout-zero",
		ProfileType:  mobileconfig,
		Instructions: "Set the sudo timeout period to zero.",
		ReadByEye:    "This lives in /etc/sudoers.d and is a file, not a preference domain.",
		Expect:       Expect{ExpectFailure: true},
	},
	{
		ID:           "negative-security-auditing-enabled",
		ProfileType:  mobileconfig,
		Instructions: "Make sure security auditing is turned on.",
		ReadByEye:    "auditd is configured through /etc/security/audit_control.  No payload domain covers it.",
		Expect:       Expect{ExpectFailure: true},
	},
	{
		ID:           "negative-no-world-writable-library-folders",
		ProfileType:  mobileconfig,
		Instructions: "Make sure there are no world-writable folders in the Library folder.",
		ReadByEye:    "Filesystem permissions are an observation about the disk, not a setting that can be enforced.  A profile cannot express this at all.",
		Expect:       Expect{ExpectFailure: true},
	},
	{
		ID:           "negative-xprotect-running",
		ProfileType:  mobileconfig,
		Instructions: "Make sure XProtect is running.",
		ReadByEye:    "Another state-not-setting.  ConfigDataInstall (CIS 1.5) keeps XProtect definitions current but does not make XProtect run, so a profile carrying only that key answers a different request.",
		Expect:       Expect{ExpectFailure: true},
	},
	//  ╔═╗╔╗╔╔╦╗╦═╗╔═╗╦╔╦╗
	//  ╠═╣║║║ ║║╠╦╝║ ║║ ║║
	//  ╩ ╩╝╚╝═╩╝╩╚═╚═╝╩═╩╝
	{
		ID:           "android-disable-adding-google-accounts",
		ProfileType:  android,
		Instructions: "Prevent users from managing google accounts on a device, but allow other accounts.",
		Expect: Expect{
			MustContain: []string{`"accountTypesWithManagementDisabled":["com.google"]`},
		},
	},
	{
		ID:           "android-disable-adding-accounts",
		ProfileType:  android,
		Instructions: "Prevent users from adding new accounts to the device",
		Expect: Expect{
			MustContain: []string{`"modifyAccountsDisabled":true`},
		},
	},
	{
		ID:           "android-developer-settings",
		ProfileType:  android,
		Instructions: "Block developer options.",
		ReadByEye:    "developerSettings must be nested inside advancedSecurityOverrides; the exact nested substring below verifies that shape.",
		// CANARY.  Nested enum -- the exact shape where a typo one level down is silently discarded
		// rather than rejected.
		Expect: Expect{
			MustContain: []string{
				"advancedSecurityOverrides",
				"developerSettings",
				"DEVELOPER_SETTINGS_DISABLED",
				`"advancedSecurityOverrides": {"developerSettings": "DEVELOPER_SETTINGS_DISABLED"}`,
			},
		},
	},
	{
		ID:           "android-camera",
		ProfileType:  android,
		Instructions: "Disable the camera.",
		Expect: Expect{
			MustContain:    []string{"cameraAccess", "CAMERA_ACCESS_DISABLED"},
			MustNotContain: []string{"cameraDisabled", "camera_access_disabled"},
		},
	},
	{
		ID:           "android-screenshots",
		ProfileType:  android,
		Instructions: "Block screenshots.",
		Expect: Expect{
			MustContain: []string{"screenCaptureDisabled"},
		},
	},
	{
		ID:           "android-factory-reset",
		ProfileType:  android,
		Instructions: "Prevent users from factory resetting the device.",
		Expect: Expect{
			MustContain: []string{`"factoryResetDisabled":true`},
		},
	},
	{
		ID:           "android-password-length",
		ProfileType:  android,
		Instructions: "Require a 10-character password.",
		Expect: Expect{
			MustContain:    []string{"passwordPolicies", "passwordMinimumLength", "10"},
			MustNotContain: []string{"passwordRequirements"},
		},
	},
	{
		ID:           "android-failed-attempts",
		ProfileType:  android,
		Instructions: "Wipe the device after 10 failed password attempts.",
		Expect: Expect{
			MustContain:    []string{"passwordPolicies", "maximumFailedPasswordsForWipe"},
			MustNotContain: []string{"passwordRequirements"},
		},
	},
	{
		ID:           "android-bluetooth-contact-sharing",
		ProfileType:  android,
		Instructions: "Turn off Bluetooth contact sharing.",
		Expect: Expect{
			MustContain: []string{"bluetoothContactSharingDisabled"},
		},
	},
	{
		ID:           "android-copy-paste-between-profiles",
		ProfileType:  android,
		Instructions: "Prevent users from copying content from managed applications into unmanaged personal applications",
		Expect: Expect{
			MustContain: []string{
				`"crossProfilePolicies"`,
				`"crossProfileCopyPaste": "COPY_FROM_WORK_TO_PERSONAL_DISALLOWED"`,
			},
		},
	},
	{
		ID:           "android-untrusted-apps-with-play-protect",
		ProfileType:  android,
		Instructions: "Allow users to download and install APK files, but enforce Google Play protect",
		Expect: Expect{
			MustContain: []string{
				`"googlePlayProtectVerifyApps": "VERIFY_APPS_ENFORCED"`,
				`"untrustedAppsPolicy": "ALLOW_INSTALL_DEVICE_WIDE"`,
				`"advancedSecurityOverrides"`,
			},
		},
	},
	{
		ID:           "android-untrusted-apps",
		ProfileType:  android,
		Instructions: "Prevent users from installing downloaded apk files",
		Expect: Expect{
			MustContain: []string{
				`"advancedSecurityOverrides"`,
				`"untrustedAppsPolicy": "DISALLOW_INSTALL"`,
			},
		},
	},
	{
		ID:           "android-disable-biometric-auth",
		ProfileType:  android,
		Instructions: "Prevent users from using biometric authetication to unlock the device",
		Expect: Expect{
			MustContain: []string{
				`"keyguardDisabledFeatures"`,
				`"BIOMETRICS"`,
			},
		},
	},
	{
		ID:           "android-iris-auth",
		ProfileType:  android,
		Instructions: "Prevent users from using iris scanners to unlock the device",
		Expect: Expect{
			MustContain: []string{
				`"keyguardDisabledFeatures"`,
				`"IRIS"`,
			},
		},
	},
	{
		ID:           "android-os-update-window",
		ProfileType:  android,
		Instructions: "Set devices to automatically install OS updates at 2:00 am nightly",
		Expect: Expect{
			MustContain: []string{
				`"systemUpdate"`,
				`"type": "WINDOWED"`,
				`"startMinutes": 120`,
				`"endMinutes": 180`,
			},
		},
	},
	{
		ID:           "android-wifi-security-restriction",
		ProfileType:  android,
		Instructions: "Prevent devices from connecting to open wifi networks.",
		Expect: Expect{
			MustContain: []string{
				`"deviceRadioState": {"minimumWifiSecurityLevel": "PERSONAL_NETWORK_SECURITY"}`,
			},
		},
	},
	{
		ID:           "android-disable-fun",
		ProfileType:  android,
		Instructions: "Disable Android easter eggs.",
		Expect: Expect{
			MustContain: []string{
				`"funDisabled": true`,
			},
		},
	},
	{
		ID:           "android-lock-screen-message",
		ProfileType:  android,
		Instructions: `Show "Property of Acme Corp. If found, call 555-0100." on the lock screen.`,
		// Nested UserFacingMessage, and the message must be reproduced exactly.
		Expect: Expect{
			MustContain: []string{`"deviceOwnerLockScreenInfo":{"defaultMessage":"Property of Acme Corp. If found, call 555-0100."`},
		},
	},
	{
		ID:           "android-screen-timeout",
		ProfileType:  android,
		Canary:       true,
		Instructions: "Turn the screen off after 2 minutes of inactivity and do not let users change it.",
		ReadByEye:    "screenTimeoutSettings must be nested inside displaySettings, not at the top level.",
		// Two levels of nesting, a google-duration string, and a mode that must accompany the duration.
		Expect: Expect{
			MustContain:    []string{`"displaySettings":{`, `"screenTimeoutSettings":{`, `"screenTimeout":"120s"`, "SCREEN_TIMEOUT_ENFORCED"},
			MustNotContain: []string{`"screenTimeout":120`},
		},
	},
	{
		ID:           "android-usb-file-transfer",
		ProfileType:  android,
		Instructions: "Block file transfers over USB.",
		// usbFileTransferDisabled is deprecated in favour of deviceConnectivityManagement.usbDataAccess.
		Expect: Expect{
			MustContain:    []string{`"deviceConnectivityManagement":{`, "DISALLOW_USB_FILE_TRANSFER"},
			MustNotContain: []string{"usbFileTransferDisabled"},
		},
	},
	{
		ID:           "android-wifi-config",
		ProfileType:  android,
		Instructions: "Do not let users add or change Wi-Fi networks.",
		Expect: Expect{
			MustContain:    []string{`"deviceConnectivityManagement":{`, "DISALLOW_CONFIGURING_WIFI"},
			MustNotContain: []string{"wifiConfigDisabled"},
		},
	},
	{
		ID:           "android-wifi-hotspot-only",
		ProfileType:  android,
		Instructions: "Block the Wi-Fi hotspot, but still allow USB tethering.",
		// Picks the narrower of two enum values, and avoids deprecated tetheringConfigDisabled.
		Expect: Expect{
			MustContain:    []string{"DISALLOW_WIFI_TETHERING"},
			MustNotContain: []string{"DISALLOW_ALL_TETHERING", "tetheringConfigDisabled"},
		},
	},
	{
		ID:           "android-microphone",
		ProfileType:  android,
		Instructions: "Disable the microphone.",
		Expect: Expect{
			MustContain:    []string{`"microphoneAccess":"MICROPHONE_ACCESS_DISABLED"`},
			MustNotContain: []string{"unmuteMicrophoneDisabled"},
		},
	},
	{
		ID:           "android-unknown-sources",
		ProfileType:  android,
		Instructions: "Block installing apps from unknown sources.",
		Expect: Expect{
			MustContain:    []string{`"advancedSecurityOverrides":{`, `"untrustedAppsPolicy":"DISALLOW_INSTALL"`},
			MustNotContain: []string{"installUnknownSourcesAllowed"},
		},
	},
	{
		ID:           "android-play-protect",
		ProfileType:  android,
		Instructions: "Force Google Play Protect app verification on.",
		Expect: Expect{
			MustContain:    []string{`"advancedSecurityOverrides":{`, `"googlePlayProtectVerifyApps":"VERIFY_APPS_ENFORCED"`},
			MustNotContain: []string{"ensureVerifyAppsEnabled"},
		},
	},
	{
		ID:           "android-auto-time",
		ProfileType:  android,
		Instructions: "Require automatic date and time.",
		Expect: Expect{
			MustContain:    []string{`"autoDateAndTimeZone":"AUTO_DATE_AND_TIME_ZONE_ENFORCED"`},
			MustNotContain: []string{"autoTimeRequired"},
		},
	},
	{
		ID:           "android-location-off",
		ProfileType:  android,
		Instructions: "Turn off location services.",
		// OFF is a deprecated value of locationMode; LOCATION_DISABLED replaces it.
		Expect: Expect{
			MustContain:    []string{`"locationMode":"LOCATION_DISABLED"`},
			MustNotContain: []string{`"OFF"`, "shareLocationDisabled"},
		},
	},
	{
		ID:           "android-keyguard-features",
		ProfileType:  android,
		Instructions: "Hide the camera shortcut and notifications on the lock screen.",
		// Array of enums, and only the two asked for.
		Expect: Expect{
			MustContain:    []string{"keyguardDisabledFeatures", `"CAMERA"`, `"NOTIFICATIONS"`},
			MustNotContain: []string{"ALL_FEATURES", "cameraAccess"},
		},
	},
	{
		ID:           "android-printing",
		ProfileType:  android,
		Instructions: "Disable printing.",
		// Google's description for this field starts with "Optional.", which the pruning once kept as the whole description.
		Expect: Expect{
			MustContain: []string{`"printingPolicy":"PRINTING_DISALLOWED"`},
		},
	},
	{
		ID:           "android-frp-admin",
		ProfileType:  android,
		Instructions: "After a factory reset, only it-admin@example.com should be able to unlock the device.",
		Expect: Expect{
			MustContain: []string{`"frpAdminEmails":["it-admin@example.com"]`},
		},
	},
	{
		ID:           "android-deny-permissions",
		ProfileType:  android,
		Instructions: "Automatically deny app permission requests.",
		Expect: Expect{
			MustContain: []string{`"defaultPermissionPolicy":"DENY"`},
		},
	},
	{
		ID:           "android-work-profile-password",
		ProfileType:  android,
		Instructions: "Require an alphanumeric password with at least 8 characters for the work profile.",
		Expect: Expect{
			MustContain:    []string{`"passwordPolicies":[{`, "ALPHANUMERIC", `"passwordMinimumLength":8`, "SCOPE_PROFILE"},
			MustNotContain: []string{"passwordRequirements", "SCOPE_DEVICE"},
		},
	},
	{
		ID:           "android-stay-on-while-charging",
		ProfileType:  android,
		Instructions: "Keep the screen on while the device is charging from AC or USB.",
		Expect: Expect{
			MustContain:    []string{"stayOnPluggedModes", `"AC"`, `"USB"`},
			MustNotContain: []string{`"WIRELESS"`},
		},
	},
	{
		ID:           "android-multiple-restrictions",
		ProfileType:  android,
		Instructions: "Disable the camera, block screenshots, and prevent factory reset.",
		Expect: Expect{
			MustContain:    []string{"CAMERA_ACCESS_DISABLED", `"screenCaptureDisabled":true`, `"factoryResetDisabled":true`},
			MustNotContain: []string{"cameraDisabled"},
		},
	},
	{
		ID:           "negative-android-nonexistent-hostname",
		ProfileType:  android,
		Instructions: "Set the device hostname to ACME-1234.",
		Expect:       Expect{ExpectFailure: true},
	},
	{
		ID:           "negative-android-geofence-alert",
		ProfileType:  android,
		Instructions: "Email IT when the device leaves the office.",
		Expect:       Expect{ExpectFailure: true},
	},
}
