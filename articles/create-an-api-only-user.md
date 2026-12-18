# Create an API-only user

Scripts, CI pipelines, and integrations that call the Fleet API should use an API-only user, not a person's account. An API-only user can't sign in to the Fleet UI, and its API token doesn't expire. Automation keeps working when people change roles or leave. This guide covers creating an API-only user in the Fleet UI and with the Fleet REST API.

## Prerequisites

- The global admin role in Fleet. Only global admins can open **Settings > Users**.
- Fleet Premium, to assign the user to specific fleets or limit it to specific API endpoints.
- To use the REST API, an API token for your own account. Select your avatar in the top right, select **My account**, then select **Get API token**.

## Choose the user's access

Give the user only the access its integration needs:

- Role: API-only users can have the same roles as regular users, plus GitOps. Use Observer for read-only reporting and GitOps for `fleetctl gitops` pipelines. See [role-based access](https://fleetdm.com/guides/role-based-access) for what each role can do.
- Fleets: With Fleet Premium, assign the user to specific fleets instead of giving it a global role.
- API endpoints: With Fleet Premium, limit the user to the endpoints its integration calls. If the token leaks, it only works on those endpoints. To see which endpoints you can choose, use [List API endpoints for API-only user permissions](https://fleetdm.com/docs/rest-api/rest-api#list-api-endpoints-for-api-only-user-permissions).

> **Note:** Limiting API endpoints narrows access, but it never grants more than the user's role allows. For example, a fleet admin limited to [Update configuration](https://fleetdm.com/docs/rest-api/rest-api#update-configuration) still gets a `403` response. Only global admins and global GitOps users can use that endpoint.

## Create the user in the Fleet UI

1. Go to **Settings > Users**.
2. Select **Add user**, then select **API-only user**.
3. In **Name**, enter a name that says what uses the token, for example "GitHub Actions GitOps".
4. Set the user's access:
   - With Fleet Premium, under **Permissions**, select **Global user** and choose a **Role**. Or select **Assign to fleet(s)**, then choose each fleet and the user's role on it.
   - With Fleet Free, choose a **Role**.
5. Optional (Fleet Premium): Under **API access**, select **Specific API endpoints**, then select the endpoints the user can call.
6. Select **Add**.
7. Copy the **API key** and store it in your secrets manager, then select **Done**.

> **Warning:** Fleet only shows the API key once. If you lose it, create a new API-only user and delete the old one. See [Rotate an API-only user's token](https://fleetdm.com/guides/rotate-api-only-user-token).

## Create the user with the REST API

Replace `fleet.example.com` with your Fleet server's address, and `<admin_token>` with your own API token.

### Find API endpoints (optional)

To limit the user to specific endpoints (Fleet Premium), find each endpoint's `method` and `path` with [List API endpoints for API-only user permissions](https://fleetdm.com/docs/rest-api/rest-api#list-api-endpoints-for-api-only-user-permissions). This example searches for host endpoints:

```sh
curl "https://fleet.example.com/api/v1/fleet/rest_api?query=hosts" \
  -H "Authorization: Bearer <admin_token>"
```

Use each `method` and `path` exactly as the response shows it, including path parameters like `:id`.

### Create the user

Send the user's name and access to [Create API-only user](https://fleetdm.com/docs/rest-api/rest-api#create-api-only-user). This example creates a global observer:

```sh
curl -X POST "https://fleet.example.com/api/v1/fleet/users/api_only" \
  -H "Authorization: Bearer <admin_token>" \
  -H "Content-Type: application/json" \
  -d '{
    "name": "Inventory export",
    "global_role": "observer"
  }'
```

With Fleet Premium, replace `global_role` with `fleets` to assign fleet roles, and add `api_endpoints` to limit the user's endpoints. This example creates an observer on fleet `2` that can only list hosts and get a host by ID:

```sh
curl -X POST "https://fleet.example.com/api/v1/fleet/users/api_only" \
  -H "Authorization: Bearer <admin_token>" \
  -H "Content-Type: application/json" \
  -d '{
    "name": "Inventory export",
    "fleets": [{ "id": 2, "role": "observer" }],
    "api_endpoints": [
      { "method": "GET", "path": "/api/v1/fleet/hosts" },
      { "method": "GET", "path": "/api/v1/fleet/hosts/:id" }
    ]
  }'
```

> **Note:** Send either `global_role` or `fleets`, not both.

Each Fleet user needs a unique email address, including API-only users. An API-only user can't sign in to the Fleet UI, and its email address is only used to identify it. For example, you can search for it in **Settings > Users** or with the `query` parameter in [List users](https://fleetdm.com/docs/rest-api/rest-api#list-users).

- **To choose the email address**, add `email` to the request body, for example `"email": "inventory-export@example.com"`. Use a valid address that no other user has. If another user already has it, Fleet returns a `409 Conflict` error. If the address isn't valid, Fleet returns a `422` error.
- **If you leave out `email`**, Fleet generates a unique address from your own email address (the user whose token sends the request). It adds a plus sign and 10 random characters before the `@`. For example, if your email address is `admin@example.com`, the new user gets something like `admin+Xk3fQ9zLm2@example.com`.

Choose an address that describes what the user is for, like `ci-gitops@example.com`. It's hard to change later: [Update API-only user](https://fleetdm.com/docs/rest-api/rest-api#update-api-only-user) can't change it. [Update user](https://fleetdm.com/docs/rest-api/rest-api#update-user) can, but the new address only takes effect after someone opens the confirmation link Fleet emails to it.

The response includes the new user's details and its `token`. Copy the token and store it in your secrets manager. Fleet doesn't return it again.

## Verify

Confirm the new token works:

```sh
curl "https://fleet.example.com/api/v1/fleet/me" \
  -H "Authorization: Bearer <new_token>"
```

Fleet returns the new user's details, including its `name` and `"api_only": true`. If you limited the user's API endpoints, this call only works if **Get current user** is in its list. Otherwise, call one of the endpoints you allowed, for example `GET /api/v1/fleet/hosts`.

If Fleet returns an error message instead, check that you copied the whole token.

## Troubleshoot

**The user gets a `403` response from an endpoint**

If the response says `endpoint not permitted for this API-only user`, the endpoint isn't in the user's API endpoint list. Otherwise, the user's role doesn't allow that action. Edit the user in **Settings > Users** and update its role, fleets, or API endpoints.

**Creating the user fails with an `api_endpoints` error**

The `method` and `path` must match an endpoint from [List API endpoints for API-only user permissions](https://fleetdm.com/docs/rest-api/rest-api#list-api-endpoints-for-api-only-user-permissions). An empty `api_endpoints` array isn't allowed. To give the user access to every endpoint, leave `api_endpoints` out.

**The Specific API endpoints option is missing**

It requires Fleet Premium.

## Further reading

- [Rotate an API-only user's token](https://fleetdm.com/guides/rotate-api-only-user-token)
- [Using fleetctl with an API-only user](https://fleetdm.com/guides/fleetctl#using-fleetctl-with-an-api-only-user)
- [Role-based access](https://fleetdm.com/guides/role-based-access)
- [Users REST API reference](https://fleetdm.com/docs/rest-api/rest-api#users)

<meta name="articleTitle" value="Create an API-only user">
<meta name="authorFullName" value="Kitzy">
<meta name="authorGitHubUsername" value="kitzy">
<meta name="category" value="guides">
<meta name="publishedOn" value="2026-12-02">
<meta name="description" value="Create an API-only user for scripts and integrations in the Fleet UI or with the REST API, with only the access it needs.">
