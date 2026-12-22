# Your policy pass rate on any past day, not just today

*Fleet shows what passes right now. Auditors tend to ask about a Tuesday in March.*

## Key takeaways

- **Answer "what passed on that day?"** The Policies dashboard saves each day's results, so you can pick a date and see the pass rate as it stood, up to a year back.
- **Separate patching from everything else.** Patch policies fail the day a new app version ships, so the dashboard shows them apart from your security and configuration policies.
- **Focus on what's critical.** One switch narrows every chart to the policies you've marked critical in Fleet.
- **Compare policies fairly.** Each policy gets one bar that adds up to 100% of its computers, so you can read down the list and spot the outliers.
- **Show people what's enforced.** A clear view of every policy and its results makes compliance something you can share, not just report.

<a purpose="cta-button" href="/guides/build-dex-dashboards-with-fleet-and-claude">Track your pass rate over time</a>

Fleet tells you which computers pass each policy right now. That's what you need to fix things today. It's not what an auditor asks for. Auditors ask what your disk encryption coverage looked like on a specific date last quarter, and "it's fine now" isn't an answer.

Fleet already collects every policy result from every computer. The Policies dashboard saves a copy each day, so the history is there when someone asks.

## Today's answer isn't the audit answer

Fleet keeps each computer's latest result for every policy. The dashboard saves every policy's counts once a day, and the last run of a day wins. Pick any date since the dashboard started and you see the pass rate as it stood then. A day without a run shows the last run before it.

<!-- Numbers and screenshots come from the Dec 7, 2026 snapshot of Fleet's Workstations fleet. If you reshoot, re-pull the numbers in the same session. Over-time charts are captured with All fleets selected, because the Dec 3 to 6 history recorded every computer as Unassigned and the Workstations view has gaps on those days. -->
![Policy pass rate over time across Fleet's computers](../website/assets/images/articles/12-days-of-dex-policies-pass-rate-746x504@2x.png)

On Fleet's own work computers, 95% of policy results were passing, and the history goes back to October 26, the day we set the dashboard up. It keeps up to a year.

## Patch policies are a different animal

Patch policies are the ones Fleet keeps for Fleet-maintained apps, and they pass when the app is on its latest version. That means they fail, by design, the day a new version ships, and pass again as computers update. Mixing them into the same pass rate as disk encryption hides both signals.

![Patch policies and other policies, shown apart](../website/assets/images/articles/12-days-of-dex-policies-by-type-1314x388@2x.png)

The difference on our own computers was clear. Our 40 patch policies had an 89% pass rate. Our 52 other policies had a 98% pass rate.

It also explains a number that looks alarming at first: only 18 of our 81 work computers passed every single policy on the day we looked. With dozens of patch policies, most computers are waiting on at least one app update at any moment.

![Computers passing every policy over time](../website/assets/images/articles/12-days-of-dex-policies-passing-every-policy-746x504@2x.png)

## Critical only

Most teams care about a short list of policies far more than the rest. The "Critical only" switch narrows every count and chart to the policies marked critical in Fleet. It works with either type, so you can look at critical patch policies, or critical everything else, on their own.

## One bar per policy

Further down, every policy gets one bar that adds up to 100% of the computers it applies to: passing, failing, and no result yet. Pie charts can't be compared down a list. Bars can, so the policies that need attention stand out. Click a policy to see the computers failing it on the latest run.

## Show people what's enforced

Policy history is useful for more than audits. Fletcher Previn, CIO at Cisco, described what changes when policy lives in code:

<div purpose="attribution-quote">

*When the policy is code, you can very easily show everybody exactly what's being enforced. That lowers the anxiety level, also for employees.*

**Fletcher Previn**

CIO, Cisco
</div>

Dustin Davis, senior manager of IT platform engineering at Pinterest, put the pressure plainly: "The best practices are becoming kind of bare minimum, not just best practice." When the bar keeps rising, a record of where you stood each day is how you show you've kept up.

The dashboard is the record. When you need today's answer, ask Fleet in Teams or Slack through [Fleet's MCP server](/guides/claude-in-slack-and-teams), for example "Which computers are failing the disk encryption policy?", or open the policy in Fleet.

## Compliance has a history now

A pass rate is a snapshot. A pass rate on any day you pick is evidence. The second one is what auditors, customers, and your own leadership will keep asking for.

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
- **Day 9, Dec 17:** Your policy pass rate on any past day, not just today (this article)
- **Day 10, Dec 18:** [Before you trust a dashboard, check the data behind it](/articles/check-the-data-behind-your-dashboards)
- **Day 11, Dec 21:** [From a number on a dashboard to a fix in Fleet](/articles/from-dashboard-to-fix-in-fleet)
- **Day 12, Dec 22:** [How we built nine DEX dashboards without a server, a database, or a BI tool](/articles/how-we-built-dex-dashboards)

## See it live

- **Build your own:** [Build DEX dashboards with Fleet and Claude](/guides/build-dex-dashboards-with-fleet-and-claude) sets up Policies and the other eight dashboards. [Build DEX dashboards with GitHub Actions](/guides/build-dex-dashboards-with-github-actions) runs the same scripts in a workflow instead.
- **Get a demo:** [Talk to us](/contact) about policies and patching across macOS, Windows, and Linux.

*This is day 9 of [12 days of DEXmas](/articles/dex-overview-one-page-for-every-computer). Next: how to check the data behind every dashboard.*

<meta name="articleTitle" value="Your policy pass rate on any past day, not just today">
<meta name="authorFullName" value="Allen Houchins">
<meta name="authorGitHubUsername" value="allenhouchins">
<meta name="publishedOn" value="2026-12-17">
<meta name="category" value="articles">
<meta name="description" value="Day 9 of 12 days of DEXmas: see your Fleet policy pass rate on any past day, split patch policies from the rest, and focus on critical policies.">
