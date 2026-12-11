# Fleet server configuration

Fleet server configuration options update the internals of the Fleet server (MySQL database, Redis, etc.). Modifying these options requires restarting your Fleet server.

Only self-managed users and customers can modify this configuration. If you're a managed-cloud customer, please reach out to Fleet about modifying the configuration.

You can specify configuration options in the following formats:

1. YAML file
2. Environment variables
3. Command-line flags

- All duration-based settings accept valid time units of `s`, `m`, `h`.
- Command-line flags can also be piped in via stdin.

## MySQL

This section describes the configuration options for the primary. Suppose you also want to set up a read replica. In that case the options are the same, except that the YAML section is `mysql_read_replica`, and the flags have the `mysql_read_replica_` prefix instead of `mysql_` (the corresponding environment variables follow the same transformation). **Read replica configuration is fully independent from the primary — no values are inherited.** All required settings (address, region, TLS, authentication, etc.) must be explicitly set for the read replica using the `mysql_read_replica_` prefix. For example, if IAM authentication is used, both `FLEET_MYSQL_REGION` and `FLEET_MYSQL_READ_REPLICA_REGION` must be set. Note that there is no default value for `mysql_read_replica_address`, it must be set explicitly for Fleet to use a read replica, and it is recommended in that case to set a non-zero value for `mysql_read_replica_conn_max_lifetime` as in some environments, the replica's address may dynamically change to point
from the primary to an actual distinct replica based on auto-scaling options, so existing idle connections need to be recycled
periodically.

### mysql_address

For the address of the MySQL server that Fleet should connect to, include the hostname and port.

If an Amazon Relational Database Service (RDS) endpoint is specified and `mysql_region` is set instead of `mysql_password` or `mysql_password_path`, Identity and Access Management (IAM) authentication is automatically used.

- Default value: `localhost:3306`
- Environment variable: `FLEET_MYSQL_ADDRESS`
- Config file format:
  ```yaml
  mysql:
    address: localhost:3306
  ```

### mysql_database

This is the name of the MySQL database which Fleet will use.

- Default value: `fleet`
- Environment variable: `FLEET_MYSQL_DATABASE`
- Config file format:
  ```yaml
  mysql:
    database: fleet
  ```

### mysql_username

The username to use when connecting to the MySQL instance.

- Default value: `fleet`
- Environment variable: `FLEET_MYSQL_USERNAME`
- Config file format:
  ```yaml
  mysql:
    username: fleet
  ```

### mysql_password

The password to use when connecting to the MySQL instance.

- Default value: `fleet`
- Environment variable: `FLEET_MYSQL_PASSWORD`
- Config file format:
  ```yaml
  mysql:
    password: fleet
  ```

### mysql_password_path

File path to a file that contains the password to use when connecting to the MySQL instance.

- Default value: `""`
- Environment variable: `FLEET_MYSQL_PASSWORD_PATH`
- Config file format:
  ```yaml
  mysql:
    password_path: '/run/secrets/fleetdm-mysql-password'
  ```

### mysql_tls_ca

The path to a PEM encoded certificate of MYSQL's CA for client certificate authentication.

- Default value: none
- Environment variable: `FLEET_MYSQL_TLS_CA`
- Config file format:
  ```yaml
  mysql:
    tls_ca: /path/to/server-ca.pem
  ```

### mysql_tls_cert

The path to a PEM encoded certificate is used for TLS authentication.

- Default value: none
- Environment variable: `FLEET_MYSQL_TLS_CERT`
- Config file format:
  ```yaml
  mysql:
    tls_cert: /path/to/certificate.pem
  ```

### mysql_tls_key

The path to a PEM encoded private key used for TLS authentication.

- Default value: none
- Environment variable: `FLEET_MYSQL_TLS_KEY`
- Config file format:
  ```yaml
  mysql:
    tls_key: /path/to/key.pem
  ```

### mysql_tls_config

The TLS value in a MySQL DSN. Can be `true`,`false`,`skip-verify`, or the CN value of the certificate.

When using IAM authentication with RDS, this setting is typically not needed — Fleet automatically uses `rdsmysql` as the TLS config, which includes bundled RDS CA certificates (including GovCloud regions). Setting this to `true` uses the system CA pool instead, which may not include RDS certificates in minimal container environments.

- Default value: none
- Environment variable: `FLEET_MYSQL_TLS_CONFIG`
- Config file format:
  ```yaml
  mysql:
    tls_config: true
  ```

### mysql_tls_server_name

This is the server name or IP address used by the client certificate.

- Default value: none
- Environment variable: `FLEET_MYSQL_TLS_SERVER_NAME`
- Config file format:
  ```yaml
  mysql:
    server_name: 127.0.0.1
  ```

### mysql_max_open_conns

The maximum open connections from each Fleet server to the database. This value should be less than the database's maximum connection limit.

If your database has 100 connections available and you have up to 3 Fleet servers running, this value should be 30 to avoid opening more connections than the database can handle and still leave a small buffer.

- Default value: 50
- Environment variable: `FLEET_MYSQL_MAX_OPEN_CONNS`
- Config file format:
  ```yaml
  mysql:
    max_open_conns: 50
  ```

- Note: Fleet server uses SQL prepared statements, and the default setting of MySQL DB server's [max_prepared_stmt_count](https://dev.mysql.com/doc/refman/8.0/en/server-system-variables.html#sysvar_max_prepared_stmt_count)
  may need to be adjusted for large deployments. This setting should be greater than or equal to:
```
FLEET_MYSQL_MAX_OPEN_CONNS * (max number of fleet servers) * 4
```

> Fleet uses 3 prepared statements for authentication (used by Fleet API) + each database connection can be using 1 additional prepared statement.

### mysql_max_idle_conns

The maximum idle connections to the database. This value should be equal to or less than `mysql_max_open_conns`.

- Default value: 50
- Environment variable: `FLEET_MYSQL_MAX_IDLE_CONNS`
- Config file format:
  ```yaml
  mysql:
    max_idle_conns: 50
  ```

### mysql_conn_max_lifetime

The maximum amount of time, in seconds, a connection may be reused.

- Default value: 0 (Unlimited)
- Environment variable: `FLEET_MYSQL_CONN_MAX_LIFETIME`
- Config file format:
  ```yaml
  mysql:
    conn_max_lifetime: 50
  ```

### mysql_sql_mode

Sets the connection `sql_mode`. See [MySQL Reference](https://dev.mysql.com/doc/refman/8.0/en/sql-mode.html) for more details.
This setting should not usually be used.

- Default value: `""`
- Environment variable: `FLEET_MYSQL_SQL_MODE`
- Config file format:
  ```yaml
  mysql:
    sql_mode: ANSI
  ```

### mysql_region

AWS region to use for Identity and Access Management (IAM) authentication of an Amazon Relational Database Service (RDS) MySQL connection. This flag only has effect if all of the following are true:

- `mysql_password` is not set
- `mysql_password_path` is not set

If a read replica is configured, the read replica's region must also be set explicitly via `mysql_read_replica_region` — it is not inherited from this setting.

- Default value: none
- Environment variable: `FLEET_MYSQL_REGION`
- Config file format:
  ```yaml
  mysql:
    region: ca-central-1
  ```

### mysql_sts_assume_role_arn

Optionally, when using Identity and Access Management (IAM) authentication, this is the Amazon Resource Name (ARN) of the AWS Security Token Service (STS) role to assume.

- Default value: `""`
- Environment variable: `FLEET_MYSQL_STS_ASSUME_ROLE_ARN`
- Config file format:
  ```yaml
  mysql:
    sts_assume_role_arn: arn:aws:iam::1234567890:role/rds-auth-role
  ```

### mysql_sts_external_id

Optionally, if you're using a third-party to manage AWS resources, this is the AWS Security Token Service (STS) External ID to use for MySQL authentication. Specify this with `mysql_sts_assume_role_arn`.

- Default value: `""`
- Environment variable: `FLEET_MYSQL_STS_EXTERNAL_ID`
- Config file format:
  ```yaml
  mysql:
    sts_external_id: your_unique_id
  ```

## Redis

Note that to test a TLS connection to a Redis instance, run the
`tlsconnect` Go program in `tools/redis-tests`, e.g., from the root of the repository:

```sh
$ go run ./tools/redis-tests/tlsconnect.go -addr <redis_address> -cacert <redis_tls_ca> -cert <redis_tls_cert> -key <redis_tls_key>
# run `go run ./tools/redis-tests/tlsconnect.go -h` for the full list of supported flags
```

By default, this will set up a Redis pool for that configuration and execute a
`PING` command with a TLS connection, printing any error it encounters.

### redis_address

For the address of the Redis server that Fleet should connect to, include the hostname and port.

If an AWS ElastiCache endpoint is specified and no `redis_password` is provided, Fleet will attempt IAM authentication only if both `redis_region` and `redis_cluster` are also set. Otherwise, it falls back to authentication without a password.

- Default value: `localhost:6379`
- Environment variable: `FLEET_REDIS_ADDRESS`
- Config file format:
  ```yaml
  redis:
    address: 127.0.0.1:6379
  ```

### redis_username

The username to use when connecting to the Redis instance.

- Default value: `<empty>`
- Environment variable: `FLEET_REDIS_USERNAME`
- Config file format:
  ```yaml
  redis:
    username: foobar
  ```

### redis_password

The password to use when connecting to the Redis instance.

- Default value: `<empty>`
- Environment variable: `FLEET_REDIS_PASSWORD`
- Config file format:
  ```yaml
  redis:
    password: foobar
  ```

### redis_database

The database to use when connecting to the Redis instance.

- Default value: `0`
- Environment variable: `FLEET_REDIS_DATABASE`
- Config file format:
  ```yaml
  redis:
    database: 14
  ```

### redis_use_tls

Use a TLS connection to the Redis server.

- Default value: `false`
- Environment variable: `FLEET_REDIS_USE_TLS`
- Config file format:
  ```yaml
  redis:
    use_tls: true
  ```

### redis_region

AWS region to use for IAM authentication of an Elasticache connection. This flag only has effect if all of the following are true:

- `redis_password` is not set
- `redis_cache_name` is set

- Default value: none
- Environment variable: `FLEET_REDIS_REGION`
- Config file format:
  ```yaml
  redis:
    region: ca-central-1
  ```

### redis_cache_name

Cache name to use for IAM authentication of an Elasticache connection. This flag only has effect if all of the following are true:

- `redis_password` is not set
- `redis_region` is set

- Default value: none
- Environment variable: `FLEET_REDIS_CACHE_NAME`
- Config file format:
  ```yaml
  redis:
    cache_name: my-elasticache-instance
  ```

### redis_sts_assume_role_arn

Optionally, when using Identity and Access Management (IAM) authentication, this is the Amazon Resource Name (ARN) of the AWS Security Token Service (STS) role to assume.

- Default value: `""`
- Environment variable: `FLEET_REDIS_STS_ASSUME_ROLE_ARN`
- Config file format:
  ```yaml
  redis:
    sts_assume_role_arn: arn:aws:iam::1234567890:role/elasticache-auth-role
  ```

### redis_sts_external_id

Optionally, if you're using a third-party to manage AWS resources, this is the AWS Security Token Service (STS) External ID to use for IAM authentication. Specify this with `redis_sts_assume_role_arn`.

- Default value: `""`
- Environment variable: `FLEET_REDIS_STS_EXTERNAL_ID`
- Config file format:
  ```yaml
  redis:
    sts_external_id: your_unique_id
  ```

### redis_duplicate_results

Whether or not to duplicate results to another Redis channel named `LQDuplicate`. This is useful in a scenario involving shipping the results outside of Fleet, near real-time.

- Default value: `false`
- Environment variable: `FLEET_REDIS_DUPLICATE_RESULTS`
- Config file format:
  ```yaml
  redis:
    duplicate_results: true
  ```

### redis_connect_timeout

Timeout for redis connection.

- Default value: `5s`
- Environment variable: `FLEET_REDIS_CONNECT_TIMEOUT`
- Config file format:
  ```yaml
  redis:
    connect_timeout: 10s
  ```

### redis_keep_alive

The interval between keep-alive probes.

- Default value: `10s`
- Environment variable: `FLEET_REDIS_KEEP_ALIVE`
- Config file format:
  ```yaml
  redis:
    keep_alive: 30s
  ```

### redis_connect_retry_attempts

The maximum number of attempts to retry a failed connection to a Redis node. Only
certain types of errors are retried, such as connection timeouts.

- Default value: 0 (no retry)
- Environment variable: `FLEET_REDIS_CONNECT_RETRY_ATTEMPTS`
- Config file format:
  ```yaml
  redis:
    connect_retry_attempts: 2
  ```

### redis_cluster_follow_redirections

Whether or not to automatically follow redirection errors received from the
Redis server. Applies only to Redis Cluster setups, ignored in standalone
Redis. In Redis Cluster, keys can be moved around to different nodes when the
cluster is unstable and reorganizing the data. With this configuration option
set to true, those (typically short and transient) redirection errors can be
handled transparently instead of ending in an error.

- Default value: true
- Environment variable: `FLEET_REDIS_CLUSTER_FOLLOW_REDIRECTIONS`
- Config file format:
  ```yaml
  redis:
    cluster_follow_redirections: true
  ```

### redis_cluster_read_from_replica

Whether or not to prefer reading from a replica when possible. Applies only
to Redis Cluster setups, ignored in standalone Redis.

- Default value: false
- Environment variable: `FLEET_REDIS_CLUSTER_READ_FROM_REPLICA`
- Config file format:
  ```yaml
  redis:
    cluster_read_from_replica: true
  ```

### redis_tls_cert

This is the path to a PEM-encoded certificate used for TLS authentication.

- Default value: none
- Environment variable: `FLEET_REDIS_TLS_CERT`
- Config file format:
  ```yaml
  redis:
    tls_cert: /path/to/certificate.pem
  ```

### redis_tls_key

This is the path to a PEM-encoded private key used for TLS authentication.

- Default value: none
- Environment variable: `FLEET_REDIS_TLS_KEY`
- Config file format:
  ```yaml
  redis:
    tls_key: /path/to/key.pem
  ```

### redis_tls_ca

This is the path to a PEM-encoded certificate of Redis' CA for client certificate authentication.

- Default value: none
- Environment variable: `FLEET_REDIS_TLS_CA`
- Config file format:
  ```yaml
  redis:
    tls_ca: /path/to/server-ca.pem
  ```

### redis_tls_server_name

The server name or IP address used by the client certificate.

- Default value: none
- Environment variable: `FLEET_REDIS_TLS_SERVER_NAME`
- Config file format:
  ```yaml
  redis:
    tls_server_name: 127.0.0.1
  ```

### redis_tls_handshake_timeout

The timeout for the Redis TLS handshake part of the connection. A value of 0 means no timeout.

- Default value: `10s`
- Environment variable: `FLEET_REDIS_TLS_HANDSHAKE_TIMEOUT`
- Config file format:
  ```yaml
  redis:
    tls_handshake_timeout: 10s
  ```

### redis_max_idle_conns

The maximum idle connections to Redis. This value should be equal to or less than `redis_max_open_conns`.

- Default value: 3
- Environment variable: `FLEET_REDIS_MAX_IDLE_CONNS`
- Config file format:
  ```yaml
  redis:
    max_idle_conns: 50
  ```

### redis_max_open_conns

The maximum open connections to Redis. A value of 0 means no limit.

- Default value: 0
- Environment variable: `FLEET_REDIS_MAX_OPEN_CONNS`
- Config file format:
  ```yaml
  redis:
    max_open_conns: 100
  ```

### redis_conn_max_lifetime

The maximum time a Redis connection may be reused. A value of 0 means no limit.

- Default value: 0 (Unlimited)
- Environment variable: `FLEET_REDIS_CONN_MAX_LIFETIME`
- Config file format:
  ```yaml
  redis:
    conn_max_lifetime: 30m
  ```

### redis_idle_timeout

The maximum time a Redis connection may stay idle. A value of 0 means no limit.

- Default value: `4m`
- Environment variable: `FLEET_REDIS_IDLE_TIMEOUT`
- Config file format:
  ```yaml
  redis:
    idle_timeout: 5m
  ```

### redis_conn_wait_timeout

The maximum time to wait for a Redis connection if the max_open_conns
limit is reached. A value of 0 means no wait.

- Default value: 0
- Environment variable: `FLEET_REDIS_CONN_WAIT_TIMEOUT`
- Config file format:
  ```yaml
  redis:
    conn_wait_timeout: 1s
  ```

### redis_read_timeout

The maximum time to wait to receive a response from a Redis server.
A value of 0 means no timeout.

- Default value: `10s`
- Environment variable: `FLEET_REDIS_READ_TIMEOUT`
- Config file format:
  ```yaml
  redis:
    read_timeout: 5s
  ```

### redis_write_timeout

The maximum time to wait to send a command to a Redis server.
A value of 0 means no timeout.

- Default value: `10s`
- Environment variable: `FLEET_REDIS_WRITE_TIMEOUT`
- Config file format:
  ```yaml
  redis:
    write_timeout: 5s
  ```

### redis_host_cache_enabled

Enables a Redis-backed cache that fronts host lookups on the osquery and orbit auth paths.
When enabled, Fleet caches authenticated host records in Redis to reduce MySQL load on
high-volume check-in endpoints. Disable to bypass the cache and serve every check-in directly
from MySQL.

- Default value: true
- Environment variable: `FLEET_REDIS_HOST_CACHE_ENABLED`
- Config file format:
  ```yaml
  redis:
    host_cache_enabled: true
  ```

### redis_host_cache_ttl

Base TTL for entries in the Redis-backed host lookup cache. Each entry's actual TTL is jittered
by ±10% to avoid synchronized expiry waves. Must be greater than 0 when `redis_host_cache_enabled`
is true; to disable the cache, set `redis_host_cache_enabled=false` instead of zeroing this value.

- Default value: `1m`
- Environment variable: `FLEET_REDIS_HOST_CACHE_TTL`
- Config file format:
  ```yaml
  redis:
    host_cache_ttl: 60s
  ```

## Server

### server_address

The address to serve the Fleet webserver.

- Default value: `0.0.0.0:8080`
- Environment variable: `FLEET_SERVER_ADDRESS`
- Config file format:
  ```yaml
  server:
    address: 0.0.0.0:443
  ```

### server_cert

The TLS cert to use when terminating TLS.

See [TLS certificate considerations](https://fleetdm.com/docs/deploying/introduction#tls-certificate) for more information about certificates and Fleet.

- Default value: `./tools/osquery/fleet.crt`
- Environment variable: `FLEET_SERVER_CERT`
- Config file format:
  ```yaml
  server:
    cert: /tmp/fleet.crt
  ```

### server_key

The TLS key to use when terminating TLS.

- Default value: `./tools/osquery/fleet.key`
- Environment variable: `FLEET_SERVER_KEY`
- Config file format:
  ```yaml
  server:
    key: /tmp/fleet.key
  ```

### server_default_max_request_body_size

The max request body size, in a human readable format (size + unit), for endpoints that don't implement a higher size. If an endpoint has a default limit of 3MB for instance, and this value is set to 5MB, that endpoint will have its maximum request size increased to 5MB as well. To see which endpoints have a higher size than the default, check out the [API reference docs](https://fleetdm.com/docs/rest-api/rest-api).

- Default value: `1MiB`
- Environment variable: `FLEET_SERVER_DEFAULT_MAX_REQUEST_BODY_SIZE`
- Config file format:
  ```yaml
  server:
    default_max_request_body_size: 2MiB
  ```

### server_endpoint_request_size_overrides

Per-endpoint max request body size overrides using human-readable sizes (e.g. 50MiB). The highest value between default_max_request_body_size and a matching override is used.

- Default value: None
- Environment variable: `FLEET_SERVER_ENDPOINT_REQUEST_SIZE_OVERRIDES`
- Environment variable format: `[{"endpoint": "/api/_version_/fleet/software/titles/{title_id:[0-9]+}/available_for_install", "max_request_size": "50MiB"}]`
- Config file format:
  ```yaml
  server:
    endpoint_request_size_overrides:
      - endpoint: "/api/_version_/fleet/software/titles/{title_id:[0-9]+}/available_for_install"
        max_request_size: "50MiB"
  ```

### server_tls

Whether or not the server should be served over TLS.

- Default value: `true`
- Environment variable: `FLEET_SERVER_TLS`
- Config file format:
  ```yaml
  server:
    tls: false
  ```

### server_tls_compatibility

Configures the TLS settings for compatibility with various user agents. Options are `modern` and `intermediate`. These correspond to the compatibility levels [defined by the Mozilla OpSec team](https://wiki.mozilla.org/index.php?title=Security/Server_Side_TLS&oldid=1229478) (updated July 24, 2020).

- Default value: `intermediate`
- Environment variable: `FLEET_SERVER_TLS_COMPATIBILITY`
- Config file format:
  ```yaml
  server:
    tls_compatibility: intermediate
  ```

### server_url_prefix

Sets a URL prefix to use when serving the Fleet API and frontend. Prefixes should be in the form `/apps/fleet` (no trailing slash).

Note that some other configurations may need to be changed when modifying the URL prefix. In particular, URLs that are provided to osquery via flagfile, the configuration served by Fleet, the URL prefix used by `fleetctl`, and the redirect URL set with an identity provider.

- Default value: Empty (no prefix set)
- Environment variable: `FLEET_SERVER_URL_PREFIX`
- Config file format:
  ```yaml
  server:
    url_prefix: /apps/fleet
  ```

### server_keepalive

Controls the server side http keep alive property.

Turning off keepalives has helped reduce outstanding TCP connections in some deployments.

- Default value: true
- Environment variable: `FLEET_SERVER_KEEPALIVE`
- Config file format:
  ```yaml
  server:
    keepalive: true
  ```

### server_trusted_proxies (Fleet 4.80.1+)

Sets the strategy that Fleet uses to determine the IP address of the client making a request. This address is used for rate-limiting purposes. Options are:

- `none`: always take the IP from the remote address of the request
- A comma-delimited set of IP addresses or ranges: parse the `x-forwarded-for` or `forwarded` header (if any) in the request and take the right-most IP _not_ in the list
- A number: parse the `x-forwarded-for` or `forwarded` header (if any) and taken the Nth address from the right (`1` indicates the right-most address, `2` the second-to-right-most, etc.)
- A string starting with `header:`: take the value of that header as the IP address
- Empty: take the value of the IP from the `True-Client-IP` header, or else the `X-Real-IP` header, or else the left-most value of the `X-Forwarded-For` header. _This setting is deprecated: For Fleet servers directly facing the internet, `none` is recommended. Otherwise use a value compatible with your proxy setup._

> If no value can be determined via the configured setting (for example, if a number is supplied but no `x-forwarded-for` or `forwarded` headers exist on the request) then the remote address of the request will be used.

For example, if a request from remote address `5.5.5.5` has these headers:
```
X-Forwarded-For: 1.1.1.1, 2.2.2.2, 4.4.4.4, 192.168.0.120
X-Real-IP: 2.2.2.2
```

Then depending on how `fleet_server_trusted_proxies` is set, Fleet would determine the following values for the client IP:

| Trusted proxies setting | Client IP | Explanation |
| --- | --- | --- |
|`none` | `5.5.5.5` | The address Fleet received the request from |
|`192.168.0.0/24, 4.4.4.4`| `2.2.2.2` | Using `X-Forwarded-For` and skipping the trusted addresses of `192.168.0.120` and `4.4.4.4` |
|`1`| `192.168.0.120` | The first address from the right in `x-forwarded-for`
|`2`| `4.4.4.4` | The second address from the right in `x-forwarded-for` |
|`header:x-real-ip`| `2.2.2.2` | The value of the specified header|
|`header:x-peekaboo`| `5.5.5.5` |  The address Fleet received the request from, since the specified header doesn't exist in the request |
|empty| `2.2.2.2` | The value of the `x-real-ip` header

- Default value: empty
- Environment variable: `FLEET_SERVER_TRUSTED_PROXIES`
- Config file format:
  ```yaml
  server:
    trusted_proxies: none
  ```

### server_websockets_allow_unsafe_origin

Controls the servers websocket origin check. If your Fleet server is behind a reverse proxy,
the Origin header may not reflect the client's true origin. In this case, you might need to
disable the origin header (by setting this configuration to `true`)
check or configure your reverse proxy to forward the correct Origin header.

Setting to true will disable the origin check.

- Default value: false
- Environment variable: `FLEET_SERVER_WEBSOCKETS_ALLOW_UNSAFE_ORIGIN`
- Config file format:
  ```yaml
  server:
    websockets_allow_unsafe_origin: true
  ```

### server_allow_private_network_integrations

Allows Fleet's HTTP client to make outbound requests to RFC 1918 and other private network addresses. Enable this if  Fleet needs to reach an integration over HTTP. (Examples include SSO/IdP, EJBCA, Jira, or SCEP server, or an `HTTP_PROXY`/`HTTPS_PROXY` hosted on a private network.)

This does not affect the always-blocked loopback (`127.0.0.0/8`) and cloud metadata (`169.254.0.0/16`) ranges.

- Default value: `false`
- Environment variable: `FLEET_SERVER_ALLOW_PRIVATE_NETWORK_INTEGRATIONS`
- Config file format:
```yaml
server:
  allow_private_network_integrations: true
```

### server_allow_request_certificate_any_idp

Turns off the identity checks on the [Request certificate](https://fleetdm.com/docs/rest-api/rest-api#request-certificate) API. When set, requests authenticated with an HTTP signature don't have to name the end user recorded for the host, and IdP credentials are accepted for any introspection endpoint, not only those listed in `integrations.certificates_idp_introspection_urls`.

This restores the behavior of Fleet versions that predate these checks. Use it while you migrate, then configure the `integrations.certificates_*` settings and turn it off.

- Default value: `false`
- Environment variable: `FLEET_SERVER_ALLOW_REQUEST_CERTIFICATE_ANY_IDP`
- Config file format:
```yaml
server:
  allow_request_certificate_any_idp: true
```

### server_force_h2c

Setting this will force the Go webserver to attempt HTTP2. By default, HTTP2 support is only negotiated if the Go webserver
is serving TLS, this setting is ignored if TLS is enabled. This configuration might be required if Fleet is hosted in certain
cloud providers that have limitations on their API gateways, such as GCP Cloud Run.
- Default value: false
- Environment variable: FLEET_SERVER_FORCE_H2C
- Config file format:
  ```yaml
  server:
    force_h2c: true
  ```

### server_private_key

This key is required for enabling Apple, Windows, and Android MDM features and features that require third-party secrets, passwords, or API keys (ex. [maintenance windows](https://fleetdm.com/guides/using-maintenance-windows)). If you are using the `FLEET_APPLE_APNS_*` and `FLEET_APPLE_SCEP_*` variables, Fleet will automatically encrypt the values of those variables using `FLEET_SERVER_PRIVATE_KEY` and save them in the database when you restart after updating.

Fleet also encrypts the disk encryption keys it escrows from Windows and Linux hosts with this key, so escrowing them requires it.

The key must be at least 32 bytes long. Run `openssl rand -base64 32` in the Terminal app to generate one on macOS.

- Default value: ""
- Environment variable: FLEET_SERVER_PRIVATE_KEY
- Config file format:
  ```yaml
  server:
    private_key: 72414F4A688151F75D032F5CDA095FC4
  ```

### server_private_key_region

AWS region to use for Identity and Access Management (IAM) authentication. This flag only has effect if `server_private_key` is not set.

- Default value: none
- Environment variable: `FLEET_SERVER_PRIVATE_KEY_REGION`
- Config file format:
  ```yaml
  server:
    private_key_region: ca-central-1
  ```

### server_private_key_arn

Optionally, when using Identity and Access Management (IAM) authentication, this is the Amazon Resource Name (ARN) of the server private key.

Only one of `server_private_key_arn` or `server_private_key` can be set.

If set, Fleet reads the private key from AWS Secrets Manager instead of directly from `server_private_key`.

- Default value: `""`
- Environment variable: `FLEET_SERVER_PRIVATE_KEY_ARN`
- Config file format:
  ```yaml
  server:
    server_private_key_arn: arn:aws:secretsmanager:us-east-1:123456789012:secret:SecretName-473945
  ```

### server_private_key_sts_assume_role_arn

Optionally, when using Identity and Access Management (IAM) authentication, this is the Amazon Resource Name (ARN) of the AWS Security Token Service (STS) role to assume.

- Default value: `""`
- Environment variable: `FLEET_SERVER_PRIVATE_KEY_STS_ASSUME_ROLE_ARN`
- Config file format:
  ```yaml
  server:
    private_key_sts_assume_role_arn: arn:aws:iam::1234567890:role/rds-auth-role
  ```

### server_private_key_sts_external_id

Optionally, if you're using a third-party to manage AWS resources, this is the AWS Security Token Service (STS) External ID to use for MySQL authentication. Specify this with `server_private_key_arn` and `server_private_key_sts_assume_role_arn`.

- Default value: `""`
- Environment variable: `FLEET_SERVER_PRIVATE_KEY_STS_EXTERNAL_ID`
- Config file format:
  ```yaml
  server:
    private_key_sts_external_id: your_unique_id
  ```

### server_max_installer_size

Maximum size for software installer uploads. Accepts human-readable size values with suffixes like `K`, `M`, `G`, `T` (binary, e.g., `10GiB` = 10 * 1024³ bytes) or `KB`, `MB`, `GB`, `TB` (decimal, e.g., `10GB` = 10 * 1000³ bytes). Plain numbers are interpreted as bytes.

- Default value: `10GiB`
- Environment variable: `FLEET_SERVER_MAX_INSTALLER_SIZE`
- Config file format:
  ```yaml
  server:
    max_installer_size: 10GiB
  ```
  
### server_gzip_responses

If enabled, the server will return gzip-compressed responses for HTTP requests to clients that indicate support. Client support is determined by the presence of `gzip` in an `Accept-Encoding` request header.

Enable this to significantly reduce the outbound bandwidth from the Fleet server at a small expense to CPU utilization on the server.

- Default value: false
- Environment variable: `FLEET_SERVER_GZIP_RESPONSES`
- Config file format:
  ```yaml
  server:
    gzip_responses: true
  ```

### fleet_server_enable_csp

When set to `1` or `true`, the Fleet server adds a `Content-Security-Policy` header to responses for the Fleet UI, API, and static assets. The policy restricts where the browser can load scripts, styles, images, fonts, and network connections from.

The policy allows resources from the Fleet server, images from `www.gravatar.com` and any HTTPS origin (for custom logos), and WebSocket connections. Inline scripts and styles are allowed only when they carry a per-response nonce that the server injects into the UI.

This is only supported as an environment variable.

- Default value: not set (no `Content-Security-Policy` header is sent)
- Environment variable: `FLEET_SERVER_ENABLE_CSP`

### server_script_results_retention (Fleet 4.92.2+)

Minimum time since a script run recorded its result before Fleet's hourly cleanup deletes it. Runs still waiting on a host are kept, as are runs a host lock, wipe, unlock, setup experience, software uninstall, or batch run depends on. Set to 0 to disable the cleanup.

- Default value: `720h` (30 days)
- Environment variable: `FLEET_SERVER_SCRIPT_RESULTS_RETENTION`
- Config file format:
  ```yaml
  server:
    script_results_retention: 720h
  ```

### server_software_install_results_retention (Fleet 4.92.2+)

Minimum time since a software install or uninstall finished before Fleet's hourly cleanup deletes its record. Records a host is still working on are kept, as are records setup experience depends on and the most recent install and uninstall per host and package. Set to 0 to disable the cleanup.

- Default value: `720h` (30 days)
- Environment variable: `FLEET_SERVER_SOFTWARE_INSTALL_RESULTS_RETENTION`
- Config file format:
  ```yaml
  server:
    software_install_results_retention: 720h
  ```

### server_deleted_host_certificates_retention (Fleet 4.94.0+)

Minimum time since a certificate was removed from a host before Fleet's hourly cleanup permanently deletes Fleet's record of it. Certificates still on a host are never deleted. Set to 0 to disable the cleanup.

- Default value: `720h` (30 days)
- Environment variable: `FLEET_SERVER_DELETED_HOST_CERTIFICATES_RETENTION`
- Config file format:
  ```yaml
  server:
    deleted_host_certificates_retention: 720h
  ```

## Auth

### auth_sso_session_validity_period

How long an SSO authentication process can take between initiation and callback. Applies to both users logging into the Fleet web UI and end users during MDM enrollment.

> Note: Once logged in, `session_duration` determines how long a user stays logged into Fleet.

- Default value: `15m` (15 minutes)
- Environment variable: `FLEET_AUTH_SSO_SESSION_VALIDITY_PERIOD`
- Config file format:
  ```yaml
  auth:
    sso_session_validity_period: 10m
  ```

### auth_bcrypt_cost

The bcrypt cost to use when hashing user passwords.

- Default value: `12`
- Environment variable: `FLEET_AUTH_BCRYPT_COST`
- Config file format:
  ```yaml
  auth:
    bcrypt_cost: 14
  ```

### auth_salt_key_size

The key size of the salt which is generated when hashing user passwords.

> Note: Fleet uses the `bcrypt` hashing algorithm for hashing passwords, which has a [72 character
> input limit](https://en.wikipedia.org/wiki/Bcrypt#Maximum_password_length). This means that the
> plaintext password (i.e. the password input by the user) length + the value of
> `auth_salt_key_size` cannot exceed 72. In the default case, the max length of a plaintext password
> is 48 (72 - 24).

- Default value: `24`
- Environment variable: `FLEET_AUTH_SALT_KEY_SIZE`
- Config file format:
  ```yaml
  auth:
    salt_key_size: 36
  ```

### auth_require_http_message_signature

*Available in Fleet Premium.*

When enabled, Fleet server will require HTTP message signatures for all incoming fleetd (orbit and osquery) requests to verify request authenticity and integrity. The fleetd agents must run with `--fleet-managed-client-certificate` flag so they can request a host identity certificate from Fleet server and then use it to create HTTP message signatures (requires orbit 1.46.0 or higher).

- Default value: `false`
- Environment variable: `FLEET_AUTH_REQUIRE_HTTP_MESSAGE_SIGNATURE`
- Config file format:
  ```yaml
  auth:
    require_http_message_signature: true
  ```

### auth_require_host_identity_renewal_key_binding

*Available in Fleet Premium.*

When enabled, Fleet server rejects host identity certificate renewals from fleetd older than 1.64.0. Upgrade those hosts first. Fleet server logs `renewal proof is not bound to the CSR key, upgrade fleetd` when one renews.

- Default value: `false`
- Environment variable: `FLEET_AUTH_REQUIRE_HOST_IDENTITY_RENEWAL_KEY_BINDING`
- Config file format:
  ```yaml
  auth:
    require_host_identity_renewal_key_binding: true
  ```

### auth_sso_rate_limit_per_minute

The number of requests per minute allowed to the [SSO callback endpoint](https://fleetdm.com/docs/rest-api/rest-api#sso-callback) (`/api/v1/fleet/sso/callback`).

- Default value: 10
- Environment variable: `FLEET_AUTH_SSO_RATE_LIMIT_PER_MINUTE`
- Config file format:
  ```yaml
  auth:
    sso_rate_limit_per_minute: 200
  ```

## App

### app_token_key_size

Size of generated app tokens.

- Default value: `24`
- Environment variable: `FLEET_APP_TOKEN_KEY_SIZE`
- Config file format:
  ```yaml
  app:
    token_key_size: 36
  ```

### app_invite_token_validity_period

How long invite tokens should be valid for.

- Default value: `120h` (5 days)
- Environment variable: `FLEET_APP_INVITE_TOKEN_VALIDITY_PERIOD`
- Config file format:
  ```yaml
  app:
    invite_token_validity_period: 24h
  ```

### app_enable_report_stats

Determines whether Fleet collects performance impact statistics for reports.

If set to `false`, stats are still collected for live reports.

- Default value: `true`
- Environment variable: `FLEET_APP_ENABLE_REPORT_STATS`
- Config file format:
  ```yaml
  app:
    enable_report_stats: true
  ```

## License

*Available in Fleet Premium.*

### license_key

The license key provided to Fleet customers which provides access to Fleet Premium features.

- Default value: none
- Environment variable: `FLEET_LICENSE_KEY`
- Config file format:
  ```yaml
  license:
    key: foobar
  ```

> Wondering where to get a license key?  You can [grab a license](https://fleetdm.com/new-license) or if you have questions, [schedule a demo](https://fleetdm.com/contact).

## Session

### session_key_size

The size of the session key.

- Default value: `64`
- Environment variable: `FLEET_SESSION_KEY_SIZE`
- Config file format:
  ```yaml
  session:
    key_size: 48
  ```

### session_duration

How long a session can be idle before it expires. Every authenticated request resets the clock, so a session that's in use doesn't expire. There's no separate limit on total session length.

In the Fleet UI, the browser cookie is set at login to expire after this duration and isn't refreshed. UI users are logged out when the cookie expires, even if they're active.

- Default value: `120h` (5 days)
- Environment variable: `FLEET_SESSION_DURATION`
- Config file format:
  ```yaml
  session:
    duration: 4h
  ```

## Osquery

### osquery_node_key_size

The size of the node key which is negotiated with `osqueryd` clients.

- Default value: `24`
- Environment variable: `FLEET_OSQUERY_NODE_KEY_SIZE`
- Config file format:
  ```yaml
  osquery:
    node_key_size: 36
  ```

### osquery_host_identifier

The identifier to use when determining uniqueness of hosts.

Options are `provided` (default), `uuid`, `hostname`, or `instance`.

This setting works in combination with the `--host_identifier` flag in osquery. In most deployments, using `uuid` will be the best option. The flag defaults to `provided` -- preserving the existing behavior of Fleet's handling of host identifiers -- using the identifier provided by osquery. `instance`, `uuid`, and `hostname` correspond to the same meanings as osquery's `--host_identifier` flag.

> If you are enrolling your hosts using Fleet generated packages, it is recommended to leave this setting as the default of `provided` and use the `--host-identifier` flag to specify an identifier when building your fleetd package. Supported options are `uuid` and `instance`.

- Default value: `provided`
- Environment variable: `FLEET_OSQUERY_HOST_IDENTIFIER`
- Config file format:
  ```yaml
  osquery:
    host_identifier: uuid
  ```

### osquery_enroll_cooldown

The cooldown period for host enrollment. If a host (uniquely identified by the `osquery_host_identifier` option) tries to enroll within this duration from the last enrollment, enroll will fail.

This flag can be used to control load on the database in scenarios in which many hosts are using the same identifier. Often configuring `osquery_host_identifier` to `instance` may be a better solution.

- Default value: `0` (off)
- Environment variable: `FLEET_OSQUERY_ENROLL_COOLDOWN`
- Config file format:
  ```yaml
  osquery:
    enroll_cooldown: 1m
  ```

### osquery_label_update_interval

The interval at which Fleet will ask Fleet's agent (fleetd) to update results for label queries.

Setting this to a higher value can reduce baseline load on the Fleet server in larger deployments.

> Setting this to a lower value can increase baseline load significantly and cause performance issues or even outages. Proceed with caution.

- Default value: `1h`
- Environment variable: `FLEET_OSQUERY_LABEL_UPDATE_INTERVAL`
- Config file format:
  ```yaml
  osquery:
    label_update_interval: 90m
  ```

### osquery_policy_update_interval

The interval at which Fleet will ask Fleet's agent (fleetd) to update results for policy queries.

Setting this to a higher value can reduce baseline load on the Fleet server in larger deployments.

> Setting this to a lower value can increase baseline load significantly and cause performance issues or even outages. Proceed with caution.

- Default value: `1h`
- Environment variable: `FLEET_OSQUERY_POLICY_UPDATE_INTERVAL`
- Config file format:
  ```yaml
  osquery:
    policy_update_interval: 90m
  ```

### osquery_detail_update_interval

The interval at which Fleet will ask Fleet's agent (fleetd) to update host details (such as uptime, hostname, network interfaces, etc.)

Setting this to a higher value can reduce baseline load on the Fleet server in larger deployments.

> Setting this to a lower value can increase baseline load significantly and cause performance issues or even outages. Proceed with caution.

- Default value: `1h`
- Environment variable: `FLEET_OSQUERY_DETAIL_UPDATE_INTERVAL`
- Config file format:
  ```yaml
  osquery:
    detail_update_interval: 90m
  ```

### osquery_status_log_plugin

This is the log output plugin that should be used for osquery status logs received from clients. Check out the [reference documentation for log destinations](https://fleetdm.com/docs/using-fleet/log-destinations).


Options are `filesystem`, `firehose`, `kinesis`, `lambda`, `pubsub`, `kafkarest`, `nats`, `splunk`, and `stdout`.

- Default value: `filesystem`
- Environment variable: `FLEET_OSQUERY_STATUS_LOG_PLUGIN`
- Config file format:
  ```yaml
  osquery:
    status_log_plugin: firehose
  ```

### osquery_result_log_plugin

This is the log output plugin that should be used for osquery result logs received from clients. Check out the [reference documentation for log destinations](https://fleetdm.com/docs/using-fleet/log-destinations).

Options are `filesystem`, `firehose`, `kinesis`, `lambda`, `pubsub`, `kafkarest`, `nats`, `splunk`, and `stdout`.

- Default value: `filesystem`
- Environment variable: `FLEET_OSQUERY_RESULT_LOG_PLUGIN`
- Config file format:
  ```yaml
  osquery:
    result_log_plugin: firehose
  ```

### osquery_max_jitter_percent

Given an update interval (label, or details), this will add up to the defined percentage in randomness to the interval.

The goal of this is to prevent all hosts from checking in with data at the same time.

So for example, if the label_update_interval is 1h, and this is set to 10. It'll add up a random number between 0 and 6 minutes
to the amount of time it takes for Fleet to give the host the label queries.

- Default value: `10`
- Environment variable: `FLEET_OSQUERY_MAX_JITTER_PERCENT`
- Config file format:
  ```yaml
  osquery:
    max_jitter_percent: 10
  ```

### osquery_ai_session_max_tool_calls

Applies only to Fleet Premium. The maximum number of tool calls Fleet stores for each AI coding agent session. Set it to 0 to store sessions without their tool calls. It can't be negative.

Fleet stores each tool call with its arguments, which take around 1 KB in the database on average, so a single long session can add up. Once a session reaches the limit, Fleet stops collecting its tool calls. Fleet keeps a session's first tool calls rather than its latest, so for a session longer than the limit, the newest tool calls are the ones missing. The session's tool call count still shows how many it made in total.

Raising the limit lets Fleet collect the rest of the tool calls of sessions that hit it, as long as they haven't expired and their transcripts are still on the host. Lowering it doesn't delete tool calls Fleet already stored; they're removed when the session expires, 30 days after it was last active.

Setting it to 0 stops Fleet from asking hosts for tool calls, which also keeps commands and their arguments out of Fleet. Sessions are still collected, and the **Host details** page shows them without events. To stop collecting AI sessions altogether, use [`server_settings.ai_sessions_disabled`](https://fleetdm.com/docs/configuration/yaml-files#server-settings) instead.

- Default value: 10000
- Environment variable: `FLEET_OSQUERY_AI_SESSION_MAX_TOOL_CALLS`
- Config file format:
  ```yaml
  osquery:
    ai_session_max_tool_calls: 10000
  ```

### osquery_ai_session_max_tool_calls_per_refresh

Applies only to Fleet Premium. The maximum number of new tool calls Fleet asks a host for, per AI coding agent session, each time it refreshes the host's vitals (every [`osquery_detail_update_interval`](#osquery-detail-update-interval), one hour by default).

At each refresh, Fleet asks a host for the tool calls it hasn't collected yet from up to 5 of its sessions. With the default of 0, the host sends as many as fit in one result, about 1 MB. When many hosts report their sessions for the first time, such as right after you upgrade Fleet or turn on AI sessions, every host sends that much at each refresh until it has caught up, which can put a heavy write load on the database.

Setting a limit spreads that work over more refreshes, at the cost of collecting long sessions more slowly. For example, with a limit of 500, a session with 10,000 tool calls is fully collected after 20 refreshes, about 20 hours at the default refresh interval. Once a host has caught up, it rarely reaches the limit, since each refresh only asks for the tool calls made since the last one.

- Default value: 0
- Environment variable: `FLEET_OSQUERY_AI_SESSION_MAX_TOOL_CALLS_PER_REFRESH`
- Config file format:
  ```yaml
  osquery:
    ai_session_max_tool_calls_per_refresh: 500
  ```

### osquery_max_concurrent_query_report_reads

The maximum number of osquery log requests that each Fleet server checks against stored report results at the same time. Fleet reads a host's stored results from the database (the read replica, if configured) so it can skip writing results that haven't changed. When a server is at the limit, it skips storing report results for the request instead of waiting on the database. The host sends fresh results on the report's next run. Results still go to the log destination for reports with automations on. Set it to 0 to remove the limit.

- Default value: 40
- Environment variable: `FLEET_OSQUERY_MAX_CONCURRENT_QUERY_REPORT_READS`
- Config file format:
  ```yaml
  osquery:
    max_concurrent_query_report_reads: 80
  ```

### osquery_max_concurrent_query_report_writes

The maximum number of osquery log requests, across all Fleet servers, that write changed report results to the database at the same time. Unlike `osquery_max_concurrent_query_report_reads`, this limit is shared through Redis, so it doesn't change when you add or remove Fleet servers. Results that haven't changed don't count toward it. When the limit is reached, Fleet skips storing the request's changed report results instead of waiting on the database. The host sends fresh results on the report's next run. Results still go to the log destination for reports with automations on. If Redis can't be reached, each Fleet server allows up to 2 writes at a time instead. Set it to 0 to remove the limit.

- Default value: 20
- Environment variable: `FLEET_OSQUERY_MAX_CONCURRENT_QUERY_REPORT_WRITES`
- Config file format:
  ```yaml
  osquery:
    max_concurrent_query_report_writes: 40
  ```

### osquery_max_log_write_body_size

Maximum HTTP request body size accepted by `/api/osquery/log`. Increase this if osquery agents are submitting log batches that exceed the default limit. Accepts a byte size with a unit suffix (e.g. `10MiB`, `500KiB`). A value of `0` uses the built-in default (10MiB).

- Default value: `0` (use built-in default of 10MiB)
- Environment variable: `FLEET_OSQUERY_MAX_LOG_WRITE_BODY_SIZE`
- Config file format:
  ```yaml
  osquery:
    max_log_write_body_size: 20MiB
  ```

### osquery_max_distributed_write_body_size

Maximum HTTP request body size accepted by `/api/osquery/distributed/write`. Increase this if osquery agents are submitting distributed query results that exceed the default limit. Accepts a byte size with a unit suffix (e.g. `10MiB`, `500KiB`). A value of `0` uses the built-in default (5MiB).

- Default value: `0` (use built-in default of 5MiB)
- Environment variable: `FLEET_OSQUERY_MAX_DISTRIBUTED_WRITE_BODY_SIZE`
- Config file format:
  ```yaml
  osquery:
    max_distributed_write_body_size: 10MiB
  ```

### osquery_config_in_memory_cache

Caches the scheduled-report section of the osquery config in memory, so that Fleet doesn't rebuild it from the database on every config check-in. Disabled by default.

When enabled, the cache holds that section for one minute, keyed by fleet and the `server_settings.discard_reports_data` setting, which reduces database reads on config check-ins. It covers only the `packs` key of the response; the rest of the config is rebuilt on every check-in. It's also used only where it can't change what a host receives: fleets with label-scoped reports (whose configs differ per host) always build from the database.

When disabled, every check-in builds that section from the database.

- Default value: `false`
- Environment variable: `FLEET_OSQUERY_CONFIG_IN_MEMORY_CACHE`
- Config file format:
  ```yaml
  osquery:
    config_in_memory_cache: true
  ```

### osquery_allow_body_auth_fallback

Selects how osquery requests are authenticated.

When `true` (default), the `Authorization: NodeKey` header is ignored entirely and only body-based `node_key` auth is used.

When `false`, the `Authorization: NodeKey` header is required and the body's `node_key` field is not consulted. The HTTP-level pre-auth middleware rejects requests with absent or invalid headers BEFORE the request body is read. On `/api/osquery/carve/block` the same pre-auth additionally enforces that the carve's `host_id` matches the authenticated host.

- Default value: `true`
- Environment variable: `FLEET_OSQUERY_ALLOW_BODY_AUTH_FALLBACK`
- Config file format:
  ```yaml
  osquery:
    allow_body_auth_fallback: false
  ```

### osquery_config_etags

Enables conditional osquery config requests on `/api/osquery/config`. Disabled by default.

When enabled, an agent that sends an `"etag"` field in its config request body receives the config with an `"etag"` key added, and the minimal `{"etag":"ok"}` body when its etag matches the current config. Agents that don't send the field are unaffected either way.

Setting this to `false` is the escape hatch that disables the feature entirely: the request's etag field is ignored, every response is the full config with no `"etag"` key — byte-identical to the behavior before this feature existed for every agent — and no ETag store I/O happens. This is broader than `osquery_redis_config_etags` below, which only disables the Redis short circuit while leaving conditional requests active.

- Default value: `false`
- Environment variable: `FLEET_OSQUERY_CONFIG_ETAGS`
- Config file format:
  ```yaml
  osquery:
    config_etags: false
  ```

### osquery_redis_config_etags

Enables the Redis-backed ETag short circuit for the osquery config endpoint (`/api/osquery/config`). Disabled by default.

When enabled, Fleet stores config ETags in Redis. When an agent's config request body carries an `"etag"` field matching the stored validator, Fleet answers with the minimal `{"etag":"ok"}` body directly from Redis **without building the config** — skipping that request's database reads entirely. Fleets whose config is uniform share one ETag per fleet and platform; fleets with label-scoped reports (whose configs are host-specific) use isolated per-host ETags that are invalidated whenever a host's label results are recorded. Qualifying changes (agent options, features, report schedules, label deletion, fleet changes) invalidate the stored ETags immediately; a short "write fence" window after each change keeps Fleet's in-memory caches from repopulating Redis with stale data.

The short circuit is automatically bypassed — falling back to a normal full config build — when the agent sends no (or an empty) etag, or on any Redis error (the feature fails open and can never block config delivery). Requires Redis; has no effect without it. It also requires `osquery_config_etags` (above): when that is `false`, this option is forced off with a startup warning, and no config ETag Redis traffic occurs at all. Agents that don't send the `"etag"` field receive the config exactly as before this feature existed, with no etag in the response.

When disabled, every config request takes the full-build path, identical to the behavior before this feature existed — use this to A/B test the feature or to rule it out when debugging config delivery.

- Default value: `false`
- Environment variable: `FLEET_OSQUERY_REDIS_CONFIG_ETAGS`
- Config file format:
  ```yaml
  osquery:
    redis_config_etags: false
  ```

## External activity audit logging

> Available in Fleet Premium. Activity information is available for all Fleet Free and Fleet Premium instances using the [Activities API](https://fleetdm.com/docs/using-fleet/rest-api#activities).

Stream Fleet user activities to logs using Fleet's logging plugins. The audit events are logged in an asynchronous fashion. It can take up to 5 minutes for an event to be logged.

### activity_enable_audit_log

This enables/disables the log output for audit events.
See the `activity_audit_log_plugin` option below that specifies the logging destination.

- Default value: `false`
- Environment variable: `FLEET_ACTIVITY_ENABLE_AUDIT_LOG`
- Config file format:
  ```yaml
  activity:
    enable_audit_log: true
  ```

### activity_audit_log_plugin

This is the log output plugin that should be used for audit logs.
This flag only has effect if `activity_enable_audit_log` is set to `true`.

Each plugin has additional configuration options. Please see the configuration section linked below for your logging plugin.

Options are [`filesystem`](#filesystem), [`firehose`](#firehose), [`kinesis`](#kinesis), [`lambda`](#lambda), [`pubsub`](#pubsub), [`kafkarest`](#kafka-rest-proxy-logging), [`nats`](#nats), [`splunk`](#splunk), and `stdout` (no additional configuration needed).

- Default value: `filesystem`
- Environment variable: `FLEET_ACTIVITY_AUDIT_LOG_PLUGIN`
- Config file format:
  ```yaml
  activity:
    audit_log_plugin: firehose
  ```

### activity_fleet_initiated_release_per_minute

Maximum number of hosts whose Fleet-initiated activities (policy automation software installs and script runs, and iOS/iPadOS scheduled app updates) are released for execution per minute. Fleet-initiated activities are queued immediately, but hosts start executing them at this rate, spreading out the software install and script result load when a policy automation fires for many hosts at once (for example, after a policy's query or software is edited). User-initiated activities (self-service installs, admin-run scripts, setup experience) are not affected.

The limit paces how many *idle* hosts start Fleet-initiated work each minute. A host that is already working through its activity queue continues to its next queued activity as each one completes, without waiting for the next release window — including a host a user just acted on (for example, running a script), since a person acting on a host takes precedence over pacing.

Tune this down during recovery or heavy GitOps pushes, or up where rollout speed matters more than load smoothing. Set to `0` to disable the limit and start Fleet-initiated activities immediately.

- Default value: `1000`
- Environment variable: `FLEET_ACTIVITY_FLEET_INITIATED_RELEASE_PER_MINUTE`
- Config file format:
  ```yaml
  activity:
    fleet_initiated_release_per_minute: 500
  ```

## Logging (Fleet server logging)

### logging_debug

Whether or not to enable debug logging.

- Default value: `false`
- Environment variable: `FLEET_LOGGING_DEBUG`
- Config file format:
  ```yaml
  logging:
    debug: true
  ```

### logging_json

Whether or not to log in JSON.

- Default value: `false`
- Environment variable: `FLEET_LOGGING_JSON`
- Config file format:
  ```yaml
  logging:
    json: true
  ```

### logging_disable_banner

Whether or not to log the welcome banner.

- Default value: `false`
- Environment variable: `FLEET_LOGGING_DISABLE_BANNER`
- Config file format:
  ```yaml
  logging:
    disable_banner: true
  ```

### logging_error_retention_period

The amount of time to keep an error. Unique instances of errors are stored temporarily to help
with troubleshooting, this setting controls that duration. Set to 0 to keep them without expiration,
and a negative value to disable storage of errors in Redis.

- Default value: `24h` (1 day)
- Environment variable: `FLEET_LOGGING_ERROR_RETENTION_PERIOD`
- Config file format:
  ```yaml
  logging:
    error_retention_period: 1h
  ```

### logging_enable_topics

A comma-delimited set of log topics to enable. 

In Fleet v4.82.0, a number of API parameters and URLs were deprecated. Starting with version 4.83.0, Fleet server will begin logging warnings when deprecated API parameters or URLs are used. To see the warnings in v4.82.0, enable the `deprecated-field-names` topic using this setting.

- Default value: none
- Environment variable: `FLEET_LOGGING_ENABLE_TOPICS`
- Config file format:
  ```yaml
  logging:
    enable_topics: deprecated-field-names
  ```

### logging_disable_topics

A comma-delimited set of log topics to disable. If a topic is included in both this and the `logging_enable_topics` setting, it will be enabled.

- Default value: none
- Environment variable: `FLEET_LOGGING_DISABLE_TOPICS`
- Config file format:
  ```yaml
  logging:
    disable_topics: deprecated-field-names
  ```

### logging_tracing_enabled

Whether or not to enable tracing. When enabled, the Fleet server exports traces (and, when `logging_otel_logs_enabled` is also set, logs) to an [OpenTelemetry](https://opentelemetry.io/) collector over OTLP.

The export destination and resource attributes are configured through the standard OpenTelemetry SDK environment variables, the most common being:

- `OTEL_EXPORTER_OTLP_ENDPOINT` - the OTLP collector endpoint, e.g. `http://localhost:4317`.
- `OTEL_SERVICE_NAME` - the service name reported with each span (defaults to `fleet`).

See the [OpenTelemetry SDK environment variable reference](https://opentelemetry.io/docs/specs/otel/configuration/sdk-environment-variables/) for the full list, and [Traces](https://fleetdm.com/docs/deploy/reference-architectures#traces) for how Fleet samples traces in production.

- Default value: `false`
- Environment variable: `FLEET_LOGGING_TRACING_ENABLED`
- Config file format:
  ```yaml
  logging:
    tracing_enabled: true
  ```

### logging_otel_logs_enabled

Whether or not to export logs to an OpenTelemetry collector in addition to stderr. Requires `logging_tracing_enabled` to be `true` so that exported log records can be correlated with traces.

- Default value: `false`
- Environment variable: `FLEET_LOGGING_OTEL_LOGS_ENABLED`
- Config file format:
  ```yaml
  logging:
    otel_logs_enabled: true
  ```

## Filesystem

### filesystem_status_log_file

This flag only has effect if `osquery_status_log_plugin` is set to `filesystem` (the default value).

The path which osquery status logs will be logged to.

- Default value: `/tmp/osquery_status`
- Environment variable: `FLEET_FILESYSTEM_STATUS_LOG_FILE`
- Config file format:
  ```yaml
  filesystem:
    status_log_file: /var/log/osquery/status.log
  ```

### filesystem_result_log_file

This flag only has effect if `osquery_result_log_plugin` is set to `filesystem` (the default value).

The path which osquery result logs will be logged to.

- Default value: `/tmp/osquery_result`
- Environment variable: `FLEET_FILESYSTEM_RESULT_LOG_FILE`
- Config file format:
  ```yaml
  filesystem:
    result_log_file: /var/log/osquery/result.log
  ```

### filesystem_audit_log_file

This flag only has effect if `activity_audit_log_plugin` is set to `filesystem` (the default value) and if `activity_enable_audit_log` is set to `true`.

The path which audit logs will be logged to.

- Default value: `/tmp/audit`
- Environment variable: `FLEET_FILESYSTEM_AUDIT_LOG_FILE`
- Config file format:
  ```yaml
  filesystem:
    audit_log_file: /var/log/fleet/audit.log
  ```

### filesystem_enable_log_rotation

This flag only has effect if one of the following is true:
- `osquery_result_log_plugin` or `osquery_status_log_plugin` are set to `filesystem` (the default value).
- `activity_audit_log_plugin` is set to `filesystem` and `activity_enable_audit_log` is set to `true`.

This flag will cause the osquery result and status log files to be automatically
rotated when files reach a size of 500 MB or an age of 28 days.

- Default value: `false`
- Environment variable: `FLEET_FILESYSTEM_ENABLE_LOG_ROTATION`
- Config file format:
  ```yaml
  filesystem:
     enable_log_rotation: true
  ```

### filesystem_enable_log_compression

This flag only has effect if `filesystem_enable_log_rotation` is set to `true`.

This flag will cause the rotated logs to be compressed with gzip.

- Default value: `false`
- Environment variable: `FLEET_FILESYSTEM_ENABLE_LOG_COMPRESSION`
- Config file format:
  ```yaml
  filesystem:
     enable_log_compression: true
  ```

### filesystem_max_size

This flag only has effect if `filesystem_enable_log_rotation` is set to `true`.

Sets the maximum size in megabytes of log files before it gets rotated.

- Default value: `500`
- Environment variable: `FLEET_FILESYSTEM_MAX_SIZE`
- Config file format:
  ```yaml
  filesystem:
     max_size: 100
  ```

### filesystem_max_age

This flag only has effect if `filesystem_enable_log_rotation` is set to `true`.

Sets the maximum age in days to retain old log files before deletion. Setting this
to zero will retain all logs.

- Default value: `28`
- Environment variable: `FLEET_FILESYSTEM_MAX_AGE`
- Config file format:
  ```yaml
  filesystem:
     max_age: 0
  ```

### filesystem_max_backups

This flag only has effect if `filesystem_enable_log_rotation` is set to `true`.

Sets the maximum number of old files to retain before deletion. Setting this
to zero will retain all logs. _Note_ max_age may still cause them to be deleted.

- Default value: `3`
- Environment variable: `FLEET_FILESYSTEM_MAX_BACKUPS`
- Config file format:
  ```yaml
  filesystem:
     max_backups: 0
  ```

## Webhook

To use webhook logging for report results, the following two Fleet config values must *both* be set:

### Set log method to 'webhook' by
- Command line flag: `--osquery_result_log_plugin="webhook"`,
- Environment variable: `FLEET_OSQUERY_RESULT_LOG_PLUGIN="webhook"`, or
- Config file:
  ```yaml
  osquery:
    result_log_plugin: "webhook"
  ```

and

### Set the desired result URL by
- Command line flag: `--webhook_result_url="<target_result_url>"`,
- Environment variable: `FLEET_WEBHOOK_RESULT_URL="<target_result_url>"`, or
- Config file:
  ```yaml
  webhook:
    result_url: "<target_result_url>"
  ```

## Firehose

### firehose_region

This flag only has effect if one of the following is true:
- `osquery_result_log_plugin` or `osquery_status_log_plugin` are set to `firehose`.
- `activity_audit_log_plugin` is set to `firehose` and `activity_enable_audit_log` is set to `true`.

AWS region to use for Firehose connection.

- Default value: none
- Environment variable: `FLEET_FIREHOSE_REGION`
- Config file format:
  ```yaml
  firehose:
    region: ca-central-1
  ```

### firehose_access_key_id

This flag only has effect if one of the following is true:
- `osquery_result_log_plugin` or `osquery_status_log_plugin` are set to `firehose`.
- `activity_audit_log_plugin` is set to `firehose` and `activity_enable_audit_log` is set to `true`.

If `firehose_access_key_id` and `firehose_secret_access_key` are omitted, Fleet will try to use [AWS STS](https://docs.aws.amazon.com/IAM/latest/UserGuide/id_credentials_temp.html) credentials.

AWS access key ID to use for Firehose authentication.

- Default value: none
- Environment variable: `FLEET_FIREHOSE_ACCESS_KEY_ID`
- Config file format:
  ```yaml
  firehose:
    access_key_id: AKIAIOSFODNN7EXAMPLE
  ```

### firehose_secret_access_key

This flag only has effect if one of the following is true:
- `osquery_result_log_plugin` or `osquery_status_log_plugin` are set to `firehose`.
- `activity_audit_log_plugin` is set to `firehose` and `activity_enable_audit_log` is set to `true`.

AWS secret access key to use for Firehose authentication.

- Default value: none
- Environment variable: `FLEET_FIREHOSE_SECRET_ACCESS_KEY`
- Config file format:
  ```yaml
  firehose:
    secret_access_key: wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY
  ```

### firehose_sts_assume_role_arn

This flag only has effect if one of the following is true:
- `osquery_result_log_plugin` or `osquery_status_log_plugin` are set to `firehose`.
- `activity_audit_log_plugin` is set to `firehose` and `activity_enable_audit_log` is set to `true`.

Optionally, when using Identity and Access Management (IAM) authentication, this is the Amazon Resource Name (ARN) of the AWS Security Token Service (STS) role to assume.

If set, Fleet uses IAM authentication instead of basic authentication set by `firehose_access_key_id` and `firehose_secret_access_key`.

- Default value: none
- Environment variable: `FLEET_FIREHOSE_STS_ASSUME_ROLE_ARN`
- Config file format:
  ```yaml
  firehose:
    sts_assume_role_arn: arn:aws:iam::1234567890:role/firehose-role
  ```

### firehose_sts_external_id

This flag only has effect if one of the following is true:
- `osquery_result_log_plugin` or `osquery_status_log_plugin` are set to `firehose`.
- `activity_audit_log_plugin` is set to `firehose` and `activity_enable_audit_log` is set to `true`.

Optionally, if you're using a third-party to manage AWS resources, this is the AWS Security Token Service (STS) External ID to use for IAM authentication. Specify this with `firehose_sts_assume_role_arn`.

- Default value: none
- Environment variable: `FLEET_FIREHOSE_STS_EXTERNAL_ID`
- Config file format:
  ```yaml
  firehose:
    sts_external_id: your_unique_id
  ```

### firehose_status_stream

This flag only has effect if `osquery_status_log_plugin` is set to `firehose`.

Name of the Firehose stream to write osquery status logs received from clients.

- Default value: none
- Environment variable: `FLEET_FIREHOSE_STATUS_STREAM`
- Config file format:
  ```yaml
  firehose:
    status_stream: osquery_status
  ```

The IAM role used to send to Firehose must allow the following permissions on
the stream listed:

- `firehose:DescribeDeliveryStream`
- `firehose:PutRecordBatch`

### firehose_result_stream

This flag only has effect if `osquery_result_log_plugin` is set to `firehose`.

Name of the Firehose stream to write osquery result logs received from clients.

- Default value: none
- Environment variable: `FLEET_FIREHOSE_RESULT_STREAM`
- Config file format:
  ```yaml
  firehose:
    result_stream: osquery_result
  ```

The IAM role used to send to Firehose must allow the following permissions on
the stream listed:

- `firehose:DescribeDeliveryStream`
- `firehose:PutRecordBatch`

### firehose_audit_stream

This flag only has effect if `activity_audit_log_plugin` is set to `firehose`.

Name of the Firehose stream to audit logs.

- Default value: none
- Environment variable: `FLEET_FIREHOSE_AUDIT_STREAM`
- Config file format:
  ```yaml
  firehose:
    audit_stream: fleet_audit
  ```

The IAM role used to send to Firehose must allow the following permissions on
the stream listed:

- `firehose:DescribeDeliveryStream`
- `firehose:PutRecordBatch`

## Kinesis

### kinesis_region

This flag only has effect if one of the following is true:
- `osquery_result_log_plugin` or `osquery_status_log_plugin` are set to `kinesis`.
- `activity_audit_log_plugin` is set to `kinesis` and `activity_enable_audit_log` is set to `true`.

AWS region to use for Kinesis connection

- Default value: none
- Environment variable: `FLEET_KINESIS_REGION`
- Config file format:
  ```yaml
  kinesis:
    region: ca-central-1
  ```

### kinesis_access_key_id

This flag only has effect if one of the following is true:
- `osquery_result_log_plugin` or `osquery_status_log_plugin` are set to `kinesis`.
- `activity_audit_log_plugin` is set to `kinesis` and `activity_enable_audit_log` is set to `true`.

If `kinesis_access_key_id` and `kinesis_secret_access_key` are omitted, Fleet
will try to use
[AWS STS](https://docs.aws.amazon.com/IAM/latest/UserGuide/id_credentials_temp.html)
credentials.

AWS access key ID to use for Kinesis authentication.

- Default value: none
- Environment variable: `FLEET_KINESIS_ACCESS_KEY_ID`
- Config file format:
  ```yaml
  kinesis:
    access_key_id: AKIAIOSFODNN7EXAMPLE
  ```

### kinesis_secret_access_key

This flag only has effect if one of the following is true:
- `osquery_result_log_plugin` or `osquery_status_log_plugin` are set to `kinesis`.
- `activity_audit_log_plugin` is set to `kinesis` and `activity_enable_audit_log` is set to `true`.

AWS secret access key to use for Kinesis authentication.

- Default value: none
- Environment variable: `FLEET_KINESIS_SECRET_ACCESS_KEY`
- Config file format:
  ```yaml
  kinesis:
    secret_access_key: wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY
  ```

### kinesis_sts_assume_role_arn

This flag only has effect if one of the following is true:
- `osquery_result_log_plugin` or `osquery_status_log_plugin` are set to `kinesis`.
- `activity_audit_log_plugin` is set to `kinesis` and `activity_enable_audit_log` is set to `true`.

Optionally, when using Identity and Access Management (IAM) authentication, this is the Amazon Resource Name (ARN) of the AWS Security Token Service (STS) role to assume.

If set, Fleet uses AWS IAM authentication instead of basic authentication set by `kinesis_access_key_id` and `kinesis_secret_access_key`.

- Default value: none
- Environment variable: `FLEET_KINESIS_STS_ASSUME_ROLE_ARN`
- Config file format:
  ```yaml
  kinesis:
    sts_assume_role_arn: arn:aws:iam::1234567890:role/kinesis-role
  ```

### kinesis_sts_external_id

This flag only has effect if one of the following is true:
- `osquery_result_log_plugin` or `osquery_status_log_plugin` are set to `kinesis`.
- `activity_audit_log_plugin` is set to `kinesis` and `activity_enable_audit_log` is set to `true`.

Optionally, if you're using a third-party to manage AWS resources, this is the AWS Security Token Service (STS) External ID to use for IAM authentication. Specify this with `kinesis_sts_assume_role_arn`.

- Default value: none
- Environment variable: `FLEET_KINESIS_STS_EXTERNAL_ID`
- Config file format:
  ```yaml
  kinesis:
    sts_external_id: your_unique_id
  ```

### kinesis_status_stream

This flag only has effect if `osquery_status_log_plugin` is set to `kinesis`.

Name of the Kinesis stream to write osquery status logs received from clients.

- Default value: none
- Environment variable: `FLEET_KINESIS_STATUS_STREAM`
- Config file format:
  ```yaml
  kinesis:
    status_stream: osquery_status
  ```

The IAM role used to send to Kinesis must allow the following permissions on
the stream listed:

- `kinesis:DescribeStream`
- `kinesis:PutRecords`

### kinesis_result_stream

This flag only has effect if `osquery_result_log_plugin` is set to `kinesis`.

Name of the Kinesis stream to write osquery result logs received from clients.

- Default value: none
- Environment variable: `FLEET_KINESIS_RESULT_STREAM`
- Config file format:
  ```yaml
  kinesis:
    result_stream: osquery_result
  ```

The IAM role used to send to Kinesis must allow the following permissions on
the stream listed:

- `kinesis:DescribeStream`
- `kinesis:PutRecords`

### kinesis_audit_stream

This flag only has effect if `activity_audit_log_plugin` is set to `kinesis`.

Name of the Kinesis stream to write audit logs.

- Default value: none
- Environment variable: `FLEET_KINESIS_AUDIT_STREAM`
- Config file format:
  ```yaml
  kinesis:
    audit_stream: fleet_audit
  ```

The IAM role used to send to Kinesis must allow the following permissions on
the stream listed:

- `kinesis:DescribeStream`
- `kinesis:PutRecords`

## Lambda

### lambda_region

This flag only has effect if one of the following is true:
- `osquery_result_log_plugin` or `osquery_status_log_plugin` are set to `lambda`.
- `activity_audit_log_plugin` is set to `lambda` and `activity_enable_audit_log` is set to `true`.

AWS region to use for Lambda connection.

- Default value: none
- Environment variable: `FLEET_LAMBDA_REGION`
- Config file format:
  ```yaml
  lambda:
    region: ca-central-1
  ```

### lambda_access_key_id

This flag only has effect if one of the following is true:
- `osquery_result_log_plugin` or `osquery_status_log_plugin` are set to `lambda`.
- `activity_audit_log_plugin` is set to `lambda` and `activity_enable_audit_log` is set to `true`.

If `lambda_access_key_id` and `lambda_secret_access_key` are omitted, Fleet
will try to use
[AWS STS](https://docs.aws.amazon.com/IAM/latest/UserGuide/id_credentials_temp.html)
credentials.

AWS access key ID to use for Lambda authentication.

- Default value: none
- Environment variable: `FLEET_LAMBDA_ACCESS_KEY_ID`
- Config file format:
  ```yaml
  lambda:
    access_key_id: AKIAIOSFODNN7EXAMPLE
  ```

### lambda_secret_access_key

This flag only has effect if one of the following is true:
- `osquery_result_log_plugin` or `osquery_status_log_plugin` are set to `lambda`.
- `activity_audit_log_plugin` is set to `lambda` and `activity_enable_audit_log` is set to `true`.

AWS secret access key to use for Lambda authentication.

- Default value: none
- Environment variable: `FLEET_LAMBDA_SECRET_ACCESS_KEY`
- Config file format:
  ```yaml
  lambda:
    secret_access_key: wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY
  ```

### lambda_sts_assume_role_arn

This flag only has effect if one of the following is true:
- `osquery_result_log_plugin` or `osquery_status_log_plugin` are set to `lambda`.
- `activity_audit_log_plugin` is set to `lambda` and `activity_enable_audit_log` is set to `true`.

Optionally, when using Identity and Access Management (IAM) authentication, this is the Amazon Resource Name (ARN) of the AWS Security Token Service (STS) role to assume.


If set, Fleet uses AWS IAM authentication instead of basic authentication set by `lambda_access_key_id` and `lambda_secret_access_key`.

- Default value: none
- Environment variable: `FLEET_LAMBDA_STS_ASSUME_ROLE_ARN`
- Config file format:
  ```yaml
  lambda:
    sts_assume_role_arn: arn:aws:iam::1234567890:role/lambda-role
  ```

### lambda_sts_external_id

This flag only has effect if one of the following is true:
- `osquery_result_log_plugin` or `osquery_status_log_plugin` are set to `lambda`.
- `activity_audit_log_plugin` is set to `lambda` and `activity_enable_audit_log` is set to `true`.

Optionally, if you're using a third-party to manage AWS resources, this is the AWS Security Token Service (STS) External ID to use for IAM authentication. Specify this with `lambda_sts_assume_role_arn`.

- Default value: none
- Environment variable: `FLEET_LAMBDA_STS_EXTERNAL_ID`
- Config file format:
  ```yaml
  lambda:
    sts_external_id: your_unique_id
  ```

### lambda_status_function

This flag only has effect if `osquery_status_log_plugin` is set to `lambda`.

Name of the Lambda function to write osquery status logs received from clients.

- Default value: none
- Environment variable: `FLEET_LAMBDA_STATUS_FUNCTION`
- Config file format:
  ```yaml
  lambda:
    status_function: statusFunction
  ```

The IAM role used to send to Lambda must allow the following permissions on
the function listed:

- `lambda:InvokeFunction`

### lambda_result_function

This flag only has effect if `osquery_result_log_plugin` is set to `lambda`.

Name of the Lambda function to write osquery result logs received from clients.

- Default value: none
- Environment variable: `FLEET_LAMBDA_RESULT_FUNCTION`
- Config file format:
  ```yaml
  lambda:
    result_function: resultFunction
  ```

The IAM role used to send to Lambda must allow the following permissions on
the function listed:

- `lambda:InvokeFunction`

### lambda_audit_function

This flag only has effect if `activity_audit_log_plugin` is set to `lambda`.

Name of the Lambda function to write audit logs.

- Default value: none
- Environment variable: `FLEET_LAMBDA_AUDIT_FUNCTION`
- Config file format:
  ```yaml
  lambda:
    audit_function: auditFunction
  ```

The IAM role used to send to Lambda must allow the following permissions on
the function listed:

- `lambda:InvokeFunction`

## PubSub

### pubsub_project

This flag only has effect if one of the following is true:
- `osquery_result_log_plugin` or `osquery_status_log_plugin` are set to `pubsub`.
- `activity_audit_log_plugin` is set to `pubsub` and `activity_enable_audit_log` is set to `true`.

The identifier of the Google Cloud project containing the pubsub topics to
publish logs to.

Note that the pubsub plugin uses [Application Default Credentials (ADCs)](https://cloud.google.com/docs/authentication/production)
for authentication with the service.

- Default value: none
- Environment variable: `FLEET_PUBSUB_PROJECT`
- Config file format:
  ```yaml
  pubsub:
    project: my-gcp-project
  ```

### pubsub_result_topic

This flag only has effect if `osquery_result_log_plugin` is set to `pubsub`.

The identifier of the pubsub topic that client results will be published to.

- Default value: none
- Environment variable: `FLEET_PUBSUB_RESULT_TOPIC`
- Config file format:
  ```yaml
  pubsub:
    result_topic: osquery_result
  ```

### pubsub_status_topic

This flag only has effect if `osquery_status_log_plugin` is set to `pubsub`.

The identifier of the pubsub topic that osquery status logs will be published to.

- Default value: none
- Environment variable: `FLEET_PUBSUB_STATUS_TOPIC`
- Config file format:
  ```yaml
  pubsub:
    status_topic: osquery_status
  ```

### pubsub_audit_topic

This flag only has effect if `osquery_audit_log_plugin` is set to `pubsub`.

The identifier of the pubsub topic that client results will be published to.

- Default value: none
- Environment variable: `FLEET_PUBSUB_AUDIT_TOPIC`
- Config file format:
  ```yaml
  pubsub:
    audit_topic: fleet_audit
  ```

### pubsub_add_attributes

This flag only has effect if `osquery_status_log_plugin` is set to `pubsub`.

Add Pub/Sub attributes to messages. When enabled, the plugin parses the osquery result
messages, and adds the following Pub/Sub message attributes:

- `name` - the `name` attribute from the message body
- `timestamp` - the `unixTime` attribute from the message body, converted to rfc3339 format
- Each decoration from the message

This feature is useful when combined with [subscription filters](https://cloud.google.com/pubsub/docs/filtering).

- Default value: false
- Environment variable: `FLEET_PUBSUB_ADD_ATTRIBUTES`
- Config file format:
  ```yaml
  pubsub:
    add_attributes: true
  ```

## Kafka REST Proxy logging

### kafkarest_proxyhost

This flag only has effect if one of the following is true:
- `osquery_result_log_plugin` or `osquery_status_log_plugin` are set to `kafkarest`.
- `activity_audit_log_plugin` is set to `kafkarest` and `activity_enable_audit_log` is set to `true`.

The URL of the host which to check for the topic existence and post messages to the specified topic.

- Default value: none
- Environment variable: `FLEET_KAFKAREST_PROXYHOST`
- Config file format:
  ```yaml
  kafkarest:
    proxyhost: "https://localhost:8443"
  ```

### kafkarest_status_topic

This flag only has effect if `osquery_status_log_plugin` is set to `kafkarest`.

The identifier of the kafka topic that osquery status logs will be published to.

- Default value: none
- Environment variable: `FLEET_KAFKAREST_STATUS_TOPIC`
- Config file format:
  ```yaml
  kafkarest:
    status_topic: osquery_status
  ```

### kafkarest_result_topic

This flag only has effect if `osquery_result_log_plugin` is set to `kafkarest`.

The identifier of the kafka topic that osquery result logs will be published to.

- Default value: none
- Environment variable: `FLEET_KAFKAREST_RESULT_TOPIC`
- Config file format:
  ```yaml
  kafkarest:
    result_topic: osquery_result
  ```

### kafkarest_audit_topic

This flag only has effect if `osquery_audit_log_plugin` is set to `kafkarest`.

The identifier of the kafka topic that audit logs will be published to.

- Default value: none
- Environment variable: `FLEET_KAFKAREST_AUDIT_TOPIC`
- Config file format:
  ```yaml
  kafkarest:
    audit_topic: fleet_audit
  ```

### kafkarest_timeout

This flag only has effect if one of the following is true:
- `osquery_result_log_plugin` or `osquery_status_log_plugin` are set to `kafkarest`.
- `activity_audit_log_plugin` is set to `kafkarest` and `activity_enable_audit_log` is set to `true`.

The timeout value for the http post attempt. Value is in units of seconds.

- Default value: 5
- Environment variable: `FLEET_KAFKAREST_TIMEOUT`
- Config file format:
  ```yaml
  kafkarest:
    timeout: 5
  ```

### kafkarest_content_type_value

This flag only has effect if one of the following is true:
- `osquery_result_log_plugin` or `osquery_status_log_plugin` are set to `kafkarest`.
- `activity_audit_log_plugin` is set to `kafkarest` and `activity_enable_audit_log` is set to `true`.

The value of the Content-Type header to use in [Kafka REST Proxy API calls](https://docs.confluent.io/platform/current/kafka-rest/api.html#content-types). _Note: only JSON format is supported_

- Default value: application/vnd.kafka.json.v1+json
- Environment variable: `FLEET_KAFKAREST_CONTENT_TYPE_VALUE`
- Config file format:
  ```yaml
  kafkarest:
    content_type_value: application/vnd.kafka.json.v2+json
  ```

## NATS

NATS subject configuration options (`nats_status_subject`, `nats_result_subject`,
and `nats_audit_subject`) support dynamic subject generation using templates.
Subjects can be constant strings, or templates containing expressions enclosed
in curly braces (`{...}`).

Template expressions are evaluated using [expr](https://expr-lang.org/) and have
access to the log data via the `log` variable. Fields can be accessed using dot
notation, such as `log.name` and `log.decorations.host_uuid`.

Values are inserted into the subject as they are. NATS splits subjects on `.`,
treats `*` and `>` as wildcards, and rejects subjects with whitespace, so a value
containing these characters changes the subject or prevents the log from being
published. To route by host, use `log.decorations.host_uuid` rather than
`log.decorations.hostname`: hostnames often contain dots (`laptop.local`) and
change when a host is renamed. Values reported by hosts, such as hostname and
host UUID, can be set by anyone with administrator access to the host, so don't
rely on them to prove which host sent a log.

#### Example log
```json
{
  "action": "snapshot",
  "decorations": {
    "host_uuid": "85c1244f-9176-2445-8ceb-d6569dc1b417",
    "hostname": "webserver"
  },
  "name": "pack/Global/Running processes",
  "snapshot": [
    {"pid": "1234", "name": "nginx", "cmdline": "/usr/sbin/nginx"}
  ]
}
```

#### Example subject templates
| Description          | Template                                                            | Result                                                  |
|----------------------|---------------------------------------------------------------------|---------------------------------------------------------|
| Route by host        | `results.{log.decorations.host_uuid}`                               | `results.85c1244f-9176-2445-8ceb-d6569dc1b417`          |
| Extract report name  | `results.{log.name \| split("/") \| last() \| replace(" ", "_")}`   | `results.Running_processes`                             |
| Action and host      | `results.{log.action}.{log.decorations.host_uuid}`                  | `results.snapshot.85c1244f-9176-2445-8ceb-d6569dc1b417` |

### nats_server

This flag only has effect if one of the following is true:
- `osquery_result_log_plugin` or `osquery_status_log_plugin` are set to `nats`.
- `activity_audit_log_plugin` is set to `nats` and `activity_enable_audit_log` is set to `true`.

The URL of the NATS server to connect to for publishing logs.

- Default value: none
- Environment variable: `FLEET_NATS_SERVER`
- Config file format:
  ```yaml
  nats:
    server: nats://localhost:4222
  ```

### nats_status_subject

This flag only has effect if `osquery_status_log_plugin` is set to `nats`.

The NATS subject that osquery status logs will be published to.

- Default value: none
- Environment variable: `FLEET_NATS_STATUS_SUBJECT`
- Config file format:
  ```yaml
  nats:
    status_subject: osquery_status
  ```

### nats_result_subject

This flag only has effect if `osquery_result_log_plugin` is set to `nats`.

The NATS subject that osquery result logs will be published to.

- Default value: none
- Environment variable: `FLEET_NATS_RESULT_SUBJECT`
- Config file format:
  ```yaml
  nats:
    result_subject: osquery_result
  ```

### nats_audit_subject

This flag only has effect if `activity_audit_log_plugin` is set to `nats`.

The NATS subject that audit logs will be published to.

- Default value: none
- Environment variable: `FLEET_NATS_AUDIT_SUBJECT`
- Config file format:
  ```yaml
  nats:
    audit_subject: fleet_audit
  ```

### nats_cred_file

This flag only has effect if one of the following is true:
- `osquery_result_log_plugin` or `osquery_status_log_plugin` are set to `nats`.
- `activity_audit_log_plugin` is set to `nats` and `activity_enable_audit_log` is set to `true`.

Path to the NATS [credentials file](https://docs.nats.io/using-nats/developer/connecting/creds) for authentication. Cannot be used together with `nats_nkey_file`.

- Default value: none
- Environment variable: `FLEET_NATS_CRED_FILE`
- Config file format:
  ```yaml
  nats:
    cred_file: /path/to/nats.creds
  ```

### nats_nkey_file

This flag only has effect if one of the following is true:
- `osquery_result_log_plugin` or `osquery_status_log_plugin` are set to `nats`.
- `activity_audit_log_plugin` is set to `nats` and `activity_enable_audit_log` is set to `true`.

Path to the NATS [NKey seed file](https://docs.nats.io/using-nats/developer/connecting/nkey) for authentication. Cannot be used together with `nats_cred_file`.

- Default value: none
- Environment variable: `FLEET_NATS_NKEY_FILE`
- Config file format:
  ```yaml
  nats:
    nkey_file: /path/to/nats.nk
  ```

### nats_tls_client_crt_file

This flag only has effect if one of the following is true:
- `osquery_result_log_plugin` or `osquery_status_log_plugin` are set to `nats`.
- `activity_audit_log_plugin` is set to `nats` and `activity_enable_audit_log` is set to `true`.

Path to the TLS client certificate file for NATS connection. Must be used together with `nats_tls_client_key_file`.

- Default value: none
- Environment variable: `FLEET_NATS_TLS_CLIENT_CRT_FILE`
- Config file format:
  ```yaml
  nats:
    tls_client_crt_file: /path/to/client.crt
  ```

### nats_tls_client_key_file

This flag only has effect if one of the following is true:
- `osquery_result_log_plugin` or `osquery_status_log_plugin` are set to `nats`.
- `activity_audit_log_plugin` is set to `nats` and `activity_enable_audit_log` is set to `true`.

Path to the TLS client key file for NATS connection. Must be used together with `nats_tls_client_crt_file`.

- Default value: none
- Environment variable: `FLEET_NATS_TLS_CLIENT_KEY_FILE`
- Config file format:
  ```yaml
  nats:
    tls_client_key_file: /path/to/client.key
  ```

### nats_ca_crt_file

This flag only has effect if one of the following is true:
- `osquery_result_log_plugin` or `osquery_status_log_plugin` are set to `nats`.
- `activity_audit_log_plugin` is set to `nats` and `activity_enable_audit_log` is set to `true`.

Path to the CA certificate file for verifying the NATS server certificate.

- Default value: none
- Environment variable: `FLEET_NATS_CA_CRT_FILE`
- Config file format:
  ```yaml
  nats:
    ca_crt_file: /path/to/ca.crt
  ```

### nats_compression

This flag only has effect if one of the following is true:
- `osquery_result_log_plugin` or `osquery_status_log_plugin` are set to `nats`.
- `activity_audit_log_plugin` is set to `nats` and `activity_enable_audit_log` is set to `true`.

Compression algorithm to use for log payloads before publishing to NATS. Supported values are `gzip`, `snappy`, and `zstd`. When not specified, logs are published uncompressed.

- Default value: none (no compression)
- Environment variable: `FLEET_NATS_COMPRESSION`
- Config file format:
  ```yaml
  nats:
    compression: gzip
  ```

### nats_jetstream

This flag only has effect if one of the following is true:
- `osquery_result_log_plugin` or `osquery_status_log_plugin` are set to `nats`.
- `activity_audit_log_plugin` is set to `nats` and `activity_enable_audit_log` is set to `true`.

Enable NATS JetStream for log publishing. When enabled, logs are published using JetStream instead of core NATS.

- Default value: false
- Environment variable: `FLEET_NATS_JETSTREAM`
- Config file format:
  ```yaml
  nats:
    jetstream: true
  ```

### nats_timeout

This flag only has effect if one of the following is true:
- `osquery_result_log_plugin` or `osquery_status_log_plugin` are set to `nats`.
- `activity_audit_log_plugin` is set to `nats` and `activity_enable_audit_log` is set to `true`.

Timeout for NATS publish operations.

- Default value: `30s`
- Environment variable: `FLEET_NATS_TIMEOUT`
- Config file format:
  ```yaml
  nats:
    timeout: 1m
  ```

## Splunk

Fleet can send osquery logs directly to Splunk via the [HTTP Event Collector (HEC)](https://docs.splunk.com/Documentation/Splunk/latest/Data/UsetheHTTPEventCollector) endpoint.

> Fleet doesn't validate `splunk_url` or `splunk_token` at startup. If either is wrong, errors appear in the Fleet server logs when Fleet tries to send logs to Splunk.

### splunk_url

This flag only has effect if one of the following is true:
- `osquery_result_log_plugin` or `osquery_status_log_plugin` are set to `splunk`.
- `activity_audit_log_plugin` is set to `splunk` and `activity_enable_audit_log` is set to `true`.

The base URL of the Splunk HEC endpoint (e.g. `https://splunk.example.com:8088`).

- Default value: none
- Environment variable: `FLEET_SPLUNK_URL`
- Config file format:
  ```yaml
  splunk:
    url: https://splunk.example.com:8088
  ```

### splunk_token

This flag only has effect if one of the following is true:
- `osquery_result_log_plugin` or `osquery_status_log_plugin` are set to `splunk`.
- `activity_audit_log_plugin` is set to `splunk` and `activity_enable_audit_log` is set to `true`.

The HEC authentication token.

- Default value: none
- Environment variable: `FLEET_SPLUNK_TOKEN`
- Config file format:
  ```yaml
  splunk:
    token: your-hec-token
  ```

### splunk_index

This flag only has effect if one of the following is true:
- `osquery_result_log_plugin` or `osquery_status_log_plugin` are set to `splunk`.
- `activity_audit_log_plugin` is set to `splunk` and `activity_enable_audit_log` is set to `true`.

The Splunk index to send events to. If empty, the HEC token's default index is used.

- Default value: none
- Environment variable: `FLEET_SPLUNK_INDEX`
- Config file format:
  ```yaml
  splunk:
    index: main
  ```

### splunk_source

This flag only has effect if one of the following is true:
- `osquery_result_log_plugin` or `osquery_status_log_plugin` are set to `splunk`.
- `activity_audit_log_plugin` is set to `splunk` and `activity_enable_audit_log` is set to `true`.

The source value for events sent to Splunk. If empty, the HEC token's default source is used.

- Default value: none
- Environment variable: `FLEET_SPLUNK_SOURCE`
- Config file format:
  ```yaml
  splunk:
    source: fleet
  ```

### splunk_source_type

This flag only has effect if one of the following is true:
- `osquery_result_log_plugin` or `osquery_status_log_plugin` are set to `splunk`.
- `activity_audit_log_plugin` is set to `splunk` and `activity_enable_audit_log` is set to `true`.

The sourcetype value for events sent to Splunk. If empty, the HEC token's default sourcetype is used.

- Default value: none
- Environment variable: `FLEET_SPLUNK_SOURCE_TYPE`
- Config file format:
  ```yaml
  splunk:
    source_type: fleet:json
  ```

### splunk_insecure_skip_verify

This flag only has effect if one of the following is true:
- `osquery_result_log_plugin` or `osquery_status_log_plugin` are set to `splunk`.
- `activity_audit_log_plugin` is set to `splunk` and `activity_enable_audit_log` is set to `true`.

Skip TLS certificate verification when connecting to the Splunk HEC endpoint. Useful for development environments with self-signed certificates.

- Default value: `false`
- Environment variable: `FLEET_SPLUNK_INSECURE_SKIP_VERIFY`
- Config file format:
  ```yaml
  splunk:
    insecure_skip_verify: true
  ```

## Email backend

By default, the SMTP backend is enabled and no additional configuration is required on the server settings. You can configure
SMTP through the [Fleet console UI](https://fleetdm.com/docs/using-fleet/configuration-files#smtp-settings). However, you can also
configure Fleet to use AWS SES natively rather than through SMTP.

A configured email backend is required for sending user invites, resetting passwords, verifying user email address changes,
and multi-factor authentication within Fleet (without using an SSO identity provider).

### backend

Enable SES support for Fleet. You must also configure the ses configurations such as `ses.source_arn`

````yaml
email:
  backend: ses
````

## SES

The following configurations only have an effect if SES email backend is enabled `FLEET_EMAIL_BACKEND=ses`.

### ses_region

This flag only has effect if `email.backend` or `FLEET_EMAIL_BACKEND` is set to `ses`.

AWS region to use for SES connection.

- Default value: none
- Environment variable: `FLEET_SES_REGION`
- Config file format:
  ```yaml
  ses:
    region: us-east-2
  ```

### ses_access_key_id

This flag only has effect if `email.backend` or `FLEET_EMAIL_BACKEND` is set to `ses`.

If `ses_access_key_id` and `ses_secret_access_key` are omitted, Fleet
will try to use
[AWS STS](https://docs.aws.amazon.com/IAM/latest/UserGuide/id_credentials_temp.html)
credentials.

AWS access key ID to use for Lambda authentication.

- Default value: none
- Environment variable: `FLEET_SES_ACCESS_KEY_ID`
- Config file format:
  ```yaml
  ses:
    access_key_id: AKIAIOSFODNN7EXAMPLE
  ```

### ses_secret_access_key

This flag only has effect if `email.backend` or `FLEET_EMAIL_BACKEND` is set to `ses`.

If `ses_access_key_id` and `ses_secret_access_key` are omitted, Fleet
will try to use
[AWS STS](https://docs.aws.amazon.com/IAM/latest/UserGuide/id_credentials_temp.html)
credentials.

AWS secret access key to use for SES authentication.

- Default value: none
- Environment variable: `FLEET_SES_SECRET_ACCESS_KEY`
- Config file format:
  ```yaml
  ses:
    secret_access_key: wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY
  ```

### ses_source_arn

This flag only has effect if `email.backend` or `FLEET_EMAIL_BACKEND` is set to `ses`. This configuration **is
required** when using the SES email backend.

Optionally, when using Identity and Access Management (IAM) authentication, this is the Amazon Resource Name (ARN) of the identity that is associated with the sending authorization policy that permits you to send for the email address specified in the Source parameter of SendRawEmail.

If set, Fleet uses AWS Identity and Access Management (IAM) authentication instead of basic authentication set by `ses_access_key_id` and `ses_secret_access_key`.

- Default value: none
- Environment variable: `FLEET_SES_SOURCE_ARN`
- Config file format:
  ```yaml
  ses:
    ses_source_arn: arn:aws:ses:us-east-1:123456789012:identity/example.com
  ```

### ses_sender_domain

This flag only has effect if `email.backend` or `FLEET_EMAIL_BACKEND` is set to `ses`.

Optionally set the domain used in the `From` address for SES emails. When configured, Fleet sends mail as `do-not-reply@<domain>`. If omitted, Fleet keeps the current behavior and uses the hostname from `server_settings.server_url`.

- Default value: none
- Environment variable: `FLEET_SES_SENDER_DOMAIN`
- Config file format:
  ```yaml
  ses:
    sender_domain: notifications.example.com
  ```

### ses_sts_assume_role_arn

This flag only has effect if `email.backend` or `FLEET_EMAIL_BACKEND` is set to `ses`.

Optionally, when using Identity and Access Management (IAM) authentication, this is the Amazon Resource Name (ARN) of the AWS Security Token Service (STS) role to assume.

- Default value: none
- Environment variable: `FLEET_SES_STS_ASSUME_ROLE_ARN`
- Config file format:
  ```yaml
  ses:
    sts_assume_role_arn: arn:aws:iam::1234567890:role/ses-role
  ```

### ses_sts_external_id

This flag only has effect if `email.backend` or `FLEET_EMAIL_BACKEND` is set to `ses`.

Optionally, if you're using a third-party to manage AWS resources, this is the AWS Security Token Service (STS) External ID to use for IAM authentication. Specify this with `ses_source_arn` and `ses_sts_assume_role_arn`.


- Default value: none
- Environment variable: `FLEET_SES_STS_EXTERNAL_ID`
- Config file format:
  ```yaml
  ses:
    sts_external_id: your_unique_id
  ```

## S3

> If you're hosting Fleet on Render (or any service that doesn't offer S3-compatible storage and is not a multi-container deployment) or building Fleet locally, use the `FLEET_SOFTWARE_INSTALLER_STORE_DIR` environment variable (no YAML or flag equivalent) to store software installers and bootstrap packages on local disk instead. If you're hosting Fleet in AWS, GCP or any other large-scale deployment, use an S3 compatible object store (below) because local storage won't work for multi-container deployments.

### s3_software_installers_bucket

*Available in Fleet Premium.*

Name of the S3 bucket for storing software and bootstrap package.

- Default value: none
- Environment variable: `FLEET_S3_SOFTWARE_INSTALLERS_BUCKET`
- Config file format:
  ```yaml
  s3:
    software_installers_bucket: some-bucket
  ```

### s3_software_installers_prefix

*Available in Fleet Premium.*

Prefix to prepend to software.

- Default value: none
- Environment variable: `FLEET_S3_SOFTWARE_INSTALLERS_PREFIX`
- Config file format:
  ```yaml
  s3:
    software_installers_prefix: prefix-here/
  ```

### s3_software_installers_access_key_id

*Available in Fleet Premium.*

AWS access key ID to use for S3 authentication.

If `s3_access_key_id` and `s3_secret_access_key` are omitted, Fleet will try to use
[the default credential provider chain](https://docs.aws.amazon.com/sdk-for-go/v1/developer-guide/configuring-sdk.html#specifying-credentials).

The IAM identity used in this context must be allowed to perform the following actions on the bucket: `s3:PutObject`, `s3:GetObject`, `s3:ListMultipartUploadParts`, `s3:ListBucket`, `s3:GetBucketLocation`.

- Default value: none
- Environment variable: `FLEET_S3_SOFTWARE_INSTALLERS_ACCESS_KEY_ID`
- Config file format:
  ```yaml
  s3:
    software_installers_access_key_id: AKIAIOSFODNN7EXAMPLE
  ```

### s3_software_installers_secret_access_key

*Available in Fleet Premium.*

AWS secret access key to use for S3 authentication.

- Default value: none
- Environment variable: `FLEET_S3_SOFTWARE_INSTALLERS_SECRET_ACCESS_KEY`
- Config file format:
  ```yaml
  s3:
    software_installers_secret_access_key: wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY
  ```

### s3_software_installers_sts_assume_role_arn

*Available in Fleet Premium.*

Optionally, when using Identity and Access Management (IAM) authentication, this is the Amazon Resource Name (ARN) of the AWS Security Token Service (STS) role to assume.

If set, Fleet uses AWS Identity and Access Management (IAM) authentication instead of basic authentication set by `s3_software_installers_access_key_id` and `s3_software_installers_secret_access_key`.

- Default value: none
- Environment variable: `FLEET_S3_SOFTWARE_INSTALLERS_STS_ASSUME_ROLE_ARN`
- Config file format:
  ```yaml
  s3:
    software_installers_sts_assume_role_arn: arn:aws:iam::1234567890:role/some-s3-role
  ```

### s3_software_installers_sts_external_id

*Available in Fleet Premium.*

Optionally, if you're using a third-party to manage AWS resources, this is the AWS Security Token Service (STS) External ID to use for IAM authentication. Specify this with `s3_software_installers_sts_assume_role_arn`.

- Default value: none
- Environment variable: `FLEET_S3_SOFTWARE_INSTALLERS_STS_EXTERNAL_ID`
- Config file format:
  ```yaml
  s3:
   software_installers_sts_external_id: your_unique_id
  ```

### s3_software_installers_gcs_iam_auth

When `true`, Fleet uses Google Application Default Credentials (ADC) bearer tokens for
authentication against Google Cloud Storage's S3-compatible endpoint instead of S3 HMAC keys.

Use this only with `s3_software_installers_endpoint_url` set to `https://storage.googleapis.com`.
This is incompatible with `s3_software_installers_access_key_id`,
`s3_software_installers_secret_access_key`, and `s3_software_installers_sts_assume_role_arn`.

On GCE, GKE, or Cloud Run, ADC typically resolves to the runtime workload identity (metadata server).

- Default value: false
- Environment variable: `FLEET_S3_SOFTWARE_INSTALLERS_GCS_IAM_AUTH`
- Config file format:
  ```yaml
  s3:
    software_installers_gcs_iam_auth: true
  ```

### s3_software_installers_endpoint_url

*Available in Fleet Premium.*

AWS S3 Endpoint URL. Override when using a different S3 compatible object storage backend (such as RustFS),
or running S3 locally with localstack. Leave this blank to use the default S3 service endpoint.

> Setting `s3_software_installers_endpoint_url` overrides the endpoint for **all** AWS API calls (not just S3), breaking IAM Roles for Service Accounts (IRSA) and other token-based IAM authentication. If you use IRSA on Amazon Elastic Kubernetes Service (EKS) or Elastic Container Service (ECS) task roles, do not set this. Use `s3_software_installers_region` instead.

- Default value: none
- Environment variable: `FLEET_S3_SOFTWARE_INSTALLERS_ENDPOINT_URL`
- Config file format:
  ```yaml
  s3:
    software_installers_endpoint_url: http://localhost:9000
  ```

### s3_software_installers_force_s3_path_style

*Available in Fleet Premium.*

AWS S3 Force S3 Path Style. Set this to `true` to force the request to use path-style addressing,
i.e., `http://s3.amazonaws.com/BUCKET/KEY`. By default, the S3 client
will use [virtual hosted bucket addressing](http://docs.aws.amazon.com/AmazonS3/latest/dev/VirtualHosting.html) when possible
(`http://BUCKET.s3.amazonaws.com/KEY`).

- Default value: false
- Environment variable: `FLEET_S3_SOFTWARE_INSTALLERS_FORCE_S3_PATH_STYLE`
- Config file format:
  ```yaml
  s3:
    software_installers_force_s3_path_style: false
  ```

### s3_software_installers_region

*Available in Fleet Premium.*

AWS S3 Region. Leave blank to enable region discovery.

You'll likely need to set this if using a non-AWS S3-compatible object store.

If neither `s3_software_installers_region` nor `s3_software_installers_endpoint_url` is set, Fleet defaults to `us-east-1` for initial region discovery.

- Default value:
- Environment variable: `FLEET_S3_SOFTWARE_INSTALLERS_REGION`
- Config file format:
  ```yaml
  s3:
    software_installers_region: us-east-1
  ```

### s3_software_installers_cloudfront_url

*Available in Fleet Premium.*

CloudFront URL. Leave blank if you don't use CloudFront distribution.

- Default value: none
- Environment variable: `FLEET_S3_SOFTWARE_INSTALLERS_CLOUDFRONT_URL`
- Config file format:
  ```yaml
  s3:
    software_installers_cloudfront_url: https://jkl8dxv87sdh.cloudfront.net
  ```

### s3_software_installers_cloudfront_url_signing_public_key_id

*Available in Fleet Premium.*

Public key ID for URL signing. If `s3_software_installers_cloudfront_url` is set, this is required.

- Default value: none
- Environment variable: `FLEET_S3_SOFTWARE_INSTALLERS_CLOUDFRONT_URL_SIGNING_PUBLIC_KEY_ID`
- Config file format:
  ```yaml
  s3:
    software_installers_cloudfront_url_signing_public_key_id: K1HFGXOMBB6TFF
  ```

### s3_software_installers_cloudfront_url_signing_private_key

*Available in Fleet Premium.*

Private key for URL signing. If `s3_software_installers_cloudfront_url` is set, this is required.

- Default value: none
- Environment variable: `FLEET_S3_SOFTWARE_INSTALLERS_CLOUDFRONT_URL_SIGNING_PRIVATE_KEY`
- Config file format:
  ```yaml
  s3:
    software_installers_cloudfront_url_signing_private_key: |
      ------BEGIN BEGIN RSA PRIVATE KEY-----
      3126756bd0c54fbc90c9928ef59e7037af8983afd10048929ae5
      7473e62c7aed...
  ```

### s3_software_installers_gcs_signed_url

*Available in Fleet Premium.*

When `true`, Fleet uses [signed URLs](https://docs.cloud.google.com/storage/docs/access-control/signed-urls) so package bytes move directly between Google Cloud Storage (GCS) and the client instead of through the Fleet server:

- Hosts download software installers, in-house apps, and bootstrap packages from GCS.
- The Fleet UI, `fleetctl`, and the [REST API](https://fleetdm.com/docs/rest-api/rest-api#create-staged-upload) upload software packages and bootstrap packages to GCS, then register them with Fleet.

This lets Fleet hosted on GCP Cloud Run handle packages larger than 32 MiB, Cloud Run's request size limit over [HTTP/1](https://github.com/fleetdm/fleet/issues/37352).

This option has three requirements:

- Set `s3_software_installers_endpoint_url` to `https://storage.googleapis.com`.
- Use HMAC credentials in `s3_software_installers_access_key_id` and `s3_software_installers_secret_access_key`. This option can't be combined with `s3_software_installers_gcs_iam_auth` or `s3_software_installers_sts_assume_role_arn`.
- For uploads from the Fleet UI, add a cross-origin resource sharing (CORS) rule to the bucket that allows `PUT` from your Fleet URL. `fleetctl` and API clients don't need it. For example, save the following as `cors.json`:

  ```json
  [
    {
      "origin": ["https://fleet.example.com"],
      "method": ["PUT"],
      "responseHeader": ["Content-Type"],
      "maxAgeSeconds": 3600
    }
  ]
  ```

  Then apply it with `gcloud storage buckets update gs://<bucket> --cors-file=cors.json`.

The previous name, `s3_software_installers_signed_url` (`FLEET_S3_SOFTWARE_INSTALLERS_SIGNED_URL`), is deprecated but still works.

- Default value: false
- Environment variable: `FLEET_S3_SOFTWARE_INSTALLERS_GCS_SIGNED_URL`
- Config file format:
  ```yaml
  s3:
    software_installers_gcs_signed_url: true
  ```

### cloud_storage_azure_files_account_name

*Available in Fleet Premium.*

Azure Storage account name. Setting `cloud_storage_azure_files_container` enables Azure Blob Storage
as the backend for software installers, bootstrap packages, software title icons, and org logos,
in place of S3. Only one of `s3_software_installers_bucket` and `cloud_storage_azure_files_container`
may be set.

- Default value: none
- Environment variable: `FLEET_CLOUD_STORAGE_AZURE_FILES_ACCOUNT_NAME`
- Config file format:
  ```yaml
  cloud_storage:
    azure:
      files_account_name: myfleetstorageaccount
  ```

### cloud_storage_azure_files_account_key

*Available in Fleet Premium.*

Azure Storage account shared key, used to authenticate against the storage account.

- Default value: none
- Environment variable: `FLEET_CLOUD_STORAGE_AZURE_FILES_ACCOUNT_KEY`
- Config file format:
  ```yaml
  cloud_storage:
    azure:
      files_account_key: <account key>
  ```

### cloud_storage_azure_files_container

*Available in Fleet Premium.*

Azure Storage container where uploaded software installers, bootstrap packages, software title
icons, and org logos are stored.

- Default value: none
- Environment variable: `FLEET_CLOUD_STORAGE_AZURE_FILES_CONTAINER`
- Config file format:
  ```yaml
  cloud_storage:
    azure:
      files_container: fleet-software-installers
  ```

### cloud_storage_azure_files_container_url

*Available in Fleet Premium.*

Azure Blob Storage endpoint override. Leave blank to use the default
`https://<account>.blob.core.windows.net` endpoint. Used to point at the
[Azurite](https://learn.microsoft.com/en-us/azure/storage/common/storage-use-azurite) emulator for
testing.

- Default value: none
- Environment variable: `FLEET_CLOUD_STORAGE_AZURE_FILES_CONTAINER_URL`
- Config file format:
  ```yaml
  cloud_storage:
    azure:
      files_container_url: http://127.0.0.1:10000/devstoreaccount1
  ```

### cloud_storage_azure_files_signed_url

*Available in Fleet Premium.*

When `true`, Fleet hands out [SAS-signed URLs](https://learn.microsoft.com/en-us/azure/storage/common/storage-sas-overview)
for installer, in-house app, and bootstrap package downloads instead of proxying the bytes through
Fleet.

- Default value: false
- Environment variable: `FLEET_CLOUD_STORAGE_AZURE_FILES_SIGNED_URL`
- Config file format:
  ```yaml
  cloud_storage:  
    azure:
      files_signed_url: true
  ```

### s3_carves_bucket

Name of the S3 bucket for file carves.

- Default value: none
- Environment variable: `FLEET_S3_CARVES_BUCKET`
- Config file format:
  ```yaml
  s3:
     carves_bucket: some-bucket
  ```

### s3_carves_prefix

All carve objects will also be prefixed by date and hour (UTC), making the resulting keys look like: `<prefix><year>/<month>/<day>/<hour>/<carve-name>`.

- Default value: none
- Environment variable: `FLEET_S3_CARVES_PREFIX`
- Config file format:
  ```yaml
  s3:
     carves_prefix: prefix-here/
  ```

### s3_carves_access_key_id

- Default value: none
- Environment variable: `FLEET_S3_CARVES_ACCESS_KEY_ID`
- Config file format:
  ```yaml
  s3:
    carves_access_key_id: AKIAIOSFODNN7EXAMPLE
  ```

### s3_carves_secret_access_key

- Default value: none
- Environment variable: `FLEET_S3_CARVES_SECRET_ACCESS_KEY`
- Config file format:
  ```yaml
  s3:
     carves_secret_access_key: wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY
  ```

### s3_carves_sts_assume_role_arn

- Default value: none
- Environment variable: `FLEET_S3_CARVES_STS_ASSUME_ROLE_ARN`
- Config file format:
  ```yaml
  s3:
     carves_sts_assume_role_arn: arn:aws:iam::1234567890:role/some-s3-role
  ```

### s3_carves_sts_external_id

- Default value: none
- Environment variable: `FLEET_S3_CARVES_STS_EXTERNAL_ID`
- Config file format:
  ```yaml
  s3:
     carves_sts_external_id: your_unique_id
  ```

### s3_carves_gcs_iam_auth

When `true`, Fleet uses Google Application Default Credentials (ADC) bearer tokens for
authentication against Google Cloud Storage's S3-compatible endpoint instead of S3 HMAC keys.

Use this only with `s3_carves_endpoint_url` set to `https://storage.googleapis.com`.
This is incompatible with `s3_carves_access_key_id`,
`s3_carves_secret_access_key`, and `s3_carves_sts_assume_role_arn`.

On GCE, GKE, or Cloud Run, ADC typically resolves to the runtime workload identity (metadata server).

- Default value: false
- Environment variable: `FLEET_S3_CARVES_GCS_IAM_AUTH`
- Config file format:
  ```yaml
  s3:
    carves_gcs_iam_auth: true
  ```

### s3_carves_endpoint_url

> Same override behavior as [`s3_software_installers_endpoint_url`](#s-3-software-installers-endpoint-url). Do not set this when using IRSA or IAM role-based authentication.

- Default value: none
- Environment variable: `FLEET_S3_CARVES_ENDPOINT_URL`
- Config file format:
  ```yaml
  s3:
     carves_endpoint_url: http://localhost:9000
  ```

### s3_carves_force_s3_path_style

- Default value: false
- Environment variable: `FLEET_S3_CARVES_FORCE_S3_PATH_STYLE`
- Config file format:
  ```yaml
  s3:
     carves_force_s3_path_style: false
  ```

### s3_carves_cleanup_disabled

When `true`, the S3 carve store skips the periodic reconciliation that marks carves whose S3
object no longer exists as expired. Set this if you rely solely on the bucket lifecycle policy
to remove carve objects and do not need the `expired` flag reconciled. This applies only to the
S3 carve store; it has no effect when carves are stored in MySQL.

- Default value: false
- Environment variable: `FLEET_S3_CARVES_CLEANUP_DISABLED`
- Config file format:
  ```yaml
  s3:
     carves_cleanup_disabled: true
  ```

### s3_carves_cleanup_max_per_run

The maximum number of carves the S3 cleanup reconciles per run, which also bounds
the number of S3 `HeadObject` requests a single run makes. A larger carve backlog
is drained across subsequent runs. Raise this to drain a large backlog faster, at
the cost of more work per run; lower it to reduce each run's impact on the shared
cleanup schedule.

- Default value: 1000
- Environment variable: `FLEET_S3_CARVES_CLEANUP_MAX_PER_RUN`
- Config file format:
  ```yaml
  s3:
     carves_cleanup_max_per_run: 1000
  ```

### s3_carves_cleanup_concurrency

The number of concurrent S3 `HeadObject` probes the carve cleanup performs. Kept
modest by default to stay well under S3's per-prefix request rate; lower it if you
observe throttling, or raise it to speed up a backlog's probe phase.

- Default value: 32
- Environment variable: `FLEET_S3_CARVES_CLEANUP_CONCURRENCY`
- Config file format:
  ```yaml
  s3:
     carves_cleanup_concurrency: 32
  ```

### s3_carves_region

> Same region-discovery behavior as [`s3_software_installers_region`](#s-3-software-installers-region). Set this explicitly to avoid defaulting to `us-east-1`.

- Default value:
- Environment variable: `FLEET_S3_CARVES_REGION`
- Config file format:
  ```yaml
  s3:
    carves_region: us-east-1
  ```

## Vulnerabilities

### databases_path

The path specified needs to exist and Fleet needs to be able to read and write to and from it. This is the only mandatory configuration needed for vulnerability processing to work.

When `disable_schedule` is set to `false` (the default), Fleet instances will try to create the `databases_path` if it doesn't exist.

- Default value: `/tmp/vulndbs`
- Environment variable: `FLEET_VULNERABILITIES_DATABASES_PATH`
- Config file format:
  ```yaml
  vulnerabilities:
    databases_path: /some/path
  ```

### periodicity

How often vulnerabilities are checked. This is also the interval at which the counts of hosts per software is calculated.

- Default value: `1h`
- Environment variable: `FLEET_VULNERABILITIES_PERIODICITY`
- Config file format:
  ```yaml
  vulnerabilities:
    periodicity: 1h
  ```

### cpe_database_url

You can fetch the CPE dictionary database from this URL. Some users want to control where Fleet gets its database.
When Fleet sees this value defined, it downloads the file directly.
It expects a file in the same format that can be found in https://github.com/fleetdm/nvd/releases.
If this value is not defined, Fleet checks for the latest release in Github and only downloads it if needed.

- Default value: `""`
- Environment variable: `FLEET_VULNERABILITIES_CPE_DATABASE_URL`
- Config file format:
  ```yaml
  vulnerabilities:
    cpe_database_url: ""
  ```

### cpe_translations_url

You can fetch the CPE translations from this URL.
Translations are used when matching software to CPE entries in the CPE database that would otherwise be missed for various reasons.
When Fleet sees this value defined, it downloads the file directly.
It expects a file in the same format that can be found in https://github.com/fleetdm/nvd/releases.
If this value is not defined, Fleet checks for the latest release in Github and only downloads it if needed.

- Default value: `""`
- Environment variable: `FLEET_VULNERABILITIES_CPE_TRANSLATIONS_URL`
- Config file format:
  ```yaml
  vulnerabilities:
    cpe_translations_url: ""
  ```

### cve_feed_prefix_url

Like the CPE dictionary, we allow users to define where to get the legacy CVE feeds from.
In this case, the URL should be a host that serves the files in the legacy feed format.
Fleet expects to find all the GZ and META files that can be found in https://nvd.nist.gov/vuln/data-feeds#JSON_FEED.
For example: `FLEET_VULNERABILITIES_CVE_FEED_PREFIX_URL` + `/nvdcve-1.1-2002.meta`

When not defined, Fleet downloads CVE information from the [`fleetdm/vulnerabilities`](https://github.com/fleetdm/vulnerabilities/releases) releases on GitHub.

- Default value: `""`
- Environment variable: `FLEET_VULNERABILITIES_CVE_FEED_PREFIX_URL`
- Config file format:
  ```yaml
  vulnerabilities:
    cve_feed_prefix_url: ""
  ```

### cisa_known_exploits_url

The CISA known exploited vulnerabilities catalog is downloaded from this URL. This catalog contains
vulnerabilities that are known to be actively exploited in the wild and is used to enhance vulnerability
reporting with exploit status information. When this value is defined, it will download the file from
the specified URL. If this value is not defined, Fleet uses the default CISA catalog URL. Fleet expects this
path to be a JSON file. For a specification on the catalog you can view https://www.cisa.gov/known-exploited-vulnerabilities-catalog.

- Default value: `https://www.cisa.gov/sites/default/files/feeds/known_exploited_vulnerabilities.json`
- Environment variable: `FLEET_VULNERABILITIES_CISA_KNOWN_EXPLOITS_URL`
- Config file format:
  ```yaml
  vulnerabilities:
    cisa_known_exploits_url: https://custom-cisa-path.gov/main/known_exploited_vulnerabilities.json
  ```

### disable_schedule

When running multiple instances of the Fleet server, by default, one of them dynamically takes the lead in vulnerability processing. This lead can change over time. Some Fleet users want to be able to define which deployment is doing this checking. If you wish to do this, you'll need to deploy your Fleet instances with this set explicitly to `true` and one of them set to `false`.

Similarly, to externally manage running vulnerability processing, set the value to `true` for all Fleet instances and then run `fleet vuln_processing` using external
tools like crontab.

- Default value: `false`
- Environment variable: `FLEET_VULNERABILITIES_DISABLE_SCHEDULE`
- Config file format:
  ```yaml
  vulnerabilities:
    disable_schedule: false
  ```

### disable_data_sync

Fleet by default automatically downloads and keeps the different data streams needed to properly do vulnerability processing. In some setups, this behavior is not wanted, as access to outside resources might be blocked, or the data stream files might need review/audit before use.

In order to support vulnerability processing in such environments, we allow users to disable automatic sync of data streams with this configuration value.

To download the data streams, you can use `fleetctl vulnerability-data-stream --dir ./somedir`. The contents downloaded can then be reviewed, and finally uploaded to the defined `databases_path` in the fleet instance(s) doing the vulnerability processing.

- Default value: false
- Environment variable: `FLEET_VULNERABILITIES_DISABLE_DATA_SYNC`
- Config file format:
  ```yaml
  vulnerabilities:
    disable_data_sync: true
  ```

### recent_vulnerability_max_age

Maximum age of a vulnerability (a CVE) to be considered "recent". The age is calculated based on the published date of the CVE in the [National Vulnerability Database](https://nvd.nist.gov/) (NVD). Recent vulnerabilities play a special role in Fleet's [automations](https://fleetdm.com/docs/using-fleet/automations), as they are reported when discovered on a host if the vulnerabilities webhook or a vulnerability integration is enabled.

- Default value: `720h` (30 days)
- Environment variable: `FLEET_VULNERABILITIES_RECENT_VULNERABILITY_MAX_AGE`
- Config file format:
  ```yaml
  vulnerabilities:
       recent_vulnerability_max_age: 48h
  ```

### disable_win_os_vulnerabilities

If using osquery 5.4 or later, Fleet by default will fetch and store all applied Windows updates and use that for detecting Windows
vulnerabilities — which might be a writing-intensive process (depending on the number of Windows hosts
in your Fleet). Setting this to true will cause Fleet to skip both processes.

- Default value: false
- Environment variable: `FLEET_VULNERABILITIES_DISABLE_WIN_OS_VULNERABILITIES`
- Config file format:
  ```yaml
  vulnerabilities:
    disable_win_os_vulnerabilities: true
  ```

## GeoIP

### database_path

The path to a valid Maxmind GeoIP database (mmdb). Support exists for the country & city versions of the database. If city database is supplied
then Fleet will attempt to resolve the location via the city lookup, otherwise it defaults to the country lookup. The IP address used
to determine location is extracted via HTTP headers in the following order: `True-Client-IP`, `X-Real-IP`, and finally `X-FORWARDED-FOR` [headers](https://developer.mozilla.org/en-US/docs/Web/HTTP/Headers/X-Forwarded-For)
on the Fleet web server.

You can get a copy of the
[Geolite2](https://dev.maxmind.com/geoip/geolite2-free-geolocation-data?lang=en) database for free by
[creating an account](https://www.maxmind.com/en/geolite2/signup?lang=en) on the MaxMind website,
navigating to the [download page](https://www.maxmind.com/en/accounts/current/geoip/downloads),
and downloading the GZIP archive. Decompress it and place the mmdb file somewhere fleet can access.

It is also possible to automatically keep the database up to date, see the
[documentation](https://dev.maxmind.com/geoip/updating-databases?lang=en) from MaxMind.

GeoIP databases can find what general area a device is from, but not the exact location.
They work by collecting which IP addresses ISPs use for different cities and countries and
packaging them up into a list mapping IP address to city.

You've likely seen services use GeoIP databases if they redirect you to a site specific
to your country. e.g. Google will redirect you to [google.ca](https://google.ca) if you visit from Canada
or Mouser will change to your local currency if you view an electronic component.

This can be useful for your fleet install if you want to tell if a device is somewhere it shouldn't
be. If a desktop machine located at a site in New York suddenly appears in London, then you can tell
that something is wrong. It can also help you differentiate machines if they have similar names,
e.g. if you have two computers "John's MacBook Pro".

While it can be a useful tool, an unexpected result could be an error in the database, a user
connecting via a mobile network which uses the same IP address for a wide area, or a user visiting
family. Checking on the location of devices too often could be invasive to employees who are keeping
work devices on them for e.g. oncall responsibilities.

- Default value: none
- Environment variable: `FLEET_GEOIP_DATABASE_PATH`
- Config file format:
  ```yaml
  geoip:
    database_path: /some/path/to/geolite2.mmdb
  ```

## Sentry

### DSN

If set, then `Fleet serve` will capture errors and panics and push them to Sentry.

- Default value: `""`
- Environment variable: `FLEET_SENTRY_DSN`
- Config file format:
  ```yaml
  sentry:
    dsn: "https://somedsnprovidedby.sentry.com/"
  ```

## Prometheus

### basic_auth.username

This is the username to use for HTTP Basic Auth on the `/metrics` endpoint.

If `basic_auth.username` is not set, then:
- If `basic_auth.disable` is not set then the Prometheus `/metrics` endpoint is disabled.
- If `basic_auth.disable` is set then the Prometheus `/metrics` endpoint is enabled but without HTTP Basic Auth.

- Default value: `""`
- Environment variable: `FLEET_PROMETHEUS_BASIC_AUTH_USERNAME`
- Config file format:
  ```yaml
  prometheus:
    basic_auth:
      username: "foo"
  ```

### basic_auth.password

This is the password to use for HTTP Basic Auth on the `/metrics` endpoint.

If `basic_auth.password` is not set, then:
- If `basic_auth.disable` is not set then the Prometheus `/metrics` endpoint is disabled.
- If `basic_auth.disable` is set then the Prometheus `/metrics` endpoint is enabled but without HTTP Basic Auth.

- Default value: `""`
- Environment variable: `FLEET_PROMETHEUS_BASIC_AUTH_PASSWORD`
- Config file format:
  ```yaml
  prometheus:
    basic_auth:
      password: "bar"
  ```

### basic_auth.disable

This allows running the Prometheus endpoint `/metrics` without HTTP Basic Auth.

If both `basic_auth.username` and `basic_auth.password` are set, then this setting is ignored.

- Default value: false
- Environment variable: `FLEET_PROMETHEUS_BASIC_AUTH_DISABLE`
- Config file format:
  ```yaml
  prometheus:
    basic_auth:
      disable: true
  ```

<!-- #### Packaging

Fleet Sandbox no longer exists. Fleet might use this later to enable one-click, downloaded agents (fleetd) (noahtalerman 2024-06-26)

These configurations control how Fleet interacts with the
packaging server (coming soon).  These features are currently only intended to be used within
Fleet sandbox, but this is subject to change.

##### packaging_global_enroll_secret

This is the enroll secret for adding hosts to the global scope. If this value is
set, the server won't allow changes to the enroll secret via the config
endpoints.

This value should be treated as a secret. We recommend using a
cryptographically secure pseudo random string. For example, using `openssl`:

```sh
openssl rand -base64 24
```

This config only takes effect if you don't have a global enroll secret already
stored in your database.

- Default value: `""`
- Environment variable: `FLEET_PACKAGING_GLOBAL_ENROLL_SECRET`
- Config file format:
  ```yaml
  packaging:
    global_enroll_secret: "xyz"
  ```

##### packaging_s3_bucket

This is the name of the S3 bucket to store pre-built Fleet agent (fleetd) installers.

- Default value: ""
- Environment variable: `FLEET_PACKAGING_S3_BUCKET`
- Config file format:
  ```yaml
  packaging:
    s3:
      bucket: some-bucket
  ```

##### packaging_s3_prefix

This is the prefix to prepend when searching for installers.

- Default value: ""
- Environment variable: `FLEET_PACKAGING_S3_PREFIX`
- Config file format:
  ```yaml
  packaging:
    s3:
      prefix:
        installers-go-here/
  ```

##### packaging_s3_access_key_id

This is the AWS access key ID for S3 authentication.

If `s3_access_key_id` and `s3_secret_access_key` are omitted, Fleet will try to use
[the default credential provider chain](https://docs.aws.amazon.com/sdk-for-go/v1/developer-guide/configuring-sdk.html#specifying-credentials).

The IAM identity used in this context must be allowed to perform the following actions on the bucket: `s3:GetObject`, `s3:ListBucket`.

- Default value: ""
- Environment variable: `FLEET_PACKAGING_S3_ACCESS_KEY_ID`
- Config file format:
  ```yaml
  packaging:
    s3:
      access_key_id: AKIAIOSFODNN7EXAMPLE
  ```

##### packaging_s3_secret_access_key

This is the AWS secret access key for S3 authentication.

- Default value: ""
- Environment variable: `FLEET_PACKAGING_S3_SECRET_ACCESS_KEY`
- Config file format:
  ```yaml
  packaging:
    s3:
      secret_access_key: wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY
  ```

##### packaging_s3_sts_assume_role_arn

This is the AWS STS role ARN for S3 authentication.

- Default value: ""
- Environment variable: `FLEET_PACKAGING_S3_STS_ASSUME_ROLE_ARN`
- Config file format:
  ```yaml
  packaging:
    s3:
      sts_assume_role_arn: arn:aws:iam::1234567890:role/some-s3-role
  ```

##### packaging_s3_sts_external_id

AWS STS External ID to use for S3 authentication. This is typically used in
conjunction with an STS role ARN to ensure that only the intended AWS account can assume the role.

- Default value: ""
- Environment variable: `FLEET_PACKAGING_S3_STS_EXTERNAL_ID`
- Config file format:
  ```yaml
  packaging:
    s3:
      sts_external_id: your_unique_id
  ```

##### packaging_s3_endpoint_url

This is the AWS S3 Endpoint URL. Override when using a different S3 compatible object storage backend (such as RustFS)
or running S3 locally with LocalStack. Leave this blank to use the default AWS S3 service endpoint.

> Same override behavior as [`s3_software_installers_endpoint_url`](#s-3-software-installers-endpoint-url). Do not set this when using IRSA or IAM role-based authentication.

- Default value: ""
- Environment variable: `FLEET_PACKAGING_S3_ENDPOINT_URL`
- Config file format:
  ```yaml
  packaging:
    s3:
      endpoint_url: http://localhost:9000
  ```

##### packaging_s3_disable_ssl

This is the AWS S3 Disable SSL. It's useful for local testing.

- Default value: false
- Environment variable: `FLEET_PACKAGING_S3_DISABLE_SSL`
- Config file format:
  ```yaml
  packaging:
    s3:
      disable_ssl: false
  ```

##### packaging_s3_force_s3_path_style

This is the AWS S3 Force S3 Path Style. Set this to `true` to force the request to use path-style addressing
(e.g., `http://s3.amazonaws.com/BUCKET/KEY`). By default, the S3 client
will use virtual hosted bucket addressing when possible
(`http://BUCKET.s3.amazonaws.com/KEY`).

See the [Virtual hosting of buckets doc](http://docs.aws.amazon.com/AmazonS3/latest/dev/VirtualHosting.html) for details.

- Default value: false
- Environment variable: `FLEET_PACKAGING_S3_FORCE_S3_PATH_STYLE`
- Config file format:
  ```yaml
  packaging:
    s3:
      force_s3_path_style: false
  ```

##### packaging_s3_region

This is the AWS S3 Region. Leave it blank to enable region discovery.

You'll likely need to set this if using a non-AWS S3-compatible object store.

> Same region-discovery behavior as [`s3_software_installers_region`](#s-3-software-installers-region). Set this explicitly to avoid defaulting to `us-east-1`.

- Default value: ""
- Environment variable: `FLEET_PACKAGING_S3_REGION`
- Config file format:
  ```yaml
  packaging:
    s3:
      region: us-east-1
  ``` -->

## Mobile device management (MDM)

> The [`server_private_key` configuration option](#server-private-key) is required for macOS MDM features.

> The Apple Push Notification service (APNs), Simple Certificate Enrollment Protocol (SCEP), and Apple Business (AB) [certificate and key configuration](https://github.com/fleetdm/fleet/blob/fleet-v4.51.0/docs/Contributing/reference/configuration-for-contributors.md#mobile-device-management-mdm) are deprecated as of Fleet 4.51. They are maintained for backwards compatibility. Please [upload your APNs certificate and AB token](https://fleetdm.com/docs/using-fleet/mdm-setup).

### mdm.apple_scep_signer_validity_days

The number of days the signed SCEP client certificates will be valid.

- Default value: 365
- Environment variable: `FLEET_MDM_APPLE_SCEP_SIGNER_VALIDITY_DAYS`
- Config file format:
  ```yaml
  mdm:
    apple_scep_signer_validity_days: 100
  ```

### mdm.apple_scep_static_challenge_enabled

Whether Fleet accepts its static SCEP challenge when Apple hosts request an MDM identity certificate. Fleet gives each host a one-time challenge tied to that host for automatic (ADE), over-the-air (OTA), and account-driven user enrollments, and for SCEP certificate renewals. The static challenge is only used by the [manual enrollment profile](https://fleetdm.com/docs/rest-api/rest-api#get-manual-enrollment-profile).

Set this to `true` to accept the static challenge and make the manual enrollment profile available. When it's `false` (the default), the manual enrollment profile isn't available, and manual enrollment profiles you downloaded earlier stop working. Hosts that already have MDM turned on aren't affected.

- Default value: `false`
- Environment variable: `FLEET_MDM_APPLE_SCEP_STATIC_CHALLENGE_ENABLED`
- Config file format:
  ```yaml
  mdm:
    apple_scep_static_challenge_enabled: false
  ```

### mdm.apple_ca_signer

Where the private key of the certificate authority (CA) that issues Apple MDM identity certificates lives. Devices get these certificates when they enroll, over ACME or SCEP, and present them on every check-in.

- `database` (default): the CA that Fleet generates and stores, encrypted, in its database when Apple MDM is turned on.
- `aws_kms`: an AWS KMS asymmetric key with key usage `SIGN_VERIFY`, set with `mdm.apple_ca_kms_key_arn`, and its CA certificate, set with `mdm.apple_ca_cert` or `mdm.apple_ca_cert_bytes`. Fleet signs with `kms:Sign` and never sees the private key. RSA (`RSA_2048`, `RSA_3072`, `RSA_4096`) and elliptic curve (`ECC_NIST_P256`, `ECC_NIST_P384`, `ECC_NIST_P521`) keys are supported. The setting is per Fleet instance, so each region of a multi-region deployment can use its own regional key.

With `aws_kms`, Fleet still trusts identity certificates issued by the CA stored in its database, so devices that are already enrolled keep checking in and move to the new CA when they renew their certificate over ACME (which needs SCEP turned off, below). The CA stored in the database is also still used to encrypt and decrypt escrowed secrets, such as FileVault recovery keys.

SCEP enrollment of MDM identities requires an RSA CA whose private key Fleet holds, because SCEP requests are encrypted to the CA. With `aws_kms`, or a CA stored in the database that doesn't have an RSA key, Fleet refuses SCEP enrollment and SCEP certificate renewals with an error. This setting doesn't change which enrollment profiles Fleet sends, so SCEP has to be turned off in Fleet's settings, by turning on both [`apple_require_hardware_attestation` and `only_allow_apple_business_enrollment`](https://fleetdm.com/docs/configuration/yaml-files#controls) (`mdm.apple_require_hardware_attestation` and `mdm.only_allow_apple_business_enrollment` in the REST API). Hosts then enroll only with automatic enrollment, and enroll and renew with ACME: manual, over-the-air and account-driven user enrollment are blocked, and hosts that can't use ACME (such as Intel Macs) or aren't in Apple Business can't enroll or renew. Otherwise Fleet still sends SCEP enrollment profiles and SCEP renewals, which fail, and it logs a warning at startup that names these settings.

The IAM role Fleet runs with needs `kms:GetPublicKey` and `kms:Sign` on the key. At startup, Fleet calls `kms:GetPublicKey` and makes one test signature with `kms:Sign`, and fails to start if the key can't be used, can't sign or doesn't match the certificate. An expired or not yet valid CA certificate only logs an error, and one that expires within 30 days logs a warning, so that the rest of Fleet keeps working.

- Default value: `database`
- Environment variable: `FLEET_MDM_APPLE_CA_SIGNER`
- Config file format:
  ```yaml
  mdm:
    apple_ca_signer: aws_kms
  ```

### mdm.apple_ca_kms_key_arn

The ARN of the AWS KMS key of the Apple MDM CA, when `mdm.apple_ca_signer` is `aws_kms`. Fleet uses the key's region from the ARN, and the default AWS credentials chain, or the role set with `mdm.apple_kms_sts_assume_role_arn`. An alias ARN is resolved to its key once, at startup: Fleet keeps signing with that key until it restarts, even if the alias is moved to another key.

- Default value: `""`
- Environment variable: `FLEET_MDM_APPLE_CA_KMS_KEY_ARN`
- Config file format:
  ```yaml
  mdm:
    apple_ca_kms_key_arn: arn:aws:kms:us-east-1:111122223333:key/1234abcd-12ab-34cd-56ef-1234567890ab
  ```

### mdm.apple_ca_cert

The path to the CA certificate of the AWS KMS key, PEM-encoded, when `mdm.apple_ca_signer` is `aws_kms`. It must contain only that certificate, and its public key must be the KMS key's public key. The CA can be a root or an intermediate CA. If the certificate has a key usage, it must include certificate signing. Only one of `mdm.apple_ca_cert` and `mdm.apple_ca_cert_bytes` can be set.

- Default value: `""`
- Environment variable: `FLEET_MDM_APPLE_CA_CERT`
- Config file format:
  ```yaml
  mdm:
    apple_ca_cert: /path/to/apple-mdm-ca.pem
  ```

### mdm.apple_ca_cert_bytes

The content of `mdm.apple_ca_cert`.

- Default value: `""`
- Environment variable: `FLEET_MDM_APPLE_CA_CERT_BYTES`
- Config file format:
  ```yaml
  mdm:
    apple_ca_cert_bytes: |
      -----BEGIN CERTIFICATE-----
      ... PEM-encoded content ...
      -----END CERTIFICATE-----
  ```

### mdm.apple_profile_signer

The private key that signs the configuration profiles Fleet sends to Apple devices, with the same values as `mdm.apple_ca_signer`. By default, profiles are signed by the Apple MDM CA.

This setting is there for OS versions that might not accept profiles signed with an elliptic curve (ECDSA) key: if the Apple MDM CA has an ECDSA key, set it to `database` to keep signing profiles with the RSA CA stored in Fleet's database, or to `aws_kms` with an RSA key in `mdm.apple_profile_signer_kms_key_arn`.

- Default value: `""` (the `mdm.apple_ca_signer` CA)
- Environment variable: `FLEET_MDM_APPLE_PROFILE_SIGNER`
- Config file format:
  ```yaml
  mdm:
    apple_profile_signer: database
  ```

### mdm.apple_profile_signer_kms_key_arn

The ARN of the AWS KMS key that signs configuration profiles, when `mdm.apple_profile_signer` is `aws_kms`. An alias ARN is resolved to its key once, at startup, as for `mdm.apple_ca_kms_key_arn`.

- Default value: `""`
- Environment variable: `FLEET_MDM_APPLE_PROFILE_SIGNER_KMS_KEY_ARN`
- Config file format:
  ```yaml
  mdm:
    apple_profile_signer_kms_key_arn: arn:aws:kms:us-east-1:111122223333:key/abcd1234-12ab-34cd-56ef-1234567890ab
  ```

### mdm.apple_profile_signer_cert

The path to the certificate of the profile signing KMS key, PEM-encoded, when `mdm.apple_profile_signer` is `aws_kms`. It must contain only that certificate, and its public key must be the KMS key's public key. Use `mdm.apple_profile_signer_cert_bytes` to set the content instead. At startup, an expired or not yet valid certificate only logs an error, and one that expires within 30 days logs a warning.

It's an end-entity signing certificate, which doesn't have to be a CA certificate: if it has a key usage, it must include digital signature, and if it has an extended key usage, it must include email protection (or any). Only this certificate is included in signed profiles, not the CAs that issued it. A CA certificate also works, as when profiles are signed by the Apple MDM CA.

- Default value: `""`
- Environment variables: `FLEET_MDM_APPLE_PROFILE_SIGNER_CERT`, `FLEET_MDM_APPLE_PROFILE_SIGNER_CERT_BYTES`
- Config file format:
  ```yaml
  mdm:
    apple_profile_signer_cert: /path/to/profile-signer.pem
  ```

### mdm.apple_kms_sts_assume_role_arn

Optionally, the ARN of an AWS IAM role to assume to use the AWS KMS keys of `mdm.apple_ca_signer`, `mdm.apple_profile_signer` and `mdm.apple_apns_signer`.

- Default value: `""`
- Environment variable: `FLEET_MDM_APPLE_KMS_STS_ASSUME_ROLE_ARN`
- Config file format:
  ```yaml
  mdm:
    apple_kms_sts_assume_role_arn: arn:aws:iam::111122223333:role/fleet-apple-mdm-ca
  ```

### mdm.apple_kms_sts_external_id

Optionally, the AWS Security Token Service (STS) external ID to use with `mdm.apple_kms_sts_assume_role_arn`.

- Default value: `""`
- Environment variable: `FLEET_MDM_APPLE_KMS_STS_EXTERNAL_ID`
- Config file format:
  ```yaml
  mdm:
    apple_kms_sts_external_id: your_unique_id
  ```

### mdm.apple_additional_trusted_ca_certs

The path to one or more PEM-encoded CA certificates that Fleet also trusts to have issued the identity certificates of Apple devices checking in, in addition to the CA stored in its database and the `mdm.apple_ca_signer` CA. Use it to rotate the Apple MDM CA without re-enrolling devices: keep trusting the previous CA here until every device has renewed its certificate with the new one.

A device's certificate must be issued directly by one of these CAs, so list the issuing CAs themselves rather than the root they chain to. If a certificate has a key usage, it must include certificate signing. Fleet's other checks of the certificate, such as matching it to the device's enrollment, still apply. Use `mdm.apple_additional_trusted_ca_certs_bytes` to set the content instead.

- Default value: `""`
- Environment variables: `FLEET_MDM_APPLE_ADDITIONAL_TRUSTED_CA_CERTS`, `FLEET_MDM_APPLE_ADDITIONAL_TRUSTED_CA_CERTS_BYTES`
- Config file format:
  ```yaml
  mdm:
    apple_additional_trusted_ca_certs_bytes: |
      -----BEGIN CERTIFICATE-----
      ... previous Apple MDM CA ...
      -----END CERTIFICATE-----
      -----BEGIN CERTIFICATE-----
      ... another issuing CA ...
      -----END CERTIFICATE-----
  ```

### mdm.apple_apns_signer

Where the private key of the Apple Push Notification service (APNs) certificate lives. Fleet uses this certificate to connect to APNs and wake Apple devices up to check in.

- `database` (default): the certificate and key stored, encrypted, in Fleet's database, set up by downloading a certificate signing request (CSR) from Fleet and uploading the certificate from Apple Push Certificates Portal.
- `aws_kms`: an AWS KMS asymmetric key with key usage `SIGN_VERIFY`, set with `mdm.apple_apns_signer_kms_key_arn`, and the push certificate Apple issued for it, set with `mdm.apple_apns_signer_cert` or `mdm.apple_apns_signer_cert_bytes`. Fleet signs the TLS handshake with APNs through `kms:Sign` and never sees the private key. The key must be `RSA_2048`, the only key Apple Push Certificates Portal accepts. Because no Fleet instance can copy the key, several Fleet instances (for example one per environment or region) can share one push certificate and topic.

With `aws_kms`, the push certificate is managed outside Fleet:

- Requesting a CSR (`GET /api/v1/fleet/mdm/apple/request_csr`, `fleetctl generate mdm-apple`), uploading an APNs certificate (`POST /api/v1/fleet/mdm/apple/apns_certificate`) and turning off Apple MDM (`DELETE /api/v1/fleet/mdm/apple/apns_certificate`) return a `400` error. The settings page shows the certificate and its renewal date without the **Renew certificate** and **Turn off MDM** buttons.
- To renew, renew the certificate in Apple Push Certificates Portal (with **Renew**, so the topic stays the same) and restart Fleet with the new certificate. Fleet reads the certificate once, at startup.
- Fleet creates the Apple MDM certificate authority (CA) stored in its database at startup if it doesn't exist yet, since the CSR download that creates it with `database` is turned off. That CA still encrypts and decrypts escrowed secrets, such as FileVault recovery keys, and is the default `mdm.apple_ca_signer`.
- The deprecated `mdm.apple_apns_cert`, `mdm.apple_apns_cert_bytes`, `mdm.apple_apns_key` and `mdm.apple_apns_key_bytes` settings can't be set, and `mdm.apple_scep_cert` and `mdm.apple_scep_key` can be set on their own.
- A push certificate stored in the database by an earlier `database` setup is ignored. Fleet logs an error at startup if its topic differs from the configured certificate's, because devices enrolled with that topic don't receive pushes. If its topic is the configured one, Fleet logs a warning: the key stored with it is a second, exportable copy of the push identity, which is used again if `mdm.apple_apns_signer` is set back to `database`. Delete it, including soft-deleted copies, with `DELETE FROM mdm_config_assets WHERE name IN ('apns_cert', 'apns_key');`.

At startup, Fleet fails to start if the key can't be used, isn't an RSA signing key, doesn't match the certificate, or can't sign (it makes one test signature, so a missing `kms:Sign` permission shows up before the first push), or if the certificate has no APNs topic. An expired certificate only logs an error, and one that expires within 30 days logs a warning, so that the rest of Fleet keeps working. Each new connection to APNs makes one `kms:Sign` call; connections are long-lived, so this is rare.

The IAM role Fleet runs with needs `kms:GetPublicKey` and `kms:Sign` on the key. If the key policy limits `kms:SigningAlgorithm`, it must allow `RSASSA_PSS_SHA_256`, which the startup test signature and TLS 1.3 use, and the algorithms a TLS 1.2 handshake may negotiate, such as `RSASSA_PKCS1_V1_5_SHA_256`. If `kms:Sign` fails during a push, the error, which names the key and the role, is logged and the push fails with a generic error.

Every Fleet instance that shares a database must use the same value, and all of them must be built with support for it: a Fleet server without this setting that starts against a database set up with `aws_kms` turns Apple MDM off (it finds no push certificate in the database) until a server with `aws_kms` restarts.

To check a new key and certificate against Apple before using them, open a TLS connection to `api.push.apple.com` with them and send a push to a device token of 64 zeros, `POST https://api.push.apple.com/3/device/0000000000000000000000000000000000000000000000000000000000000000` with the header `apns-topic: <topic>`. A `400` response with the reason `BadDeviceToken` means Apple accepted the certificate and the KMS signature. A TLS error or a `403` means it didn't. Then enroll a test device and send it a command to check that a real push wakes it up.

- Default value: `database`
- Environment variable: `FLEET_MDM_APPLE_APNS_SIGNER`
- Config file format:
  ```yaml
  mdm:
    apple_apns_signer: aws_kms
  ```

### mdm.apple_apns_signer_kms_key_arn

The ARN of the AWS KMS key of the APNs certificate, when `mdm.apple_apns_signer` is `aws_kms`. Fleet uses the key's region from the ARN, so each region of a multi-region deployment can use its own replica of a multi-region key, and the default AWS credentials chain, or the role set with `mdm.apple_kms_sts_assume_role_arn`. An alias ARN is resolved to its key once, at startup, as for `mdm.apple_ca_kms_key_arn`.

- Default value: `""`
- Environment variable: `FLEET_MDM_APPLE_APNS_SIGNER_KMS_KEY_ARN`
- Config file format:
  ```yaml
  mdm:
    apple_apns_signer_kms_key_arn: arn:aws:kms:us-east-1:111122223333:key/mrk-1234abcd12ab34cd56ef1234567890ab
  ```

### mdm.apple_apns_signer_cert

The path to the APNs certificate issued by Apple for the KMS key, PEM-encoded, when `mdm.apple_apns_signer` is `aws_kms`. It must contain only that certificate (not a CA certificate), its public key must be the KMS key's public key, and its subject must have the APNs topic (`com.apple.mgmt.External.<uuid>`). Only one of `mdm.apple_apns_signer_cert` and `mdm.apple_apns_signer_cert_bytes` can be set.

- Default value: `""`
- Environment variable: `FLEET_MDM_APPLE_APNS_SIGNER_CERT`
- Config file format:
  ```yaml
  mdm:
    apple_apns_signer_cert: /path/to/apns-push-cert.pem
  ```

### mdm.apple_apns_signer_cert_bytes

The content of `mdm.apple_apns_signer_cert`.

- Default value: `""`
- Environment variable: `FLEET_MDM_APPLE_APNS_SIGNER_CERT_BYTES`
- Config file format:
  ```yaml
  mdm:
    apple_apns_signer_cert_bytes: |
      -----BEGIN CERTIFICATE-----
      ... PEM-encoded content ...
      -----END CERTIFICATE-----
  ```

### mdm.apple_dep_sync_periodicity

The duration between DEP device syncing (fetching and setting of DEP profiles). Only relevant if Apple Business (AB) is configured.

- Default value: `1m`
- Environment variable: `FLEET_MDM_APPLE_DEP_SYNC_PERIODICITY`
- Config file format:
  ```yaml
  mdm:
    apple_dep_sync_periodicity: 10m
  ```

### mdm.apple_command_cleanup_short_retention

How long Fleet keeps completed Apple MDM commands that it generates on a recurring schedule before deleting them from the command queue. This covers refetch commands (`REFETCH-*`), device name updates (`DEVNAME-*`), App Store (VPP) install verification commands (`VERIFY-VPP-INSTALLS-*`), and `DeclarativeManagement` sync commands. Fleet also uses this window to purge inactive commands, such as a profile install superseded by a newer one or commands cleared when a host re-enrolled.

Fleet only deletes a command after the host responds with a final status (`Acknowledged`, `Error`, or `CommandFormatError`) or it has been marked inactive and would never be sent. Deleted commands no longer appear in the host's MDM commands list.

Set to `0` to turn off this cleanup. Otherwise, the minimum is `1h`. Lower values fail validation.

- Default value: `24h` (1 day)
- Environment variable: `FLEET_MDM_APPLE_COMMAND_CLEANUP_SHORT_RETENTION`
- Config file format:
  ```yaml
  mdm:
    apple_command_cleanup_short_retention: 48h
  ```

### mdm.apple_command_cleanup_standard_retention

How long Fleet keeps other completed Apple MDM commands before deleting them from the command queue. This covers profile installs and removals (`InstallProfile`, `RemoveProfile`), app installs (`InstallApplication`, `InstallEnterpriseApplication`), `DeviceConfigured`, `DeviceLocation`, recovery lock commands (`SetRecoveryLock`, `VerifyRecoveryLock`), `SetAutoAdminPassword`, and inventory commands run manually through the API (`DeviceInformation`, `InstalledApplicationList`, `CertificateList`, `ProfileList`, `SecurityInfo`, `UserList`).

Fleet never deletes commands it needs to determine a host's state, such as `DeviceLock`, `EraseDevice`, `EnableLostMode`, `DisableLostMode`, and `AccountConfiguration`, or any command type not listed above. Fleet also keeps a command past this window while it's referenced by a host's current profiles, bootstrap package, pending app installations, recovery lock or managed local account rotation, or Enrollment Profile renewal.

Set to `0` to turn off this cleanup. Otherwise, the minimum is `1h`. Lower values fail validation.

- Default value: `720h` (30 days)
- Environment variable: `FLEET_MDM_APPLE_COMMAND_CLEANUP_STANDARD_RETENTION`
- Config file format:
  ```yaml
  mdm:
    apple_command_cleanup_standard_retention: 2160h
  ```

### mdm.apple_command_cleanup_max_row_deletions_per_run

The maximum number of Apple MDM command queue entries Fleet deletes each time the cleanup runs. The cleanup runs hourly. Each entry is one command sent to one host, along with that host's result.

Raise this value to clear a large backlog faster, at the cost of more database load per run. Set to `0` to stop deleting queue entries.

- Default value: 1000
- Environment variable: `FLEET_MDM_APPLE_COMMAND_CLEANUP_MAX_ROW_DELETIONS_PER_RUN`
- Config file format:
  ```yaml
  mdm:
    apple_command_cleanup_max_row_deletions_per_run: 5000
  ```

### mdm.apple_command_cleanup_max_command_deletions_per_run

The maximum number of Apple MDM commands Fleet deletes each time the cleanup runs. A command is the payload shared by every host it was sent to. Fleet deletes a command only after no host's queue entry or result refers to it, and only after it's more than 24 hours old. Set to `0` to stop deleting commands.

- Default value: 1000
- Environment variable: `FLEET_MDM_APPLE_COMMAND_CLEANUP_MAX_COMMAND_DELETIONS_PER_RUN`
- Config file format:
  ```yaml
  mdm:
    apple_command_cleanup_max_command_deletions_per_run: 5000
  ```

### mdm.windows_wstep_identity_cert_bytes

The content of the Windows WSTEP identity certificate. An X.509 certificate, PEM-encoded.
- Default value: ""
- Environment variable: `FLEET_MDM_WINDOWS_WSTEP_IDENTITY_CERT_BYTES`
- Config file format:
  ```
  mdm:
   windows_wstep_identity_cert_bytes: |
      -----BEGIN CERTIFICATE-----
      ... PEM-encoded content ...
      -----END CERTIFICATE-----
  ```

Before Fleet 4.95.0, Fleet encrypted Windows BitLocker recovery keys with this certificate. Fleet now encrypts them with [`server_private_key`](#server-private-key), so replacing or renewing the certificate doesn't affect them.

Fleet re-encrypts keys escrowed by an earlier version with `server_private_key` automatically, starting ten minutes after the upgraded server starts. This requires both `server_private_key` and this certificate and key. If the configured certificate and key can't decrypt one of these keys, the host shows "Enforcing" and escrows a new key when it comes online.

### mdm.windows_wstep_identity_key_bytes

The content of the Windows WSTEP identity key. An RSA private key, PEM-encoded.
- Default value: ""
- Environment variable: `FLEET_MDM_WINDOWS_WSTEP_IDENTITY_KEY_BYTES`
- Config file format:
  ```
  mdm:
    windows_wstep_identity_key_bytes: |
      -----BEGIN RSA PRIVATE KEY-----
      ... PEM-encoded content ...
      -----END RSA PRIVATE KEY-----
  ```

### mdm.windows_command_retention

The minimum time since Windows MDM command history was recorded, or last updated, before the hourly cleanup deletes it. Command history is the raw responses devices send when they check in, the per-command results parsed from those responses, and the commands themselves once no result and no queued delivery refers to them. Deleted commands no longer appear in a host's MDM command history.

Two things are kept regardless of age: commands still queued for a device that hasn't acknowledged them, and the wipe command a host's wiped status depends on. Set it to `0` to disable the cleanup.

- Default value: `720h` (30 days)
- Environment variable: `FLEET_MDM_WINDOWS_COMMAND_RETENTION`
- Config file format:
  ```yaml
  mdm:
    windows_command_retention: 336h
  ```

### mdm.apple_command_cleanup_short_retention

How long Fleet keeps completed Apple MDM commands that it generates on a recurring schedule before deleting them from the command queue. This covers refetch commands (`REFETCH-*`), device name updates (`DEVNAME-*`), App Store (VPP) install verification commands (`VERIFY-VPP-INSTALLS-*`), and `DeclarativeManagement` sync commands. Fleet also uses this window to purge inactive commands, such as a profile install superseded by a newer one or commands cleared when a host re-enrolled.

Fleet only deletes a command after the host responds with a final status (`Acknowledged`, `Error`, or `CommandFormatError`) or it has been marked inactive and would never be sent. Deleted commands no longer appear in the host's MDM commands list.

Set to `0` to turn off this cleanup. Otherwise, the minimum is `1h`. Lower values fail validation.

- Default value: `24h` (1 day)
- Environment variable: `FLEET_MDM_APPLE_COMMAND_CLEANUP_SHORT_RETENTION`
- Config file format:
  ```yaml
  mdm:
    apple_command_cleanup_short_retention: 48h
  ```

### mdm.apple_command_cleanup_standard_retention

How long Fleet keeps other completed Apple MDM commands before deleting them from the command queue. This covers profile installs and removals (`InstallProfile`, `RemoveProfile`), app installs (`InstallApplication`, `InstallEnterpriseApplication`), `DeviceConfigured`, `DeviceLocation`, recovery lock commands (`SetRecoveryLock`, `VerifyRecoveryLock`), `SetAutoAdminPassword`, and inventory commands run manually through the API (`DeviceInformation`, `InstalledApplicationList`, `CertificateList`, `ProfileList`, `SecurityInfo`, `UserList`).

Fleet never deletes commands it needs to determine a host's state, such as `DeviceLock`, `EraseDevice`, `EnableLostMode`, `DisableLostMode`, and `AccountConfiguration`, or any command type not listed above. Fleet also keeps a command past this window while it's referenced by a host's current profiles, bootstrap package, pending app installations, recovery lock or managed local account rotation, or Enrollment Profile renewal.

Set to `0` to turn off this cleanup. Otherwise, the minimum is `1h`. Lower values fail validation.

- Default value: `720h` (30 days)
- Environment variable: `FLEET_MDM_APPLE_COMMAND_CLEANUP_STANDARD_RETENTION`
- Config file format:
  ```yaml
  mdm:
    apple_command_cleanup_standard_retention: 2160h
  ```

### mdm.apple_command_cleanup_max_row_deletions_per_run

The maximum number of Apple MDM command queue entries Fleet deletes each time the cleanup runs. The cleanup runs hourly. Each entry is one command sent to one host, along with that host's result.

Raise this value to clear a large backlog faster, at the cost of more database load per run. Set to `0` to stop deleting queue entries.

- Default value: 1000
- Environment variable: `FLEET_MDM_APPLE_COMMAND_CLEANUP_MAX_ROW_DELETIONS_PER_RUN`
- Config file format:
  ```yaml
  mdm:
    apple_command_cleanup_max_row_deletions_per_run: 5000
  ```

### mdm.apple_command_cleanup_max_command_deletions_per_run

The maximum number of Apple MDM commands Fleet deletes each time the cleanup runs. A command is the payload shared by every host it was sent to. Fleet deletes a command only after no host's queue entry or result refers to it, and only after it's more than 24 hours old. Set to `0` to stop deleting commands.

- Default value: 1000
- Environment variable: `FLEET_MDM_APPLE_COMMAND_CLEANUP_MAX_COMMAND_DELETIONS_PER_RUN`
- Config file format:
  ```yaml
  mdm:
    apple_command_cleanup_max_command_deletions_per_run: 5000
  ```

### mdm.windows_enrollment_retention

How long Fleet keeps a Windows MDM enrollment that is orphaned or superseded before the hourly cleanup deletes it, along with its queued commands, command results, and stored responses. An enrollment is orphaned when its host has been deleted from Fleet and the device hasn't re-enrolled, and superseded when the same host has a newer enrollment. The window starts when the host is deleted or the enrollment was last updated, whichever is later.

Enrollments are kept after a host is deleted so that a device that's still online relinks to a new host record when fleetd re-enrolls it. If you use host expiry, a device that stays offline for longer than the expiry window plus this value has to be unenrolled and re-enrolled manually. Set it to `0` to disable the cleanup.

- Default value: `720h` (30 days)
- Environment variable: `FLEET_MDM_WINDOWS_ENROLLMENT_RETENTION`
- Config file format:
  ```yaml
  mdm:
    windows_enrollment_retention: 336h
  ```

### mdm.sso_rate_limit_per_minute

The number of requests per minute allowed to [Initiate SSO during DEP enrollment](https://github.com/fleetdm/fleet/blob/main/docs/Contributing/reference/api-for-contributors.md#initiate-sso-during-dep-enrollment) and
[Complete SSO during DEP enrollment](https://github.com/fleetdm/fleet/blob/main/docs/Contributing/reference/api-for-contributors.md#complete-sso-during-dep-enrollment) endpoints, combined.

The best practice is to set this to 3x the number of employees onboarding simultaneously (e.g., 300 for 100 end users). This gives breathing room to prevent issues from multiple setup requests while limiting exposure to unauthorized access attempts.

- Default value: 10 (same rate limit for [Log in endpoint](https://fleetdm.com/docs/rest-api/rest-api#log-in))
- Environment variable: `FLEET_MDM_SSO_RATE_LIMIT_PER_MINUTE`
- Config file format:
  ```yaml
  mdm:
    sso_rate_limit_per_minute: 200
  ```

### mdm.certificate_profiles_limit

If you're using Fleet to [deploy certificates](https://fleetdm.com/guides/connect-end-user-to-wifi-with-certificate) from a third-party certificate authority (CA), this is the maximum number of Apple (macOS, iOS, iPadOS), certificate configuration profiles Fleet installs (`InstallProfile` command) every 30 seconds. Each install also requests a certificate from your CA, so this limit also caps CA requests to the same number per 30 seconds.

The profile reconciler runs approximately every 30 seconds. The best practice is to set this at a level that is half or less the number that can be handled by your certificate authority in one minute. If a profile for instance is uploaded that references a SCEP server which can handle 100 transactions per minute, best practice would be to set this to 50 or less. Lower values will mean that a profile potentially takes longer to be sent to all hosts targeted by it, with a tradeoff that it will result in lower Certificate Authority load.

For a fleet with 10,000 hosts targeted by a newly-uploaded profile containing Certificate Authority variables, a setting of 100 would mean that it would take 100 runs of the profile reconciler, or, at least 50 minutes, for all 10,000 certificate profiles to be sent.

Currently this limit only applies to the Apple profile reconciler. Windows and Android support will be added soon. Additionally, newly enrolling ADE hosts do not count toward and are not affected by this limit, so as not to delay onboarding.

- Default value: 100
- Environment variable: `FLEET_MDM_CERTIFICATE_PROFILES_LIMIT`
- Config file format:
  ```yaml
  mdm:
    certificate_profiles_limit: 50
  ```

### mdm.apple_vpp_app_metadata_api_bearer_token

By default, Fleet retrieves [Apple App Store (VPP) metadata](https://developer.apple.com/documentation/devicemanagement/get-your-apps-metadata) from Apple using an API token from Fleet's Apple Developer account. This API token is hosted on fleetdm.com.

If you have an [Apple Developer account that is enabled as an MDM vendor](https://developer.apple.com/help/account/service-configurations/apps-and-books-for-organizations), you can optionally configure Fleet with your own API token. This way, Fleet can directly communicate with Apple.

- Default value: none
- Environment variable: `FLEET_MDM_APPLE_VPP_APP_METADATA_API_BEARER_TOKEN`
- Config file format:
  ```yaml
  mdm:
    apple_vpp_app_metadata_api_bearer_token: eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ92eyJzdWIiOiIxMjM0NTY3ODkwIiwibmFtZSI6Ikp
  ```

### mdm.enable_custom_disk_encryption

> `mdm.enable_custom_filevault` is deprecated as of Fleet 4.90.0 and `mdm.enable_custom_os_updates_and_filevault` is deprecated as of Fleet 4.87.0. Both are maintained for backwards compatibility. Please use `mdm.enable_custom_disk_encryption` instead. As of Fleet 4.87.0, custom OS updates are enabled by default.

*Available in Fleet Premium.*

For macOS, allows users to add custom macOS [configuration profiles](https://fleetdm.com/guides/custom-os-settings) for FileVault, including [FDEFileVault](https://developer.apple.com/documentation/devicemanagement/fdefilevault), [FDEFileVaultOptions](https://developer.apple.com/documentation/devicemanagement/fdefilevaultoptions), and [FDERecoveryKeyEscrow](https://developer.apple.com/documentation/devicemanagement/fderecoverykeyescrow) configuration profiles.

For Windows, allows users to add custom Windows profiles for BitLocker.

> Enabling this option may cause conflicts between your custom disk encryption configuration profiles and the profiles Fleet manages under the hood when [Fleet's disk encryption](https://fleetdm.com/guides/enforce-disk-encryption) is enabled.

See the [Custom disk encryption profiles guide](https://fleetdm.com/guides/custom-disk-encryption-profiles) for step-by-step instructions.

- Default value: `false`
- Environment variable: `FLEET_MDM_ENABLE_CUSTOM_DISK_ENCRYPTION`
- Config file format:
  ```yaml
  mdm:
    enable_custom_disk_encryption: false
  ```

### mdm.allow_all_declarations

> Enable this feature flag to deploy any device-scoped, configuration [declaration (DDM profile)](https://developer.apple.com/documentation/devicemanagement/devicemanagement-declarations) with Fleet. Assets and user-scoped declarations are [coming in Fleet 4.90](https://github.com/fleetdm/fleet/issues/38986). At the same time, Fleet will enable this feature flag out-of-the-box. Custom activations require `mdm.allow_custom_activations`.

If disabled (default), Fleet doesn't allow [these configurations](https://github.com/fleetdm/fleet/blob/9589631a7f25a342ed24571c08deffbc959661ec/server/fleet/apple_mdm.go#L704-L717).

[Asset](https://developer.apple.com/documentation/devicemanagement/devicemanagement-declarations#Assets) declarations require additional infrastructure. You need to self-host the asset and include the URL in the [declaration](https://developer.apple.com/documentation/devicemanagement/assetdata#Asset-example).

Enabling this bypasses checks for forbidden declaration types, reserved identifiers, and required prefixes.

- Default value: `false`
- Environment variable: `FLEET_MDM_ALLOW_ALL_DECLARATIONS`
- Config file format:
  ```yaml
  mdm:
    allow_all_declarations: true
  ```

### mdm.allow_custom_activations

*Available in Fleet Premium.*

> On macOS 26.5, an invalid predicate can leave a host unmanageable, and you can't recover it remotely. Apple tracks this as FB24193230. Test each predicate on one host before you add the profile to more hosts.

Allows users to add custom [activations](https://developer.apple.com/documentation/devicemanagement/activationsimple) to Apple configuration declarations (DDM profiles), using the API or GitOps. Apple defines predicate syntax, so Fleet can't check a predicate before it reaches a host.

You can remove an activation you already added, whether or not this setting is turned on.

- Default value: `false`
- Environment variable: `FLEET_MDM_ALLOW_CUSTOM_ACTIVATIONS`
- Config file format:
  ```yaml
  mdm:
    allow_custom_activations: true
  ```

### mdm.allow_orbit_end_user_auth_bypass

Controls whether fleetd can enroll a host into a fleet that requires [end user authentication](https://fleetdm.com/guides/end-user-authentication) without the end user signing in to your identity provider (IdP).

When `true` (default), Fleet skips sign-in for hosts whose fleetd can't prompt for it: fleetd older than 1.50.0, installers built with `fleetctl package --bypass-end-user-auth`, and macOS hosts. Anyone with the fleet's enroll secret can use this to skip sign-in.

When `false`, Fleet blocks those hosts with `END_USER_AUTH_REQUIRED`. Linux and Windows hosts need fleetd 1.50.0 or later. macOS hosts can only enroll by turning on MDM through automatic enrollment (ADE) or the `/enroll` link, which both require sign-in.

Either way, hosts that already enrolled, and Windows hosts that signed in during MDM enrollment, aren't prompted again.

- Default value: `true`
- Environment variable: `FLEET_MDM_ALLOW_ORBIT_END_USER_AUTH_BYPASS`
- Config file format:
  ```yaml
  mdm:
    allow_orbit_end_user_auth_bypass: false
  ```

### mdm.windows_one_time_enroll_secrets

When enabled, Fleet installs fleetd on Windows hosts that turn on MDM (Microsoft Entra, Windows Autopilot, or **Settings > Accounts > Access work or school**) with a one-time enroll secret for that device instead of the global or fleet-level enroll secret. This keeps the shared enroll secret off the device. The setting only affects Windows hosts that have MDM turned on. If fleetd was already installed when a host turned on MDM, Fleet doesn't reinstall it, so the host keeps its original enroll secret.

Fleet delivers the secret on the fleetd install command and through the Fleet-managed "Fleetd enroll secret" configuration profile. Orbit and osquery can each use the secret once, and the second one has to enroll within 60 minutes of the first.

- Recovery: a host that has to enroll again, for example because its node key was deleted, needs a new one-time enroll secret. To issue one, resend the "Fleetd enroll secret" profile from **Host details > OS settings**. fleetd picks it up at the host's next MDM check-in, without a reinstall or restart (requires fleetd v1.63.0). Hosts with an older fleetd need fleetd reinstalled instead. End users can't resend this profile from the **My device** page.
- Deleted hosts: a deleted Windows host that has MDM turned on enrolls again on its own. [Learn more](https://fleetdm.com/guides/enroll-hosts#delete-a-host).
- Shared enroll secrets: Fleet doesn't let a global or fleet-level enroll secret enroll fleetd as a Windows host that has MDM turned on or is registered in Windows Autopilot. This includes a deleted host whose device still has MDM turned on. Refused attempts are recorded as `host_enrollment_rejected` activities.
- Okta conditional access: Fleet doesn't let a global enroll secret get a [conditional access](https://fleetdm.com/guides/okta-conditional-access-integration) certificate for a Windows host. Certificate profiles copied from Fleet before one-time challenges stop renewing until you copy and redeploy them.
- Re-imaged devices: Fleet isn't notified when MDM is turned off on a device (re-imaged, disconnected in **Settings > Accounts > Access work or school**, or unenrolled with a script), so Fleet still treats the device as enrolled, even after you delete its host. Such a device can't enroll fleetd with a package. To bring it back, enroll it in MDM again with Windows Autopilot, Microsoft Entra, or **Settings > Accounts > Access work or school**. Fleet then replaces the old enrollment and installs fleetd with a one-time enroll secret. If the device can't enroll in MDM again, delete its host in Fleet. Fleet removes the old enrollment after the `mdm.windows_enrollment_retention` period (30 days by default), and fleetd can then enroll with a package.
- Reserved names: custom configuration profiles can't be named "Fleetd enroll secret". Custom configuration profiles and MDM commands can't use `$FLEET_HOST_SECRET_` variables.

When you turn this setting off, Fleet removes the "Fleetd enroll secret" profiles and stops accepting the one-time enroll secrets it delivered. Secrets that weren't used yet work again if you turn the setting back on. Hosts that enrolled with a one-time enroll secret can't enroll again, for example after losing their node key, until you turn the setting back on or reinstall fleetd with a package built with a global or fleet-level enroll secret.

- Default value: `false`
- Environment variable: `FLEET_MDM_WINDOWS_ONE_TIME_ENROLL_SECRETS`
- Config file format:
  ```yaml
  mdm:
    windows_one_time_enroll_secrets: true
  ```

### mdm.android_one_time_enroll_secrets

When enabled, Fleet delivers a one-time enroll secret for each Android host to the Fleet Android agent, in the agent's managed configuration, instead of the fleet's enroll secret. The secret is bound to the host and can be used once.

- Recovery: after the agent uses its secret, the next managed configuration Fleet sends the host carries a new one. If the agent has to enroll again before that, for example because its node key was deleted, Fleet refuses it and sends the host a new secret. The agent picks the new secret up the next time the app starts.
- Deleted hosts: a deleted Android host comes back when the device next reports to Fleet, and Fleet then sends the agent a new secret.
- Shared enroll secrets: Fleet doesn't let a global or fleet-level enroll secret enroll as an existing Android host, or with the ID of an Android device Fleet manages, including a device whose host was deleted. Refused attempts are recorded as `host_enrollment_rejected` activities.

When you turn this setting off, Fleet stops accepting the one-time enroll secrets it delivered, and sends the fleet's enroll secret the next time it updates a host's agent configuration (when the host's apps or certificates change). Until then, an Android host whose agent has to enroll again, for example because its node key was deleted, can't enroll.

- Default value: `false`
- Environment variable: `FLEET_MDM_ANDROID_ONE_TIME_ENROLL_SECRETS`
- Config file format:
  ```yaml
  mdm:
    android_one_time_enroll_secrets: true
  ```

### mdm.apple_one_time_enroll_secrets

When enabled, Fleet delivers a one-time, device-scoped enroll secret to each macOS host enrolled in Fleet MDM instead of a global or fleet-level enroll secret. The secret is embedded in the "Fleetd configuration" profile and is bound to the host's hardware UUID and serial number. Orbit and osquery can each use it once.

A host that needs to re-enroll, for example after its node key has been deleted or its local orbit installation corrupted, needs a new one-time enroll secret. To issue one, resend the "Fleetd configuration" profile from the host's **Controls** tab. End users can't resend this profile from the **My device** page when this setting is enabled.

Fleet also denies enrollment attempts that use a global or fleet-level enroll secret for a macOS host that is enrolled in Fleet MDM or assigned to Fleet in Apple Business. Denied attempts are recorded as `host_enrollment_rejected` activities.

Fleet also doesn't let a global enroll secret get an Okta [conditional access](https://fleetdm.com/guides/okta-conditional-access-integration) certificate for Apple hosts. Profiles copied from Fleet before one-time challenges stop renewing until you copy and redeploy them.

This setting requires that every Mac enrolled in Fleet MDM runs fleetd installed by Fleet MDM, so it reads the enroll secret from the "Fleetd configuration" profile. Macs running a fleetd package built with a global or fleet-level enroll secret won't be able to re-enroll.

- Default value: `false`
- Environment variable: `FLEET_MDM_APPLE_ONE_TIME_ENROLL_SECRETS`
- Config file format:
  ```yaml
  mdm:
    apple_one_time_enroll_secrets: true
  ```

### fleet_allow_bootstrap_package_during_migration

> **Deprecated.** Use the **Install during migration** option in **Controls > Setup experience > Bootstrap package** (`macos_enable_bootstrap_package_during_migration` in [YAML](https://fleetdm.com/docs/configuration/yaml-files#setup-experience)) instead. This environment variable will be removed in a future major release.

When set to `1` or `true`, this environment variable enables Fleet to install bootstrap packages on hosts assigned to Fleet in Apple Business during MDM migration, including re-enrollment via `sudo profiles renew -type enrollment`. It applies to all fleets, even if **Install during migration** isn't checked. It doesn't affect hosts that turn on MDM manually.

When you upgrade to Fleet 4.95, if this variable is set, a one-time database migration checks **Install during migration** for every fleet that has a bootstrap package. If your fleets are managed with GitOps, the next GitOps run unchecks the option unless `macos_enable_bootstrap_package_during_migration: true` is in your YAML. While the variable is set, Fleet logs a deprecation warning on startup and installs the bootstrap package during migration either way.

To stop using this variable, check **Install during migration**, or set `macos_enable_bootstrap_package_during_migration: true` in your YAML, for every fleet that has a bootstrap package. Then remove the variable.

This is only supported as an environment variable.

- Environment variable: `FLEET_ALLOW_BOOTSTRAP_PACKAGE_DURING_MIGRATION`


### silent_migration_enrollment_profile

Specifies the original enrollment profile from the previous MDM, used by Fleet for migrated Apple hosts during SCEP certificate renewal. This profile ensures that migrated hosts can renew their SCEP certificates without requiring re-enrollment or user interaction, enabling seamless MDM migration. Required when migrating hosts from another MDM to Fleet to maintain uninterrupted certificate management.

The enrollment profile must be base64-encoded. This is only supported as an environment variable. 

In the profile's SCEP payload, set `Challenge` to `$FLEET_VAR_SILENT_MIGRATION_SCEP_CHALLENGE`. Fleet replaces it with a one-time challenge for each host when it sends the renewal. This variable is only supported in this profile, not in configuration profiles.

Profiles set up before Fleet 4.94.0 that contain Fleet's static SCEP challenge instead keep working. Fleet logs an error at startup if the profile contains neither the variable nor the static challenge.

- Environment variable: `FLEET_SILENT_MIGRATION_ENROLLMENT_PROFILE`
- Note: If you are experiencing systems failing SCEP renewal, please contact [Fleet support](https://fleetdm.com/support).

## Conditional access

### conditional_access_cert_serial_format

Specifies the format for parsing certificate serial numbers from the `X-Client-Cert-Serial` header during Okta conditional access authentication.

Different load balancers/reverse proxies send certificate serial numbers in different formats:
- AWS ALB sends serial numbers in **hexadecimal** format (e.g., `A` for serial 10)
- Caddy sends serial numbers in **decimal** format (e.g., `10` for serial 10)

This configuration allows Fleet to correctly parse the serial number regardless of the proxy being used.

- Default value: `hex`
- Environment variable: `FLEET_CONDITIONAL_ACCESS_CERT_SERIAL_FORMAT`
- Config file format:
  ```yaml
  conditional_access:
    cert_serial_format: decimal
  ```

## Partnerships

### partnerships_enable_secureframe

When enabled, end user's who select **Fleet Desktop > About Fleet** will be navigated to the fleetdm.com/better page with [Secureframe](https://secureframe.com/) branding. See the page here: https://fleetdm.com/better?utm_content=secureframe

- Default value: `false`
- Environment variable: `FLEET_PARTNERSHIPS_ENABLE_SECUREFRAME`
- Config file format:
  ```
  partnerships:
    enable_secureframe: true
  ```

<h2 id="running-with-systemd">Running with systemd</h2>

This content was moved to [Systemd](http://fleetdm.com/docs/deploy/system-d) on Sept 6th, 2023.

<h2 id="using-a-proxy">Using a proxy</h2>

This content was moved to [Proxies](http://fleetdm.com/docs/deploy/proxies) on Sept 6th, 2023.

<h2 id="configuring-single-sign-on-sso">Configuring single sign-on (SSO)</h2>

This content was moved to [Single sign-on (SSO)](http://fleetdm.com/docs/deploy/single-sign-on-sso) on Sept 6th, 2023.

<h2 id="public-ips-of-devices">Public IPs of devices</h2>

This content was moved to [Public IPs](http://fleetdm.com/docs/deploy/public-ip) on Sept 6th, 2023.


<meta name="pageOrderInSection" value="100">
<meta name="description" value="This page includes resources for configuring the Fleet binary, managing osquery configurations, and running with systemd.">
<meta name="keywordsForDocsearch" value="server config, env vars, yaml config, log routing, log streaming, log shipping, server flags, cli flags, session expiry, secrets management, high availability">
