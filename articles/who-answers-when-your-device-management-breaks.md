# Who answers when your device management breaks at 2 a.m.?

*Business-hours support holds up until a production outage lands on a Saturday night. Here's how Fleet's support team, all from IT, covers every priority around the clock on weekdays and P0 and P1 on weekends, and how that compares to Jamf, Iru, Intune, and Workspace ONE.*

## Key takeaways

- **Outages get a person at any hour.** When Fleet is down or badly degraded, Fleet Premium customers reach Fleet's support team 24/7, weekends and holidays included. The response doesn't wait for Monday, because the problem won't.
- **Everyone on the support team comes from IT.** Every person who answers has hands-on experience supporting macOS, Windows, or Linux devices, and Fleet's solutions architects are former client platform engineers. You skip the script and get straight to the logs.
- **Weekdays cover every priority, around the clock.** Monday through Friday, support runs 24 hours a day for everything from outages to how-to questions. On weekends and holidays, on-call coverage handles P0 and P1, and Fleet's handbook spells out which is which.
- **24/7 is included, not an upsell.** Jamf reserves 24/7 for its paid Premium Support Gold tier and up, Iru's round-the-clock channel is AI, and Omnissa limits it to Severity 1. Fleet Premium covers every priority 24/5 and P0 and P1 24/7, with people, at no extra cost.
- **Support happens where you already work.** Every Premium customer gets a shared Slack or Microsoft Teams channel, and email lands in the same tracked queue. A late-night report doesn't disappear into a portal you've never logged into.
- **Open source shortens the path from report to fix.** Support reproduces problems against the same code you run and files issues in a public GitHub repo, so you can follow a fix from triage to merge.

<a purpose="cta-button" href="https://fleetdm.com/contact">Talk to an engineer</a>

Device management is infrastructure. When it works, nobody notices. When it fails, it often fails for everyone at once: an expired Apple Push Notification service (APNs) certificate stops MDM commands to every Apple device, a bad configuration profile lands on thousands of laptops, or the Fleet server stops responding and nothing checks in.

Those failures don't keep business hours, and neither do the teams that depend on device management. A help desk in Singapore, or a hardware refresh scheduled for a Sunday, doesn't care what time it is in California. So the question worth asking any vendor is a simple one: who answers when it breaks at 2 a.m.?

## How coverage works

Fleet Premium support has two modes: every priority around the clock on weekdays, and emergencies around the clock on weekends and holidays.

### Weekdays: every priority, around the clock

Monday through Friday, Fleet's support team covers issues of every priority 24 hours a day. The team spans time zones, so a question posted at 3 a.m. Eastern on a Tuesday lands in someone's workday instead of waiting for California to wake up. That includes P2 issues, where something is getting in the way of normal operation but the business impact is minor, and P3 questions about features, docs, deployments, and how-tos.

### Weekends and holidays: P0 and P1

On weekends and holidays, on-call coverage handles the two severity levels that stop work:

- **P0 (emergency):** your production instance of Fleet is unavailable or completely unusable.
- **P1 (high):** Fleet is highly degraded, with significant business impact.

In practice, that's a Fleet instance that won't load, MDM commands that stop reaching devices, or enrollment failing for every new hire on a refresh day. If an issue like that hits on a Saturday night or a public holiday, someone picks it up then, not on Monday morning. P2 and P3 requests that come in over a weekend are picked up on the next weekday.

That line is deliberate. Keeping weekend coverage focused on P0 and P1 is how it stays fast when it counts. Fleet publishes its [severity definitions and response times](https://fleetdm.com/handbook/company/go-to-market-operations) in its public handbook, so you can read the rules before you ever need them.

## Who answers

Fleet's support team works around the clock on weekdays and stays on call for emergencies on weekends, and every person on it comes from IT. The person on the other end has done your job.

**Customer support engineers (CSEs)** are the people in your Slack or Teams channel, day and night through the workweek. Each one has an IT background: the role calls for hands-on experience supporting macOS, Windows, or Linux devices, plus experience with device management tools like Intune, Jamf Pro, and Workspace ONE. CSEs troubleshoot, reproduce bugs, and work fixes through with Fleet's engineering team.

**Customer solutions architects (CSAs)** step in for architecture decisions, migrations, GitOps workflows, and integrations. Every Fleet CSA is a former client platform engineer.

**Fleet's engineers** are a message away when the fix needs code. For customers whose Fleet instance is hosted by Fleet, infrastructure alarms also page an on-call engineer around the clock, so some incidents are already being worked before anyone reports them.

That background matters most in the first ten minutes of an incident. Someone who has run device management skips the generic checklist and asks for the logs and host details that actually narrow the problem down. And no chatbot sits in front of them: the first reply comes from a person.

## Where you reach support

Every Fleet Premium customer gets a dedicated Slack or Microsoft Teams channel shared with Fleet's support team, and every message in it is tracked as a support request. Email to Fleet support routes into the same queue. For a P0 or P1, post in your channel or use the support contact in your Fleet contract.

This coverage is part of Fleet Premium. Teams on Fleet Free can get help from the community through the channels listed on Fleet's [support page](https://fleetdm.com/support).

## How Fleet's support compares

Every major device management vendor offers some kind of after-hours help. The differences are in what's covered, what it costs, and who answers. Here's what each vendor publishes as of December 2026:

| Vendor | 24/7 coverage | What 24/7 costs | Everything else |
| --- | --- | --- | --- |
| Fleet Premium | P0 and P1 issues | Included | 24/5 for every priority, from a support team that all comes from IT |
| [Jamf](https://www.jamf.com/support/premium/) | All tickets on Premium Support Gold and above | Gold lists at $28,000 a year for commercial customers | Standard support runs weekdays, 8 a.m. to 5 p.m. local in the US and Canada ([hours](https://www.jamf.com/support/technical-support-desk/)) |
| [Iru](https://docs.iru.com/en/iru/iru-support/access-to-iru-support) (formerly Kandji) | Support AI and the knowledge base | Included | Human support engineers work 24/5 |
| [Microsoft Intune](https://www.microsoft.com/microsoft-365/business/microsoft-365-for-business-support-options) | Listed with Standard support | Included; setting your own severity takes a Premier or Unified contract ([details](https://learn.microsoft.com/en-us/intune/get-support)) | Unified is priced as a share of total license spend |
| [Omnissa Workspace ONE](https://techzone.omnissa.com/resource/workspace-one-frequently-asked-questions-faqs) | SaaS Severity 1 incidents | Included | 10/5 coverage for all other incidents |

Each model has its fans. Jamf's Premium tiers add a technical account manager from Gold up and a named support engineer at Platinum, and plenty of Apple-focused teams value that. Microsoft and Omnissa both staff critical incidents around the clock.

But look at what's left out. On Jamf's standard plan, a Saturday outage waits for Monday unless you've paid for Gold. At Iru, the only thing answering at 2 a.m. on a weekend is an AI, and live chat with a person shuts off from December 24 through January 1, though Iru says it still watches email for urgent incidents. Omnissa's round-the-clock line stops at Severity 1. Microsoft will work a critical case at any hour but may downgrade it if you can't stay engaged around the clock, and Omnissa works a Severity 1 case live only as long as you're available.

Fleet's model is simpler. Every priority gets a person around the clock on weekdays, P0 and P1 get one on weekends and holidays, all of it is included with Premium, and the person who answers has done IT work.

## Open source shortens the path to a fix

A support engineer who can read the source doesn't have to guess. Because Fleet is open source, the person working your issue can trace the behavior in the code, reproduce it, and file a GitHub issue you can read and comment on. Critical bugs go straight to Fleet's engineering leadership for priority treatment.

That visibility continues after the incident. Instead of a case number in a portal, you get a public issue you can follow from report to merged fix.

## What customers say

Adam Anklewicz, Manager of IT Endpoint Engineering at Thumbtack, says he posts in his team's shared Slack channel with Fleet and typically has a reply within minutes. His summary: "Their support is huge — it's a big selling point for us."

## Support is part of the whole product experience

Device management is only as dependable as the help behind it at the worst possible moment. When the problem is urgent, Fleet's answer doesn't change with the clock, the day of the week, or the holiday calendar: a person who has done IT work picks up.

## See it live

- **[Get a demo](https://fleetdm.com/contact)** and ask how support would work for your environment.
- **[Compare Fleet Premium](https://fleetdm.com/pricing)** to see what's included.
- **[See all support options](https://fleetdm.com/support)**, including community channels.

<meta name="articleTitle" value="Who answers when your device management breaks at 2 a.m.?">
<meta name="authorFullName" value="Dale Ribeiro">
<meta name="authorGitHubUsername" value="ddribeiro">
<meta name="category" value="articles">
<meta name="publishedOn" value="2026-12-14">
<meta name="description" value="Fleet Premium covers every issue 24/5 and P0 and P1 24/7, with a support team from IT. See how that compares to Jamf, Iru, Intune, and Workspace ONE.">
