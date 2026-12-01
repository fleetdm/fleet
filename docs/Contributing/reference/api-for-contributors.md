# API for contributors

🚧 **Don't use these API endpoints.** Please use the [public Fleet REST API documentation](https://fleetdm.com/docs/using-fleet/rest-api) instead.

The API endpoints in this document are only used when contributing to Fleet. They're for the Fleet UI, Fleet Desktop, and `fleetctl` clients and frequently change to reflect current functionality. Other usage of these endpoints will have unintended consequences.

If you see an endpoint documented here that you'd like to use, please [file a feature request](https://github.com/fleetdm/fleet/issues/new/choose) to bring it into the stable API.

- [Authentication](#authentication)
- [Packs](#packs)
- [Mobile device management (MDM)](#mobile-device-management-mdm)
- [Get or apply configuration files](#get-or-apply-configuration-files)
- [Live report](#live-report)
- [Trigger cron schedule](#trigger-cron-schedule)
- [Fleet-desktop-token-authenticated routes](#Fleet-desktop-token-authenticated-routes)
- [Orbit-authenticated routes](#orbit-authenticated-routes)
- [Setup](#setup)
- [Scripts](#scripts)
- [Software](#software)
- [Certificates](#certificates)
- [Users](#users)
- [Organization logo](#organization-logo)
- [Calendar webhook](#calendar-webhook)
- [Conditional access](#conditional-access)
- [Host identity](#host-identity)

## Authentication

### Create session

`POST /api/v1/fleet/sessions`

#### Parameters

| Name | Type | In | Description |
| token | string | body | **Required**. The token retrieved from the magic link email. |

#### Response

See [the Log in endpoint](https://fleetdm.com/docs/rest-api/rest-api#log-in) for the current
successful response format.

## Packs

Reports in Fleet is the best practice for collecting data from hosts. To learn how to add reports, [check out the docs here](https://fleetdm.com/docs/using-fleet/fleet-ui#schedule-a-query).

The API routes to control packs are supported for backwards compatibility.

- [Create pack](#create-pack)
- [Modify pack](#modify-pack)
- [Get pack](#get-pack)
- [List packs](#list-packs)
- [Delete pack](#delete-pack)
- [Delete pack by ID](#delete-pack-by-id)
- [Get scheduled queries in a pack](#get-scheduled-queries-in-a-pack)
- [Add scheduled query to a pack](#add-scheduled-query-to-a-pack)
- [Get scheduled query](#get-scheduled-query)
- [Modify scheduled query](#modify-scheduled-query)
- [Delete scheduled query](#delete-scheduled-query)

### Create pack

`POST /api/v1/fleet/packs`

#### Parameters

| Name        | Type   | In   | Description                                                             |
| ----------- | ------ | ---- | ----------------------------------------------------------------------- |
| name        | string | body | **Required**. The pack's name.                                          |
| description | string | body | The pack's description.                                                 |
| host_ids    | list   | body | A list containing the targeted host IDs.                                |
| label_ids   | list   | body | A list containing the targeted label's IDs.                             |
| fleet_ids    | list   | body | _Available in Fleet Premium_ A list containing the targeted fleets' IDs. |

#### Example

`POST /api/v1/fleet/packs`

##### Request query parameters

```json
{
  "description": "Collects osquery data.",
  "host_ids": [],
  "label_ids": [6],
  "name": "query_pack_1"
}
```

##### Default response

`Status: 200`

```json
{
  "pack": {
    "created_at": "0001-01-01T00:00:00Z",
    "updated_at": "0001-01-01T00:00:00Z",
    "id": 17,
    "name": "query_pack_1",
    "description": "Collects osquery data.",
    "query_count": 0,
    "total_hosts_count": 223,
    "host_ids": [],
    "label_ids": [
      6
    ],
    "team_ids": [],
    "fleet_ids": []
  }
}
```

### Modify pack

`PATCH /api/v1/fleet/packs/{id}`

#### Parameters

| Name        | Type    | In   | Description                                                             |
| ----------- | ------- | ---- | ----------------------------------------------------------------------- |
| id          | integer | path | **Required.** The pack's id.                                            |
| name        | string  | body | The pack's name.                                                        |
| description | string  | body | The pack's description.                                                 |
| host_ids    | list    | body | A list containing the targeted host IDs.                                |
| label_ids   | list    | body | A list containing the targeted label's IDs.                             |
| fleet_ids    | list    | body | _Available in Fleet Premium_ A list containing the targeted fleets' IDs. |

#### Example

`PATCH /api/v1/fleet/packs/{id}`

##### Request query parameters

```json
{
  "description": "MacOS hosts are targeted",
  "host_ids": [],
  "label_ids": [7]
}
```

##### Default response

`Status: 200`

```json
{
  "pack": {
    "created_at": "2021-01-25T22:32:45Z",
    "updated_at": "2021-01-25T22:32:45Z",
    "id": 17,
    "name": "Title2",
    "description": "MacOS hosts are targeted",
    "query_count": 0,
    "total_hosts_count": 110,
    "host_ids": [],
    "label_ids": [
      7
    ],
    "team_ids": [],
    "fleet_ids": []
  }
}
```

### Get pack

`GET /api/v1/fleet/packs/{id}`

#### Parameters

| Name | Type    | In   | Description                  |
| ---- | ------- | ---- | ---------------------------- |
| id   | integer | path | **Required.** The pack's id. |

#### Example

`GET /api/v1/fleet/packs/17`

##### Default response

`Status: 200`

```json
{
  "pack": {
    "created_at": "2021-01-25T22:32:45Z",
    "updated_at": "2021-01-25T22:32:45Z",
    "id": 17,
    "name": "Title2",
    "description": "MacOS hosts are targeted",
    "disabled": false,
    "type": null,
    "query_count": 0,
    "total_hosts_count": 110,
    "host_ids": [],
    "label_ids": [
      7
    ],
    "team_ids": [],
    "fleet_ids": []
  }
}
```

### List packs

`GET /api/v1/fleet/packs`

#### Parameters

| Name            | Type   | In    | Description                                                                                                                   |
| --------------- | ------ | ----- | ----------------------------------------------------------------------------------------------------------------------------- |
| order_key       | string | query | What to order results by. Can be any column in the packs table.                                                               |
| order_direction | string | query | **Requires `order_key`**. The direction of the order given the order key. Options include `asc` and `desc`. Default is `asc`. |

#### Example

`GET /api/v1/fleet/packs`

##### Default response

`Status: 200`

```json
{
  "packs": [
    {
      "created_at": "2021-01-05T21:13:04Z",
      "updated_at": "2021-01-07T19:12:54Z",
      "id": 1,
      "name": "pack_number_one",
      "description": "This pack has a description",
      "disabled": true,
      "query_count": 1,
      "total_hosts_count": 53,
      "host_ids": [],
      "label_ids": [
        8
      ],
      "team_ids": [],
      "fleet_ids": []
    },
    {
      "created_at": "2021-01-19T17:08:31Z",
      "updated_at": "2021-01-19T17:08:31Z",
      "id": 2,
      "name": "query_pack_2",
      "query_count": 5,
      "total_hosts_count": 223,
      "host_ids": [],
      "label_ids": [
        6
      ],
      "team_ids": [],
      "fleet_ids": []
    }
  ]
}
```

### Delete pack

Delete pack by name.

`DELETE /api/v1/fleet/packs/{name}`

#### Parameters

| Name | Type   | In   | Description                    |
| ---- | ------ | ---- | ------------------------------ |
| name | string | path | **Required.** The pack's name. |

#### Example

`DELETE /api/v1/fleet/packs/pack_number_one`

##### Default response

`Status: 200`


### Delete pack by ID

`DELETE /api/v1/fleet/packs/id/{id}`

#### Parameters

| Name | Type    | In   | Description                  |
| ---- | ------- | ---- | ---------------------------- |
| id   | integer | path | **Required.** The pack's ID. |

#### Example

`DELETE /api/v1/fleet/packs/id/1`

##### Default response

`Status: 200`


### Get scheduled queries in a pack

`GET /api/v1/fleet/packs/{id}/scheduled`

#### Parameters

| Name | Type    | In   | Description                  |
| ---- | ------- | ---- | ---------------------------- |
| id   | integer | path | **Required.** The pack's ID. |

#### Example

`GET /api/v1/fleet/packs/1/scheduled`

##### Default response

`Status: 200`

```json
{
  "scheduled": [
    {
      "created_at": "0001-01-01T00:00:00Z",
      "updated_at": "0001-01-01T00:00:00Z",
      "id": 49,
      "pack_id": 15,
      "name": "new_query",
      "report_id": 289,
      "report_name": "new_query",
      "query": "SELECT * FROM osquery_info",
      "interval": 456,
      "snapshot": false,
      "removed": true,
      "platform": "windows",
      "version": "4.6.0",
      "shard": null,
      "denylist": null
    },
    {
      "created_at": "0001-01-01T00:00:00Z",
      "updated_at": "0001-01-01T00:00:00Z",
      "id": 50,
      "pack_id": 15,
      "name": "new_title_for_my_query",
      "report_id": 288,
      "report_name": "new_title_for_my_query",
      "query": "SELECT * FROM osquery_info",
      "interval": 677,
      "snapshot": true,
      "removed": false,
      "platform": "windows",
      "version": "4.6.0",
      "shard": null,
      "denylist": null
    },
    {
      "created_at": "0001-01-01T00:00:00Z",
      "updated_at": "0001-01-01T00:00:00Z",
      "id": 51,
      "pack_id": 15,
      "name": "osquery_info",
      "report_id": 22,
      "report_name": "osquery_info",
      "query": "SELECT i.*, p.resident_size, p.user_time, p.system_time, time.minutes AS counter FROM osquery_info i, processes p, time WHERE p.pid = i.pid;",
      "interval": 6667,
      "snapshot": true,
      "removed": false,
      "platform": "windows",
      "version": "4.6.0",
      "shard": null,
      "denylist": null
    }
  ]
}
```

### Add scheduled query to a pack

`POST /api/v1/fleet/schedule`

#### Parameters

| Name     | Type    | In   | Description                                                                                                   |
| -------- | ------- | ---- | ------------------------------------------------------------------------------------------------------------- |
| pack_id  | integer | body | **Required.** The pack's ID.                                                                                  |
| report_id | integer | body | **Required.** The query's ID.                                                                                 |
| interval | integer | body | **Required.** The amount of time, in seconds, the query waits before running.                                 |
| snapshot | boolean | body | **Required.** Whether the queries logs show everything in its current state.                                  |
| removed  | boolean | body | **Required.** Whether "removed" actions should be logged.                                                     |
| platform | string  | body | The computer platform where this query will run (other platforms ignored). Empty value runs on all platforms. |
| shard    | integer | body | Restrict this query to a percentage (1-100) of target hosts.                                                  |
| version  | string  | body | The minimum required osqueryd version installed on a host.                                                    |

#### Example

`POST /api/v1/fleet/schedule`

#### Request body

```json
{
  "interval": 120,
  "pack_id": 15,
  "report_id": 23,
  "removed": true,
  "shard": null,
  "snapshot": false,
  "version": "4.5.0",
  "platform": "windows"
}
```

##### Default response

`Status: 200`

```json
{
  "scheduled": {
    "created_at": "0001-01-01T00:00:00Z",
    "updated_at": "0001-01-01T00:00:00Z",
    "id": 56,
    "pack_id": 17,
    "name": "osquery_events",
    "report_id": 23,
    "report_name": "osquery_events",
    "query": "SELECT name, publisher, type, subscriptions, events, active FROM osquery_events;",
    "interval": 120,
    "snapshot": false,
    "removed": true,
    "platform": "windows",
    "version": "4.5.0",
    "shard": 10
  }
}
```

### Get scheduled query

`GET /api/v1/fleet/schedule/{id}`

#### Parameters

| Name | Type    | In   | Description                             |
| ---- | ------- | ---- | --------------------------------------- |
| id   | integer | path | **Required.** The scheduled query's ID. |

#### Example

`GET /api/v1/fleet/schedule/56`

##### Default response

`Status: 200`

```json
{
  "scheduled": {
    "created_at": "0001-01-01T00:00:00Z",
    "updated_at": "0001-01-01T00:00:00Z",
    "id": 56,
    "pack_id": 17,
    "name": "osquery_events",
    "report_id": 23,
    "report_name": "osquery_events",
    "query": "SELECT name, publisher, type, subscriptions, events, active FROM osquery_events;",
    "interval": 120,
    "snapshot": false,
    "removed": true,
    "platform": "windows",
    "version": "4.5.0",
    "shard": 10,
    "denylist": null
  }
}
```

### Modify scheduled query

`PATCH /api/v1/fleet/schedule/{id}`

#### Parameters

| Name     | Type    | In   | Description                                                                                                   |
| -------- | ------- | ---- | ------------------------------------------------------------------------------------------------------------- |
| id       | integer | path | **Required.** The scheduled query's ID.                                                                       |
| interval | integer | body | The amount of time, in seconds, the query waits before running.                                               |
| snapshot | boolean | body | Whether the queries logs show everything in its current state.                                                |
| removed  | boolean | body | Whether "removed" actions should be logged.                                                                   |
| platform | string  | body | The computer platform where this query will run (other platforms ignored). Empty value runs on all platforms. |
| shard    | integer | body | Restrict this query to a percentage (1-100) of target hosts.                                                  |
| version  | string  | body | The minimum required osqueryd version installed on a host.                                                    |

#### Example

`PATCH /api/v1/fleet/schedule/56`

#### Request body

```json
{
  "platform": ""
}
```

##### Default response

`Status: 200`

```json
{
  "scheduled": {
    "created_at": "2021-01-28T19:40:04Z",
    "updated_at": "2021-01-28T19:40:04Z",
    "id": 56,
    "pack_id": 17,
    "name": "osquery_events",
    "report_id": 23,
    "report_name": "osquery_events",
    "query": "SELECT name, publisher, type, subscriptions, events, active FROM osquery_events;",
    "interval": 120,
    "snapshot": false,
    "removed": true,
    "platform": "",
    "version": "4.5.0",
    "shard": 10
  }
}
```

### Delete scheduled query

`DELETE /api/v1/fleet/schedule/{id}`

#### Parameters

| Name | Type    | In   | Description                             |
| ---- | ------- | ---- | --------------------------------------- |
| id   | integer | path | **Required.** The scheduled query's ID. |

#### Example

`DELETE /api/v1/fleet/schedule/56`

##### Default response

`Status: 200`

---

## Mobile device management (MDM)

> Only Fleet MDM specific endpoints are located within the root /mdm/ path.

The MDM endpoints exist to support the related command-line interface sub-commands of `fleetctl`, such as `fleetctl generate mdm-apple` and `fleetctl get mdm-apple`, as well as the Fleet UI.

- [Generate Apple Business public key (ADE)](#generate-apple-business-public-key-ade)
- [Request Certificate Signing Request (CSR)](#request-certificate-signing-request-csr)
- [Upload APNS certificate](#upload-apns-certificate)
- [Add AB token](#add-ab-token)
- [Count AB tokens](#count-ab-tokens)
- [Turn off Apple MDM](#turn-off-apple-mdm)
- [Update AB token's fleets](#update-ab-tokens-fleets)
- [Renew AB token](#renew-ab-token)
- [Delete AB token](#delete-ab-token)
- [Renew VPP token](#renew-vpp-token)
- [Delete VPP token](#delete-vpp-token)
- [Batch-apply MDM custom settings](#batch-apply-mdm-custom-settings)
- [Batch-apply Apple asset declarations](#batch-apply-apple-asset-declarations)
- [Batch-apply packages](#batch-apply-packages)
- [Batch-apply App Store apps](#batch-apply-app-store-apps)
- [Get token to download package](#get-token-to-download-package)
- [Download package using a token](#download-package-using-a-token)
- [Initiate SSO during DEP enrollment](#initiate-sso-during-dep-enrollment)
- [Complete SSO during DEP enrollment](#complete-sso-during-dep-enrollment)
- [Rotate automatic enrollment token](#rotate-automatic-enrollment-token)
- [Over the air enrollment](#over-the-air-enrollment)
- [Get FileVault statistics](#get-filevault-statistics)
- [Get host's DEP assignment](#get-hosts-dep-assignment)
- [SCEP proxy](#scep-proxy)
- [Get Android Enterprise signup URL](#get-android-enterprise-signup-url)
- [Connect Android Enterprise](#connect-android-enterprise)
- [Get Android enrollment token](#get-android-enrollment-token)
- [Create Android enrollment token](#create-android-enrollment-token)
- [Get Android Enterprise server-sent event](#get-android-enterprise-server-sent-event)
- [Android Enterprise PubSub push endpoint](#android-enterprise-pubsub-push-endpoint)


### Generate Apple Business public key (ADE)

`GET /api/v1/fleet/mdm/apple/ab_public_key`

#### Example

`GET /api/v1/fleet/mdm/apple/ab_public_key`

##### Default response

`Status: 200`

```json
{
    "public_key": "23K9LCBGG26gc2AjcmV9Kz="
}
```

### Request Certificate Signing Request (CSR)

`GET /api/v1/fleet/mdm/apple/request_csr`

#### Example

`GET /api/v1/fleet/mdm/apple/request_csr`

##### Default response

```
Status: 200
```

```json
{
    "csr": "lKT5LCBJJ20gc2VjcmV0Cg="
}
```


### Upload APNS certificate

`POST /api/v1/fleet/mdm/apple/apns_certificate`

#### Parameters

| Name | Type | In | Description |
| ---- | ---- | -- | ----------- |
| certificate | file | form | *Required* The file containing the APNS certificate (.pem) |

#### Example

`POST /api/v1/fleet/mdm/apple/apns_certificate`

##### Request header

```http
Content-Length: 850
Content-Type: multipart/form-data; boundary=------------------------f02md47480und42y
```

##### Request body

```http
--------------------------f02md47480und42y
Content-Disposition: form-data; name="certificate"; filename="apns_cert.pem"
Content-Type: application/octet-stream

<CERTIFICATE_DATA>

--------------------------f02md47480und42y
```

##### Default response

`Status: 200`

### Add AB token

`POST /api/v1/fleet/ab_tokens`

#### Parameters

| Name | Type | In | Description |
| ---- | ---- | -- | ----------- |
| token | file | form | *Required* The file containing the token (.p7m) from Apple Business |

#### Example

`POST /api/v1/fleet/ab_tokens`

##### Request header

```http
Content-Length: 850
Content-Type: multipart/form-data; boundary=------------------------f02md47480und42y
```

##### Request body

```http
--------------------------f02md47480und42y
Content-Disposition: form-data; name="token"; filename="server_token_ab.p7m"
Content-Type: application/octet-stream

<TOKEN_DATA>

--------------------------f02md47480und42y
```

##### Default response

`Status: 200`

```json
{
  "ab_token": {
    "id": 1,
    "apple_id": "apple@example.com",
    "org_name": "Fleet Device Management Inc.",
    "mdm_server_url": "https://example.com/mdm/apple/mdm",
    "mdm_server_uuid": "8b8a8f1e-3c2d-4e5f-9a6b-7c8d9e0f1a2b",
    "renew_date": "2024-10-20T00:00:00Z",
    "default": true,
    "terms_expired": false,
    "token_invalid": false,
    "macos_fleet": null,
    "ios_fleet": null,
    "ipados_fleet": null,
    "byod_fleet": null
  },
  "ab_token": {
    "id": 1,
    "apple_id": "apple@example.com",
    "org_name": "Fleet Device Management Inc.",
    "mdm_server_url": "https://example.com/mdm/apple/mdm",
    "mdm_server_uuid": "8b8a8f1e-3c2d-4e5f-9a6b-7c8d9e0f1a2b",
    "renew_date": "2024-10-20T00:00:00Z",
    "default": true,
    "terms_expired": false,
    "token_invalid": false,
    "macos_fleet": null,
    "ios_fleet": null,
    "ipados_fleet": null,
    "byod_fleet": null
  }
}
```

### Count AB tokens

`GET /api/v1/fleet/ab_tokens/count`

Get the number of AB tokens on the Fleet server.

#### Parameters

None.

#### Example

`GET /api/v1/fleet/ab_tokens/count`

##### Default response

`Status: 200`

```json
{
  "count": 1
}
```

### Turn off Apple MDM

`DELETE /api/v1/fleet/mdm/apple/apns_certificate`

#### Example

`DELETE /api/v1/fleet/mdm/apple/apns_certificate`

##### Default response

`Status: 204`

### Update AB token's fleets

`PATCH /api/v1/fleet/ab_tokens/:id/fleets`

#### Parameters

| Name | Type | In | Description |
| ---- | ---- | -- | ----------- |
| id | integer | path | *Required* The Apple Business (AB) token's ID |
| macos_fleet_id | integer | body | macOS hosts are automatically added to this fleet when they appear in Apple Business. If not specified, defaults to "Unassigned". |
| ios_fleet_id | integer | body | iOS hosts are automatically added to this fleet when they appear in Apple Business. If not specified, defaults to "Unassigned". |
| ipados_fleet_id | integer | body | iPadOS hosts are automatically added to this fleet when they appear in Apple Business. If not specified, defaults to "Unassigned". |
| byod_fleet_id | integer | body | iOS/iPadOS BYOD hosts enrolling via Account-driven User Enrollment are automatically added to this fleet. If not specified, defaults to "Unassigned". |

#### Example

`PATCH /api/v1/fleet/ab_tokens/1/fleets`

##### Request body

```json
{
  "macos_fleet_id": 1,
  "ios_fleet_id": 2,
  "ipados_fleet_id": 3,
  "byod_fleet_id": 4
}
```

##### Default response

`Status: 200`

```json
{
  "ab_token": {
    "id": 1,
    "apple_id": "apple@example.com",
    "org_name": "Fleet Device Management Inc.",
    "mdm_server_url": "https://example.com/mdm/apple/mdm",
    "mdm_server_uuid": "8b8a8f1e-3c2d-4e5f-9a6b-7c8d9e0f1a2b",
    "renew_date": "2024-11-29T00:00:00Z",
    "default": true,
    "terms_expired": false,
    "token_invalid": false,
    "macos_fleet": 1,
    "ios_fleet": 2,
    "ipados_fleet": 3,
    "byod_fleet": 3
  },
  "ab_token": {
    "id": 1,
    "apple_id": "apple@example.com",
    "org_name": "Fleet Device Management Inc.",
    "mdm_server_url": "https://example.com/mdm/apple/mdm",
    "mdm_server_uuid": "8b8a8f1e-3c2d-4e5f-9a6b-7c8d9e0f1a2b",
    "renew_date": "2024-11-29T00:00:00Z",
    "default": true,
    "terms_expired": false,
    "token_invalid": false,
    "macos_fleet": 1,
    "ios_fleet": 2,
    "ipados_fleet": 3,
    "byod_fleet": 3
  }
}
```

### Set AB token as default

`PATCH /api/v1/fleet/ab_tokens/:id/default`

Fleet uses the default AB token to verify Managed Apple Account sign-in on hosts that aren't in Apple Business. Hosts that are in Apple Business use their own AB token. If you have one AB token, it's always the default. Setting a new default clears the previous one.

#### Parameters

| Name | Type | In | Description |
| ---- | ---- | -- | ----------- |
| id | integer | path | *Required* The AB token's ID |
| default | boolean | body | *Required* Set to `true` to make this token the default. Set to `false` to clear the default from this token. You can't clear it when this is the only AB token. |

#### Example

`PATCH /api/v1/fleet/ab_tokens/2/default`

##### Request body

```json
{
  "default": true
}
```

##### Default response

`Status: 200`

```json
{
  "ab_token": {
    "id": 2,
    "apple_id": "apple@example.com",
    "org_name": "Fleet Device Management Inc.",
    "mdm_server_url": "https://example.com/mdm/apple/mdm",
    "mdm_server_uuid": "8b8a8f1e-3c2d-4e5f-9a6b-7c8d9e0f1a2b",
    "renew_date": "2025-10-20T00:00:00Z",
    "default": true,
    "terms_expired": false,
    "token_invalid": false,
    "macos_fleet": null,
    "ios_fleet": null,
    "ipados_fleet": null,
    "byod_fleet": null
  },
  "ab_token": {
    "id": 2,
    "apple_id": "apple@example.com",
    "org_name": "Fleet Device Management Inc.",
    "mdm_server_url": "https://example.com/mdm/apple/mdm",
    "mdm_server_uuid": "8b8a8f1e-3c2d-4e5f-9a6b-7c8d9e0f1a2b",
    "renew_date": "2025-10-20T00:00:00Z",
    "default": true,
    "terms_expired": false,
    "token_invalid": false,
    "macos_fleet": null,
    "ios_fleet": null,
    "ipados_fleet": null,
    "byod_fleet": null
  }
}
```

### Renew AB token

`PATCH /api/v1/fleet/ab_tokens/:id/renew`

#### Parameters

| Name | Type | In | Description |
| ---- | ---- | -- | ----------- |
| id | integer | path | *Required* The AB token's ID |
| token | file | form | *Required* The file containing the renewed token (.p7m) from Apple Business |

#### Example

`PATCH /api/v1/fleet/ab_tokens/1/renew`

##### Request header

```http
Content-Length: 850
Content-Type: multipart/form-data; boundary=------------------------f02md47480und42y
```

##### Request body

```http
--------------------------f02md47480und42y
Content-Disposition: form-data; name="token"; filename="server_token_ab.p7m"
Content-Type: application/octet-stream

<TOKEN_DATA>

--------------------------f02md47480und42y
```

##### Default response

`Status: 200`

```json
{
  "ab_token": {
    "id": 1,
    "apple_id": "apple@example.com",
    "org_name": "Fleet Device Management Inc.",
    "mdm_server_url": "https://example.com/mdm/apple/mdm",
    "mdm_server_uuid": "8b8a8f1e-3c2d-4e5f-9a6b-7c8d9e0f1a2b",
    "renew_date": "2025-10-20T00:00:00Z",
    "default": true,
    "terms_expired": false,
    "token_invalid": false,
    "macos_fleet": null,
    "ios_fleet": null,
    "ipados_fleet": null,
    "byod_fleet": null
  },
  "ab_token": {
    "id": 1,
    "apple_id": "apple@example.com",
    "org_name": "Fleet Device Management Inc.",
    "mdm_server_url": "https://example.com/mdm/apple/mdm",
    "mdm_server_uuid": "8b8a8f1e-3c2d-4e5f-9a6b-7c8d9e0f1a2b",
    "renew_date": "2025-10-20T00:00:00Z",
    "default": true,
    "terms_expired": false,
    "token_invalid": false,
    "macos_fleet": null,
    "ios_fleet": null,
    "ipados_fleet": null,
    "byod_fleet": null
  }
}
```

### Delete AB token

`DELETE /api/v1/fleet/ab_tokens/:id`

#### Parameters

| Name | Type | In | Description |
| ---- | ---- | -- | ----------- |
| id | integer | path | *Required* The AB token's ID |

#### Example

`DELETE /api/v1/fleet/ab_tokens/1`

##### Default response

`Status: 204`

### Renew VPP token

`PATCH /api/v1/fleet/vpp_tokens/:id/renew`

#### Parameters

| Name | Type | In | Description |
| ---- | ---- | -- | ----------- |
| id | integer | path | *Required* The VPP token's ID |
| token | file | form | *Required* The renewed content token (.vpptoken) file downloaded from Apple Business |

##### Request header

```http
Content-Length: 850
Content-Type: multipart/form-data; boundary=------------------------f02md47480und42y
```

##### Request body

```http
--------------------------f02md47480und42y
Content-Disposition: form-data; name="token"; filename="sToken_for_Acme.vpptoken"
Content-Type: application/octet-stream

<TOKEN_DATA>

--------------------------f02md47480und42y
```

##### Default response

`Status: 200`

```json
"vpp_token": {
  "id": 1,
  "org_name": "Fleet Device Management Inc.",
  "location": "https://example.com/mdm/apple/mdm",
  "renew_date": "2025-10-20T00:00:00Z",
  "created_at": "2023-10-20T14:02:11Z",
  "terms_expired": false,
  "fleets": [1, 2, 3]
}
```

### Delete VPP token

`DELETE /api/v1/fleet/vpp_tokens/:id`

#### Parameters

| Name | Type | In | Description |
| ---- | ---- | -- | ----------- |
| id | integer | path | *Required* The VPP token's ID |

#### Example

`DELETE /api/v1/fleet/vpp_tokens/1`

##### Default response

`Status: 204`

### Batch-apply MDM custom settings

`POST /api/v1/fleet/mdm/profiles/batch`

#### Parameters

| Name      | Type   | In    | Description                                                                                                                       |
| --------- | ------ | ----- | --------------------------------------------------------------------------------------------------------------------------------- |
| fleet_id   | number | query | _Available in Fleet Premium_ The fleet ID to apply the custom settings to. Only one of `fleet_name`/`fleet_id` can be provided.          |
| fleet_name | string | query | _Available in Fleet Premium_ The name of the fleet to apply the custom settings to. Only one of `fleet_name`/`fleet_id` can be provided. |
| dry_run   | bool   | query | Validate the provided profiles and return any validation errors, but do not apply the changes.                                    |
| no_cache  | bool   | query | Do not use the cached version of Fleet's configuration. This parameter should only be used when the configuration was updated less than 1 second ago. |
| assume_enabled | bool | query | Only applies when `dry_run` is `true`. Validate the profiles as if Windows MDM is turned on (`true`) or off (`false`), instead of using the current setting. `fleetctl gitops --dry-run` sends this so profiles are validated against the Windows MDM setting in the YAML files. |
| assume_profile_validation | bool | query | Only applies when `dry_run` is `true`. Validate the profiles as if `mdm.enable_profile_validation` is `true` or `false`, instead of using the current setting. `fleetctl gitops --dry-run` sends the incoming value from the YAML file. |
| profiles  | json   | body  | An array of objects, consisting of a `profile` base64-encoded .mobileconfig or JSON for macOS and XML (Windows) file, `labels_include_all`, `labels_include_any`, or `labels_exclude_any` array of strings (label names), and `name` display name (for Windows configuration profiles and macOS declaration profiles). |


If no fleet (id or name) is provided, the profiles are applied for all hosts (for _Fleet Free_) or for hosts that are not assigned to any fleet (for _Fleet Premium_). After the call, the provided list of `profiles` will be the active profiles for that fleet (or no fleet) - that is, any existing profile that is not part of that list will be removed, and an existing profile with the same payload identifier (macOS) as a new profile will be edited. If the list of provided `profiles` is empty, all profiles are removed for that fleet (or no fleet).

#### Example

`POST /api/v1/fleet/mdm/profiles/batch`

##### Default response

`204`

### Batch-apply Apple asset declarations

_Available in Fleet Premium_

Replace a fleet's Apple asset declarations with the provided list. `fleetctl gitops` uses this endpoint to apply the `assets` in the YAML file.

> This endpoint accepts a maximum request body size of 25MiB.

`POST /api/v1/fleet/assets/batch`

#### Parameters

| Name       | Type    | In    | Description                                                                                                                       |
| ---------- | ------- | ----- | --------------------------------------------------------------------------------------------------------------------------------- |
| fleet_id   | integer | query | The fleet ID to apply the assets to. Only one of `fleet_id` or `fleet_name` can be included in the request. |
| fleet_name | string  | query | The name of the fleet to apply the assets to. Only one of `fleet_id` or `fleet_name` can be included in the request. |
| dry_run    | boolean | query | Validate the provided assets and return any validation errors, but do not apply the changes. Assets that reference a `$FLEET_SECRET_` variable aren't validated. |
| assets     | array   | body  | An array of objects. Each object has a `name` (the asset's name) and `contents` (the Base64-encoded JSON asset declaration). |

If neither `fleet_id` nor `fleet_name` is provided, the assets are applied to "Unassigned" hosts.

Fleet matches assets by the `Identifier` in their contents. Existing assets with the same identifier are updated, new ones are added, and existing assets that aren't in the list are deleted. Each `name` and each identifier must be unique in the request, and an existing asset's `Type` can't be changed. An empty list deletes all of the fleet's assets. If a configuration profile references an asset that would be deleted, the request fails.

#### Example

`POST /api/v1/fleet/assets/batch?fleet_id=1`

##### Request body

```json
{
  "assets": [
    {
      "name": "my-asset",
      "contents": "eyJUeXBlIjoiY29tLmFwcGxlLmFzc2V0LmRhdGEiLC..."
    }
  ]
}
```

##### Default response

`Status: 204`

### Initiate SSO for IdP authentication during macOS, Windows or Linux setup

This endpoint initiates the SSO flow, the response contains an URL that the client can use to redirect the user to initiate the SSO flow in the configured IdP.

`POST /api/v1/fleet/mdm/sso`

A successful response contains an HTTP cookie `__Host-FLEETSSOSESSIONID` that needs to be sent on the `POST /api/v1/fleet/mdm/sso/callback` request (this HTTP cookie is used to identify the SSO login session).

#### Parameters

| Name | Type | In | Description |
| ---- | ---- | -- | ----------- |
| initiator | string | body | Used to differentiate between account driven enrollment and DEP or other flows for SSO callback purposes. The callback will use the Account Driven Enrollment behavior if `account_driven_enroll` is passed as the value of this parameter. Use `setup_experience` to initiate a web-based SSO login outside of the DEP flow. |
| user_identifier | string | body | Passed by Apple for account-driven enrollment.
| host_uuid | string | body | The hardware UUID of the device to enroll when using the `setup_experience` value for `initiator`.
| deviceinfo | string | body | **Required** when `initiator` is `mdm_sso`, which the Fleet UI sends for automatic enrollment (ADE) end user authentication. The base64-encoded `x-apple-aspen-deviceinfo` value that Setup Assistant sent with the enrollment web view request. Fleet verifies Apple's signature on it and binds the enrollment to that device. |

#### Example

`POST /api/v1/fleet/mdm/sso`

##### Default response

```json
{
  "url": "https://idp-provider.com/saml?SAMLRequest=...",
}
```

Example response cookie in the HTTP `Set-Cookie` header:
```
Set-Cookie: __Host-FLEETSSOSESSIONID=slI727JZ+j0FvyBRLyD/gri1rxtwpaZT; Path=/; Max-Age=900; HttpOnly; Secure; SameSite=None
```

`Max-Age` matches `auth.sso_session_validity_period`, which defaults to 15 minutes.

### Complete SSO during DEP or Account Driven enrollment

This is the callback endpoint that the identity provider will use to send security assertions to Fleet. This is where Fleet receives and processes the response from the identify provider.

`POST /api/v1/fleet/mdm/sso/callback`

The `__Host-FLEETSSOSESSIONID` HTTP cookie must be set for MDM SSO login requests. The value for this cookie is returned in the `POST /api/v1/fleet/mdm/sso` request.

#### Parameters

| Name                     | Type   | In     | Description                                                                                                         |
| ------------------------ | ------ | ------ | ------------------------------------------------------------------------------------------------------------------- |
| SAMLResponse             | string | body   | **Required**. The SAML response from the identity provider.                                                         |
| __Host-FLEETSSOSESSIONID | string | cookie | **Required**. HTTP Cookie returned in the `POST /api/v1/fleet/mdm/sso` request.                                     |

#### Example

`POST /api/v1/fleet/mdm/sso/callback`

##### Request body

```json
{
  "SAMLResponse": "<SAML response from IdP>"
}
```

Example session cookie set in the `Cookie` request header:
```
Cookie: __Host-FLEETSSOSESSIONID=slI727JZ+j0FvyBRLyD/gri1rxtwpaZT
```

##### Default response

`Status: 302`

If the credentials are valid and no value was passed for the `initiator` parameter during initiation
of SSO, the server redirects the client to the Fleet UI. The URL contains the
following query parameters that can be used to complete the DEP enrollment flow:

- `enrollment_reference` a reference that must be passed along with `profile_token` to the endpoint to download an enrollment profile.
- `profile_token` is a token that can be used to download an enrollment profile (.mobileconfig).
- `eula_token` (optional) if an EULA was uploaded, this contains a token that can be used to view the EULA document.

If the credentials are valid and `account_driven_enroll` was passed for the `initiator` parameter
during initiation of SSO, the server redirects the client to
apple-remotemanagement-user-login://authentication-results . The URL contains the following query
parameter which is used by the Apple MDM client on the device to complete the account driven
enrollment flow:

 - `access-token` a token that is passed by the device in the Authorization header on the second call to the Account Driven
   Enrollment endpoint to download an enrollment profile.

If the credentials can't be validated, the server redirects the client to the Fleet UI with the
following query parameters:

- `error=true` is set for any failure.
- `reason=session_expired` is added when the SSO session created by `POST /api/v1/fleet/mdm/sso` is
  no longer available, so the Fleet UI can tell the end user their sign-in timed out rather than
  showing a generic error. This happens when the user takes longer than
  `auth.sso_session_validity_period` to authenticate with the IdP, when the session cookie expires,
  or when the callback is replayed (the session is single use).

### Rotate automatic enrollment token

_Available in Fleet Premium_

Replaces the automatic enrollment token. Fleet puts this token in the `url` of the automatic enrollment profile for fleets without end user authentication. The previous token keeps working for a grace period. Only global admins can rotate the token.

`POST /api/v1/fleet/enrollment_profiles/automatic/rotate_token`

#### Parameters

| Name | Type | In | Description |
| ---- | ---- | -- | ----------- |
| grace_period_hours | integer | body | How long the previous token keeps working, in hours. Default: `24`. Must be between `0` and `720`. `0` stops accepting the previous token immediately. |

#### Example

`POST /api/v1/fleet/enrollment_profiles/automatic/rotate_token`

##### Request body

```json
{
  "grace_period_hours": 24
}
```

##### Default response

`Status: 200`

```json
{
  "previous_token_expires_at": "2026-10-01T15:04:05Z"
}
```

`previous_token_expires_at` is `null` when `grace_period_hours` is `0`. Token values are never returned.

After rotating, Fleet updates every fleet's automatic enrollment profile in Apple Business (AB) with the new `url`, and reassigns the fleet's devices to it. Rotating again during a grace period ends the earlier grace period.

Devices keep the automatic enrollment configuration they got when they were activated. A device that was activated before the rotation, but hasn't enrolled yet, can't enroll with the old token once the grace period ends. To fix it, erase and reactivate it.

##### Error responses

- `400` when Apple MDM isn't turned on.
- `402` on Fleet Free.
- `403` for any role other than global admin.
- `404` when there's no automatic enrollment profile yet (no AB token has synced).
- `422` when `grace_period_hours` is out of range.

### Over the air enrollment

This endpoint handles over the air (OTA) MDM enrollments

`POST /api/v1/fleet/ota_enrollment`

#### Parameters

| Name                | Type   | In   | Description                                                                                                                                                                                                                                                                                        |
| ------------------- | ------ | ---- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| enroll_secret       | string | url  | **Required** Assigns the host to a fleet with a matching enroll secret                                                                                                                                                                                                                |
| idp_session         | string | url  | The identity provider (IdP) session ID from end user authentication on the `/enroll` page. **Required** when end user authentication is turned on for the fleet that matches `enroll_secret`. Fleet links the host to the end user's IdP account. Only used when the device response is signed by Fleet's SCEP certificate (second phase). |
| byod                | string | url  | Set to `true` or `1` when the end user chose a personal (BYOD) device on the `/enroll` page. Fleet records the host as a personal enrollment and leaves out the device lock and erase access rights from the enrollment profile. Only used when the device response is signed by Fleet's SCEP certificate (second phase). |
| XML device response | XML    | body | **Required**. The XML response from the device. See [Apple configuration profile documentation](https://developer.apple.com/library/archive/documentation/NetworkingInternet/Conceptual/iPhoneOTAConfiguration/ConfigurationProfileExamples/ConfigurationProfileExamples.html#//apple_ref/doc/uid/TP40009505-CH4-SW7) for examples. |

> Note: enroll secrets can contain special characters. Ensure any special characters are [properly escaped](https://developer.mozilla.org/en-US/docs/Glossary/Percent-encoding).

#### Example

`POST /api/v1/fleet/ota_enrollment?enroll_secret=0Z6IuKpKU4y7xl%2BZcrp2gPcMi1kKNs3p`

##### Default response

`Status: 200`

Per [the spec](https://developer.apple.com/library/archive/documentation/NetworkingInternet/Conceptual/iPhoneOTAConfiguration/Introduction/Introduction.html#//apple_ref/doc/uid/TP40009505-CH1-SW1), the response is different depending on the signature of the XML device response:

- If the body is signed with a certificate that can be validated by our root SCEP certificate, it returns an enrollment profile.
- Otherwise, it returns a SCEP payload.

### Get FileVault statistics

_Available in Fleet Premium_

Get aggregate status counts of disk encryption enforced on macOS hosts.

The summary can optionally be filtered by fleet id.

`GET /api/v1/fleet/mdm/apple/filevault/summary`

#### Parameters

| Name                      | Type   | In    | Description                                                               |
| ------------------------- | ------ | ----- | ------------------------------------------------------------------------- |
| team_id                   | string | query | _Available in Fleet Premium_ The fleet id to filter the summary.           |

#### Example

Get aggregate status counts of Apple disk encryption profiles applying to macOS hosts enrolled to Fleet's MDM that are not assigned to any fleet.

`GET /api/v1/fleet/mdm/apple/filevault/summary`

##### Default response

`Status: 200`

```json
{
  "verified": 123,
  "verifying": 123,
  "action_required": 123,
  "enforcing": 123,
  "failed": 123,
  "removing_enforcement": 123
}
```

### Get host's DEP assignment

_Available in Fleet Premium_

Returns the raw data about a DEP device's current state from the [Get Device Details](https://developer.apple.com/documentation/devicemanagement/device-details) API. Supports only Apple hosts which are, or were, assigned to Fleet in Apple Business. If there is an error communicating with the DEP APIs, `dep_device` will be null and `dep_device_error` will contain human-readable error details.

`GET /api/v1/fleet/hosts/:id/dep_assignment`

#### Parameters

| Name    | Type    | In   | Description                                                                                                                                                                                                                                                                                                                        |
| ------- | ------- | ---- | -------------------------------------------------------------------------------- |
| id      | integer | path | **Required** The id of the host to get the details for                           |

#### Example

`GET /api/v1/fleet/hosts/32/dep_assignment`

##### Default response

`Status: 200`

```json
{
  "id": 32,
  "dep_device": {
    "asset_tag": "",
    "color": "MIDNIGHT",
    "description": "IPHONE 13 MIDNIGHT 128GB-USA",
    "device_assigned_by": "fleetie@example.com",
    "device_assigned_date": "2025-12-04T01:17:25Z",
    "device_family": "iPhone",
    "os": "iOS",
    "profile_status": "assigned",
    "profile_assign_time": "2025-12-04T01:17:25Z",
    "profile_push_time": "0001-01-01T00:00:00Z",
    "profile_uuid": "762C4D36550103CCC53AA212A8D31CDD",
    "serial_number": "ABC1FND0ZX",
    "op_date": "0001-01-01T00:00:00Z"
  },
  "host_dep_assignment": {
    "assign_profile_response": "SUCCESS",
    "profile_uuid": "762C4D36550103CCC53AA212A8D31CDD",
    "response_updated_at": "2025-12-04T01:35:27Z",
    "added_at": "2025-12-04T01:35:27Z",
    "deleted_at": null,
    "ab_token_id": 1,
    "mdm_migration_deadline": "2025-12-05T00:00:00Z",
    "mdm_migration_completed": "2025-12-05T00:00:00Z"
  },
  "dep_device_error": null
}
```


### SCEP proxy

`/mdm/scep/proxy/{identifier}`

This endpoint is used to proxy SCEP requests to the configured SCEP server. It uses the [SCEP protocol](https://datatracker.ietf.org/doc/html/rfc8894). The `identifier` is in the format `hostUUID,profileUUID,caName` (URL escaped).

### Get Android Enterprise signup URL

> **Experimental feature.** This feature is undergoing rapid improvement, which may result in breaking changes to the API or configuration surface. It is not recommended for use in automated workflows.

This endpoint is used to generate a URL, which opens Google's wizard to create Android Enterprise.

`GET /api/v1/fleet/android_enterprise/signup_url`

#### Example

`GET /api/v1/fleet/android_enterprise/signup_url`

##### Default response

`Status: 200`

```json
{
  "android_enterprise_signup_url": "https://enterprise.google.com/signup/android/email?origin=android&thirdPartyToken=S7512150D1D59A3BK"
}
```

### Connect Android Enterprise

> **Experimental feature.** This feature is undergoing rapid improvement, which may result in breaking changes to the API or configuration surface. It is not recommended for use in automated workflows.
This endpoint is used to connect (bind) Android Enterprise to Fleet and to turn on Android MDM features.

`GET /api/v1/fleet/android_enterprise/connect/:token`

This is callback URL that will be open after user completes Google's signup flow. It will self-close and return user to settings page.

#### Parameters

| Name | Type   | In   | Description                          |
| ---- | ------ | ---- | ------------------------------------ |
| token | string | path | **Required.** The signup token associated with Android Enterprise in Fleet. |
| enterpriseToken | string | query | **Required.** The enterprise token that's returned from Google API. |


#### Example

`GET /api/v1/fleet/android_enterprise/connect/6177a9cb410ff61f20015ad?enterpriseToken=FEKXFy427_jz9Nfhq19SGDOKR2nZ4ZqhSAuYqOQw1B1G2OdBkQ5IDfSkLiO0rUqL8ptAXoa5_cZdh5GBRdyLj29m5A8DcZ1dptSp6YMNY6MQv0UiqcQqRC8D`

##### Default response

`Status: 200`

```
<html><!-- self-closing page --></html>
```

### Get Android enrollment token

> **Experimental feature.** This feature is undergoing rapid improvement, which may result in breaking changes to the API or configuration surface. It is not recommended for use in automated workflows.
This endpoint is used to retrieve an Android enrollment token and enrollment URL or QR Code contents using a Fleet enroll secret which opens the Android enrollment wizard (settings app) to enroll the Android host. The QR Code contents can only be used to trigger enrollment of an Android host that has been factory reset and is at the initial setup screen, and likewise if fully_managed is true, the host can only be enrolled at this initial setup screen.

`GET /api/v1/fleet/android_enterprise/enrollment_token`

#### Parameters

| Name          | Type   | In    | Description                                         |
|---------------|--------|-------|-----------------------------------------------------|
| enroll_secret | string | query | **Required.** The enroll secret of a fleet in Fleet. |
| fully_managed | bool   | query | **Optional.** If set to true, creates the enrollment token with AllowPersonalUsage set to PERSONAL_USAGE_DISALLOWED |

#### Example

`GET /api/v1/fleet/android/enterprise/enrollment_token?enroll_secret=0Z6IuKpKU4y7xl%2BZcrp2gPcMi1kKNs3p`

##### Default response

`Status: 200`

```json
{
  "android_enrollment_token": "OJDDNCYSEZPAUZZOXHDF",
  "android_enrollment_url": "https://enterprise.google.com/android/enroll?et=OJDDNCYSEZPAUZZOXHDF",
  "android_enrollment_qrcode": "{\"android.app.extra.PROVISIONING_DEVICE_ADMIN_COMPONENT_NAME\":\"com.google.android.apps.work.clouddpc\/.receivers.CloudDeviceAdminReceiver\",\"android.app.extra.PROVISIONING_DEVICE_ADMIN_SIGNATURE_CHECKSUM\":\"I9DvS1O5hXZ46mb01AlRjq4oJJGs2kuZcHvCkACEXlg\",\"android.app.extra.PROVISIONING_DEVICE_ADMIN_PACKAGE_DOWNLOAD_LOCATION\":\"https:\/\/play.google.com\/managed\/downloadManagingApp?identifier=setup\",\"android.app.extra.PROVISIONING_ADMIN_EXTRAS_BUNDLE\":{\"com.google.android.apps.work.clouddpc.EXTRA_ENROLLMENT_TOKEN\":\"OJDDNCYSEZPAUZZOXHDF\"}}"
}
```

### Get Android Enterprise server-sent event

> **Experimental feature.** This feature is undergoing rapid improvement, which may result in breaking changes to the API or configuration surface. It is not recommended for use in automated workflows.

This endpoint is used to get server-sent events (SSE) messages, so that UI know if Android Enterprise is created and bound to Fleet.

`GET /api/v1/fleet/android_enterprise/signup_sse`

#### Example

`GET /api/v1/fleet/android_enterprise/signup_sse`

##### Default response

`Status: 200`

The response is a stream of [Server-Sent Events](https://developer.mozilla.org/en-US/docs/Web/API/Server-sent_events/Using_server-sent_events). The connection is held open while signup is in progress; the server emits SSE comment heartbeats (e.g. `:heartbeat`) periodically and a single terminating event when the outcome is known.

On success:

```
data: Android Enterprise successfully connected

```

If signup fails on the server side (e.g. an internal error retrieving app config) the server emits an error event instead:

```
event: error
data: Error getting app config: <message>

```

### Android Enterprise PubSub push endpoint

> **Experimental feature.** This feature is undergoing rapid improvement, which may result in breaking changes to the API or configuration surface. It is not recommended for use in automated workflows.

This endpoint is used by Google Pub/Sub subscription to push messages to Fleet.

`POST /api/v1/fleet/android_enterprise/pubsub`

### Get Apple Account Driven User Enrollment Profile

This endpoint initiates Account-driven User Enrollment on iOS and iPadOS devices. Devices are directed here via service discovery. The URL is scoped to one of Fleet's Apple Business organizations via a randomly generated token within the path. Hosts enrolling here are placed in that organization's `byod_fleet`. Fleet registers this URL with Apple automatically; admins don't need to handle it. The first request is unauthenticated and returns 401 with a
`Www-Authenticate` header pointing at SSO. After authenticating, the device retries with
`Authorization: Bearer <access-token>`; Access token returned after SSO authentication.


`POST /api/mdm/apple/account_driven_enroll/:token`

Requires Fleet Premium. Returns 400 if the device is not an iPhone/iPad, 401 if the access token is invalid or reused.

#### Parameters

| Name          | Type   | In    | Description                                         |
|---------------|--------|-------|-----------------------------------------------------|
| token | string | path | **Required.** A randomly-generated token corresponding to an AB organization in Fleet |
| body | blob   | body | **Required.** A PKCS#7-signed DeviceInfo plist with LANGUAGE, VERSION, PRODUCT, OS_VERSION, SOFTWARE_UPDATE_DEVICE_ID, and SUPPLEMENTAL_BUILD_VERSION.|

### Get Apple Account Driven User Enrollment service discovery payload

Used by devices to discover the enrollment endpoint for an AB organization in Fleet.

`GET /mdm/apple/service_discovery/:token`

Requires Fleet Premium.

#### Parameters

| Name          | Type   | In    | Description                                         |
|---------------|--------|-------|-----------------------------------------------------|
| token | string | path | **Required.** A randomly-generated token corresponding to an AB organization in Fleet |

#### Example

`GET /mdm/apple/service_discovery/a671c2216bdd765f992aa0557d33766c`

##### Response

`Status 200`

```json
{
  "Servers": [
    {
      "Version": "mdm-byod",
      "BaseURL": "<fleet_server_url>/api/mdm/apple/account_driven_enroll/a671c2216bdd765f992aa0557d33766c"
    }
  ]
}
```

### Get Unassigned Apple Account Driven User Enrollment Profile

This endpoint initiates Account-driven User Enrollment on iOS and iPadOS devices. Devices are directed here via service discovery. The first request is unauthenticated and returns 401 with a
`Www-Authenticate` header pointing at SSO. After authenticating, the device retries with
`Authorization: Bearer <access-token>`; Access token returned after SSO authentication.

> Deprecated as of v4.88. Hosts enrolling through this endpoint will not be assigned to a fleet. Fleet now registers the AB-organization-specific enrollment endpoint with Apple

`POST /api/mdm/apple/account_driven_enroll`

Requires Fleet Premium. Returns 400 if the device is not an iPhone/iPad, 401 if the access token is invalid or reused.

#### Parameters

| Name          | Type   | In    | Description                                         |
|---------------|--------|-------|-----------------------------------------------------|
| body | blob   | body | **Required.** A PKCS#7-signed DeviceInfo plist with LANGUAGE, VERSION, PRODUCT, OS_VERSION, SOFTWARE_UPDATE_DEVICE_ID, and SUPPLEMENTAL_BUILD_VERSION.|

### Get Unassigned Apple Account Driven User Enrollment service discovery payload

Used by devices to discover the enrollment endpoint.

> Deprecated as of v4.88. Hosts enrolling through the returned endpoint will not be assigned to a fleet. Fleet now registers the AB-organization-specific endpoint with Apple

`GET /mdm/apple/service_discovery`

#### Example

`GET /mdm/apple/service_discovery`

##### Response

`Status 200`

```json
{
  "Servers": [
    {
      "Version": "mdm-byod",
      "BaseURL": "<fleet_server_url>/api/mdm/apple/account_driven_enroll"
    }
  ]
}
```

## Get or apply configuration files

These API routes are used by the `fleetctl` CLI tool. Users can manage Fleet with `fleetctl` and [configuration files in YAML syntax](https://fleetdm.com/docs/using-fleet/configuration-files/).

- [Get reports](#get-reports)
- [Get report](#get-report)
- [Apply reports](#apply-reports)
- [Apply policies](#apply-policies)
- [Get packs](#get-packs)
- [Apply packs](#apply-packs)
- [Get pack by name](#get-pack-by-name)
- [Apply fleet](#apply-fleet)
- [Apply labels](#apply-labels)
- [Get labels](#get-labels)
- [Get label](#get-label)
- [Get enroll secrets](#get-enroll-secrets)
- [Modify enroll secrets](#modify-enroll-secrets)
- [Store secret variables](#store-secret-variables)

### Get reports

Returns a list of all reports in the Fleet instance. Each item returned includes the name, description, and SQL of the report.

`GET /api/v1/fleet/spec/reports`

#### Parameters

None.

#### Example

`GET /api/v1/fleet/spec/reports`

##### Default response

`Status: 200`

```json
{
  "specs": [
    {
      "name": "query1",
      "description": "query",
      "query": "SELECT * FROM osquery_info"
    },
    {
      "name": "osquery_schedule",
      "description": "Report performance stats for each file in the query schedule.",
      "query": "SELECT name, interval, executions, output_size, wall_time, (user_time/executions) AS avg_user_time, (system_time/executions) AS avg_system_time, average_memory, last_executed FROM osquery_schedule;"
    }
]
}
```

### Get report

Returns the name, description, and SQL of the report specified by name.

`GET /api/v1/fleet/spec/reports/{name}`

#### Parameters

| Name | Type   | In   | Description                          |
| ---- | ------ | ---- | ------------------------------------ |
| name | string | path | **Required.** The name of the report. |

#### Example

`GET /api/v1/fleet/spec/reports/query1`

##### Default response

`Status: 200`

```json
{
  "specs": {
    "name": "query1",
    "description": "query",
    "query": "SELECT * FROM osquery_info"
  }
}
```

### Apply reports

Creates and/or modifies the reports included in the list. To modify an existing report, the name of the report must already be used by an existing report. If a report with the specified name doesn't exist in Fleet, a new report will be created.

If a query field is not specified in the "spec" then its default value depending on its type will be assumed, e.g. if `interval` is not set then `0` will be assumed, if `discard_data` is omitted then `false` will be assumed, etc.

Fleets can have labels with the same name. If a global report's `labels_include_any` or `labels_include_all` includes a name that labels on more than one fleet use, this endpoint returns `409`.

`POST /api/v1/fleet/spec/queries`

#### Parameters

| Name  | Type | In   | Description                                                      |
| ----- | ---- | ---- | ---------------------------------------------------------------- |
| specs | list | body | **Required.** The list of the reports to be created or modified. |

For more information about the query fields, please refer to the [Create report endpoint](https://fleetdm.com/docs/using-fleet/rest-api#create-report).

#### Example

`POST /api/v1/fleet/spec/reports`

##### Request body

```json
{
  "specs": [
    {
      "name": "new_query",
      "description": "This will be a new report because a report with the name 'new_report' doesn't exist in Fleet.",
      "query": "SELECT * FROM osquery_info"
    },
    {
      "name": "osquery_schedule",
      "description": "This report's description and SQL will be modified because a report with the name 'osquery_schedule' exists in Fleet.",
      "query": "SELECT * FROM osquery_info"
    }
  ]
}
```

##### Default response

`Status: 200`

### Get packs

Returns all packs in the Fleet instance.

`GET /api/v1/fleet/spec/packs`

#### Example

`GET /api/v1/fleet/spec/packs`

##### Default response

`Status: 200`

```json
{
  "specs": [
    {
      "id": 1,
      "name": "pack_1",
      "description": "Description",
      "disabled": false,
      "targets": {
        "labels": ["All Hosts"],
        "teams": null,
        "fleets": null
      },
      "queries": [
        {
          "query": "new_query",
          "name": "new_query",
          "description": "",
          "interval": 456,
          "snapshot": false,
          "removed": true,
          "platform": "windows",
          "version": "4.5.0"
        },
        {
          "query": "new_title_for_my_query",
          "name": "new_title_for_my_query",
          "description": "",
          "interval": 677,
          "snapshot": true,
          "removed": false,
          "platform": "",
          "version": ""
        },
        {
          "query": "osquery_info",
          "name": "osquery_info",
          "description": "",
          "interval": 6667,
          "snapshot": true,
          "removed": false,
          "platform": "",
          "version": ""
        },
        {
          "query": "query1",
          "name": "query1",
          "description": "",
          "interval": 7767,
          "snapshot": false,
          "removed": true,
          "platform": "",
          "version": ""
        },
        {
          "query": "osquery_events",
          "name": "osquery_events",
          "description": "",
          "interval": 454,
          "snapshot": false,
          "removed": true,
          "platform": "",
          "version": ""
        },
        {
          "query": "osquery_events",
          "name": "osquery_events-1",
          "description": "",
          "interval": 120,
          "snapshot": false,
          "removed": true,
          "platform": "",
          "version": ""
        }
      ]
    },
    {
      "id": 2,
      "name": "pack_2",
      "disabled": false,
      "targets": {
        "labels": null,
        "teams": null,
        "fleets": null
      },
      "queries": [
        {
          "query": "new_query",
          "name": "new_query",
          "description": "",
          "interval": 333,
          "snapshot": false,
          "removed": true,
          "platform": "windows",
          "version": "4.5.0",
          "shard": 10,
          "denylist": null
        }
      ]
    }
  ]
}
```

### Apply policies

Creates and/or modifies the policies included in the list. To modify an existing policy, the name of the policy included in the list must already be used by an existing policy. If a policy with the specified name doesn't exist in Fleet, a new policy will be created.

NOTE: when updating a policy, fleet and platform will be ignored.

Fleets can have labels with the same name. If a global policy's label fields (`labels_include_any`, `labels_include_all`, `labels_exclude_any`, or `labels_exclude_all`) include a name that labels on more than one fleet use, this endpoint returns `409`.

`POST /api/v1/fleet/spec/policies`

#### Parameters

| Name  | Type | In   | Description                                                       |
| ----- | ---- | ---- | ----------------------------------------------------------------- |
| specs | list | body | **Required.** The list of the policies to be created or modified. |

#### Example

`POST /api/v1/fleet/spec/policies`

##### Request body

```json
{
  "specs": [
    {
      "name": "new policy",
      "description": "This will be a new policy because a policy with the name 'new policy' doesn't exist in Fleet.",
      "query": "SELECT * FROM osquery_info",
      "fleet": "Unassigned",
      "resolution": "some resolution steps here",
      "critical": false,
      "webhooks_and_tickets_enabled": true
    },
    {
      “name”: “Is FileVault enabled on macOS devices?”,
      “query”: “SELECT 1 FROM disk_encryption WHERE user_uuid IS NOT “” AND filevault_status = ‘on’ LIMIT 1;”,
      “fleet”: “Workstations”,
      “description”: “Checks to make sure that the FileVault feature is enabled on macOS devices.”,
      "resolution": "Choose Apple menu > System Preferences, then click Security & Privacy. Click the FileVault tab. Click the Lock icon, then enter an administrator name and password. Click Turn On FileVault.",
      "platform": "darwin",
      "critical": true,
      "script_id": 123
    },
    {
      "name": "Is Adobe Acrobat installed and up to date?",
      "query": "SELECT 1 FROM apps WHERE name = 'Adobe Acrobat Reader.app' AND version_compare(bundle_short_version, '23.001.20687') >= 0;",
      "fleet": "Workstations",
      "description": "Checks to make sure that Adobe Acrobat is installed and up to date.",
      "platform": "darwin",
      "critical": false,
      "software_title_id": 12
    },
  ]
}
```

The fields `critical`, `script_id`, and `software_title_id` are available in Fleet Premium.

Each policy can have one automation. If a policy in the list has more than one, the request fails. Set `webhooks_and_tickets_enabled` to `true` to send the policy's failing hosts to the webhook, Jira, or Zendesk destination configured for the policy's fleet (or the global destination for "All fleets" policies).

##### Default response

`Status: 200`

### Apply packs

Creates and/or modifies the packs included in the list.

`POST /api/v1/fleet/spec/packs`

#### Parameters

| Name  | Type | In   | Description                                                                                   |
| ----- | ---- | ---- | --------------------------------------------------------------------------------------------- |
| specs | list | body | **Required.** A list that includes the specs for each pack to be added to the Fleet instance. |

#### Example

`POST /api/v1/fleet/spec/packs`

##### Request body

```json
{
  "specs": [
    {
      "id": 1,
      "name": "pack_1",
      "description": "Description",
      "disabled": false,
      "targets": {
        "labels": ["All Hosts"],
        "teams": null,
        "fleets": null
      },
      "queries": [
        {
          "query": "new_query",
          "name": "new_query",
          "description": "",
          "interval": 456,
          "snapshot": false,
          "removed": true
        },
        {
          "query": "new_title_for_my_query",
          "name": "new_title_for_my_query",
          "description": "",
          "interval": 677,
          "snapshot": true,
          "removed": false
        },
        {
          "query": "osquery_info",
          "name": "osquery_info",
          "description": "",
          "interval": 6667,
          "snapshot": true,
          "removed": false
        },
        {
          "query": "query1",
          "name": "query1",
          "description": "",
          "interval": 7767,
          "snapshot": false,
          "removed": true
        },
        {
          "query": "osquery_events",
          "name": "osquery_events",
          "description": "",
          "interval": 454,
          "snapshot": false,
          "removed": true
        },
        {
          "query": "osquery_events",
          "name": "osquery_events-1",
          "description": "",
          "interval": 120,
          "snapshot": false,
          "removed": true
        }
      ]
    },
    {
      "id": 2,
      "name": "pack_2",
      "disabled": false,
      "targets": {
        "labels": null,
        "teams": null,
        "fleets": null
      },
      "queries": [
        {
          "query": "new_query",
          "name": "new_query",
          "description": "",
          "interval": 333,
          "snapshot": false,
          "removed": true,
          "platform": "windows"
        }
      ]
    }
  ]
}
```

##### Default response

`Status: 200`

### Get pack by name

Returns a pack.

`GET /api/v1/fleet/spec/packs/{name}`

#### Parameters

| Name | Type   | In   | Description                    |
| ---- | ------ | ---- | ------------------------------ |
| name | string | path | **Required.** The pack's name. |

#### Example

`GET /api/v1/fleet/spec/packs/pack_1`

##### Default response

`Status: 200`

```json
{
  "specs": {
    "id": 15,
    "name": "pack_1",
    "description": "Description",
    "disabled": false,
    "targets": {
      "labels": ["All Hosts"],
      "teams": null,
      "fleets": null
    },
    "queries": [
      {
        "query": "new_title_for_my_query",
        "name": "new_title_for_my_query",
        "description": "",
        "interval": 677,
        "snapshot": true,
        "removed": false,
        "platform": "",
        "version": ""
      },
      {
        "query": "osquery_info",
        "name": "osquery_info",
        "description": "",
        "interval": 6667,
        "snapshot": true,
        "removed": false,
        "platform": "",
        "version": ""
      },
      {
        "query": "query1",
        "name": "query1",
        "description": "",
        "interval": 7767,
        "snapshot": false,
        "removed": true,
        "platform": "",
        "version": ""
      },
      {
        "query": "osquery_events",
        "name": "osquery_events",
        "description": "",
        "interval": 454,
        "snapshot": false,
        "removed": true,
        "platform": "",
        "version": ""
      },
      {
        "query": "osquery_events",
        "name": "osquery_events-1",
        "description": "",
        "interval": 120,
        "snapshot": false,
        "removed": true,
        "platform": "",
        "version": ""
      }
    ]
  }
}
```

### Apply fleet

_Available in Fleet Premium_

If the `name` specified is associated with an existing fleet, this API route, completely replaces this fleet's existing `agent_options` and `secrets` with those that are specified.

If the `name` is not already associated with an existing fleet, this API route creates a new fleet with the specified `name`, `agent_options`, and `secrets`.

`POST /api/v1/fleet/spec/fleets`

#### Parameters

| Name                                      | Type   | In    | Description                                                                                                                                                                                                                         |
| ----------------------------------------- | ------ | ----- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| name                                      | string | body  | **Required.** The fleet's name.                                                                                                                                                                                                     |
| agent_options                             | object | body  | The agent options spec that is applied to the hosts assigned to the specified fleet. These agent options completely override the global agent options specified in the [`GET /api/v1/fleet/config API route`](#get-configuration)    |
| features                                  | object | body  | The features that are applied to the hosts assigned to the specified fleet. These features completely override the global features specified in the [`GET /api/v1/fleet/config API route`](#get-configuration)                       |
| secrets                                   | array   | body  | A list of plain text strings is used as the enroll secrets. Existing secrets are replaced with this list, or left unmodified if this list is empty. Note that there is a limit of 50 secrets allowed.                               |
| mdm                                       | object | body  | The fleet's MDM configuration options.                                                                                                                                                                                              |
| mdm.macos_updates                         | object | body  | The OS updates macOS configuration options.                                                                                                                                                                               |
| mdm.macos_updates.minimum_version         | string | body  | The required minimum operating system version.                                                                                                                                                                                      |
| mdm.macos_updates.deadline                | string | body  | The required installation date to enforce the operating system version.                                                                                                                                                   |
| mdm.apple_settings                        | object | body  | The Apple-specific MDM settings.                                                                                                                                                                                                    |
| mdm.apple_settings.assets                 | array   | body  | The list of objects consists of a `path` to a JSON asset declaration (`com.apple.asset`) file.   |
| mdm.windows_settings                        | object | body  | The Windows-specific MDM settings.                                                                                                                                                                                                    |
| webhook_settings                          | object | body  | The fleet's webhook settings. Only the keys provided are applied; omitted webhooks are left unchanged.                                                                                                                               |
| webhook_settings.host_status_webhook      | object | body  | See [`webhook_settings.host_status_webhook`](https://fleetdm.com/docs/rest-api/rest-api#webhook-settings-host-status-webhook2).                                                                                                       |
| webhook_settings.failing_policies_webhook | object | body  | See [`webhook_settings.failing_policies_webhook`](https://fleetdm.com/docs/rest-api/rest-api#webhook-settings-failing-policies-webhook2).                                                                                             |
| webhook_settings.host_activities_webhook  | object | body  | See [`webhook_settings.host_activities_webhook`](https://fleetdm.com/docs/rest-api/rest-api#webhook-settings-host-activities-webhook).                                                                                               |
| software                                   | object   | body  | The fleet's software that will be available for install.  |
| software.app_store_apps                   | array   | body  | An array of objects with values below. |
| software.app_store_apps.app_store_id      | string   | body  | ID of the App Store app. |
| software.app_store_apps.self_service      | boolean   | body  | Specifies whether or not end users can install self-service. |
| software.app_store_apps.location      | string   | body  | The name of the organization unit in Apple Business for the VPP token that the Apple App Store app is added from. If not specified, apps that are already added to the fleet keep their current VPP token, and new apps are added from the fleet's first-added VPP token. |
| software.app_store_apps.labels_include_any     | array   | body  | Specifies whether the app will only be available for install on hosts that **have any** of these labels. Only one of either `labels_include_any` or `labels_exclude_any` can be specified. |
| software.app_store_apps.labels_exclude_any     | array   | body  | Specifies whether the app will only be available for install on hosts that **don't have any** of these labels. Only one of either `labels_include_any` or `labels_exclude_any` can be specified. |
| software.packages                          | array   | body  | An array of objects with values below. |
| software.packages.url                      | string   | body  | URL to the software package (PKG, MSI, EXE or DEB). |
| software.packages.install_script           | string   | body  | Command that Fleet runs to install software. |
| software.packages.pre_install_query        | string   | body  | Condition query that determines if the install will proceed. |
| software.packages.post_install_script      | string   | body  | Script that runs after software install. |
| software.packages.uninstall_script       | string   | body  | Command that Fleet runs to uninstall software. |
| software.packages.self_service           | boolean   | body  | If `true` lists software in the self-service. |
| software.packages.labels_include_any     | array   | body  | Target hosts that have any label in the array. Only one of `labels_include_any` or `labels_exclude_any` can be included. If neither are included, all hosts are targeted. |
| software.packages.labels_exclude_any     | array   | body  | Target hosts that don't have any label in the array. Only one of `labels_include_any` or `labels_exclude_any` can be included. If neither are included, all hosts are targeted. |
| mdm.apple_settings.enable_disk_encryption | bool   | body  | Whether disk encryption should be enabled for hosts that belong to this fleet.                                                                                                                                                       |
| force                                     | bool   | query | Force apply the spec even if there are (ignorable) validation errors. Those are unknown keys and agent options-related validations.                                                                                                 |
| dry_run                                   | bool   | query | Validate the provided JSON for unknown keys and invalid value types and return any validation errors, but do not apply the changes.                                                                                                 |

#### Example

`POST /api/v1/fleet/spec/fleets`

##### Request body

```json
{
  "specs": [
    {
      "name": "Client Platform Engineering",
      "features": {
        "enable_host_users": false,
        "enable_software_inventory": true,
        "additional_queries": {
          "foo": "SELECT * FROM bar;"
        }
      },
      "agent_options": {
        "spec": {
          "config": {
            "options": {
              "pack_delimiter": "/",
              "logger_tls_period": 10,
              "distributed_plugin": "tls",
              "disable_distributed": false,
              "logger_tls_endpoint": "/api/v1/osquery/log",
              "distributed_interval": 10,
              "distributed_tls_max_attempts": 3
            },
            "decorators": {
              "load": [
                "SELECT uuid AS host_uuid FROM system_info;",
                "SELECT hostname AS hostname FROM system_info;"
              ]
            }
          },
          "overrides": {}
        }
      },
      "secrets": [
        {
          "secret": "fTp52/twaxBU6gIi0J6PHp8o5Sm1k1kn"
        },
        {
          "secret": "bhD5kiX2J+KBgZSk118qO61ZIdX/v8On"
        }
      ],
      "mdm": {
        "macos_updates": {
          "minimum_version": "12.3.1",
          "deadline": "2023-12-01"
        },
        "apple_settings": {
          "assets": [
            {
              "path": "path/to/assets/asset.json"
            },
          ],
          "enable_disk_encryption": true
        }
      },
      "software": {
        "packages": [
          {
            "url": "https://cdn.zoom.us/prod/5.16.10.26186/x64/ZoomInstallerFull.msi",
            "pre_install_query": "SELECT 1 FROM macos_profiles WHERE uuid='c9f4f0d5-8426-4eb8-b61b-27c543c9d3db';",
            "post_install_script": "sudo /Applications/Falcon.app/Contents/Resources/falconctl license 0123456789ABCDEFGHIJKLMNOPQRSTUV-WX",
            "self_service": true,
          }
        ],
        "app_store_apps": [
          {
            "app_store_id": "12464567",
            "self_service": true
          }
        ]
      }
    }
  ]
}
```

#### Default response

`Status: 200`

```json
{
  "fleet_ids_by_name": {
    "Client Platform Engineering": 123
  }
}
```

### Apply labels

Adds the supplied labels to Fleet. Each label requires the `name`, and `label_membership_type` properties.

If the `label_membership_type` is set to `dynamic`, the `query` property must also be specified with the value set to a query in SQL syntax.

If the `label_membership_type` is set to `manual`, the `hosts` property must also be specified with the value set to a list of host identifiers (`hardware_serial`, `uuid`, or `id`).

`POST /api/v1/fleet/spec/labels`

#### Parameters

| Name  | Type | In   | Description                                                                                                   |
| ----- | ---- | ---- | ------------------------------------------------------------------------------------------------------------- |
| fleet_id | int | query | The ID of the fleet to set labels to; omit to set global labels |
| specs | object[] | body | A list of the label to apply. Each label requires the `name`, `query`, and `label_membership_type` properties. Each label's `name` and `description` must be 255 characters or fewer. |
| labels_to_move | object[] | body | Labels in `specs` whose names are moving between the global level and a fleet. Each object has a `name` and, when applying global labels, the `from_fleet_id` of the fleet the name is moving from. List a name once per fleet it's moving from. Omit `from_fleet_id` when applying a fleet's labels, since the name is moving from the global level. |

A global label and a fleet label can't have the same name. `labels_to_move` lets a GitOps run move a name across that boundary in one run: this endpoint renames the existing labels so the new ones can be created, and GitOps deletes the renamed labels at the end of the run.

When applying global labels, only the listed fleets' labels are renamed. If another fleet has a label with one of the names, the request fails with `409` and no labels are renamed. Names with no label to rename are skipped, since an earlier request in the same GitOps run may already have renamed it.

#### Example

`POST /api/v1/fleet/spec/labels`

##### Request body

```json
{
  "specs": [
    {
      "name": "Ubuntu",
      "description": "Filters Ubuntu hosts",
      "query": "SELECT 1 FROM os_version WHERE platform = 'ubuntu';",
      "label_membership_type": "dynamic"
    },
    {
      "name": "local_machine",
      "description": "Includes only my local machine",
      "label_membership_type": "manual",
      "hosts": ["C02XK1Z2JG5J"]
    }
  ],
  "labels_to_move": [
    {
      "name": "local_machine",
      "from_fleet_id": 2
    }
  ]
}
```

##### Default response

`Status: 200`

### Get labels

Gets all labels visible to the currently logged-in user.

`GET /api/v1/fleet/spec/labels`

#### Parameters

| Name  | Type | In   | Description                                                                                                   |
| ----- | ---- | ---- | ------------------------------------------------------------------------------------------------------------- |
| fleet_id | int | query | The ID of the fleet to view all labels from; omit to see all labels, supply 0 to see only global labels |

#### Example

`GET /api/v1/fleet/spec/labels`

##### Default response

`Status: 200`

```json
{
  "specs": [
    {
      "id": 6,
      "name": "All Hosts",
      "description": "All hosts which have enrolled in Fleet",
      "query": "SELECT 1;",
      "label_type": "builtin",
      "label_membership_type": "dynamic",
      "fleet_id": null,
      "fleet_id": null,
      "fleet_name": null
    },
    {
      "id": 7,
      "name": "macOS",
      "description": "All macOS hosts",
      "query": "SELECT 1 FROM os_version WHERE platform = 'darwin';",
      "platform": "darwin",
      "label_type": "builtin",
      "label_membership_type": "dynamic",
      "fleet_id": null,
      "fleet_id": null,
      "fleet_name": null
    },
    {
      "id": 8,
      "name": "Ubuntu Linux",
      "description": "All Ubuntu hosts",
      "query": "SELECT 1 FROM os_version WHERE platform = 'ubuntu' OR platform_like LIKE '%ubuntu%';",
      "platform": "ubuntu",
      "label_type": "builtin",
      "label_membership_type": "dynamic",
      "fleet_id": null,
      "fleet_id": null,
      "fleet_name": null
    },
    {
      "id": 9,
      "name": "CentOS Linux",
      "description": "All CentOS hosts",
      "query": "SELECT 1 FROM os_version WHERE platform = 'centos' OR name LIKE '%centos%'",
      "label_type": "builtin",
      "label_membership_type": "dynamic",
      "fleet_id": null,
      "fleet_id": null,
      "fleet_name": null
    },
    {
      "id": 10,
      "name": "MS Windows",
      "description": "All Windows hosts",
      "query": "SELECT 1 FROM os_version WHERE platform = 'windows';",
      "platform": "windows",
      "label_type": "builtin",
      "label_membership_type": "dynamic",
      "fleet_id": null,
      "fleet_id": null,
      "fleet_name": null
    },
    {
      "id": 11,
      "name": "Ubuntu",
      "description": "Filters Ubuntu hosts",
      "query": "SELECT 1 FROM os_version WHERE platform = 'ubuntu' OR platform_like LIKE '%ubuntu%';",
      "label_type": "builtin",
      "label_membership_type": "dynamic",
      "fleet_id": null,
      "fleet_id": null,
      "fleet_name": null
    },
    {
      "id": 4663,
      "name": "Team: g-software",
      "description": "Workstations used by team g-software",
      "query": "",
      "platform": "",
      "label_type": "regular",
      "label_membership_type": "manual",
      "display_text": "Team: g-software",
      "fleet_id": 1,
      "fleet_id": 1,
      "fleet_name": "Workstations"
    }
  ]
}
```

### Get label

Returns the label specified by name if it exists and its fleet (if any) is accessible by the current user. If more than one of those fleets has a label with that name, returns `409` unless `fleet_id` is set.

Fleets can have labels with the same name. If the name matches labels on more than one fleet the user can access, this endpoint returns `409`.

`GET /api/v1/fleet/spec/labels/{name}`

#### Parameters

| Name     | Type   | In    | Description                                                                                                                                     |
| -------- | ------ | ----- | ----------------------------------------------------------------------------------------------------------------------------------------------- |
| name     | string | path  | **Required.** The label's name.                                                                                                                 |
| fleet_id | integer    | query | _Available in Fleet Premium._ Looks the name up among the global labels and this fleet's labels. Supply 0 to look it up among the global labels only. |

#### Example

`GET /api/v1/fleet/spec/labels/local_machine`

##### Default response

`Status: 200`

```json
{
  "specs": {
    "id": 12,
    "name": "local_machine",
    "description": "Includes only my local machine",
    "query": "",
    "label_membership_type": "manual",
    "fleet_id": null
  }
}
```

### Get enroll secrets

Returns the valid global enroll secrets.

`GET /api/v1/fleet/spec/enroll_secret`

#### Parameters

None.

#### Example

`GET /api/v1/fleet/spec/enroll_secret`

##### Default response

`Status: 200`

```json
{
  "spec": {
    "secrets": [
      {
        "secret": "fTp52/twaxBU6gIi0J6PHp8o5Sm1k1kn",
        "created_at": "2021-01-07T19:40:04Z"
      },
      {
        "secret": "bhD5kiX2J+KBgZSk118qO61ZIdX/v8On",
        "created_at": "2021-01-04T21:18:07Z"
      }
    ]
  }
}
```

### Modify enroll secrets

This replaces the active global enroll secrets with the secrets specified.

`POST /api/v1/fleet/spec/enroll_secret`

#### Parameters

| Name    | Type | In   | Description                                                                                                      |
| ------- | ---- | ---- | ---------------------------------------------------------------------------------------------------------------- |
| secrets | list | body | **Required.** The plain text string used as the enroll secret. Note that there is a limit of 50 secrets allowed. |

#### Example

##### Request body

```json
{
  "spec": {
    "secrets": [
      {
        "secret": "fTp52/twaxBU6gIi0J6PHp8o5Sm1k1kn"
      }
    ]
  }
}
```

`POST /api/v1/fleet/spec/enroll_secret`

##### Default response

`Status: 200`

### Store secret variables

Stores secret variables prefixed with `$FLEET_SECRET_` to Fleet.

`PUT /api/v1/fleet/spec/secret_variables`

#### Parameters

| Name    | Type | In   | Description                                                                                                      |
| ------- | ---- | ---- | ---------------------------------------------------------------------------------------------------------------- |
| secrets | list | body | **Required.** List of objects consisting of fields: `name` and `value`
| dry_run | boolean | body | **Optional.** If true, validates the provided secrets and returns any validation errors, but does not apply the changes.

#### Example

`PUT /api/v1/fleet/spec/secret_variables`

##### Request body

```json
{
  "secrets": [
    {
      "name": "FLEET_SECRET_SOME_API_TOKEN",
      "value": "971ef02b93c74ca9b22b694a9251f1d6"
    }
  ]
}

```

##### Default response

`Status: 200`

---

## Live report

These API routes are used by the Fleet UI.

- [Check live report status](#check-live-report-status)
- [Check result store status](#check-result-store-status)
- [Search targets](#search-targets)
- [Count targets](#count-targets)

### Check live report status

This checks the status of Fleet's ability to run a live report. If an error is present in the response, Fleet won't be able to run a live report successfully. The Fleet UI uses this endpoint to make sure that the Fleet instance is correctly configured to run live reports.

`GET /api/v1/fleet/status/live_query`

#### Parameters

None.

#### Example

`GET /api/v1/fleet/status/live_query`

##### Default response

`Status: 200`

### Check result store status

This checks Fleet's result store status. If an error is present in the response, Fleet won't be able to run a live report successfully. The Fleet UI uses this endpoint to make sure that the Fleet instance is correctly configured to run live reports.

`GET /api/v1/fleet/status/result_store`

#### Parameters

None.

#### Example

`GET /api/v1/fleet/status/result_store`

##### Default response

`Status: 200`

### Search targets

Accepts a search query and a list of host IDs to omit and returns a set of up to ten matching hosts. If
a query ID is provided and the referenced query allows observers to run, targets will include hosts
for which the user has an observer role.

`POST /api/latest/fleet/hosts/search`

#### Parameters

| Name              | Type    | In   | Description                                                                                                                                     |
| ----------------- | ------- | ---- | ----------------------------------------------------------------------------------------------------------------------------------------------- |
| query             | string  | body | The query used to identify hosts to target. Searchable items include a `display_name`, `hostname`, `hardware_serial`, `uuid` or `primary_ip`. |
| report_id          | integer | body | The saved query (if any) that will be run. The `observer_can_run` property on the query and the user's roles affect which targets are included. |
| excluded_host_ids | array   | body | The list of host ids to omit from the search results.                                                                                           |
| exclude_mobile_hosts | boolean | body | If `true`, iOS, iPadOS, and Android hosts are omitted from the search results. Used when targeting live reports, which mobile hosts can't run. Default is `false`. |

#### Example

`POST /api/v1/fleet/hosts/search`

##### Request body

```json
{
  "query": "foo",
  "report_id": 42,
  "selected": {
    "hosts": [],
    "labels": [],
    "fleets": [1]
  }
}
```

##### Default response

```json
{
  "targets": {
    "hosts": [
      {
        "created_at": "2021-02-03T16:11:43Z",
        "updated_at": "2021-02-03T21:58:19Z",
        "id": 1337,
        "detail_updated_at": "2021-02-03T21:58:10Z",
        "label_updated_at": "2021-02-03T21:58:10Z",
        "last_enrolled_at": "2021-02-03T16:11:43Z",
        "seen_time": "2021-02-03T21:58:20Z",
        "hostname": "foof41482833",
        "uuid": "a2064cef-0000-0000-afb9-283e3c1d487e",
        "platform": "rhel",
        "osquery_version": "4.5.1",
        "os_name": "CentOS",
        "os_version": "6.10.0",
        "build": "",
        "platform_like": "rhel",
        "code_name": "",
        "uptime": 32688000000000,
        "memory": 2086899712,
        "cpu_type": "x86_64",
        "cpu_subtype": "142",
        "cpu_brand": "Intel(R) Core(TM) i5-8279U CPU @ 2.40GHz",
        "cpu_physical_cores": 4,
        "cpu_logical_cores": 4,
        "hardware_vendor": "",
        "hardware_model": "",
        "hardware_version": "",
        "hardware_serial": "",
        "computer_name": "foof41482833",
        "display_name": "foof41482833",
        "primary_ip": "172.20.0.3",
        "primary_mac": "02:42:ac:14:00:03",
        "distributed_interval": 10,
        "config_tls_refresh": 10,
        "logger_tls_period": 10,
        "additional": {},
        "status": "offline",
        "display_text": "foof41482833"
      }
    ]
  }
}
```

### Count targets

Counts the number of online and offline hosts included in a given set of selected targets.

`POST /api/latest/fleet/targets/count`

#### Parameters

| Name     | Type    | In   | Description                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                 |
| -------- | ------- | ---- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| report_id | integer | body | The saved query (if any) that will be run. The `observer_can_run` property on the query and the user's roles determine which targets are included.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                          |
| selected | object  | body | The object includes lists of selected host IDs (`selected.hosts`), label IDs (`selected.labels`), and fleet IDs (`selected.fleets`). When provided, builtin label IDs, custom label IDs and fleet IDs become `AND` filters. Within each selector, selecting two or more fleets, two or more builtin labels, or two or more custom labels, behave as `OR` filters. There's one special case for the builtin label "All hosts", if such label is selected, then all other label and fleet selectors are ignored (and all hosts will be selected). If a host ID is explicitly included in `selected.hosts`, then it is assured that the query will be selected to run on it (no matter the contents of `selected.labels` and `selected.fleets`). Use `0` fleet ID to filter by hosts assigned to "Unassigned". See examples below. |

#### Example

`POST /api/latest/fleet/targets/count`

##### Request body

```json
{
  "report_id": 1337,
  "selected": {
    "hosts": [],
    "labels": [42],
    "fleets": []
  }
}
```

##### Default response

```json
{
  "targets_count": 813,
  "targets_offline": 813,
  "targets_online": 0
}
```

---

## Trigger cron schedule

This API is used by the `fleetctl` CLI tool to make requests to trigger an ad hoc run of all jobs in
a specified cron schedule.

### Trigger

This makes a request to trigger the specified cron schedule. Upon receiving the request, the Fleet
server first checks the current status of the schedule, and it returns an error if a run is
currently pending.

`POST /api/latest/fleet/trigger`

#### Parameters

| Name | Type   | In    | Description                               |
| ---- | ------ | ----- | ----------------------------------------- |
| name | string | query | The name of the cron schedule to trigger. Supported trigger names are `apple_mdm_dep_profile_assigner`, `automations`, `cleanups_then_aggregation`, `integrations`, `mdm_apple_profile_manager`, `usage_statistics`, and `vulnerabilities`|


#### Example

`POST /api/latest/fleet/trigger?name=automations`

##### Default response

`Status: 200`

---

## Fleet-desktop-token-authenticated routes

Fleet-desktop-token-authenticated routes are routes used by the [Fleet Desktop](https://fleetdm.com/guides/fleet-desktop). application, and on iOS and iPadOS by the self-service Web Clip. Unlike most other routes, an API token does not authenticate them. They use a Fleet Desktop token.

If you're using Fleet Premium, you can require single sign-on (SSO) in front of these routes.

Some routes are always exempt from SSO and others are exempt while a host is still going through [setup experience](https://fleetdm.com/guides/setup-experience):

- [Get Fleet Desktop information](#get-fleet-desktop-information) (`GET /api/v1/fleet/device/{token}/desktop`) — *always exempt; polled by the Fleet Desktop tray app*
- [Ping Server with Device Token](#ping-server-with-device-token) (`HEAD /api/v1/fleet/device/{token}/ping`) — *always exempt; polled by the Fleet Desktop tray app*
- `POST /api/v1/fleet/device/{token}/debug/errors` — *always exempt; agent error reporting*
- [Migrate device to Fleet from another MDM solution](#migrate-device-to-fleet-from-another-mdm-solution) (`POST /api/v1/fleet/device/{token}/migrate_mdm`) — *always exempt*
- [Get device's transparency URL](#get-devices-transparency-url) (`GET /api/v1/fleet/device/{token}/transparency`) — *always exempt*
- [Initiate Fleet Desktop single sign-on](#initiate-fleet-desktop-single-sign-on) (`POST /api/v1/fleet/device/{token}/sso`) — *always exempt; starts the sign-in flow*
- `GET /api/v1/fleet/device/{token}` — *exempt during [setup experience](https://fleetdm.com/guides/setup-experience)*
- `POST /api/v1/fleet/device/{token}/refetch` — *exempt during setup experience*
- [Get device's Google Chrome profiles](#get-devices-google-chrome-profiles) (`GET /api/v1/fleet/device/{token}/device_mapping`, deprecated) — *exempt during setup experience*
- [Get device's mobile device management (MDM) and Munki information](#get-devices-mobile-device-management-mdm-and-munki-information) (`GET /api/v1/fleet/device/{token}/macadmins`) — *exempt during setup experience*
- [Get device's policies](#get-devices-policies) (`GET /api/v1/fleet/device/{token}/policies`) — *exempt during setup experience*
- [Get device's software](#get-devices-software) (`GET /api/v1/fleet/device/{token}/software`) — *exempt during setup experience*
- `POST /api/v1/fleet/device/{token}/software/install/{software_title_id}` — *exempt during setup experience*
- [Install all self-service software](#install-all-self-service-software) (`POST /api/v1/fleet/device/{token}/software/install_all`) — *exempt during setup experience*
- [Uninstall software via self-service](#uninstall-software-via-self-service) (`POST /api/v1/fleet/device/{token}/software/uninstall/{software_title_id}`) — *exempt during setup experience*
- [Get device's software install results](#get-devices-software-install-results) (`GET /api/v1/fleet/device/{token}/software/install/{install_uuid}/results`) — *exempt during setup experience*
- [Get uninstall results via self-service](#get-uninstall-results-via-self-service) (`GET /api/v1/fleet/device/{token}/software/uninstall/{execution_id}/results`) — *exempt during setup experience*
- [Get device's self-service categories](#get-devices-self-service-categories) (`GET /api/v1/fleet/device/{token}/software/self_service_categories`) — *exempt during setup experience*
- [Download device software icon](#download-device-software-icon) (`GET /api/v1/fleet/device/{token}/software/titles/{software_title_id}/icon`) — *exempt during setup experience*
- [Get device's certificates](#get-devices-certificates) (`GET /api/v1/fleet/device/{token}/certificates`) — *exempt during setup experience*
- `POST /api/v1/fleet/device/{token}/setup_experience/status` — *exempt during setup experience*
- `POST /api/v1/fleet/device/{token}/mdm/linux/trigger_escrow` — *exempt during setup experience*
- `POST /api/v1/fleet/device/{token}/bypass_conditional_access` — *exempt during setup experience*
- [Get device's Google conditional access status](#get-devices-google-conditional-access-status) (`POST /api/v1/fleet/device/{token}/conditional_access/google`) — *exempt during setup experience*
- [Download device's MDM manual enrollment profile](#download-devices-mdm-manual-enrollment-profile) (`GET /api/v1/fleet/device/{token}/mdm/apple/manual_enrollment_profile`) — *exempt during setup experience*
- [Get device's software MDM command results](#get-devices-software-mdm-command-results) (`GET /api/v1/fleet/device/{token}/software/commands/{command_uuid}/results`) — *exempt during setup experience*
- `POST /api/v1/fleet/device/{token}/configuration_profiles/{profile_uuid}/resend` — *exempt during setup experience*

#### Get device's Google Chrome profiles

Same as [Get host's Google Chrome profiles](https://fleetdm.com/docs/using-fleet/rest-api#get-hosts-google-chrome-profiles) for the current device.

`GET /api/v1/fleet/device/{token}/device_mapping`

##### Parameters

| Name  | Type   | In   | Description                        |
| ----- | ------ | ---- | ---------------------------------- |
| token | string | path | The device's authentication token. |

#### Get device's mobile device management (MDM) and Munki information

Same as [Get host's mobile device management and Munki information](https://fleetdm.com/docs/using-fleet/rest-api#get-hosts-mobile-device-management-mdm-and-munki-information) for the current device.

`GET /api/v1/fleet/device/{token}/macadmins`

##### Parameters

| Name  | Type   | In   | Description                        |
| ----- | ------ | ---- | ---------------------------------- |
| token | string | path | The device's authentication token. |

#### Ping Server with Device Token
Ping the server. OK response expected if the device token is still valid.

`HEAD /api/v1/fleet/device/{token}/ping`

##### Parameters

| Name  | Type   | In   | Description                        |
| ----- | ------ | ---- | ---------------------------------- |
| token | string | path | The device's authentication token. |

##### Example

`HEAD /api/v1/fleet/device/abcdef012456789/ping`

##### Default response

`Status: 200`

#### Get Fleet Desktop information
_Available in Fleet Premium_

Gets all information required by Fleet Desktop, this includes things like the number of failed policies or notifications to show/hide menu items.

`GET /api/v1/fleet/device/{token}/desktop`

##### Parameters

| Name  | Type   | In   | Description                        |
| ----- | ------ | ---- | ---------------------------------- |
| token | string | path | The device's authentication token. |

##### Example

`GET /api/v1/fleet/device/abcdef012456789/desktop`

##### Default response

`Status: 200`

```json
{
  "failing_policies_count": 3,
  "failing_unhidden_policies_count": 1, // Available in Fleet Premium
  "self_service": true,
  "notifications": {
    "needs_mdm_migration": true,
    "renew_enrollment_profile": false,
  },
  "config": {
    "org_info": {
      "org_name": "Fleet",
      "org_logo_url_dark_mode": "https://example.com/logo.jpg",
      "org_logo_url_light_mode": "https://example.com/logo-light.jpg",
      "contact_url": "https://fleetdm.com/company/contact"
    },
    "mdm": {
      "macos_migration": {
        "mode": "forced"
      }
    }
  }
}
```

`failing_policies_count` counts all failing policies, including those marked `hidden`. `failing_unhidden_policies_count` (_Available in Fleet Premium_) counts only failing policies that aren't hidden, i.e. the failing policies that will actually be shown to the end user on the **Policies** page in Fleet Desktop.

In regards to the `notifications` key:

- `needs_mdm_migration` means that the device fits all the requirements to allow the user to initiate an MDM migration to Fleet.
- `renew_enrollment_profile` means that the device is currently unmanaged from MDM but should be DEP enrolled into Fleet.

#### Initiate Fleet Desktop single sign-on
_Available in Fleet Premium_

Starts the SAML authentication flow for the Fleet Desktop "My device" page. Returns the IdP URL to send the browser to. Fleet also sets a handshake cookie, which it reads back when the IdP redirects to the callback.

`POST /api/v1/fleet/device/{token}/sso`

##### Parameters

| Name  | Type   | In   | Description                        |
| ----- | ------ | ---- | ---------------------------------- |
| token | string | path | The device's authentication token. |

##### Example

`POST /api/v1/fleet/device/abcdef012456789/sso`

##### Default response

`Status: 200`

```json
{
  "url": "https://idp.example.com/saml/sso?SAMLRequest=..."
}
```

This endpoint sets the `__Host-FLEETSSOSESSIONID` handshake cookie. Fleet uses it to validate the SAML response when the IdP redirects back to the existing MDM SSO callback, `POST /api/v1/fleet/mdm/sso/callback`. There's no new callback route, so IdP apps that already point at that URL keep working. On success, the callback replies `303` to the device page and sets the `__Host-FLEET_DESKTOP_SESSION` cookie that carries the device SSO session.

##### Error responses

| Status | When |
| ------ | ---- |
| `400`  | `fleet_desktop.sso_enabled` is `false`, no IdP is configured under `mdm.end_user_authentication`, the device page and the IdP callback aren't served from the same host, or Fleet couldn't fetch and parse the IdP metadata. |
| `401`  | The device token is invalid or expired. |
| `402`  | Fleet Premium is required. |
| `429`  | The rate limit was exceeded. This endpoint uses its own bucket, set by `auth.sso_rate_limit_per_minute`. The default is the login rate of 10 requests per minute. |

##### Which IdP identity is accepted

Fleet accepts any identity the configured IdP authenticates. Completing the flow proves that a person signed in at the IdP. Fleet doesn't compare that identity against the host's enrollment-time IdP account, so the device token stays the only host-specific secret.

Fleet records the authenticated identity in `mdm_idp_accounts`, which it shares with the MDM SSO flows, and the device SSO session references it. This flow never writes a host-to-IdP-account association in `host_mdm_idp_accounts`. That link belongs to enrollment.

##### Callback failures

Once the callback has verified the assertion and identified the flow as Fleet Desktop, failures redirect to `/device/{token}?sso_error=<reason>` and set no session cookie. Reasons are `sso_disabled` (the setting was turned off between initiation and the callback) and `server_error`.

Failures before that point have no SSO session to read the device page URL from. To handle them, Fleet sets `RelayState` to `fleet_desktop` on the SAML `AuthnRequest`, and the IdP echoes it back with the assertion. The callback uses that value to tell a Fleet Desktop flow apart from the MDM flows. It then redirects to a device error page instead of the shared MDM one:

- An assertion that doesn't verify redirects to `/device/sso-error?reason=error`.
- A missing or expired handshake cookie redirects to `/device/sso-error?reason=session_expired`.

Without a `RelayState` that Fleet recognizes, these fall back to `/mdm/sso/callback?error=true` and `/mdm/sso/callback?error=true&reason=session_expired`.

##### Hosts and cookies

Both cookies use the `__Host-` prefix, which scopes them to a single host name. The device page and the SAML callback must therefore be reached on the same host name. The port can differ, because cookies aren't port-scoped.

Pointing `fleet_desktop.alternative_browser_host` or `mdm.apple_server_url` at a different host than `server_settings.server_url` makes single sign-on for Fleet Desktop unusable. Neither cookie reaches the leg that needs to read it. Rather than send the end user into a redirect loop, this endpoint fails with `400`.

Only this endpoint sets the `fleet_desktop` SSO initiator, and it sets it server-side. `POST /api/v1/fleet/mdm/sso` is unauthenticated and reads its initiator and host UUID from the request body, so it rejects this initiator with `400`. Accepting it there would create a device SSO session for any host UUID, without the caller ever holding that host's device token.

#### Get device's software

Lists the software installed on the current device.

`GET /api/v1/fleet/device/{token}/software`

##### Parameters

| Name  | Type   | In   | Description                        |
| ----- | ------ | ---- | ---------------------------------- |
| token | string | path | The device's authentication token. |
| self_service | bool | query | Filter `self_service` software. |
| query   | string | query | Search query keywords. Searchable fields include `name`. |
| vulnerable | boolean | query | If `true` or `1`, only list software that have vulnerabilities. Default is `false`. |
| min_cvss_score | integer | query | _Available in Fleet Premium_. Filters to include only software with vulnerabilities that have a CVSS version 3.x base score higher than the specified value. Must be provided with `vulnerable=true`. |
| max_cvss_score | integer | query | _Available in Fleet Premium_. Filters to only include software with vulnerabilities that have a CVSS version 3.x base score lower than what's specified. Must be provided with `vulnerable=true`. |
| exploit | boolean | query | _Available in Fleet Premium_. If `true`, filters to only include software with vulnerabilities that have been actively exploited in the wild (`cisa_known_exploit: true`). Default is `false`. Must be provided with `vulnerable=true`. |
| page | integer | query | Page number of the results to fetch.|
| per_page | integer | query | Results per page.|

##### Example

`GET /api/v1/fleet/device/bbb7cdcc-f1d9-4b39-af9e-daa0f35728e8/software`

##### Default response

`Status: 200`

```json
{
  "count": 3,
  "software": [
    {
      "id": 121,
      "name": "Google Chrome.app",
      "display_name": "Chrome",
      "icon_url": "/api/v1/fleet/device/bbb7cdcc-f1d9-4b39-af9e-daa0f35728e8/software/titles/121/icon",
      "package": {
        "name": "GoogleChrome.pkg",
        "version": "125.12.2",
        "self_service": true,
        "has_uninstall_script": true,
        "categories": ["Browsers"],
     	"last_install": {
          "install_uuid": "8bbb8ac2-b254-4387-8cba-4d8a0407368b",
      	  "installed_at": "2024-05-15T15:23:57Z"
        },
      },
      "app_store_app": null,
      "source": "apps",
      "status": "failed",
      "installed_versions": [
        {
          "version": "121.0",
          "last_opened_at": "2024-04-01T23:03:07Z",
          "vulnerabilities": ["CVE-2023-1234","CVE-2023-4321","CVE-2023-7654"],
          "installed_paths": ["/Applications/Google Chrome.app"]
        }
      ]
    },
    {
      "id": 143,
      "name": "Firefox.app",
      "display_name": "Firefox",
      "icon_url": "https://is1-ssl.mzstatic.com/image/thumb/Purple221/v4/d1/2f/ff/d12fff5b-fe7b-a41b-e55a-96606c7193b1/electron.png/512x512bb.png",
      "source": "apps",
      "status": null,
      "installed_versions": [
        {
          "version": "125.6",
          "last_opened_at": "2024-04-01T23:03:07Z",
          "vulnerabilities": [],
          "installed_paths": ["/Applications/Slack.app"]
        }
      ],
      "package": null,
      "app_store_app": {
        "app_store_id": "618783545",
        "categories": ["Communication"],
        "version": "25.08.10",
        "self_service": false,
        "last_install": null
      },
    },
    {
      "id": 144,
      "name": "Prettier",
      "package": null,
      "app_store_app": null,
      "source": "vscode_extensions",
      "extesnion_for": "cursor",
      "status": null,
      "installed_versions": [
        {
          "version": "1.2.6",
          "last_opened_at": "2024-04-01T23:03:07Z",
          "vulnerabilities": ["CVE-2023-1234","CVE-2023-4321","CVE-2023-7654"],
          "installed_paths": ["/Users/admin/.cursor/extensions/prettier"]
        }
      ],
    }
  ],
  "meta": {
    "has_next_results": false,
    "has_previous_results": false
  }
}
```

#### Get device's self-service categories

_Available in Fleet Premium_

Lists the self-service categories for the device's fleet. Fleet Desktop uses them to group software on the **Self-service** page.

`GET /api/v1/fleet/device/{token}/software/self_service_categories`

##### Parameters

| Name  | Type   | In   | Description                        |
| ----- | ------ | ---- | ---------------------------------- |
| token | string | path | The device's authentication token. |

##### Example

`GET /api/v1/fleet/device/bbb7cdcc-f1d9-4b39-af9e-daa0f35728e8/software/self_service_categories`

##### Default response

`Status: 200`

```json
{
  "self_service_categories": [
    {
      "id": 12,
      "name": "🌎 Browsers",
      "fleet_id": 3,
      "created_at": "2026-05-01T14:22:58Z",
      "updated_at": "2026-05-01T14:22:58Z"
    },
    {
      "id": 13,
      "name": "🧰 Developer tools",
      "fleet_id": 3,
      "created_at": "2026-05-01T14:22:58Z",
      "updated_at": "2026-05-01T14:22:58Z"
    }
  ]
}
```

### Download device software icon

_Available in Fleet Premium._

Retrieve the icon added via Fleet or icon from App Store (VPP).

`GET /api/v1/fleet/device/:token/software/titles/121/icon`

#### Parameters

| Name            | Type    | In   | Description                               |
| ----            | ------- | ---- | ----------------------------------------- |
| id              | integer | path | ID of the software title to get icon for. |

This endpoint will redirect (302) to the Apple-hosted URL of an icon if an icon override isn't set and a VPP app is added for the title on the host's fleet.

#### Example

`GET /api/v1/fleet/device/22aada07-dc73-41f2-8452-c0987543fd29/software/titles/121/icon`

##### Default response

`Status: 200`

```http
Status: 200
Content-Type: image/png
Content-Disposition: inline; filename="zoom-icon-512x512.png"
Content-Length: 124567

<BINARY_IMAGE_DATA>
```

### Get device's software install results

_Available in Fleet Premium._

`GET /api/v1/fleet/device/{token}/software/install/{install_uuid}/results`

Get the results of a Fleet-maintained app or custom package install if it was performed on the authenticated host.

| Name            | Type    | In   | Description                                      |
| ----            | ------- | ---- | --------------------------------------------     |
| token | string | path | **Required**. The device's authentication token. |
| install_uuid | string | path | **Required**. The software installation UUID. |

#### Example

`GET /api/v1/fleet/device/22aada07-dc73-41f2-8452-c0987543fd29/software/install/b15ce221-e22e-4c6a-afe7-5b3400a017da/results`

##### Default response

`Status: 200`

```json
{
  "results": {
    "install_uuid": "b15ce221-e22e-4c6a-afe7-5b3400a017da",
    "software_title": "Falcon.app",
    "software_title_id": 8353,
    "software_package": "FalconSensor-6.44.pkg",
    "host_id": 123,
    "status": "failed_install",
    "output": "Installing software...\nError: The operation can’t be completed because the item “Falcon” is in use.",
    "pre_install_query_output": "Query returned result\nSuccess",
    "post_install_script_output": "Running script...\nExit code: 1 (Failed)\nRolling back software install...\nSuccess"
  }
}
```

### Get device's software MDM command results

This endpoint returns the results for a specific MDM command associated with a software (un)install.

`GET /api/v1/fleet/device/{token}/software/commands/{command_uuid}/results`

#### Parameters

| Name                      | Type   | In    | Description                                                               |
| ------------------------- | ------ | ----- | ------------------------------------------------------------------------- |
| token | string | path | **Required**. The device's authentication token. |
| command_uuid  | string | path | The unique identifier of the command.  |

#### Example

`GET /api/v1/fleet/device/22aada07-dc73-41f2-8452-c0987543fd29/software/commands/a2064cef-0000-1234-afb9-283e3c1d487e/results`

##### Default response

`Status: 200`

```json
{
  "results": [
    {
      "host_uuid": "145cafeb-87c7-4869-84d5-e4118a927746",
      "command_uuid": "a2064cef-0000-1234-afb9-283e3c1d487e",
      "status": "Acknowledged",
      "updated_at": "2023-04-04:00:00Z",
      "request_type": "InstallApplication",
      "hostname": "mycomputer",
      "payload": "[base64]",
      "result": "[base64]",
      "results_metadata": {
        "software_installed": false,
        "vpp_verify_timeout_seconds": 600
      }
    }
  ]
}
```

`results_metadata` contains command-specific metadata.

For VPP `InstallApplication` command results, `results_metadata` may include:

| Name                      | Type    | Description |
| ------------------------- | ------- | ----------- |
| software_installed        | boolean | Whether Fleet has reconciled the app as installed on the host. |
| vpp_verify_timeout_seconds | integer | The VPP install verification timeout, in seconds, used by Fleet when determining whether an acknowledged install should be marked failed. |

> Note: If the server has not yet received a result for a command, it will return an empty object (`{}`).

#### Install all self-service software

Queues an install for every self-service software title available to the device that isn't already installed.

`POST /api/v1/fleet/device/{token}/software/install_all`

##### Parameters

| Name        | Type    | In    | Description                                                                                                                                          |
| ----------- | ------- | ----- | ---------------------------------------------------------------------------------------------------------------------------------------------------- |
| token       | string  | path  | **Required**. The device's authentication token.                                                                                                     |
| category_id | integer | query | Restrict to a single [self-service category](https://fleetdm.com/docs/rest-api/rest-api#self-service-categories). Must exist on the device's fleet. If omitted, all categories are included. |
| query       | string  | query | Restrict to titles whose name matches (same semantics as the self-service list endpoint). If omitted, no name filter is applied. |

##### Example

`POST /api/v1/fleet/device/22aada07-dc73-41f2-8452-c0987543fd29/software/install_all?category_id=12&query=zoom`

##### Default response

`Status: 202`

### Uninstall software via self-service

Uninstalls software from a host via the My device page.

`POST /api/v1/fleet/device/{token}/software/uninstall/:software_title_id`

#### Parameters

| Name              | Type       | In   | Description                                      |
| ---------         | ---------- | ---- | --------------------------------------------     |
| token | string | path | **Required**. The device's authentication token. |
| software_title_id | integer    | path | **Required**. The software title's ID.           |

#### Example

`POST /api/v1/fleet/device/22aada07-dc73-41f2-8452-c0987543fd29/software/uninstall/123`

##### Default response

`Status: 202`

#### Get uninstall results via self-service

Gets the result of a uninstall performed on a host, viewed from the My device page.

`GET /api/v1/fleet/device/{token}/software/uninstall/{execution_id}/results`

#### Parameters

| Name         | Type   | In   | Description                                   |
| ----         | ------ | ---- | --------------------------------------------  |
| execution_id | string | path | **Required**. The execution id of the script. |

#### Example

`GET /api/v1/fleet/device/22aada07-dc73-41f2-8452-c0987543fd29/software/uninstall/22aada07-dc73-41f2-8452-c0987543fd29/results`

##### Default response

`Status: 200`

```json
{
  "script_contents": "echo 'hello'",
  "exit_code": 0,
  "output": "hello",
  "message": "",
  "hostname": "Test Host",
  "host_timeout": false,
  "host_id": 1,
  "execution_id": "e797d6c6-3aae-11ee-be56-0242ac120002",
  "runtime": 20,
  "created_at": "2024-09-11T20:30:24Z"
}
```

#### Get device's policies

_Available in Fleet Premium_

Lists the policies applied to the current device. Policies are returned in a device-safe representation that excludes the policy author's identity and the raw SQL query.

`GET /api/v1/fleet/device/{token}/policies`

##### Parameters

| Name  | Type   | In   | Description                        |
| ----- | ------ | ---- | ---------------------------------- |
| token | string | path | The device's authentication token. |
| include_hidden_policies | boolean | query | If `true`, the response includes policies marked `hidden`. Hidden policies are omitted by default. |

##### Example

`GET /api/v1/fleet/device/abcdef012456789/policies`

##### Default response

`Status: 200`

```json
{
  "policies": [
    {
      "id": 1,
      "name": "SomePolicy",
      "description": "this is a policy",
      "resolution": "fix with these steps...",
      "platform": "windows,linux",
      "critical": false,
      "conditional_access_enabled": false,
      "response": "pass"
    },
    {
      "id": 2,
      "name": "SomePolicy2",
      "description": "this is another policy",
      "resolution": "fix with these other steps...",
      "platform": "darwin",
      "critical": true,
      "conditional_access_enabled": false,
      "response": "fail"
    },
    {
      "id": 3,
      "name": "SomePolicy3",
      "description": "",
      "platform": "",
      "critical": false,
      "conditional_access_enabled": false,
      "response": ""
    }
  ]
}
```

#### Get device's certificates

Available for macOS, iOS, and iPadOS hosts only. Requires Fleet's MDM properly [enabled and configured](https://fleetdm.com/docs/using-fleet/mdm-setup).


Lists the certificates installed on the current device.

`GET /api/v1/fleet/device/{token}/certificates`

##### Parameters

| Name  | Type   | In   | Description                        |
| ----- | ------ | ---- | ---------------------------------- |
| token | string | path | The device's authentication token. |
| page | integer | query | Page number of the results to fetch.|
| per_page | integer | query | Results per page.|
| order_key | string | query | What to order results by. Options include `common_name` and `not_valid_after`. Default is `common_name`. |
| order_direction | string | query | **Requires `order_key`**. The direction of the order given the order key. Options include `asc` and `desc`. Default is `asc`. |

##### Example

`GET /api/v1/fleet/device/bbb7cdcc-f1d9-4b39-af9e-daa0f35728e8/certificates`

#### Default response

`Status: 200`

```json
{
  "certificates": [
    {
      "id": 3,
      "not_valid_after": "2021-08-19T02:02:17Z",
      "not_valid_before": "2021-08-19T02:02:17Z",
      "certificate_authority": true,
      "common_name": "FleetDM",
      "key_algorithm": "rsaEncryption",
      "key_strength": 2048,
      "key_usage": "CRL Sign, Key Cert Sign",
      "serial": 1,
      "signing_algorithm": "sha256WithRSAEncryption",
      "subject": {
        "country": "US",
        "organization": "Fleet Device Management Inc.",
        "organizational_unit": "Fleet Device Management Inc.",
        "common_name": "FleetDM"
      },
      "issuer": {
        "country": "US",
        "organization": "Fleet Device Management Inc.",
        "organizational_unit": "Fleet Device Management Inc.",
        "common_name": "FleetDM"
      },
      "source": "user",
      "username": "alice"
    }
  ],
  "meta": {
    "has_next_results": false,
    "has_previous_results": false
  }
}
```

#### Get device's notification

Gets an end user notification for the current device, as Fleet Desktop shows it. Today, Fleet uses these notifications to warn end users before it closes and updates apps.

`GET /api/v1/fleet/device/{token}/notifications/{uuid}`

##### Parameters

| Name  | Type   | In   | Description                        |
| ----- | ------ | ---- | ---------------------------------- |
| token | string | path | The device's authentication token. |
| uuid  | string | path | **Required**. The notification's UUID. |

If the notification belongs to another host, Fleet returns `404`.

##### Example

`GET /api/v1/fleet/device/bbb7cdcc-f1d9-4b39-af9e-daa0f35728e8/notifications/5f3e2a9c-8d41-4b7e-9c0a-1e6f2d3b4a5c`

##### Default response

`Status: 200`

```json
{
  "uuid": "5f3e2a9c-8d41-4b7e-9c0a-1e6f2d3b4a5c",
  "org_logo_url_light_mode": "https://example.com/logo-light.png",
  "org_logo_url_dark_mode": "https://example.com/logo-dark.png",
  "title": "Save your work",
  "description": "These apps will close and update in **1 hour**.",
  "items": [
    {
      "software_title_id": 121,
      "icon_url": "/api/latest/fleet/device/bbb7cdcc-f1d9-4b39-af9e-daa0f35728e8/software/titles/121/icon",
      "name": "Google Chrome.app",
      "display_name": "Chrome"
    },
    {
      "software_title_id": 143,
      "icon_url": null,
      "name": "Firefox.app"
    }
  ],
  "actions": [
    {
      "id": "remind",
      "label": "Remind me 5 minutes before"
    },
    {
      "id": "update_now",
      "label": "Update now"
    }
  ],
  "install_at": "2026-11-11T17:00:00Z"
}
```

`description` is Markdown. `items` lists the apps the notification is about. After the end user chooses **Update now**, each item also includes `install_status` (`pending_install`, `installed`, or `failed_install`) and `status`, the label Fleet Desktop shows for it. `install_at` is when Fleet closes and updates the apps.

#### Act on device's notification

Records the end user's choice on a notification for the current device and returns the updated notification.

`POST /api/v1/fleet/device/{token}/notifications/{uuid}/actions`

##### Parameters

| Name   | Type   | In   | Description                        |
| ------ | ------ | ---- | ---------------------------------- |
| token  | string | path | The device's authentication token. |
| uuid   | string | path | **Required**. The notification's UUID. |
| action | string | body | **Required**. The `id` of one of the notification's `actions`. For app update notifications, options include `update_now`, `remind`, and `dismiss`. `update_now` closes and updates the apps now. `remind` and `dismiss` close the notification without changing it, and Fleet still shows a reminder 5 minutes before `install_at`. |

##### Example

`POST /api/v1/fleet/device/bbb7cdcc-f1d9-4b39-af9e-daa0f35728e8/notifications/5f3e2a9c-8d41-4b7e-9c0a-1e6f2d3b4a5c/actions`

##### Request body

```json
{
  "action": "update_now"
}
```

##### Default response

`Status: 200`

```json
{
  "uuid": "5f3e2a9c-8d41-4b7e-9c0a-1e6f2d3b4a5c",
  "org_logo_url_light_mode": "https://example.com/logo-light.png",
  "org_logo_url_dark_mode": "https://example.com/logo-dark.png",
  "title": "Save your work",
  "description": "These apps will close and update in **1 hour**.",
  "items": [
    {
      "software_title_id": 121,
      "icon_url": "/api/latest/fleet/device/bbb7cdcc-f1d9-4b39-af9e-daa0f35728e8/software/titles/121/icon",
      "name": "Google Chrome.app",
      "display_name": "Chrome",
      "status": "Updating...",
      "install_status": "pending_install"
    },
    {
      "software_title_id": 143,
      "icon_url": null,
      "name": "Firefox.app",
      "status": "Updated",
      "install_status": "installed"
    }
  ],
  "actions": [
    {
      "id": "dismiss",
      "label": "Hide"
    }
  ],
  "install_at": "2026-11-11T17:00:00Z"
}
```

#### Get device's transparency URL

Returns the URL to open when clicking the "About Fleet" menu item in Fleet Desktop. Note that _Fleet Premium_ is required to configure a custom transparency URL.

`GET /api/v1/fleet/device/{token}/transparency`

##### Parameters

| Name  | Type   | In   | Description                        |
| ----- | ------ | ---- | ---------------------------------- |
| token | string | path | The device's authentication token. |

##### Example

`GET /api/v1/fleet/device/abcdef012456789/transparency`

##### Default response

`Status: 307`

Redirects to the transparency URL.

#### Download device's MDM manual enrollment profile

Returns the device's `/enroll` page URL, with its fleet's enroll secret. The page shows installation instructions and lets the end user download an over-the-air (OTA) enrollment profile. If the fleet requires IdP authentication, the end user signs in before the download option appears. Used by **Turn on MDM** on the **My device** page.

`GET /api/v1/fleet/device/{token}/mdm/apple/manual_enrollment_profile`

##### Parameters

| Name  | Type   | In   | Description                        |
| ----- | ------ | ---- | ---------------------------------- |
| token | string | path | The device's authentication token. |

##### Example

`GET /api/v1/fleet/device/abcdef012456789/mdm/apple/manual_enrollment_profile`

##### Default response

`Status: 200`

```json
{
  "enroll_url": "https://your-fleet-server-url.com/enroll?enroll_secret=ABCzmPbtEECxZhHlFlz9uTWApZmXsCND"
}
```

---

#### Send APNs ping to device

Sends an APNs push notification to the current device, prompting it to check in with the Fleet server and pick up any pending MDM commands or configuration profiles. Used by the **My device** page when the user refetches.

This is intentionally separate from the refetch endpoint so that programmatic refetches don't each trigger an APNs push.

The device must be an Apple host with MDM turned on. The request has no body. If the device is offline, the push notification will be delivered when the device comes back online.

`POST /api/v1/fleet/device/{token}/apns_ping`

##### Parameters

| Name  | Type   | In   | Description                        |
| ----- | ------ | ---- | ---------------------------------- |
| token | string | path | The device's authentication token. |

##### Example

`POST /api/v1/fleet/device/abcdef012456789/apns_ping`

##### Default response

`Status: 204`

---

#### Migrate device to Fleet from another MDM solution

Signals the Fleet server to send a webbook request with the device UUID and serial number to the webhook URL configured for MDM migration. **Requires Fleet Premium license**

`POST /api/v1/fleet/device/{token}/migrate_mdm`

##### Parameters

| Name  | Type   | In   | Description                        |
| ----- | ------ | ---- | ---------------------------------- |
| token | string | path | The device's authentication token. |

##### Example

`POST /api/v1/fleet/device/abcdef012456789/migrate_mdm`

##### Default response

`Status: 204`

---

### Trigger Linux disk encryption escrow

_Available in Fleet Premium_

Signals the Fleet server to queue up the LUKS disk encryption escrow process (LUKS passphrase and slot key). If validation succeeds (disk encryption must be enforced for the fleet, the host's platform must be supported, the host's disk must already be encrypted, and the host's Orbit version must be new enough), this adds a notification flag for Orbit that, triggers escrow from the Orbit side.

`POST /api/v1/fleet/device/{token}/mdm/linux/trigger_escrow`

##### Parameters

| Name  | Type   | In   | Description                        |
| ----- | ------ | ---- | ---------------------------------- |
| token | string | path | The device's authentication token. |

##### Example

`POST /api/v1/fleet/device/abcdef012456789/mdm/linux/trigger_escrow`

##### Default response

`Status: 204`

##### Escrow already in progress

Orbit is already handling an earlier request for this host, so nothing was queued. The end user has a passphrase prompt open, or dismissed the one they were given, rather than having one on the way. The `Retry-After` header carries the number of seconds until a new request is accepted if Orbit reports nothing further.

`Status: 409`

`Retry-After: 287`

```json
{
  "message": "A disk encryption key is already being created for this host.",
  "errors": [
    {
      "name": "base",
      "reason": "A disk encryption key is already being created for this host."
    }
  ]
}
```

---

### Submit a BitLocker PIN

_Available in Fleet Premium_

Submits the end user's BitLocker startup PIN for a Windows host whose fleet requires one. Fleet stores the PIN
encrypted, hands it to the host's fleetd on its next config poll, and deletes its copy at that point.

Poll `GET /api/v1/fleet/device/{token}` for the outcome, reading
`host.mdm.os_settings.disk_encryption.pin_request.status`: `pending`, `delivered`, `set`, or `failed`. When it is
`failed`, `pin_request.error` carries the agent's reason.

`POST /api/v1/fleet/device/{token}/disk_encryption_pin`

##### Parameters

| Name  | Type   | In   | Description                                          |
| ----- | ------ | ---- | ---------------------------------------------------- |
| token | string | path | The device's authentication token.                   |
| pin   | string | body | **Required.** 6 to 20 printable ASCII characters.    |

##### Example

`POST /api/v1/fleet/device/abcdef012456789/disk_encryption_pin`

##### Request body

```json
{
  "pin": "my-pin-1234"
}
```

##### Default response

`Status: 204`

---

### Get the setup experience status for the device

_Available in Fleet Premium_

`POST /api/v1/fleet/device/{token}/setup_experience/status`

> Polling this endpoint advances the setup experience: each poll dispatches the next queued item. On Windows and Linux hosts, this includes deciding whether to skip or install software with associated policies. Such an item stays `pending` or `running` while Fleet waits for the host's policy results. If the host passes all of the software's in-scope policies, the item is skipped: it reports `success` without an install.

##### Parameters

| Name  | Type   | In   | Description                        |
| ----- | ------ | ---- | ---------------------------------- |
| token | string | path | The device's authentication token. |

##### Example

`POST /api/v1/fleet/device/7d940b6e-130a-493b-b58a-2b6e9f9f8bfc/setup_experience/status`

##### Default response

`Status: 200`

```json
{
  "setup_experience_results": {
    "software": [
      {
        "name": "1password-latest.tar.gz",
        "status": "running",
        "software_title_id": 3007
      },
      {
        "name": "slack.deb",
        "status": "pending",
        "software_title_id": 3008,
        "display_name": "My Slack",
        "icon_url": "/api/latest/fleet/device/7d940b6e-130a-493b-b58a-2b6e9f9f8bfc/software/titles/3008/icon"
      }
    ]
  }
}
```

---

### Report an agent error

Notifies the server about an agent error, resulting in two outcomes:

- The error gets saved in Redis and can later be accessed using `fleetctl debug archive`.

> Note: to allow `fleetd` agents to use this endpoint, you need to set a [custom environment variable](./Configuration-for-contributors.md#fleet_enable_post_client_debug_errors). `fleetd` agents will always report vital errors to Fleet.

`POST /api/v1/fleet/device/{token}/debug/errors`

#### Parameters

| Name                  | Type     | Description                                                                                                                               |
|-----------------------|----------|-------------------------------------------------------------------------------------------------------------------------------------------|
| error_source          | string   | Process name that error originated from ex. orbit, fleet-desktop                                                                          |
| error_source_version  | string   | version of error_source                                                                                                                   |
| error_timestamp       | datetime | Time in UTC that error occurred                                                                                                            |
| error_message         | string   | error message                                                                                                                             |
| error_additional_info | obj      | Any additional identifiers to assist debugging                                                                                            |
| vital                 | boolean  | Whether the error is vital and should also be reported to Fleet via usage statistics. Do not put sensitive information into vital errors. |

##### Default response

`Status: 200`

---

## Orbit-authenticated routes

- [Escrow LUKS data](#escrow-luks-data)
- [Get the status of a device in the setup experience](#get-the-status-of-a-device-in-the-setup-experience)
- [Set or update device token](#set-or-update-device-token)
- [Report Entra device token](#report-entra-device-token)
- [Get orbit script](#get-orbit-script)
- [Post orbit script result](#post-orbit-script-result)
- [Put orbit device mapping](#put-orbit-device-mapping)
- [Post orbit software install result](#post-orbit-software-install-result)
- [Download software installer](#download-software-installer)
- [Get orbit software install details](#get-orbit-software-install-details)
- [Post disk encryption key](#post-disk-encryption-key)

---

### Escrow LUKS data

`POST /api/fleet/orbit/luks_data`

##### Parameters

| Name  | Type   | In   | Description                        |
| ----- | ------ | ---- | ---------------------------------- |
| orbit_node_key | string | body | The Orbit node key for authentication. |
| client_error | string | body | An error description if the LUKS key escrow process fails client-side. If provided, passphrase/salt/key slot request parameters are ignored and may be omitted. |
| passphrase | string | body | The LUKS passphrase generated for Fleet (the end user's existing passphrase is not transmitted) |
| key_slot | int | body | The LUKS key slot ID corresponding to the provided passphrase |
| salt | string | body | The salt corresponding to the specified LUKS key slot. Provided to track cases where an end user rotates LUKS credentials (at which point we'll no longer be able to decrypt data with the escrowed passphrase). |
| key_type | string | body | How the escrowed secret unlocks the volume. Options include `passphrase` and `recovery_key`. Default is `passphrase`. Use `recovery_key` to escrow the recovery key from a host with TPM-backed full disk encryption (for example, Ubuntu 26). In that case, send the recovery key in `passphrase` and leave out `salt` and `key_slot`. Only sent to servers advertising the `luks_recovery_key_escrow` capability. |
| status | string | body | Progress on the escrow request instead of a result: `prompting` and `escrowing` keep the request marked as in progress while the end user is at the passphrase prompt and while the key slot is created, so a second **Create key** on the My device page does not queue a duplicate; `canceled` and `timed_out` end it without recording a key or an error. If provided, all other request parameters are ignored. Only sent to servers advertising the `linux_escrow_status` capability. |

##### Example

`POST /api/v1/fleet/orbit/luks_data`

##### Request body

```json
{
  "orbit_node_key":"FbvSsWfTRwXEecUlCBTLmBcjGFAdzqd/",
  "passphrase": "6e657665-7220676f-6e6e6120-67697665-20796f75-207570",
  "salt": "d34db33f",
  "key_slot": 1,
  "client_error": ""
}
```

##### Request body (status report)

```json
{
  "orbit_node_key":"FbvSsWfTRwXEecUlCBTLmBcjGFAdzqd/",
  "status": "prompting"
}
```

##### Default response

`Status: 204`

---

### Get the status of a device in the setup experience

`POST /api/fleet/orbit/setup_experience/status`

> Polling this endpoint advances the setup experience: each poll dispatches the next queued item. On Windows and Linux hosts, this includes deciding whether to skip or install software with associated policies. Such an item stays `pending` or `running` while Fleet waits for the host's policy results. If the host passes all of the software's in-scope policies, the item is skipped: it reports `success` without an install.

##### Parameters

| Name  | Type   | In   | Description                        |
| ----- | ------ | ---- | ---------------------------------- |
| orbit_node_key | string | body | The Orbit node key for authentication. |
| force_release | boolean | body | Force a host release from ADE flow, in case the setup is taking too long. |
| reset_failed_setup_steps | boolean | body | If `true`, a software install failed, and the host's fleet requires all setup experience software, Fleet queues again the setup experience steps that didn't succeed. Steps that succeeded aren't repeated. On macOS, fleetd sends `true` on its first request after it starts. Default is `false`. |


##### Example

`POST /api/v1/fleet/orbit/setup_experience/status`

##### Request body

```json
{
  "orbit_node_key":"FbvSsWfTRwXEecUlCBTLmBcjGFAdzqd/",
  "force_release":false
}
```

##### Default response

`Status: 200`

```json
{
    "setup_experience_results": {
        "script": {
            "name": "setup_script.sh",
            "status": "success",
            "execution_id": "b16fdd31-71cc-4258-ab27-744490809ebd"
        },
        "software": [
            {
                "name": "Zoom Workplace",
                "status": "success",
                "software_title_id": 957
            },
            {
                "name": "Bear: Markdown Notes",
                "status": "success",
                "software_title_id": 287
            },
            {
                "name": "Evernote",
                "status": "success",
                "software_title_id": 1313,
                "display_name": "My Evernote",
                "icon_url": "/api/latest/fleet/software/titles/1313/icon?fleet_id=0"
            }
        ],
        "configuration_profiles": [
            {
                "profile_uuid": "ae6a9efd5-9166-11ef-83af-0242ac12000b",
                "name": "Fleetd configuration",
                "status": "verified"
            },
            {
                "profile_uuid": "ae6aa8108-9166-11ef-83af-0242ac12000b",
                "name": "Fleet root certificate authority (CA)",
                "status": "verified"
            }
        ],
        "org_logo_url": ""
    }
}
```

### Start the setup experience

`POST /api/fleet/orbit/setup_experience/init`

##### Parameters

| Name  | Type   | In   | Description                        |
| ----- | ------ | ---- | ---------------------------------- |
| orbit_node_key | string | body | The Orbit node key for authentication. |

##### Example

`POST /api/fleet/orbit/setup_experience/init`

##### Request body

```json
{
  "orbit_node_key":"TuvSsWf0RwBEecUlNBTLmBcjGFAdzqt/"
}
```

##### Default response

`Status: 200`

Returns `enabled` set to `true` if items (e.g. software) for the setup experience were queued for the host.

On Windows and Linux hosts, if any queued software has associated policies (policies whose **Install software** automation points at it), this endpoint also clears the host's existing results for those policies and requests a host refetch, so the skip-or-install decisions use policy results reported after enrollment.

```json
{
  "result": {
    "enabled": true
  }
}
```

### Set or update device token

`POST /api/fleet/orbit/device_token`

##### Parameters

| Name              | Type   | In   | Description                                 |
| ----------------- | ------ | ---- | ------------------------------------------- |
| orbit_node_key    | string | body | The Orbit node key for authentication.      |
| device_auth_token | string | body | The device auth token to set for this host. |

##### Example

`POST /api/v1/fleet/orbit/device_token`

##### Request body

```json
{
  "orbit_node_key":"FbvSsWfTRwXEecUlCBTLmBcjGFAdzqd/",
  "device_auth_token": "2267a440-4cfb-48af-804b-d52224a05e1b"
}
```

##### Default response

`Status: 200`

### Report Entra device token

Used by fleetd on macOS hosts for [Microsoft Entra conditional access](https://fleetdm.com/guides/entra-conditional-access-integration). When conditional access is on for the host, [Get Orbit config](#get-orbit-config) returns `entra_device_token_request` with a `tenant_id`, `client_id`, and `nonce`. fleetd uses them to get an Entra ID token through the Company Portal single sign-on extension, then sends the token to this endpoint. Fleet verifies the token before it saves the host's Entra device ID.

An Entra device ID can belong to only one host. If another host already has it, Fleet returns `Status: 409`. To move it, delete the other host in Fleet.

`POST /api/fleet/orbit/entra_device_token`

##### Parameters

| Name           | Type   | In   | Description                                                      |
| -------------- | ------ | ---- | ---------------------------------------------------------------- |
| orbit_node_key | string | body | The Orbit node key for authentication.                           |
| id_token       | string | body | The Entra ID token, with the `deviceid` claim and the `nonce` from the Orbit config. |

##### Example

`POST /api/fleet/orbit/entra_device_token`

##### Request body

```json
{
  "orbit_node_key":"FbvSsWfTRwXEecUlCBTLmBcjGFAdzqd/",
  "id_token": "<Entra ID token>"
}
```

##### Default response

`Status: 200`

### Get Orbit config

`POST /api/fleet/orbit/config`

##### Parameters

| Name           | Type   | In   | Description                            |
| -------------- | ------ | ---- | -------------------------------------- |
| orbit_node_key | string | body | The Orbit node key for authentication. |

##### Example

`POST /api/fleet/orbit/config`

##### Request body

```json
{
  "orbit_node_key":"FbvSsWfTRwXEecUlCBTLmBcjGFAdzqd/"
}
```

##### Default response

`Status: 200`

```json
{
  "script_execution_timeout": 3600,
  "command_line_startup_flags": {
    "--verbose": true
  },
  "extensions": {
    "hello_world_linux": {
      "channel": "stable",
      "platform": "linux"
    }
  },
  "notifications": {
    "renew_enrollment_profile": true,
    "rotate_disk_encryption_key": true,
    "needs_mdm_migration": true,
    "needs_programmatic_windows_mdm_enrollment": true,
    "windows_mdm_discovery_endpoint": "/some/path/here",
    "needs_programmatic_windows_mdm_unenrollment": true,
    "pending_script_execution_ids": [
      "a129a440-4cfb-48af-804b-d52224a05e1b"
    ],
    "enforce_bitlocker_encryption": true,
    "pending_software_installer_ids": [
      "2267a440-4cfb-48af-804b-d52224a05e1b"
    ],
    "run_setup_experience": true,
    "run_disk_encryption_escrow": true
  },
  "update_channels": {
    "orbit": "stable",
    "osqueryd": "stable",
    "desktop": "stable"
  }
}
```

### Get script execution result by execution ID

`POST /api/fleet/orbit/scripts/request`

##### Parameters

| Name           | Type   | In   | Description                            |
| -------------- | ------ | ---- | -------------------------------------- |
| orbit_node_key | string | body | The Orbit node key for authentication. |
| execution_id   | string | body | The UUID of the script execution.      |

##### Example

`POST /api/fleet/orbit/scripts/request`

##### Request body

```json
{
  "orbit_node_key":"FbvSsWfTRwXEecUlCBTLmBcjGFAdzqd/",
  "execution_id": "006112E7-7383-4F21-999C-8FA74BB3F573"
}
```

##### Default response

`Status: 200`

```json
{
  "host_id": 12,
  "execution_id": "006112E7-7383-4F21-999C-8FA74BB3F573",
  "script_contents": "echo hello",
  "output": "hello",
  "runtime": 1,
  "exit_code": 0,
  "timeout": 30,
  "script_id": 42,
  "policy_id": 10,
  "message": ""
}
```

### Collect the BitLocker startup PIN

Collects the BitLocker startup PIN an end user submitted from the **My device** page, so the agent can apply it to the
volume.

The response is the only place Fleet ever hands the PIN back out, and it can only be read once: the server deletes its
encrypted copy as it responds and marks the submission `delivered`. A host with no pending submission gets an empty
response.

An uncollected submission expires after 15 minutes, and a collected one the agent never reports on expires after an hour.

`POST /api/fleet/orbit/disk_encryption_pin/details`

##### Parameters

| Name           | Type   | In   | Description                            |
| -------------- | ------ | ---- | -------------------------------------- |
| orbit_node_key | string | body | The Orbit node key for authentication. |

##### Example

`POST /api/fleet/orbit/disk_encryption_pin/details`

##### Request body

```json
{
  "orbit_node_key": "FbvSsWfTRwXEecUlCBTLmBcjGFAdzqd/"
}
```

##### Default response

`Status: 200`

```json
{
  "pin": "my-pin-1234",
  "request_uuid": "006112E7-7383-4F21-999C-8FA74BB3F573"
}
```

### Upload the BitLocker startup PIN result

Reports whether the agent applied the PIN it collected.

`POST /api/fleet/orbit/disk_encryption_pin/result`

##### Parameters

| Name           | Type   | In   | Description                                                                           |
| -------------- | ------ | ---- | ------------------------------------------------------------------------------------- |
| orbit_node_key | string | body | The Orbit node key for authentication.                                                 |
| request_uuid   | string | body | The id returned with the PIN the agent collected.                                      |
| outcome        | string | body | `set` or `failed`.                                                                     |
| client_error   | string | body | The reason the PIN could not be applied. Required when `outcome` is `failed`.          |

##### Example

`POST /api/fleet/orbit/disk_encryption_pin/result`

##### Request body

```json
{
  "orbit_node_key": "FbvSsWfTRwXEecUlCBTLmBcjGFAdzqd/",
  "request_uuid": "006112E7-7383-4F21-999C-8FA74BB3F573",
  "outcome": "failed",
  "client_error": "PIN already set"
}
```

##### Default response

`Status: 204`

### Upload Orbit script result

`POST /api/fleet/orbit/scripts/result`

##### Parameters

| Name           | Type   | In     | Description                                                             |
| -------------- | ------ | ------ | ----------------------------------------------------------------------- |
| orbit_node_key | string | body   | The Orbit node key for authentication.                                  |
| host_id        | number | body   | The ID of the host on which the script ran.                             |
| execution_id   | string | body   | The UUID of the script execution.                                       |
| output         | string | body   | The output of the script.                                               |
| runtime        | string | number | The amount of time the script ran for (in seconds).                     |
| exit_code      | string | number | The exit code of the script.                                            |
| timeout        | string | number | The maximum amount of time this script was allowed to run (in seconds). |

##### Example

`POST /api/fleet/orbit/scripts/result`

##### Request body

```json
{
  "orbit_node_key":"FbvSsWfTRwXEecUlCBTLmBcjGFAdzqd/",
  "host_id": 12,
  "execution_id": "006112E7-7383-4F21-999C-8FA74BB3F573",
  "output": "hello",
  "runtime": 1,
  "exit_code": 0,
  "timeout": 30
}
```

##### Default response

`Status: 200`

### Set Orbit device mapping

`PUT /api/fleet/orbit/device_mapping`

##### Parameters

| Name           | Type   | In   | Description                              |
| -------------- | ------ | ---- | ---------------------------------------- |
| orbit_node_key | string | body | The Orbit node key for authentication.   |
| email          | string | body | The email to use for the device mapping. |

##### Example

`PUT /api/fleet/orbit/device_mapping`

##### Request body

```json
{
  "orbit_node_key":"FbvSsWfTRwXEecUlCBTLmBcjGFAdzqd/",
  "email": "test@example.com"
}
```

##### Default response

`Status: 200`

### Upload Orbit software install result

`POST /api/fleet/orbit/software_install/result`

##### Parameters

| Name                          | Type   | In   | Description                                             |
| ----------------------------- | ------ | ---- | ------------------------------------------------------- |
| orbit_node_key                | string | body | The Orbit node key for authentication.                  |
| host_id                       | number | body | The ID of the host on which the software was installed. |
| install_uuid                  | string | body | The UUID of the installation attempt.                   |
| pre_install_condition_output  | string | body | The output from the pre-install condition query.        |
| install_script_exit_code      | number | body | The exit code from the install script.                  |
| install_script_output         | string | body | The output from the install script.                     |
| post_install_script_exit_code | number | body | The exit code from the post-install script.             |
| post_install_script_output    | string | body | The output from the post-install script.                |
| retries_remaining             | number | body | The number of retries remaining for this installation. When > 0, the server treats this as an intermediate failure. |

##### Example

`POST /api/fleet/orbit/software_install/result`

##### Request body

```json
{
  "orbit_node_key":"FbvSsWfTRwXEecUlCBTLmBcjGFAdzqd/",
  "host_id ": 12,
  "install_uuid ": "4D91F9C3-919B-4D5B-ABFC-528D648F27D1",
  "pre_install_condition_output ": "example",
  "install_script_exit_code ": 0,
  "install_script_output ": "software installed",
  "post_install_script_exit_code ": 1,
  "post_install_script_output ": "error: post-install script failed",
  "retries_remaining": 0
}
```

##### Default response

`Status: 204`

### Download software installer

`POST /api/fleet/orbit/software_install/package`

##### Parameters

| Name           | Type   | In    | Description                                                          |
| -------------- | ------ | ----- | -------------------------------------------------------------------- |
| orbit_node_key | string | body  | The Orbit node key for authentication.                               |
| installer_id   | number | body  | The ID of the software installer to download.                        |
| alt            | string | query | Indicates whether to download the package. Must be set to `"media"`. |

##### Example

`POST /api/fleet/orbit/software_install/package`

##### Request body

```json
{
  "orbit_node_key":"FbvSsWfTRwXEecUlCBTLmBcjGFAdzqd/",
  "installer_id": 15
}
```

##### Default response

`Status: 200`

```http
Status: 200
Content-Type: application/octet-stream
Content-Disposition: attachment
Content-Length: <length>
Body: <blob>
```

### Get orbit software install details

`POST /api/fleet/orbit/software_install/details`

> Note: The `installer_url` in the response will only be populated if AWS S3 and CloudFront URL signing are configured.

##### Parameters

| Name           | Type   | In   | Description                                    |
| -------------- | ------ | ---- | ---------------------------------------------- |
| orbit_node_key | string | body | The Orbit node key for authentication.         |
| orbot_node_key | string | body | Deprecated. Misspelled alias of `orbit_node_key`, kept for fleetd 1.38.0 and older. Fleet uses it only when `orbit_node_key` is empty. |
| install_uuid   | string | body | The UUID of the software installation attempt. |

##### Example

`POST /api/fleet/orbit/software_install/details`

##### Request body

```json
{
  "orbit_node_key":"FbvSsWfTRwXEecUlCBTLmBcjGFAdzqd/",
  "install_uuid": "1652210E-619E-43BA-B3CC-17F4247823F3"
}
```

##### Default response

`Status: 200`

```json
{
  "install_id": "1652210E-619E-43BA-B3CC-17F4247823F3",
  "installer_id": 12,
  "pre_install_condition": "SELECT * FROM osquery_info;",
  "install_script": "sudo run-installer",
  "uninstall_script": "sudo run-uninstaller",
  "post_install_script": "echo done",
  "self_service": true,
  "max_retries": 2,
  "installer_url": {
    "url": "https://d1nsa5964r3p4i.cloudfront.net/software-installers/98330e7e6db3507b444d576dc437a9ac4d82333a88a6bb6ef36a91fe3d85fa92?Expires=1736178766&Signature=HpcpyniNSBkS695mZhkZRjXo6UQ5JtXQ2sk0poLEMDMeF063IjsBj2O56rruzk3lomYFjqoxc3BdnFqEjrEXQSieSALiCufZ2LjTfWffs7f7qnNVZwlkg-upZd5KBfrCHSIyzMYSPhgWFPOpNRVqOc4NFXx8fxRLagK7NBKFAEfCAwo0~KMCSJiof0zWOdY0a8p0NNAbBn0uLqK7vZLwSttVpoK6ytWRaJlnemofWNvLaa~Et3p5wJJRfYGv73AK-pe4FMb8dc9vqGNSZaDAqw2SOdXrLhrpvSMjNmMO3OvTcGS9hVHMtJvBmgqvCMAWmHBK6v5C9BobSh4TCNLIuA__&Key-Pair-Id=K1HFGXOMBB6TFF",
    "filename": "my-installer.pkg"
  }
}
```

### Upload disk encryption key

`POST /api/fleet/orbit/disk_encryption_key`

##### Parameters

| Name           | Type   | In   | Description                               |
| -------------- | ------ | ---- | ----------------------------------------- |
| orbit_node_key | string | body | The Orbit node key for authentication.    |
| encryption_key | string | body | The encryption key bytes.                 |
| client_error   | string | body | The error reported by the client, if any. |

##### Example

`POST /api/fleet/orbit/disk_encryption_key`

##### Request body

```json
{
  "orbit_node_key":"FbvSsWfTRwXEecUlCBTLmBcjGFAdzqd/",
  "encryption_key": "Zm9vYmFyem9vYmFyZG9vYmFybG9vYmFy",
  "client_error": "example error",
}
```

##### Default response

`Status: 204`

---

### Report disk encryption protection outcome

Reports what the agent did about a Windows volume that is encrypted but whose BitLocker protection is off. The agent only calls this endpoint when the server asked it to act, via the `enable_bitlocker_protection` notification in the orbit config.

This endpoint never touches the escrowed recovery key. It records what happened so the host's disk encryption details can tell an admin whether Fleet is still working on the host, what is blocking it, or that a restart is needed.

`POST /api/fleet/orbit/disk_encryption_protection`

##### Parameters

| Name           | Type   | In   | Description                                                                                                                                      |
| -------------- | ------ | ---- | ------------------------------------------------------------------------------------------------------------------------------------------------ |
| orbit_node_key | string | body | The Orbit node key for authentication.                                                                                                           |
| outcome        | string | body | What the agent did. One of `restored`, `deferred`, or `failed`.                                                                                    |
| client_error   | string | body | Why protection was not turned back on. Required for `deferred` and `failed`, ignored for `restored`. |

##### Example

`POST /api/fleet/orbit/disk_encryption_protection`

##### Request body

```json
{
  "orbit_node_key": "FbvSsWfTRwXEecUlCBTLmBcjGFAdzqd/",
  "outcome": "failed",
  "client_error": "BitLocker policy does not allow a TPM-only protector"
}
```

##### Default response

`Status: 204`

---

## Setup

Sets up a new Fleet instance with the given parameters.

`POST /api/v1/setup`

#### Parameters

| Name       | Type   | In   | Description                                                                                                                 |
| ---------- | ------ | ---- | --------------------------------------------------------------------------------------------------------------------------- |
| admin      | object | body | **Required.** Contains the following admin user details: `admin`, `email`, `name`, `password`, and `password_confirmation`. |
| org_info   | object | body | **Required.** Contains the following organizational details: `org_name`.                                                    |
| server_url | string | body | **Required.** The URL of the Fleet instance.                                                                                |


##### Request body

```json
{
	"admin": {
		"admin": true,
		"email": "janedoe@example.com",
		"name": "Jane Doe",
		"password": "password!234",
		"password_confirmation": "password!234"
	},
	"org_info": {
		"org_name": "Fleet Device Management"
	},
	"server_url": "https://localhost:8080"
}
```

##### Default response

`Status: 200`

If the Fleet instance is provided required parameters to complete setup.

```json
{
  "admin": {
    "created_at": "2021-01-07T19:40:04Z",
    "updated_at": "2021-01-07T19:40:04Z",
    "id": 1,
    "name": "Jane Doe",
    "email": "janedoe@example.com",
    "force_password_reset": false,
    "gravatar_url": "",
    "sso_enabled": false,
    "global_role": "admin",
    "api_only": false,
    "fleets": []
  },
  "org_info": {
    "org_name": "Fleet Device Management",
    "org_logo_url_dark_mode": "https://fleetdm.com/logo.png"
  },
  "server_url": "https://localhost:8080",
  "osquery_enroll_secret": null,
  "token": "ur4RWGBeiNmNzer/dnGzgUQ+jxrJe19xuHg/LhLkbhuZMQu35scyBHUHs68+RJxZynxQnuTz4WTHXayAJJaGgg=="
}

```

## Scripts

Supported script file types:
- `.sh` (Shell) for macOS and Linux
- `.py` (Python) for macOS and Linux (must start with a python shebang such as `#!/usr/bin/env python3`)
- `.ps1` (PowerShell) for Windows

### Batch-apply scripts

_Available in Fleet Premium_

`POST /api/v1/fleet/scripts/batch`

#### Parameters

| Name      | Type   | In    | Description                                                                                                                                                           |
| --------- | ------ | ----- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------|
| fleet_id | number | query | The ID of the fleet to add the scripts to. Only one fleet identifier (`fleet_id` or `fleet_name`) can be included in the request, omit this parameter if using `fleet_name`.
| fleet_name | string | query | The name of the fleet to add the scripts to. Only one fleet identifier (`fleet_id` or `fleet_name`) can be included in the request, omit this parameter if using `fleet_id`.
| dry_run   | bool   | query | Validate the provided scripts and return any validation errors, but do not apply the changes.                                                                         |
| scripts   | array  | body  | An array of objects with the scripts payloads. Each item must contain `name` with the script name and `script_contents` with the script contents encoded in base64    |

If both `fleet_id` and `fleet_name` parameters are included, this endpoint will respond with an error.
If no `fleet_name` or `fleet_id` is provided, the scripts will be applied for **all hosts**.

Script contents are uploaded verbatim, without CRLF -> LF conversion.

> Note that this endpoint replaces all the active scripts for the specified fleet (or no fleet). Any existing script that is not included in the list will be removed, and existing scripts with the same name as a new script will be edited. Providing an empty list of scripts will remove existing scripts.

#### Example

`POST /api/v1/fleet/scripts/batch`

##### Default response

`Status: 200`

```json
{
  "scripts": [
    {
      "fleet_id": 3,
      "id": 6690,
      "name": "Ensure shields are up"
    },
    {
      "fleet_id": 3,
      "id": 10412,
      "name": "Ensure flux capacitor is charged"
    }
  ]
}
```

### Run live script

Run a live script and get results back (5 minute timeout). Live scripts only runs on the host if it has no other scripts running.

`POST /api/v1/fleet/scripts/run/sync`

#### Parameters

| Name            | Type    | In   | Description                                                                                    |
| ----            | ------- | ---- | --------------------------------------------                                                   |
| host_id         | integer | body | **Required**. The ID of the host to run the script on.                                                |
| script_id       | integer | body | The ID of the existing saved script to run. Only one of either `script_id`, `script_contents`, or `script_name` can be included. |
| script_contents | string  | body | The contents of the script to run. Only one of either `script_id`, `script_contents`, or `script_name` can be included. |
| script_name       | integer | body | The name of the existing saved script to run. If specified, requires `fleet_id`. Only one of either `script_id`, `script_contents`, or `script_name` can be included.   |
| fleet_id       | integer | body | The ID of the fleet of the saved script to run. If specified, requires `script_name`. Only one of either `script_id`, `script_contents`, or `script_name` can be included in the request.  |

> Note that if any combination of `script_id`, `script_contents`, and `script_name` are included in the request, this endpoint will respond with an error.

#### Example

`POST /api/v1/fleet/scripts/run/sync`

##### Default response

`Status: 200`

```json
{
  "host_id": 1227,
  "execution_id": "e797d6c6-3aae-11ee-be56-0242ac120002",
  "script_contents": "echo 'hello'",
  "output": "hello",
  "message": "",
  "runtime": 1,
  "host_timeout": false,
  "exit_code": 0
}
```
## Software

### Update software title name

`PATCH /api/v1/fleet/software/titles/:software_title_id/name`

Only available for software titles that have a non-empty bundle ID, as titles without a bundle
ID will be added back as new rows on the next software ingest with the same name. Endpoint authorization limited
to global admins as this changes the software title's name across all fleets.

> **Experimental endpoint**. This endpoint is not guaranteed to continue to exist on future minor releases of Fleet.

#### Parameters

| Name              | Type    | In   | Description                                        |
|-------------------|---------|------|----------------------------------------------------|
| software_title_id | integer | path | **Required**. The ID of the software title to modify. |
| name              | string  | body | **Required**. The new name of the title.           |

#### Example

`PATCH /api/v1/fleet/software/titles/1/name`

```json
{
  "name": "2 Chrome 2 Furious.app"
}
```

##### Default response

`Status: 205`

### Batch-apply software

_Available in Fleet Premium._

`POST /api/v1/fleet/software/batch`

This endpoint is asynchronous, meaning it will start a background process to download and apply the software and return a `request_uuid` in the JSON response that can be used to query the status of the batch-apply (using the `GET /api/v1/fleet/software/batch/:request_uuid` endpoint defined below).

#### Parameters

| Name                                  | Type     | In    | Description                                                                                                                                                                                                                 |
|---------------------------------------|----------|-------|-----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------|
| fleet_name                             | string   | query | The name of the fleet to add the software package to. Omitting these parameters will add software to 'Unassigned'.                                                                                                         |
| dry_run                               | bool     | query | If `true`, will validate the provided software packages and return any validation errors, but will not apply the changes.                                                                                                   |
| software                              | object   | body  | The fleet's software that will be available for install.                                                                                                                                                                    |
| software.packages                     | array    | body  | An array of objects with values below.                                                                                                                                                                                      |
| software.packages.slug                | string   | body  | The slug for a Fleet-maintained app                                                                                                                                                                                         |
| software.packages.hash_sha256         | string   | body  | SHA256 hash of the package. If provided, must be 64 lower-case hex characters. One or both of sha256 or url must be provided.                                                                                               |
| software.packages.url                 | string   | body  | URL to the software package (PKG, MSI, EXE or DEB). If sha256 is also provided and the installer isn't already uploaded with the same hash for that URL, call will fail if the downloaded installer doesn't match the hash. |
| software.packages.categories          | string[] | body  | An array of categories, as they are displayed in the UI, to assign to the package.                                                                                                                                          |
| software.packages.install_script      | string   | body  | Command that Fleet runs to install software.                                                                                                                                                                                |
| software.packages.pre_install_query   | string   | body  | Condition query that determines if the install will proceed.                                                                                                                                                                |
| software.packages.post_install_script | string   | body  | Script that runs after software install.                                                                                                                                                                                    |
| software.packages.uninstall_script    | string   | body  | Command that Fleet runs to uninstall software.                                                                                                                                                                              |
| software.packages.self_service        | boolean  | body  | Specifies whether end users can install self-service.                                                                                                                                                                |
| software.packages.install_during_setup | boolean  | body  | Specifies whether the package is included in Setup experience.                                                                                                                                                                |
| software.packages.labels_include_any  | array    | body  | Target hosts that have any label in the array. Only one of `labels_include_any` or `labels_exclude_any` can be included. If neither are included, all hosts are targeted.                                                   |
| software.packages.labels_exclude_any  | array    | body  | Target hosts that don't have any labels in the array. Only one of `labels_include_any` or `labels_exclude_any` can be included. If neither are included, all hosts are targeted.                                            |

`hash_sha256` can be provided alongside or as a replacement for `url`. If provided alongside `url`, adding software only succeeds if the software downloaded matches the specified hash. If provided without a URL, software with that hash must exist (either on that fleet or globally, depending on what level of access the API client is authorized at) prior to the GitOps run, whether from a previous GitOps run or an upload at the [Add package](https://fleetdm.com/docs/rest-api/rest-api#add-package) endpoint, at which point Fleet will ensure the software package exists on the selected fleet with the specified configuration without needing to retrieve it again.

#### Example

`POST /api/v1/fleet/software/batch`

##### Default response

`Status: 202`
```json
{
  "request_uuid": "ec23c7b6-c336-4109-b89d-6afd859659b4",
}
```

### Get status of software batch-apply request

_Available in Fleet Premium._

`GET /api/v1/fleet/software/batch/:request_uuid`

This endpoint allows querying the status of a batch-apply software request (`POST /api/v1/fleet/software/batch`).
Returns `"status"` field that can be one of `"processing"`, `"completed"` or `"failed"`.
If `"status"` is `"completed"` then the `"packages"` field contains the applied packages.
If `"status"` is `"processing"` then the operation is ongoing and the request should be retried.
If `"status"` is `"failed"` then the `"message"` field contains the error message.

#### Parameters

| Name         | Type   | In    | Description                                                                                                                                                           |
| ------------ | ------ | ----- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------|
| request_uuid | string | query | The request_uuid returned by the `POST /api/v1/fleet/software/batch` endpoint. |
| fleet_name    | string | query | The name of the fleet to add the software package to. Omitting these parameters will add software to 'Unassigned'. |
| dry_run      | bool   | query | If `true`, will validate the provided software packages and return any validation errors, but will not apply the changes.                                                                         |

##### Default responses

`Status: 200`
```json
{
  "status": "processing",
  "message": "",
  "packages": null
}
```

`Status: 200`
```json
{
  "status": "completed",
  "message": "",
  "packages": [
    {
      "fleet_id": 1,
      "title_id": 2751,
      "url": "https://ftp.mozilla.org/pub/firefox/releases/129.0.2/win64/en-US/Firefox%20Setup%20129.0.2.msi",
      "hash_sha256": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
      "icon_hash_sha256": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
      "icon_filename": "firefox-custom-icon.png"
    },
    {
      "fleet_id": 1,
      "title_id": 3496,
      "url": "https://work-desktop-assets.8x8.com/prod-publish/ga/work-arm64-dmg-v8.29.1-3.dmg",
      "hash_sha256": "c6aa78d0911a0cb504a21bcf8421de703cc7dd07b7388903cf29227ca5955737",
      "fleet_maintained_app_id": 150,
      "fleet_maintained_app_slug": "8x8-work/darwin",
      "icon_hash_sha256": "dad98c7c1b9a5654a45972f2cd7e5c3e536fe5312b0e615291ceb35234eaaa7f",
      "icon_filename": "custom-icon.png"
    }
  ]
}
```

`Status: 200`
```json
{
  "status": "failed",
  "message": "validation failed: software.url Couldn't edit software. URL (\"https://foobar.does.not.exist.com\") returned \"Not Found\". Please make sure that URLs are reachable from your Fleet server.",
  "packages": null
}
```

### Batch-apply App Store apps

_Available in Fleet Premium._

`POST /api/latest/fleet/software/app_store_apps/batch`

#### Parameters

| Name      | Type   | In    | Description                                                                                                                                                           |
| --------- | ------ | ----- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------|
| fleet_name | string | query | The name of the fleet to add the software package to. Omitting this parameter will add software to "Unassigned". |
| dry_run   | bool   | query | If `true`, will validate the provided VPP apps and return any validation errors, but will not apply the changes.                                                                         |
| app_store_apps | list   | body  | An array of objects. Each object contains `app_store_id` and `self_service`. |
| app_store_apps | list   | body  | An array of objects with . Each object contains `app_store_id` and `self_service`. |
| app_store_apps.categories | string[] | body | An array of categories, as they are displayed in the UI, to assign to the app. |
| app_store_apps.app_store_id | string   | body  | ID of the App Store app. |
| app_store_apps.self_service | boolean   | body  | Whether the VPP app is available for install via the My device UI on macOS hosts. |
| app_store_apps.location | string   | body  | The name of the organization unit in Apple Business for the VPP token that the Apple App Store app is added from. The VPP token must be assigned to the fleet. If not specified, apps that are already added to the fleet keep their current VPP token, and new apps are added from the fleet's first-added VPP token. If specified and different from the current VPP token of an app that's already added, the request fails. |
| app_store_apps.install_during_setup | boolean  | body  | Specifies whether the VPP app is included in Setup experience.                                                                                                                                                                |
| app_store_apps.labels_include_any | array   | body  | App will only be available for install on hosts that **have any** of these labels. Only one of either `labels_include_any` or `labels_exclude_any` can be included in the request. |
| app_store_apps.labels_exclude_any | array   | body  | App will only be available for install on hosts that **don't have any** of these labels. Only one of either `labels_include_any` or `labels_exclude_any` can be included in the request. |
| app_store_apps.auto_update_enabled | boolean | body | **Optional**. Whether automatic updates are enabled for this iOS/iPadOS VPP app. |
| app_store_apps.auto_update_window_start | string | body | **Optional**. The start time (in HH:MM format, local time) of the window during which automatic updates can occur. Required if `auto_update_enabled` is `true`. |
| app_store_apps.auto_update_window_end | string | body | **Optional**. The end time (in HH:MM format, local time) of the window during which automatic updates can occur. Required if `auto_update_enabled` is `true`. |

#### Example

`POST /api/latest/fleet/software/app_store_apps/batch?fleet_name=Foobar`

```json
{
  "app_store_apps": [
    {
      "app_store_id": "597799333",
      "categories": ["Browsers"],
      "self_service": false,
      "install_during_setup": false,
      "labels_include_any": [
        "Engineering",
        "Customer Support"
      ]
    },
    {
      "app_store_id": "497799835",
      "self_service": true,
      "auto_update_enabled": true,
      "auto_update_window_start": "01:00",
      "auto_update_window_end": "05:00"
    }
  ]
}
```

##### Default response

`Status: 200`

```json
{
  "app_store_apps": [
    {
      "fleet_id": 1,
      "title_id": 123,
      "app_store_id": "597799333",
      "platform": "darwin",
      "icon_hash_sha256": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
      "icon_filename": "browser-custom-icon.png"
    },
    {
      "fleet_id": 1,
      "title_id": 124,
      "app_store_id": "597799333",
      "platform": "ios",
      "icon_hash_sha256": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
      "icon_filename": "browser-custom-icon.png"
    },
    {
      "fleet_id": 1,
      "title_id": 125,
      "app_store_id": "597799333",
      "platform": "ipados",
      "icon_hash_sha256": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
      "icon_filename": "browser-custom-icon.png"
    }
  ]
}
```

### Get token to download package

_Available in Fleet Premium._

`POST /api/v1/fleet/software/titles/:software_title_id/package/token?alt=media`

The returned token is a one-time use token that expires after 10 minutes.

#### Parameters

| Name              | Type    | In    | Description                                                      |
|-------------------|---------|-------|------------------------------------------------------------------|
| software_title_id | integer | path  | **Required**. The ID of the software title for software package. |
| fleet_id           | integer | query | **Required**. The fleet ID containing the software package.      |
| alt               | integer | query | **Required**. Must be specified and set to "media".              |

#### Example

`POST /api/v1/fleet/software/titles/123/package/token?alt=media&fleet_id=2`

##### Default response

`Status: 200`

```json
{
  "token": "e905e33e-07fe-4f82-889c-4848ed7eecb7"
}
```

### Download package using a token

_Available in Fleet Premium._

`GET /api/v1/fleet/software/titles/:software_title_id/package/token/:token?alt=media`

#### Parameters

| Name              | Type    | In   | Description                                                              |
|-------------------|---------|------|--------------------------------------------------------------------------|
| software_title_id | integer | path | **Required**. The ID of the software title to download software package. |
| token             | string  | path | **Required**. The token to download the software package.                |

#### Example

`GET /api/v1/fleet/software/titles/123/package/token/e905e33e-07fe-4f82-889c-4848ed7eecb7`

##### Default response

`Status: 200`

```http
Status: 200
Content-Type: application/octet-stream
Content-Disposition: attachment
Content-Length: <length>
Body: <blob>
```

### Download in-house app manifest using a token

_Available in Fleet Premium._

`GET /api/v1/fleet/software/titles/:software_title_id/in_house_app/manifest/:token`

iOS and iPadOS hosts call this endpoint to install an in-house app (`.ipa`). When Fleet queues an in-house app install, it creates a token for that host and app, and includes this endpoint's URL as the `ManifestURL` in the `InstallApplication` MDM command. The token expires after 6 hours. The URL uses Fleet's Apple MDM URL (`apple_server_url` if set).

The response is the app's manifest (plist). The manifest points the host to [Download in-house app using a token](#download-in-house-app-using-a-token), or to a signed URL that expires after 5 minutes if signed URLs for software installers are configured.

This endpoint doesn't require authentication. If the token is invalid, expired, or belongs to a different software title, Fleet returns a `403` error.

#### Parameters

| Name              | Type    | In   | Description                                          |
|-------------------|---------|------|------------------------------------------------------|
| software_title_id | integer | path | **Required**. The ID of the in-house app's software title. |
| token             | string  | path | **Required**. The install token Fleet created for the host. |

#### Example

`GET /api/v1/fleet/software/titles/123/in_house_app/manifest/e905e33e-07fe-4f82-889c-4848ed7eecb7`

##### Default response

`Status: 200`

```http
Status: 200
Content-Type: application/x-apple-aspen-config; charset=utf-8
Content-Disposition: attachment; filename="in-house-app-manifest.plist"
Content-Length: <length>
Body: <manifest plist>
```

### Download in-house app using a token

_Available in Fleet Premium._

`GET /api/v1/fleet/software/titles/:software_title_id/in_house_app/:token`

iOS and iPadOS hosts call this endpoint to download the in-house app (`.ipa`) named in the manifest from [Download in-house app manifest using a token](#download-in-house-app-manifest-using-a-token). It uses the same token.

This endpoint doesn't require authentication. If the token is invalid, expired, or belongs to a different software title, Fleet returns a `403` error.

#### Parameters

| Name              | Type    | In   | Description                                          |
|-------------------|---------|------|------------------------------------------------------|
| software_title_id | integer | path | **Required**. The ID of the in-house app's software title. |
| token             | string  | path | **Required**. The install token Fleet created for the host. |

#### Example

`GET /api/v1/fleet/software/titles/123/in_house_app/e905e33e-07fe-4f82-889c-4848ed7eecb7`

##### Default response

`Status: 200`

```http
Status: 200
Content-Type: application/octet-stream
Content-Disposition: attachment;filename="installer.ipa"
Content-Length: <length>
Body: <blob>
```

---

## Certificates

### Apply certificate templates

_Available in Fleet Premium_

`POST /api/latest/fleet/spec/certificates`

#### Parameters

| Name      | Type   | In    | Description                                                                                                                                                           |
| --------- | ------ | ----- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------|
| specs     | array  | body  | **Required**. An array of objects with the certificate templates. Each item must contain `name` with the certificate template name, a `fleet` with a fleet name (`"Unassigned"` for hosts in no fleet),  `certificate_authority_id` with the certificate authority id, and `subject_name` with the certificate's subject name.   |

> Any existing certificate template that is not included in the list will be removed, and existing templates with the same name as the new template will be edited. Providing an empty list of certificate templates will remove existing scripts.

#### Example

`POST /api/latest/fleet/spec/certificates`

##### Request body

```json
{
  "specs": [
    {
      "name": "WIFI_CERTIFICATE",
      "fleet": "workstations",
      "certificate_authority_id": 1,
      "subject_name": "/CN=$FLEET_VAR_HOST_END_USER_IDP_USERNAME/OU=$FLEET_VAR_HOST_UUID/ST=$FLEET_VAR_HOST_HARDWARE_SERIAL"
    },
    {
      "name": "WIFI_CERTIFICATE_TEST",
      "fleet": "workstations-canary",
      "certificate_authority_id": 1,
      "subject_name": "/CN=$FLEET_VAR_HOST_END_USER_IDP_USERNAME/OU=$FLEET_VAR_HOST_UUID/ST=$FLEET_VAR_HOST_HARDWARE_SERIAL"
    }
  ]
}
```

##### Default response

`Status: 200`

### Delete certificate templates

`DELETE /api/latest/fleet/spec/certificates`

#### Parameters

| Name      | Type    | In    | Description                                                                            |
|-----------|---------|-------|----------------------------------------------------------------------------------------|
| ids       | array   | body  | **Required**. An array of certificate template ids to be deleted                       |
| fleet_id  | integer | body  | **Required**. The ID of the fleet that the certificate templates you want to delete belong to |

#### Example

`DELETE /api/latest/fleet/spec/certificates`
```json
{
  "ids": [1, 2, 3, 4],
  "fleet_id": 1
}
```

##### Default response

`Status: 200`

## Users

### Update user-specific UI settings

`PATCH /api/v1/fleet/users/:id`

#### Parameters

| Name      | Type   | In    | Description                                                                                                                                                           |
| --------- | ------ | ----- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------|
| settings  | object   | body  | The updated user settings. |

#### Example

`PATCH /api/v1/fleet/users/1`
```json
{
  "hidden_host_columns": ["hostname"]
}
```

##### Default response
* Note that user settings are *not* included in this response. See below `GET`s for how to get user settings.
`Status: 200`
```json
{
    "user": {
        "created_at": "2025-01-08T01:04:23Z",
        "updated_at": "2025-01-09T00:08:19Z",
        "id": 1,
        "name": "Sum Bahdee",
        "email": "sum@org.com",
        "force_password_reset": false,
        "gravatar_url": "",
        "sso_enabled": false,
        "mfa_enabled": false,
        "global_role": "admin",
        "api_only": false,
        "fleets": []
    }
}
```

### Include settings when getting a user

`GET /api/v1/fleet/users/:id?include_ui_settings=true`

Use of `include_ui_settings=true` is considered the contributor API functionality – without that
param, this endpoint is considered a documented REST API endpoint

#### Parameters

| Name                | Type   | In    | Description                                                                                       |
| ------------------- | ------ | ----- | --------------------------------------------------------------------------------------------------|
| include_ui_settings | bool   | query | If `true`, will include the user's settings in the response. For now, this is a single ui setting.

#### Example

`GET /api/v1/fleet/users/2/?include_ui_settings=true`

##### Default response

`Status: 200`
```json
{
  "user": {...},
  "available_fleets": {...}
  "settings": {"hidden_host_columns": ["hostname"]},
}
```

### Include settings when getting current user

`GET /api/v1/fleet/me/?include_ui_settings=true`

Use of `include_ui_settings=true` is considered the contributor API functionality – without that
param, this endpoint is considered a documented REST API endpoint

#### Parameters

| Name                | Type   | In    | Description                                                                                       |
| ------------------- | ------ | ----- | --------------------------------------------------------------------------------------------------|
| include_ui_settings | bool   | query | If `true`, will include the user's settings in the response. For now, this is a single ui setting.

#### Example

`GET /api/v1/fleet/me?include_ui_settings=true`

##### Default response

`Status: 200`
```json
{
  "user": {...},
  "available_fleets": {...}
  "settings": {"hidden_host_columns": ["hostname"]},
}
```

### Confirm email change

Confirms a pending email address change and updates the user's email. When a user's email is changed with [Update user](https://fleetdm.com/docs/rest-api/rest-api#update-user), Fleet emails a confirmation link to the new address. The Fleet UI calls this endpoint when the user opens that link.

The token only works for the user whose email is changing, so the request must be authenticated as that user.

`GET /api/v1/fleet/email/change/:token`

#### Parameters

| Name  | Type   | In   | Description |
| ----- | ------ | ---- | ----------- |
| token | string | path | **Required.** The token from the confirmation link. |

#### Example

`GET /api/v1/fleet/email/change/aGVsbG8td29ybGQtdG9rZW4=`

##### Default response

`Status: 200`

```json
{
  "new_email": "janedoe@example.com"
}
```

If the token doesn't match a pending email change for the authenticated user, Fleet returns `404`.

---

## Organization logo

### Get organization logo

Returns the custom logo uploaded with [Update organization logo](https://fleetdm.com/docs/rest-api/rest-api#update-organization-logo) as raw image bytes. The Fleet UI and `fleetctl` use this endpoint.

This endpoint doesn't require authentication. It's rate limited to 60 requests per minute.

`GET /api/v1/fleet/logo`

#### Parameters

| Name | Type   | In    | Description |
| ---- | ------ | ----- | ----------- |
| mode | string | query | **Required.** Which logo to return. Either `"light"` for the logo displayed in light mode or `"dark"` for the logo displayed in dark mode. |

#### Example

`GET /api/v1/fleet/logo?mode=light`

##### Default response

`Status: 200`

The response body is the image file. The `Content-Type` header is `image/png`, `image/jpeg`, `image/webp`, or `image/svg+xml`, depending on the uploaded file.

If no logo was uploaded for that mode, Fleet returns `404`.

---

## Calendar webhook

### Receive Google Calendar event notification

_Available in Fleet Premium_

Google Calendar calls this endpoint when a calendar event that Fleet created for a host's end user changes. Fleet then re-checks the event and updates it if needed. Fleet registers the webhook URL with Google when it creates the event.

Google doesn't send a Fleet API token. Instead, Fleet authenticates the request by comparing the `X-Goog-Channel-Id` header to the channel ID it saved for the event. Notifications with `X-Goog-Resource-State: sync` are ignored.

`POST /api/v1/fleet/calendar/webhook/:event_uuid`

#### Parameters

| Name                  | Type   | In     | Description |
| --------------------- | ------ | ------ | ----------- |
| event_uuid            | string | path   | **Required.** The UUID of the calendar event in Fleet. |
| X-Goog-Channel-Id     | string | header | **Required.** The ID of the Google Calendar notification channel. |
| X-Goog-Resource-State | string | header | The type of notification, set by Google. |

#### Example

`POST /api/v1/fleet/calendar/webhook/a7d2b3c4-1e5f-4a6b-9c8d-0e1f2a3b4c5d`

##### Default response

`Status: 200`

If the Google Calendar integration isn't configured, or Fleet doesn't find the event, Fleet ignores the notification and returns `200`. If the channel ID doesn't match, Fleet returns `403`.

---

## Conditional access

### Initiate Microsoft Entra conditional access

_Available in Fleet Premium_

Kick off authentication with Microsoft Entra to configure conditional access.

`POST /api/v1/fleet/conditional-access/microsoft`

#### Parameters

| Name       | Type   | In   | Description                                                                                                                 |
| ---------- | ------ | ---- | --------------------------------------------------------------------------------------------------------------------------- |
| microsoft_tenant_id      | string | body | **Required.** The Microsoft Entra tenant ID, in GUID format. |

#### Example

`POST /api/v1/fleet/conditional-access/microsoft`

##### Request body

```json
{
  "microsoft_tenant_id": "<TENANT ID>"
}
```

##### Default response

`Status: 200`

```json
{
  "microsoft_authentication_url": "https://login.microsoftonline.com/<TENANT ID>/adminconsent?client_id=<CLIENT ID>"
}

```


### Confirm Microsoft Entra conditional access configuration

_Available in Fleet Premium_

Confirm whether admin consent has been granted in Microsoft Entra.

`POST /api/v1/fleet/conditional-access/microsoft/confirm`

#### Parameters

None.

#### Example

`POST /api/v1/fleet/conditional-access/microsoft/confirm`

##### Default response

`Status: 200`

```json
{
  "configuration_completed": false,
  "setup_error": ""
}
```

In the response above:

- `setup_error` is the error Microsoft reported if setup isn't complete, or an empty string otherwise.

### Get device's Google conditional access status

Used by the **Self-service** web clip on iOS and iPadOS hosts. The web clip calls it only when [Get host by Fleet Desktop token](https://fleetdm.com/docs/rest-api/rest-api#get-host-by-fleet-desktop-token) returns `google_conditional_access_sign_in_required: true`, and then sends the end user to `sign_in_url`.

Each call that returns a `sign_in_url` creates a new single-use token, valid for 15 minutes, and counts as a sign-in attempt. After 3 attempts in 24 hours with no completed sign-in, the response has no `sign_in_url`.

`POST /api/v1/fleet/device/{token}/conditional_access/google`

#### Parameters

| Name  | Type   | In   | Description                        |
| ----- | ------ | ---- | ---------------------------------- |
| token | string | path | The device's authentication token. |

##### Default response

`Status: 200`

```json
{
  "sign_in_url": "https://fleetdm.com/api/v1/google-conditional-access/sign-in?..."
}
```

`sign_in_url` is omitted when the host is registered or isn't a company-owned iOS or iPadOS host, when Google isn't connected, or when the host has used up its sign-in attempts.

### Register device with Google conditional access

**Note:** This endpoint is called by fleetdm.com after an end user signs in to Google on an iOS or iPadOS host. It's authenticated with the per-server secret that fleetdm.com returned when Google was connected, sent as a bearer token.

Stores the host's Google device users and marks them as managed in Google.

`POST /api/v1/fleet/google_conditional_access/register`

#### Parameters

| Name     | Type   | In   | Description                                                                 |
| -------- | ------ | ---- | --------------------------------------------------------------------------- |
| token    | string | body | **Required.** The single-use token from the host's `sign_in_url`. |
| names    | array  | body | The resource names of the Google device users that Google's lookup returned (`devices/{device}/deviceUsers/{deviceUser}`). Empty when Google doesn't know the device. |
| customer | string | body | The Google customer the lookup ran in. |
| email    | string | body | The Google account that signed in. |

##### Request body

```json
{
  "token": "<single-use token>",
  "names": ["devices/c3d1a9e2-7b4f-4e8a-9f1d-2a6b8c0e4f12/deviceUsers/7f2b9c1e-3a4d-4e5f-8a6b-1c2d3e4f5a6b"],
  "customer": "customers/C01234abc",
  "email": "anna@example.com"
}
```

##### Default response

`Status: 200`

```json
{
  "result": "done"
}
```

`result` tells fleetdm.com which page to show the end user:

- `done`: the host is registered.
- `not_found`: `names` is empty. The end user hasn't signed in to Gmail on the device, or Gmail doesn't have the managed configuration.
- `not_allowed`: the token is unknown, used, or expired, the host isn't company-owned, the account is from another Google Workspace, or a device user is registered to another host.
- `error`: Fleet couldn't register the host. The reason is in the server logs.

A wrong or missing secret returns `Status: 401`.

To develop against these endpoints without fleetdm.com or a Google Workspace, use the [mock server](https://github.com/fleetdm/fleet/tree/main/cmd/google-conditional-access-mock).

### Get Okta conditional access SAML IdP metadata

**Note:** This endpoint is unauthenticated and used by Okta to discover Fleet's SAML IdP configuration.

Returns SAML IdP metadata XML for Okta conditional access. This metadata is consumed by Okta to configure Fleet as a SAML identity provider.

`GET /api/fleet/conditional_access/idp/metadata`

#### Parameters

None.

#### Example

`GET /api/fleet/conditional_access/idp/metadata`

##### Default response

`Status: 200`

Returns SAML IdP metadata XML with `Content-Type: application/xml`.

### Okta conditional access SAML SSO

**Note:** This endpoint requires mTLS authentication at the load balancer level. The regular Fleet load balancer should redirect requests to this endpoint to an mTLS-enabled load balancer that validates client certificates.

Handles SAML authentication requests from Okta for conditional access. This endpoint validates the device's client certificate (via the `X-Client-Cert-Serial` header set by the mTLS load balancer), checks device health policies, and returns a SAML response.

`POST /api/fleet/conditional_access/idp/sso`

#### Parameters

| Name                 | Type   | In     | Description                                                             |
|----------------------|--------|--------|-------------------------------------------------------------------------|
| X-Client-Cert-Serial | string | header | **Required.** The serial number of the client certificate (hex format). |
| SAMLRequest          | string | body   | The SAML authentication request from Okta (URL-encoded).                |

#### Example

`POST /api/fleet/conditional_access/idp/sso`

##### Request header

```http
X-Client-Cert-Serial: 1A
```

##### Default response

`Status: 200`

Returns a SAML response (HTML form auto-submit) or redirects to an error page if authentication fails.

### Okta conditional access SCEP enrollment

**Note:** This endpoint implements the SCEP protocol for automatic certificate enrollment. The challenge password is a one-time challenge that Fleet created for the host named in the CSR's device URI (`urn:device:apple:uuid:` or `urn:device:fleet:uuid:`). A global enroll secret is also accepted, for profiles written before one-time challenges, unless one-time enroll secrets are on for the host's platform. The certificate's only SAN is that device URI. The endpoint is also served at `/api/fleet/conditional_access/scep/pkiclient.exe`, which the Windows SCEP client uses.

Handles Simple Certificate Enrollment Protocol (SCEP) requests for Okta conditional access. Devices use this endpoint to automatically enroll and obtain client certificates.

`GET /api/fleet/conditional_access/scep?operation={operation}`
`POST /api/fleet/conditional_access/scep?operation={operation}`

#### Parameters

| Name      | Type   | In    | Description                                                                    |
|-----------|--------|-------|--------------------------------------------------------------------------------|
| operation | string | query | **Required.** The SCEP operation: `GetCACaps`, `GetCACert`, or `PKIOperation`. |

#### Example

Get CA capabilities:

`GET /api/fleet/conditional_access/scep?operation=GetCACaps`

Get CA certificate:

`GET /api/fleet/conditional_access/scep?operation=GetCACert`

Submit certificate signing request:

`POST /api/fleet/conditional_access/scep?operation=PKIOperation`

##### Default response

`Status: 200`

Response format varies by operation according to the SCEP protocol specification.

## Android fleetdm.com proxy

The following endpoints are exposed on fleetdm.com to proxy Google Android Management API. For what customers need to allowlist, see [Android MDM](https://fleetdm.com/docs/deploy/reference-architectures#android-mdm).

### Create Android signup URL

`POST https://fleetdm.com/api/android/v1/signupUrls`

This endpoint is a proxy for the Google Android Management API to create a signup URL for Android Enterprise. The `Origin` header with the Fleet server URL is required.

See the [Google documentation for signupUrls.create](https://developers.google.com/android/management/reference/rest/v1/signupUrls/create) for more details.

#### Parameters

Refer to the Google Android Management API documentation for the request parameters.

#### Example

`POST https://fleetdm.com/api/android/v1/signupUrls?alt=json&callbackUrl=https%3A%2F%2Fexample.com%2Fapi%2Fv1%2Ffleet%2Fandroid_enterprise%2Fconnect%2FLBe-7b1loXPyj-FAIa7dWQEAML4_oaW9d1glwMkaY_Q%3D&prettyPrint=false`

##### Default response

`Status: 200`
```json
{
  "url": "https://enterprise.google.com/signup/android/email?origin=android&thirdPartyToken=B194BDC81C6B0DCDB",
  "name": "signupUrls/C42b24423ab5589b"
}
```

### Create Android enterprise

`POST https://fleetdm.com/api/android/v1/enterprises`

This endpoint is a proxy for the Google Android Management API to create an Android enterprise. In addition, it creates the PubSub topic and subscription for the enterprise.
The `Origin` header with the Fleet server URL is required.

See the [Google documentation for enterprises.create](https://developers.google.com/android/management/reference/rest/v1/enterprises/create) for more details.

#### Parameters

| Name            | Type   | In   | Description                                                                    |
|-----------------|--------|------|--------------------------------------------------------------------------------|
| enterpriseToken | string | body | **Required.** The enterprise token from signup.                                |
| signupUrlName   | string | body | **Required.** The signup URL.                                                  |
| pubsubPushUrl   | string | body | **Required.** The URL that will receive pubsub push notifications from Google. |
| fleetLicenseKey | string | body | The Fleet license key.                                                         |
| enterprise      | json   | body | **Required.** The enterprise to create.                                        |

Unlike other proxy endpoints, this endpoint requires additional parameters in the body. Refer to the Google Android Management API documentation for the enterprise-specific parameters.

#### Example

`POST https://fleetdm.com/api/android/v1/enterprises`

```json
{
  "fleetLicenseKey": "",
  "pubsubPushUrl": "https://example.com/api/v1/fleet/android_enterprise/pubsub?token=NjoLUtP7WWP6-UUr-7wlO1AaHbOpvPlodyaItT5SdDVy9vwF2DvwgOao8UcqHAlpefYeZ7MutERDAuBN0Hpr1w==",
  "enterpriseToken": "EAEFb-jU8o9IssnEGGaXb1krM_qjWdYI1rieiWreqNd7nxaSM0R-YimMOriTFI5yJm2qk2sixijmdkCyDz6A6XdQxNHLdYraNk5dvzPb9H4o3bQEtRontGeI",
  "signupUrlName": "signupUrls/Cd777504276d345a8",
  "Enterprise": {
    "enabledNotificationTypes": [
      "ENROLLMENT",
      "STATUS_REPORT",
      "COMMAND",
      "USAGE_LOGS"
    ]
  }
}
```

##### Default response

`Status: 200`
```json
{
  "name": "enterprises/LC0487pz4e",
  "fleetServerSecret": "9b37a4e5efa314b76199987994ba02"
}
```

### Create Android enrollment token

`POST https://fleetdm.com/api/android/v1/enterprises/:androidEnterpriseId/enrollmentTokens`

This endpoint is a proxy for the Google Android Management API to create enrollment tokens for Android devices. Requires `Authorization` header with Bearer token.

See the [Google documentation for enterprises.enrollmentTokens.create](https://developers.google.com/android/management/reference/rest/v1/enterprises.enrollmentTokens/create) for more details.

#### Parameters

| Name                | Type   | In   | Description                                     |
|---------------------|--------|------|-------------------------------------------------|
| androidEnterpriseId | string | path | **Required.** The ID of the Android enterprise. |

Additional parameters should be provided in the request body as per the Google Android Management API documentation.

#### Example

`POST https://fleetdm.com/api/android/v1/enterprises/LC01234567/enrollmentTokens`

##### Default response

`Status: 200`
```json
{
  "name": "enterprises/LC0487pz4e/enrollmentTokens/eqkHZKfK3Vk3vrXKGWPmBaM1UseRDVRO2g0dMuz8noc",
  "value": "KMQBSJSRUFHIQTAELHXP",
  "expirationTimestamp": "2025-06-09T17:47:12.430901Z",
  "additionalData": "ZnISqWWWZLcn2mjYHfOzbsz1YjYglf17",
  "policyName": "enterprises/LC0487pz4e/policies/1",
  "qrCode": "{\"android.app.extra.PROVISIONING_DEVICE_ADMIN_COMPONENT_NAME\":\"com.google.android.apps.work.clouddpc/.receivers.CloudDeviceAdminReceiver\",\"android.app.extra.PROVISIONING_DEVICE_ADMIN_SIGNATURE_CHECKSUM\":\"I5YvS0O5hXY46mb01BlRjq4oJJGs2kuUcHvVkAPEXlg\",\"android.app.extra.PROVISIONING_DEVICE_ADMIN_PACKAGE_DOWNLOAD_LOCATION\":\"https://play.google.com/managed/downloadManagingApp?identifier=setup\",\"android.app.extra.PROVISIONING_ADMIN_EXTRAS_BUNDLE\":{\"com.google.android.apps.work.clouddpc.EXTRA_ENROLLMENT_TOKEN\":\"KMQBSJSRUFHIQTAELHXP\"}}",
  "oneTimeOnly": true,
  "allowPersonalUsage": "PERSONAL_USAGE_ALLOWED"
}
```

### Modify Android policies

`PATCH https://fleetdm.com/api/android/v1/enterprises/:androidEnterpriseId/policies/:policyId`

This endpoint is a proxy for the Google Android Management API to modify Android device policies. Requires `Authorization` header with Bearer token.

See the [Google documentation for enterprises.policies.patch](https://developers.google.com/android/management/reference/rest/v1/enterprises.policies/patch) for more details.

#### Parameters

| Name                | Type   | In   | Description                                          |
|---------------------|--------|------|------------------------------------------------------|
| androidEnterpriseId | string | path | **Required.** The ID of the Android enterprise.      |
| policyId            | string | path | **Required.** The ID of the policy to create/modify. |

Additional parameters should be provided in the request body as per the Google Android Management API documentation.

#### Example

`PATCH https://fleetdm.com/api/android/v1/enterprises/LC01234567/policies/policy1`

```json
{
  "statusReportingSettings": {
    "commonCriteriaModeEnabled": true,
    "deviceSettingsEnabled": true,
    "displayInfoEnabled": true,
    "hardwareStatusEnabled": true,
    "memoryInfoEnabled": true,
    "networkInfoEnabled": true,
    "powerManagementEventsEnabled": true,
    "softwareInfoEnabled": true,
    "systemPropertiesEnabled": true
  }
}
```

##### Default response

`Status: 200`
```json
{
  "name": "enterprises/LC012iajk0/policies/1",
  "version": "1"
}
```

### Delete Android enterprise

`DELETE https://fleetdm.com/api/android/v1/enterprises/:androidEnterpriseId`

This endpoint is a proxy for the Google Android Management API to delete an Android enterprise. Requires `Authorization` header with Bearer token.

See the [Google documentation for enterprises.delete](https://developers.google.com/android/management/reference/rest/v1/enterprises/delete) for more details.

#### Parameters

| Name                | Type   | In   | Description                                               |
|---------------------|--------|------|-----------------------------------------------------------|
| androidEnterpriseId | string | path | **Required.** The ID of the Android enterprise to delete. |

#### Example

`DELETE https://fleetdm.com/api/android/v1/enterprises/LC01234567`

##### Default response

`Status: 200`
```json
{}
```

---

## Configuration profile generator fleetdm.com API

The Fleet server calls these endpoints on fleetdm.com to generate configuration profiles with AI. They back [Autofill configuration profile name and description](https://fleetdm.com/docs/rest-api/rest-api#autofill-configuration-profile-name-and-description) and [Autofill configuration profile content](https://fleetdm.com/docs/rest-api/rest-api#autofill-configuration-profile-content).

The public generator at https://fleetdm.com/configuration-generator uses separate, CSRF-protected endpoints. Fleet doesn't call them.

### Authentication

Every generation request authenticates in one of two ways:

- **Fleet Premium:** send the Fleet license key as `fleetLicenseKey` in the body. fleetdm.com verifies the key's signature. A valid, unexpired key with tier `premium`, `trial`, or the deprecated `basic` gets the Fleet Premium monthly limit. The limit is counted per license key, so Fleet servers that share a key share it.
- **Fleet Free, or an expired license:** send `Authorization: Bearer <fleetServerSecret>`. Get the secret once from [Register Fleet instance](#register-fleet-instance). Each registration has its own monthly limit.

### Register Fleet instance

`POST https://fleetdm.com/api/profile-generator/v1/register`

Registers a Fleet instance and returns the secret it uses to authenticate generation requests. Fleet calls this once, the first time a Fleet Free instance generates a profile, and stores the secret. The same `fleetServerUrl` can register more than once. Each registration gets its own secret and its own limit.

#### Parameters

| Name           | Type   | In   | Description                                                        |
|----------------|--------|------|--------------------------------------------------------------------|
| fleetServerUrl | string | body | **Required.** The Fleet server URL (`server_settings.server_url`). |

#### Example

`POST https://fleetdm.com/api/profile-generator/v1/register`

```json
{
  "fleetServerUrl": "https://fleet.example.com"
}
```

##### Default response

`Status: 200`
```json
{
  "fleetServerSecret": "9b37a4e5efa314b76199987994ba02"
}
```

##### Invalid URL

`Status: 400`

Returned when `fleetServerUrl` isn't a URL.

### Generate configuration profile name and description

`POST https://fleetdm.com/api/profile-generator/v1/name-and-description`

Doesn't count toward the monthly profile limit, but has its own monthly cap. Returns `429` once either is reached.

#### Parameters

| Name                        | Type   | In   | Description                                                               |
|-----------------------------|--------|------|---------------------------------------------------------------------------|
| naturalLanguageInstructions | string | body | **Required.** What the profile should enforce. 2,000 characters or fewer. |
| platform                    | string | body | **Required.** One of `apple` or `windows`.                                |
| fleetLicenseKey             | string | body | The Fleet license key. See [Authentication](#authentication).             |

##### Default response

`Status: 200`
```json
{
  "name": "Disable AirDrop (macOS)",
  "description": "Sets `allowAirDrop` to `false` under the `com.apple.applicationaccess` restrictions payload."
}
```

### Generate configuration profile

`POST https://fleetdm.com/api/profile-generator/v1/profile`

The monthly limit is 15 for each registration and 300 for each license key. Each request that reaches the AI service counts toward it, including declines. Requests rejected before that, like invalid input or failed authentication, don't count. Requests the AI service fails to answer, like during an outage, don't count.

#### Parameters

| Name                        | Type   | In   | Description                                                               |
|-----------------------------|--------|------|---------------------------------------------------------------------------|
| naturalLanguageInstructions | string | body | **Required.** What the profile should enforce. 2,000 characters or fewer. |
| platform                    | string | body | **Required.** One of `apple` or `windows`.                                |
| fleetLicenseKey             | string | body | The Fleet license key. See [Authentication](#authentication).             |

##### Default response

`Status: 200`
```json
{
  "profileType": "mobileconfig",
  "profile": "<?xml version=\"1.0\" encoding=\"UTF-8\"?>...",
  "deliveryNotes": ""
}
```

##### Declined

`Status: 400`
```json
{
  "error": "couldNotGenerateProfile",
  "reason": "AirDrop is a macOS/iOS feature controlled via the Apple com.apple.applicationaccess payload; there is no corresponding Windows CSP node."
}
```

### Errors for both generation endpoints

##### Unauthorized

`Status: 401`

Returned when the request has neither a valid license key nor a valid `fleetServerSecret`.

##### Generation limit reached

`Status: 429`

Returned when the registration or license key has used its monthly limit. `resetsAt` is the start of the next month (UTC). `limit` is the monthly profile limit for the credential, including when the name and description cap is the one that was reached.

```json
{
  "error": "generationLimitReached",
  "resetsAt": "2026-12-01T00:00:00.000Z",
  "limit": 300
}
```

##### Invalid input

`Status: 400`

Returned when the instructions are missing, longer than 2,000 characters, or `platform` isn't valid. Unchanged from the public generator routes.

---

## Host identity

### SCEP

`/api/fleet/orbit/host_identity/scep`

This endpoint is used to retrieve a host identity certificate. It uses the [SCEP protocol](https://datatracker.ietf.org/doc/html/rfc8894).

Supported certificate algorithms are:
- ECC NIST P-384
- ECC NIST P-256

The common name (CN) of the certificate must be either the hardware UUID or osquery identity. Only one valid certificate can exist matching the host identifier.

The SCEP challenge password must be the enrollment secret.

## ACME
The following endpoints describe Fleet's ACME implementation used for Apple MDM communications. Every request includes an identifier. The identifier in the path is a random, time limited, string of alphanumeric characters and is generated on enrollment profile creation. The same identifier will be used for all ACME requests for a given client and certificate request. Future enrollments will use a different identifier. The identifier is used to obfuscate the ACME API endpoints since they allow otherwise-unauthenticated requests however it is not used in any way to validate the identity of devices requesting certificates in any way. Instead hardware attestations are used to actually authenticate devices before certificate issuance. See [RFC 8555](https://datatracker.ietf.org/doc/html/rfc8555/) for more information about ACME concepts and protocol.

### ACME Directory

`/api/mdm/acme/[identifier]/directory`

This endpoint is used to retrieve the ACME directory as described by [RFC 8555 section 7.1.1](https://datatracker.ietf.org/doc/html/rfc8555/#section-7.1.1)

The identifier in the path is a random, time limited, string of alphanumeric characters and is generated on enrollment profile creation.

#### Parameters

| Name                | Type   | In   | Description                                               |
|---------------------|--------|------|-----------------------------------------------------------|
| identifier | string | path | **Required.** The identifier provided in the initial directory path. |

#### Example

`GET https://fleet.example.com/api/mdm/acme/z7ab3dkajesjcnzx6734mdjsyu/directory`

##### Default response

`Status: 200`
```json
{
    "newNonce": "https://fleet.example.com/api/mdm/acme/z7ab3dkajesjcnzx6734mdjsyu/new_nonce",
    "newAccount": "https://fleet.example.com/api/mdm/acme/z7ab3dkajesjcnzx6734mdjsyu/new_account",
    "newOrder": "https://fleet.example.com/api/mdm/acme/z7ab3dkajesjcnzx6734mdjsyu/new_order",
}
```

### ACME Nonce

`/api/mdm/acme/[identifier]/new_nonce`

This endpoint is used to retrieve the ACME Nonce as described by [RFC 8555 section 7.2](https://datatracker.ietf.org/doc/html/rfc8555/#section-7.2)

The identifier in the path is a random, time limited, string of alphanumeric characters and is generated on enrollment profile creation.

As described in RFC8555 this endpoint will respond to a GET request, with a Replay-Nonce header, status 204 and an empty response body.

#### Parameters

| Name                | Type   | In   | Description                                               |
|---------------------|--------|------|-----------------------------------------------------------|
| identifier | string | path | **Required.** The identifier provided in the initial directory path. |

#### Example

`HEAD https://fleet.example.com/api/mdm/acme/z7ab3dkajesjcnzx6734mdjsyu/new_nonce`

##### Default response

`Status: 200`

Response header
```http
Cache-Control: no-cache
Replay-Nonce	ZGxxMXM2bjhrODUwNFFNR3JSeVRKcHNBMVVJeUhWYTk
```

### ACME New Account

`/api/mdm/acme/[identifier]/new_account`

This endpoint is used by hosts to create an ACME account for certificate issuance as described in [RFC 8555 section 7.3](https://datatracker.ietf.org/doc/html/rfc8555/#section-7.3)

The identifier in the path is a random, time limited, string of alphanumeric characters and is generated on enrollment profile creation.

#### Parameters

| Name                | Type   | In   | Description                                               |
|---------------------|--------|------|-----------------------------------------------------------|
| identifier | string | path | **Required.** The identifier provided in the initial directory path. |
| jwk | json | JWS protected header | **Required.** The JSON Web Key to associate with the new account |
| alg | string | JWS protected header | **Required.** The JWS signing algorithm used for the signature. Must not be "None" |
| url | string | JWS protected header | **Required.** The new_account URL used to make this request. Must match the new_account URL returned from the directory, including the host. |
| nonce | string | JWS protected header | **Required.** An unused nonce received from a previous request's `Replay-Nonce` header or the ACME Nonce endpoint |
| onlyReturnExisting | boolean | JWS payload | If true, a new account will not be created. If one exists for the specified jwk it will be returned |
| signature | string | JWS signature | **Required.** The signature of the JWS protected header and payload with the key in the protected header's jwk field. |

#### Example

`POST https://fleet.example.com/api/mdm/acme/z7ab3dkajesjcnzx6734mdjsyu/new_account`

```json
{
    "protected": "eyJhbGciOiJFUzI1NiIsImp3ayI6eyJjcnYiOiJQLTI1NiIsImt0eSI6IkVDIiwieCI6IkUxb2ZlTXl0OWpnZVNhdzVCUnFPT0RNd201TktfWXpGaU8tYnVuUVBUN1UiLCJ5IjoiOE1jMmsyU21KWUNUOF9pc21RbmxycXpVaEpSV3YyV1ZzMWp0Z0oxcE9pbyJ9LCJub25jZSI6Ik4zTm1kM0pNWm14amIySk1WMlZzY21KeVFWWkRWMjVsVEVwbFJVWnVaMnciLCJ1cmwiOiJodHRwczovL2ZsZWV0LmV4YW1wbGUuY29tL2FwaS9tZG0vYWNtZS96N2FiM2RrYWplc2pjbnp4NjczNG1kanN5dS9uZXdfYWNjb3VudCJ9",
    "payload": "eyJ0ZXJtc09mU2VydmljZUFncmVlZCI6dHJ1ZX0",
    "signature": "Gr6GRMMi53BAb2O77d-5loN-cjsdzGDk05C-QlYR_U8QW3M42hTkIxgg-Q7ewJj0vQLCAy4LWEv8Mo9t-elOjA"
}
```

##### Default response

`Status: 201`

```json
{
    "status": "valid",
    "orders": "https://fleet.example.com/api/mdm/acme/z7ab3dkajesjcnzx6734mdjsyu/accounts/17/orders"
}
```

### ACME New Order

`/api/mdm/acme/[identifier]/new_order`

This endpoint is used by hosts to create an ACME order for certificate issuance as described in [RFC 8555 section 7.4](https://datatracker.ietf.org/doc/html/rfc8555/#section-7.4)

The identifier in the path is a random, time limited, string of alphanumeric characters and is generated on enrollment profile creation.

#### Parameters

| Name                | Type   | In   | Description                                               |
|---------------------|--------|------|-----------------------------------------------------------|
| identifier | string | path | **Required.** The identifier provided in the initial directory path. |
| kid | string | JWS protected header | **Required.** The URL of the account(provided by the New Account request) to create the order under. The JWS must be signed by the JWK specified during account creation. |
| alg | string | JWS protected header | **Required.** The JWS signing algorithm used for the signature. Must not be "None" |
| url | string | JWS protected header | **Required.** The newOrder URL used to make this request. Must match the newOrder URL returned from the directory, including the host. |
| nonce | string | JWS protected header | **Required.** An unused nonce received from a previous request's `Replay-Nonce` header or the ACME Nonce endpoint |
| identifiers | json | JWS payload | A json object representing the identifiers the client will prove control over. Currently only a single identifier of type `permanent-identifier` and whose value is a DEP host's serial number is accepted. |
| signature | string | JWS signature | **Required.** The signature of the JWS protected header and payload with the key in the protected header's jwk field. |

#### Example

`POST https://fleet.example.com/api/mdm/acme/z7ab3dkajesjcnzx6734mdjsyu/new_order`

```json
{
    "protected": "eyJhbGciOiJFUzI1NiIsImtpZCI6Imh0dHBzOi8vZmxlZXQuZXhhbXBsZS5jb20vYXBpL21kbS9hY21lL3o3YWIzZGthamVzamNueng2NzM0bWRqc3l1L2FjY291bnRzLzE3Iiwibm9uY2UiOiJaWFpyZGtONVdHSktkbEJMUVRoaVQzVktURWd6V21STVUybGFhMjl5TTJRIiwidXJsIjoiaHR0cHM6Ly9mbGVldC5leGFtcGxlLmNvbS9hcGkvbWRtL2FjbWUvejdhYjNka2FqZXNqY256eDY3MzRtZGpzeXUvbmV3X29yZGVyIn0=",
    "payload": "eyJpZGVudGlmaWVycyI6W3sidHlwZSI6InBlcm1hbmVudC1pZGVudGlmaWVyIiwidmFsdWUiOiJWSjEyQUIzNENEIn1dfQ==",
    "signature": "aR_8j0A2tsZOZBSnjdIQVcfi5kr05aDkuG9ue6ErBcmUayM4qi4TZ8-I7_aR1UHkXsn8DXR-4H5UvHdOs-fgdw"
}
```

##### Default response

`Status: 201`

```json
{
    "id": "73",
    "status": "pending",
    "expires": "2026-03-10T17:03:00Z",
    "identifiers": [
        {
            "type": "permanent-identifier",
            "value": "VJ12AB34CD"
        }
    ],
    "notBefore": "2026-03-09T17:02:00Z",
    "notAfter": "2027-03-09T17:03:00Z",
    "authorizations": [
        "https://fleet.example.com/api/mdm/acme/z7ab3dkajesjcnzx6734mdjsyu/authorizations/89"
    ],
    "finalize": "https://fleet.example.com/api/mdm/acme/z7ab3dkajesjcnzx6734mdjsyu/orders/73/finalize"
}
```

### ACME List Orders

`/api/mdm/acme/[identifier]/accounts/[account_id]/orders`

This endpoint is used by hosts to list orders associated with an account as described in [RFC 8555 section 7.1.2.1](https://datatracker.ietf.org/doc/html/rfc8555/#section-7.1.2.1)

The identifier in the path is a random, time limited, string of alphanumeric characters and is generated on enrollment profile creation.

#### Parameters

| Name                | Type   | In   | Description                                               |
|---------------------|--------|------|-----------------------------------------------------------|
| identifier | string | path | **Required.** The identifier provided in the initial directory path. |
| account_id | string | path | **Required.** The account ID to list the orders associated with. |
| kid | string | JWS protected header | **Required.** The URL of the account(provided by the New Account request) to create the order under. The JWS must be signed by the JWK specified during account creation. |
| alg | string | JWS protected header | **Required.** The JWS signing algorithm used for the signature. Must not be "None" |
| url | string | JWS protected header | **Required.** The newOrder URL used to make this request. Must match the newOrder URL returned from the directory, including the host. |
| nonce | string | JWS protected header | **Required.** An unused nonce received from a previous request's `Replay-Nonce` header or the ACME Nonce endpoint |
| signature | string | JWS signature | **Required.** The signature of the JWS protected header and payload with the key in the protected header's jwk field. |

#### Example

`POST https://fleet.example.com/api/mdm/acme/z7ab3dkajesjcnzx6734mdjsyu/accounts/17/orders`

```json
{
    "protected": "eyJhbGciOiJFUzI1NiIsImtpZCI6Imh0dHBzOi8vZmxlZXQuZXhhbXBsZS5jb20vYXBpL21kbS9hY21lL3o3YWIzZGthamVzamNueng2NzM0bWRqc3l1L2FjY291bnRzLzE3Iiwibm9uY2UiOiJaWFpyZGtONVdHSktkbEJMUVRoaVQzVktURWd6V21STVUybGFhMjl5TTJRIiwidXJsIjoiaHR0cHM6Ly9mbGVldC5leGFtcGxlLmNvbS9hcGkvbWRtL2FjbWUvejdhYjNka2FqZXNqY256eDY3MzRtZGpzeXUvYWNjb3VudHMvMTcvb3JkZXJzIn0=",
    "payload": "",
    "signature": "cD_8z0A2tsZOZBSnjdIQVcfi5kr05aDkuG9ue6ErBcmUayM4qi4TZ8-I7_aR1UHkXsn8DXR-4H5UvHdOs-fgdw"
}
```

##### Default Response

`Status: 201`

```json
{
  "orders": [
    "https://fleet.example.com/api/mdm/acme/z7ab3dkajesjcnzx6734mdjsyu/orders/73"
  ]
}
```

### ACME Get Order Status

`/api/mdm/acme/[identifier]/orders/[order_id]`

This endpoint is used by hosts to create an ACME order for certificate issuance [RFC 8555 section 7.4](https://datatracker.ietf.org/doc/html/rfc8555/#section-7.4)

The identifier in the path is a random, time limited, string of alphanumeric characters and is generated on enrollment profile creation. The same identifier will be used for all ACME requests for a given client and certificate request. Future enrollments will use a different identifier.

#### Parameters

| Name                | Type   | In   | Description                                               |
|---------------------|--------|------|-----------------------------------------------------------|
| identifier | string | path | **Required.** The identifier provided in the initial directory path. |
| order_id | string | path | **Required.** The order ID to get status information for. |
| kid | string | JWS protected header | **Required.** The URL of the account(provided by the New Account request) the order is associated with. The JWS must be signed by the JWK specified during account creation. |
| alg | string | JWS protected header | **Required.** The JWS signing algorithm used for the signature. Must not be "None" |
| url | string | JWS protected header | **Required.** The newOrder URL used to make this request. Must match the newOrder URL returned from the directory, including the host. |
| nonce | string | JWS protected header | **Required.** An unused nonce received from a previous request's `Replay-Nonce` header or the ACME Nonce endpoint |
| signature | string | JWS signature | **Required.** The signature of the JWS protected header and payload with the key in the protected header's jwk field. |

#### Example

`POST https://fleet.example.com/api/mdm/acme/z7ab3dkajesjcnzx6734mdjsyu/orders/73`

```json
{
    "protected": "eyJhbGciOiJFUzI1NiIsImtpZCI6Imh0dHBzOi8vZmxlZXQuZXhhbXBsZS5jb20vYXBpL21kbS9hY21lL3o3YWIzZGthamVzamNueng2NzM0bWRqc3l1L2FjY291bnRzLzE3Iiwibm9uY2UiOiJaWFpyZGtONVdHSktkbEJMUVRoaVQzVktURWd6V21STVUybGFhMjl5TTJRIiwidXJsIjoiaHR0cHM6Ly9mbGVldC5leGFtcGxlLmNvbS9hcGkvbWRtL2FjbWUvejdhYjNka2FqZXNqY256eDY3MzRtZGpzeXUvb3JkZXJzLzczIn0=",
    "payload": "",
    "signature": "ZZ_9z0B2tsZFZBDnjdIZVcfi5kr05aDkuG9ue6ErBcmUayM4qi4TZ8-I7_aR1UHkXsn8DXR-4H5UvHdOs-fgdw"
}
```

##### Default Response

`Status: 200`


```json
{
    "id": "73",
    "status": "pending",
    "expires": "2026-03-10T17:03:00Z",
    "identifiers": [
        {
            "type": "permanent-identifier",
            "value": "VJ12AB34CD"
        }
    ],
    "notBefore": "2026-03-09T17:02:00Z",
    "notAfter": "2027-03-09T17:03:00Z",
    "authorizations": [
        "https://fleet.example.com/api/mdm/acme/z7ab3dkajesjcnzx6734mdjsyu/authorizations/89"
    ],
    "finalize": "https://fleet.example.com/api/mdm/acme/z7ab3dkajesjcnzx6734mdjsyu/orders/73/finalize"
}
```

### ACME Get Authorization Status

`/api/mdm/acme/[identifier]/authorizations/[authorization_id]`

This endpoint is used by hosts to get the status of an authorization associated with an ACME certificate order as described by [RFC 8555 section 7.5](https://datatracker.ietf.org/doc/html/rfc8555/#section-7.5)

The identifier in the path is a random, time limited, string of alphanumeric characters and is generated on enrollment profile creation.

#### Parameters

| Name                | Type   | In   | Description                                               |
|---------------------|--------|------|-----------------------------------------------------------|
| identifier | string | path | **Required.** The identifier provided in the initial directory path. |
| authorization_id | string | path | **Required.** The authorization ID to get status information for. |
| kid | string | JWS protected header | **Required.** The URL of the account(provided by the New Account request) the authorization and its associated order is associated with. The JWS must be signed by the JWK specified during account creation. |
| alg | string | JWS protected header | **Required.** The JWS signing algorithm used for the signature. Must not be "None" |
| url | string | JWS protected header | **Required.** The newOrder URL used to make this request. Must match the newOrder URL returned from the directory, including the host. |
| nonce | string | JWS protected header | **Required.** An unused nonce received from a previous request's `Replay-Nonce` header or the ACME Nonce endpoint |
| signature | string | JWS signature | **Required.** The signature of the JWS protected header and payload with the key in the protected header's jwk field. |

#### Example

`POST https://fleet.example.com/api/mdm/acme/z7ab3dkajesjcnzx6734mdjsyu/authorizations/89`

```json
{
    "protected": "eyJhbGciOiJFUzI1NiIsImtpZCI6Imh0dHBzOi8vZmxlZXQuZXhhbXBsZS5jb20vYXBpL21kbS9hY21lL3o3YWIzZGthamVzamNueng2NzM0bWRqc3l1L2FjY291bnRzLzE3Iiwibm9uY2UiOiJaWFpyZGtONVdHSktkbEJMUVRoaVQzVktURWd6V21STVUybGFhMjl5TTJRIiwidXJsIjoiaHR0cHM6Ly9mbGVldC5leGFtcGxlLmNvbS9hcGkvbWRtL2FjbWUvejdhYjNka2FqZXNqY256eDY3MzRtZGpzeXUvb3JkZXJzLzg5In0=",
    "payload": "",
    "signature": "ZZ_9z0B2tsZFZBDnjdIZVcfi5kr05aDkuG9ue6ErBcmUayM4qi4TZ8-I7_aR1UHkXsn8DXR-4H5UvHdOs-fgdw"
}
```

##### Default response

`Status: 200`

```json
{
    "identifier": {
        "type": "permanent-identifier",
        "value": "VJ12AB34CD"
    },
    "status": "pending",
    "challenges": [
        {
            "type": "device-attest-01",
            "status": "pending",
            "token": "hznD3A5cvBXRqQ81r0jxUnquXPqu6W8m",
            "url": "https://fleet.example.com/api/mdm/acme/z7ab3dkajesjcnzx6734mdjsyu/challenges/103"
        }
    ],
    "expires": "2026-03-10T17:03:00Z"
}
```

### ACME Submit Challenge

`/api/mdm/acme/[identifier]/challenges/[challenge_id]`

This endpoint is used by hosts to submit proof of control of identifiers for ACME certificate order as described by [RFC 8555 section 7.5.1](https://datatracker.ietf.org/doc/html/rfc8555/#section-7.5.1). The payload format varies depending on challenges requested however right now only the device-attest-01 challenge is supported which submits its entire proof, an Apple Managed Device Attestation, in the `attObj` attribute.

Apple Managed Device Attestations are beyond the scope of this documentation but more information can be found in [Apple's Managed Device Attestation documentation](https://support.apple.com/guide/deployment/managed-device-attestation-dep28afbde6a/web). For the challenge to be validated the attestation must match the enrolling device's serial number and have a freshness code matching the token returned from the authorizations endpoint.

The identifier in the path is a random, time limited, string of alphanumeric characters and is generated on enrollment profile creation.

#### Parameters

| Name                | Type   | In   | Description                                               |
|---------------------|--------|------|-----------------------------------------------------------|
| identifier | string | path | **Required.** The identifier provided in the initial directory path. |
| challenge_id | string | path | **Required.** The challenge ID to submit proof of control of identifiers for. |
| kid | string | JWS protected header | **Required.** The URL of the account(provided by the New Account request) the order is associated with. The JWS must be signed by the JWK specified during account creation. |
| alg | string | JWS protected header | **Required.** The JWS signing algorithm used for the signature. Must not be "None" |
| url | string | JWS protected header | **Required.** The newOrder URL used to make this request. Must match the newOrder URL returned from the directory, including the host. |
| nonce | string | JWS protected header | **Required.** An unused nonce received from a previous request's `Replay-Nonce` header or the ACME Nonce endpoint |
| attObj | string | JWS payload | **Required.** The Apple Managed Device Attestation proving control of the specified permanent-identifier |
| signature | string | JWS signature | **Required.** The signature of the JWS protected header and payload with the key in the protected header's jwk field. |

#### Example

`POST https://fleet.example.com/api/mdm/acme/z7ab3dkajesjcnzx6734mdjsyu/challenges/103`

```json
{
    "protected": "eyJhbGciOiJFUzI1NiIsImtpZCI6Imh0dHBzOi8vZmxlZXQuZXhhbXBsZS5jb20vYXBpL21kbS9hY21lL3o3YWIzZGthamVzamNueng2NzM0bWRqc3l1L2FjY291bnRzLzE3Iiwibm9uY2UiOiJaWFpyZGtONVdHSktkbEJMUVRoaVQzVktURWd6V21STVUybGFhMjl5TTJRIiwidXJsIjoiaHR0cHM6Ly9mbGVldC5leGFtcGxlLmNvbS9hcGkvbWRtL2FjbWUvejdhYjNka2FqZXNqY256eDY3MzRtZGpzeXUvY2hhbGxlbmdlcy8xMDMifQ==",
    "payload": "eyJhdHRPYmoiOiJvbU5tYlhSbFlYQndiLi4uIn0=",
    "signature": "ZZ_9z0B2tsZFZBDnjdIZVcfi5kr05aDkuG9ue6ErBcmUayM4qi4TZ8-I7_aR1UHkXsn8DXR-4H5UvHdOs-fgdw"
}
```

##### Default response

`Status: 200`

```json
{
    "type": "device-attest-01",
    "status": "valid",
    "token": "hznD3A5cvBXRqQ81r0jxUnquXPqu6W8m",
    "validated": "2026-03-09T17:03:03Z",
    "url": "https://fleet.example.com/api/mdm/acme/z7ab3dkajesjcnzx6734mdjsyu/challenges/103"
}
```

### ACME Request Order Finalization

`/api/mdm/acme/[identifier]/orders/[order_id]/finalize`

This endpoint is used by hosts to finalize ACME orders after submitting proof of identifier ownership and request certificate issuance as described by [RFC 8555 section 7.4](https://datatracker.ietf.org/doc/html/rfc8555/#section-7.4). The updated order is returned along with the URL to retrieve the issued certificate if the order is valid.

The identifier in the path is a random, time limited, string of alphanumeric characters and is generated on enrollment profile creation.

#### Parameters

| Name                | Type   | In   | Description                                               |
|---------------------|--------|------|-----------------------------------------------------------|
| identifier | string | path | **Required.** The identifier provided in the initial directory path. |
| order_id | string | path | **Required.** The order ID to finalize. |
| kid | string | JWS protected header | **Required.** The URL of the account(provided by the New Account request) the order is associated with. The JWS must be signed by the JWK specified during account creation. |
| alg | string | JWS protected header | **Required.** The JWS signing algorithm used for the signature. Must not be "None" |
| url | string | JWS protected header | **Required.** The newOrder URL used to make this request. Must match the newOrder URL returned from the directory, including the host. |
| nonce | string | JWS protected header | **Required.** An unused nonce received from a previous request's `Replay-Nonce` header or the ACME Nonce endpoint |
| csr | string | JWS payload | **Required.** A certificate signing request in base64url-encoded DER format. |
| signature | string | JWS signature | **Required.** The signature of the JWS protected header and payload with the key in the protected header's jwk field. |

#### Example

`POST https://fleet.example.com/api/mdm/acme/z7ab3dkajesjcnzx6734mdjsyu/orders/73/finalize`

```json
{
    "protected": "eyJhbGciOiJFUzI1NiIsImtpZCI6Imh0dHBzOi8vZmxlZXQuZXhhbXBsZS5jb20vYXBpL21kbS9hY21lL3o3YWIzZGthamVzamNueng2NzM0bWRqc3l1L2FjY291bnRzLzE3Iiwibm9uY2UiOiJaWFpyZGtONVdHSktkbEJMUVRoaVQzVktURWd6V21STVUybGFhMjl5TTJRIiwidXJsIjoiaHR0cHM6Ly9mbGVldC5leGFtcGxlLmNvbS9hcGkvbWRtL2FjbWUvejdhYjNka2FqZXNqY256eDY3MzRtZGpzeXUvb3JkZXJzLzczL2ZpbmFsaXplIn0=",
    "payload": "eyJjc3IiOiJNSUlCUXouLi4ifQ==",
    "signature": "ZZ_9z0B2tsZFZBDnjdIZVcfi5kr05aDkuG9ue6ErBcmUayM4qi4TZ8-I7_aR1UHkXsn8DXR-4H5UvHdOs-fgdw"
}
```

##### Default Response

`Status: 200`

```json
{
    "id": "73",
    "status": "valid",
    "expires": "2026-03-10T17:03:00Z",
    "identifiers": [
        {
            "type": "permanent-identifier",
            "value": "VJ12AB34CD"
        }
    ],
    "notBefore": "2026-03-09T17:02:00Z",
    "notAfter": "2027-03-09T17:03:00Z",
    "authorizations": [
        "https://fleet.example.com/api/mdm/acme/z7ab3dkajesjcnzx6734mdjsyu/authorizations/89"
    ],
    "finalize": "https://fleet.example.com/api/mdm/acme/z7ab3dkajesjcnzx6734mdjsyu/orders/73/finalize",
    "certificate": "https://fleet.example.com/api/mdm/acme/z7ab3dkajesjcnzx6734mdjsyu/orders/73/certificate"
}
```

### ACME Get Certificate

`/api/mdm/acme/[identifier]/orders/[order_id]/certificate`

This endpoint is used by hosts to retrieve a signed certificate from a valid, finalized order as described by [RFC 8555 section 7.4.2](https://datatracker.ietf.org/doc/html/rfc8555/#section-7.4.2). The full certificate chain is returned in PEM format.

#### Parameters

| Name                | Type   | In   | Description                                               |
|---------------------|--------|------|-----------------------------------------------------------|
| identifier | string | path | **Required.** The identifier provided in the initial directory path. |
| order_id | string | path | **Required.** The order ID to request the certificate from. |
| kid | string | JWS protected header | **Required.** The URL of the account(provided by the New Account request) the order is associated with. The JWS must be signed by the JWK specified during account creation. |
| alg | string | JWS protected header | **Required.** The JWS signing algorithm used for the signature. Must not be "None" |
| url | string | JWS protected header | **Required.** The newOrder URL used to make this request. Must match the newOrder URL returned from the directory, including the host. |
| nonce | string | JWS protected header | **Required.** An unused nonce received from a previous request's `Replay-Nonce` header or the ACME Nonce endpoint |
| signature | string | JWS signature | **Required.** The signature of the JWS protected header and payload with the key in the protected header's jwk field. |

#### Example

`POST https://fleet.example.com/api/mdm/acme/z7ab3dkajesjcnzx6734mdjsyu/orders/73/certificate`

```json
{
    "protected": "eyJhbGciOiJFUzI1NiIsImtpZCI6Imh0dHBzOi8vZmxlZXQuZXhhbXBsZS5jb20vYXBpL21kbS9hY21lL3o3YWIzZGthamVzamNueng2NzM0bWRqc3l1L2FjY291bnRzLzE3Iiwibm9uY2UiOiJaWFpyZGtONVdHSktkbEJMUVRoaVQzVktURWd6V21STVUybGFhMjl5TTJRIiwidXJsIjoiaHR0cHM6Ly9mbGVldC5leGFtcGxlLmNvbS9hcGkvbWRtL2FjbWUvejdhYjNka2FqZXNqY256eDY3MzRtZGpzeXUvb3JkZXJzLzczL2NlcnRpZmljYXRlIn0=",
    "payload": "",
    "signature": "ZZ_9z0B2tsZFZBDnjdIZVcfi5kr05aDkuG9ue6ErBcmUayM4qi4TZ8-I7_aR1UHkXsn8DXR-4H5UvHdOs-fgdw"
}
```

##### Default Response

`Status: 200`

```
-----BEGIN CERTIFICATE-----
MIIBxzCCAW6gAwIBAgIQfmSg/oAREdRV5R71qlneZTAKBggqhkjOPQQDAjAlMSMw
...
7VxC88i069al/lwWXSYwGU6QT1dVhwQd5mH6
-----END CERTIFICATE-----
-----BEGIN CERTIFICATE-----
MIICijCCAXKgAwIBAgIRAOaJt2Mi0tzs06t0YwVUI7owDQYJKoZIhvcNAQELBQAw
...
LhF5zOH2B/pJftzHZRIUPTg5doECxNFV6WB+4jr2
-----END CERTIFICATE-----
```

## Apple Platform SSO
The following endpoints describe Fleet's Platform SSO implementation used for initial user provisioning and password sync. These endpoints are used only by Fleet's Platform SSO extension, included in the Fleet Desktop app, not by third-party Platform SSO extensions such as Company Portal or Okta Verify.

### Platform SSO Device Registration

`POST /api/mdm/apple/psso/registration`

This endpoint is used by the Device Registration phase of Platform SSO to establish per-device communication keys and authenticate the device based on the Registration Token in the Platform SSO payload. Only registration using a Registration Token is supported.

The registration token is a per-host secret Fleet substitutes into the `RegistrationToken` key of the `com.apple.extensiblesso` profile (via the `$FLEET_VAR_PSSO_DEVICE_REGISTRATION_TOKEN` profile variable) at profile-send time. Fleet validates the presented token, derives the owning `host_id` from it, and persists the device's public keys against that host. The request is sent directly by the extension (`URLSession`, no web view) as a urlencoded form.

#### Parameters

| Name                  | Type   | In   | Description                                                                                       |
| --------------------- | ------ | ---- | ------------------------------------------------------------------------------------------------- |
| registration_token    | string | body | **Required.** The per-host token Fleet placed in the profile's `RegistrationToken` key. Validated and used to identify the host. |
| device_signing_key     | string | body | **Required.** PEM-encoded public half of the device's Secure Enclave signing keypair.            |
| device_encryption_key  | string | body | **Required.** PEM-encoded public half of the device's Secure Enclave encryption keypair.         |
| signing_key_id          | string | body | **Required.** The `kid` (base64 SHA-256) of the signing key, used to resolve the device on later token requests. |
| encryption_key_id       | string | body | **Required.** The `kid` (base64 SHA-256) of the encryption key.                                  |

#### Example

`POST /api/mdm/apple/psso/registration`

##### Request body

```
Content-Type: application/x-www-form-urlencoded

registration_token=<per-host token>&device_signing_key=<PEM>&device_encryption_key=<PEM>&signing_key_id=<kid>&encryption_key_id=<kid>
```

##### Default response

`Status: 204`

No response body. A `2xx` tells the extension the keys were persisted; the framework only then proceeds to the nonce and token endpoints. An invalid or missing registration token returns `400`.

### Platform SSO Nonce endpoint

`POST /api/mdm/apple/psso/nonce`

This endpoint is used prior to every call to the Token endpoint to obtain a new nonce, which is immediately consumed on the call to the token endpoint, where it is sent as the `request_nonce` claim of the JWT. Nonces have a five-minute expiry. The returned nonce is a random 32-byte value, base64url-encoded.

#### Parameters

None.

#### Example

`POST /api/mdm/apple/psso/nonce`

##### Default response

`Status: 200`

```json
{
  "Nonce": "P0GgTgrobM_PuYT3RpatJBrDHzCtP_Iky54pTFYEkZg="
}
```

### Platform SSO Token endpoint

`POST /api/mdm/apple/psso/token`

This endpoint is used for User Registration, Key Request, and Key Exchange requests of Platform SSO to authenticate users of previously-registered devices and support operations such as Key Exchange, which allows a user who has changed their IDP password and logged in with it to unlock their keychain without the prior password.

The request body is an OAuth `jwt-bearer`-style urlencoded form whose `assertion` field carries a compact JWS signed by the device's registered signing key. Fleet resolves the device from the JWS header's `kid`, verifies the signature against the registered signing key, then dispatches on a claim in the JWS payload. The signed payload must always include a valid, unexpired `request_nonce` from the nonce endpoint and a `jwe_crypto` recipe (`ECDH-ES` / `A256GCM` against the device encryption key) describing how Fleet must encrypt the response.

The response is a compact JWE encrypted to the device's registered encryption key; the JWE's protected-header `typ` distinguishes the operation (`platformsso-login-response+jwt` for password login, `platformsso-key-response+jwt` for key request/exchange). 

The dispatched operation is selected by the JWS payload:

| Operation     | Selecting claim         | Purpose                                                                                          |
| ------------- | ----------------------- | ------------------------------------------------------------------------------------------------ |
| Password login | `grant_type: password` | Carries the user's plaintext password. Fleet validates it against the upstream IdP and returns a login response JWE containing a Fleet-signed `id_token`, `refresh_token`, and token lifetimes. |
| Key request   | `request_type: key_request`  | Fleet provisions an EC key pair, certifies its public half, and returns a key response JWE containing the certificate and an opaque, server-sealed `key_context`. |
| Key exchange  | `request_type: key_exchange` | The device presents its DH public key and the `key_context` from the key request. Fleet recovers the provisioned key, computes the ECDH unlock key, and returns it in a key response JWE. |

#### Parameters

| Name      | Type   | In   | Description                                                                                          |
| --------- | ------ | ---- | ---------------------------------------------------------------------------------------------------- |
| assertion | string | body | **Required.** A compact JWS, signed by the device's registered signing key, whose payload carries the `grant_type`/`request_type`, `request_nonce`, `jwe_crypto` recipe, and operation-specific claims. |

#### Example

`POST /api/mdm/apple/psso/token`

##### Request body

```
Content-Type: application/x-www-form-urlencoded

assertion=<compact JWS signed by the device signing key>
```

##### Default response

`Status: 200`

```
Content-Type: application/platformsso-login-response+jwt
X-Content-Type-Options: nosniff

<compact JWE encrypted to the device encryption key>
```

### Platform SSO JWKS

`GET /api/mdm/apple/psso/jwks`

This endpoint is used by the Platform SSO extension to fetch the server's JSON Web Key Set. The device uses it to verify the `id_token` Fleet signs in the login response. Fleet's PSSO signing key is a P-256 / ES256 key; it is minted and persisted on first use.

#### Parameters

None.

#### Example

`GET /api/mdm/apple/psso/jwks`

##### Default response

`Status: 200`

```json
{
  "keys": [
    {
      "kty": "EC",
      "crv": "P-256",
      "x": "MKBNYXBCNdfHLRMtZUXhN4uSfbKnNQRvMTTdTmJZhirnDcY",
      "y": "4Etl6SRW2YiLUrN5vfvVHuhp7x8PxltmWWlbbM4IFyM",
      "kid": "E5AVRldE3gjJZElDI7LxVHQ54LrHEj8dv8N8dbGa9PM=",
      "alg": "ES256",
      "use": "sig"
    }
  ]
}
```

The response is served with `Content-Type: application/jwk-set+json`.

### Platform SSO Associated Domains Configuration

`GET /.well-known/apple-app-site-association`

This endpoint is used by Apple's Associated Domains functionality to ensure that a given Platform SSO (or other security-related extension) and a given hostname both agree that they can communicate with each other. This server URL lists which applications may communicate with this server and for which purposes, and the app must contain, or be deployed alongside, an MDM profile with an Associated Domains payload listing the server URL. See https://developer.apple.com/documentation/xcode/supporting-associated-domains. If Fleet's Platform SSO-enabled Password Sync feature has not been configured, this will return a 404 error.

> **Note:** Hosts do not communicate with this endpoint directly; instead, they communicate with an Apple CDN, which only occasionally requests data from this endpoint. Hosts cache this information locally for several hours between CDN requests. As such, it may take 6-24 hours for changes to be reflected on a host if this endpoint ever returns different data, and this should be accounted for in future modifications to this endpoint. Finally, Apple's framework requires this endpoint to be served over a publicly-trusted TLS certificate; self-signed certificates are silently rejected.

The `apps` arrays list the `<team_id>.<bundle_id>` identifiers permitted to bind to this hostname as an authentication server (`authsrv:`).

#### Parameters

None.

#### Example

`GET /.well-known/apple-app-site-association`

##### Default response

`Status: 200`

```json
{
  "authsrv": {
    "apps": ["8VBZ3948LU.com.fleetdm.fleet-desktop", "8VBZ3948LU.com.fleetdm.fleet-desktop.pssoextension"]
  }
}
```

