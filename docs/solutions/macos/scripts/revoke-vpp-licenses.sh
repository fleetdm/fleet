#!/bin/sh

# 1. Download the VPP token from Apple Business (AB).
#   a. In ABM, go to Account name in bottom left corner > Preferences > Payments and Billing > Download Content Token and download token for your location.
#   b. Open the downloaded token and copy base64. Paste base64 string instead of '{vpp_token}' in the curl command below.
# 2. Find `adamId` in the App Store app and use it in the assets array in the curl command below.
#   a. It can be retrieved from the app URL (e.g. 1487937127 from https://apps.apple.com/ba/app/craft-write-docs-ai-editing/id1487937127)
# 3. Add the serial numbers of the devices from which you want to revoke licenses to the `serialNumbers` array in the curl command below.
# 4. Check that the license was revoked. Apple revokes licenses in the background, so the response includes an `eventId` instead of the result.
#   a. Copy the `eventId` from the response and run:
#      curl "https://vpp.itunes.apple.com/mdm/v2/status?eventId={event_id}" -H "Authorization: Bearer {vpp_token}"
#   b. Check `eventStatus` in the response:
#      - PENDING: Apple is still revoking the license. Run the command again.
#      - COMPLETE: The license is revoked.
#      - FAILED: The license wasn't revoked. See `failures` for the reason.
# Note: When a license is revoked, it takes some time for that to be reflected in Apple Business.
#
# Script can be used to revoke VPP licenses from all Apple hosts (macOS, iOS, iPadOS).

curl -X POST https://vpp.itunes.apple.com/mdm/v2/assets/disassociate \
-H "Authorization: Bearer {vpp_token}" \
-H "Content-Type: application/json" \
-d '{
    "assets": [
        {
            "adamId": "1091189122",
            "pricingParam": "STDQ"
        }
    ],
    "serialNumbers": [
        "A641592ZDB"
    ]
}'
