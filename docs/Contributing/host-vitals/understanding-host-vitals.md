<!-- DO NOT EDIT. This document is automatically generated. -->
# Understanding host vitals

Following is a summary of the detail queries hardcoded in Fleet used to populate the device details:

## ai_agent_session_events

- Description: Fleet Premium only. Built for each host at every refresh from the AI sessions Fleet already stored, so a session's tool calls trail the session by a refresh. Asks for the tool calls of up to 5 sessions that still need them, resuming after the calls Fleet already has, up to the session's first 10,000 by default (`osquery_ai_session_max_tool_calls`) and, when `osquery_ai_session_max_tool_calls_per_refresh` is set, at most that many new calls per session. Each session's tool calls are preceded by a constant row naming the session as requested, so Fleet can tell a session that returned no calls from one it didn't ask for. After 3 requests in a row return no calls for a session, such as when its transcript is gone from the host, Fleet stops asking until the session is active again. Requires `fleetd`

- Platforms: darwin, windows, linux, ubuntu, zorin, debian, parrot, rhel, centos, sles, kali, gentoo, amzn, pop, arch, linuxmint, void, nixos, endeavouros, manjaro, manjaro-arm, opensuse-leap, opensuse-tumbleweed, tuxedo, neon, archarm, flatcar, coreos, cachyos, omarchy, amd-ryzen-ai-developer-platform, chainguard

- Discovery query:
```sql
SELECT 1 WHERE EXISTS (SELECT 1 FROM osquery_registry WHERE active = true AND registry = 'table' AND name = 'ai_agent_session_messages') AND EXISTS (SELECT 1 FROM pragma_table_info('ai_agent_session_messages') WHERE name = 'tool_call_index')
```

- Query:
```
<dynamically generated>
```

## ai_agent_sessions

- Description: Fleet Premium only. Reads the AI coding agent sessions active in the last 7 days, by the host's clock. Sessions that are gone from the host's result are kept until 30 days after they were last active. Requires `fleetd`

- Platforms: darwin, windows, linux, ubuntu, zorin, debian, parrot, rhel, centos, sles, kali, gentoo, amzn, pop, arch, linuxmint, void, nixos, endeavouros, manjaro, manjaro-arm, opensuse-leap, opensuse-tumbleweed, tuxedo, neon, archarm, flatcar, coreos, cachyos, omarchy, amd-ryzen-ai-developer-platform, chainguard

- Discovery query:
```sql
SELECT 1 WHERE EXISTS (SELECT 1 FROM osquery_registry WHERE active = true AND registry = 'table' AND name = 'ai_agent_sessions') AND EXISTS (SELECT 1 FROM pragma_table_info('ai_agent_sessions') WHERE name = 'account_identifier')
```

- Query:
```sql
SELECT
  agent, session_id, agent_version, username, account_identifier, model, project_path, git_repository, git_branch,
  started_at, ended_at, user_messages, assistant_messages, tool_calls, input_tokens, output_tokens, cache_read_tokens,
  cache_write_tokens, transcript_path, transcript_size_bytes
FROM ai_agent_sessions
WHERE ended_at >= (SELECT unix_time FROM time) - 604800
```

## battery

- Platforms: windows, darwin

- Discovery query:
```sql
SELECT 1 FROM osquery_registry WHERE active = true AND registry = 'table' AND name = 'battery'
```

- Query:
```sql
SELECT serial_number, cycle_count, designed_capacity, max_capacity FROM battery
```

## certificates_darwin

- Platforms: darwin

- Query:
```sql
SELECT
		ca, common_name, subject, issuer,
		key_algorithm, key_strength, key_usage, signing_algorithm,
		not_valid_after, not_valid_before,
		serial, sha1, "system" as source,
		path
	FROM
		certificates
	WHERE
		path = '/Library/Keychains/System.keychain'
	UNION
	SELECT
		ca, common_name, subject, issuer,
		key_algorithm, key_strength, key_usage, signing_algorithm,
		not_valid_after, not_valid_before,
		serial, sha1, "user" as source,
		path
	FROM
		certificates
	WHERE
		path LIKE '/Users/%/Library/Keychains/login.keychain-db';
```

## certificates_windows

- Platforms: windows

- Discovery query:
```sql
SELECT 1 FROM pragma_table_info('certificates') WHERE name = 'subject2'
```

- Query:
```sql
SELECT
		ca, common_name, subject2, issuer2,
		key_algorithm, key_strength, key_usage, signing_algorithm,
		not_valid_after, not_valid_before,
		serial, sha1, username, sid,
		path
	FROM
		certificates
	WHERE
		store = 'Personal';
```

## chromeos_profile_user_info

- Platforms: chrome

- Query:
```sql
SELECT email FROM users
```

## disk_encryption_darwin

- Platforms: darwin

- Query:
```sql
SELECT 1 FROM disk_encryption WHERE filevault_status = 'on' LIMIT 1
```

## disk_encryption_linux

- Platforms: linux, ubuntu, zorin, debian, parrot, rhel, centos, sles, kali, gentoo, amzn, pop, arch, linuxmint, void, nixos, endeavouros, manjaro, manjaro-arm, opensuse-leap, opensuse-tumbleweed, tuxedo, neon, archarm, flatcar, coreos, cachyos, omarchy, amd-ryzen-ai-developer-platform, chainguard

- Query:
```sql
SELECT de.encrypted, m.path FROM disk_encryption de JOIN mounts m ON m.device_alias = de.name;
```

## disk_encryption_windows

- Platforms: windows

- Query:
```sql
WITH bl_available(ok) AS (
		SELECT 1 WHERE
			NOT EXISTS(SELECT 1 FROM windows_optional_features WHERE name = 'BitLocker')
			OR EXISTS(SELECT 1 FROM windows_optional_features WHERE name = 'BitLocker' AND state = 1)
	)
	SELECT bi.protection_status, bi.conversion_status
	FROM bl_available
	CROSS JOIN bitlocker_info bi
	WHERE bi.drive_letter = 'C:'
```

## disk_space_darwin

- Platforms: darwin

- Discovery query:
```sql
SELECT 1 FROM osquery_registry WHERE active = true AND registry = 'table' AND name = 'disk_space'
```

- Query:
```sql
SELECT
    ROUND(bytes_available * 100.0 / bytes_total, 2) AS percent_disk_space_available,
    ROUND(bytes_available * 10e-10, 2) AS gigs_disk_space_available,
    ROUND(bytes_total * 10e-10, 2) AS gigs_total_disk_space
FROM disk_space LIMIT 1;
```

## disk_space_darwin_legacy

- Platforms: darwin

- Discovery query:
```sql
SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM osquery_registry WHERE active = true AND registry = 'table' AND name = 'disk_space');
```

- Query:
```sql
SELECT (blocks_available * 100 / blocks) AS percent_disk_space_available,
		       round((blocks_available * blocks_size * 10e-10),2) AS gigs_disk_space_available,
		       round((blocks           * blocks_size * 10e-10),2) AS gigs_total_disk_space
		FROM mounts WHERE path = '/' LIMIT 1;
```

## disk_space_unix

- Platforms: linux, ubuntu, zorin, debian, parrot, rhel, centos, sles, kali, gentoo, amzn, pop, arch, linuxmint, void, nixos, endeavouros, manjaro, manjaro-arm, opensuse-leap, opensuse-tumbleweed, tuxedo, neon, archarm, flatcar, coreos, cachyos, omarchy, amd-ryzen-ai-developer-platform, chainguard

- Query:
```sql
SELECT (blocks_available * 100 / blocks) AS percent_disk_space_available,
		       round((blocks_available * blocks_size * 10e-10),2) AS gigs_disk_space_available,
		       round((blocks           * blocks_size * 10e-10),2) AS gigs_total_disk_space,
					 (SELECT round(SUM(per_device_size) * 10e-10, 2) FROM (SELECT MAX(blocks * blocks_size) AS per_device_size FROM mounts WHERE
-- exclude mounts with no space
blocks > 0
AND blocks_size > 0

-- exclude external storage
AND path NOT LIKE '/media%' AND path NOT LIKE '/mnt%'

-- exclude device drivers
AND path NOT LIKE '/dev%'

-- exclude kernel-related mounts
AND path NOT LIKE '/proc%'
AND path NOT LIKE '/sys%'

-- exclude process files
AND path NOT LIKE '/run%'
AND path NOT LIKE '/var/run%'

-- exclude boot files
AND path NOT LIKE '/boot%'

-- exclude snap packages
AND path NOT LIKE '/snap%' AND path NOT LIKE '/var/snap%'

-- exclude virtualized mounts, would double-count bare metal storage
AND path NOT LIKE '/var/lib/docker%'
AND path NOT LIKE '/var/lib/containers%'

AND type IN (
'ext4',
'ext3',
'ext2',
'xfs',
'btrfs',
'ntfs',
'vfat',
'fuseblk', --seen on NTFS and exFAT volumes mounted via FUSE
'zfs' --also valid storage
)
AND (
device LIKE '/dev/sd%'
OR device LIKE '/dev/hd%'
OR device LIKE '/dev/vd%'
OR device LIKE '/dev/nvme%'
OR device LIKE '/dev/mapper%'
OR device LIKE '/dev/md%'
OR device LIKE '/dev/dm-%'
) GROUP BY device)) AS gigs_all_disk_space
		FROM mounts WHERE path IN ('/', '/sysroot')
		ORDER BY CASE WHEN path = '/' AND type != 'overlay' THEN 0 WHEN path = '/sysroot' THEN 1 ELSE 2 END LIMIT 1;
```

## disk_space_windows

- Platforms: windows

- Query:
```sql
SELECT ROUND((sum(free_space) * 100 * 10e-10) / (sum(size) * 10e-10)) AS percent_disk_space_available,
       ROUND(sum(free_space) * 10e-10) AS gigs_disk_space_available,
       ROUND(sum(size)       * 10e-10) AS gigs_total_disk_space
FROM logical_drives WHERE file_system = 'NTFS' LIMIT 1;
```

## entra_join_user_windows

- Platforms: windows

- Query:
```sql
SELECT MAX(CASE WHEN r.name = 'UserEmail' THEN r.data END) AS user_email
FROM registry r
CROSS JOIN certificates c ON UPPER(c.sha1) = UPPER(SUBSTR(r.key, LENGTH('HKEY_LOCAL_MACHINE\SYSTEM\CurrentControlSet\Control\CloudDomainJoin\JoinInfo\') + 1))
WHERE r.key LIKE 'HKEY_LOCAL_MACHINE\SYSTEM\CurrentControlSet\Control\CloudDomainJoin\JoinInfo\%'
  AND c.issuer LIKE 'net + windows + MS-Organization-Access%'
GROUP BY r.key
ORDER BY MAX(c.not_valid_after) DESC
LIMIT 1;
```

## google_chrome_profiles

- Platforms: all

- Discovery query:
```sql
SELECT 1 FROM osquery_registry WHERE active = true AND registry = 'table' AND name = 'google_chrome_profiles'
```

- Query:
```sql
SELECT email FROM google_chrome_profiles WHERE NOT ephemeral AND email <> ''
```

## kubequery_info

- Platforms: all

- Discovery query:
```sql
SELECT 1 FROM osquery_registry WHERE active = true AND registry = 'table' AND name = 'kubernetes_info'
```

- Query:
```sql
SELECT * from kubernetes_info
```

## mdm

- Platforms: darwin

- Discovery query:
```sql
SELECT 1 FROM osquery_registry WHERE active = true AND registry = 'table' AND name = 'mdm'
```

- Query:
```sql
select enrolled, server_url, installed_from_dep, payload_identifier from mdm;
```

## mdm_config_profiles_darwin

- Platforms: darwin

- Discovery query:
```sql
SELECT 1 WHERE EXISTS (SELECT 1 FROM osquery_registry WHERE active = true AND registry = 'table' AND name = 'macos_profiles') AND NOT EXISTS (SELECT 1 FROM osquery_registry WHERE active = true AND registry = 'table' AND name = 'macos_user_profiles');
```

- Query:
```sql
SELECT display_name, identifier, install_date FROM macos_profiles WHERE type = "Configuration";
```

## mdm_config_profiles_darwin_with_user

- Platforms: darwin

- Discovery query:
```sql
SELECT 1 WHERE EXISTS (SELECT 1 FROM osquery_registry WHERE active = true AND registry = 'table' AND name = 'macos_profiles') AND EXISTS (SELECT 1 FROM osquery_registry WHERE active = true AND registry = 'table' AND name = 'macos_user_profiles')
```

- Query:
```
<dynamically generated>
```

## mdm_device_id_windows

- Platforms: windows

- Query:
```sql
SELECT name, data FROM registry WHERE path = 'HKEY_LOCAL_MACHINE\SOFTWARE\Microsoft\Provisioning\OMADM\MDMDeviceID\DeviceClientId';
```

## mdm_disk_encryption_key_file_darwin

- Platforms: darwin

- Discovery query:
```sql
SELECT 1 FROM osquery_registry WHERE active = true AND registry = 'table' AND name = 'filevault_prk'
```

- Query:
```sql
WITH
		de AS (SELECT IFNULL((SELECT 1 FROM disk_encryption WHERE filevault_status = 'on' LIMIT 1), 0) as encrypted),
		fv AS (SELECT base64_encrypted as filevault_key FROM filevault_prk)
	SELECT encrypted, filevault_key FROM de LEFT JOIN fv;
```

## mdm_disk_encryption_key_file_lines_darwin

- Platforms: darwin

- Discovery query:
```sql
SELECT 1 WHERE EXISTS (SELECT 1 FROM osquery_registry WHERE active = true AND registry = 'table' AND name = 'file_lines') AND NOT EXISTS (SELECT 1 FROM osquery_registry WHERE active = true AND registry = 'table' AND name = 'filevault_prk');
```

- Query:
```sql
WITH
		de AS (SELECT IFNULL((SELECT 1 FROM disk_encryption WHERE filevault_status = 'on' LIMIT 1), 0) as encrypted),
		fl AS (SELECT line FROM file_lines WHERE path = '/var/db/FileVaultPRK.dat')
	SELECT encrypted, hex(line) as hex_line FROM de LEFT JOIN fl;
```

## mdm_macos_software_update_id

- Platforms: darwin

- Discovery query:
```sql
SELECT 1 FROM osquery_registry WHERE active = true AND registry = 'table' AND name = 'ioreg'
```

- Query:
```sql
SELECT key, value FROM ioreg WHERE c = 'IOPlatformExpertDevice' AND key IN ('compatible', 'bridge-model', 'board-id');
```

## mdm_windows

- Platforms: windows

- Query:
```sql
WITH registry_keys AS (
						SELECT *
						FROM registry
						WHERE path LIKE 'HKEY_LOCAL_MACHINE\SOFTWARE\Microsoft\Enrollments\%%'
					),
					enrollment_info AS (
						SELECT
							MAX(CASE WHEN name = 'UPN' THEN data END) AS upn,
							MAX(CASE WHEN name = 'DiscoveryServiceFullURL' THEN data END) AS discovery_service_url,
							MAX(CASE WHEN name = 'ProviderID' THEN data END) AS provider_id,
							MAX(CASE WHEN name = 'EnrollmentState' THEN data END) AS state,
							MAX(CASE WHEN name = 'AADResourceID' THEN data END) AS aad_resource_id
						FROM registry_keys
						GROUP BY key
					),
					installation_info AS (
						SELECT data AS installation_type
						FROM registry
						WHERE path = 'HKEY_LOCAL_MACHINE\SOFTWARE\Microsoft\Windows NT\CurrentVersion\InstallationType'
						LIMIT 1
					)
					SELECT
						e.aad_resource_id,
						e.discovery_service_url,
						e.provider_id,
						i.installation_type
					FROM installation_info i
					LEFT JOIN enrollment_info e ON e.upn IS NOT NULL
			-- coalesce to 'unknown' and keep that state in the list
			-- in order to account for hosts that might not have this
			-- key, and servers
					WHERE COALESCE(e.state, '0') IN ('0', '1', '2', '3')
			-- old enrollments that aren't completely cleaned up may still be around
			-- in the registry so we want to make sure we return the one with an actual
			-- discovery URL set if there is one. LENGTH is used here to prefer those
			-- with actual URLs over empty string/null if there are multiple
					ORDER BY LENGTH(e.discovery_service_url) DESC
					LIMIT 1;
```

## munki_info

- Platforms: darwin

- Discovery query:
```sql
SELECT 1 FROM osquery_registry WHERE active = true AND registry = 'table' AND name = 'munki_info'
```

- Query:
```sql
select version, errors, warnings from munki_info;
```

## network_interface_chrome

- Platforms: chrome

- Query:
```sql
SELECT ipv4 AS address, mac FROM network_interfaces LIMIT 1
```

## network_interface_unix

- Platforms: linux, ubuntu, zorin, debian, parrot, rhel, centos, sles, kali, gentoo, amzn, pop, arch, linuxmint, void, nixos, endeavouros, manjaro, manjaro-arm, opensuse-leap, opensuse-tumbleweed, tuxedo, neon, archarm, flatcar, coreos, cachyos, omarchy, amd-ryzen-ai-developer-platform, chainguard, darwin

- Query:
```sql
SELECT
    ia.address,
    id.mac
FROM
    interface_addresses ia
    JOIN interface_details id ON id.interface = ia.interface
	-- On Unix ia.interface is the name of the interface,
	-- whereas on Windows ia.interface is the IP of the interface.
    JOIN routes r ON r.interface = ia.interface
WHERE
	-- Destination 0.0.0.0/0 or ::/0 (IPv6) is the default route on route tables.
    (r.destination = '0.0.0.0' OR r.destination = '::') AND r.netmask = 0
	-- Type of route is "gateway" for Unix, "remote" for Windows.
    AND r.type = 'gateway'
	-- We are only interested on private IPs (some devices have their Public IP as Primary IP too).
    AND (
		-- Private IPv4 addresses.
		inet_aton(ia.address) IS NOT NULL AND (
			split(ia.address, '.', 0) = '10'
			OR (split(ia.address, '.', 0) = '172' AND (CAST(split(ia.address, '.', 1) AS INTEGER) & 0xf0) = 16)
			OR (split(ia.address, '.', 0) = '192' AND split(ia.address, '.', 1) = '168')
		)
		-- Private IPv6 addresses start with 'fc' or 'fd'.
		OR (inet_aton(ia.address) IS NULL AND regex_match(lower(ia.address), '^f[cd][0-9a-f][0-9a-f]:[0-9a-f:]+', 0) IS NOT NULL)
	)
ORDER BY
    r.metric ASC,
	-- Prefer IPv4 addresses over IPv6 addresses if their route have the same metric.
	inet_aton(ia.address) IS NOT NULL DESC
LIMIT 1;
```

## network_interface_windows

- Platforms: windows

- Query:
```sql
SELECT
    ia.address,
    id.mac
FROM
    interface_addresses ia
    JOIN interface_details id ON id.interface = ia.interface
	-- On Unix ia.interface is the name of the interface,
	-- whereas on Windows ia.interface is the IP of the interface.
    JOIN routes r ON r.interface = ia.address
WHERE
	-- Destination 0.0.0.0/0 or ::/0 (IPv6) is the default route on route tables.
    (r.destination = '0.0.0.0' OR r.destination = '::') AND r.netmask = 0
	-- Type of route is "gateway" for Unix, "remote" for Windows.
    AND r.type = 'remote'
	-- We are only interested on private IPs (some devices have their Public IP as Primary IP too).
    AND (
		-- Private IPv4 addresses.
		inet_aton(ia.address) IS NOT NULL AND (
			split(ia.address, '.', 0) = '10'
			OR (split(ia.address, '.', 0) = '172' AND (CAST(split(ia.address, '.', 1) AS INTEGER) & 0xf0) = 16)
			OR (split(ia.address, '.', 0) = '192' AND split(ia.address, '.', 1) = '168')
		)
		-- Private IPv6 addresses start with 'fc' or 'fd'.
		OR (inet_aton(ia.address) IS NULL AND regex_match(lower(ia.address), '^f[cd][0-9a-f][0-9a-f]:[0-9a-f:]+', 0) IS NOT NULL)
	)
ORDER BY
    r.metric ASC,
	-- Prefer IPv4 addresses over IPv6 addresses if their route have the same metric.
	inet_aton(ia.address) IS NOT NULL DESC
LIMIT 1;
```

## orbit_info

- Platforms: linux, ubuntu, zorin, debian, parrot, rhel, centos, sles, kali, gentoo, amzn, pop, arch, linuxmint, void, nixos, endeavouros, manjaro, manjaro-arm, opensuse-leap, opensuse-tumbleweed, tuxedo, neon, archarm, flatcar, coreos, cachyos, omarchy, amd-ryzen-ai-developer-platform, chainguard, darwin, windows

- Discovery query:
```sql
SELECT 1 FROM osquery_registry WHERE active = true AND registry = 'table' AND name = 'orbit_info'
```

- Query:
```sql
SELECT * FROM orbit_info
```

## os_chrome

- Platforms: chrome

- Query:
```sql
SELECT
		os.name,
		os.major,
		os.minor,
		os.patch,
		os.build,
		os.arch,
		os.platform,
		os.version AS version,
		os.version AS kernel_version
	FROM
		os_version os
```

## os_unix_like

- Platforms: linux, ubuntu, zorin, debian, parrot, rhel, centos, sles, kali, gentoo, amzn, pop, arch, linuxmint, void, nixos, endeavouros, manjaro, manjaro-arm, opensuse-leap, opensuse-tumbleweed, tuxedo, neon, archarm, flatcar, coreos, cachyos, omarchy, amd-ryzen-ai-developer-platform, chainguard, darwin

- Query:
```sql
SELECT
		os.name,
		os.major,
		os.minor,
		os.patch,
		os.extra,
		os.build,
		os.arch,
		os.platform,
		os.version AS version,
		k.version AS kernel_version
	FROM
		os_version os,
		kernel_info k
```

## os_version

- Platforms: all

- Query:
```sql
SELECT * FROM os_version LIMIT 1
```

## os_version_windows

- Description: Reads the update build revision (UBR) from `os_version.revision`, which requires osquery 5.12.1 or later. Windows Server 2012 and 2012 R2 have no UBR and fall back to the `kernel_info` version.

- Platforms: windows

- Query:
```sql
WITH display_version_table AS (
			SELECT data as display_version
			FROM registry
			WHERE path = 'HKEY_LOCAL_MACHINE\\SOFTWARE\\Microsoft\\Windows NT\\CurrentVersion\\DisplayVersion'
		),
		release_id_table AS (
			SELECT data AS release_id
			FROM registry
			WHERE path = 'HKEY_LOCAL_MACHINE\\SOFTWARE\\Microsoft\\Windows NT\\CurrentVersion\\ReleaseId'
		),
		installation_type_table AS (
			SELECT data AS installation_type
			FROM registry
			WHERE path = 'HKEY_LOCAL_MACHINE\\SOFTWARE\\Microsoft\\Windows NT\\CurrentVersion\\InstallationType'
		)
		SELECT
			os.name,
			COALESCE(NULLIF(d.display_version, ''), r.release_id, '') AS display_version,
			CASE WHEN CAST(os.revision AS INTEGER) > 0 THEN os.version || '.' || os.revision ELSE k.version END AS version,
			COALESCE(it.installation_type, '') AS installation_type
		FROM
			os_version os,
			kernel_info k
		LEFT JOIN
			display_version_table d
		LEFT JOIN
			release_id_table r
		LEFT JOIN
			installation_type_table it
```

## os_windows

- Description: Reads the update build revision (UBR) from `os_version.revision`, which requires osquery 5.12.1 or later. Windows Server 2012 and 2012 R2 have no UBR and fall back to the `kernel_info` version.

- Platforms: windows

- Query:
```sql
WITH display_version_table AS (
			SELECT data as display_version
			FROM registry
			WHERE path = 'HKEY_LOCAL_MACHINE\\SOFTWARE\\Microsoft\\Windows NT\\CurrentVersion\\DisplayVersion'
		),
		release_id_table AS (
			SELECT data AS release_id
			FROM registry
			WHERE path = 'HKEY_LOCAL_MACHINE\\SOFTWARE\\Microsoft\\Windows NT\\CurrentVersion\\ReleaseId'
		),
		installation_type_table AS (
			SELECT data AS installation_type
			FROM registry
			WHERE path = 'HKEY_LOCAL_MACHINE\\SOFTWARE\\Microsoft\\Windows NT\\CurrentVersion\\InstallationType'
		)
		SELECT
			os.name,
			os.platform,
			os.arch,
			k.version as kernel_version,
			CASE WHEN CAST(os.revision AS INTEGER) > 0 THEN os.version || '.' || os.revision ELSE k.version END AS version,
			COALESCE(NULLIF(d.display_version, ''), r.release_id, '') AS display_version,
			COALESCE(it.installation_type, '') AS installation_type
		FROM
			os_version os,
			kernel_info k
		LEFT JOIN
			display_version_table d
		LEFT JOIN
			release_id_table r
		LEFT JOIN
			installation_type_table it
```

## osquery_flags

- Platforms: linux, ubuntu, zorin, debian, parrot, rhel, centos, sles, kali, gentoo, amzn, pop, arch, linuxmint, void, nixos, endeavouros, manjaro, manjaro-arm, opensuse-leap, opensuse-tumbleweed, tuxedo, neon, archarm, flatcar, coreos, cachyos, omarchy, amd-ryzen-ai-developer-platform, chainguard, darwin, windows

- Query:
```sql
select name, value from osquery_flags where name in ("distributed_interval", "config_tls_refresh", "config_refresh", "logger_tls_period")
```

## osquery_info

- Platforms: all

- Query:
```sql
select * from osquery_info limit 1
```

## scheduled_query_stats

- Platforms: linux, ubuntu, zorin, debian, parrot, rhel, centos, sles, kali, gentoo, amzn, pop, arch, linuxmint, void, nixos, endeavouros, manjaro, manjaro-arm, opensuse-leap, opensuse-tumbleweed, tuxedo, neon, archarm, flatcar, coreos, cachyos, omarchy, amd-ryzen-ai-developer-platform, chainguard, darwin, windows

- Query:
```sql
SELECT *,
				(SELECT value from osquery_flags where name = 'pack_delimiter') AS delimiter
			FROM osquery_schedule
```

## software_adobe_plugins

- Platforms: darwin, windows

- Discovery query:
```sql
SELECT 1 FROM osquery_registry WHERE active = true AND registry = 'table' AND name = 'adobe_plugins'
```

- Query:
```sql
SELECT
  name,
  version,
  '' AS bundle_identifier,
  bundle_id AS extension_id,
  '' AS extension_for,
  'adobe_plugins' AS source,
  vendor,
  '' AS last_opened_at,
  path AS installed_path
FROM adobe_plugins
```

## software_ai_tools

- Platforms: linux, ubuntu, zorin, debian, parrot, rhel, centos, sles, kali, gentoo, amzn, pop, arch, linuxmint, void, nixos, endeavouros, manjaro, manjaro-arm, opensuse-leap, opensuse-tumbleweed, tuxedo, neon, archarm, flatcar, coreos, cachyos, omarchy, amd-ryzen-ai-developer-platform, chainguard, darwin, windows

- Discovery query:
```sql
SELECT 1 FROM osquery_registry WHERE active = true AND registry = 'table' AND name = 'ai_tools'
```

- Query:
```sql
SELECT
  name,
  version,
  '' AS bundle_identifier,
  '' AS extension_id,
  '' AS extension_for,
  CASE type
    WHEN 'agents' THEN 'ai_clis'
    WHEN 'mcp_server' THEN 'mcp_servers'
    WHEN 'agent_instruction' THEN 'ai_skills'
    WHEN 'skill' THEN 'ai_skills'
    ELSE 'ai_tools'
  END AS source,
  '' AS vendor,
  '' AS last_opened_at,
  path AS installed_path,
  type AS ai_type,
  source AS ai_install_method
FROM ai_tools
WHERE type IN ('agents', 'mcp_server', 'agent_instruction', 'skill', 'apps', 'ide_plugins', 'browser_extension')
  AND NOT (type = 'agents' AND evidence NOT LIKE '%catalog%')
  AND NOT (type = 'mcp_server' AND source = 'process')
```

## software_chrome

- Platforms: chrome

- Query:
```sql
SELECT
  name AS name,
  version AS version,
  identifier AS extension_id,
  browser_type AS extension_for,
  'chrome_extensions' AS source,
  '' AS vendor,
  '' AS installed_path
FROM chrome_extensions
```

## software_deb_last_opened_at

- Description: A software override query[^1] to append last_opened_at information to Linux DEB software entries. The accuracy of this information is limited by the accuracy of the atime column in the file table, which can be affected by the system clock and mount settings like noatime and relatime.

- Platforms: linux, ubuntu, zorin, debian, parrot, rhel, centos, sles, kali, gentoo, amzn, pop, arch, linuxmint, void, nixos, endeavouros, manjaro, manjaro-arm, opensuse-leap, opensuse-tumbleweed, tuxedo, neon, archarm, flatcar, coreos, cachyos, omarchy, amd-ryzen-ai-developer-platform, chainguard

- Discovery query:
```sql
SELECT 1 FROM osquery_registry WHERE active = true AND registry = 'table' AND name = 'deb_package_files'
```

- Query:
```sql
SELECT package, MAX(atime) AS last_opened_at
		FROM deb_package_files
		CROSS JOIN file USING (path)
		WHERE type = 'regular' AND regex_match(file.mode, '[1357]', 0)
		GROUP BY package
```

## software_go_binaries

- Platforms: linux, ubuntu, zorin, debian, parrot, rhel, centos, sles, kali, gentoo, amzn, pop, arch, linuxmint, void, nixos, endeavouros, manjaro, manjaro-arm, opensuse-leap, opensuse-tumbleweed, tuxedo, neon, archarm, flatcar, coreos, cachyos, omarchy, amd-ryzen-ai-developer-platform, chainguard, darwin, windows

- Discovery query:
```sql
SELECT 1 FROM osquery_registry WHERE active = true AND registry = 'table' AND name = 'go_binaries'
```

- Query:
```sql
SELECT
  name AS name,
  version AS version,
  module_path AS extension_id,
  '' AS extension_for,
  'go_binaries' AS source,
  go_version AS release,
  '' AS vendor,
  '' AS arch,
  installed_path AS installed_path
FROM go_binaries
```

## software_jetbrains_plugins

- Platforms: linux, ubuntu, zorin, debian, parrot, rhel, centos, sles, kali, gentoo, amzn, pop, arch, linuxmint, void, nixos, endeavouros, manjaro, manjaro-arm, opensuse-leap, opensuse-tumbleweed, tuxedo, neon, archarm, flatcar, coreos, cachyos, omarchy, amd-ryzen-ai-developer-platform, chainguard, darwin, windows

- Discovery query:
```sql
SELECT 1 FROM osquery_registry WHERE active = true AND registry = 'table' AND name = 'jetbrains_plugins'
```

- Query:
```sql
WITH cached_users AS (WITH cached_groups AS (select * from groups)
 SELECT uid, uuid, username, type, groupname, shell
 FROM users LEFT JOIN cached_groups USING (gid)
 WHERE type <> 'special' AND shell NOT LIKE '%/false' AND shell NOT LIKE '%/nologin' AND shell NOT LIKE '%/shutdown' AND shell NOT LIKE '%/halt' AND username NOT LIKE '%$' AND (username NOT LIKE '\_%' ESCAPE '\' OR username = '_fleetadmin') AND NOT (username = 'sync' AND shell ='/bin/sync' AND directory <> ''))
SELECT
  name,
  version,
  '' AS bundle_identifier,
  '' AS extension_id,
  product_type AS extension_for,
  'jetbrains_plugins' AS source,
  vendor,
  '' AS last_opened_at,
  path AS installed_path
FROM cached_users CROSS JOIN jetbrains_plugins USING (uid)
```

## software_linux

- Platforms: linux, ubuntu, zorin, debian, parrot, rhel, centos, sles, kali, gentoo, amzn, pop, arch, linuxmint, void, nixos, endeavouros, manjaro, manjaro-arm, opensuse-leap, opensuse-tumbleweed, tuxedo, neon, archarm, flatcar, coreos, cachyos, omarchy, amd-ryzen-ai-developer-platform, chainguard

- Query:
```sql
WITH cached_users AS (WITH cached_groups AS (select * from groups)
 SELECT uid, uuid, username, type, groupname, shell
 FROM users LEFT JOIN cached_groups USING (gid)
 WHERE type <> 'special' AND shell NOT LIKE '%/false' AND shell NOT LIKE '%/nologin' AND shell NOT LIKE '%/shutdown' AND shell NOT LIKE '%/halt' AND username NOT LIKE '%$' AND (username NOT LIKE '\_%' ESCAPE '\' OR username = '_fleetadmin') AND NOT (username = 'sync' AND shell ='/bin/sync' AND directory <> ''))
SELECT
  name AS name,
  version AS version,
  '' AS extension_id,
  '' AS extension_for,
  'deb_packages' AS source,
  '' AS release,
  maintainer AS vendor,
  '' AS arch,
  '' AS epoch,
  '' AS installed_path
FROM deb_packages
WHERE status LIKE '% ok installed'
UNION
SELECT
  package AS name,
  version AS version,
  '' AS extension_id,
  '' AS extension_for,
  'portage_packages' AS source,
  '' AS release,
  '' AS vendor,
  '' AS arch,
  '' AS epoch,
  '' AS installed_path
FROM portage_packages
UNION
SELECT
  name AS name,
  version AS version,
  '' AS extension_id,
  '' AS extension_for,
  'rpm_packages' AS source,
  release AS release,
  vendor AS vendor,
  arch AS arch,
  epoch AS epoch,
  '' AS installed_path
FROM rpm_packages
UNION
SELECT
  name AS name,
  version AS version,
  '' AS extension_id,
  '' AS extension_for,
  'npm_packages' AS source,
  '' AS release,
  author AS vendor,
  '' AS arch,
  '' AS epoch,
  path AS installed_path
FROM npm_packages
UNION
SELECT
  name AS name,
  version AS version,
  identifier AS extension_id,
  browser_type AS extension_for,
  'chrome_extensions' AS source,
  '' AS release,
  author AS vendor,
  '' AS arch,
  '' AS epoch,
  path AS installed_path
FROM cached_users CROSS JOIN chrome_extensions USING (uid)
UNION
SELECT
  name AS name,
  version AS version,
  identifier AS extension_id,
  'firefox' AS extension_for,
  'firefox_addons' AS source,
  '' AS release,
  creator AS vendor,
  '' AS arch,
  '' AS epoch,
  path AS installed_path
FROM cached_users CROSS JOIN firefox_addons USING (uid);
```

## software_linux_fleetd_nix

- Platforms: nixos

- Discovery query:
```sql
SELECT 1 FROM osquery_registry WHERE active = true AND registry = 'table' AND name = 'fleetd_nix_packages'
```

- Query:
```sql
SELECT
  name AS name,
  version AS version,
  '' AS extension_id,
  '' AS extension_for,
  'nix_packages' AS source,
  '' AS release,
  '' AS vendor,
  '' AS arch,
  store_path AS installed_path
FROM fleetd_nix_packages
```

## software_linux_fleetd_pacman

- Platforms: linux, ubuntu, zorin, debian, parrot, rhel, centos, sles, kali, gentoo, amzn, pop, arch, linuxmint, void, nixos, endeavouros, manjaro, manjaro-arm, opensuse-leap, opensuse-tumbleweed, tuxedo, neon, archarm, flatcar, coreos, cachyos, omarchy, amd-ryzen-ai-developer-platform, chainguard

- Discovery query:
```sql
SELECT 1 FROM osquery_registry WHERE active = true AND registry = 'table' AND name = 'fleetd_pacman_packages'
```

- Query:
```sql
WITH packages AS (
  SELECT
    name,
    arch,
    packager,
    CASE WHEN instr(version, ':') > 0 THEN substr(version, instr(version, ':') + 1) ELSE version END AS version_release
  FROM fleetd_pacman_packages
)
SELECT
  name AS name,
  CASE WHEN instr(version_release, '-') > 0 THEN substr(version_release, 1, instr(version_release, '-') - 1) ELSE version_release END AS version,
  '' AS extension_id,
  '' AS extension_for,
  'pacman_packages' AS source,
  CASE WHEN instr(version_release, '-') > 0 THEN substr(version_release, instr(version_release, '-') + 1) ELSE '' END AS release,
  packager AS vendor,
  arch AS arch,
  '' AS installed_path
FROM packages
```

## software_macos

- Platforms: darwin

- Query:
```sql
WITH cached_users AS (WITH cached_groups AS (select * from groups)
 SELECT uid, uuid, username, type, groupname, shell
 FROM users LEFT JOIN cached_groups USING (gid)
 WHERE type <> 'special' AND shell NOT LIKE '%/false' AND shell NOT LIKE '%/nologin' AND shell NOT LIKE '%/shutdown' AND shell NOT LIKE '%/halt' AND username NOT LIKE '%$' AND (username NOT LIKE '\_%' ESCAPE '\' OR username = '_fleetadmin') AND NOT (username = 'sync' AND shell ='/bin/sync' AND directory <> ''))
SELECT
  COALESCE(NULLIF(display_name, ''), NULLIF(bundle_name, ''), NULLIF(NULLIF(bundle_executable, ''), 'run.sh'),
    CASE WHEN name IS NOT NULL AND lower(name) LIKE '%.app' THEN substr(name, 1, length(name) - 4) ELSE name END
  ) AS name,
  COALESCE(NULLIF(bundle_short_version, ''), bundle_version) AS version,
  bundle_identifier AS bundle_identifier,
  '' AS extension_id,
  '' AS extension_for,
  'apps' AS source,
  '' AS vendor,
  last_opened_time AS last_opened_at,
  path AS installed_path
FROM apps
WHERE path NOT LIKE '%.app/Contents/%'
UNION
SELECT
  name AS name,
  version AS version,
  '' AS bundle_identifier,
  identifier AS extension_id,
  browser_type AS extension_for,
  'chrome_extensions' AS source,
  author AS vendor,
  0 AS last_opened_at,
  path AS installed_path
FROM cached_users CROSS JOIN chrome_extensions USING (uid)
UNION
SELECT
  name AS name,
  version AS version,
  '' AS bundle_identifier,
  identifier AS extension_id,
  'firefox' AS extension_for,
  'firefox_addons' AS source,
  creator AS vendor,
  0 AS last_opened_at,
  path AS installed_path
FROM cached_users CROSS JOIN firefox_addons USING (uid)
UNION
SELECT
  name As name,
  version AS version,
  '' AS bundle_identifier,
  '' AS extension_id,
  '' AS extension_for,
  'safari_extensions' AS source,
  '' AS vendor,
  0 AS last_opened_at,
  path AS installed_path
FROM cached_users CROSS JOIN safari_extensions USING (uid)
UNION
SELECT
  name AS name,
  version AS version,
  '' AS bundle_identifier,
  '' AS extension_id,
  '' AS extension_for,
  'homebrew_packages' AS source,
  '' AS vendor,
  0 AS last_opened_at,
  path AS installed_path
FROM homebrew_packages
WHERE type = 'formula'
UNION
SELECT
  name AS name,
  version AS version,
  '' AS bundle_identifier,
  '' AS extension_id,
  '' AS extension_for,
  'npm_packages' AS source,
  author AS vendor,
  0 AS last_opened_at,
  path AS installed_path
FROM npm_packages
UNION
SELECT
  name AS name,
  version AS version,
  '' AS bundle_identifier,
  '' AS extension_id,
  '' AS extension_for,
  'homebrew_packages' AS source,
  '' AS vendor,
  0 AS last_opened_at,
  path AS installed_path
FROM homebrew_packages
WHERE type = 'cask'
AND NOT EXISTS (SELECT 1 FROM file WHERE file.path LIKE CONCAT(homebrew_packages.path, '/%/%.app%') OR file.path LIKE CONCAT(homebrew_packages.path, '/%/%/%.app%') LIMIT 1);
```

## software_macos_codesign

- Description: A software override query[^1] to append codesign information to macOS software entries. Requires `fleetd`

- Platforms: darwin

- Discovery query:
```sql
SELECT 1 FROM osquery_registry WHERE active = true AND registry = 'table' AND name = 'codesign'
```

- Query:
```sql
WITH cached_users AS (WITH cached_groups AS (select * from groups)
 SELECT uid, uuid, username, type, groupname, shell
 FROM users LEFT JOIN cached_groups USING (gid)
 WHERE type <> 'special' AND shell NOT LIKE '%/false' AND shell NOT LIKE '%/nologin' AND shell NOT LIKE '%/shutdown' AND shell NOT LIKE '%/halt' AND username NOT LIKE '%$' AND (username NOT LIKE '\_%' ESCAPE '\' OR username = '_fleetadmin') AND NOT (username = 'sync' AND shell ='/bin/sync' AND directory <> ''))
SELECT c.*
FROM apps a
JOIN codesign c ON a.path = c.path
UNION
SELECT c.*
FROM cached_users CROSS JOIN safari_extensions s USING (uid)
JOIN codesign c ON s.path = c.path
WHERE s.path != ''
```

## software_macos_executable_sha256

- Description: A software override query[^1] to append the sha256 hash of app bundle executables to macOS software entries. Requires `fleetd`

- Platforms: darwin

- Discovery query:
```sql
SELECT 1 FROM osquery_registry WHERE active = true AND registry = 'table' AND name = 'executable_hashes'
```

- Query:
```sql
SELECT eh.*
		FROM apps a
		JOIN executable_hashes eh ON a.path = eh.path
```

## software_macos_firefox

- Description: A software override query[^1] to differentiate between Firefox and Firefox ESR on macOS. Requires `fleetd`

- Platforms: darwin

- Discovery query:
```sql
SELECT 1 WHERE EXISTS (SELECT 1 FROM apps WHERE bundle_identifier = 'org.mozilla.firefox' LIMIT 1) AND EXISTS (SELECT 1 FROM osquery_registry WHERE active = true AND registry = 'table' AND name = 'parse_ini')
```

- Query:
```sql
WITH app_paths AS (
				SELECT path
				FROM apps
				WHERE bundle_identifier = 'org.mozilla.firefox'
			),
			remoting_name AS (
				SELECT value, path
				FROM parse_ini
				WHERE key = 'RemotingName'
				AND path IN (SELECT CONCAT(path, '/Contents/Resources/application.ini') FROM app_paths)
			)
			SELECT
				CASE
					WHEN remoting_name.value = 'firefox-esr' THEN 'Firefox ESR'
					ELSE 'Firefox'
				END AS name,
				COALESCE(NULLIF(apps.bundle_short_version, ''), apps.bundle_version) AS version,
				apps.bundle_identifier AS bundle_identifier,
				'' AS extension_id,
				'' AS extension_for,
				'apps' AS source,
				'' AS vendor,
				apps.last_opened_time AS last_opened_at,
				apps.path AS installed_path
			FROM apps
			LEFT JOIN remoting_name ON apps.path = REPLACE(remoting_name.path, '/Contents/Resources/application.ini', '')
			WHERE apps.bundle_identifier = 'org.mozilla.firefox'
```

## software_macos_homebrew_executable_sha256

- Description: A software override query[^1] to append the sha256 hash of Mach-O executables installed by Homebrew formulae to macOS software entries. Requires `fleetd`

- Platforms: darwin

- Discovery query:
```sql
SELECT 1 FROM pragma_table_info('executable_hashes') WHERE name = 'path_type'
```

- Query:
```sql
SELECT
		  hp.path AS keg_path,
		  hp.version AS version,
		  eh.executable_path AS executable_path,
		  eh.executable_sha256 AS executable_sha256,
		  eh.hash_state AS hash_state
		FROM homebrew_packages hp
		JOIN executable_hashes eh ON eh.path LIKE hp.path || '/' || hp.version || '/bin/%'
		WHERE hp.type = 'formula' AND +eh.path_type = 'file'
		UNION ALL
		SELECT
		  hp.path AS keg_path,
		  hp.version AS version,
		  eh.executable_path AS executable_path,
		  eh.executable_sha256 AS executable_sha256,
		  eh.hash_state AS hash_state
		FROM homebrew_packages hp
		JOIN executable_hashes eh ON eh.path LIKE hp.path || '/' || hp.version || '/sbin/%'
		WHERE hp.type = 'formula' AND +eh.path_type = 'file'
```

## software_python_packages

- Description: Prior to osquery version 5.16.0, the python_packages table did not search user directories.

- Platforms: linux, ubuntu, zorin, debian, parrot, rhel, centos, sles, kali, gentoo, amzn, pop, arch, linuxmint, void, nixos, endeavouros, manjaro, manjaro-arm, opensuse-leap, opensuse-tumbleweed, tuxedo, neon, archarm, flatcar, coreos, cachyos, omarchy, amd-ryzen-ai-developer-platform, chainguard, darwin, windows

- Discovery query:
```sql
SELECT 1 FROM (
    SELECT
    CAST(SUBSTR(version, 1, INSTR(version, '.') - 1) AS INTEGER) major,
    CAST(SUBSTR(version, INSTR(version, '.') + 1, INSTR(SUBSTR(version, INSTR(version, '.') + 1), '.') - 1) AS INTEGER) minor from osquery_info
) AS version_parts WHERE major < 5 OR (major = 5 AND minor < 16)
```

- Query:
```sql
SELECT
		  name AS name,
		  version AS version,
		  '' AS extension_id,
		  '' AS extension_for,
		  'python_packages' AS source,
		  author AS vendor,
		  path AS installed_path
		FROM python_packages
```

## software_python_packages_with_users_dir

- Description: As of osquery version 5.16.0, the python_packages table searches user directories with support from a cross join on users. See https://fleetdm.com/guides/osquery-consider-joining-against-the-users-table.

- Platforms: linux, ubuntu, zorin, debian, parrot, rhel, centos, sles, kali, gentoo, amzn, pop, arch, linuxmint, void, nixos, endeavouros, manjaro, manjaro-arm, opensuse-leap, opensuse-tumbleweed, tuxedo, neon, archarm, flatcar, coreos, cachyos, omarchy, amd-ryzen-ai-developer-platform, chainguard, darwin, windows

- Discovery query:
```sql
SELECT 1 FROM (
    SELECT
    CAST(substr(version, 1, instr(version, '.') - 1) AS INTEGER) major,
    CAST(substr(version, instr(version, '.') + 1, instr(substr(version, instr(version, '.') + 1), '.') - 1) AS INTEGER) minor from osquery_info
) AS version_parts WHERE major > 5 OR (major = 5 AND minor >= 16)
```

- Query:
```sql
WITH cached_users AS (WITH cached_groups AS (select * from groups)
 SELECT uid, uuid, username, type, groupname, shell
 FROM users LEFT JOIN cached_groups USING (gid)
 WHERE type <> 'special' AND shell NOT LIKE '%/false' AND shell NOT LIKE '%/nologin' AND shell NOT LIKE '%/shutdown' AND shell NOT LIKE '%/halt' AND username NOT LIKE '%$' AND (username NOT LIKE '\_%' ESCAPE '\' OR username = '_fleetadmin') AND NOT (username = 'sync' AND shell ='/bin/sync' AND directory <> ''))
		SELECT
		  name AS name,
		  version AS version,
		  '' AS extension_id,
		  '' AS extension_for,
		  'python_packages' AS source,
		  author AS vendor,
		  path AS installed_path
		FROM cached_users CROSS JOIN python_packages USING (uid)
```

## software_rpm_last_opened_at

- Description: A software override query[^1] to append last_opened_at information to Linux RPM software entries.  The accuracy of this information is limited by the accuracy of the atime column in the file table, which can be affected by the system clock and mount settings like noatime and relatime.

- Platforms: linux, ubuntu, zorin, debian, parrot, rhel, centos, sles, kali, gentoo, amzn, pop, arch, linuxmint, void, nixos, endeavouros, manjaro, manjaro-arm, opensuse-leap, opensuse-tumbleweed, tuxedo, neon, archarm, flatcar, coreos, cachyos, omarchy, amd-ryzen-ai-developer-platform, chainguard

- Discovery query:
```sql
SELECT 1 FROM osquery_registry WHERE active = true AND registry = 'table' AND name = 'rpm_package_files'
```

- Query:
```sql
SELECT package, MAX(atime) AS last_opened_at
		FROM (SELECT package, path FROM rpm_package_files WHERE regex_match(mode, '[1357]', 0))
		CROSS JOIN file USING (path)
		WHERE type = 'regular'
		GROUP BY package
```

## software_vscode_extensions

- Platforms: linux, ubuntu, zorin, debian, parrot, rhel, centos, sles, kali, gentoo, amzn, pop, arch, linuxmint, void, nixos, endeavouros, manjaro, manjaro-arm, opensuse-leap, opensuse-tumbleweed, tuxedo, neon, archarm, flatcar, coreos, cachyos, omarchy, amd-ryzen-ai-developer-platform, chainguard, darwin, windows

- Discovery query:
```sql
SELECT 1 FROM osquery_registry WHERE active = true AND registry = 'table' AND name = 'vscode_extensions'
```

- Query:
```sql
WITH cached_users AS (WITH cached_groups AS (select * from groups)
 SELECT uid, uuid, username, type, groupname, shell
 FROM users LEFT JOIN cached_groups USING (gid)
 WHERE type <> 'special' AND shell NOT LIKE '%/false' AND shell NOT LIKE '%/nologin' AND shell NOT LIKE '%/shutdown' AND shell NOT LIKE '%/halt' AND username NOT LIKE '%$' AND (username NOT LIKE '\_%' ESCAPE '\' OR username = '_fleetadmin') AND NOT (username = 'sync' AND shell ='/bin/sync' AND directory <> ''))
SELECT
  name,
  version,
  '' AS bundle_identifier,
  vscode_extensions.uuid AS extension_id,
  vscode_edition AS extension_for,
  'vscode_extensions' AS source,
  publisher AS vendor,
  '' AS last_opened_at,
  path AS installed_path
FROM cached_users CROSS JOIN vscode_extensions USING (uid)
```

## software_windows

- Platforms: windows

- Query:
```sql
WITH cached_users AS (WITH cached_groups AS (select * from groups)
 SELECT uid, uuid, username, type, groupname, shell
 FROM users LEFT JOIN cached_groups USING (gid)
 WHERE type <> 'special' AND shell NOT LIKE '%/false' AND shell NOT LIKE '%/nologin' AND shell NOT LIKE '%/shutdown' AND shell NOT LIKE '%/halt' AND username NOT LIKE '%$' AND (username NOT LIKE '\_%' ESCAPE '\' OR username = '_fleetadmin') AND NOT (username = 'sync' AND shell ='/bin/sync' AND directory <> ''))
SELECT
  name AS name,
  version AS version,
  '' AS extension_id,
  '' AS extension_for,
  'programs' AS source,
  publisher AS vendor,
  install_location AS installed_path,
  upgrade_code AS upgrade_code,
  package_family_name AS application_id
FROM programs
UNION
SELECT
  name AS name,
  version AS version,
  '' AS extension_id,
  '' AS extension_for,
  'ie_extensions' AS source,
  '' AS vendor,
  path AS installed_path,
  '' as upgrade_code,
  '' AS application_id
FROM ie_extensions
UNION
SELECT
  name AS name,
  version AS version,
  identifier AS extension_id,
  browser_type AS extension_for,
  'chrome_extensions' AS source,
  author AS vendor,
  path AS installed_path,
  '' as upgrade_code,
  '' AS application_id
FROM cached_users CROSS JOIN chrome_extensions USING (uid)
UNION
SELECT
  name AS name,
  version AS version,
  identifier AS extension_id,
  'firefox' AS extension_for,
  'firefox_addons' AS source,
  creator AS vendor,
  path AS installed_path,
  '' as upgrade_code,
  '' AS application_id
FROM cached_users CROSS JOIN firefox_addons USING (uid)
UNION
SELECT
  name AS name,
  version AS version,
  '' AS extension_id,
  '' AS extension_for,
  'chocolatey_packages' AS source,
  author AS vendor,
  path AS installed_path,
  '' as upgrade_code,
  '' AS application_id
FROM chocolatey_packages
```

## software_windows_acrobat_dc

- Description: Software override query used to determine whether the Adobe Acrobat Reader program name needs to include the DC postfix

- Platforms: windows

- Query:
```sql
SELECT 1 FROM registry WHERE key = 'HKEY_LOCAL_MACHINE\SOFTWARE\Adobe\Adobe Acrobat\DC'
```

## software_windows_last_opened_at

- Description: A software override query[^1] to append last_opened_at information to Windows software entries.

- Platforms: windows

- Query:
```sql
SELECT
		  MAX(last_run_time) AS last_opened_at,
		  REGEX_MATCH(accessed_files, "VOLUME[^\\]+([^,]+" || REPLACE(REPLACE(REPLACE(REPLACE(REPLACE(REPLACE(REPLACE(REPLACE(REPLACE(REPLACE(REPLACE(REPLACE(filename, '\', '\\'), '.', '\.'), '*', '\*'), '+', '\+'), '?', '\?'), '[', '\['), ']', '\]'), '{', '\{'), '}', '\}'), '(', '\('), ')', '\)'), '|', '\|') || ")", 1) AS executable_path
		FROM prefetch
		GROUP BY executable_path
```

## software_windows_program_files_scan

- Description: A software override query[^1] to detect Windows software installed to Program Files without registry entries.

- Platforms: windows

- Query:
```sql
SELECT
  path,
  filename,
  file_version,
  product_version,
  size
FROM file
WHERE (
    path LIKE 'C:\Program Files\%\%.exe'
    OR path LIKE 'C:\Program Files\%\%\%.exe'
  )
  AND path NOT LIKE 'C:\Program Files\WindowsApps\%'
  AND path NOT LIKE 'C:\Program Files\Windows Defender\%'
UNION ALL
SELECT
  f.path,
  f.filename,
  f.file_version,
  f.product_version,
  f.size
FROM registry r
CROSS JOIN file f
WHERE r.key = 'HKEY_LOCAL_MACHINE\SYSTEM\CurrentControlSet\Services\WinDefend'
  AND r.name = 'ImagePath'
  AND f.path = CASE
    WHEN substr(r.data, 1, 1) = '"' THEN substr(r.data, 2, instr(substr(r.data, 2), '"') - 1)
    ELSE r.data
  END
```

## system_info

- Platforms: all

- Query:
```sql
select * from system_info limit 1
```

## timezone_unix

- Description: Reads the target of the `/etc/localtime` symlink, which requires osquery 5.17.0 or later. Hosts where `/etc/localtime` is a copied file report no timezone.

- Platforms: linux, ubuntu, zorin, debian, parrot, rhel, centos, sles, kali, gentoo, amzn, pop, arch, linuxmint, void, nixos, endeavouros, manjaro, manjaro-arm, opensuse-leap, opensuse-tumbleweed, tuxedo, neon, archarm, flatcar, coreos, cachyos, omarchy, amd-ryzen-ai-developer-platform, chainguard, darwin

- Discovery query:
```sql
SELECT 1 FROM pragma_table_info('file') WHERE name = 'symlink_target_path'
```

- Query:
```sql
SELECT symlink_target_path FROM file WHERE path = '/etc/localtime'
```

## timezone_windows

- Description: Reads the Windows time zone name from the registry and maps it to an IANA name using the CLDR windowsZones table.

- Platforms: windows

- Query:
```sql
SELECT data FROM registry WHERE path = 'HKEY_LOCAL_MACHINE\\SYSTEM\\CurrentControlSet\\Control\\TimeZoneInformation\\TimeZoneKeyName'
```

## uptime

- Platforms: linux, ubuntu, zorin, debian, parrot, rhel, centos, sles, kali, gentoo, amzn, pop, arch, linuxmint, void, nixos, endeavouros, manjaro, manjaro-arm, opensuse-leap, opensuse-tumbleweed, tuxedo, neon, archarm, flatcar, coreos, cachyos, omarchy, amd-ryzen-ai-developer-platform, chainguard, darwin, windows, chrome

- Query:
```sql
select * from uptime limit 1
```

## users

- Platforms: linux, ubuntu, zorin, debian, parrot, rhel, centos, sles, kali, gentoo, amzn, pop, arch, linuxmint, void, nixos, endeavouros, manjaro, manjaro-arm, opensuse-leap, opensuse-tumbleweed, tuxedo, neon, archarm, flatcar, coreos, cachyos, omarchy, amd-ryzen-ai-developer-platform, chainguard, darwin, windows

- Query:
```sql
WITH cached_groups AS (select * from groups)
 SELECT uid, uuid, username, type, groupname, shell
 FROM users LEFT JOIN cached_groups USING (gid)
 WHERE type <> 'special' AND shell NOT LIKE '%/false' AND shell NOT LIKE '%/nologin' AND shell NOT LIKE '%/shutdown' AND shell NOT LIKE '%/halt' AND username NOT LIKE '%$' AND (username NOT LIKE '\_%' ESCAPE '\' OR username = '_fleetadmin') AND NOT (username = 'sync' AND shell ='/bin/sync' AND directory <> '')
```

## users_chrome

- Platforms: chrome

- Query:
```sql
SELECT uid, username, email FROM users
```

<br /><br />[^1]: Software override queries write over the default queries. They are used to populate the software inventory.
<meta name="navSection" value="Dig deeper">
<meta name="pageOrderInSection" value="1600">