# From a number on a dashboard to a fix in Fleet

*A dashboard that ends in a shrug is a report. These end in a configuration profile, a policy, or a list you can take to a meeting.*

## Key takeaways

- **Every dashboard should end in an action.** The DEX dashboards are built to hand you the next step, not just the finding.
- **Sleep settings ship as a profile.** Pick the timeouts you want and copy a configuration profile or script straight into Fleet.
- **AI policy ships as Fleet policies.** Your decisions on the AI governance dashboard become policies you can add to GitOps.
- **Patching tells you what to fix first.** Patch velocity works out the few changes that would speed up updates the most, from your own data.
- **Lists for the meetings that decide money.** Idle seats become a reclaim list and aging laptops become a refresh shortlist, ready to copy.

<a purpose="cta-button" href="/guides/build-dex-dashboards-with-fleet-and-claude">Turn findings into fixes</a>

Most dashboards stop at the finding. You see a red number, open a ticket, and start over somewhere else to work out what to change. By the time the fix ships, nobody remembers which chart started it.

The DEX dashboards try to close that gap. Wherever a finding has an obvious fix, the dashboard hands it to you.

## Sleep settings ship as a profile

On the Sustainability dashboard, the "Fix sleep settings" panel turns a finding into a file. Pick the sleep and display timeouts you want, in minutes, then copy a macOS configuration profile, a Windows profile, or a Linux script for GNOME.

![Fix sleep settings: pick timeouts, then copy a profile or script](../website/assets/images/articles/12-days-of-dex-sustainability-fix-sleep-settings-1314x480@2x.png)

Add it in Fleet, test it on one computer, and roll it out to the rest.

## AI policy ships as Fleet policies

On the AI governance dashboard, every decision you make becomes something Fleet can enforce. The "Enforce it in Fleet" panel gives you the matching Fleet policies, starting with one that fails whenever an AI agent runs with its permission checks turned off.

![Enforce it in Fleet: policies ready to copy as YAML](../website/assets/images/articles/12-days-of-dex-ai-governance-enforce-it-in-fleet-746x624@2x.png)

Akira Okamoto, director of IT infrastructure at Veeva Systems, described where this is heading at Fleet's Virtual Summit:

<div purpose="attribution-quote">

*Instead of giving that user months to remediate themselves, just try to start applying auto remediations.*

**Akira Okamoto**

Director of IT Infrastructure, Veeva Systems
</div>

Copy the policies as YAML, add them to your GitOps policies file, and automate a script or a ticket when one fails.

## Patching tells you what to fix first

The Patch velocity dashboard ends with "What would speed this up," a short list of changes worked out from your own fleet's data.

<!-- Numbers and screenshots come from the Dec 7, 2026 snapshot of Fleet's Workstations fleet. If you reshoot, re-pull the numbers in the same session. -->
![What would speed this up, worked out from Fleet's own data](../website/assets/images/articles/12-days-of-dex-patch-velocity-what-would-speed-this-up-1354x698@2x.png)

On our own computers, it pointed to five slow computers that averaged 4.1 days to apply updates against 1.3 days for the fleet as a whole, four apps worth updating automatically, and 15 computers holding 46% of all outdated installs. Each line names the fix: follow up with people, automate updates, or get a group of computers up to date.

## Lists for the meetings that decide money

Some fixes aren't settings. They're decisions in a budget or renewal meeting. Software usage groups every app into remove, right-size at renewal, or keep, and the reclaim list copies as CSV. Hardware lifecycle sorts every computer into refresh, repair, investigate, watch, defer, or healthy. Every trend chart has a "Copy as CSV" button for the slide that needs it.

<!-- Captured from the Dec 7, 2026 snapshot with All fleets selected, because the Dec 3 to 6 history recorded every computer as Unassigned and the Workstations view has gaps on those days. -->
![Hardware lifecycle: computers that need action over time, and where the older computers sit by age, processor, and warranty](../website/assets/images/articles/12-days-of-dex-hardware-lifecycle-over-time-1354x1078@2x.png)

## Ship the fix as code

The fixes that last are the ones that live in code. Mohammed Saqr, who manages infrastructure and platform engineering at Block, described his team's rule for managing devices at Fleet's Virtual Summit: "Managing configs through code, and only through code."

Profiles and policies from these dashboards fit straight into that workflow. Commit them to your Fleet GitOps repository, review them in a pull request, and let CI apply them to every computer you manage.

Once a fix ships, you don't need to wait for tomorrow's dashboard to see if it worked. Ask Fleet in Teams or Slack through [Fleet's MCP server](/guides/claude-in-slack-and-teams), for example "Which computers are still failing the new policy?", or check the policy in Fleet.

## Finding, fix, done

The value of a dashboard isn't the chart. It's the change you make because of it. When the fix comes with the finding, the gap between noticing a problem and solving it gets a lot shorter.

## All 12 days

Each article opens one dashboard.

- **Day 1, Dec 7:** [One page that shows how every computer is doing](/articles/dex-overview-one-page-for-every-computer)
- **Day 2, Dec 8:** [Find the software seats nobody opens before your next renewal](/articles/find-software-seats-nobody-opens)
- **Day 3, Dec 9:** [Replace, repair, or leave it alone: refresh laptops by evidence, not age](/articles/replace-repair-or-leave-it-alone)
- **Day 4, Dec 10:** [How many days does an update take to reach every computer?](/articles/how-long-patches-take-to-land)
- **Day 5, Dec 11:** [Every AI tool, MCP server, and risky setting on your computers](/articles/ai-tools-mcp-servers-and-risky-settings)
- **Day 6, Dec 14:** [Which coding agents your teams use, which models they run, and what's allowed](/articles/coding-agents-models-and-ai-policy)
- **Day 7, Dec 15:** [Find the computers that went quiet and the Macs stuck on bad Wi-Fi](/articles/quiet-computers-and-bad-wifi)
- **Day 8, Dec 16:** [How much energy your computers use, and why they won't sleep](/articles/computer-energy-use-and-sleep-settings)
- **Day 9, Dec 17:** [Your policy pass rate on any past day, not just today](/articles/policy-pass-rate-on-any-day)
- **Day 10, Dec 18:** [Before you trust a dashboard, check the data behind it](/articles/check-the-data-behind-your-dashboards)
- **Day 11, Dec 21:** From a number on a dashboard to a fix in Fleet (this article)
- **Day 12, Dec 22:** [How we built nine DEX dashboards without a server, a database, or a BI tool](/articles/how-we-built-dex-dashboards)

## See it live

- **Build your own:** [Build DEX dashboards with Fleet and Claude](/guides/build-dex-dashboards-with-fleet-and-claude) sets up all nine dashboards. [Build DEX dashboards with GitHub Actions](/guides/build-dex-dashboards-with-github-actions) runs the same scripts in a workflow, but there the AI policy decisions don't save.
- **Get a demo:** [Talk to us](/contact) about managing devices as code with Fleet.

*This is day 11 of [12 days of DEXmas](/articles/dex-overview-one-page-for-every-computer). Tomorrow: how we built all of it, and how to build your own.*

<meta name="articleTitle" value="From a number on a dashboard to a fix in Fleet">
<meta name="authorFullName" value="Allen Houchins">
<meta name="authorGitHubUsername" value="allenhouchins">
<meta name="publishedOn" value="2026-12-21">
<meta name="category" value="articles">
<meta name="description" value="Day 11 of 12 days of DEXmas: turn dashboard findings into Fleet configuration profiles, policies, and lists you can act on.">
