# Foreign host vitals: Identity provider (IdP) username, groups, and department

![Import users from IdP to Fleet](../website/assets/images/articles/add-users-from-idp-cover-img-800x400@2x.png)

_Available in Fleet Premium._

Fleet can map an end user's IdP username, groups, department, and [custom attributes](#custom-attributes) to their host(s) in Fleet. Then, you can use these IdP host vitals as [variables in configuration profiles](https://fleetdm.com/guides/fleet-variables) or criteria for [labels](https://fleetdm.com/guides/managing-labels-in-fleet).

> A Fleet user is someone who signs in to the Fleet UI to perform administrative tasks, while an end user is the person assigned to the host.

Fleet supports [Okta](#okta), [Microsoft Active Directory (AD) / Entra ID](#microsoft-entra-id), [Google Workspace](#google-workspace), [authentik](#google-workspace), as well as [any other IdP](#other-idps) that supports the [SCIM (System for Cross-domain Identity Management) protocol](https://scim.cloud/).

Fleet automatically collects IdP host vitals when an [end user authenticates](https://fleetdm.com/guides/setup-experience#require-idp-authentication) during these enrollment scenarios:
- Automatic enrollment for [Apple](https://fleetdm.com/guides/apple-mdm-setup#apple-business-manager-abm) (macOS, iOS, iPadOS) and [Windows](https://fleetdm.com/guides/windows-mdm-setup#automatic-enrollment) hosts.
- Manual enrollment for Apple (macOS, iOS, iPadOS), Android, Windows, and Linux hosts.

Fleet also collects IdP host vitals on Windows hosts that are joined to Microsoft Entra ID and enrolled with Fleet's agent (fleetd) only, for example hosts managed by Intune. These hosts don't go through end user authentication. Learn more in [Entra-joined Windows hosts](#entra-joined-windows-hosts).

You can also manually add/update a host's IdP username on the Host details page. Fleet will then automatically map the username to other IdP vitals.

## Okta

To map users from Okta to hosts in Fleet, we'll do the following steps:

1. [Create application in Okta](#step-1-create-application-in-okta)
2. [Connect Okta to Fleet](#step-2-connect-okta-to-fleet)
3. [Map Okta users and groups to hosts in Fleet](#step-3-map-okta-users-and-groups-to-hosts-in-fleet)

#### Step 1: Create application in Okta

1. Head to Okta admin dashboard.
2. In the main menu, select **Applications > Applications**, then select **Create App Integration**.
3. Select **SAML 2.0** option and select **Next**.
4. On the **General Settings** page, add a friendly **App name** (e.g Fleet SCIM), and select **Next**.
5. On the **SAML Settings** page, add any fully-qualified URL to the **Single sign-on URL** and **Audience URI (SP Entity ID)** fields, and select **Next**.
> Okta requires setting up SAML to set up SCIM. Since we don't need SAML right now, you can set the URL to something arbitrary, e.g `https://example.fleetdm.com`.
6. On the **Feedback** page, provide feedback if you want, and select **Finish**.
7. Select the **General** tab in your newly created app and then select **Edit** in **App Settings**.
8. For **Provisioning**, select **SCIM** and select **Save**.

#### Step 2: Connect Okta to Fleet

1. Select the **Provisioning** tab and then, in **SCIM Connection**, select **Edit**.
2. For the **SCIM connector base URL**, enter `https://<your_fleet_server_url>/api/v1/fleet/scim`.
3. For the **Unique identifier field for users**, enter `userName`.
4. For the **Supported provisioning actions**, select **Push New Users**, **Push Profile Updates**, and **Push Groups**.
5. For the **Authentication Mode**, select **HTTP Header**.
6. [Create a Fleet API-only user](https://fleetdm.com/guides/fleetctl#create-api-only-user) with global admin permissions and access to all [`/scim/*` API endpoints](https://fleetdm.com/docs/rest-api/rest-api#scim).
7. Copy the API token for that user and paste it in Okta's **Authorization** field.
8. Select the **Test Connector Configuration** button. You should see a success message pop up in Okta. You can close this message.
9. In Fleet, head to **Settings > Integrations > User mapping** and verify that Fleet successfully received the request from Okta.
10. Back in Okta, select **Save**.
11. Under the **Provisioning** tab, select **To App** and then select **Edit** in the **Provisioning to App** section. Enable **Create Users**, **Update User Attributes**, **Deactivate Users**, and then select **Save**.
12. On the same page, make sure that `givenName` and `familyName` attributes have Okta values assigned to them. Currently, Fleet requires the `userName`, `givenName`, and `familyName` SCIM attributes. Fleet also supports the `department` attribute, but does not require it. Keep the mappings for any [custom attributes](#custom-attributes) you want in Fleet, like cost center or manager, and remove the rest.

![Okta SCIM attributes mapping](../website/assets/images/articles/okta-scim-attributes-mapping-402x181@2x.png)



#### Step 3: Map Okta users and groups to hosts in Fleet

To send users and groups information to Fleet, you have to assign them to your new SCIM app.

1. In Okta's main menu **Directory > Groups** and then select **Add group**. Name it "Fleet human-device mapping".
2. On the same page, select the **Rules** tab. Select **Add Rule** to create a rule that will assign users to your "Fleet human-device mapping" group.
![Okta group rule](../website/assets/images/articles/okta-scim-group-rules-1000x522@2x.png)
3. After saving your new rule, select **Activate** from the **Actions** menu to populate users into the human-device mapping group.
4. In the Okta main menu, select **Applications > Applications** and select your new SCIM app. Then, select the **Assignments** tab.
5. Select **Assign > Assign to Groups** and then select **Assign** next to the "Fleet human-device mapping" group, then **Save and Go Back**, then **Done**. Now all users that you assigned to the "Fleet human-device mapping" group will be provisioned to Fleet.
6. On the same page, select the **Push Groups** tab. Then, select **Push Groups > Find groups by name** and add all groups that you assigned to "Fleet human-device mapping" group previously (make sure that **Push group memberships immediately** is selected). All groups will be provisioned in Fleet, and Fleet will map those groups to users.

#### Troubleshooting

If you find that identity information (e.g full name or groups) is missing on the host, and the host has an IdP username assigned to it:

1. In Okta, select **Directory > People**, find the affected user, and make sure that it has all the fields required by Fleet (username, first name, and last name).
2. If all required fields are present, then go to **Applications > Applications**, select your app, then go to the **Provisioning** tab and select **To App**. Scroll to the bottom of the page and make sure that `userName`, `givenName`, and `familyName` have a value assigned to them.
3. Otherwise, make sure that all settings from the instructions above were set correctly.

## Microsoft Entra ID

To map users from Entra ID to hosts in Fleet, we'll do the following steps:

1. [Create enterprise application in Entra ID](#step-1-create-enterprise-application-in-entra-id)
2. [Connect Entra ID to Fleet](#step-2-connect-entra-id-to-fleet)
3. [Map Entra users and groups to hosts in Fleet](#step-3-map-entra-users-and-groups-to-hosts-in-fleet)

#### Step 1: Create enterprise application in Entra ID

1. Head to [Microsoft Entra](https://entra.microsoft.com/).
2. In the main menu, select **Applications > Enterprise applications**. Then, select **+ New
   application** and **+Create your own application**.
3. Add a friendly name for the app (e.g. Fleet SCIM), select **Integrate any other application you
   don't find in the gallery (Non-gallery)**, and select **Create**.

#### Step 2: Connect Entra ID to Fleet

1. From the side menu, select **Provisioning**.
2. In **Get started with application provisioning** section, select **Connect your application**.
3. For the **Tenant URL**, enter `https://<your_fleet_server_url>/api/v1/fleet/scim?aadOptscim062020`.
4. [Create a Fleet API-only user](https://fleetdm.com/guides/fleetctl#create-api-only-user) with global admin permissions and access to all [`/scim/*` API endpoints](https://fleetdm.com/docs/rest-api/rest-api#scim), and copy API token for that user. Paste your API token in the **Secret token** field.
5. Select the **Test connection** button. You should see success message.
6. Select **Create** and, after successful creation, you'll be redirected to the overview page.

#### Step 3: Map Entra users and groups to hosts in Fleet

1. From the side menu, select **Attribute mapping** and then select **Provision Microsoft Entra ID Groups**.
![Entra SCIM attributes mapping for groups](../website/assets/images/articles/entra-group-scim-attributes-504x134@2x.png)    
2. Select **Provision Microsoft Entra ID Users**.
3. Ensure that the target attributes `userName`, `givenName`, `familyName`, `department`, `active`, and `externalId` are mapped to **Microsoft Entra ID Attribute**. Currently, Fleet requires the `userName` `givenName`, and `familyName` SCIM attributes. Keep the mappings for any [custom attributes](#custom-attributes) you want in Fleet, like cost center or manager, and delete the rest. Then, elect **Save** and select the close icon in the top right corner.
![Entra SCIM attributes mapping for users](../website/assets/images/articles/entra-user-scim-attributes-480x160@2x.png)  
4. Next, from the side menu, select **Users and groups** , **+ Add user/group**, and **None Selected**.
5. Select the users and groups that you want to map to hosts in Fleet and then select **Assign**. 
6. From the side menu, select **Overview** and select **Start provisioning**.

Fleet supports nested groups in Entra (added in Fleet 4.91.0). When a user belongs to a nested group, Fleet maps the user to that group and all of its parent groups.

> Assign each nested group to your app in step 5, just like a top-level group. Entra won't send a nested group to Fleet just because its parent group is assigned.

If you configured SCIM in Entra before upgrading to Fleet 4.91.0, select **Restart provisioning** on the app's **Overview** page after the upgrade. This tells Entra to resend all users and groups to Fleet, including nested groups.

It might take up to 40 minutes until Microsoft Entra ID sends data to Fleet. To speed this up, you can use the "Provision on demand" option in Microsoft Entra ID.

### Entra-joined Windows hosts

Windows hosts joined to Entra ID that enroll to Fleet with fleetd only (no Fleet MDM) get IdP host vitals without an end user authentication prompt. Fleet reads the user who joined the device to Entra ID from the device and maps it to the matching user provisioned by SCIM.

This requires Fleet Premium and Entra ID connected to Fleet with SCIM, as described in the steps above. The user who joined the device must be assigned to the Fleet application in Entra ID, otherwise no user is shown on the host.

Keep in mind:

- Fleet shows the user who joined the device, not the user currently signed in. If a different user signs in, the host keeps showing the join user until the device is joined again.
- Vitals appear on the host's next detail refresh, up to one hour after enrollment. Select **Refetch** on the Host details page to update them right away.
- If the device leaves Entra ID, or the join user is removed from the Fleet application in Entra ID, the vitals are removed on the next detail refresh. A user that is only deactivated (unassigned in Entra ID) keeps showing until Entra ID deletes it, which happens about 30 days later.
- An IdP username set manually on the Host details page takes precedence. Clearing it brings the join user back on the next detail refresh.
- Hosts enrolled in Fleet MDM don't get vitals from the join user. Their user comes from the MDM enrollment or end user authentication. A join user recorded before the host enrolled is removed on the next detail refresh.
- The join user comes from the device and isn't verified against Entra ID. This is the same level of trust as the Google Chrome profiles that Fleet collects. Use these vitals for labels, not as proof of identity.

## Google Workspace

Google Workspace doesn't support the [SCIM](https://scim.cloud/) standard. Instead, Fleet connects directly to Google Workspace and pulls users, groups, departments, and [custom attributes](#custom-attributes) from the [Admin SDK Directory API](https://developers.google.com/workspace/admin/directory/reference/rest) on a schedule, using a Google Cloud service account with domain-wide delegation.

When a Google Workspace integration is configured, Fleet ignores SCIM requests from other identity providers. Configure either a SCIM integration (Okta, Entra ID, etc.) or Google Workspace, not both.

### Prerequisites

- Google Workspace with super admin access to the [Google Admin console](https://admin.google.com/)
- A Google Cloud project where you can create a service account

### Connect

To map users from Google Workspace to hosts in Fleet, complete the following steps:

1. [Create a service account in Google Cloud](#step-1-create-a-service-account-in-google-cloud)
2. [Authorize the service account via domain-wide delegation](#step-2-authorize-the-service-account-via-domain-wide-delegation)
3. [Connect Google Workspace to Fleet](#step-3-connect-google-workspace-to-fleet)
4. [Map users and groups to hosts in Fleet](#step-4-map-users-and-groups-to-hosts-in-fleet)

#### Step 1: Create a service account in Google Cloud

1. Go to the [Service accounts](https://console.cloud.google.com/iam-admin/serviceaccounts) page in the Google Cloud console.
2. Select or create a project, then select **Create service account**.
3. Enter a name (e.g., "Fleet IdP sync") and select **Create and continue**, then **Done**.
4. Select the new service account, open the **Keys** tab, and select **Add key > Create new key**.
5. Select the **JSON** key type and select **Create** to download the key file. You'll paste its contents into Fleet later.
6. Enable the [Admin SDK API](https://console.cloud.google.com/apis/library/admin.googleapis.com) in the same project as the service account. This is required, and it's easy to miss. If it's not enabled, the sync fails with a 403 `SERVICE_DISABLED` error.

#### Step 2: Authorize the service account via domain-wide delegation

1. In the [Google Admin console](https://admin.google.com/), go to **Security > Access and data control > API controls > Manage Domain Wide Delegation**.
2. Select **Add new**.
3. For **Client ID**, enter the service account's client ID. You can find this as the `client_id` value in the JSON key file.
4. For **OAuth scopes**, enter the following, separated by commas:
   - `https://www.googleapis.com/auth/admin.directory.user.readonly`
   - `https://www.googleapis.com/auth/admin.directory.group.readonly`
   - `https://www.googleapis.com/auth/admin.directory.group.member.readonly`
5. Select **Authorize**.

#### Step 3: Connect Google Workspace to Fleet

1. In Fleet, head to **Settings > Integrations > User mapping**.
2. In the **Google Workspace** section, paste the full contents of the JSON key file into **API key JSON**.
3. For **Primary domain**, enter your Google Workspace primary domain.
4. For **Admin email to impersonate**, enter a Google Workspace admin's email. The service account impersonates this user to read the directory.
5. Select **Save**.

Fleet syncs your directory shortly after you save, and then on a schedule. You can confirm the connection status in the **Identity provider (IdP)** section.

#### Step 4: Map users and groups to hosts in Fleet

Fleet maps each Google Workspace user to a host using the end user's IdP email collected during MDM enrollment. After a host is mapped, its IdP username, groups, and department are available on host details. To verify the mapping, see [Verify connection](#verify-connection) below.

#### Troubleshooting

If the sync fails, check the connection status in **Settings > Integrations > User mapping** and the Fleet server logs for the `google_workspace_sync` cron job.

- **"Admin SDK API has not been used in project ... or it is disabled" (403 `SERVICE_DISABLED`)**: enable the Admin SDK API in the Google Cloud project that owns the service account, not your Google Workspace organization. Open the activation link in the error (it includes the project ID) and select **Enable**. Wait a few minutes, then retry.
- **"unauthorized_client" or "access_denied" (403)**: domain-wide delegation isn't authorized correctly. In the Google Admin console, confirm the **Client ID** matches the service account's unique ID and that all three OAuth scopes are present and spelled exactly as listed in Step 2. Changes can take a few minutes to propagate.
- **"Admin email to impersonate" errors**: the impersonated user must be a real Google Workspace admin with permission to read users and groups.
- **Can't create a service account key ("Organization Policy ... disableServiceAccountKeyCreation")**: your organization enforces a policy that blocks key creation. Create the service account in a Google Cloud project that isn't part of that organization, or ask an Organization Policy Administrator to override the policy. Domain-wide delegation works regardless of which project or organization the service account belongs to.

## Other IdPs

IdPs generally require a Fleet SCIM URL and API token:

- SCIM URL - `https://<your_fleet_server_url>/api/v1/fleet/scim`
- API token - [Create a Fleet API-only user](https://fleetdm.com/guides/fleetctl#create-api-only-user) with global admin permissions and access to all [`/scim/*` API endpoints](https://fleetdm.com/docs/rest-api/rest-api#scim), and copy API token for that user. Paste your API token in the **Secret token** field.

Fleet requires the `userName`, `givenName`, and `familyName` SCIM attributes. Make sure these attributes are correctly mapped in your IdP with `userName` as the unique identifier. Fleet uses the `userName` attribute to map to IdP groups and department.

Fleet also supports the `department` attribute and any [custom attributes](#custom-attributes) you send.

To map groups, configure your IdP to provision (push) them to Fleet.

## Custom attributes

Fleet collects every custom attribute your IdP sends, like cost center or manager. There's nothing to set up in Fleet. To choose which attributes Fleet gets, add or remove them in your IdP:

- **Okta and Microsoft Entra ID:** map the attribute in the Fleet app's attribute mappings. Fleet uses the target attribute's name, without the schema URN (for example, `costCenter`).
- **Google Workspace:** Fleet collects your users' custom attributes (the fields in your custom schemas), named by the field, without the schema's name. Fleet also collects each user's employee ID (`employeeNumber`), cost center (`costCenter`), job title (`title`), manager's email (`manager`), addresses, and phone numbers. If a custom attribute has the same name as one of these, Fleet keeps the built-in one.

Fleet collects addresses and phone numbers as one custom attribute per type and field: `addresses_<type>_<field>` and `phoneNumbers_<type>`. For example, the country of a user's home address is `addresses_home_country`, and their work phone number is `phoneNumbers_work`. Microsoft Entra ID maps a user's country to their home address by default, so it shows as `addresses_home_country`. Fleet doesn't collect entries without a type. If a user has two entries of the same type, Fleet collects the first.

A custom attribute that has several values is stored as one value, separated by commas (for example, `en,pt`).

Fleet doesn't collect:

- Attributes named `password`.
- Attributes with a name or value longer than 255 characters.
- More than 100 custom attributes per user.

Fleet skips these and still collects the user's other attributes.

To see a host's custom attributes, go to the host, and on the **User** card, select **View all**. Custom attributes are listed under **Custom**, separate from the built-in IdP fields. If you change a host's IdP username, Fleet shows that user's custom attributes.

Use a custom attribute as `$FLEET_VAR_HOST_END_USER_IDP_CUSTOM_<NAME>` in scripts and configuration profiles, where `<NAME>` is the attribute's name in uppercase (for example, `$FLEET_VAR_HOST_END_USER_IDP_CUSTOM_COSTCENTER`). Learn more in the [variables guide](https://fleetdm.com/guides/fleet-variables). You can also use it as criteria for a [host vitals label](https://fleetdm.com/guides/managing-labels-in-fleet). A label matches the attribute's whole value, so for an attribute with several values, use the full comma-separated value. In the Fleet UI, only global admins can choose IdP criteria when adding a label.

> Variables and labels are tied to the attribute's name. If you rename an attribute in your IdP (for example, the target attribute in the Fleet app's mapping in Okta), update the profiles, scripts, and labels that use it. Until you do, profiles and scripts that use it fail, with an error that names the attribute your IdP didn't send.

## Verify connection

After following the steps above, you should be able to see the latest requests from your IdP to Fleet if you navigate to **Settings > Integrations > User mapping**. 

To verify that user information is added to a host, go to the host that has an IdP username assigned and verify that **Full name (IdP)**, **Department (IdP)**, **Groups (IdP)** are populated correctly. If your IdP sends custom attributes, select **View all** on the **User** card to verify them.

<meta name="authorGitHubUsername" value="marko-lisica">
<meta name="authorFullName" value="Marko Lisica">
<meta name="publishedOn" value="2025-11-05">
<meta name="articleTitle" value="Foreign vitals: map IdP users to hosts">
<meta name="articleImageUrl" value="../website/assets/images/articles/add-users-from-idp-cover-img-800x400@2x.png">
<meta name="category" value="guides">
