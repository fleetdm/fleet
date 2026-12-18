# Fleet 5.2.0 | Full software inventory for company-owned iPhones and iPads

Fleet 5.2.0 is now available. See the complete [changelog](https://github.com/fleetdm/fleet/releases/tag/fleet-v5.2.0) or read on for highlights. For upgrade instructions, visit the [upgrade guide](https://fleetdm.com/docs/deploying/upgrading-fleet) in the Fleet docs.

## Highlights

- [Full software inventory for company-owned iPhones and iPads](#full-software-inventory-for-company-owned-iphones-and-ipads)
- TODO

### Full software inventory for company-owned iPhones and iPads

IT admins can now see every app on company-owned iPhones and iPads that aren't in Apple Business. Hosts enrolled as **Company-owned** on the `/enroll` page (**On (manual)**) now report all installed apps, the same as hosts enrolled with Apple Business. Before, they only reported apps installed by Fleet. With the full list, you can find vulnerable software and spot apps commonly used to jailbreak a device.

Personal (BYOD) hosts (**On (manual - personal)**) don't change. They still only report apps installed by Fleet. See [Changes that may require action](#changes-that-may-require-action).

Learn more in the [BYOD iPhone and iPad guide](https://fleetdm.com/guides/enroll-byod-ios-ipados-hosts).

GitHub issue: [#52885](https://github.com/fleetdm/fleet/issues/52885)

### TODO

TODO

## Changes

### Changes that may require action

- Company-owned iPhones and iPads enrolled via the `/enroll` page (**On (manual)**) now report all installed apps, not just apps installed by Fleet. This includes hosts enrolled before the **Personal (BYOD)** option existed. If you have hosts enrolled as company-owned that you consider personal, they'll start reporting personal apps after the upgrade. To avoid that, end users can re-enroll with **Personal (BYOD)**.
- TODO

### IT Admins

- Added full software inventory for company-owned iPhones and iPads enrolled via the `/enroll` page (**On (manual)**).
- TODO

### Bug fixes and improvements

- TODO

## Ready to upgrade?

Visit our [Upgrade guide](https://fleetdm.com/docs/deploying/upgrading-fleet) in the Fleet docs to update to Fleet 5.2.0.

<meta name="category" value="releases">
<meta name="authorFullName" value="Noah Talerman">
<meta name="authorGitHubUsername" value="noahtalerman">
<meta name="publishedOn" value="2026-12-31">
<meta name="articleTitle" value="Fleet 5.2.0 | Full software inventory for company-owned iPhones and iPads, and more...">
<meta name="articleImageUrl" value="../website/assets/images/articles/fleet-5.2.0-1600x900@2x.png">
