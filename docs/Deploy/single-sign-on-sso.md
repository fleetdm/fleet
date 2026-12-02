# Single sign-on (SSO)

Fleet supports [Okta](#okta), [authentik](#authentik), [Google Workspace](#google-workspace), and [Microsoft Active Directory (AD) / Entra ID](https://learn.microsoft.com/en-us/entra/architecture/auth-saml), as well as any other identity provider (IdP) that supports the SAML standard.

To configure SSO, follow steps for your IdP and then complete [Fleet configuration](#fleet-configuration).

> JIT SAML implementation supports just-in-time (JIT) user provisioning, as well as both IdP-initiated login and service-initiated (SP) login.

> If you're configuring SSO for both Fleet users (i.e., IT admins who have access to the Fleet console) and end users (to use with [end user authentication](https://fleetdm.com/guides/end-user-authentication)), then create two separate apps in your IdP. The main differences between them will be the name (your choice on that) and the `callback` URL, listed below.


## Okta

> Okta added a built-in Fleet app and Fleet is testing it internally. Keep in mind that adding push groups will create new fleets. Currently, the best practice is to create a SAML app (instructions below).

Create a new SAML app in Okta:  
1. Name your application and add a logo tile

   ![Step One](https://raw.githubusercontent.com/fleetdm/fleet/main/docs/images/okta-step-1.png)

   You can use the following Fleet logo for your tile:

   ![Logo](https://raw.githubusercontent.com/fleetdm/fleet/main/assets/images/fleet-logo-blue-118x41%402x.png)
2. Configure the SAML settings:
   - The **Single sign-on URL** depends on which connection you're configuring:
     - For Fleet users, use `https://<your_fleet_url>/api/v1/fleet/sso/callback`
     - If you're configuring [Require IdP authentication](https://fleetdm.com/guides/setup-experience#require-idp-authentication), use `https://<your_fleet_url>/api/v1/fleet/mdm/sso/callback`
   - Check **Use this for Recipient URL and Destination URL**
   - **Audience URI (SP Entity ID):** the same unique identifier as you'll use [in Fleet](#fleet-configuration) (e.g., `fleet`).
   - **Name ID Format**: `EmailAddress`  
   - **Application username**: `Email`  

      ![Example Okta IdP Configuration](https://raw.githubusercontent.com/fleetdm/fleet/main/docs/images/okta-idp-setup.png)
      > Note that while setting up the SAML app in Okta, the Entity ID is called "Audience URI (SP Entity ID)", but after the app is set up, Okta labels this as "Audience Restriction".
3. Go to the **Sign On** tab and add the following attribute statements:
   1. **Name:** `displayname`  
      **Expression:** `user.profile.firstName + " " + user.profile.lastName`
   2. If required, set group mapping:  
      **Name:** `FLEET_JIT_USER_ROLE_GLOBAL` or `FLEET_JIT_USER_ROLE_FLEET_<FLEET_ID>` — see [Customization of User Roles](#customization-of-user-roles) for other options  
      **Expression (example):**
    ```
          user.isMemberOf({'group.profile.name': '<fleet_admin_group>', 'operator': 'EXACT'}) ? "admin" :
          user.isMemberOf({'group.profile.name': '<fleet_maintainer_group>', 'operator': 'EXACT'}) ? "maintainer" :
          user.isMemberOf({'group.profile.name': '<fleet_technician_group>', 'operator': 'EXACT'}) ? "technician" :
          user.isMemberOf({'group.profile.name': '<fleet_observer_plus_group>', 'operator': 'EXACT'}) ? "observer_plus" :
          user.isMemberOf({'group.profile.name': '<fleet_observer_group>', 'operator': 'EXACT'}) ? "observer" : null
    ```
4. Copy the metadata URL above on the **Sign On** Tab 
6. Proceed to [Fleet configuration](#fleet-configuration).

## Google Workspace

Create a new SAML app in Google Workspace:

1. Navigate to the [Web and Mobile Apps](https://admin.google.com/ac/apps/unified) section of the Google Workspace dashboard. Click **Add App -> Add custom SAML app**.

  ![The Google Workspace admin dashboard](https://raw.githubusercontent.com/fleetdm/fleet/main/docs/images/google-sso-configuration-step-1.png)

2. Enter "Fleet" for the **App name** and click **Continue**.

  ![Adding a new app to Google Workspace admin dashboard](https://raw.githubusercontent.com/fleetdm/fleet/main/docs/images/google-sso-configuration-step-2.png)

3. Click **Download Metadata**, saving the metadata to your computer. Click **Continue**.

  ![Download metadata](https://raw.githubusercontent.com/fleetdm/fleet/main/docs/images/google-sso-configuration-step-3.png)

4. Configure the **Service provider details**:

    - For Entity ID, use the same unique identifier as you'll use [in Fleet](#fleet-configuration) (e.g., `fleet`).
    - For **Name ID format**, choose `EMAIL`.
    - For **Name ID**, choose `Basic Information > Primary email`.
    - The **ACS URL** depends on which connection you're configuring:
       - For Fleet users, use `https://<your_fleet_url>/api/v1/fleet/sso/callback`
       - If you're configuring [Require IdP authentication](https://fleetdm.com/guides/setup-experience#require-idp-authentication), use `https://<your_fleet_url>/api/v1/fleet/mdm/sso/callback`
    - All other fields can be left blank.
    
    Click **Continue** at the bottom of the page.

  ![Configuring the service provider details in Google Workspace](https://raw.githubusercontent.com/fleetdm/fleet/main/docs/images/google-sso-configuration-step-5.png)

5. Click **Finish**.

  ![Finish configuring the new SAML app in Google Workspace](https://raw.githubusercontent.com/fleetdm/fleet/main/docs/images/google-sso-configuration-step-6.png)

6. Click the down arrow on the **User access** section of the app details page.

  ![The new SAML app's details page in Google Workspace](https://raw.githubusercontent.com/fleetdm/fleet/main/docs/images/google-sso-configuration-step-7.png)

7. Check **ON for everyone**. Click **Save**.

  ![The new SAML app's service status page in Google Workspace](https://raw.githubusercontent.com/fleetdm/fleet/main/docs/images/google-sso-configuration-step-8.png)

9. Proceed to [Fleet configuration](#fleet-configuration).
10. Enable SSO for a test user and try logging in. Note that Google sometimes takes a long time to propagate the SSO configuration, and it can help to try logging in to Fleet with an Incognito/Private window in the browser.

## Entra

Create a new SAML app in Microsoft Entra Admin Center:
1. From the left sidebar, navigate to **Applications > Enterprise Applications**.
2. At the top of the page, click **+ New Application**.
3. On the next page, click **+ Create your own application** and enter the following.
   - For **Input name**, enter `Fleet`.
   - For **What are you looking to do with your application?**, select `Integrate any other application you don't find in the gallery (Non-gallery)`.
   - Click **Create**.
4. In your newly crated Fleet app, select **Single sign-on** from the menu on the left. Then, on the Single sign-on page, select **SAML**.
5. Click the **Edit** button in the (1) Basic SAML Configuration Box.
   - For **Identifier (Entity ID)**, the same unique identifier as you'll use [in Fleet](#fleet-configuration) (e.g., `fleet`).
   - The **Reply URL (Assertion Consumer Service URL)** depends on which connection you're configuring:
     - For Fleet users, use `https://<your_fleet_url>/api/v1/fleet/sso/callback`
     - If you're configuring [Require IdP authentication](https://fleetdm.com/guides/setup-experience#require-idp-authentication), use `https://<your_fleet_url>/api/v1/fleet/mdm/sso/callback`
   - Check **Use this for Recipient URL and Destination URL**
   - Click **Save**.
6. In the **(3) SAML Certificates** box, click the copy button in the **App Federation Metadata Url** field.
 ![The new SAML app's details page in Enta Admin Center](https://raw.githubusercontent.com/fleetdm/fleet/main/docs/images/entra-sso-configuration-step-6.png)
7. Proceed to [Fleet configuration](#fleet-configuration).



## authentik

Fleet can be configured to use authentik as an identity provider. To continue, you will need to have an authentik instance hosted on an HTTPS domain, and an admin account.


1. Log in to authentik and click **Admin interface**.
2. Navigate to **Applications -> Applications** and click **Create with Provider** to create an application and provider pair.
3. Enter "Fleet" for the **App name** and click **Next**.
4. Choose **SAML** as the **Provider Type** and click **Next**.
    - For **Name**, enter "Fleet".
    - For **Authorization flow**, choose `default-provider-authorization-implicit-consent (Authorize Application)`.
    - In the **Protocol settings** section, configure the following:
      - The **Assertion Consumer Service URL** depends on which connection you're configuring:
        - For Fleet users, use `https://<your_fleet_url>/api/v1/fleet/sso/callback`.
        - If you're configuring [Require IdP authentication](https://fleetdm.com/guides/setup-experience#require-idp-authentication), use `https://<your_fleet_url>/api/v1/fleet/mdm/sso/callback`.
      - For **audience**, use `https://<your_fleet_url>`.
    - In the **Advanced protocol settings** section, configure the following:
      - Choose a signing certificate and enable **Sign assertions** and **Sign responses**.
      - For **NameID Property Mapping**, choose `default SAML Mapping: Email`.
      - For **EntityID/Issuer override**, use `authentik`.
      - For **Service Provider Binding**, choose `Post`.
    - Click **Next**.
    - Continue to the **Review and Submit Application** page and click **Submit**.
5. Navigate to **Applications -> Providers** and click on the Fleet provider you just created.
    - In the **Related objects** section, click **Copy Metadata URL** and paste the URL to a text editor for later use.
6. To assign Fleet roles from authentik groups, follow the steps in [Map authentik groups to Fleet roles](#map-authentik-groups-to-fleet-roles-optional). Otherwise, proceed to [Fleet configuration](#fleet-configuration).

### Map authentik groups to Fleet roles (optional)

*Available in Fleet Premium.*

To set a user's Fleet role from their authentik group when they sign in, send the `FLEET_JIT_USER_ROLE_GLOBAL` attribute. This requires **Create user and sync permissions on login** to be turned on in Fleet. Learn more about [just-in-time (JIT) user provisioning](#just-in-time-jit-user-provisioning).

1. In the authentik **Admin interface**, navigate to **Directory -> Groups** and create a group for each role you want to assign (for example, "Fleet Admins" and "Fleet Maintainers"). Add users to these groups.
2. Navigate to **Customization -> Property Mappings** and click **Create**.
3. Choose **SAML Provider Mapping** and click **Next**.
4. Configure the mapping:
    - For **Name**, enter "Fleet global role".
    - For **SAML Attribute Name**, enter `FLEET_JIT_USER_ROLE_GLOBAL`.
    - For **Expression**, enter the following, and click **Finish**:

    ```python
    if ak_is_group_member(request.user, name="Fleet Admins"):
        return "admin"
    if ak_is_group_member(request.user, name="Fleet Maintainers"):
        return "maintainer"
    ```
    The expression returns the first role that matches, so list the highest role first. A user in more than one group is assigned that role.

    Users who can sign in to the application but aren't in any of these groups keep their existing Fleet role, and new users are created as global observers. Removing someone from a group doesn't change their Fleet role. To stop someone from signing in with SSO, remove their access to the application in authentik. To change or remove their account, update it in Fleet. Assigning the application only to these groups means removing someone from them also removes their access.

    > This attribute sets a global role. Users who have a fleet-specific role in Fleet become global users the next time they sign in.
   
6. Navigate to **Applications -> Providers**, click **Edit** on the Fleet provider, and in **Advanced protocol settings**, add the following to **Property Mappings**:
    - **Fleet global role**
    - `authentik default SAML Mapping: Name`, so that Fleet receives the user's full name.
7. Proceed to [Fleet configuration](#fleet-configuration).


## Other IdPs

IdPs generally requires the following information:
  - The **Assertion Consumer Service URL** depends on which connection you're configuring:
     - For Fleet users, use `https://<your_fleet_url>/api/v1/fleet/sso/callback`
     - If you're configuring [Require IdP authentication](https://fleetdm.com/guides/setup-experience#require-idp-authentication), use `https://<your_fleet_url>/api/v1/fleet/mdm/sso/callback``https://<your_fleet_url>/api/v1/fleet/mdm/sso/callback`

- Entity ID - This value is an identifier that you choose. It identifies your Fleet instance as the service provider that issues authorization requests. The value must match the Entity ID that you define in the Fleet SSO configuration. In the other examples, we used `fleet`.

- Name ID Format - The value should be `urn:oasis:names:tc:SAML:1.1:nameid-format:emailAddress`. This may be shortened in the IdP setup to something like `email` or `EmailAddress`.

- Subject Type - `email`.

After supplying the above information, your IdP will generate an issuer URI and metadata that will be used to configure Fleet as a service provider.

## Service provider metadata

Fleet doesn't generate SP metadata XML files. Most major identity providers (like Okta, Microsoft Entra ID, and Google Workspace) work without this file. You can configure SSO by entering Fleet's details directly in your IdP.

If your IdP requires an SP metadata XML file, you can generate one using a third-party tool like [SAMLTool.com's SP Metadata XML Builder](https://www.samltool.com/sp_metadata.php).

You'll need to enter the **Assertion Consumer Service URL**, **Entity ID**, and **Name ID Format** values.

After generating the XML file, upload it to your identity provider according to their documentation.

## Fleet configuration

To configure SSO in Fleet head to **Settings > Integrations > Authentication (SSO) > Fleet users**.

If you're configuring end user authentication head to **Settings > Integrations > Authentication (SSO) > End users**.

- **Identity provider name** - A human-readable name of the IdP. This is rendered on the login page.

- **Entity ID** - A URI that identifies your Fleet instance as the issuer of authorization requests (e.g., `fleet`). This must match the Entity ID configured with the IdP.

- **Metadata URL** - Obtain this value from your IdP. and is used by Fleet to
  issue authorization requests to the IdP.

- **Metadata** - If the IdP does not provide a metadata URL, the metadata must
  be obtained from the IdP and entered.

  ![Example SSO Configuration](https://raw.githubusercontent.com/fleetdm/fleet/main/docs/images/sso-setup.png)

## Just-in-time (JIT) user provisioning

`Applies only to Fleet Premium`

Fleet can automatically create users using just-in-time (JIT) provisioning. To enable this, go to **Settings > Integrations > Authentication (SSO) > Fleet users** and check **Create user and sync permissions on login**.

When enabled, Fleet will automatically create an account when a user logs in for the first time with the configured SSO. The new account's email and full name are copied from the user data in the SSO response.

By default, accounts created via JIT provisioning are assigned the [global observer role](https://fleetdm.com/docs/using-fleet/permissions). To assign different roles for accounts created via JIT provisioning, see [customization of user roles](#customization-of-user-roles) below. Fleet will assign role updates everytime a user logs in.

For this to work correctly make sure that:

- Your IdP is configured to send the user email as the Name ID (instructions for configuring different providers are detailed below)
- Your IdP sends the full name of the user as an attribute with any of the following names (if this value is not provided, Fleet will fall back to the user email)
  - `name`
  - `displayname`
  - `cn`
  - `urn:oid:2.5.4.3`
  - `http://schemas.xmlsoap.org/ws/2005/05/identity/claims/name`

### Customization of user roles

> **Note:** This feature requires setting `sso_settings.enable_jit_provisioning` to `true`.

Users created via JIT provisioning can be assigned Fleet roles using SAML custom attributes that are sent by the IdP in `SAMLResponse`s during login.
Fleet will attempt to parse SAML custom attributes with the following format:
- `FLEET_JIT_USER_ROLE_GLOBAL`: Specifies the global role to use when creating the user.
- `FLEET_JIT_USER_ROLE_FLEET_<FLEET_ID>`: Specifies fleet-level role for fleet with ID `<FLEET_ID>` to use when creating the user.

Currently supported values for the above attributes are: `admin`, `maintainer`, `observer`, `observer_plus`, `technician` and `null`.
A role attribute with value `null` will be ignored by Fleet. (This is to support limitations on some IdPs which do not allow you to choose what keys are sent to Fleet when creating a new user.)
Attribute values that are empty, whitespace-only, or omit the `<saml:AttributeValue>` element entirely are also treated as `null` and ignored.
SAML supports multi-valued attributes, Fleet will always use the last value.

NOTE: Setting both `FLEET_JIT_USER_ROLE_GLOBAL` and `FLEET_JIT_USER_ROLE_FLEET_<FLEET_ID>` will cause an error during login as users cannot be both global users and belong to fleets.

Following is the behavior that will take place on every SSO login:

If the account does not exist then:
  - If the `SAMLResponse` has any role attributes then those will be used to set the account roles.
  - If the `SAMLResponse` does not have any role attributes set, then Fleet will default to use the `Global Observer` role.

If the account already exists:
  - If the `SAMLResponse` has any role attributes then those will be used to update the account roles.
  - If the `SAMLResponse` does not have any role attributes set, no role change is attempted.

Here's a `SAMLResponse` sample to set the role of SSO users to Global `admin`:

```xml
[...]
<saml2:Assertion ID="id16311976805446352575023709" IssueInstant="2023-02-27T17:41:53.505Z" Version="2.0" xmlns:saml2="urn:oasis:names:tc:SAML:2.0:assertion" xmlns:xs="http://www.w3.org/2001/XMLSchema">
  <saml2:Issuer Format="urn:oasis:names:tc:SAML:2.0:nameid-format:entity" xmlns:saml2="urn:oasis:names:tc:SAML:2.0:assertion">http://www.okta.com/exk8glknbnr9Lpdkl5d7</saml2:Issuer>
  [...]
  <saml2:Subject xmlns:saml2="urn:oasis:names:tc:SAML:2.0:assertion">
    <saml2:NameID Format="urn:oasis:names:tc:SAML:1.1:nameid-format:emailAddress">bar@foo.example.com</saml2:NameID>
    <saml2:SubjectConfirmation Method="urn:oasis:names:tc:SAML:2.0:cm:bearer">
      <saml2:SubjectConfirmationData InResponseTo="id1Juy6Mx2IHYxLwsi" NotOnOrAfter="2023-02-27T17:46:53.506Z" Recipient="https://foo.example.com/api/v1/fleet/sso/callback"/>
    </saml2:SubjectConfirmation>
  </saml2:Subject>
  [...]
  <saml2:AttributeStatement xmlns:saml2="urn:oasis:names:tc:SAML:2.0:assertion">
    <saml2:Attribute Name="FLEET_JIT_USER_ROLE_GLOBAL" NameFormat="urn:oasis:names:tc:SAML:2.0:attrname-format:unspecified">
      <saml2:AttributeValue xmlns:xs="http://www.w3.org/2001/XMLSchema" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xsi:type="xs:string">admin</saml2:AttributeValue>
    </saml2:Attribute>
  </saml2:AttributeStatement>
</saml2:Assertion>
[...]
```

Here's a `SAMLResponse` sample to set the role of SSO users to `observer` in fleet with ID `1` and `maintainer` in fleet with ID `2`:

```xml
[...]
<saml2:Assertion ID="id16311976805446352575023709" IssueInstant="2023-02-27T17:41:53.505Z" Version="2.0" xmlns:saml2="urn:oasis:names:tc:SAML:2.0:assertion" xmlns:xs="http://www.w3.org/2001/XMLSchema">
  <saml2:Issuer Format="urn:oasis:names:tc:SAML:2.0:nameid-format:entity" xmlns:saml2="urn:oasis:names:tc:SAML:2.0:assertion">http://www.okta.com/exk8glknbnr9Lpdkl5d7</saml2:Issuer>
  [...]
  <saml2:Subject xmlns:saml2="urn:oasis:names:tc:SAML:2.0:assertion">
    <saml2:NameID Format="urn:oasis:names:tc:SAML:1.1:nameid-format:emailAddress">bar@foo.example.com</saml2:NameID>
    <saml2:SubjectConfirmation Method="urn:oasis:names:tc:SAML:2.0:cm:bearer">
      <saml2:SubjectConfirmationData InResponseTo="id1Juy6Mx2IHYxLwsi" NotOnOrAfter="2023-02-27T17:46:53.506Z" Recipient="https://foo.example.com/api/v1/fleet/sso/callback"/>
    </saml2:SubjectConfirmation>
  </saml2:Subject>
  [...]
  <saml2:AttributeStatement xmlns:saml2="urn:oasis:names:tc:SAML:2.0:assertion">
    <saml2:Attribute Name="FLEET_JIT_USER_ROLE_FLEET_1" NameFormat="urn:oasis:names:tc:SAML:2.0:attrname-format:unspecified">
      <saml2:AttributeValue xmlns:xs="http://www.w3.org/2001/XMLSchema" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xsi:type="xs:string">observer</saml2:AttributeValue>
    </saml2:Attribute>
    <saml2:Attribute Name="FLEET_JIT_USER_ROLE_FLEET_2" NameFormat="urn:oasis:names:tc:SAML:2.0:attrname-format:unspecified">
      <saml2:AttributeValue xmlns:xs="http://www.w3.org/2001/XMLSchema" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xsi:type="xs:string">maintainer</saml2:AttributeValue>
    </saml2:Attribute>
  </saml2:AttributeStatement>
</saml2:Assertion>
[...]
```

Each IdP will have its own way of setting these SAML custom attributes, here are instructions for how to set it for Okta: https://support.okta.com/help/s/article/How-to-define-and-configure-a-custom-SAML-attribute-statement?language=en_US.


## Automatically deprovision Fleet users

When SCIM is configured with your IdP, Fleet automatically deletes a user's Fleet account when the user is deleted or deactivated in the IdP.

To configure SCIM, follow the steps to connect your IdP to Fleet in the [foreign vitals guide](https://fleetdm.com/guides/foreign-vitals-map-idp-users-to-hosts) (for example, [Okta](https://fleetdm.com/guides/foreign-vitals-map-idp-users-to-hosts#step-2-connect-okta-to-fleet)). The same SCIM connection is used to map IdP users to hosts and to deprovision Fleet users.

Fleet requires the `userName`, `email`, `givenName`, and `familyName` attributes to be mapped from your IdP for Fleet users. In Okta, these are typically mapped from `userName`, `user.email`, `user.firstName`, and `user.lastName` respectively.

If the user is later reactivated in the IdP, Fleet will automatically recreate the account on the user’s next SSO login, as long as **Create user and sync permissions on login** in **Settings > Integrations > Authentication (SSO)** is enabled.

No manual intervention is required. This applies only to SSO-authenticated users. API-only and password-authenticated users are not affected.

Fleet deletes the account instead of marking it inactive. Fleet has no deactivated user state, so a deprovisioned user no longer appears in **Settings > Users** or in the response from the [list users](https://fleetdm.com/docs/rest-api/rest-api#list-users) endpoint.

Fleet records each deprovisioning as a `deleted_user` activity in the [audit log](https://fleetdm.com/docs/using-fleet/audit-logs). Fleet is the author of this activity, not the admin who configured SCIM.

Using a compliance tool that reviews access by reading Fleet's user list? Treat a user's absence from the list as deprovisioning. The audit log has the record of when it happened.


## Email two-factor authentication (2FA)

If you have a "break glass" Fleet user account that's used to login to Fleet when your identify provider (IdP) goes down, you can enable email 2FA, also known as multi-factor authentication (MFA), for this user. For all other users, the best practice is to enable single-sign on (SSO). Then, you can enforce any 2FA method supported by your IdP (i.e. authenticator app, security key, etc.).

Users with email 2FA enabled will get this email when they login to Fleet:

![Example two-factor authentication (2FA) email](https://raw.githubusercontent.com/fleetdm/fleet/main/docs/images/email-two-factor-authentication-576x638@2x.png)

You can't edit the authentication method for your currently logged-in user. To enable email 2FA for a user, login with a different user who has the admin role and head to **Settings > Users**.

<meta name="title" value="Single sign-on (SSO)">
<meta name="pageOrderInSection" value="200">
<meta name="description" value="Learn how to configure single sign-on (SSO)">
<meta name="keywordsForDocsearch" value="azure ad, just-in-time provisioning, deprovision users">
