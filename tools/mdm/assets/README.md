# MDM asset manager

The MDM Asset Manager is a tool designed to manage MDM assets in a Fleet database. The assets are
exported unencrypted and imported encrypted; hence, the
[key](https://fleetdm.com/docs/configuration/fleet-server-configuration#server-private-key) used for
encrypting the assets must be provided. 

## Usage

### Export

To export all MDM assets:

```
go run tools/mdm/assets/main.go export -key=E6Ow1t2dbKARxEF6O9GFI3DDQRMROhI8 -dir=mdm_assets
```

You can also specify the asset you want:

```
go run tools/mdm/assets/main.go export -key=E6Ow1t2dbKARxEF6O9GFI3DDQRMROhI8 -dir=mdm_assets -name=vpp_token
```

Supported flags are:

```
  -db-address string
    	Address used to connect to the MySQL instance (default "localhost:3306")
  -db-name string
    	Name of the database with the asset information in the MySQL instance (default "fleet")
  -db-password string
    	Password used to connect to the MySQL instance (default "insecure")
  -db-user string
    	Username used to connect to the MySQL instance (default "fleet")
  -dir string
    	Directory to put the exported assets
  -key string
    	Key used to encrypt the assets
  -name string
    	Name of the MDM asset to export
```

### Import

To import an MDM asset:

```
go run tools/mdm/assets/main.go import -key=E6Ow1t2dbKARxEF6O9GFI3DDQRMROhI8 -name=vpp_token -value='{"foo": "bar"}'
```

Supported flags are:

```
  -db-address string
    	Address used to connect to the MySQL instance (default "localhost:3306")
  -db-name string
    	Name of the database with the asset information in the MySQL instance (default "fleet")
  -db-password string
    	Password used to connect to the MySQL instance (default "insecure")
  -db-user string
    	Username used to connect to the MySQL instance (default "fleet")
  -key string
    	Key used to encrypt the assets
  -name string
    	Name of the MDM asset to import
  -value string
    	Value to be set for the asset
```

### Rollover CA cert

Re-signs the Apple MDM CA certificate (`ca_cert`) in place, reusing the existing CA
private key so previously-issued SCEP client certificates remain valid. Use this when
the CA cert is approaching (or has passed) its expiry. **Stop all Fleet server
containers for the target deployment before running this**

```
go run tools/mdm/assets/main.go rollover-ca-cert -key=E6Ow1t2dbKARxEF6O9GFI3DDQRMROhI8 -extend-years=5
```

The previous `ca_cert` row is soft-deleted (kept for audit) and the renewed cert is
inserted. The `ca_key` is untouched. A fresh serial is reserved from `identity_serials`
so the new CA cert can't collide with a client cert issued by the previous CA. After
restarting the servers, the "Fleet root certificate authority (CA)" profile redelivers
to all Apple-MDM-enrolled hosts on the next profile reconcile.

See [Rolling over the Apple MDM CA certificate](../../../docs/Contributing/guides/rollover-apple-mdm-ca-cert.md)
for the full procedure and expected side effects.

Supported flags are:

```
  -db-address string
    	Address used to connect to the MySQL instance (default "localhost:3306")
  -db-name string
    	Name of the database with the asset information in the MySQL instance (default "fleet")
  -db-password string
    	Password used to connect to the MySQL instance (default "insecure")
  -db-user string
    	Username used to connect to the MySQL instance (default "fleet")
  -extend-years int
    	Number of years to extend the Apple MDM CA certificate from now (default 5)
  -key string
    	Key used to encrypt the assets
```

### Decrypt

To decrypt an MDM asset:

```
go run tools/mdm/assets/main.go decrypt -key=E6Ow1t2dbKARxEF6O9GFI3DDQRMROhI8 -value='ENCRYPTED_VALUE_HERE'
```

Supported flags are:

```
  -db-address string
    	Address used to connect to the MySQL instance (default "localhost:3306")
  -db-name string
    	Name of the database with the asset information in the MySQL instance (default "fleet")
  -db-password string
    	Password used to connect to the MySQL instance (default "insecure")
  -db-user string
    	Username used to connect to the MySQL instance (default "fleet")
  -key string
    	Key used to decrypt the assets
  -value string
    	Encrypted value to be decrypted either base64 or hex encoded
```

## Restore a previous APNs certificate

Use this when an APNs certificate with a different common name (CN) replaced the one hosts enrolled with, and Fleet rejects uploading the original. This happens when **Create a Certificate** is used instead of **Renew** in Apple Push Certificate Portal. Enrolled hosts stay bound to the original push topic, so MDM commands stay pending. Restoring the original certificate fixes this without re-enrolling hosts, which **Turn off MDM** would require.

Fleet keeps replaced certificates in `mdm_config_assets` with `deleted_at` set, so the original is usually still there. Add the `-db-*` flags for your database to each command below. Replace the example `-key` in every command with your Fleet deployment's `server.private_key` (`FLEET_SERVER_PRIVATE_KEY`). Importing with a different key makes the certificate unreadable by Fleet.

1. Find the push topic enrolled hosts use:

   ```sql
   SELECT topic, COUNT(*) FROM nano_enrollments WHERE enabled = 1 GROUP BY topic;
   ```

2. List stored APNs certificates, newest first:

   ```sql
   SELECT id, created_at, deleted_at, HEX(value) FROM mdm_config_assets WHERE name = 'apns_cert' ORDER BY id DESC;
   ```

3. Decrypt each candidate until the `UID` in its subject matches the original enrollment topic from step 1, and check that it hasn't expired:

   If step 1 returns multiple topics, identify the original topic before proceeding. Restoring its certificate recovers hosts enrolled with that topic, but hosts enrolled with the replacement certificate will lose push delivery and must re-enroll to use the restored topic.

   ```
   go run tools/mdm/assets/main.go decrypt -key=E6Ow1t2dbKARxEF6O9GFI3DDQRMROhI8 -value=<HEX(value) from step 2> | sed 's/^Decrypted value: //' > apns_cert.pem
   openssl x509 -in apns_cert.pem -noout -subject -enddate
   ```

   If it has expired, download a CSR from **Renew certificate** in Fleet, select **Renew** on that certificate in Apple Push Certificate Portal, and use the renewed `.pem` as `apns_cert.pem`.

4. Check that the certificate matches the stored APNs key. The import doesn't check this, and a mismatch stops all pushes. Continue only if this prints `Certificate and key match.`:

   ```
   if go run tools/mdm/assets/main.go export -key=E6Ow1t2dbKARxEF6O9GFI3DDQRMROhI8 -dir=mdm_assets -name=apns_key &&
      cert_modulus=$(openssl x509 -in apns_cert.pem -noout -modulus) &&
      key_modulus=$(openssl rsa -in mdm_assets/apns_key.key -noout -modulus) &&
      test -n "$cert_modulus" && test "$cert_modulus" = "$key_modulus"; then
     echo 'Certificate and key match.'
   else
     echo 'Verification failed. Do not import the certificate.' >&2
     false
   fi
   ```

5. Import the certificate. This replaces the current one:

   ```
   go run tools/mdm/assets/main.go import -key=E6Ow1t2dbKARxEF6O9GFI3DDQRMROhI8 -name=apns_cert -value="$(cat apns_cert.pem)"
   ```

   Fleet servers start using it within 5 minutes, with no restart. A host gets its pending commands on its next push: sending it a new MDM command pushes it right away, and Fleet pushes every host that has been silent for more than a day.

6. Delete `apns_cert.pem` and the `mdm_assets` directory, which holds the unencrypted APNs key.
