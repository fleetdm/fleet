# Upgrading Fleet

This guide explains how to upgrade your Fleet instance to the latest version in order to get the latest features and bug fixes. For initial installation instructions, see [Installing Fleet](https://fleetdm.com/docs/deploy/deploy-fleet-on-centos#installing-fleet).

There are four steps to perform a typical Fleet upgrade:

1. [Bringing Fleet offline](#bring-fleet-offline)
2. [Installing the latest version](#install-the-latest-version-of-fleet)
3. [Preparing the database](#prepare-the-database)
4. [Serving the new Fleet instance](#serve-the-new-version)

## Bring Fleet offline

In order to avoid any errors while preparing the database for the new version of Fleet, all Fleet instances need to be shut down during the migration process. During a typical upgrade, you can expect 5-10 minutes
of downtime. 

> Your hosts will buffer any logs generated during this time and send those buffered logs once the server is brought online again. 

## Install the latest version of Fleet

Fleet may be installed locally, or used in a Docker container. Follow the appropriate method for your environment. 

### Local installation

[Download](https://github.com/fleetdm/fleet/releases) the latest version of Fleet. Check the `Upgrading` section of the release notes for any additional steps that may need to be taken for a specific release. 

Unzip the newly downloaded version, and replace the existing Fleet version with the new, unzipped version.

For example, after downloading:

```sh
unzip fleet.zip 'linux/*' -d fleet
sudo cp fleet/linux/fleet* /usr/bin/
```

### Docker container

Pull the latest Fleet docker image:

```sh
docker pull fleetdm/fleet
```

## Prepare the database

Changes to Fleet may include changes to the database. Running the built-in database migrations will ensure that your database is set up properly for the currently installed version. 

It is always advised to [back up the database](https://dev.mysql.com/doc/refman/8.0/en/backup-methods.html) before running migrations. 

Database migrations in Fleet are intended to be run while the server is offline. Osquery is designed to be resilient to short downtime from the server, so no data will be lost from `osqueryd` clients in this process. Even on large Fleet installations, downtime during migrations is usually only seconds to minutes.

Run database migrations:

```sh
fleet prepare db
```

## Serve the new version

Once Fleet has been replaced with the newest version and the database migrations have completed, serve the newly upgraded Fleet instance:

```sh
fleet serve
```

## AWS with Terraform

If you are using Fleet's Terraform modules to manage your Fleet deployment to AWS, update the version in `main.tf`:

```tf
  fleet_config = {
    image = "fleetdm/fleet:<version>" 
    [...]
  }
```

Run `terraform apply` to apply the changes.

## Compatibility

Fleet follows [Semantic Versioning (semver)](https://semver.org/). This means that breaking changes are never introduced in a new minor or patch version, except in these rare cases:

+ **Experimental features:** [Experimental features](https://fleetdm.com/handbook/company/product-groups#experimental-features) are tagged as such in the API documentation. These features are being rapidly iterated on and are not for use in automated workflows.
+ **Security:** Fleet reserves the right to make breaking changes for security. When no alternative solution is available, security fixes may introduce backward-incompatible changes.
+ **Changes to default values**: Fleet occasionally changes defaults to improve stability or usability. These changes are made thoughtfully and often come from customer feedback (e.g. default SSO session validity is too short, need to increase the window) or as a bug fix (e.g. default pagination causes a timeout, need to decrease the default per-page). Any changes to defaults are weighed carefully against the possibility of breaking existing workflows.
+ **New reserved names:** New features sometimes need a name you may already use, like a label or a configuration key. For example, Fleet 5.1.0 added a built-in "tvOS" label for Apple TVs. If you already had a label with that name, Fleet renamed it to "tvOS 2". Fleet 5.1.0 also started using the `Command` key in iOS, iPadOS, and tvOS app configurations for install options. If an app's own settings were directly under `Command`, the app stopped getting them.

In each of these cases, breaking changes are clearly communicated in the version notes, including who's affected and how to fix it.


<meta name="pageOrderInSection" value="300">
<meta name="description" value="Learn how to upgrade your Fleet instance to the latest version.">
<meta name="keywordsForDocsearch" value="upgrade fleet, database migration, version upgrade, terraform upgrade, aws upgrade, prepare database">
