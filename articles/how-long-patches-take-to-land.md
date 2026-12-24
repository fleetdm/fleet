# How many days does an update take to reach every computer?

*Most patch reports show who's behind today. This one also times how long each release took to land.*

## Key takeaways

- **Know your real patch speed.** The Patch velocity dashboard starts the clock when Apple or Microsoft ships an update and stops it when each computer reports the new version.
- **The target comes from outside your fleet.** The newest macOS comes from SOFA, Windows builds from Microsoft's Security Update Guide, and apps from your patch policies, so "up to date" means up to date with the world.
- **See where coverage stands right now.** On Fleet's own work computers, 77% of app installs run the newest version and 84% of OS installs are on the latest update for their release.
- **Find the computers dragging the tail.** A short list shows the few computers behind on the most apps or slowest to apply updates, usually from offline stretches or delayed restarts.
- **It errs slow, never fast.** Only computers seen completing an update are timed, so the real picture is never better than the one you're shown.

<a purpose="cta-button" href="/guides/build-dex-dashboards-with-fleet-and-claude">Time your next rollout</a>

Ask how patching is going and most teams can tell you who's behind right now. Far fewer can tell you how long the last macOS update took to reach 90% of their computers, or which apps always lag.

That second number is the one that matters when a serious vulnerability lands. Fleet already collects every version on every computer. The Patch velocity dashboard turns it into a clock.

## "Who's behind" isn't enough

A snapshot of who's behind hides the pattern underneath it. A fleet that's 95% current on a Tuesday might have taken three weeks to get there, and the next urgent fix will take three weeks too.

Akira Okamoto, director of IT infrastructure at Veeva Systems, described the gap at Fleet's Virtual Summit:

<div purpose="attribution-quote">

*In the past, we've lacked the transparency on what devices are running end-of-life software or haven't been patching.*

**Akira Okamoto**

Director of IT Infrastructure, Veeva Systems
</div>

## Where the clock starts and stops

For macOS and Windows, the clock starts the day Apple or Microsoft released the version. For apps and Linux, it starts the first day Fleet sees the version on any computer. It stops the day each computer reports the new version.

The definition of "newest" comes from outside your fleet:

- **macOS:** Apple's newest release from SOFA, the Mac admins' public feed of Apple's updates.
- **Windows:** the newest security build Microsoft lists in its Security Update Guide for the release each computer runs. A computer on 25H2 isn't behind just because 26H2 is out.
- **Apps:** for an app with a patch policy, the version the policy asks for, which is the latest in Fleet's maintained-apps catalog. Other apps are measured against the highest version at least two computers run.

Each run checks those sources again, so the share on the newest version drops the day a release ships and climbs as computers update.

## The coverage curve

The centerpiece is a coverage curve: after a new version ships, what share of computers had it as each day passed. It's the shape of your rollout, and it tells you more than any single percentage.

![Coverage after a new version ships](../website/assets/images/articles/12-days-of-dex-patch-velocity-coverage-curve-1354x639@2x.png)

<!-- Numbers and screenshots both come from the Dec 7, 2026 snapshot of Fleet's Workstations fleet. If you reshoot, re-pull the numbers in the same session. Over-time charts are captured with All fleets selected, because the Dec 3 to 6 history recorded every computer as Unassigned and the Workstations view has gaps on those days. -->
On Fleet's own work computers, 1,156 of 1,500 app installs ran the newest version, and 64 of 76 OS installs were on the latest update for their release.

![Share of app and OS installs on the newest version over time](../website/assets/images/articles/12-days-of-dex-patch-velocity-installs-up-to-date-557x624@2x.png)

Below the curve, an app-by-app table shows the share of installs on the newest version, and a list of macOS updates waiting to install shows which Macs have an update queued but not applied.

![Average days to update, by app](../website/assets/images/articles/12-days-of-dex-patch-velocity-days-to-update-1314x457@2x.png)

## The computers dragging the tail

Every rollout has a tail, and it's usually the same few computers. The dashboard lists the ones behind on the most apps and the ones slowest to apply updates over the last 30 days.

It's a pattern to chase, not a verdict. Most of the time the cause is a laptop that spent a week offline or a restart someone kept putting off. Dustin Davis, senior manager of IT platform engineering at Pinterest, described how fast the expectations have moved for Chrome's relaunch policy:

<div purpose="attribution-quote">

*We used to have that at like seven days. That's now like 12 hours.*

**Dustin Davis**

Senior Manager, IT Platform Engineering, Pinterest
</div>

John Marcante, US CIO at Deloitte, put the target plainly: "The ability to patch and remediate in minutes rather than days, because honestly, days are too long today."

The dashboard shows the pattern across every rollout. When an urgent fix ships and you need to know who has it right now, ask Fleet in Teams or Slack through [Fleet's MCP server](/guides/claude-in-slack-and-teams), for example "Which Macs aren't on the latest macOS yet?", or check the software and OS pages in Fleet.

## Honest numbers by design

Only computers seen completing an update are counted in the timing. One still on the old version isn't in the numbers yet, so the real picture is slower than shown, never faster. Fresh installs and downgrades don't count as updates, and virtual machines are left out.

Fleet's API returns current versions, not history, so the dashboard records a daily snapshot and times new versions from the day you set it up. The longer it runs, the clearer the pattern gets.

## Speed is the metric that matters next time

The next urgent patch is coming. Knowing how long the last ten took, and which computers held each one up, is the difference between a confident answer and a guess.

## All 12 days

Each article opens one dashboard.

- **Day 1, Dec 7:** [One page that shows how every computer is doing](/articles/dex-overview-one-page-for-every-computer)
- **Day 2, Dec 8:** [Find the software seats nobody opens before your next renewal](/articles/find-software-seats-nobody-opens)
- **Day 3, Dec 9:** [Replace, repair, or leave it alone: refresh laptops by evidence, not age](/articles/replace-repair-or-leave-it-alone)
- **Day 4, Dec 10:** How many days does an update take to reach every computer? (this article)
- **Day 5, Dec 11:** [Every AI tool, MCP server, and risky setting on your computers](/articles/ai-tools-mcp-servers-and-risky-settings)
- **Day 6, Dec 14:** [Which coding agents your teams use, which models they run, and what's allowed](/articles/coding-agents-models-and-ai-policy)
- **Day 7, Dec 15:** [Find the computers that went quiet and the Macs stuck on bad Wi-Fi](/articles/quiet-computers-and-bad-wifi)
- **Day 8, Dec 16:** [How much energy your computers use, and why they won't sleep](/articles/computer-energy-use-and-sleep-settings)
- **Day 9, Dec 17:** [Your policy pass rate on any past day, not just today](/articles/policy-pass-rate-on-any-day)
- **Day 10, Dec 18:** [Before you trust a dashboard, check the data behind it](/articles/check-the-data-behind-your-dashboards)
- **Day 11, Dec 21:** [From a number on a dashboard to a fix in Fleet](/articles/from-dashboard-to-fix-in-fleet)
- **Day 12, Dec 22:** [How we built nine DEX dashboards without a server, a database, or a BI tool](/articles/how-we-built-dex-dashboards)

## See it live

- **Build your own:** [Build DEX dashboards with Fleet and Claude](/guides/build-dex-dashboards-with-fleet-and-claude) sets up Patch velocity and the other eight dashboards. [Build DEX dashboards with GitHub Actions](/guides/build-dex-dashboards-with-github-actions) runs the same scripts in a workflow instead.
- **Get a demo:** [Talk to us](/contact) about patching macOS, Windows, and Linux with Fleet.

*This is day 4 of [12 days of DEXmas](/articles/dex-overview-one-page-for-every-computer). Next: every AI tool, MCP server, and risky setting on your computers.*

<meta name="articleTitle" value="How many days does an update take to reach every computer?">
<meta name="authorFullName" value="Allen Houchins">
<meta name="authorGitHubUsername" value="allenhouchins">
<meta name="publishedOn" value="2026-12-10">
<meta name="category" value="articles">
<meta name="description" value="Day 4 of 12 days of DEXmas: time how long each macOS, Windows, Linux, and app update takes to reach every computer, and find what drags the tail.">
