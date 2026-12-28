# Manage bootstrap packages with GitOps


Bootstrap packages let you install custom software during device enrollment. This guide shows you how to manage them through GitOps using Fleet's API.

> **Note:** Each fleet needs its own bootstrap package. Fleets can't share bootstrap packages.


## Prerequisites


Before you start, you'll need:

- A Fleet GitOps setup with an API-only user account
- Access to Fleet's API endpoints
- A bootstrap package ready to upload


## Upload the bootstrap package


First, upload your bootstrap package to each fleet that needs it.

You can use either:

- The Fleet UI to upload the package manually
- The [Create bootstrap package](https://fleetdm.com/docs/rest-api/rest-api#create-bootstrap-package) API endpoint to upload programmatically

Repeat this step for every fleet that needs the package.

> **Note:** If Fleet is hosted on GCP Cloud Run, requests to the Fleet server are limited to 32 MiB. To upload a larger bootstrap package, use a Google Cloud Storage (GCS) installer store and turn on [`s3_software_installers_gcs_signed_url`](https://fleetdm.com/docs/configuration/fleet-server-configuration#s-3-software-installers-gcs-signed-url). The Fleet UI and `fleetctl` then upload the package directly to GCS. From the API, use [Create staged upload](https://fleetdm.com/docs/rest-api/rest-api#create-staged-upload) first.


## Get the bootstrap package token


After uploading, retrieve the unique token for each fleet's bootstrap package.

Use the [Get bootstrap package metadata](https://fleetdm.com/docs/rest-api/rest-api#get-bootstrap-package-metadata) API endpoint. The response includes the token you'll need for the next step.


## Configure your GitOps fleet file


In each fleet's YAML configuration file, set `macos_bootstrap_package` under `controls.setup_experience` to the download URL:

```yaml
controls:
  setup_experience:
    macos_bootstrap_package: "https://your-fleet-instance.com/api/v1/fleet/bootstrap?token=your-token-here"
```

Replace `your-fleet-instance.com` with your Fleet instance domain and `your-token-here` with the token from the previous step.

The `macos_bootstrap_package` field accepts any publicly accessible URL, like an S3 bucket. The URL must be a direct link to the .pkg file and reachable without authentication.

By default, Fleet installs the bootstrap package only on hosts that enroll automatically through Apple Business. To also install it on hosts that turn on MDM manually, or on hosts migrating from another MDM, set `macos_enable_bootstrap_package_during_manual_enrollment` or `macos_enable_bootstrap_package_during_migration` to `true` under `controls.setup_experience`.


## More information


Learn more about bootstrap packages and setup experiences in the [setup experience guide](https://fleetdm.com/guides/setup-experience#bootstrap-package).

<meta name="articleTitle" value="Manage bootstrap packages with GitOps">
<meta name="authorFullName" value="Kitzy">
<meta name="authorGitHubUsername" value="kitzy">
<meta name="category" value="guides">
<meta name="publishedOn" value="2026-01-12">
<meta name="description" value="Learn how to manage bootstrap packages across fleets using Fleet's GitOps workflow and API endpoints for automated device enrollment.">
