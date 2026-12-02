# Client platform engineering is over

*Ten years ago I told a room full of Mac admins that imaging was dead. This is my next call: the job of hand-building device configuration is going the same way, and what replaces it is architecture.*

## Key takeaways

- **Calls like this sound wrong until they don't.** Imaging macOS went from standard practice to a curiosity in a few years. Hand-built device configuration is on the same path, and the timeline is shorter.
- **The config was never the job, it was the cost of doing the job.** AI now drafts profiles, scripts, policies, and packaging in minutes. The hours that used to go into authoring are going away, whether teams plan for it or not.
- **Think like an architect, not an engineer.** The work that's left is deciding what should be true about your fleet, why, and how the pieces fit. That's a design job, and it's the one skill AI can't do for you.
- **Your system is bigger than your devices.** A device is one part of a system that includes your identity provider, conditional access, certificates, and your security team's detections. Teams that only know how to engineer device config are doing the part AI is replacing.
- **AI-native device management runs on guardrails, not perfection.** AI makes mistakes, and so do people. Config in Git, human review, staged rollouts, and one-commit rollbacks keep the blast radius small no matter who got it wrong.
- **Start moving now.** The teams building these habits today will be designing systems while everyone else is still clicking.

<a purpose="cta-button" href="https://fleetdm.com/infrastructure-as-code">See config-as-code in Fleet</a>

Ten years ago, I stood on a stage at the Penn State MacAdmins conference and told the room that imaging macOS was dead. A lot of people told me I was wrong. Some of them were polite about it. Imaging was how you built a Mac, and it had been for as long as most of us had been doing the job.

Today, nobody images macOS. I'm not saying that to take a victory lap. I'm saying it because I'm about to make another call, and I'd like you to take it seriously this time. Client platform engineering, as we've practiced it, is over. What replaces it is client platform architecture, driven by AI-native device management.

## Imaging didn't die because it was bad

Imaging was a good solution to the problem we had. Build a golden master, capture it, lay it down on every new Mac. It was fast, repeatable, and it gave admins complete control over what landed on the disk.

It died because the platform moved out from under it. Apple pushed device enrollment and MDM as the supported way to configure a Mac. Then the hardware and the operating system made monolithic imaging harder every year, until on Apple silicon it stopped being a realistic option at all.

The admins who adapted didn't lose their jobs. They lost a craft. The skill of building the perfect image stopped mattering, and the skills that mattered instead were understanding enrollment, profiles, and what Apple was going to do next. The people who clung to imaging spent years fighting the platform. The people who let it go spent those years learning the thing that replaced it.

That's the pattern I want you to notice, because it's happening again.

## The config was always the expensive part

Look at what a client platform engineer spends a week doing. Writing a configuration profile. Tracking down the right key for a Windows CSP. Scripting an install that won't hang when it runs as SYSTEM. Packaging an app, writing the detection logic, writing the uninstall. Building a policy to check that the thing you deployed is configured the way you meant.

That work was never the point. It was the toll you paid to get a fleet into the state you wanted. And AI is collapsing that toll.

I see it in my own work. I recently spent three days on site with a customer, and by the time I left, they had an entire deployment ready to go. A couple of years ago, that would have easily been a month or more of work. I didn't get smarter. The authoring got cheap.

That only works when your configuration lives somewhere AI can read and write. Against a Git repository of consistent, structured config, an AI tool can learn the conventions you already use and open a pull request that fits them. Against a GUI console, it has nothing to work with. I've written about this in more depth in [Why AI-powered device management requires GitOps](https://fleetdm.com/articles/why-ai-powered-device-management-requires-gitops), and about what it's doing to the job market in [AI isn't just replacing jobs, it's rewriting the job description](https://fleetdm.com/articles/ai-rewriting-the-job-description).

When authoring is nearly free, the person whose value is authoring is in the same spot as the admin whose value was building the perfect image.

## Stop thinking like an engineer

We need to stop thinking like engineers and start thinking like architects.

An engineer's question is "how do I build this?" How do I write this profile, script this fix, package this app. AI answers that question now, and it answers it fast.

An architect's question is "what should be true, and why?" Which devices need this control, and what breaks if they don't have it? What happens to an end user's morning when this policy fails? Who owns the exception process? What's the blast radius if this change is wrong, and how do we roll it back?

Building architects don't lay bricks. They understand loads, codes, how the plumbing and the electrical interact, and what the people inside the building need from it. They make the decisions that the rest of the work flows from, and they review the work against those decisions.

That's the job now. You describe intent clearly enough that an AI tool can draft the change. You review the draft with enough understanding of the whole system to catch the output that's technically correct and operationally wrong. AI is good at syntax. It's not good at knowing that the finance team closes the books on the last business day of the month and can't take a reboot that week. You are.

## Your system is bigger than your devices

You can't architect a system you only see part of. For most client platform teams, the part they see is the device. That's not enough anymore.

Consider one question: should this laptop be allowed to reach your payroll system right now? Answering it touches your device management (is the disk encrypted, is the OS patched, is the device managed at all), your identity provider (who is this user, and what are they allowed to access), conditional access (what happens when a device falls out of compliance), and your security team (is there anything on this device that shouldn't be). The device is one input. The decision happens across the whole system.

This is already how good device management works. In Fleet, a policy that checks a device's posture can feed [conditional access](https://fleetdm.com/guides/conditional-access) with Okta or Microsoft Entra, so a device that fails a critical policy is blocked from signing in to protected apps until it's fixed. Enrollment can require [end user authentication](https://fleetdm.com/guides/end-user-authentication) against your identity provider. Device data and policy results flow out to the logging and security tools your team already uses.

Each of those connections is a design decision. Which policies should gate access, and which should only notify? What's the remediation path when a user gets blocked at 8am before a customer call? Does your security team's detection logic agree with your compliance policies, or are they checking for different things? Nobody answers those by writing a better YAML file. You answer them by understanding how devices, identity, and security fit together, and designing for it.

I don't think the outlook is gentle for teams that only know how to engineer device configuration. That's the part of the job AI already does well, and it's getting better every month. Those teams won't end up taking requirements from the people who understand the whole system. They'll be replaced by AI.

## What AI-native device management looks like

AI-native doesn't mean AI is in charge. It means the workflow is built so AI can do the authoring and people can do the deciding.

In practice, that looks like a few things working together. Your configuration lives in Git as the source of truth, so every change is a pull request with a diff, a reviewer, and a history. AI tools can read live state from your devices, so they're drafting changes against what's real rather than what someone remembers. Fleet's [MCP server](https://fleetdm.com/guides/fleet-mcp) lets tools like Claude, Copilot, and Cursor look up hosts, check policies, and run reports directly. And the same AI tool can take a request from chat and come back with a pull request against your GitOps repository, ready for a human to review. The [Connect your AI tool to Fleet](https://fleetdm.com/guides/connect-your-ai-tool-to-fleet) guide walks through setting that up.

AI isn't perfect. In my experience, it's more accurate than I am building config by hand, but it still gets things wrong, and so do I. That's why the guardrails matter more than who wrote the change. Every change goes through a pull request, so a person reviews it before it lands. Changes can go to a [staging fleet](https://fleetdm.com/guides/set-up-gitops-for-staging-and-production) before production, so a mistake hits a handful of hosts instead of every laptop in the company. And because Git holds the history, [rolling back](https://fleetdm.com/guides/revert-a-bad-change-in-gitops) means reverting a commit, not reconstructing what someone clicked.

That review step is where the architect lives. A workflow where every change is reviewable, reversible, and attributable is what lets you move faster without betting the fleet on a single edit, whether a person or an AI wrote it.

## What to do about it

If you're a client platform engineer reading this and feeling a little defensive, I get it. I got the same reaction ten years ago. Here's where I'd put your energy.

Get your configuration into code. If it lives in a console, AI can't help you, and you can't review changes the way an architect needs to.

Learn the systems next to yours. Spend real time with your identity provider and your security team's tooling. Understand how conditional access decisions get made and where device data ends up.

Practice writing intent instead of config. Describe what should be true, for which devices, and why. Then let AI draft the change and review it hard.

Treat review as the core skill. Reading a diff and knowing whether it's right for your environment is the work that holds its value.

## Calling the shot

Imaging didn't die because I gave a talk about it. It died because the platform changed, and the people who saw it early had a few years' head start on everyone else.

The same thing is happening now, only faster. Hand-building device configuration has turned into a commodity. Admins who clung to imaging got years to fight the platform before it won. Teams that keep defining themselves by hand-built config won't get that long. AI is already doing their work, and the role is going with it. The teams that move up a level, designing how devices, identity, and security work together and letting AI do the building, will be the ones still around to shape how their organizations run.

Client platform engineering is over. Client platform architecture is what comes next. Last time, I was right, and it took the industry the better part of a decade to catch up. This one is moving a lot faster. I'll see you in three years.

## See it live

Start with [Connect your AI tool to Fleet](https://fleetdm.com/guides/connect-your-ai-tool-to-fleet) to put AI to work against your own devices.

- **Get a demo:** See how Fleet connects device management, identity, and security. [Talk to us](https://fleetdm.com/contact).
- **Join a GitOps training session:** Learn the config-as-code workflow that AI-native device management runs on. [Sign up](https://fleetdm.com/gitops-workshop).

<meta name="articleTitle" value="Client platform engineering is over">
<meta name="authorFullName" value="Kitzy">
<meta name="authorGitHubUsername" value="kitzy">
<meta name="publishedOn" value="YYYY-MM-DD">
<meta name="description" value="AI is making hand-built device config obsolete. The future of client platform teams is architecture across devices, identity, and security.">
<meta name="category" value="articles">
