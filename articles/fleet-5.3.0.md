# Fleet 5.3.0 | TODO

<!--
<div purpose="embedded-content">
   <iframe src="https://www.youtube.com/embed/TODO" allowfullscreen></iframe>
</div>
-->

Fleet 5.3.0 is now available. See the complete [changelog](https://github.com/fleetdm/fleet/releases/tag/fleet-v5.3.0) or read on for highlights. For upgrade instructions, visit the [upgrade guide](https://fleetdm.com/docs/deploying/upgrading-fleet) in the Fleet docs.

Fleet 5.3.0 includes changes that may require action. Please review [Changes that may require action](#changes-that-may-require-action) before you upgrade.

## Highlights

- TODO

## Changes

### Changes that may require action

- If you deployed osquery extensions that add tables now built into Fleet's agent (fleetd), such as `windows_yellowkey` or `secureboot_cert_update`, remove them from your hosts ([learn more](https://github.com/fleetdm/fleet/pull/62322)). osquery doesn't allow two tables with the same name, so if the extension loads first, fleetd skips its own table and queries keep returning the extension's results. For `nuget_packages`, that means nuget.org search results instead of installed packages. To find affected hosts, look for fleetd's "skipping fleetd table" warning:

  ```sql
  SELECT time, message, payload FROM fleetd_logs WHERE message LIKE 'skipping fleetd table%';
  ```
- TODO

### TODO

- TODO

### Bug fixes and improvements

- TODO

## Ready to upgrade?

Visit our [Upgrade guide](https://fleetdm.com/docs/deploying/upgrading-fleet) in the Fleet docs to update to Fleet 5.3.0.

<meta name="category" value="releases">
<meta name="authorFullName" value="Luke Heath">
<meta name="authorGitHubUsername" value="lukeheath">
<meta name="publishedOn" value="2027-02-08">
<meta name="articleTitle" value="Fleet 5.3.0 | TODO">
<meta name="articleImageUrl" value="../website/assets/images/articles/fleet-5.3.0-1600x900@2x.png">
