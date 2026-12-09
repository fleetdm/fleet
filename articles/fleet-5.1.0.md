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

- Fleet now fails to start without a [server private key](https://fleetdm.com/docs/configuration/fleet-server-configuration#server-private-key) (`server_private_key` or `server_private_key_arn`), so it can always encrypt sensitive data in its database. If you don't have one, generate one with `openssl rand -base64 32` and add it before you upgrade. If you do, keep using it. This breaking change ships in a minor version under Fleet's [security exception](https://fleetdm.com/docs/deploying/upgrading-fleet#compatibility) to semantic versioning.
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
