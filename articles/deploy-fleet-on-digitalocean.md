# Deploy Fleet on DigitalOcean

This guide deploys Fleet on DigitalOcean with two managed services: a MySQL database and an App Platform app that runs Fleet and Redis. DigitalOcean handles TLS certificates, database backups, and restarts, so there are no servers to patch. At current pricing, the setup below costs about $30 per month and suits a small testing or homelab deployment. Scale the app and database up as you add hosts (see [Reference architectures](https://fleetdm.com/docs/deploy/reference-architectures)).

## Prerequisites

- A [DigitalOcean](https://www.digitalocean.com) account with a payment method
- [`doctl`](https://docs.digitalocean.com/reference/doctl/how-to/install/), DigitalOcean's command-line tool, installed and signed in with `doctl auth init`
- A domain name for Fleet (for example, `fleet.example.com`) and access to its DNS records
- `openssl`, to generate Fleet's server key
- Optional: a Fleet Premium license key

## Create the MySQL database

1. In the DigitalOcean control panel, go to **Databases** and select **Create Database**.
2. Choose **MySQL**, version **8.4**.
3. Choose a datacenter. This guide uses **NYC3**, which pairs with App Platform's `nyc` region. Keep the app and database in the same area.
4. Pick the smallest plan (1 GiB RAM, 1 vCPU) for now. You can resize later.
5. Name the cluster `fleet-mysql` and select **Create Database Cluster**.
6. When the cluster is ready, open the **Users & Databases** tab. Add a user named `fleet` and a database named `fleet`.

## Adjust MySQL settings for Fleet

DigitalOcean's MySQL defaults differ from standard MySQL 8 in two ways that break Fleet's database migrations:

- `sql_require_primary_key` is on. One of Fleet's tables has no primary key, so creating it fails.
- The SQL mode includes `ANSI_QUOTES` and other modes that change how MySQL parses queries.

The control panel can change the SQL mode but not `sql_require_primary_key`, so use `doctl` for both.

1. Find your cluster's ID:

   ```bash
   doctl databases list
   ```

2. Turn off `sql_require_primary_key`, replacing `CLUSTER_ID` with your cluster's ID:

   ```bash
   doctl databases configuration update CLUSTER_ID --engine mysql --config-json '{"sql_require_primary_key": false}'
   ```

3. Set the SQL mode to MySQL 8's defaults:

   ```bash
   doctl databases sql-mode set CLUSTER_ID ONLY_FULL_GROUP_BY STRICT_TRANS_TABLES NO_ZERO_IN_DATE NO_ZERO_DATE ERROR_FOR_DIVISION_BY_ZERO NO_ENGINE_SUBSTITUTION
   ```

> **Note:** Make these changes after the cluster finishes provisioning. DigitalOcean can apply its own defaults while it creates a cluster, which would overwrite changes made earlier.

## Generate a server key

Fleet uses a private key to encrypt secrets it stores in the database, such as MDM certificates. Generate one:

```bash
openssl rand -base64 32
```

Save the output in your password manager. If you lose this key, Fleet can't decrypt those secrets.

## Write the app spec

An App Platform app spec is a YAML file that describes every part of the app. This one defines two components:

- **fleet**: the Fleet server, reachable at your domain. Each time it starts, it runs `fleet prepare db` to bring the database schema up to date, then starts serving.
- **redis**: Redis, reachable only from inside the app. Fleet uses it as a cache, so it needs no storage.

Save the following as `fleet.yaml`. Replace:

- `fleet.example.com` with your domain.
- `YOUR_SERVER_KEY` with the key you generated.
- `FLEET_VERSION` with the latest version from [Fleet's releases](https://github.com/fleetdm/fleet/releases), without the `fleet-` prefix. For example, release `fleet-v4.96.0` is image tag `v4.96.0`.

```yaml
name: fleet
region: nyc

domains:
  - domain: fleet.example.com
    type: PRIMARY

alerts:
  - rule: DEPLOYMENT_FAILED
  - rule: DOMAIN_FAILED

databases:
  - name: db
    engine: MYSQL
    production: true
    cluster_name: fleet-mysql
    db_name: fleet
    db_user: fleet

envs:
  - key: FLEET_SERVER_PRIVATE_KEY
    value: YOUR_SERVER_KEY
    scope: RUN_TIME
    type: SECRET

services:
  - name: redis
    instance_size_slug: apps-s-1vcpu-0.5gb
    instance_count: 1
    internal_ports:
      - 6379
    image:
      registry_type: DOCKER_HUB
      registry: library
      repository: redis
      tag: 7.4-alpine

  - name: fleet
    instance_size_slug: apps-s-1vcpu-1gb-fixed
    instance_count: 1
    http_port: 8080
    image:
      registry_type: DOCKER_HUB
      registry: fleetdm
      repository: fleet
      tag: FLEET_VERSION
    run_command: sh -c 'printf "%s\n" "$FLEET_MYSQL_CA_PEM" > /tmp/mysql-ca.pem && fleet prepare db --no-prompt && exec fleet serve'
    health_check:
      http_path: /healthz
      initial_delay_seconds: 30
      period_seconds: 15
      failure_threshold: 40
    envs:
      - key: FLEET_MYSQL_ADDRESS
        value: ${db.HOSTNAME}:${db.PORT}
      - key: FLEET_MYSQL_USERNAME
        value: ${db.USERNAME}
      - key: FLEET_MYSQL_PASSWORD
        value: ${db.PASSWORD}
      - key: FLEET_MYSQL_DATABASE
        value: ${db.DATABASE}
      - key: FLEET_MYSQL_CA_PEM
        value: ${db.CA_CERT}
      - key: FLEET_MYSQL_TLS_CA
        value: /tmp/mysql-ca.pem
      - key: FLEET_REDIS_ADDRESS
        value: redis:6379
      - key: FLEET_SERVER_ADDRESS
        value: 0.0.0.0:8080
      - key: FLEET_SERVER_TLS
        value: "false"
      - key: FLEET_LOGGING_JSON
        value: "true"

ingress:
  rules:
    - match:
        path:
          prefix: /
      component:
        name: fleet
```

A few details worth knowing:

- DigitalOcean's MySQL requires TLS with its own certificate authority. App Platform passes the CA certificate as an environment variable (`${db.CA_CERT}`), but Fleet reads it from a file, so the `run_command` writes it to `/tmp/mysql-ca.pem` before starting Fleet.
- App Platform fills in the `${db.*}` values at runtime, so the database password never appears in the spec.
- App Platform sends traffic to a new deployment only after it passes its health check. If a database migration fails, the previous version keeps running. The health check allows about 10 minutes (40 checks, 15 seconds apart), so long migrations have time to finish.
- App Platform runs TLS for your domain and forwards plain HTTP to Fleet, which is why `FLEET_SERVER_TLS` is `false`.

> **Warning:** Until you deploy, `fleet.yaml` holds your server key in plain text. Don't commit it or share it yet. After the first deploy, you'll replace it with a copy that holds only the encrypted value.

## Deploy the app

Create the app from the spec:

```bash
doctl apps create --spec fleet.yaml
```

The output includes the app's ID. Follow the deploy in the control panel under **Apps** > **fleet**. The first deploy takes a few minutes: App Platform pulls the images, Fleet creates its database tables, and then Fleet starts serving.

## Encrypt the server key in your spec

App Platform encrypts `SECRET` values when it deploys them. Download the deployed spec over your local `fleet.yaml`, replacing `APP_ID` with your app's ID:

```bash
doctl apps spec get APP_ID > fleet.yaml
```

The value of `FLEET_SERVER_PRIVATE_KEY` is now ciphertext that starts with `EV[`. App Platform decrypts it at runtime, so you can keep `fleet.yaml` in version control and apply it again for later changes. Delete any other copies of the plaintext spec.

> **Note:** Whenever you add a secret to `fleet.yaml`, such as a license key, apply the change and then download the spec again so the new value is encrypted too.

## Point your domain at the app

1. In the control panel, open **Apps** > **fleet** > **Networking** > **Domains**.
2. Copy the CNAME target for your domain. It ends in `ondigitalocean.app`.
3. At your DNS provider, create a CNAME record from your domain (for example, `fleet.example.com`) to that target.

App Platform issues a TLS certificate once the record resolves. DNS changes usually take minutes but can take longer.

## Restrict database access to the app

1. Go to **Databases** > **fleet-mysql** > **Settings** > **Trusted sources**.
2. If the `fleet` app isn't listed, add it.

> **Note:** Once a cluster has trusted sources, it blocks every other connection, including `mysql` clients on your own computer. Add your IP address temporarily if you need direct access.

## Finish setup in Fleet

Open `https://fleet.example.com` and follow the prompts to create your admin account. Then [enroll your hosts](https://fleetdm.com/guides/enroll-hosts).

### Optional: Add a Fleet Premium license

Add the license key as an app-level secret, next to `FLEET_SERVER_PRIVATE_KEY` in `fleet.yaml`:

```yaml
  - key: FLEET_LICENSE_KEY
    value: YOUR_LICENSE_KEY
    scope: RUN_TIME
    type: SECRET
```

Then apply the change (see [Update Fleet](#update-fleet)) and [encrypt it in your spec](#encrypt-the-server-key-in-your-spec).

### Optional: Store software installers in Spaces

App Platform containers have no persistent disk. Without object storage, Fleet keeps uploaded software installers on the container's local disk, which is limited to 4 GiB and cleared on every deploy. If you plan to [deploy software](https://fleetdm.com/guides/deploy-software-packages) with Fleet, store installers in [DigitalOcean Spaces](https://docs.digitalocean.com/products/spaces/), which is S3-compatible:

1. In the control panel, go to **Spaces Object Storage** and create a bucket in the same region as your app (for example, `nyc3`).
2. Under **Spaces Object Storage** > **Access Keys**, create an access key with limited access: **Read/Write/Delete** on that bucket only.
3. Add these variables to the `fleet` service's `envs` in `fleet.yaml`:

   ```yaml
         - key: FLEET_S3_SOFTWARE_INSTALLERS_BUCKET
           value: YOUR_BUCKET_NAME
         - key: FLEET_S3_SOFTWARE_INSTALLERS_ENDPOINT_URL
           value: https://nyc3.digitaloceanspaces.com
         - key: FLEET_S3_SOFTWARE_INSTALLERS_REGION
           value: nyc3
   ```

4. Add the access key pair as app-level secrets:

   ```yaml
     - key: FLEET_S3_SOFTWARE_INSTALLERS_ACCESS_KEY_ID
       value: YOUR_ACCESS_KEY
       scope: RUN_TIME
       type: SECRET
     - key: FLEET_S3_SOFTWARE_INSTALLERS_SECRET_ACCESS_KEY
       value: YOUR_SECRET_KEY
       scope: RUN_TIME
       type: SECRET
   ```

5. Apply the change (see [Update Fleet](#update-fleet)) and [encrypt the keys in your spec](#encrypt-the-server-key-in-your-spec).

## Verify

1. Check that Fleet is healthy. A `200` response means Fleet can reach MySQL and Redis:

   ```bash
   curl -i https://fleet.example.com/healthz
   ```

2. In the control panel, open **Apps** > **fleet** > **Activity**. The latest deploy shows as successful.

## Update Fleet

To upgrade, change the Fleet image `tag` in `fleet.yaml` to the new version, then apply the spec, replacing `APP_ID` with your app's ID:

```bash
doctl apps update APP_ID --spec fleet.yaml
```

You can also edit the spec in the control panel under **Apps** > **fleet** > **Settings** > **App Spec**. The new version migrates the database when it starts, and App Platform switches traffic to it once it passes its health check. If the deploy fails, the previous version keeps running.

> **Warning:** Once a new version migrates the database, rolling back to an older version won't work. To undo an upgrade, restore the database from a backup taken before it.

DigitalOcean backs up the database daily and keeps seven days of point-in-time recovery. Before a major upgrade, you can check the latest backup under **Databases** > **fleet-mysql** > **Backups**.

## Troubleshoot

**The deploy fails, and Fleet's logs show "Unable to create or change a table without a primary key"**

`sql_require_primary_key` is still on. Repeat [Adjust MySQL settings for Fleet](#adjust-mysql-settings-for-fleet), then redeploy the app from the control panel.

**Fleet logs show TLS or x509 errors connecting to MySQL**

Check that `FLEET_MYSQL_CA_PEM` and `FLEET_MYSQL_TLS_CA` are set on the `fleet` service, and that its `run_command` writes the certificate file before running `fleet prepare db`.

**Fleet can't connect to MySQL after you add trusted sources**

Confirm the `fleet` app appears under the database's **Trusted sources**. Trusted sources block every connection that isn't listed.

**Software installers disappear after a deploy**

Fleet is storing them on the container's temporary disk. Set up [Spaces](#optional-store-software-installers-in-spaces).

**The domain stays in "Pending" status**

Check that the CNAME record points to the `ondigitalocean.app` target shown under **Networking** > **Domains**, and that no other A or AAAA record exists for the same name.

## Further reading

- [Fleet server configuration](https://fleetdm.com/docs/configuration/fleet-server-configuration)
- [DigitalOcean App Platform app spec reference](https://docs.digitalocean.com/products/app-platform/reference/app-spec/)
- [Upgrading Fleet](https://fleetdm.com/docs/deploy/upgrading-fleet)

<meta name="articleTitle" value="Deploy Fleet on DigitalOcean">
<meta name="authorFullName" value="Kitzy">
<meta name="authorGitHubUsername" value="kitzy">
<meta name="publishedOn" value="YYYY-MM-DD">
<meta name="category" value="guides">
<meta name="description" value="Run Fleet on DigitalOcean App Platform with a managed MySQL database, Redis, and automatic TLS, for about $30 per month.">
