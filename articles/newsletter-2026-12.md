# Fleet news: December 2026

The year is winding down, but Fleet isn't! November brought Fleet 4.95.0 and 4.96.0, with a built-in MCP server and a new way to see the AI tools on your hosts. Fleet 5 is planned for December, so let's dig in!

## 🚀 What shipped last month

- **Built-in MCP server.** Ask Claude, Codex, or Copilot about your hosts, policies, and vulnerabilities, and get answers straight from Fleet. AI tools connect with an API-only user's token, so they only see what that user's role allows.
- **AI tools in software inventory.** See the MCP servers, AI skills, and AI command-line tools installed across your hosts. Turn on the **AI tools** filter on the **Software** page, **Host details**, or **My device**.
- **Patch deadlines for macOS apps.** Patch Fleet-maintained apps on a schedule that fits your organization's patching rules. If an app is open, Fleet Desktop gives the end user a heads-up an hour before the deadline and again five minutes before, so nobody loses unsaved work.

Also shipped in November: Google conditional access for iPhones, iPads, and Android devices, Okta conditional access for Windows, multiple versions of the same App Store app in a fleet, and a required screen lock during Android setup. [See every release](https://fleetdm.com/releases).

## 🗺️ What we plan to ship this month

Fleet 5.0.0 and 5.1.0 are planned for December. These are planned, not promised, and scope changes as each release comes together. Fleet 5 is a major release that removes deprecated API endpoints and YAML keys, so give [Upgrade to Fleet 5](https://fleetdm.com/guides/upgrade-to-fleet-5) a read before you upgrade.

- **AI-native configuration profile builder.** Describe the Apple or Windows configuration profile you need, and Fleet builds it for you.
- **AI sessions on Host details.** See what AI tools did on a host over the last 30 days when you're investigating suspicious activity.
- **Windows wipe for repurposing.** Wipe a Windows host and hand it to someone new without reimaging, or wipe a lost device in a way the end user can't interrupt.

Also on deck: locking Android hosts during offboarding by resetting the PIN, Microsoft Store apps for Windows, Apple TV enrollment, and Go toolchain vulnerabilities from the Go vulnerability database.

Want to see how these are coming along? We plan everything in the open. Bookmark our [release planning board](https://github.com/orgs/fleetdm/projects/87/views/10) to keep an eye on the queue and join the discussion.

## 🎓 Upcoming workshops

Fleet workshops are free, run about four hours, and set you on course to becoming a Fleet-certified expert. Seats are limited, so register early.

- **Windows administrator, Las Vegas.** December 9, 10am to 2pm PST. [Register](https://www.eventbrite.com/e/windows-administrator-workshop-las-vegas-tickets-2003975510698)
- **Apple administrator, Raleigh.** December 15, 1pm to 5pm EST. [Register](https://www.eventbrite.com/e/apple-administrator-workshop-raleigh-tickets-2002267524064)
- **Apple administrator, Indianapolis.** December 17, 1pm to 5pm EST. [Register](https://www.eventbrite.com/e/apple-administrator-workshop-indianapolis-tickets-2002268011522)

Don't see your city? [Request a workshop](https://fleetdm.com/contact#gitops) to get hands-on experience and earn your certification.

## 📖 Worth reading

### Articles

- [Fleet accelerates European expansion as digital sovereignty reshapes enterprise IT](https://fleetdm.com/announcements/fleet-accelerates-european-expansion). Fleet is growing in Europe, with ISO 27001 certification and a GDPR third-party attestation to back it up.
- [Leaving E3 entirely](https://fleetdm.com/articles/leaving-e3-entirely). What would it cost a 1,000-person company to swap Microsoft 365 E3 for Fleet, Okta, and Google Workspace? We ran the numbers over three years.

### Guides

- [Upgrade to Fleet 5](https://fleetdm.com/guides/upgrade-to-fleet-5). Everything that changes in Fleet 5, and what to update in your GitOps repo, scripts, and integrations before you upgrade.
- [Windows zero touch without Entra or Autopilot](https://fleetdm.com/guides/windows-zero-touch-without-entra-or-autopilot). End users sign in with your identity provider, and their software installs before their first sign-in. No Entra ID required.
- [Roll out changes with deployment rings](https://fleetdm.com/guides/roll-out-changes-with-deployment-rings). Test software, configuration profiles, and OS updates on a small group first, then promote each change one ring at a time.
- Manage [Dell](https://fleetdm.com/guides/manage-dell-pcs-with-fleet), [HP](https://fleetdm.com/guides/manage-hp-pcs-with-fleet), and [Lenovo](https://fleetdm.com/guides/manage-lenovo-pcs-with-fleet) PCs with Fleet. Update the BIOS and lock down BIOS settings on Windows and Linux, no Intune required.

## 💬 From the community

- Missed the Fleet virtual summit? [Watch the recording](https://www.youtube.com/watch?v=-CA-vLlicUc) on YouTube. IT and security leaders talk infrastructure as code, open source, AI agents, and where device management is headed in 2027.
- [Luke Heath](https://www.linkedin.com/in/lukeheath/) [shared a video](https://www.linkedin.com/posts/lukeheath_windows-zero-touch-with-fleet-and-okta-end-ugcPost-7524524154386227201-xnaj/) of zero-touch Windows enrollment with Fleet and Okta.

## 🤝 Community contributions

We're grateful for the Fleet community! Fleet is open source, and every month people outside Fleet help make it better. Want in? [Start contributing](https://fleetdm.com/docs/contributing) and your name could be here next month.

- [Nathaniel Strauss](https://github.com/nstrauss) made it possible to install your bootstrap package when a Mac enrolls manually or migrates from another MDM solution, not only during automatic enrollment. It's available as of Fleet 4.95.0.
- [Dustin Kirkland](https://github.com/dustinkirkland) taught Fleet to recognize Chainguard OS hosts, so they report vitals, software, and accurate disk space and encryption status.
- [Noam](https://github.com/seganom) added Granola and Grok to the AI tools Fleet finds on your hosts.

Thank you to November's top first-time contributors: [Jay singh yadav](https://github.com/jay-yadavv) (3 merged PRs) and [Mansur Akhmadi](https://github.com/mansur-akhmadi) (2). Thanks to everyone else who made their first contribution too!

Thank you all!

That's a wrap for 2026. Happy holidays from all of us at Fleet, and we'll see you in the new year!

<meta name="articleTitle" value="Fleet news: December 2026">
<meta name="authorFullName" value="Allen Houchins">
<meta name="authorGitHubUsername" value="allenhouchins">
<meta name="publishedOn" value="2026-12-01">
<meta name="category" value="newsletter">
<meta name="description" value="What shipped in Fleet 4.95.0 and 4.96.0, what's planned for Fleet 5, December workshops, and November's best reads.">
<meta name="newsletterIssue" value="2026-12">
<meta name="coversPeriod" value="2026-11">
