/**
 * Custom configuration
 * (sails.config.custom)
 *
 * One-off settings specific to your application.
 *
 * For more information on custom configuration, visit:
 * https://sailsjs.com/config/custom
 */

module.exports.custom = {

  /**************************************************************************
  *                                                                         *
  * The base URL to use during development.                                 *
  *                                                                         *
  * • No trailing slash at the end                                          *
  * • `http://` or `https://` at the beginning.                             *
  *                                                                         *
  * > This is for use in custom logic that builds URLs.                     *
  * > It is particularly handy for building dynamic links in emails,        *
  * > but it can also be used for user-uploaded images, webhooks, etc.      *
  *                                                                         *
  **************************************************************************/
  baseUrl: 'http://localhost:2024',

  /**************************************************************************
  *                                                                         *
  * The TTL (time-to-live) for various sorts of tokens before they expire.  *
  *                                                                         *
  **************************************************************************/
  passwordResetTokenTTL: 24*60*60*1000,// 24 hours
  emailProofTokenTTL:    24*60*60*1000,// 24 hours

  /**************************************************************************
  *                                                                         *
  * The extended length that browsers should retain the session cookie      *
  * if "Remember Me" was checked while logging in.                          *
  *                                                                         *
  **************************************************************************/
  rememberMeCookieMaxAge: 30*24*60*60*1000, // 30 days

  /**************************************************************************
  *                                                                         *
  * Automated email configuration                                           *
  *                                                                         *
  * Sandbox Sendgrid credentials for use during development, as well as any *
  * other default settings related to "how" and "where" automated emails    *
  * are sent.                                                               *
  *                                                                         *
  * (https://app.sendgrid.com/settings/api_keys)                            *
  *                                                                         *
  **************************************************************************/
  // sendgridSecret: 'SG.fake.3e0Bn0qSQVnwb1E4qNPz9JZP5vLZYqjh7sn8S93oSHU',
  //--------------------------------------------------------------------------
  // /\  Configure this to enable support for automated emails.
  // ||  (Important for password recovery, verification, contact form, etc.)
  //--------------------------------------------------------------------------

  // The sender that all outgoing emails will appear to come from.
  fromEmailAddress: 'noreply@example.com',
  fromName: 'The NEW_APP_NAME Team',

  // Email address for receiving support messages & other correspondences.
  // > If you're using the default privacy policy, this will be referenced
  // > as the contact email of your "data protection officer" for the purpose
  // > of compliance with regulations such as GDPR.
  internalEmailAddress: 'support+development@example.com',

  // Whether to require proof of email address ownership any time a new user
  // signs up, or when an existing user attempts to change their email address.
  verifyEmailAddresses: false,

  /**************************************************************************
  *                                                                         *
  * Billing & payments configuration                                        *
  *                                                                         *
  * (https://dashboard.stripe.com/account/apikeys)                          *
  *                                                                         *
  **************************************************************************/
  // stripePublishableKey: 'pk_test_Zzd814nldl91104qor5911gjald',
  // stripeSecret: 'sk_test_Zzd814nldl91104qor5911gjald',
  //--------------------------------------------------------------------------
  // /\  Configure these to enable support for billing features.
  // ||  (Or if you don't need billing, feel free to remove them.)
  //--------------------------------------------------------------------------


  // Other integrations:
  // anthropicSecret: undefined,
  // iqSecret: undefined, // You gotta use the base64-encoded API secret.  (Get it in your account settings in LeadIQ.)
  // salesforceIntegrationClientId: undefined,
  // salesforceIntegrationClientSecret: undefined,

  // For cleaning up LinkedIn URLs before creating CRM records.
  RX_PROTOCOL_AND_COMMON_SUBDOMAINS: /^(https?\:\/\/)?(www\.|about\.|ch\.|uk\.|pl\.|ca\.|jp\.|im\.|fr\.|pt\.|vn\.|pk\.|in\.|lu\.|mu\.|nl\.|np\.)*/,

  //  ██████╗ ██████╗ ██╗███████╗
  //  ██╔══██╗██╔══██╗██║██╔════╝
  //  ██║  ██║██████╔╝██║███████╗
  //  ██║  ██║██╔══██╗██║╚════██║
  //  ██████╔╝██║  ██║██║███████║
  //  ╚═════╝ ╚═╝  ╚═╝╚═╝╚══════╝
  //
  /***************************************************************************
  *                                                                          *
  * If a PR contains changes within one of these paths, the DRI is requested *
  * for approval. (If a higher-level path also has a DRI specified, only the *
  * most specific DRI is requested for approval.)                            *
  *                                                                          *
  * See also the CODEOWNERS file in fleetdm/fleet for more context / links.  *
  *                                                                          *
  ***************************************************************************/
  githubRepoDRIByPath: {// fleetdm/fleet
    // - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - -
    // FUTURE: To avoid repeating structure and comments, consolidate all these configs w/ something like:
    //    ````
    //    'articles': { dri: 'mike-j-thomas', maintainers: ['mike-j-thomas', 'mike-j-thomas', 'mikermcneil'], repo: 'fleetdm/fleet' },
    //    ````
    // - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - -

    // 🚀 Code for core product and integrations
    'tools/api': 'lukeheath', //« Scripts used to interact with the Fleet API

    // ⚗️ Reference, config surface, built-in queries, API, and other documentation
    'docs/Configuration': 'noahtalerman', //« Interim API design DRI. Not a required reviewer (no CODEOWNERS entry), so anyone at Fleet can approve.
    'docs/API/rest-api.md': 'noahtalerman', //« Interim API design DRI. Not a required reviewer.
    'docs/Contributing/reference/api-for-contributors.md': 'noahtalerman', //« Interim API design DRI. Not a required reviewer.
    'docs/Contributing/reference/configuration-for-contributors.md': 'noahtalerman', //« Interim API design DRI. Not a required reviewer.
    'schema': 'noahtalerman',                               // Data tables (osquery/fleetd schema) documentation
    'docs/01-Using-Fleet/standard-query-library/standard-query-library.yml': 'noahtalerman', //« Built-in queries
    'docs/get-started/faq': 'zayhanlon',
    'docs/solutions': 'ddribeiro',
    'docs/integrations.yml': 'allenhouchins', //« Integrations directory on fleetdm.com/integrations. Not a required reviewer (no CODEOWNERS owners).
    'docs/solutions/cis': 'sharon-fdm',//« Built-in queries  (built-in policies for CIS benchmarks)  -- FYI: On 2023-07-15, we changed this so that Sharon, Lucas, and Rachel are all maintainers, but where there is a single DRI who is automatically requested approval from.

    // Fleet's internal IT and security (+dogfooding)
    'it-and-security': 'allenhouchins',

    // 🤖 fleet-gitops and fleet-maintained-apps agent skills
    '.claude/skills/fleet-gitops': 'allenhouchins',
    '.claude/skills/fleet-maintained-apps': 'allenhouchins',
    'cmd/fleetctl/fleetctl/templates/new/.agents/skills/fleet-gitops': 'allenhouchins', //« The one fleet-gitops skill copy (.claude/skills/fleet-gitops points here)
    'cmd/fleetctl/fleetctl/templates/new/.claude/skills/fleet-gitops': 'allenhouchins',

    // 🫧 Articles and release notes
    'articles': 'allenhouchins',
    'articles/fleet-usage-statistics.md': 'noahtalerman', //« Usage stats guide (more specific than the 'articles' catch-all above)
    'CHANGELOG.md': 'lukeheath',

    // 🫧 Website (fleetdm.com)
    'website': 'eashaw',// (catch-all)
    'website/assets': 'eashaw', // « Eric is DRI for website frontend code
    'website/views': 'eashaw',
    'website/api': 'eashaw',//« Website backend, scripts, deps
    'website/api/controllers/webhooks/receive-from-github.js': 'eashaw',// github bot (webhook)
    'website/config': 'eashaw',
    'website/config/routes.js': 'eashaw',//« Website redirects and URLs
    'website/scripts': 'eashaw',
    'website/package.json': 'eashaw',// « This is where new website dependencies get added
    'website/.sailsrc': 'eashaw', // «This gets changed automatically when docs are compiled, so it's easy to accidentally check in changes that shouldn't be checked in.

    // 🫧 Vulnerability dashboard
    'ee/vulnerability-dashboard': 'eashaw',// (catch-all)
    'ee/vulnerability-dashboard/assets': 'eashaw',
    'ee/vulnerability-dashboard/views': 'eashaw',
    'ee/vulnerability-dashboard/api': 'eashaw',//« Vulnerability dashboard backend, scripts, deps
    'ee/vulnerability-dashboard/config': 'eashaw',
    'ee/vulnerability-dashboard/config/routes.js': 'eashaw',//« Vulnerability dashboard redirects and URLs
    'ee/vulnerability-dashboard/scripts': 'eashaw',
    'ee/vulnerability-dashboard/package.json': 'eashaw',

    // 🫧 Fleet agent downloader app
    'ee/fleet-agent-downloader': 'eashaw',// (catch-all)

    // Handbook
    'handbook/company/pricing-features-table.yml': 'noahtalerman',
    'handbook/company/product-maturity-assessment.md': 'allenhouchins',
    'handbook/company/testimonials.yml': 'mike-j-thomas',
    'handbook/company/product-groups.md': 'lukeheath',
    'handbook/company/legal': 'mikermcneil',
    'handbook/company/writing.md': 'mike-j-thomas',
    'handbook/engineering': 'lukeheath',
    'handbook/product-design': 'noahtalerman',
    'handbook/finance': 'rfoo2015',
    'handbook/people': 'ireedy',
    'handbook/it': 'allenhouchins',
    'handbook/sales': 'chazmac6',
    'handbook/customer-success': 'zayhanlon',
    'handbook/marketing': 'allenhouchins',
    'handbook/ceo': 'mikermcneil',
    'handbook/README.md': 'mikermcneil',
    'handbook/company/README.md': 'mikermcneil',
    'handbook/company/why-this-way.md': 'mikermcneil',
    'handbook/company/communications.md': 'ireedy',
    'handbook/company/leadership.md': 'mikermcneil',
    'handbook/it/security.md': 'allenhouchins',
    'handbook/company/go-to-market-operations.md': 'eashaw',
    'handbook/company/brand.md': 'mike-j-thomas',

    // 🫧 Other brandfronts
    'README.md': 'mikermcneil',// « GitHub brandfront
    'tools/fleetctl-npm/README.md': 'mikermcneil',// « NPM brandfront (npmjs.com/package/fleetctl)

    // 🌐 Repo automation and change control settings
    'CODEOWNERS': 'ireedy',
    'website/config/custom.js': 'eashaw',
    '.gitignore': 'lukeheath',// « what files should not be checked in?


    // 🌐 GitHub issue templates
    '.github/ISSUE_TEMPLATE': 'ireedy',

    // 💝 Fleet-maintained apps
    'ee/maintained-apps/inputs': 'allenhouchins',
  },

  /***************************************************************************
  *                                                                          *
  * Same as above, but for fleetdm/confidential.  (Paths without a DRI here  *
  * fall back to the CODEOWNERS file in fleetdm/confidential.)               *
  *                                                                          *
  ***************************************************************************/
  confidentialGithubRepoDRIByPath: {// fleetdm/confidential
    '.github/ISSUE_TEMPLATE/fasttrack.md': 'zayhanlon',
    '.github/workflows': 'lukeheath',
    '.github/workflows/market-research-check.yml': 'mikermcneil',// « rebuilds and checks the market research explorer, DMs the build on Slack
    '.github/workflows/market-research-revenue.yml': 'mikermcneil',// « weekly Fleet revenue pull from Salesforce for the market research
  },


  //  ███╗   ███╗ █████╗ ██╗███╗   ██╗████████╗ █████╗ ██╗███╗   ██╗███████╗██████╗ ███████╗
  //  ████╗ ████║██╔══██╗██║████╗  ██║╚══██╔══╝██╔══██╗██║████╗  ██║██╔════╝██╔══██╗██╔════╝
  //  ██╔████╔██║███████║██║██╔██╗ ██║   ██║   ███████║██║██╔██╗ ██║█████╗  ██████╔╝███████╗
  //  ██║╚██╔╝██║██╔══██║██║██║╚██╗██║   ██║   ██╔══██║██║██║╚██╗██║██╔══╝  ██╔══██╗╚════██║
  //  ██║ ╚═╝ ██║██║  ██║██║██║ ╚████║   ██║   ██║  ██║██║██║ ╚████║███████╗██║  ██║███████║
  //  ╚═╝     ╚═╝╚═╝  ╚═╝╚═╝╚═╝  ╚═══╝   ╚═╝   ╚═╝  ╚═╝╚═╝╚═╝  ╚═══╝╚══════╝╚═╝  ╚═╝╚══════╝
  //
  /***************************************************************************
  *                                                                          *
  * Maintainers whose changes to areas of respositories are auto-approved,   *
  * even during code freezes.                                                *
  *                                                                          *
  * See also the CODEOWNERS file in fleetdm/fleet for more context / links.  *
  *                                                                          *
  ***************************************************************************/
  githubRepoMaintainersByPath: {// fleetdm/fleet

    // Code for core product and integrations
    'tools/api': ['lukeheath', 'georgekarrv', 'sharon-fdm'],//« Scripts for interacting with the Fleet API

    // Reference, config surface, built-in queries, API, and other documentation
    'docs': ['rachaelshaw', 'noahtalerman', 'eashaw'],// (default for docs)
    'docs/01-Using-Fleet/standard-query-library/standard-query-library.yml': ['rachaelshaw', 'noahtalerman', 'eashaw'],// (standard query library)
    '/docs/get-started/faq': ['rynsatterlee', 'ddribeiro', 'zayhanlon'],
    'docs/solutions': ['ddribeiro', 'allenhouchins'],
    'docs/mdm-commands.yml': ['mikermcneil', 'noahtalerman'],// (MDM commands library on fleetdm.com/mdm-commands)
    'docs/integrations.yml': ['allenhouchins', 'eashaw'],// (Integrations directory on fleetdm.com/integrations)
    'docs/API/rest-api.md': ['rachaelshaw', 'noahtalerman', 'lukeheath'],// (REST API reference)
    'schema': ['eashaw', 'lukeheath'],// (Osquery table schema)
    'docs/solutions/cis': ['lukeheath', 'sharon-fdm', 'lucasmrod', 'rachelElysia', 'rachaelshaw', 'noahtalerman'],
    'server/api_endpoints/api_endpoints.yml': ['rachaelshaw', 'noahtalerman'],// « API endpoint display names in the Fleet UI (API-only users)

    // Fleet's internal IT and security (+dogfooding)
    'it-and-security': ['allenhouchins'],

    // Articles and release notes
    'CHANGELOG.md': ['mikermcneil', 'noahtalerman', 'lukeheath'],
    'articles': ['mike-j-thomas', 'eashaw', 'mikermcneil', 'rachaelshaw', 'lukeheath', 'allenhouchins', 'noahtalerman'],
    'website/assets/images/articles': ['mike-j-thomas', 'eashaw', 'mikermcneil', 'allenhouchins'],

    // Website (fleetdm.com)
    'website': ['mikermcneil', 'eashaw'],// (default for website)
    'website/views': ['eashaw', 'mike-j-thomas'],
    'website/views/emails/newsletter': ['eashaw', 'mike-j-thomas', 'allenhouchins'],
    'website/generators': 'eashaw',
    'website/assets': 'eashaw',
    'website/assets/js/pages': ['eashaw','mike-j-thomas'],
    'website/assets/styles': ['eashaw','mike-j-thomas'],
    'website/assets/images': ['eashaw','mike-j-thomas','allenhouchins'],
    'website/assets/videos': ['eashaw','mike-j-thomas'],
    'website/assets/pdfs': ['eashaw','mike-j-thomas'],
    'website/package.json': 'eashaw',
    'website/config/routes.js': ['eashaw', 'mike-j-thomas'],// (for managing website URLs)
    'website/config/policies.js': ['eashaw', 'mikermcneil'],// (for adding new pages and managing permissions)
    'website/api/controllers': ['eashaw', 'mike-j-thomas'],
    'website/api/controllers/landing-pages': ['eashaw', 'mike-j-thomas', 'thomcrowe'],
    'website/api/controllers/webhooks/receive-from-clay.js': ['eashaw','sampfluger88'],
    'website/api/helpers/salesforce': ['eashaw','sampfluger88'],

    // 🫧 Vulnerability dashboard
    'ee/vulnerability-dashboard': ['eashaw', 'mikermcneil'],// (catch-all)
    'ee/vulnerability-dashboard/assets': 'eashaw',
    'ee/vulnerability-dashboard/views': 'eashaw',
    'ee/vulnerability-dashboard/config/routes.js': 'eashaw',
    'ee/vulnerability-dashboard/package.json': 'eashaw',

    // 🫧 Fleet agent downloader app
    'ee/fleet-agent-downloader': 'eashaw',

    // FMA and icons
    'frontend/pages/SoftwarePage/components/icons': 'allenhouchins',
    'ee/maintained-apps': 'allenhouchins',
    'cmd/maintained-apps/validate': 'allenhouchins',
    'pkg/patch_policy': 'allenhouchins',

    // Other brandfronts
    'README.md': ['mikermcneil', 'mike-j-thomas', 'lukeheath'],//« github brandfront (github.com/fleetdm/fleet)
    'tools/fleetctl-npm/README.md': ['mikermcneil', 'mike-j-thomas', 'lukeheath'],//« brandfront for fleetctl package on npm (npmjs.com/package/fleetctl)

    // Config as code for infrastructure, internal security and IT use cases, and more.
    //'infrastructure': [],// Decided against in https://github.com/fleetdm/fleet/pull/12890
    //'charts': [], //Decided against in https://github.com/fleetdm/fleet/pull/12890
    //'terraform': [],//Decided against in https://github.com/fleetdm/fleet/pull/12890

    // Github workflows
    '.github/workflows/deploy-fleet-website.yml': ['eashaw','mikermcneil'],// (website deploy script)
    '.github/workflows/test-website.yml': ['eashaw','mikermcneil'],//« website CI test script
    '.github/workflows/deploy-vulnerability-dashboard.yml': ['eashaw','mikermcneil'],// (vulnerabiltiy dashboard deploy script)
    '.github/workflows/test-vulnerability-dashboard-changes.yml': ['eashaw','mikermcneil'],//« vulnerabiltiy dashboard CI test script
    '.github/workflows': ['lukeheath', 'mikermcneil'],//« CI/CD workflows & misc GitHub Actions. Note that some are also addressed more specifically below in relevant sections)
    '.github/workflows/dogfood-automated-policy-updates.yml': 'allenhouchins',
    '.github/workflows/dogfood-gitops.yml': 'allenhouchins',
    // Read-only FMA validation workflows and their helper scripts (not ingest/sync, which push changes and open PRs)
    '.github/workflows/test-fma-darwin.yml': 'allenhouchins',
    '.github/workflows/test-fma-darwin-pr-only.yml': 'allenhouchins',
    '.github/workflows/test-fma-darwin-validate.yml': 'allenhouchins',
    '.github/workflows/test-fma-windows.yml': 'allenhouchins',
    '.github/workflows/test-fma-windows-pr-only.yml': 'allenhouchins',
    '.github/workflows/test-fma-windows-validate.yml': 'allenhouchins',
    '.github/workflows/validate-maintained-apps-inputs.yml': 'allenhouchins',
    '.github/scripts/partition-fma-apps.sh': 'allenhouchins',
    '.github/scripts/detect-new-fmas-in-pr.sh': 'allenhouchins',
    '.github/scripts/filter-apps-json.sh': 'allenhouchins',

    // Repo automation and change control settings
    'CODEOWNERS': ['mikermcneil', 'sampfluger88', 'lukeheath', 'ireedy'],// (« for changing who reviews is automatically requested from for given paths)
    'website/config/custom.js': ['eashaw', 'mikermcneil', 'lukeheath', 'sampfluger88', 'ireedy'],// (« for changing whose changes automatically approve and unfreeze relevant PRs changing given paths)

    // Handbook
    'handbook/README.md': 'mikermcneil', // See https://github.com/fleetdm/fleet/pull/13195
    'handbook/company': 'mikermcneil',
    'handbook/ceo': 'mikermcneil',
    'handbook/company/brand.md': ['mikermcneil', 'mike-j-thomas'],
    'handbook/company/product-maturity-assessment.md': ['mikermcneil','noahtalerman','allenhouchins'],
    'handbook/company/open-positions.yml': ['sampfluger88', 'mikermcneil', 'ireedy'],
    'handbook/company/communications.md': ['mikermcneil', 'ireedy', 'sampfluger88'],
    'handbook/company/writing.md': ['mike-j-thomas', 'mikermcneil', 'sampfluger88'],
    'handbook/company/go-to-market-operations.md': ['sampfluger88', 'mikermcneil'],
    'handbook/company/leadership.md': ['sampfluger88', 'mikermcneil', 'ireedy'],
    'handbook/it': ['sampfluger88', 'mikermcneil', 'allenhouchins'],
    'handbook/finance': ['sampfluger88', 'mikermcneil', 'rfoo2015'],
    'handbook/sales': ['sampfluger88', 'mikermcneil'],
    'handbook/marketing': ['sampfluger88', 'mikermcneil', 'allenhouchins'],
    'handbook/customer-success': ['sampfluger88', ' mikermcneil', 'zayhanlon'],

    // 🫧 Pricing and features and dev process
    'handbook/company/pricing-features-table.yml': ['noahtalerman', 'mikermcneil'],
    'handbook/company/testimonials.yml': ['eashaw', 'mike-j-thomas', 'zayhanlon'],

    // Dev process
    'handbook/company/product-groups.md': ['lukeheath', 'noahtalerman', 'sampfluger88', 'mikermcneil'],
    'handbook/engineering': ['sampfluger88', 'lukeheath'],
    'handbook/product-design': ['sampfluger88', 'noahtalerman'],

    // GitHub issue templates
    '.github/ISSUE_TEMPLATE': ['mikermcneil', 'sampfluger88'],
    '.github/ISSUE_TEMPLATE/bug-report.md': ['lukeheath', 'xpkoala','noahtalerman'],
    '.github/ISSUE_TEMPLATE/feature-request.md': ['lukeheath', 'xpkoala', 'noahtalerman'],
    '.github/ISSUE_TEMPLATE/release-qa.md': ['lukeheath', 'xpkoala', 'noahtalerman'],
  },

  confidentialGithubRepoMaintainersByPath: {// fleetdm/confidential

    // Config as code for infrastructure, internal security and IT use cases, and more.
    'mdm_profiles': ['lukeheath'],//« for dogfood.fleetdm.com, this is the required OS settings applied to contributor Macs
    'vpn': ['rfairburn', 'lukeheath'],// « for managing VPN rules for accessing customer and Fleet Sandbox infrastructure
    '.github/workflows': ['lukeheath'],//« CI/CD workflows
    '.github/workflows/market-research-check.yml': 'mikermcneil',// « rebuilds and checks the market research explorer, DMs the build on Slack
    '.github/workflows/market-research-revenue.yml': 'mikermcneil',// « weekly Fleet revenue pull from Salesforce for the market research
    '.github/workflows/market-research-*': 'mikermcneil',// « weekly Fleet revenue pull from Salesforce for the market research
    '.claude': ['lukeheath','allenhouchins','mikermcneil'],//« Claude Code skills and settings
    '.claude-plugin': ['lukeheath','allenhouchins','mikermcneil'],

    // Issue templates
    '.github/ISSUE_TEMPLATE/3-sale.md': ['zayhanlon','sampfluger88','ireedy'],
    '.github/ISSUE_TEMPLATE/2-expansion.md': ['zayhanlon', 'sampfluger88'],
    '.github/ISSUE_TEMPLATE/9-renewal.md': ['zayhanlon', 'sampfluger88'],
    '.github/ISSUE_TEMPLATE/prepare-event.md': ['allenhouchins', 'sampfluger88'],
    '.github/ISSUE_TEMPLATE/technical-evaluation.md': ['harrisonravazzolo', 'sampfluger88'],
    '.github/ISSUE_TEMPLATE/solutions-consulting-task.md': ['harrisonravazzolo'],
    '.github/ISSUE_TEMPLATE/new-nfr-request.yml': ['harrisonravazzolo'],
    '.github/ISSUE_TEMPLATE/fasttrack.md': ['zayhanlon', 'ireedy', 'ddribeiro', 'mikermcneil'],

    // GTM
    'go-to-market': ['eashaw','sampfluger88'],

    // Repo automation and change control settings
    'CODEOWNERS': ['mikermcneil', 'sampfluger88', 'lukeheath', 'ireedy'], // (« for changing who reviews is automatically requested from for given paths)
    '.gitignore': ['lukeheath', 'rfairburn', 'sampfluger88'],// « what files should not be checked in?
    'free-for-all': '*',//« Folder that any fleetie (core team member, not consultants) can push to, willy-nilly

    // "Secret handbook"
    // Standard operating procedures (SOP), etc that would be public handbook content except for that it's confidential.
    'README.md': ['mikermcneil'],// « about this repo

  },

  fleetMdmGitopsGithubRepoMaintainersByPath: {
    '/': ['lukeheath'] // Future update this
  },

  //  ███████╗ ██████╗██╗  ██╗███████╗███╗   ███╗ █████╗
  //  ██╔════╝██╔════╝██║  ██║██╔════╝████╗ ████║██╔══██╗
  //  ███████╗██║     ███████║█████╗  ██╔████╔██║███████║
  //  ╚════██║██║     ██╔══██║██╔══╝  ██║╚██╔╝██║██╔══██║
  //  ███████║╚██████╗██║  ██║███████╗██║ ╚═╝ ██║██║  ██║
  //  ╚══════╝ ╚═════╝╚═╝  ╚═╝╚══════╝╚═╝     ╚═╝╚═╝  ╚═╝
  //
  // The version of osquery to use when generating schema docs
  // (both in Fleet's query console and on fleetdm.com)
  versionOfOsquerySchemaToUseWhenGeneratingDocumentation: '5.24.1',


  //  ███╗   ███╗██╗███████╗ ██████╗
  //  ████╗ ████║██║██╔════╝██╔════╝
  //  ██╔████╔██║██║███████╗██║
  //  ██║╚██╔╝██║██║╚════██║██║
  //  ██║ ╚═╝ ██║██║███████║╚██████╗
  //  ╚═╝     ╚═╝╚═╝╚══════╝ ╚═════╝
  //
  /***************************************************************************
  *                                                                          *
  * Any other custom config this Sails app should use during development.    *
  * (and possibly in ALL environments, if not overridden in config/env/)     *
  *                                                                          *
  ***************************************************************************/

  // FUTURE: Consolidate these two lists of email domains (And maybe find another word for banned)
  // For the deliver-apple-csr webhook:
  bannedEmailDomainsForCSRSigning:   [
    'aim.com',         'alice.it',     'aliceadsl.fr',     'aol.com',
    'arcor.de',        'att.net',      'bellsouth.net',    'bigpond.com',
    'bigpond.net.au',  'bluewin.ch',   'blueyonder.co.uk', 'bol.com.br',
    'centurytel.net',  'charter.net',  'chello.nl',        'club-internet.fr',
    'comcast.net',     'cox.net',      'earthlink.net',    'facebook.com',
    'free.fr',         'freenet.de',   'frontiernet.net',  'gmail.com',
    'gmx.de',          'gmx.net',      'googlemail.com',   'hetnet.nl',
    'home.nl',         'hotmail.ca',   'hotmail.co.uk',    'hotmail.com',
    'hotmail.de',      'hotmail.es',   'hotmail.fr',       'hotmail.it',
    'icloud.com',      'ig.com.br',    'juno.com',         'laposte.net',
    'libero.it',       'live.ca',      'live.co.uk',       'live.com',
    'live.com.au',     'live.fr',      'live.it',          'live.nl',
    'mac.com',         'mail.com',     'mail.ru',          'me.com',
    'msn.com',         'neuf.fr',      'ntlworld.com',     'optonline.net',
    'optusnet.com.au', 'orange.fr',    'outlook.com',      'planet.nl',
    'pm.me',           'proton.me',    'protonmail.ch',    'protonmail.com',
    'qq.com',          'rambler.ru',   'rediffmail.com',   'rocketmail.com',
    'sbcglobal.net',   'sfr.fr',       'shaw.ca',          'sky.com',
    'skynet.be',       'sympatico.ca', 't-online.de',      'telenet.be',
    'terra.com.br',    'tin.it',       'tiscali.co.uk',    'tiscali.it',
    'tmmbt.net',       'uol.com.br',   'verizon.net',      'virgilio.it',
    'voila.fr',        'wanadoo.fr',   'web.de',           'windstream.net',
    'yahoo.ca',        'yahoo.co.id',  'yahoo.co.in',      'yahoo.co.jp',
    'yahoo.co.uk',     'yahoo.com',    'yahoo.com.ar',     'yahoo.com.au',
    'yahoo.com.br',    'yahoo.com.mx', 'yahoo.com.sg',     'yahoo.de',
    'yahoo.es',        'yahoo.fr',     'yahoo.in',         'yahoo.it',
    'yandex.ru',       'ymail.com',    'zoho.com',         'zonnet.nl',
    'email.tst',
  ],

  // For website signups & "Talk to us" form submissions:
  bannedEmailDomainsForWebsiteSubmissions: [
    'email.tst',
    'example.com',
    'gmail.com',
    'hotmail.ca',
    'hotmail.co.uk',
    'hotmail.com',
    'icloud.com',
    'live.com',
    'mac.com',
    'mail.com',
    'mail.ru',
    'me.com',
    'msn.com',
    'outlook.com',
    'proton.com',
    'proton.me',
    'protonmail.com',
    'qq.com',
    'yahoo.com',
    'yahoo.co.uk',
    'yandex.ru',
    'ymail.com',
  ],

  // For contact form submissions.
  // Note: We're using a separate list for the contact form because we previously allowed signups/license dispenser purchases with a personal email address.
  bannedEmailDomainsForContactFormSubmissions: [
    'email.tst',
    'example.com',
  ],

  /***************************************************************************
   *                                                                          *
   * GitHub Projects configuration for engineering metrics                    *
   *                                                                          *
   ***************************************************************************/
  githubProjectsV2: {
    projects: {
      orchestration: 71,
      mdm: 58,
      software: 70,
      'security-compliance': 97
    },
    excludeWeekends: true
  },

  // Docsearch search-only public key.
  algoliaPublicKey: 'f3c02b646222734376a5e94408d6fead',// [?]: https://docsearch.algolia.com/docs/legacy/faq/#can-i-share-the-apikey-in-my-repo

  // Zapier:
  // zapierWebhookSecret: '…',

  // Contact form:
  // slackWebhookUrlForContactForm: '…',
  // slackWebhookUrlForNewlyCreatedOppts: '…',

  // GitHub bot:
  // githubAccessToken: '…',
  // githubBotWebhookSecret: '…',
  // slackWebhookUrlForGithubBot: '…',
  // mergeFreezeAccessToken: '…',

  // Metrics:
  // engMetricsGcpServiceAccountKey: '…',
  // datadogApiKey: '…',

  // Usage statistics Google sheet:
  // usageStatisticsServiceAccountEmailAddress: '…',
  // usageStatisticsServiceAccountPrivateKey: '…',
  // usageStatisticsSpreadsheetId: '…',

  // For receive-from-customer-fleet-instance webhook.
  // customerWorkspaceOneBaseUrl: '…',
  // customerWorkspaceOneOauthId: '…',
  // customerWorkspaceOneOauthSecret: '…',
  // customerMigrationWebhookSecret: '…',

  // For nurture emails:
  // contactEmailForNutureEmails: '…',
  // activityCaptureEmailForNutureEmails: '…',
  // contactNameForNurtureEmails: '…',

  // Deal registration form
  // dealRegistrationContactEmailAddress: '…',

  // Apply form
  // applicationReplyEmailAddress: '…',

  // Render instance trials
  // renderOwnerId: '…',
  // renderApiToken: '…',
  // renderInstancePoolSize: 10,
  // renderInstanceSesSecretId: '…',
  // renderInstanceSesSecretKey: '…',

  // Static egress proxy for requests sent to customers' Fleet servers (Vanta integration, Google conditional access).
  // > When set, `sails.helpers.sendRequestToFleetInstance()` sends requests through this forward proxy, so they reach
  // > customers' Fleet servers from fixed IP addresses. When not set, requests are sent directly.
  // fleetInstanceEgressProxyUrl: 'http://username:password@proxy.example.com:9293',

  // Microsoft compliance proxy
  // compliancePartnerClientId: '…',
  // compliancePartnerClientSecret: '…',

  // Google conditional access proxy
  // googleConditionalAccessOauthClientId: '…',
  // googleConditionalAccessOauthClientSecret: '…',
  // googleConditionalAccessPartnerId: '…',
  // googleConditionalAccessAllowedOrigins: ['…','…'],

  // Android proxy
  // androidEnterpriseProjectId: '…',
  // androidEnterpriseServiceAccountEmailAddress: '…',
  // androidEnterpriseServiceAccountPrivateKey: '…',

  // VPP proxy
  // vppProxyAuthenticationPrivateKey: '',
  // vppProxyAuthenticationPublicKey: '',
  // vppProxyAuthenticationPassphrase: '',
  // vppProxyTokenTeamId: '',
  // vppProxyTokenKeyId: '',
  // vppProxyTokenPrivateKey: '',


  // Eventbrite API
  // eventbriteOrgId: '',
  // eventbriteApiToken: '',

};
