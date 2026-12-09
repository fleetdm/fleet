# Fleet 5.1.0 | TODO, and more...

<!--
<div purpose="embedded-content">
   <iframe src="https://www.youtube.com/embed/TODO" allowfullscreen></iframe>
</div>
-->

Fleet 5.1.0 is now available. See the complete [changelog](https://github.com/fleetdm/fleet/releases/tag/fleet-v5.1.0) or read on for highlights. For upgrade instructions, visit the [upgrade guide](https://fleetdm.com/docs/deploying/upgrading-fleet) in the Fleet docs.

Fleet 5.1.0 includes a breaking change. Please review [Changes that may require action](#changes-that-may-require-action) before you upgrade.

## Highlights

- TODO

### TODO

TODO

## Changes

### Changes that may require action

> Fleet follows [semantic versioning](https://fleetdm.com/docs/deploying/upgrading-fleet#compatibility), so breaking changes usually only ship in major versions. Fleet makes an exception for security, and this change is one.

- Fleet now fails to start unless a [server private key](https://fleetdm.com/docs/configuration/fleet-server-configuration#server-private-key) is set with `server_private_key` (`FLEET_SERVER_PRIVATE_KEY`) or `server_private_key_arn`. The key must be at least 32 bytes long. Before, the key was optional, and only features that store sensitive data, like MDM, required it. Requiring it means Fleet can always encrypt the sensitive data it stores in its database. If you don't have a key yet, generate one with `openssl rand -base64 32`, store it somewhere safe, and add it to your server configuration before you upgrade. If you already have one, keep using it. Fleet can't decrypt data saved with a different key.
- TODO

### TODO

- TODO

### Bug fixes and improvements

- TODO

## Ready to upgrade?

Visit our [Upgrade guide](https://fleetdm.com/docs/deploying/upgrading-fleet) in the Fleet docs to update to Fleet 5.1.0.

<meta name="category" value="releases">
<meta name="authorFullName" value="Luke Heath">
<meta name="authorGitHubUsername" value="lukeheath">
<meta name="publishedOn" value="2026-12-28">
<meta name="articleTitle" value="Fleet 5.1.0 | TODO, and more...">
<meta name="articleImageUrl" value="../website/assets/images/articles/fleet-5.1.0-1600x900@2x.png">
