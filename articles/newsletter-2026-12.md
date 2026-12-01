# Fleet news: December 2026

Connect Claude, Codex, or Copilot to Fleet with nothing extra to deploy, then see every AI tool installed across your hosts. November brought Fleet 4.95.0 and 4.96.0, and Fleet 5 is planned for December.

## 🚀 What shipped last month

- **Built-in MCP server.** AI tools like Claude, Codex, and Copilot can now look up hosts, run live reports, check policies, and investigate CVEs in Fleet. Connect with an API-only user's token, and the AI tool only gets what that user's role allows. Available in Fleet Premium.
- **AI tools in software inventory.** See the MCP servers, AI skills, and AI CLI tools installed on your hosts. Turn on the **AI tools** filter on the **Software** page, **Host details**, and **My device**. Available in Fleet Premium.
- **Patch deadlines for macOS apps.** Patch Fleet-maintained apps on a schedule that matches your organization's patching rules. If an app is open, Fleet Desktop warns the end user an hour before the deadline and again five minutes before, then updates it.

Also shipped in November: Google conditional access for iPhones, iPads, and Android devices, Okta conditional access for Windows, more than one version of the same App Store app in a fleet, and a required screen lock during Android setup. [See every release](https://fleetdm.com/releases).

## 🗺️ What we plan to ship this month

Fleet 5.0.0 and 5.1.0 are planned for December. These are planned, not promised, and scope changes as each release comes together. Fleet 5 is a major release that removes deprecated API endpoints and YAML keys, so read [Upgrade to Fleet 5](https://fleetdm.com/guides/upgrade-to-fleet-5) before you upgrade.

- **AI-native configuration profile builder.** Describe the Apple or Windows configuration profile you need, and Fleet creates it for you, with no copy and paste or third-party tool.
- **AI sessions on Host details.** See what AI tools did on a host over the last 30 days while you investigate suspicious activity.
- **Windows wipe for repurposing.** Choose whether to wipe a Windows host so you can reissue it without reimaging, or wipe a lost device in a way the end user can't interrupt.

Also on deck: locking Android hosts during offboarding by resetting the PIN, Microsoft Store apps for Windows, Apple TV enrollment, and Go toolchain vulnerabilities from the Go vulnerability database.

Fleet plans releases in the open. The [release planning board](https://github.com/orgs/fleetdm/projects/87/views/10) shows what's queued for the releases after this one.

## 🎓 Upcoming workshops

Fleet workshops are free, run about four hours, and set you on course to becoming a Fleet-certified expert. Seats are limited to about seven per session, so register early.

- **Windows administrator, Las Vegas.** December 9, 10am to 2pm PST. [Register](https://www.eventbrite.com/e/windows-administrator-workshop-las-vegas-tickets-2003975510698)
- **Apple administrator, Raleigh.** December 15, 1pm to 5pm EST. [Register](https://www.eventbrite.com/e/apple-administrator-workshop-raleigh-tickets-2002267524064)
- **Apple administrator, Indianapolis.** December 17, 1pm to 5pm EST. [Register](https://www.eventbrite.com/e/apple-administrator-workshop-indianapolis-tickets-2002268011522)

Don't see your city? [Request a workshop](https://fleetdm.com/contact#gitops) to get hands-on experience and earn your certification.

## 📖 Worth reading

### Articles

- [Fleet accelerates European expansion as digital sovereignty reshapes enterprise IT](https://fleetdm.com/announcements/fleet-accelerates-european-expansion). Fleet is growing in Europe, backed by ISO 27001 certification and a GDPR third-party attestation.
- [Leaving E3 entirely](https://fleetdm.com/articles/leaving-e3-entirely). What it costs a 1,000-person company to leave Microsoft 365 E3 for Fleet, Okta, and Google Workspace, modeled over three years.

### Guides

- [Upgrade to Fleet 5](https://fleetdm.com/guides/upgrade-to-fleet-5). Every breaking change in Fleet 5, grouped by where you use Fleet, and what to update in your GitOps repo, scripts, and integrations.
- [Windows zero touch without Entra or Autopilot](https://fleetdm.com/guides/windows-zero-touch-without-entra-or-autopilot). Sign end users in with your identity provider and install software before their first sign-in, with no Entra ID needed.
- [Roll out changes with deployment rings](https://fleetdm.com/guides/roll-out-changes-with-deployment-rings). Roll out software, configuration profiles, and OS updates in rings, and promote each change one ring at a time.
- Manage [Dell](https://fleetdm.com/guides/manage-dell-pcs-with-fleet), [HP](https://fleetdm.com/guides/manage-hp-pcs-with-fleet), and [Lenovo](https://fleetdm.com/guides/manage-lenovo-pcs-with-fleet) PCs with Fleet. Update the BIOS and lock down BIOS settings on Windows and Linux, no Intune required.

## 💬 From the community

- Missed the Fleet virtual summit? [Watch the recording](https://www.youtube.com/watch?v=-CA-vLlicUc) on YouTube. IT and security leaders talk through infrastructure as code, open source, AI agents, and device management in 2027.
- [Luke Heath](https://www.linkedin.com/in/lukeheath/) [shared a video](https://www.linkedin.com/posts/lukeheath_windows-zero-touch-with-fleet-and-okta-end-ugcPost-7524524154386227201-xnaj/) of zero-touch Windows enrollment with Fleet and Okta.

## 🤝 Community contributions

Fleet is open source, and people outside Fleet helped build it in November.

- [Nathaniel Strauss](https://github.com/nstrauss) added settings to install your bootstrap package when a Mac enrolls manually or migrates from another MDM solution, not only during automatic enrollment. It's available as of Fleet 4.95.0.
- [Dustin Kirkland](https://github.com/dustinkirkland) taught Fleet to recognize Chainguard OS hosts, so they report vitals, software, and accurate disk space and encryption status.
- [Noam](https://github.com/seganom) added Granola and Grok desktop apps to the AI tools Fleet detects on your hosts.

Thanks also to everyone who made their first contribution to Fleet in November: [@ankur512512](https://github.com/ankur512512), [@blakeadmin-def](https://github.com/blakeadmin-def), [@JSONbored](https://github.com/JSONbored), [@mirachadha22](https://github.com/mirachadha22), [@rhoffmanvt](https://github.com/rhoffmanvt), [@ump45nose](https://github.com/ump45nose), [Aariv Patel](https://github.com/draarivpatel-ui), [Aloneangel20](https://github.com/aloneangel45), [Ankit Sridhar](https://github.com/ankitsridhar16), [Dhruv Sachdev](https://github.com/Dhruv-Sachdev1313), [Eugene](https://github.com/eugenefindsbugs), [FuzzArtisan](https://github.com/0x1Adi), [Gary Holtz](https://github.com/garymh), [Guillermo Tosetti](https://github.com/GTosetti), [Ian Isaacson](https://github.com/perkolatte), [Jay singh yadav](https://github.com/jay-yadavv), [John O'Nolan](https://github.com/JohnONolan), [Jonathan Trexler](https://github.com/mellamo), [Kalm GTM](https://github.com/kalmgtm), [LucasKaka](https://github.com/OpenLucasKaka), [Mansur Akhmadi](https://github.com/mansur-akhmadi), [Matt Straub](https://github.com/matthewstraub), [Muhammad Abdullah Butt](https://github.com/1AbdullahButt), [Nikhil Shrivastava](https://github.com/nikhil-304), [Santhi Prakash](https://github.com/santhiprakash), [yoon7](https://github.com/taewonKang1), and [小卡塔克](https://github.com/Goldloli).

[Contribute today](https://fleetdm.com/docs/contributing).

<meta name="articleTitle" value="Fleet news: December 2026">
<meta name="authorFullName" value="Allen Houchins">
<meta name="authorGitHubUsername" value="allenhouchins">
<meta name="publishedOn" value="2026-12-01">
<meta name="category" value="newsletter">
<meta name="description" value="What shipped in Fleet 4.95.0 and 4.96.0, what's planned for Fleet 5, December workshops, and November's best reads.">
<meta name="newsletterIssue" value="2026-12">
<meta name="coversPeriod" value="2026-11">
