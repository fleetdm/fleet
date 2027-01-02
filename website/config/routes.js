/**
 * Route Mappings
 * (sails.config.routes)
 *
 * Your routes tell the website what to do each time it receives a request.
 *
 * For more information on configuring custom routes, check out:
 * https://sailsjs.com/anatomy/config/routes-js
 */

module.exports.routes = {

  //  ╦ ╦╔═╗╔╗ ╔═╗╔═╗╔═╗╔═╗╔═╗
  //  ║║║║╣ ╠╩╗╠═╝╠═╣║ ╦║╣ ╚═╗
  //  ╚╩╝╚═╝╚═╝╩  ╩ ╩╚═╝╚═╝╚═╝
  'GET /': {
    action: 'view-homepage-or-redirect',
    locals: {
      isHomepage: true,
      pageTitleForMeta: 'AI-native device management for every OS',
      pageDescriptionForMeta: 'Deliver entire IT projects in minutes, not weeks. Manage, patch, and secure Apple, Windows, Linux, and Android devices from one open platform.',
    }
  },

  'GET /contact': {
    action: 'view-contact',
    locals: {
      pageTitleForMeta: 'Contact us',
      pageDescriptionForMeta: 'Get in touch with our team.',
      hideFooterLinks: true,
    }
  },

  'GET /try-fleet': {
    action: 'view-fleetctl-preview',
    locals: {
      hideHeaderLinks: true,
      hideFooterLinks: true,
      pageTitleForMeta: 'fleetctl preview',
      pageDescriptionForMeta: 'Learn about getting started with Fleet using fleetctl.'
    }
  },

  'GET /pricing': {
    action: 'view-pricing',
    locals: {
      currentSection: 'pricing',
      pageTitleForMeta: 'Pricing',
      pageDescriptionForMeta: 'Use Fleet for free or get started with Fleet Premium (self-hosted or managed cloud). Have a large deployment? We\'ve got you covered.'
    }
  },

  'GET /logos': {
    action: 'view-press-kit',
    locals: {
      pageTitleForMeta: 'Logos',
      pageDescriptionForMeta: 'Download Fleet logos, wallpapers, and screenshots.'
    }
  },

  'GET /reports': {
    action: 'docs/view-report-library',
    locals: {
      currentSection: 'more',
      pageTitleForMeta: 'Reports',
      pageDescriptionForMeta: 'A growing collection of optional reports you can run anytime to ask questions about your devices using Fleet and osquery.'
    }
  },

  'GET /reports/:slug': {
    action: 'docs/view-report-details',// Meta title and description set in view action
    locals: {
      currentSection: 'more',
    }
  },

  'GET /vitals/:slug': {
    action: 'docs/view-vital-details',// Meta title and description set in view action
    locals: {
      currentSection: 'more',
    }
  },

  'GET /policies': {
    action: 'docs/view-policy-library',
    locals: {
      currentSection: 'more',
      pageTitleForMeta: 'Policies',
      pageDescriptionForMeta: 'A growing collection of useful controls and policies for organizations deploying Fleet and osquery.'
    }
  },
  'GET /policies/:slug': {
    action: 'docs/view-policy-details',// Meta title and description set in view action
    locals: {
      currentSection: 'more',
    }
  },

  'GET /scripts': {
    action: 'docs/view-script-library',
    locals: {
      currentSection: 'more',
      pageTitleForMeta: 'Scripts',
      pageDescriptionForMeta: 'A collection of scripts you can run on your devices.'
    }
  },

  'GET /scripts/:slug': {
    action: 'docs/view-script-details',
    locals: {// Meta title set in view action
      currentSection: 'more',
      pageDescriptionForMeta: 'A collection of scripts you can run on your devices.'
    }
  },

  'GET /mdm-commands': {
    action: 'docs/view-mdm-commands',
    locals: {
      currentSection: 'more',
      pageTitleForMeta: 'MDM commands',
      pageDescriptionForMeta: 'A collection of commands you can send to devices.'
    }
  },

  'GET /mdm-commands/:slug': {
    action: 'docs/view-command-details',
    locals: {// Meta title set in view action
      currentSection: 'more',
      pageDescriptionForMeta: 'A collection of commands you can send to devices.'
    }
  },


  'GET /articles': {
    skipAssets: false,
    action: 'articles/view-articles',// Meta title and description set in view action
    locals: {
      currentSection: 'more',
    }
  },

  'GET /articles/*': {
    skipAssets: false,
    action: 'articles/view-basic-article',// Meta title and description set in view action
    locals: {
      currentSection: 'more',
      showSearchInMobileMenu: true,
    }
  },

  'GET /case-study/*': {
    skipAssets: false,
    action: 'articles/view-case-study',// Meta title and description set in view action
    locals: {
      currentSection: 'customers',
    }
  },// handles /case-study/foo

  'GET /securing': {
    skipAssets: false,
    action: 'articles/view-articles',// Meta title and description set in view action
    locals: {
      currentSection: 'more',
    }
  },

  'GET /securing/*': {
    skipAssets: false,
    action: 'articles/view-basic-article',// Meta title and description set in view action
    locals: {
      currentSection: 'more',
    }
  },// handles /securing/foo

  'GET /releases': {
    skipAssets: false,
    action: 'articles/view-articles',// Meta title and description set in view action
    locals: {
      currentSection: 'more',
    }
  },

  'GET /releases/*': {
    skipAssets: false,
    action: 'articles/view-basic-article',// Meta title and description set in view action
    locals: {
      currentSection: 'more',
      showSearchInMobileMenu: true,
    }
  },// handles /releases/foo

  'GET /guides': {
    skipAssets: false,
    action: 'articles/view-articles',// Meta title and description set in view action
    locals: {
      currentSection: 'more',
    }
  },

  'GET /guides/*': {
    skipAssets: false,
    action: 'articles/view-basic-article',// Meta title and description set in view action
    locals: {
      currentSection: 'more',
      showSearchInMobileMenu: true,
    }
  },// handles /guides/foo

  'GET /announcements': {
    skipAssets: false,
    action: 'articles/view-articles',// Meta title and description set in view action
    locals: {
      currentSection: 'more',
    }
  },

  'GET /announcements/*': {
    skipAssets: false,
    action: 'articles/view-basic-article',// Meta title and description set in view action
    locals: {
      currentSection: 'more',
      showSearchInMobileMenu: true,
    }
  },// handles /announcements/foo

  'GET /newsletters': {
    skipAssets: false,
    action: 'articles/view-articles',// Meta title and description set in view action
    locals: {
      currentSection: 'more',
    }
  },

  'GET /newsletters/*': {
    skipAssets: false,
    action: 'articles/view-basic-article',// Meta title and description set in view action
    locals: {
      currentSection: 'more',
    }
  },// handles /newsletters/foo

  'GET /industry-news': {
    skipAssets: false,
    action: 'articles/view-articles',// Meta title and description set in view action
    locals: {
      currentSection: 'more',
    }
  },

  'GET /industry-news/*': {
    skipAssets: false,
    action: 'articles/view-basic-article',// Meta title and description set in view action
    locals: {
      currentSection: 'more',
    }
  },// handles /industry-news/foo

  'GET /podcasts': {
    skipAssets: false,
    action: 'articles/view-articles',// Meta title and description set in view action
    locals: {
      currentSection: 'more',
    }
  },

  'GET /podcasts/*': {
    skipAssets: false,
    action: 'articles/view-basic-article',// Meta title and description set in view action
    locals: {
      currentSection: 'more',
    }
  },// handles /podcasts/foo

  'GET /engineering': {
    skipAssets: false,
    action: 'articles/view-articles',// Meta title and description set in view action
    locals: {
      currentSection: 'more',
    }
  },

  'GET /engineering/*': {
    skipAssets: false,
    action: 'articles/view-basic-article',// Meta title and description set in view action
    locals: {
      currentSection: 'more',
    }
  },// handles /engineering/foo

  'GET /report': {
    skipAssets: false,
    action: 'articles/view-articles',// Meta title and description set in view action
    locals: {
      currentSection: 'more',
    }
  },

  'GET /report/*': {
    skipAssets: false,
    action: 'articles/view-basic-article',// Meta title and description set in view action
    locals: {
      currentSection: 'more',
    }
  },// handles /engineering/foo

  'GET /docs/?*': {
    skipAssets: false,
    action: 'docs/view-basic-documentation',// Meta title and description set in view action
    locals: {
      currentSection: 'documentation',
    }
  },// handles /docs and /docs/foo/bar

  'GET /handbook/?*': {
    skipAssets: false,
    action: 'handbook/view-basic-handbook',// Meta title and description set in view action
    locals: {
      currentSection: 'more',
    }
  },// handles /handbook and /handbook/foo/bar

  'GET /new-license': {
    action: 'customers/view-new-license',
    locals: {
      hideHeaderLinks: true,
      hideFooterLinks: true,
      pageTitleForMeta: 'Get Fleet Premium',
      pageDescriptionForMeta: 'Generate your quote and start using Fleet Premium today.',
    }
  },
  'GET /login': {
    action: 'entrance/view-login',
    locals: {
      showConfigurationProfileLayout: true,
      pageTitleForMeta: 'Log in',
      pageDescriptionForMeta: 'Log in to Fleet.',
    }
  },
  'GET /customers/dashboard': {
    action: 'customers/view-dashboard',
    locals: {
      hideHeaderLinks: true,
      hideFooterLinks: true,
      pageTitleForMeta: 'Customer dashboard',
      pageDescriptionForMeta: 'View and edit information about your Fleet Premium license.',
    }
  },
  'GET /customers/update-subscription': { action: 'customers/redirect-to-stripe-billing-portal' },
  'GET /customers/forgot-password': {
    action: 'entrance/view-forgot-password',
    locals: {
      hideHeaderLinks: true,
      hideFooterLinks: true,
      pageTitleForMeta: 'Forgot password',
      pageDescriptionForMeta: 'Recover the password for your Fleet customer account.',
    }
  },
  'GET /customers/new-password': {
    action: 'entrance/view-new-password',
    locals: {
      hideHeaderLinks: true,
      hideFooterLinks: true,
      pageTitleForMeta: 'New password',
      pageDescriptionForMeta: 'Change the password for your Fleet customer account.',
    }
  },

  'GET /reports/state-of-device-management': {
    action: 'reports/view-state-of-device-management',
    locals: {
      pageTitleForMeta: 'State of device management',
      pageDescriptionForMeta: 'We surveyed 200+ security practitioners to discover the state of device management in 2022. Click here to learn about their struggles and best practices.',
    }
  },

  'GET /admin/email-preview': {
    action: 'admin/view-email-templates',
    locals: {
      hideFooterLinks: true,
      showAdminLinks: true,
    },
  },

  'GET /admin/email-preview/*': {
    action: 'admin/view-email-template-preview',
    skipAssets: true,
    locals: {
      hideFooterLinks: true,
      showAdminLinks: true,
    },
  },

  'GET /admin/sandbox-waitlist': {
    action: 'admin/view-sandbox-waitlist',
    locals: {
      hideFooterLinks: true,
      showAdminLinks: true,
    },
  },

  'GET /tables/:tableName': {
    action: 'docs/view-osquery-table-details',// Meta title and description set in view action
    locals: {
      currentSection: 'documentation',
    }
  },

  'GET /admin/generate-license': {
    action: 'admin/view-generate-license',
    locals: {
      hideFooterLinks: true,
      showAdminLinks: true,
    }
  },

  'GET /admin/reset-trial': {
    action: 'admin/view-reset-trial',
    locals: {
      hideFooterLinks: true,
      showAdminLinks: true,
    }
  },

  'GET /admin/superadmins': {
    action: 'admin/view-superadmins',
    locals: {
      hideFooterLinks: true,
      showAdminLinks: true,
    }
  },

  'GET /admin/profile-generator-usage': {
    action: 'admin/view-profile-generator-usage',
    locals: {
      hideFooterLinks: true,
      showAdminLinks: true,
    }
  },


  'GET /connect-vanta': {
    action: 'view-connect-vanta',
  },

  'GET /vanta-authorization': {
    action: 'view-vanta-authorization',
  },

  'GET /device-management': {
    action: 'view-device-management',
    locals: {
      pageTitleForMeta: 'Device management (MDM, EMM, and UEM)',
      pageDescriptionForMeta: 'Enterprise MDM and unified endpoint management (UEM) for macOS, Windows, Linux, iOS, iPadOS, Android, and ChromeOS. Manage your devices in any browser or use git to make changes as code.',
      currentSection: 'platform',
    }
  },

  'GET /endpoint-governance': {
    action: 'view-endpoint-governance',
    locals: {
      pageTitleForMeta: 'Endpoint governance',
      pageDescriptionForMeta: 'Secure every extension, package, and AI tool running on your devices.',
      currentSection: 'platform',
    }
  },

  'GET /software-management': {
    action: 'view-software-management',
    locals: {
      pageTitleForMeta: 'Software management',
      pageDescriptionForMeta: 'Pick from a curated software catalog or upload your own custom packages. Configure custom installation scripts if you need or let Fleet do it for you.',
      currentSection: 'platform',
    }
  },

  'GET /support': {
    action: 'view-support',
    locals: {
      pageTitleForMeta: 'Support',
      pageDescriptionForMeta: 'Ask a question, chat with engineers, or get in touch with the Fleet team.',
      currentSection: 'more',
    }
  },

  'GET /integrations': {
    action: 'docs/view-integrations-directory',// Meta title set in view action
    locals: {
      pageDescriptionForMeta: 'Integrate IT ticketing systems, SIEM and SOAR platforms, custom IT workflows, and more.',
      currentSection: 'documentation',
    }
  },
  'GET /integrate/:categorySlug': {
    action: 'docs/view-integrations-directory',// Meta title set in view action
    locals: {
      pageDescriptionForMeta: 'Integrate IT ticketing systems, SIEM and SOAR platforms, custom IT workflows, and more.',
      currentSection: 'documentation',
    }
  },
  'GET /integrate/:categorySlug/:integrationSlug': {
    action: 'docs/view-integration-details',// Meta title and description set in view action
    locals: {
      currentSection: 'documentation',
    }
  },

  'GET /better': {
    action: 'view-transparency',
    locals: {
      pageDescriptionForMeta: 'Discover how Fleet simplifies IT and security, prioritizing privacy, transparency, and trust for end users.',
      pageTitleForMeta: 'Better with Fleet',
    }
  },

  // Hardware pages. Order matters: fixed paths before :manufacturer.
  'GET /hardware': {
    action: 'hardware/view-hardware-index',
    locals: {
      pageTitleForMeta: 'Hardware',
      pageDescriptionForMeta: 'The devices companies use, what they run, and how they\'re managed.',
    }
  },
  'GET /hardware/type/:formFactorId': { action: 'hardware/view-hardware-form-factor' },
  'GET /hardware/:manufacturer': { action: 'hardware/view-hardware-maker' },
  'GET /hardware/:manufacturer/:deviceName': { action: 'hardware/view-hardware-device' },

  'GET /customers': {
    action: 'view-customers',
    locals: {
      pageTitleForMeta: 'What people are saying',
      pageDescriptionForMeta: 'See what people are saying about Fleet.',
      currentSection: 'customers',
    }
  },

  'GET /software-catalog': {
    action: 'docs/view-app-library',
    locals: {
      pageTitleForMeta: 'Apps',
      pageDescriptionForMeta: 'Install Fleet-maintained apps on your hosts without the need for additional configuration. Activate self-service for your end users.',
    }
  },

  'GET /software-catalog/:appIdentifier': {
    action: 'docs/view-app-details',// Meta title and description set in view action
  },

  'GET /query-generator': {
    action: 'query-generator/view-query-generator',
  },

  'GET /os-settings': {
    action: 'docs/view-os-settings',
    locals: {
      currentSection: 'more',
      pageTitleForMeta: 'OS settings',
      pageDescriptionForMeta: 'Generate OS settings in CSP, .mobileconfig, and DDM format',
    }
  },

  'GET /configuration-builder': {
    action: 'view-configuration-builder',
    locals: {
      showConfigurationProfileLayout: true,
    }
  },

  'GET /remediate': {
    action: 'microsoft-proxy/view-remediate',
    locals: {
      showConfigurationProfileLayout: true,
      disableChatbotAndIndexing: true,
    }
  },

  'GET /turn-on-mdm': {
    action: 'microsoft-proxy/view-turn-on-mdm',
    locals: {
      showConfigurationProfileLayout: true,
      disableChatbotAndIndexing: true,
    }
  },

  'GET /try': {
    action: 'view-fleet-premium-trial-or-redirect',
    locals: {
      showConfigurationProfileLayout: true,
    }
  },

  'GET /okta-conditional-access-error': {
    action: 'view-okta-conditional-access-error',
    locals: {
      showConfigurationProfileLayout: true,
      disableChatbotAndIndexing: true,
    }
  },

  'GET /google-conditional-access/done': {
    action: 'google-proxy/view-google-conditional-access-done',
    locals: {
      showConfigurationProfileLayout: true,
      disableChatbotAndIndexing: true,
    }
  },

  'GET /google-conditional-access/not-allowed': {
    action: 'google-proxy/view-google-conditional-access-not-allowed',
    locals: {
      showConfigurationProfileLayout: true,
      disableChatbotAndIndexing: true,
    }
  },

  'GET /google-conditional-access/not-found': {
    action: 'google-proxy/view-google-conditional-access-not-found',
    locals: {
      showConfigurationProfileLayout: true,
      disableChatbotAndIndexing: true,
    }
  },

  'GET /google-conditional-access/error': {
    action: 'google-proxy/view-google-conditional-access-error',
    locals: {
      showConfigurationProfileLayout: true,
      disableChatbotAndIndexing: true,
    }
  },

  'GET /microsoft-conditional-access/done': {
    action: 'microsoft-proxy/view-microsoft-conditional-access-done',
    locals: {
      showConfigurationProfileLayout: true,
      disableChatbotAndIndexing: true,
    }
  },

  'GET /microsoft-conditional-access/not-allowed': {
    action: 'microsoft-proxy/view-microsoft-conditional-access-not-allowed',
    locals: {
      showConfigurationProfileLayout: true,
      disableChatbotAndIndexing: true,
    }
  },

  'GET /microsoft-conditional-access/error': {
    action: 'microsoft-proxy/view-microsoft-conditional-access-error',
    locals: {
      showConfigurationProfileLayout: true,
      disableChatbotAndIndexing: true,
    }
  },

  'GET /legal/terms': {
    action: 'legal/view-terms',
  },

  'GET /legal/privacy': {
    action: 'legal/view-privacy',
  },

  'GET /fast-track': {
    action: 'view-fast-track',
    locals: {
      pageTitleForMeta: 'Fleet Fast-track',
      pageDescriptionForMeta: 'Fast-track helps your team enroll devices, set up workflows, and validate configurations with Fleet experts, to get Fleet ready for production.'
    }
  },

  'GET /workshops': {
    action: 'view-workshops',
    locals: {
      pageTitleForMeta: 'Workshops',
      pageDescriptionForMeta: 'Join Fleet’s GitOps workshop to learn configuration-as-code for managing devices at scale. See every change, undo any error, and repeat every success.',
    }
  },

  'GET /compare': {
    action: 'view-compare',
    locals: {
      pageTitleForMeta: 'Compare Fleet',
      pageDescriptionForMeta: 'Side-by-side comparisons of Fleet and the device management tools IT teams run today.',
    }
  },

  'GET /compare/:slug': {
    action: 'articles/view-basic-comparison'
  },

  'GET /infrastructure-as-code': {
    action: 'view-infrastructure-as-code',
    locals: {
      pageTitleForMeta: 'Infrastructure as code',
      pageDescriptionForMeta: 'See every change, undo any error, repeat every success. Fleet\'s infrastructure as code approach lets you manage every endpoint setting in version-controlled YAML.',
      currentSection: 'platform',
    }
  },

  'GET /deployment': {
    action: 'view-deployment',
    locals: {
      pageTitleForMeta: 'Deploy Fleet anywhere',
      pageDescriptionForMeta: 'Run Fleet on-premise, in your private cloud (AWS, Azure, GCP), or air-gapped environments. Or let us handle it with Fleet Cloud. The only MDM with zero infrastructure lock-in.',
      currentSection: 'platform'
    }
  },

  'GET /linux': {
    action: 'view-linux-management',
    locals: {
      pageTitleForMeta: 'Linux MDM and device management',
      pageDescriptionForMeta: 'Linux MDM for every distro. Automate patching, monitor compliance, and unify Linux, macOS, and Windows device management in one place.',
      currentSection: 'platform',
    }
  },

  'GET /whitepapers/:slug': {
    action: 'articles/view-basic-whitepaper'
  },

  'GET /whitepapers': {
    action: 'articles/view-articles',
    locals: {
      currentSection: 'more',
    }
  },

  'GET /partners': {
    action: 'view-partners',
    locals: {
      pageTitleForMeta: 'Partners',
      pageDescriptionForMeta: 'Join Fleet’s partner program. Sell, integrate, and deliver device management with open APIs, flexible deployment, and support from the Fleet team.'
    }
  },

  'GET /webinars': {
    action: 'articles/view-articles',
    locals: {
      currentSection: 'more'
    }
  },

  'GET /webinars/:slug': {
    action: 'articles/view-basic-webinar',
    locals: {
      currentSection: 'more'
    }
  },

  'GET /download': {
    action: 'view-download',
    locals: {
      pageTitleForMeta: 'Download fleetctl',
      pageDescriptionForMeta: 'Download fleetctl, Fleet\'s CLI for managing hosts, applying configurations, running reports, and interacting with the Fleet API.'
    }
  },

  'GET /security-and-control': {
    action: 'view-security-and-control',
    locals: {
      pageTitleForMeta: 'Security & control',
      pageDescriptionForMeta: 'Control what belongs on your devices and detect vulnerabilities automatically.',
    }
  },

  'GET /ai': {
    action: 'view-ai-in-it',
    locals: {
      pageTitleForMeta: 'AI-powered IT',
      pageDescriptionForMeta: 'AI in IT means more than answering questions. See how Fleet lets AI safely make changes across your fleet, with you in control.',
      currentSection: 'platform',
    }
  },

  'GET /capex-savings': {
    action: 'view-capex-savings',
    locals: {
      pageTitleForMeta: 'Capex savings',
      pageDescriptionForMeta: 'Fleet collects real performance data from every device, so you can see which computers need replacing, which ones don\'t, and safely defer refresh cycles.',
    }
  },

  'GET /arch-linux-management': {
    action: 'view-arch-linux-management',
    locals: {
      pageTitleForMeta: 'Arch Linux management',
      pageDescriptionForMeta: 'Manage Linux devices with full visibility and control. Automate patching, monitor compliance, and unify Linux, macOS, and Windows in one place.',
    }
  },

  'GET /omarchy': {
    action: 'view-omarchy',
    locals: {
      pageTitleForMeta: 'Omarchy management',
      pageDescriptionForMeta: 'Manage Omarchy like you manage macOS and Windows. Give employees the distro they want without losing compliance and control.',
    }
  },

  'GET /europe': {
    action: 'view-europe',
    locals: {
      pageTitleForMeta: 'Device management for Europe',
      pageDescriptionForMeta: 'Keep device data in the EU. Manage Windows, macOS, Linux, and mobile devices from one independent platform.',
    }
  },

  'GET /aviation': {
    action: 'view-aviation',
    locals: {
      pageTitleForMeta: 'Device management for aviation',
      pageDescriptionForMeta: 'More efficient, lower cost, and more secure. Fleet is AI-native device management for all your endpoints.',
    }
  },

  'GET /cybersecurity': {
    action: 'view-cybersecurity',
    locals: {
      pageTitleForMeta: 'Device management for cybersecurity companies',
      pageDescriptionForMeta: 'AI-native device management for cybersecurity companies. See which AI agents and apps are running on every Mac, PC, and Linux machine, and check that your security controls are working.',
    }
  },

  'GET /pharma': {
    action: 'view-pharma',
    locals: {
      pageTitleForMeta: 'Pharma 4.0',
      pageDescriptionForMeta: 'Move device management from batch to continuous. Fleet patches Mac, iPhone, iPad, Windows, and Linux continuously, records every change like a batch record, and uses AI to handle the fundamentals.',
      currentSection: 'platform',
    }
  },

  'GET /windows': {
    action: 'view-windows',
    locals: {
      pageTitleForMeta: 'AI-native Windows management',
      pageDescriptionForMeta: 'Patch apps, answer questions in seconds, and manage every Windows setting. Say what you need done, approve the change, and Fleet handles the rest.',
      currentSection: 'platform',
    }
  },

  'GET /apple': {
    action: 'view-apple',
    locals: {
      pageTitleForMeta: 'AI-native Apple device management',
      pageDescriptionForMeta: 'Patch apps, answer questions in seconds, and manage every Mac, iPhone, and iPad. Say what you need done, approve the change, and Fleet handles the rest.',
      currentSection: 'platform',
    }
  },

  //  ╦  ╔═╗╔╗╔╔╦╗╦╔╗╔╔═╗  ╔═╗╔═╗╔═╗╔═╗╔═╗
  //  ║  ╠═╣║║║ ║║║║║║║ ╦  ╠═╝╠═╣║ ╦║╣ ╚═╗
  //  ╩═╝╩ ╩╝╚╝═╩╝╩╝╚╝╚═╝  ╩  ╩ ╩╚═╝╚═╝╚═╝

  'GET /lp/patch-faster': {
    action: 'landing-pages/view-patch-faster',
    locals: {
      hideHeaderLinks: true,
      pageTitleForMeta: 'Stop waiting on your MDM catalog. Automated patch management with Fleet',
      pageDescriptionForMeta: 'Fleet\'s maintained app catalog and automated patch policies update every device on a regular, predictable cadence, with no manual repackaging. Ask what\'s patched and get an answer in seconds.'
    }
  },

  'GET /lp/replace-jamf': {
    action: 'landing-pages/view-replace-jamf',
    locals: {
      hideHeaderLinks: true,
      pageTitleForMeta: 'Replace Jamf with AI-native device management',
      pageDescriptionForMeta: 'Replace Jamf with Fleet, AI-native device management for Apple, Windows, and Linux. Make changes in plain language, review every change, and move Macs without a wipe.'
    }
  },

  'GET /lp/autonomous-endpoint-management': {
    action: 'landing-pages/view-autonomous-endpoint-management',
    locals: {
      hideHeaderLinks: true,
      pageTitleForMeta: 'Autonomous endpoint management',
      pageDescriptionForMeta: 'Patch at exploit speed. The average time-to-exploitation is now 1.3 days. Fleet updates devices automatically across every major OS, and a person approves every change.',
    }
  },

  'GET /lp/apple-mdm': {
    action: 'landing-pages/view-apple-mdm',
    locals: {
      hideHeaderLinks: true,
      pageTitleForMeta: 'Apple MDM: AI-native, open source Mac device management',
      pageDescriptionForMeta: 'Fleet is AI-native, open source Apple MDM for modern IT and security teams. Enroll, configure, and secure Mac, iPhone, and iPad with Apple Business Manager, FileVault, and DDM. Self-hosted or Fleet-hosted.',
    }
  },

  'GET /lp/android-mdm': {
    action: 'landing-pages/view-android-mdm',
    locals: {
      hideHeaderLinks: true,
      pageTitleForMeta: 'Android MDM: AI-native, open source Android device management',
      pageDescriptionForMeta: 'Fleet is AI-native, open source Android MDM for modern IT and security teams. Enroll, configure, and secure Android phones and tablets with Android Enterprise, Work Profile, and managed Google Play. Self-hosted or Fleet-hosted.',
    }
  },

  'GET /lp/windows-mdm': {
    action: 'landing-pages/view-windows-mdm',
    locals: {
      hideHeaderLinks: true,
      pageTitleForMeta: 'Windows MDM: AI-native, open source Windows device management',
      pageDescriptionForMeta: 'Fleet is AI-native, open source Windows MDM for modern IT teams. Enroll, configure, and secure Windows 10 and 11 with zero touch and no Microsoft license required. Self-hosted or Fleet-hosted.',
    }
  },

  'GET /lp/on-premise': {
    action: 'landing-pages/view-on-premise',
    locals: {
      hideHeaderLinks: true,
      pageTitleForMeta: 'On-premise device management: AI-native and self-hosted',
      pageDescriptionForMeta: 'Fleet is AI-native, open source device management that runs entirely on your infrastructure, including air-gapped networks. Every feature ships to self-hosted on the same day as Fleet Cloud, and your data never leaves your network.',
    }
  },

  'GET /lp/open-source': {
    action: 'landing-pages/view-open-source',
    locals: {
      hideHeaderLinks: true,
      pageTitleForMeta: 'Open source MDM | Self-hosted device management',
      pageDescriptionForMeta: 'Fleet is AI-native, open-source MDM for macOS, Windows, Linux, iOS, and Android. Self-hosted device management with every line of code public on GitHub.',
    }
  },

  'GET /lp/open-by-design': {
    action: 'landing-pages/view-open-by-design',
    locals: {
      hideHeaderLinks: true,
      pageTitleForMeta: 'Open, AI-native device management for every OS',
      pageDescriptionForMeta: 'Manage, patch, and secure Apple, Windows, Linux, and Android devices from one open platform.',
    }
  },


  //  ╦  ╔═╗╔═╗╔═╗╔═╗╦ ╦  ╦═╗╔═╗╔╦╗╦╦═╗╔═╗╔═╗╔╦╗╔═╗
  //  ║  ║╣ ║ ╦╠═╣║  ╚╦╝  ╠╦╝║╣  ║║║╠╦╝║╣ ║   ║ ╚═╗
  //  ╩═╝╚═╝╚═╝╩ ╩╚═╝ ╩   ╩╚═╚═╝═╩╝╩╩╚═╚═╝╚═╝ ╩ ╚═╝
  //  ┌─  ┌─┐┌─┐┬─┐  ┌┐ ┌─┐┌─┐┬┌─┬ ┬┌─┐┬─┐┌┬┐┌─┐  ┌─┐┌─┐┌┬┐┌─┐┌─┐┌┬┐  ─┐
  //  │   ├┤ │ │├┬┘  ├┴┐├─┤│  ├┴┐│││├─┤├┬┘ ││└─┐  │  │ ││││├─┘├─┤ │    │
  //  └─  └  └─┘┴└─  └─┘┴ ┴└─┘┴ ┴└┴┘┴ ┴┴└──┴┘└─┘  └─┘└─┘┴ ┴┴  ┴ ┴ ┴o  ─┘
  // Add redirects here for deprecated/legacy links, so that they go to an appropriate new place instead of just being broken when pages move or get renamed.
  //
  // For example:
  // If we were going to change fleetdm.com/company/about to fleetdm.com/company/story, we might do something like:
  // ```
  // 'GET /company/about': '/company/story',
  // ```
  //
  // Or another example, if we were to rename a doc page:
  // ```
  // 'GET /docs/using-fleet/learn-how-to-use-fleet': '/docs/using-fleet/fleet-for-beginners',
  // ```
  'GET /jamf-alternative': '/replace-jamf',
  'GET /linux-management': (req, res) => { return res.redirect(301, '/linux' + (req.url.includes('?') ? req.url.slice(req.url.indexOf('?')) : '')); },
  'GET /customer-stories': '/customers',
  'GET /testimonials': '/customers',
  // 'GET /try': '/get-started',
  'GET /docs/deploying/fleet-public-load-testing': '/docs/deploying/load-testing',
  'GET /handbook/customer-experience': '/handbook/customers',
  'GET /handbook/brand': '/handbook/product-design',
  'GET /guides/deploying-fleet-on-aws-with-terraform': '/deploy/deploying-fleet-on-aws-with-terraform',
  'GET /guides/deploying-fleet-on-render': '/deploy/deploying-fleet-on-render',
  'GET /use-cases/correlate-network-connections-with-community-id-in-osquery': '/guides/correlate-network-connections-with-community-id-in-osquery',
  'GET /use-cases/converting-unix-timestamps-with-osquery': '/guides/converting-unix-timestamps-with-osquery',
  'GET /use-cases/ebpf-the-future-of-osquery-on-linux': '/securing/ebpf-the-future-of-osquery-on-linux',
  'GET /use-cases/fleet-quick-tips-querying-procdump-eula-has-been-accepted': '/guides/fleet-quick-tips-querying-procdump-eula-has-been-accepted',
  'GET /use-cases/generate-process-trees-with-osquery': '/guides/generate-process-trees-with-osquery',
  'GET /use-cases/get-and-stay-compliant-across-your-devices-with-fleet': '/securing/get-and-stay-compliant-across-your-devices-with-fleet',
  'GET /use-cases/import-and-export-queries-and-packs-in-fleet': '/guides/import-and-export-queries-and-packs-in-fleet',
  'GET /guides/import-and-export-queries-and-packs-in-fleet': '/guides/import-and-export-queries-in-fleet',
  'GET /guides/deploy-security-agents': '/guides/deploy-software-packages',
  'GET /software-inventory': '/guides/software-inventory-reference',
  'GET /guides/manage-boostrap-package-with-gitops': '/guides/manage-bootstrap-package-with-gitops',
  'GET /guides/configuring-default-teams-for-devices-in-fleet': '/guides/configuring-default-fleets-for-devices-in-fleet',
  'GET /use-cases/locate-assets-with-osquery': '/guides/locate-assets-with-osquery',
  'GET /use-cases/osquery-a-tool-to-easily-ask-questions-about-operating-systems': '/guides/osquery-a-tool-to-easily-ask-questions-about-operating-systems',
  'GET /use-cases/osquery-consider-joining-against-the-users-table': '/guides/osquery-consider-joining-against-the-users-table',
  'GET /use-cases/stay-on-course-with-your-security-compliance-goals': '/guides/stay-on-course-with-your-security-compliance-goals',
  'GET /use-cases/using-elasticsearch-and-kibana-to-visualize-osquery-performance': '/guides/using-elasticsearch-and-kibana-to-visualize-osquery-performance',
  'GET /use-cases/work-may-be-watching-but-it-might-not-be-as-bad-as-you-think': '/securing/work-may-be-watching-but-it-might-not-be-as-bad-as-you-think',
  'GET /docs/contributing/testing': '/docs/contributing/getting-started/testing-and-local-development',
  'GET /handbook/company/ceo-handbook': '/handbook/ceo',
  'GET /handbook/growth': '/handbook/marketing',
  'GET /handbook/community': '/handbook/marketing',
  'GET /handbook/marketing': '/handbook/product-marketing',
  'GET /handbook/marketing/markdown-guide': '/handbook/company/writing',
  'GET /handbook/marketing/commonly-used-terms': '/handbook/company/communications#commonly-used-terms',
  'GET /handbook/marketing/content-style-guide': '/handbook/company/communications#writing',
  'GET /handbook/marketing/editor-guide/': '/handbook/company/communications#github',
  'GET /handbook/marketing/docs-handbook/': '/handbook/company/communications#docs',
  'GET /handbook/marketing/website-handbook/': '/handbook/company/communications#website',
  'GET /handbook/quality': '/handbook/engineering#quality',
  'GET /success-stories': '/customers',
  'GET /device-management/fleet-user-stories-f100': '/customers',
  'GET /device-management/fleet-user-stories-schrodinger': '/customers',
  'GET /device-management/fleet-user-stories-wayfair': '/customers',
  'GET /handbook/security': '/handbook/it/security',
  'GET /handbook/digital-experience/security': '/handbook/it/security',
  'GET /handbook/business-operations/security-policies': '/handbook/it/security',
  'GET /handbook/business-operations/application-security': '/handbook/it/security',
  'GET /handbook/business-operations/security-audits': '/handbook/it/security',
  'GET /handbook/business-operations/security': '/handbook/it/security',
  'GET /handbook/business-operations/vendor-questionnaires': '/handbook/it/security',
  'GET /handbook/handbook': '/handbook/company/handbook',
  'GET /handbook/company/handbook': '/handbook/company/writing',
  'GET /handbook/company/development-groups': '/handbook/company/product-groups',
  'GET /docs/using-fleet/mdm-macos-settings': '/docs/using-fleet/mdm-custom-macos-settings',
  'GET /platform': '/',
  'GET /handbook/company/senior-software-backend-engineer': 'https://www.linkedin.com/posts/mikermcneil_in-addition-to-our-product-quality-specialist-activity-7067711903166279680-6CMH',
  'GET /handbook/business-operations/ceo-handbook': '/handbook/ceo',
  'GET /handbook/business-operations/people-operations': '/handbook/company/communications#hiring',
  'GET /handbook/demand': '/handbook/marketing/',
  'GET /handbook/customers': '/handbook/sales/',
  'GET /handbook/product': '/handbook/product-design',
  'GET /handbook/business-operations': '/handbook/finance',
  'GET /handbook/digital-experience': '/handbook/it',

  'GET /docs': '/docs/get-started/why-fleet',
  'GET /docs/get-started': '/docs/get-started/why-fleet',
  'GET /docs/rest-api': '/docs/api/rest-api',
  'GET /docs/rest-api/rest-api': '/docs/api/rest-api',
  'GET /docs/configuration': '/docs/configuration/fleet-server-configuration',
  'GET /docs/contributing': 'https://github.com/fleetdm/fleet/tree/main/docs/Contributing',
  'GET /docs/deploy': '/docs/deploy/introduction',
  'GET /docs/using-fleet/faq': '/docs/get-started/faq',
  'GET /docs/using-fleet/monitoring-fleet': '/docs/deploy/monitoring-fleet',
  'GET /docs/using-fleet/adding-hosts': '/docs/using-fleet/enroll-hosts#install-fleetd',
  'GET /docs/using-fleet/fleetd': '/docs/using-fleet/enroll-hosts',
  'GET /docs/using-fleet/teams': '/docs/using-fleet/segment-hosts',
  'GET /docs/using-fleet/permissions': '/docs/using-fleet/manage-access',
  'GET /docs/using-fleet/chromeos': '/docs/using-fleet/enroll-chromebooks',
  'GET /docs/using-fleet/rest-api': '/docs/api/rest-api',
  'GET /docs/using-fleet/configuration-files': '/docs/configuration/configuration-files/',
  'GET /docs/using-fleet/application-security': '/handbook/finance/application-security',
  'GET /docs/using-fleet/security-audits': '/handbook/it/security-audits',
  'GET /docs/using-fleet/process-file-events': '/guides/querying-process-file-events-table-on-centos-7',
  'GET /docs/using-fleet/audit-activities': '/docs/using-fleet/audit-logs',
  'GET /docs/using-fleet/detail-queries-summary': '/docs/using-fleet/understanding-host-vitals',
  'GET /docs/using-fleet/orbit': '/docs/using-fleet/enroll-hosts',
  'GET /docs/deploying': '/docs/deploy',
  'GET /docs/deploying/faq': '/docs/get-started/faq',
  'GET /docs/deploying/introduction': '/docs/deploy/introduction',
  'GET /docs/deploy/introduction': '/docs/deploy/deploy-fleet',
  'GET /docs/deploying/reference-architectures': '/docs/deploy/reference-architectures',
  'GET /docs/deploying/upgrading-fleet': '/docs/deploy/upgrading-fleet',
  'GET /docs/deploying/server-installation': '/docs/deploy/server-installation',
  'GET /docs/deploying/cloudgov': '/docs/deploy/cloudgov',
  'GET /docs/deploying/configuration': '/docs/configuration/fleet-server-configuration',
  'GET /docs/deploying/fleetctl-agent-updates': '/docs/using-fleet/update-agents',
  'GET /docs/deploying/debugging': '/handbook/engineering/debugging',
  'GET /docs/deploying/load-testing': '/handbook/engineering/load-testing',
  'GET /docs/contributing/configuration': '/docs/configuration/configuration-files',
  'GET /docs/contributing/*': {
    skipAssets: true,
    fn: (req, res) => {
      return res.redirect('https://github.com/fleetdm/fleet/tree/main/docs/Contributing');
    }
  },
  'GET /docs/contributing/orbit-development-and-release-strategy': '/docs/contributing/workflows/fleetd-development-and-release-strategy',
  'GET /docs/contributing/run-locally-built-orbit': '/docs/contributing/getting-started/run-locally-built-fleetd',
  'GET /deploy/deploying-fleet-on-render': '/docs/deploy/deploy-on-render',
  'GET /deploy/deploy-fleet-on-hetzner-cloud': '/docs/deploy/deploy-on-hetzner-cloud',
  'GET /deploy': '/docs/deploy',
  'GET /deploy/deploying-fleet-on-aws-with-terraform': '/docs/deploy/deploy-on-aws-with-terraform',
  'GET /docs/deploy/server-installation': '/docs/deploy/introduction',
  'GET /handbook/company/ceo': '/handbook/ceo',
  'GET /handbook/communications': '/handbook/company/communications',
  'GET /handbook/leadership': '/handbook/company/leadership',
  'GET /handbook/product-groups': '/handbook/company/product-groups',
  'GET /handbook/company/go-to-market-groups': '/handbook/company/go-to-market-operations',
  'GET /handbook/company/customer-solutions-architect': '/handbook/company/open-positions/customer-solutions-architect',
  'GET /handbook/company/software-engineer': '/handbook/company/open-positions/software-engineer',
  'GET /handbook/company/software-engineer-windows-go': '/handbook/company/open-positions/software-engineer-windows-go',
  'GET /handbook/company/open-positions/technical-product-designer': '/handbook/company/open-positions/product-designer',
  'GET /osquery-management': '/endpoint-ops',
  'GET /guides/using-github-actions-to-apply-configuration-profiles-with-fleet': 'https://fleetdm.com/docs/configuration/yaml-files',
  'GET /docs/using-fleet/mdm-macos-updates': '/docs/using-fleet/mdm-os-updates',
  'GET /example-windows-profile': 'https://github.com/fleetdm/fleet/tree/360fa7d1cd309007b7bbf00c6b6643ffeda74d99/it-and-security/lib/windows/configuration-profiles',// « resuable link for OS settings doc page
  'GET /docs/using-fleet/mdm-custom-macos-settings': '/docs/using-fleet/mdm-custom-os-settings',
  'GET /customers/login': '/login',
  'GET /customers/register': '/register',
  'GET /try-fleet/login': '/login',
  'GET /try-fleet/register': '/register',
  'GET /customers/new-license': '/new-license',
  'GET /try-fleet/fleetctl-preview': '/try-fleet',
  'GET /upgrade': '/pricing',
  'GET /docs/deploy/system-d': '/docs/deploy/reference-architectures#systemd',
  'GET /docs/deploy/proxies': '/docs/deploy/reference-architectures#using-a-proxy',
  'GET /docs/deploy/public-ip': '/docs/deploy/reference-architectures#public-ips-of-devices',
  'GET /docs/deploy/monitoring-fleet': '/docs/deploy/reference-architectures#monitoring-fleet',
  'GET /docs/deploy/deploy-fleet-on-aws-ecs': '/guides/deploy-fleet-on-aws-ecs',
  'GET /docs/deploy/deploy-fleet-on-centos': '/guides/deploy-fleet-on-centos',
  'GET /docs/deploy/cloudgov': '/guides/deploy-fleet-on-cloudgov',
  'GET /docs/deploy/deploy-on-aws-with-terraform': '/guides/deploy-fleet-on-aws-with-terraform',
  'GET /docs/deploy/deploy-on-hetzner-cloud': '/guides/deploy-fleet-on-hetzner-cloud',
  'GET /docs/deploy/deploy-on-render': '/guides/deploy-fleet-on-render',
  'GET /docs/deploy/deploy-fleet-on-kubernetes': '/guides/deploy-fleet-on-kubernetes',
  'GET /docs/using-fleet/mdm-macos-setup': '/docs/using-fleet/mdm-setup',
  'GET /transparency': '/better',
  'GET /docs/configuration/configuration-files': '/docs/using-fleet/gitops',
  'GET /try-fleet/explore-data': '/tables/account_policy_data',
  'GET /try-fleet/explore-data/:hostPlatform/:tableName': {
    fn: (req, res) => {
      return res.redirect('/tables/' + req.param('tableName'));
    }
  },
  'GET /docs/using-fleet/fleet-ui': (req, res) => { return res.redirect(301, '/guides/reports'); },
  'GET /docs/using-fleet/learn-how-to-use-fleet': (req, res) => { return res.redirect(301, '/guides/reports'); },
  'GET /docs/using-fleet/fleetctl-cli': (req, res) => { return res.redirect(301, '/guides/fleetctl'); },
  'GET /docs/using-fleet/fleet-desktop': (req, res) => { return res.redirect(301, '/guides/fleet-desktop'); },
  'GET /docs/using-fleet/enroll-hosts': (req, res) => { return res.redirect(301, '/guides/enroll-hosts'); },
  'GET /docs/using-fleet/manage-access': (req, res) => { return res.redirect(301, '/guides/role-based-access'); },
  'GET /docs/using-fleet/segment-hosts': (req, res) => { return res.redirect(301, '/guides/fleets'); },
  'GET /docs/using-fleet/supported-browsers': (req, res) => { return res.redirect(301, '/docs/get-started/faq'); },
  'GET /docs/using-fleet/supported-host-operating-systems': (req, res) => { return res.redirect(301, '/docs/get-started/faq'); },
  'GET /docs/using-fleet/gitops': (req, res) => { return res.redirect(301, '/docs/configuration/yaml-files'); },
  'GET /docs/using-fleet/mdm-setup': (req, res) => { return res.redirect(301, '/guides/macos-mdm-setup'); },
  'GET /docs/using-fleet/mdm-migration-guide': (req, res) => { return res.redirect(301, '/guides/mdm-migration'); },
  'GET /docs/using-fleet/mdm-os-updates': (req, res) => { return res.redirect(301, '/guides/enforce-os-updates'); },
  'GET /docs/using-fleet/mdm-disk-encryption': (req, res) => { return res.redirect(301, '/guides/enforce-disk-encryption'); },
  'GET /docs/using-fleet/mdm-custom-os-settings': (req, res) => { return res.redirect(301, '/guides/custom-os-settings'); },
  'GET /docs/using-fleet/mdm-macos-setup-experience': (req, res) => { return res.redirect(301, '/guides/macos-setup-experience'); },
  'GET /docs/using-fleet/scripts': (req, res) => { return res.redirect(301, '/guides/scripts'); },
  'GET /docs/using-fleet/automations': (req, res) => { return res.redirect(301, '/guides/automations'); },
  'GET /docs/using-fleet/vulnerability-processing': (req, res) => { return res.redirect(301, '/guides/vulnerability-processing'); },
  'GET /docs/using-fleet/cis-benchmarks': (req, res) => { return res.redirect(301, '/guides/cis-benchmarks'); },
  'GET /docs/using-fleet/osquery-process': (req, res) => { return res.redirect(301, '/guides/osquery-watchdog'); },
  'GET /docs/using-fleet/update-agents': (req, res) => { return res.redirect(301, '/guides/fleetd-updates'); },
  'GET /docs/using-fleet/usage-statistics': (req, res) => { return res.redirect(301, '/guides/fleet-usage-statistics'); },
  'GET /docs/using-fleet/downgrading-fleet': (req, res) => { return res.redirect(301, '/guides/downgrade-fleet'); },
  'GET /docs/using-fleet/enroll-chromebooks': (req, res) => { return res.redirect(301, '/guides/chrome-os'); },
  'GET /docs/using-fleet/audit-logs': '/docs/api/global-audit-logs',
  'GET /docs/using-fleet/understanding-host-vitals': (req, res) => { return res.redirect(301, 'https://github.com/fleetdm/fleet/blob/main/docs/Contributing/host-vitals/understanding-host-vitals.md'); },
  'GET /docs/using-fleet/standard-query-library': (req, res) => { return res.redirect(301, '/guides/report-library'); },
  'GET /docs/using-fleet/mdm-commands': (req, res) => { return res.redirect(301, '/guides/mdm-commands'); },
  'GET /docs/using-fleet/log-destinations': (req, res) => { return res.redirect(301, '/guides/log-destinations'); },
  'GET /guides/how-to-uninstall-osquery': (req, res) => { return res.redirect(301, '/guides/how-to-uninstall-fleetd'); },
  'GET /guides/sysadmin-diaries-lost-device': (req, res) => { return res.redirect(301, '/guides/lock-wipe-hosts'); },
  'GET /guides/teams': (req, res) => { return res.redirect(301, '/guides/fleets'); },
  'GET /guides/secret-variables': '/guides/secrets-in-scripts-and-configuration-profiles',
  'GET /guides/configuration-profiles': '/guides/custom-os-settings',
  'GET /guides/ndes-scep-proxy': '/guides/connect-end-user-to-wifi-with-certificate',
  'GET /guides/install-fleet-maintained-apps-on-macos-hosts': '/guides/fleet-maintained-apps',
  'GET /guides/queries': '/guides/reports',
  'GET /guides/standard-query-library': '/guides/report-library',
  'GET /app-library': '/software-catalog',
  'GET /app-library/:appIdentifier': {
    fn: (req, res) => {
      return res.redirect('/software-catalog/' + req.param('appIdentifier'));
    }
  },
  'GET /pdfs/fleet-leave-behind-deck.pdf': '/pdfs/fleet-ai-device-management-patching-and-governance-for-every-os.pdf',
  // Release note article redirects.
  'GET /releases/fleet-3.10.0': '/releases/fleet-3-10-0',
  'GET /releases/fleet-3.12.0': '/releases/fleet-3-12-0',
  'GET /releases/fleet-3.13.0': '/releases/fleet-3-13-0',
  'GET /releases/fleet-3.5.0': '/releases/fleet-3-5-0',
  'GET /releases/fleet-3.6.0': '/releases/fleet-3-6-0',
  'GET /releases/fleet-3.7.1': '/releases/fleet-3-7-1',
  'GET /releases/fleet-3.8.0': '/releases/fleet-3-8-0',
  'GET /releases/fleet-3.9.0': '/releases/fleet-3-9-0',
  'GET /releases/fleet-4.0.0': '/releases/fleet-4-0-0',
  'GET /releases/fleet-4.1.0': '/releases/fleet-4-1-0',
  'GET /releases/fleet-4.10.0': '/releases/fleet-4-10-0',
  'GET /releases/fleet-4.12.0': '/releases/fleet-4-12-0',
  'GET /releases/fleet-4.11.0': '/releases/fleet-4-11-0',
  'GET /releases/fleet-4.13.0': '/releases/fleet-4-13-0',
  'GET /releases/fleet-4.15.0': '/releases/fleet-4-15-0',
  'GET /releases/fleet-3.11.0': '/releases/fleet-3-11-0',
  'GET /releases/fleet-4.16.0': '/releases/fleet-4-16-0',
  'GET /releases/fleet-4.17.0': '/releases/fleet-4-17-0',
  'GET /releases/fleet-4.18.0': '/releases/fleet-4-18-0',
  'GET /releases/fleet-4.19.0': '/releases/fleet-4-19-0',
  'GET /releases/fleet-4.2.0': '/releases/fleet-4-2-0',
  'GET /releases/fleet-4.21.0': '/releases/fleet-4-21-0',
  'GET /releases/fleet-4.14.0': '/releases/fleet-4-14-0',
  'GET /releases/fleet-4.22.0': '/releases/fleet-4-22-0',
  'GET /releases/fleet-4.20.0': '/releases/fleet-4-20-0',
  'GET /releases/fleet-4.23.0': '/releases/fleet-4-23-0',
  'GET /releases/fleet-4.24.0': '/releases/fleet-4-24-0',
  'GET /releases/fleet-4.25.0': '/releases/fleet-4-25-0',
  'GET /releases/fleet-4.27.0': '/releases/fleet-4-27-0',
  'GET /releases/fleet-4.26.0': '/releases/fleet-4-26-0',
  'GET /releases/fleet-4.28.0': '/releases/fleet-4-28-0',
  'GET /releases/fleet-4.29.0': '/releases/fleet-4-29-0',
  'GET /releases/fleet-4.30.0': '/releases/fleet-4-30-0',
  'GET /releases/fleet-4.31.0': '/releases/fleet-4-31-0',
  'GET /releases/fleet-4.3.0': '/releases/fleet-4-3-0',
  'GET /releases/fleet-4.32.0': '/releases/fleet-4-32-0',
  'GET /releases/fleet-4.33.0': '/releases/fleet-4-33-0',
  'GET /releases/fleet-4.34.0': '/releases/fleet-4-34-0',
  'GET /releases/fleet-4.36.0': '/releases/fleet-4-36-0',
  'GET /releases/fleet-4.38.0': '/releases/fleet-4-38-0',
  'GET /releases/fleet-4.39.0': '/releases/fleet-4-39-0',
  'GET /releases/fleet-4.35.0': '/releases/fleet-4-35-0',
  'GET /releases/fleet-4.4.0': '/releases/fleet-4-4-0',
  'GET /releases/fleet-4.37.0': '/releases/fleet-4-37-0',
  'GET /releases/fleet-4.40.0': '/releases/fleet-4-40-0',
  'GET /releases/fleet-4.42.0': '/releases/fleet-4-42-0',
  'GET /releases/fleet-4.43.0': '/releases/fleet-4-43-0',
  'GET /releases/fleet-4.44.0': '/releases/fleet-4-44-0',
  'GET /releases/fleet-4.41.0': '/releases/fleet-4-41-0',
  'GET /releases/fleet-4.45.0': '/releases/fleet-4-45-0',
  'GET /releases/fleet-4.46.0': '/releases/fleet-4-46-0',
  'GET /releases/fleet-4.47.0': '/releases/fleet-4-47-0',
  'GET /releases/fleet-4.49.0': '/releases/fleet-4-49-0',
  'GET /releases/fleet-4.5.0': '/releases/fleet-4-5-0',
  'GET /releases/fleet-4.50.0': '/releases/fleet-4-50-0',
  'GET /releases/fleet-4.51.0': '/releases/fleet-4-51-0',
  'GET /releases/fleet-4.48.0': '/releases/fleet-4-48-0',
  'GET /releases/fleet-4.53.0': '/releases/fleet-4-53-0',
  'GET /releases/fleet-4.55.0': '/releases/fleet-4-55-0',
  'GET /releases/fleet-4.56.0': '/releases/fleet-4-56-0',
  'GET /releases/fleet-4.54.0': '/releases/fleet-4-54-0',
  'GET /releases/fleet-4.58.0': '/releases/fleet-4-58-0',
  'GET /releases/fleet-4.59.0': '/releases/fleet-4-59-0',
  'GET /releases/fleet-4.57.0': '/releases/fleet-4-57-0',
  'GET /releases/fleet-4.6.0': '/releases/fleet-4-6-0',
  'GET /releases/fleet-4.60.0': '/releases/fleet-4-60-0',
  'GET /releases/fleet-4.7.0': '/releases/fleet-4-7-0',
  'GET /releases/fleet-4.8.0': '/releases/fleet-4-8-0',
  'GET /releases/fleet-4.61.0': '/releases/fleet-4-61-0',
  'GET /releases/fleet-4.9.0': '/releases/fleet-4-9-0',
  'GET /announcements/nvd-api-2.0': '/announcements/nvd-api-2-0',
  'GET /releases/osquery-5.11.0': '/releases/osquery-5-11-0',
  'GET /releases/osquery-5.8.1': '/releases/osquery-5-8-1',
  'GET /announcements/one-agent-fewer-tools-fewer-gaps': '/articles/one-agent-fewer-tools-fewer-gaps',
  'GET /announcements/i-work-in-operations-i-deployed-fleet-in-minutes': '/articles/i-work-in-operations-i-deployed-fleet-in-minutes',
  'GET /announcements/not-everything-runs-in-kubernete': '/articles/not-everything-runs-in-kubernete',
  'GET /guides/macos-mdm-setup': '/guides/apple-mdm-setup',
  'GET /guides/macos-setup-experience': '/guides/setup-experience',
  'GET /guides/install-vpp-apps-on-macos-using-fleet': '/guides/install-app-store-apps',
  'GET /articles/fleet-management-software': '/compare/jamf-vs-intune-vs-fleet',
  'GET /articles/mdm-providers-compared': '/compare/workspace-one-vs-fleet',
  'GET /articles/fleet-vs-jamf-pro-ninjaone-mdm-comparison': '/compare/jamf-vs-ninjaone-vs-fleet',
  'GET /compare/jamf': '/compare/jamf-vs-fleet',
  'GET /compare/fleet-vs-workspace-one': '/compare/workspace-one-vs-fleet',
  'GET /compare/fleet-vs-jamf-vs-intune': '/compare/jamf-vs-intune-vs-fleet',
  'GET /articles/fleet-vs-jamf-vs-iru-mdm-comparison': '/compare/jamf-vs-iru-vs-fleet',
  'GET /articles/fleet-vs-jamf-vs-iru-kandji-mdm-comparison': '/compare/jamf-vs-iru-vs-fleet',
  'GET /webinars/device-management-that-actually-works-for-it/watch': '/webinars/device-management-that-actually-works-for-it',
  'GET /webinars/beyond-the-hype-practical-ai-for-device-management/watch': '/webinars/beyond-the-hype-practical-ai-for-device-management',
  'GET /webinars/the-trust-gap-in-endpoint-management/watch': '/webinars/the-trust-gap-in-endpoint-management',

  // Software catalog redirects
  'GET /software-catalog/abstract': '/software-catalog/abstract-darwin',
  'GET /software-catalog/adobe-acrobat-pro': '/software-catalog/adobe-acrobat-pro-darwin',
  'GET /software-catalog/adobe-acrobat-reader': '/software-catalog/adobe-acrobat-reader-darwin',
  'GET /software-catalog/010-editor': '/software-catalog/010-editor-darwin',
  'GET /software-catalog/1password': '/software-catalog/1password-darwin',
  'GET /software-catalog/adobe-digital-editions': '/software-catalog/adobe-digital-editions-darwin',
  'GET /software-catalog/8x8-work': '/software-catalog/8x8-work-darwin',
  'GET /software-catalog/asana': '/software-catalog/asana-darwin',
  'GET /software-catalog/android-studio': '/software-catalog/android-studio-darwin',
  'GET /software-catalog/bbedit': '/software-catalog/bbedit-darwin',
  'GET /software-catalog/anydesk': '/software-catalog/anydesk-darwin',
  'GET /software-catalog/beyond-compare': '/software-catalog/beyond-compare-darwin',
  'GET /software-catalog/box-drive': '/software-catalog/box-drive-darwin',
  'GET /software-catalog/brave-browser': '/software-catalog/brave-browser-darwin',
  'GET /software-catalog/camtasia': '/software-catalog/camtasia-darwin',
  'GET /software-catalog/chatgpt-atlas': '/software-catalog/chatgpt-atlas-darwin',
  'GET /software-catalog/canva': '/software-catalog/canva-darwin',
  'GET /software-catalog/citrix-workspace': '/software-catalog/citrix-workspace-darwin',
  'GET /software-catalog/cisco-jabber': '/software-catalog/cisco-jabber-darwin',
  'GET /software-catalog/chatgpt': '/software-catalog/chatgpt-darwin',
  'GET /software-catalog/clion': '/software-catalog/clion-darwin',
  'GET /software-catalog/cloudflare-warp': '/software-catalog/cloudflare-warp-darwin',
  'GET /software-catalog/claude': '/software-catalog/claude-darwin',
  'GET /software-catalog/clickup': '/software-catalog/clickup-darwin',
  'GET /software-catalog/cyberduck': '/software-catalog/cyberduck-darwin',
  'GET /software-catalog/dcv-viewer': '/software-catalog/dcv-viewer-darwin',
  'GET /software-catalog/cursor': '/software-catalog/cursor-darwin',
  'GET /software-catalog/datagrip': '/software-catalog/datagrip-darwin',
  'GET /software-catalog/docker': '/software-catalog/docker-darwin',
  'GET /software-catalog/adobe-creative-cloud': '/software-catalog/adobe-creative-cloud-darwin',
  'GET /software-catalog/displaylink': '/software-catalog/displaylink-darwin',
  'GET /software-catalog/figma': '/software-catalog/figma-darwin',
  'GET /software-catalog/discord': '/software-catalog/discord-darwin',
  'GET /software-catalog/dropbox': '/software-catalog/dropbox-darwin',
  'GET /software-catalog/drawio': '/software-catalog/drawio-darwin',
  'GET /software-catalog/firefox': '/software-catalog/firefox-darwin',
  'GET /software-catalog/goland': '/software-catalog/goland-darwin',
  'GET /software-catalog/gitkraken': '/software-catalog/gitkraken-darwin',
  'GET /software-catalog/google-chrome': '/software-catalog/google-chrome-darwin',
  'GET /software-catalog/github': '/software-catalog/github-darwin',
  'GET /software-catalog/grammarly-desktop': '/software-catalog/grammarly-desktop-darwin',
  'GET /software-catalog/granola': '/software-catalog/granola-darwin',
  'GET /software-catalog/google-drive': '/software-catalog/google-drive-darwin',
  'GET /software-catalog/imazing': '/software-catalog/imazing-darwin',
  'GET /software-catalog/imazing-profile-editor': '/software-catalog/imazing-darwin',
  'GET /software-catalog/insomnia': '/software-catalog/insomnia-darwin',
  'GET /software-catalog/intellij-idea-ce': '/software-catalog/intellij-idea-darwin',
  'GET /software-catalog/intellij-idea': '/software-catalog/intellij-idea-darwin',
  'GET /software-catalog/little-snitch': '/software-catalog/little-snitch-darwin',
  'GET /software-catalog/intune-company-portal': '/software-catalog/intune-company-portal-darwin',
  'GET /software-catalog/jetbrains-toolbox': '/software-catalog/jetbrains-toolbox-darwin',
  'GET /software-catalog/linear-linear': '/software-catalog/linear-linear-darwin',
  'GET /software-catalog/loom': '/software-catalog/loom-darwin',
  'GET /software-catalog/lulu': '/software-catalog/lulu-darwin',
  'GET /software-catalog/microsoft-excel': '/software-catalog/microsoft-excel-darwin',
  'GET /software-catalog/messenger': '/software-catalog/messenger-darwin',
  'GET /software-catalog/microsoft-edge': '/software-catalog/microsoft-edge-darwin',
  'GET /software-catalog/logi-options+': '/software-catalog/logi-options+-darwin',
  'GET /software-catalog/microsoft-teams': '/software-catalog/microsoft-teams-darwin',
  'GET /software-catalog/microsoft-powerpoint': '/software-catalog/microsoft-powerpoint-darwin',
  'GET /software-catalog/microsoft-onenote': '/software-catalog/microsoft-onenote-darwin',
  'GET /software-catalog/iterm2': '/software-catalog/iterm2-darwin',
  'GET /software-catalog/microsoft-word': '/software-catalog/microsoft-word-darwin',
  'GET /software-catalog/mysqlworkbench': '/software-catalog/mysqlworkbench-darwin',
  'GET /software-catalog/notion-calendar': '/software-catalog/notion-calendar-darwin',
  'GET /software-catalog/notion': '/software-catalog/notion-darwin',
  'GET /software-catalog/microsoft-outlook': '/software-catalog/microsoft-outlook-darwin',
  'GET /software-catalog/nordvpn': '/software-catalog/nordvpn-darwin',
  'GET /software-catalog/omnigraffle': '/software-catalog/omnigraffle-darwin',
  'GET /software-catalog/nudge': '/software-catalog/nudge-darwin',
  'GET /software-catalog/omnissa-horizon-client': '/software-catalog/omnissa-horizon-client-darwin',
  'GET /software-catalog/opera': '/software-catalog/opera-darwin',
  'GET /software-catalog/p4v': '/software-catalog/p4v-darwin',
  'GET /software-catalog/onedrive': '/software-catalog/onedrive-darwin',
  'GET /software-catalog/miro': '/software-catalog/miro-darwin',
  'GET /software-catalog/phpstorm': '/software-catalog/phpstorm-darwin',
  'GET /software-catalog/postman': '/software-catalog/postman-darwin',
  'GET /software-catalog/podman-desktop': '/software-catalog/podman-desktop-darwin',
  'GET /software-catalog/privileges': '/software-catalog/privileges-darwin',
  'GET /software-catalog/pritunl': '/software-catalog/pritunl-darwin',
  'GET /software-catalog/pycharm-ce': '/software-catalog/pycharm-ce-darwin',
  'GET /software-catalog/proton-mail': '/software-catalog/proton-mail-darwin',
  'GET /software-catalog/rancher': '/software-catalog/rancher-darwin',
  'GET /software-catalog/pycharm': '/software-catalog/pycharm-darwin',
  'GET /software-catalog/parallels': '/software-catalog/parallels-darwin',
  'GET /software-catalog/rectangle': '/software-catalog/rectangle-darwin',
  'GET /software-catalog/rider': '/software-catalog/rider-darwin',
  'GET /software-catalog/rubymine': '/software-catalog/rubymine-darwin',
  'GET /software-catalog/signal': '/software-catalog/signal-darwin',
  'GET /software-catalog/santa': '/software-catalog/santa-darwin',
  'GET /software-catalog/slack': '/software-catalog/slack-darwin',
  'GET /software-catalog/spotify': '/software-catalog/spotify-darwin',
  'GET /software-catalog/rustrover': '/software-catalog/rustrover-darwin',
  'GET /software-catalog/tableplus': '/software-catalog/tableplus-darwin',
  'GET /software-catalog/sublime-text': '/software-catalog/sublime-text-darwin',
  'GET /software-catalog/tailscale-app': '/software-catalog/tailscale-app-darwin',
  'GET /software-catalog/telegram': '/software-catalog/telegram-darwin',
  'GET /software-catalog/teleport-connect': '/software-catalog/teleport-connect-darwin',
  'GET /software-catalog/teamviewer': '/software-catalog/teamviewer-darwin',
  'GET /software-catalog/todoist-app': '/software-catalog/todoist-app-darwin',
  'GET /software-catalog/teleport-suite': '/software-catalog/teleport-suite-darwin',
  'GET /software-catalog/twingate': '/software-catalog/twingate-darwin',
  'GET /software-catalog/thunderbird': '/software-catalog/thunderbird-darwin',
  'GET /software-catalog/vlc': '/software-catalog/vlc-darwin',
  'GET /software-catalog/visual-studio-code': '/software-catalog/visual-studio-code-darwin',
  'GET /software-catalog/webex': '/software-catalog/webex-darwin',
  'GET /software-catalog/wrike': '/software-catalog/wrike-darwin',
  'GET /software-catalog/whatsapp': '/software-catalog/whatsapp-darwin',
  'GET /software-catalog/webstorm': '/software-catalog/webstorm-darwin',
  'GET /software-catalog/zed': '/software-catalog/zed-darwin',
  'GET /software-catalog/windows-app': '/software-catalog/windows-app-darwin',
  'GET /software-catalog/tunnelblick': '/software-catalog/tunnelblick-darwin',
  'GET /software-catalog/yubico-yubikey-manager': '/software-catalog/yubico-yubikey-manager-darwin',
  'GET /software-catalog/zoom': '/software-catalog/zoom-darwin',
  'GET /software-catalog/vnc-viewer': '/software-catalog/vnc-viewer-darwin',
  'GET /apps': '/software-catalog',// This is mostly for mikermcneil who keeps trying to type the old url.
  'GET /register': '/login#register',
  'GET /handbook/finance/security': '/handbook/it/security',
  'GET /fleet-gitops': '/infrastructure-as-code',
  'GET /report-generator': '/query-generator',
  'GET /queries': '/reports',
  'GET /queries/:slug': {
    fn: (req, res) => {
      return res.redirect(301, '/reports/' + req.param('slug'));
    }
  },
  'GET /meetups': '/workshops',
  'GET /replace-jamf': (req, res) => { let originalQueryString = req.url.match(/\?(.+)$/) ? '?' + req.url.match(/\?(.+)$/)[1] : ''; return res.redirect(301, sails.config.custom.baseUrl + '/lp/replace-jamf' + originalQueryString); },
  'GET /on-premise': (req, res) => { let originalQueryString = req.url.match(/\?(.+)$/) ? '?' + req.url.match(/\?(.+)$/)[1] : ''; return res.redirect(301, sails.config.custom.baseUrl + '/lp/on-premise' + originalQueryString); },
  'GET /imagine/apple-mdm': (req, res) => { let originalQueryString = req.url.match(/\?(.+)$/) ? '?' + req.url.match(/\?(.+)$/)[1] : ''; return res.redirect(301, sails.config.custom.baseUrl + '/lp/apple-mdm' + originalQueryString); },
  'GET /autonomous-endpoint-management': (req, res) => { let originalQueryString = req.url.match(/\?(.+)$/) ? '?' + req.url.match(/\?(.+)$/)[1] : ''; return res.redirect(301, sails.config.custom.baseUrl + '/lp/autonomous-endpoint-management' + originalQueryString); },
  'GET /imagine/open-source': (req, res) => { let originalQueryString = req.url.match(/\?(.+)$/) ? '?' + req.url.match(/\?(.+)$/)[1] : ''; return res.redirect(301, sails.config.custom.baseUrl + '/lp/open-source' + originalQueryString); },
  'GET /orchestration': '/visibility-and-reporting',
  'GET /gitops-workshop': (req, res) => { let originalQueryString = req.url.match(/\?(.+)$/) ? '?' + req.url.match(/\?(.+)$/)[1] : ''; return res.redirect(301, sails.config.custom.baseUrl + '/workshops' + originalQueryString); },
  'GET /gitops-workshops': '/workshops',
  'GET /guides/seamless-mdm-migration': '/support',
  'GET /visibility-and-reporting': '/endpoint-governance',
  'GET /guides/software-inventory': '/guides/software-inventory-reference',
  'GET /guides/sysadmin-diaries-restoring-fleetd': '/guides/reinstall-fleetd-on-hosts-that-stop-reporting',
  //  ╔╦╗╦╔═╗╔═╗  ╦═╗╔═╗╔╦╗╦╦═╗╔═╗╔═╗╔╦╗╔═╗   ┬   ╔╦╗╔═╗╦ ╦╔╗╔╦  ╔═╗╔═╗╔╦╗╔═╗
  //  ║║║║╚═╗║    ╠╦╝║╣  ║║║╠╦╝║╣ ║   ║ ╚═╗  ┌┼─   ║║║ ║║║║║║║║  ║ ║╠═╣ ║║╚═╗
  //  ╩ ╩╩╚═╝╚═╝  ╩╚═╚═╝═╩╝╩╩╚═╚═╝╚═╝ ╩ ╚═╝  └┘   ═╩╝╚═╝╚╩╝╝╚╝╩═╝╚═╝╩ ╩═╩╝╚═╝

  // Convenience
  // =============================================================================================================
  // Things that people are used to typing in to the URL and just randomly trying.
  //
  // For example, a clever user might try to visit fleetdm.com/documentation, not knowing that Fleet's website
  // puts this kind of thing under /docs, NOT /documentation.  These "convenience" redirects are to help them out.
  'GET /admin': '/admin/email-preview',
  'GET /demo': '/contact?talkToUs',
  'GET /renew': 'https://calendly.com/zayhanlon/fleet-renewal-discussion',
  'GET /documentation': '/docs',
  'GET /contribute': '/docs/contributing',
  'GET /install': '/fleetctl-preview',
  'GET /company': '/company/about',
  'GET /company/about': '/handbook', // FUTURE: brief "about" page explaining the origins of the company
  'GET /company/contact': '/contact',
  'GET /legal': '/legal/terms',
  'GET /terms': '/legal/terms',
  'GET /legal/dpa': 'https://drive.google.com/file/d/1COccvlNJzxqxqZj0Q7ZXGV64REo6WUXT/view?usp=sharing',// Fleet Data Processing Addendum, referenced in Section 12.2 of the subscription terms.
  'GET /handbook/security/github': '/handbook/security#git-hub-security',
  'GET /slack': '/support',// Note: This redirect is used on error pages and email templates in the Fleet UI.
  'GET /docs/using-fleet/updating-fleet': '/docs/deploying/upgrading-fleet',
  'GET /blog': '/articles',
  'GET /brand': '/logos',
  'GET /get-started': '/try-fleet',
  'GET /g': (req, res) => { let originalQueryStringWithAmp = req.url.match(/\?(.+)$/) ? '&' + req.url.match(/\?(.+)$/)[1] : ''; return res.redirect(301, sails.config.custom.baseUrl + '/?meet-fleet' + originalQueryStringWithAmp); },
  'GET /test-fleet-sandbox': '/register',
  'GET /unsubscribe': (req, res) => { let originalQueryString = req.url.match(/\?(.+)$/) ? req.url.match(/\?(.+)$/)[1] : ''; return res.redirect(301, sails.config.custom.baseUrl + '/api/v1/unsubscribe-from-marketing-emails?' + originalQueryString); },
  'GET /unsubscribe-from-newsletter': (req, res) => { let originalQueryString = req.url.match(/\?(.+)$/) ? req.url.match(/\?(.+)$/)[1] : ''; return res.redirect(301, sails.config.custom.baseUrl + '/api/v1/unsubscribe-from-all-newsletters?' + originalQueryString); },
  'GET /tables': '/tables/account_policy_data',
  'GET /vitals': '/vitals/battery',
  'GET /imagine/launch-party': 'https://www.eventbrite.com/e/601763519887',
  'GET /blackhat2023': 'https://github.com/fleetdm/fleet/tree/main/tools/blackhat-mdm', // Assets from @marcosd4h & @zwass Black Hat 2023 talk
  'GET /fleetctl-preview': '/try-fleet',
  'GET /try-fleet/sandbox-expired': '/try-fleet',
  'GET /try-fleet/sandbox': '/try-fleet',
  'GET /try-fleet/waitlist': '/try-fleet',
  'GET /endpoint-operations': '/endpoint-ops',// « just in case we type it the wrong way
  'GET /example-dep-profile': 'https://github.com/fleetdm/fleet/blob/main/it-and-security/lib/macos/enrollment-profiles/automatic-enrollment.dep.json',
  'GET /vulnerability-management': (req, res) => { let originalQueryString = req.url.match(/\?(.+)$/) ? '?' + req.url.match(/\?(.+)$/)[1] : ''; return res.redirect(301, sails.config.custom.baseUrl + '/software-management' + originalQueryString); },
  'GET /endpoint-ops': (req, res) => { let originalQueryString = req.url.match(/\?(.+)$/) ? '?' + req.url.match(/\?(.+)$/)[1] : ''; return res.redirect(301, sails.config.custom.baseUrl + '/orchestration' + originalQueryString); },
  'GET /observability': (req, res) => { let originalQueryString = req.url.match(/\?(.+)$/) ? '?' + req.url.match(/\?(.+)$/)[1] : ''; return res.redirect(301, sails.config.custom.baseUrl + '/orchestration' + originalQueryString); },
  'GET /signup': '/login#register',

  'GET /jnuc-2025': '/articles/free-migration-from-jamf-to-fleet',
  'GET /announcements/global-cloud-platform-simplifies-device-management-with-fleet': '/case-study/fastly',
  'GET /announcements/consolidate-multiple-tools-with-fleet': '/case-study/stripe',
  'GET /announcements/foursquare-quickly-migrates-to-fleet': '/case-study/foursquare',

  'GET /downloads': '/download',
  'GET /deals': '/partners#deals',
  'GET /partner': '/partners',
  'GET /integrate': (req, res) => { return res.redirect(301, '/integrations' + (req.url.includes('?') ? req.url.slice(req.url.indexOf('?')) : '')); },
  'GET /zta': '/integrate/identity-provider',
  'GET /pki': '/integrate/certificates',
  'GET /integrate/idp': '/integrate/identity-provider',
  'GET /integrate/conditional-access': '/integrate/identity-provider',
  'GET /integrate/oem': '/integrate/zero-touch-enrollment',
  'GET /integrate/zte': '/integrate/zero-touch-enrollment',
  'GET /integrate/edr': '/integrate/endpoint-protection',
  'GET /integrate/ai': '/integrate/ai-models',
  'GET /integrate/telemetry': '/integrate/data-lake-and-siem',
  'GET /integrate/itsm': '/integrate/ticketing',
  'GET /integrate/iac': '/integrate/infrastructure-as-code',
  'GET /integrate/itam': '/integrate/it-asset-management',
  'GET /integrate/zta/okta': '/integrate/idp/okta',
  'GET /integrate/zta/microsoft': '/integrate/idp/entra',
  'GET /integrate/idp/ad': '/integrate/idp/active-directory',
  'GET /integrate/crowdstrike': '/integrate/edr/crowdstrike',
  'GET /integrate/sentinel-one': '/integrate/edr/sentinel-one',
  'GET /integrate/idp/custom': '/integrate/build-anything',
  'GET /integrate/telemetry/webhooks': '/integrate/build-anything',
  'GET /integrate/itsm/webhooks': '/integrate/build-anything',

  // fleetdm.com URL plan (Nov 2026): temporary (302) redirects to the closest existing page, until dedicated pages exist.
  // Permanent (301) redirects are only used for pure aliases of another planned URL, so a future page only changes one line.
  'GET /unified-endpoint-management': '/device-management',
  'GET /uem': (req, res) => { return res.redirect(301, '/unified-endpoint-management' + (req.url.includes('?') ? req.url.slice(req.url.indexOf('?')) : '')); },
  'GET /mobile-device-management': '/device-management',
  'GET /ai-governance': '/endpoint-governance',
  'GET /byod': '/articles/build-byod-security-program',
  'GET /lp/on-premises': (req, res) => { return res.redirect(301, '/lp/on-premise' + (req.url.includes('?') ? req.url.slice(req.url.indexOf('?')) : '')); },
  'GET /vs': '/compare',
  'GET /vs/microsoft-intune': '/compare/jamf-vs-intune-vs-fleet',
  'GET /vs/jamf': '/compare/jamf-vs-fleet',
  'GET /vs/workspace-one': '/compare/workspace-one-vs-fleet',
  'GET /vs/microsoft-e3-e5-e7': '/articles/intune-isnt-free-what-the-microsoft-365-bundle-really-costs',

  // Shortlinks for texting friends, radio ads, etc
  'GET /mdm': '/device-management?utm_content=mdm',// « alias for radio ad
  'GET /it': '/observability?utm_content=eo-it',
  'GET /seceng': '/observability?utm_content=eo-security',
  'GET /vm': '/software-management?utm_content=vm',

  // Microsoft conditional access
  'GET /microsoft-compliance-partner/remediate': '/remediate',
  'GET /microsoft-compliance-partner/enroll': '/turn-on-mdm',

  // Fleet UI
  // =============================================================================================================
  // Redirects for external links from the Fleet UI & CLI, including to fleetdm.com and to external websites not
  // maintained by Fleet. These help avoid broken links by reducing surface area of links to maintain in the UI.

  'GET /learn-more-about/yaml-software': 'https://fleetdm.com/docs/configuration/yaml-files#software',
  'GET /learn-more-about/yaml-packages': 'https://fleetdm.com/docs/configuration/yaml-files#packages',
  'GET /learn-more-about/yaml-fleet-maintained-apps': 'https://fleetdm.com/docs/configuration/yaml-files#fleet-maintained-apps',
  'GET /learn-more-about/uninstalling-windows-software': 'https://support.microsoft.com/en-us/windows/uninstall-or-remove-apps-and-programs-in-windows-4b55f974-2cc6-2d2b-d092-5905080eaf98',
  'GET /learn-more-about/tarball-archives': 'https://fleetdm.com/guides/deploy-software-packages',
  'GET /learn-more-about/reinstall-software': '/guides/automatic-software-install-in-fleet#templates-for-policy-queries',
  'GET /learn-more-about/abm-apps': 'https://business.apple.com/#/main/appsandbooks',
  'GET /learn-more-about/chromeos-updates': 'https://support.google.com/chrome/a/answer/6220366',
  'GET /learn-more-about/just-in-time-provisioning': '/docs/deploy/single-sign-on-sso#just-in-time-jit-user-provisioning',
  'GET /learn-more-about/os-updates': '/docs/using-fleet/mdm-os-updates',
  'GET /sign-in-to/microsoft-automatic-enrollment-tool': 'https://entra.microsoft.com',
  'GET /learn-more-about/custom-os-settings': '/docs/using-fleet/mdm-custom-os-settings',
  'GET /learn-more-about/ndes': 'https://learn.microsoft.com/en-us/windows-server/identity/ad-cs/network-device-enrollment-service-overview', // TODO: Confirm URL
  'GET /learn-more-about/setup-ndes': '/guides/ndes-scep-proxy',
  'GET /learn-more-about/certificate-authorities': '/guides/connect-end-user-to-wifi-with-certificate',
  'GET /learn-more-about/idp-email': 'https://fleetdm.com/docs/api/rest-api#get-human-device-mapping',
  'GET /learn-more-about/enrolling-hosts': '/docs/using-fleet/adding-hosts',
  'GET /learn-more-about/setup-assistant': '/guides/setup-experience',
  'GET /learn-more-about/policy-automations': '/docs/using-fleet/automations#policy-automations',
  'GET /install-wine': 'https://github.com/fleetdm/fleet/blob/main/assets/scripts/install-wine.sh',
  'GET /learn-more-about/creating-service-accounts': 'https://console.cloud.google.com/projectselector2/iam-admin/serviceaccounts/create?walkthrough_id=iam--create-service-account&pli=1#step_index=1',
  'GET /learn-more-about/google-workspace-domains': 'https://admin.google.com/ac/domains/manage',
  'GET /learn-more-about/domain-wide-delegation': 'https://admin.google.com/ac/owl/domainwidedelegation',
  'GET /learn-more-about/enabling-calendar-api': 'https://console.cloud.google.com/apis/library/calendar-json.googleapis.com',
  'GET /learn-more-about/downgrading': '/docs/using-fleet/downgrading-fleet',
  'GET /learn-more-about/add-hosts-to-license': '/guides/add-hosts-to-your-fleet-premium-license',
  'GET /learn-more-about/fleetd': '/docs/get-started/anatomy#fleetd',
  'GET /learn-more-about/rotating-enroll-secrets': 'https://github.com/fleetdm/fleet/blob/main/docs/Contributing/guides/cli/fleetctl-apply.md#rotating-enroll-secrets',
  'GET /learn-more-about/audit-logs': '/docs/api/global-audit-logs',
  'GET /learn-more-about/host-audit-logs': '/docs/api/host-audit-logs',
  'GET /learn-more-about/calendar-events': '/announcements/fleet-in-your-calendar-introducing-maintenance-windows',
  'GET /learn-more-about/setup-windows-mdm': '/guides/windows-mdm-setup',
  'GET /learn-more-about/end-user-migration-workflow': '/guides/mdm-migration#end-user-workflow',
  'GET /learn-more-about/turn-on-apple-mdm': '/guides/apple-mdm-setup#turn-on-apple-mdm',
  'GET /learn-more-about/setup-abm': '/guides/apple-mdm-setup#apple-business-ab',
  'GET /learn-more-about/renew-apns': '/guides/apple-mdm-setup#renew-apns',
  'GET /learn-more-about/renew-abm': '/guides/apple-mdm-setup#renew-ab',
  'GET /learn-more-about/add-vpp': '/guides/apple-mdm-setup#volume-purchasing-program-vpp',
  'GET /learn-more-about/renew-vpp': '/guides/apple-mdm-setup#renew-vpp',
  'GET /learn-more-about/abm-issues': '/guides/apple-mdm-setup#troubleshooting',
  'GET /learn-more-about/fleet-server-private-key': '/docs/configuration/fleet-server-configuration#server-private-key',
  'GET /learn-more-about/agent-options': '/docs/configuration/agent-configuration',
  'GET /learn-more-about/enable-user-collection': '/docs/using-fleet/gitops#features',
  'GET /learn-more-about/host-identifiers': '/docs/api/rest-api#get-host-by-identifier',
  'GET /learn-more-about/uninstall-fleetd': '/guides/how-to-uninstall-fleetd',
  'GET /learn-more-about/vulnerability-processing': '/docs/using-fleet/vulnerability-processing',
  'GET /learn-more-about/dep-profile': 'https://developer.apple.com/documentation/devicemanagement/define_a_profile',
  'GET /learn-more-about/apple-business-manager-tokens-api': '/docs/api/rest-api#list-apple-business-ab-tokens',
  'GET /learn-more-about/apple-business-manager-teams-api': 'https://github.com/fleetdm/fleet/blob/main/docs/Contributing/reference/api-for-contributors.md#update-abm-tokens-teams',
  'GET /learn-more-about/apple-business-manager-gitops': '/docs/using-fleet/gitops#apple-business',
  'GET /learn-more-about/s3-bootstrap-package': '/docs/configuration/fleet-server-configuration#s-3-software-installers-bucket',
  'GET /learn-more-about/available-os-update-versions': '/guides/enforce-os-updates#available-macos-ios-and-ipados-versions',
  'GET /learn-more-about/apple-available-os-updates': '/guides/enforce-os-updates#available-macos-ios-and-ipados-versions',
  'GET /learn-more-about/linux-os-updates': '/guides/enforce-os-updates#linux',
  'GET /learn-more-about/android-os-updates': '/guides/enforce-os-updates#android',
  'GET /learn-more-about/os-updates-apple': '/guides/enforce-os-updates#apple-macos-ios-and-ipados-end-user-experience',
  'GET /learn-more-about/os-updates-windows': '/guides/enforce-os-updates#windows2',
  'GET /learn-more-about/policy-automation-install-software': '/guides/automatic-software-install-in-fleet',
  'GET /learn-more-about/query-templates-for-automatic-install-software': '/guides/automatic-software-install-in-fleet#templates-for-policy-queries',
  'GET /learn-more-about/exe-install-scripts': '/guides/exe-install-scripts',
  'GET /learn-more-about/install-scripts': '/guides/deploy-software-packages#install-script',
  'GET /learn-more-about/uninstall-scripts': '/guides/deploy-software-packages#uninstall-script',
  'GET /learn-more-about/batch-scripts': '/guides/scripts#batch-execute-scripts',
  'GET /learn-more-about/package-metadata-extraction': '/guides/deploy-software-packages#package-metadata-extraction',
  'GET /learn-more-about/read-package-version': '/guides/deploy-software-packages#package-metadata-extraction',
  'GET /learn-more-about/fleetctl': '/guides/fleetctl',
  'GET /feature-request': 'https://github.com/fleetdm/fleet/issues/new?assignees=&labels=~feature+fest%2C%3Aproduct&projects=&template=feature-request.md&title=',
  'GET /learn-more-about/policy-automation-run-script': '/guides/policy-automation-run-script',
  'GET /learn-more-about/installing-fleetctl': '/guides/fleetctl#installing-fleetctl',
  'GET /learn-more-about/mdm-disk-encryption': '/guides/enforce-disk-encryption',
  'GET /learn-more-about/disk-encryption-key': '/guides/enforce-disk-encryption#use-disk-encryption-key-to-login',
  'GET /learn-more-about/encrypt-linux-device': '/guides/linux-disk-encryption-end-user',
  'GET /contribute-to/policies': 'https://github.com/fleetdm/fleet/edit/main/docs/01-Using-Fleet/standard-query-library/standard-query-library.yml',
  'GET /learn-more-about/end-user-license-agreement': '/guides/setup-experience#end-user-license-agreement-eula',
  'GET /learn-more-about/end-user-authentication': '/guides/setup-experience#end-user-authentication',
  'GET /learn-more-about/yaml-setup-experience-software': '/docs/configuration/yaml-files#software',
  'GET /learn-more-about/policy-templates': '/policies',
  'GET /learn-more-about/windows-mdm': '/guides/windows-mdm-setup',
  'GET /learn-more-about/ui-gitops-mode': 'https://fleetdm.com/guides/gitops-mode',
  'GET /learn-more-about/certificates-query': '/tables/certificates',
  'GET /learn-more-about/gitops': 'https://fleetdm.com/docs/configuration/yaml-files',
  'GET /learn-more-about/connect-idp': '/guides/foreign-vitals-map-idp-users-to-hosts',
  'GET /learn-more-about/troubleshoot-idp-connection': '/guides/foreign-vitals-map-idp-users-to-hosts#verify-connection',
  'GET /learn-more-about/unsigning-configuration-profiles': 'https://fleetdm.com/guides/custom-os-settings#create-configuration-profile',
  'GET /learn-more-about/how-to-connect-android-enterprise': '/guides/android-mdm-setup',
  'GET /learn-more-about/android-zero-touch-portal': 'https://enterprise.google.com/android/zero-touch/customers',
  'GET /learn-more-about/custom-scep-configuration-profile': '/guides/connect-end-user-to-wifi-with-certificate#step-2-add-scep-configuration-profile-to-fleet2',
  'GET /learn-more-about/ndes-scep-configuration-profile': '/guides/connect-end-user-to-wifi-with-certificate#step-2-add-scep-configuration-profile-to-fleet',
  'GET /learn-more-about/macos-distribution-packages': 'https://scriptingosx.com/2017/09/on-distribution-packages/',
  'GET /learn-more-about/sign-bootstrap-package': '/guides/setup-experience#sign-the-package',
  'GET /learn-more-about/self-service-software': '/guides/software-self-service',
  'GET /learn-more-about/self-service-software-categories': '/guides/software-self-service#manage-self-service-categories',
  'GET /learn-more-about/request-hydrant-certificate': '/docs/api/rest-api#request-certificate',
  'GET /learn-more-about/yaml-software-setup-experience': '/docs/configuration/yaml-files#self-service-labels-categories-and-setup-experience',
  'GET /learn-more-about/microsoft-compliance-partner': '/guides/entra-conditional-access-integration',
  'GET /learn-more-about/microsoft-entra-setup': 'https://entra.microsoft.com/#view/Microsoft_AAD_IAM/TenantProperties.ReactView',
  'GET /learn-more-about/conditional-access': '/guides/conditional-access',
  'GET /learn-more-about/entra-conditional-access': '/guides/entra-conditional-access-integration',
  'GET /learn-more-about/okta-conditional-access': '/guides/okta-conditional-access-integration',
  'GET /learn-more-about/google-conditional-access': '/guides/google-conditional-access-integration',
  'GET /learn-more-about/organization-logo-size': '/docs/configuration/yaml-files#org-info',
  'GET /learn-more-about/byod-hosts-vpp-install': 'https://github.com/fleetdm/fleet/issues/31138',
  'GET /learn-more-about/byod-transparency': '/better',
  'GET /learn-more-about/install-google-play-apps': 'https://github.com/fleetdm/fleet/issues/25595',
  'GET /learn-more-about/arch-linux-rolling-release': 'https://wiki.archlinux.org/title/Arch_Linux',
  'GET /learn-more-about/google-play-store': 'https://play.google.com/store/apps',
  'GET /learn-more-about/managed-lost-mode': 'https://support.apple.com/en-gb/guide/security/secc46f3562c/web',
  'GET /learn-more-about/android-profile-errors': '/guides/custom-os-settings#special-android-behavior',
  'GET /learn-more-about/windows-profile-status-codes': 'https://learn.microsoft.com/en-us/windows/client-management/oma-dm-protocol-support#syncml-response-status-codes',
  'GET /learn-more-about/deployment-rings': '/guides/roll-out-changes-with-deployment-rings',
  'GET /learn-more-about/roll-out-new-package-version': '/guides/roll-out-changes-with-deployment-rings#a-new-version-of-a-custom-package',
  'GET /learn-more-about/how-to-craft-android-profile': '/guides/custom-os-settings#create-configuration-profile',
  'GET /learn-more-about/example-android-profile': 'https://gist.github.com/marko-lisica/45ee31f6850e1f002141c1b5b43ce519',
  'GET /learn-more-about/manual-enrollment-profile': '/docs/api/rest-api#get-manual-enrollment-profile',
  'GET /learn-more-about/deleting-android-enterprise': '/guides/android-mdm-setup#deleting-android-enterprise-in-google-admin',
  'GET /learn-more-about/google-admin-emm': 'https://admin.google.com/ac/devices/settings/thirdparty',
  'GET /learn-more-about/setup-experience/install-software': '/guides/setup-experience',
  'GET /learn-more-about/setup-experience/run-script': '/guides/setup-experience',
  'GET /learn-more-about/setup-experience/end-user-authentication': '/guides/setup-experience',
  'GET /learn-more-about/setup-experience/bootstrap-package': '/guides/setup-experience',
  'GET /learn-more-about/built-in-variables': '/guides/fleet-variables',
  'GET /learn-more-about/disable-entra-conditional-access': '/guides/entra-conditional-access-integration#disable',
  'GET /learn-more-about/troubleshoot-entra-conditional-access': '/guides/entra-conditional-access-integration#troubleshooting',
  'GET /learn-more-about/create-entra-conditional-access-group': '/guides/entra-conditional-access-integration#step-1-create-a-fleet-conditional-access-group-in-entra',
  'GET /learn-more-about/available-fma-versions': 'https://github.com/fleetdm/fleet/tree/main/ee/maintained-apps/outputs',
  'GET /learn-more-about/connect-microsoft-entra': '/guides/windows-mdm-setup#step-2-connect-fleet-to-microsoft-entra-id',
  'GET /learn-more-about/connect-microsoft-graph': '/guides/windows-mdm-setup#connect-fleet-to-microsoft-graph',
  'GET /learn-more-about/macos-configuration-profiles-same-scope': '/guides/custom-os-settings#upgrading-to-4-71-0',
  'GET /learn-more-about/configuration-profiles-user-channel': '/guides/custom-os-settings#upgrading-to-4-71-0',
  'GET /learn-more-about/disable-okta-conditional-access': '/guides/okta-conditional-access-integration#disabling-okta-conditional-access',
  'GET /learn-more-about/disable-google-conditional-access': '/guides/google-conditional-access-integration#disable',
  'GET /learn-more-about/supported-fleet-maintained-app-slugs': 'https://github.com/fleetdm/fleet/blob/main/ee/maintained-apps/outputs/apps.json',
  'GET /learn-more-about/alternative-browser-host': '/guides/enroll-hosts#alternative-browser-host',
  'GET /learn-more-about/deploy-self-service-to-ios': '/guides/software-self-service#deploy-self-service-on-ios-and-ipados',
  'GET /learn-more-about/android-software': '/guides/install-app-store-apps#google-play-android',
  'GET /learn-more-about/android-software-managed-configuration': '/guides/install-app-store-apps#managed-configuration',
  'GET /learn-more-about/ios-software-managed-configuration': '/guides/install-app-store-apps#ios-and-ipados-managed-configuration',
  'GET /learn-more-about/microsoft-entra-tenant-id': 'https://entra.microsoft.com/#home',
  'GET /learn-more-about/recovery-lock-passwords': 'https://developer.apple.com/documentation/devicemanagement/set-recovery-lock-command',
  'GET /learn-more-about/startup-security-macos': 'https://support.apple.com/guide/deployment/startup-security-dep5810e849c',
  'GET /learn-more-about/unlock-ios-ipados': 'https://fleetdm.com/guides/lock-wipe-hosts#how-to-unlock-offline-ios-and-ipados-hosts',
  'GET /learn-more-about/android-web-apps-chrome-required': 'https://fleetdm.com/guides/install-app-store-apps#install-android-web-app-web-clip',
  'GET /learn-more-about/generate-fleets-agent': 'https://fleetdm.com/guides/enroll-hosts#ui',
  'GET /learn-more-about/certificates': '/guides/connect-end-user-to-wifi-with-certificate',
  'GET /learn-more-about/enrollment-profiles': 'https://developer.apple.com/documentation/devicemanagement/profile?changes=l_11_5',
  'GET /learn-more-about/apple-setup-assistant': 'https://support.apple.com/guide/deployment/manage-setup-assistant-depdeff4a547/web',
  'GET /learn-more-about/psso-local-account': '/guides/setup-experience#platform-sso',
  'GET /learn-more-about/deploy-fleet': '/docs/deploy/deploy-fleet',
  'GET /learn-more-about/end-user-accounts': '/guides/setup-experience#end-user-account',
  'GET /learn-more-about/fleet-variables': '/guides/fleet-variables',
  'GET /learn-more-about/fleets': '/guides/fleets',
  'GET /learn-more-about/vulnerability-exposure-cves': '/articles/dashboard-vulnerability-exposure',
  'GET /learn-more-about/self-service-categories': '/guides/software-self-service#manage-self-service-categories',
  'GET /learn-more-about/linux-wipe': '/guides/lock-wipe-hosts#linux-wipe-behavior',
  'GET /learn-more-about/configuration-profile-assets': '/guides/custom-os-settings#assets-code-com-apple-asset-code',
  'GET /learn-more-about/android-encryption-status': 'https://developers.google.com/android/management/reference/rest/v1/enterprises.devices#EncryptionStatus',
  'GET /learn-more-about/release-devices': 'https://developer.apple.com/documentation/devicemanagement/disown-devices',
  'GET /learn-more-about/mdm-enrollment': '/guides/windows-mdm-setup#manual-enrollment',
  'GET /learn-more-about/windows-default-fleet': '/guides/windows-mdm-setup#set-a-default-fleet-for-new-hosts',
  'GET /learn-more-about/device-and-user-scope': '/guides/custom-os-settings#device-and-user-scope',
  'GET /learn-more-about/idp-account-sync': '/guides/deploying-apple-account-provisioning-with-fleet',
  'GET /learn-more-about/security-posture': 'https://developers.google.com/android/management/reference/rest/v1/enterprises.devices#DevicePosture',
  'GET /learn-more-about/software-update-status': 'https://developers.google.com/android/management/reference/rest/v1/enterprises.devices#SystemUpdateInfo',
  'GET /learn-more-about/ddm-activations': '/guides/custom-os-settings#apple-declarations-ddm',
  'GET /learn-more-about/linux-disk-encryption': '/guides/enforce-disk-encryption#escrow-disk-encryption-key-on-linux',
  'GET /learn-more-about/removal-behavior': '/guides/custom-os-settings#removal-behavior',
  'GET /learn-more-about/android-manual-sync': '/guides/how-to-manually-sync-an-android-device',
  'GET /learn-more-about/policy-automation-resend-configuration-profile': '/guides/policy-automation-resend-configuration-profile',
  'GET /learn-more-about/device-attestation': '/guides/what-is-device-attestation',
  'GET /learn-more-about/patching-end-user-experience': '/guides/patching-end-user-experience',
  'GET /learn-more-about/default-ab-token': '/guides/apple-mdm-setup#restrict-apple-account-sign-in-managed-apple-accounts',
  'GET /learn-more-about/deleting-a-host': '/guides/enroll-hosts#delete-a-host',
  'GET /learn-more-about/enrollment-troubleshooting': '/guides/enroll-hosts#debugging',
  'GET /learn-more-about/nixos-package-management': 'https://nixos.org/manual/nixos/stable/#sec-package-management',
  'GET /learn-more-about/rejected-automatic-enrollment': '/guides/setup-experience#rejected-automatic-enrollments',
  'GET /learn-more-about/google-play-automatic-app-updates': 'https://support.google.com/googleplay/answer/113412?hl=en',
  'GET /learn-more-about/vpp-tokens-best-practice': '/guides/apple-mdm-setup#best-practice',
  'GET /learn-more-about/mdm-migration': '/guides/mdm-migration#migrate-hosts',
  'GET /learn-more-about/android-zero-touch': '/guides/android-zero-touch-enrollment',
  'GET /learn-more-about/fleet-5-upgrade': '/guides/upgrade-to-fleet-5',
  'GET /learn-more-about/fleet-5-migration': '/guides/upgrade-to-fleet-5',
  'GET /learn-more-about/ai-provider-api-key': '/guides/byo-ai#get-an-api-key',
  'GET /learn-more-about/ai-provider-models': '/guides/byo-ai#models',
  'GET /learn-more-about/build-configuration-profiles-with-ai': '/guides/build-configuration-profiles-with-ai',
  'GET /learn-more-about/microsoft-store-msix-apps': '/guides/install-app-store-apps#supported-microsoft-store-apps',
  'GET /learn-more-about/fleetctl-trigger': '/guides/trigger-fleet-schedules-on-demand',
  'GET /learn-more-about/os-settings': '/os-settings',
  'GET /learn-more-about/autopilot-account-type': '/guides/windows-mdm-setup#force-a-standard-user-account',


  // Sitemap
  // =============================================================================================================
  // This is for search engines, not humans.  Search engines know to visit fleetdm.com/sitemap.xml to download this
  // XML file, which helps search engines know which pages are available on the website.
  'GET /sitemap.xml': { action: 'download-sitemap' },

  // RSS feeds
  // =============================================================================================================
  'GET /rss/:categoryName': { action: 'download-rss-feed' },

  // Potential future pages
  // =============================================================================================================
  // Things that are not webpages here (in the Sails app) yet, but could be in the future.  For now they are just
  // redirects to somewhere else EXTERNAL to the Sails app.
  'GET /security': 'https://github.com/fleetdm/fleet/security/policy',
  'GET /trust': 'https://trust.fleetdm.com',
  'GET /status': 'https://status.fleetdm.com',
  'GET /hall-of-fame': 'https://github.com/fleetdm/fleet/pulse',
  'GET /apply': '/jobs',
  'GET /jobs': '/handbook/company#open-positions',
  'GET /company/stewardship': 'https://github.com/fleetdm/fleet', // FUTURE: page about how we approach open source and our commitments to the community
  'GET /logout': '/api/v1/account/logout',
  'GET /defcon': 'https://kqphpqst851.typeform.com/to/Y6NYxM5A',
  'GET /osquery-stickers': 'https://kqphpqst851.typeform.com/to/JxJ8YnxG',
  'GET /swag': 'https://kqphpqst851.typeform.com/to/Y6NYxM5A',
  'GET /community': 'https://join.slack.com/t/osquery/shared_invite/zt-2op37v6qp-aVPivU5xB_FwuYElN0Z1lw',

  // Temporary redirects
  // =============================================================================================================
  // For events, etc. that can be removed after a certain date. Please leave a comment with a valid until date.
  'GET /funding-announcement': 'https://www.businesswire.com/news/home/20250617550974/en/Fleet-Adds-%2427M-to-Usher-in-New-Era-of-Open-Device-Management',// This will be changed on 2025-06-17.


  //  ╦ ╦╔═╗╔╗ ╦ ╦╔═╗╔═╗╦╔═╔═╗
  //  ║║║║╣ ╠╩╗╠═╣║ ║║ ║╠╩╗╚═╗
  //  ╚╩╝╚═╝╚═╝╩ ╩╚═╝╚═╝╩ ╩╚═╝
  'POST /api/v1/webhooks/receive-usage-analytics': { action: 'webhooks/receive-usage-analytics', csrf: false },
  '/api/v1/webhooks/github': { action: 'webhooks/receive-from-github', csrf: false },
  'POST /api/v1/webhooks/receive-from-stripe': { action: 'webhooks/receive-from-stripe', csrf: false },
  'POST /api/v1/webhooks/receive-from-zapier': { action: 'webhooks/receive-from-zapier', csrf: false },
  'POST /api/v1/webhooks/receive-from-clay': { action: 'webhooks/receive-from-clay', csrf: false },


  //  ╔═╗╔╗╔╔╦╗╦═╗╔═╗╦╔╦╗  ╔═╗╦═╗╔═╗═╗ ╦╦ ╦  ╔═╗╔╗╔╔╦╗╔═╗╔═╗╦╔╗╔╔╦╗╔═╗
  //  ╠═╣║║║ ║║╠╦╝║ ║║ ║║  ╠═╝╠╦╝║ ║╔╩╦╝╚╦╝  ║╣ ║║║ ║║╠═╝║ ║║║║║ ║ ╚═╗
  //  ╩ ╩╝╚╝═╩╝╩╚═╚═╝╩═╩╝  ╩  ╩╚═╚═╝╩ ╚═ ╩   ╚═╝╝╚╝═╩╝╩  ╚═╝╩╝╚╝ ╩ ╚═╝
  'POST /api/android/v1/signupUrls': { action: 'android-proxy/create-android-signup-url', csrf: false },
  'POST /api/android/v1/enterprises': { action: 'android-proxy/create-android-enterprise', csrf: false },
  'GET /api/android/v1/enterprises': { action: 'android-proxy/get-android-enterprises' },
  'POST /api/android/v1/enterprises/:androidEnterpriseId/enrollmentTokens': { action: 'android-proxy/create-android-enrollment-token', csrf: false },
  'PATCH /api/android/v1/enterprises/:androidEnterpriseId/policies/:policyId': { action: 'android-proxy/modify-android-policies', csrf: false },
  'DELETE /api/android/v1/enterprises/:androidEnterpriseId': { action: 'android-proxy/delete-one-android-enterprise', csrf: false },
  'GET /api/android/v1/enterprises/:androidEnterpriseId/devices/:deviceId': { action: 'android-proxy/get-android-device' },
  'GET /api/android/v1/enterprises/:androidEnterpriseId/devices/:deviceId/operations/:operationId': { action: 'android-proxy/get-android-device-operation' },
  'GET /api/android/v1/enterprises/:androidEnterpriseId/devices': { action: 'android-proxy/get-android-devices' },
  'DELETE /api/android/v1/enterprises/:androidEnterpriseId/devices/:deviceId': { action: 'android-proxy/delete-android-device', csrf: false },
  'PATCH /api/android/v1/enterprises/:androidEnterpriseId/devices/:deviceId': { action: 'android-proxy/modify-android-device', csrf: false },
  'POST /api/android/v1/enterprises/:androidEnterpriseId/devices/:deviceId::issueCommand': { action: 'android-proxy/issue-command-on-android-device', csrf: false },
  'GET /api/android/v1/enterprises/:androidEnterpriseId/applications/:applicationId': { action: 'android-proxy/get-enterprise-applications', skipAssets: false },
  'POST /api/android/v1/enterprises/:androidEnterpriseId/policies/:policyId::googleAction': { action: 'android-proxy/modify-enterprise-app-policy', csrf: false, skipAssets: false },
  'POST /api/android/v1/enterprises/:androidEnterpriseId/webApps': { action: 'android-proxy/create-enterprise-webapp', csrf: false, skipAssets: false },


  //  ╔═╗╔═╗╦  ╔═╗╔╗╔╔╦╗╔═╗╔═╗╦╔╗╔╔╦╗╔═╗
  //  ╠═╣╠═╝║  ║╣ ║║║ ║║╠═╝║ ║║║║║ ║ ╚═╗
  //  ╩ ╩╩  ╩  ╚═╝╝╚╝═╩╝╩  ╚═╝╩╝╚╝ ╩ ╚═╝
  // Note that, in this app, these API endpoints may be accessed using the `Cloud.*()` methods
  // from the Parasails library, or by using those method names as the `action` in <ajax-form>.
  'POST /api/v1/deliver-contact-form-message': { action: 'deliver-contact-form-message' },
  'POST /api/v1/entrance/send-password-recovery-email': { action: 'entrance/send-password-recovery-email' },
  'POST /api/v1/customers/signup': { action: 'entrance/signup' },
  'POST /api/v1/account/update-profile': { action: 'account/update-profile' },
  'POST /api/v1/account/update-password': { action: 'account/update-password' },
  'POST /api/v1/account/update-billing-card': { action: 'account/update-billing-card' },
  'POST /api/v1/customers/login': { action: 'entrance/login' },
  '/api/v1/account/logout': { action: 'account/logout' },
  'POST /api/v1/customers/create-quote': { action: 'customers/create-quote' },
  'POST /api/v1/entrance/update-password-and-login': { action: 'entrance/update-password-and-login' },
  'POST /api/v1/deliver-demo-signup': { action: 'deliver-demo-signup' },
  'POST /api/v1/create-or-update-one-newsletter-subscription': { action: 'create-or-update-one-newsletter-subscription' },
  '/api/v1/unsubscribe-from-all-newsletters': { action: 'unsubscribe-from-all-newsletters' },
  'POST /api/v1/admin/build-license-key': { action: 'admin/build-license-key' },
  'POST /api/v1/create-vanta-authorization-request': { action: 'create-vanta-authorization-request' },
  'POST /api/v1/create-external-vanta-authorization-request': { action: 'create-vanta-authorization-request', csrf: false },
  'GET /redirect-vanta-authorization-request': { action: 'redirect-vanta-authorization-request' },
  'POST /api/v1/get-human-interpretation-from-osquery-sql': { action: 'get-human-interpretation-from-osquery-sql', csrf: false },
  'POST /api/v1/deliver-apple-csr ': { action: 'deliver-apple-csr', csrf: false },
  'POST /api/v1/admin/provision-sandbox-instance-and-deliver-email': { action: 'admin/provision-sandbox-instance-and-deliver-email' },
  'POST /api/v1/deliver-talk-to-us-form-submission': { action: 'deliver-talk-to-us-form-submission' },
  'POST /api/v1/save-questionnaire-progress': { action: 'save-questionnaire-progress' },
  'POST /api/v1/account/update-start-cta-visibility': { action: 'account/update-start-cta-visibility' },
  'POST /api/v1/deliver-deal-registration-submission': { action: 'deliver-deal-registration-submission' },
  '/api/v1/unsubscribe-from-marketing-emails': { action: 'unsubscribe-from-marketing-emails' },
  'POST /api/v1/customers/get-stripe-checkout-session-url': { action: 'customers/get-stripe-checkout-session-url' },
  '/api/v1/query-generator/get-llm-generated-sql': { action: 'query-generator/get-llm-generated-sql' },
  'POST /api/profile-generator/v1/register': { action: 'profile-generator/register-one-fleet-instance', csrf: false },
  'POST /api/profile-generator/v1/name-and-description': { action: 'profile-generator/generate-one-name-and-description', csrf: false },
  'POST /api/profile-generator/v1/profile': { action: 'profile-generator/generate-one-profile', csrf: false },
  'POST /api/v1/deliver-application-submission': { action: 'deliver-application-submission' },
  'POST /api/v1/deliver-gitops-request': { action: 'deliver-gitops-workshop-request' },
  'POST /api/v1/admin/reset-one-fleet-premium-local-trial': { action: 'admin/reset-one-fleet-premium-local-trial' },
  'POST /api/v1/admin/grant-superadmin': { action: 'admin/grant-superadmin' },
  'POST /api/v1/admin/revoke-superadmin': { action: 'admin/revoke-superadmin' },
  'POST /api/v1/deliver-whitepaper-download-request': { action: 'deliver-whitepaper-download-request' },
  'POST /api/v1/deliver-partner-registration-submission': { action: 'deliver-partner-registration-submission' },
  'POST /api/v1/admin/deliver-newsletter-emails': { action: 'admin/deliver-newsletter-emails' },

  //  ╔╦╗╦╔═╗╦═╗╔═╗╔═╗╔═╗╔═╗╔╦╗  ╔═╗╦═╗╔═╗═╗ ╦╦ ╦  ╔═╗╔╗╔╔╦╗╔═╗╔═╗╦╔╗╔╔╦╗╔═╗
  //  ║║║║║  ╠╦╝║ ║╚═╗║ ║╠╣  ║   ╠═╝╠╦╝║ ║╔╩╦╝╚╦╝  ║╣ ║║║ ║║╠═╝║ ║║║║║ ║ ╚═╗
  //  ╩ ╩╩╚═╝╩╚═╚═╝╚═╝╚═╝╚   ╩   ╩  ╩╚═╚═╝╩ ╚═ ╩   ╚═╝╝╚╝═╩╝╩  ╚═╝╩╝╚╝ ╩ ╚═╝
  'POST /api/v1/microsoft-compliance-partner': { action: 'microsoft-proxy/create-compliance-partner-tenant', csrf: false },
  'GET /api/v1/microsoft-compliance-partner/settings': { action: 'microsoft-proxy/get-compliance-partner-settings' },
  'DELETE /api/v1/microsoft-compliance-partner': { action: 'microsoft-proxy/remove-one-compliance-partner-tenant', csrf: false },
  'POST /api/v1/microsoft-compliance-partner/device': { action: 'microsoft-proxy/update-one-devices-compliance-status', csrf: false },
  'POST /api/v1/microsoft-compliance-partner/compliance-policy': { action: 'microsoft-proxy/create-compliance-policy', csrf: false },
  'GET /api/v1/microsoft-compliance-partner/device/message': { action: 'microsoft-proxy/get-one-compliance-status-result', },
  'GET /api/v1/microsoft-compliance-partner/adminconsent': { action: 'microsoft-proxy/receive-redirect-from-microsoft', },
  'GET /api/v1/microsoft-compliance-partner/device-sign-in': { action: 'microsoft-proxy/redirect-to-microsoft-device-sign-in' },
  'GET /api/v1/microsoft-compliance-partner/device-sign-in/callback': { action: 'microsoft-proxy/receive-redirect-from-microsoft-device-sign-in' },

  //  ╔═╗╔═╗╔═╗╔═╗╦  ╔═╗  ╔═╗╦═╗╔═╗═╗ ╦╦ ╦  ╔═╗╔╗╔╔╦╗╔═╗╔═╗╦╔╗╔╔╦╗╔═╗
  //  ║ ╦║ ║║ ║║ ╦║  ║╣   ╠═╝╠╦╝║ ║╔╩╦╝╚╦╝  ║╣ ║║║ ║║╠═╝║ ║║║║║ ║ ╚═╗
  //  ╚═╝╚═╝╚═╝╚═╝╩═╝╚═╝  ╩  ╩╚═╚═╝╩ ╚═ ╩   ╚═╝╝╚╝═╩╝╩  ╚═╝╩╝╚╝ ╩ ╚═╝
  'POST /api/v1/google-conditional-access': { action: 'google-proxy/create-google-conditional-access-customer', csrf: false },
  'POST /api/v1/google-conditional-access/connect': { action: 'google-proxy/start-google-conditional-access-connection', csrf: false },
  'POST /api/v1/google-conditional-access/connect/finish': { action: 'google-proxy/finish-google-conditional-access-connection', csrf: false },
  'POST /api/v1/google-conditional-access/connect/status': { action: 'google-proxy/check-google-conditional-access-connection-status', csrf: false },
  'DELETE /api/v1/google-conditional-access': { action: 'google-proxy/remove-one-google-conditional-access-customer', csrf: false },
  'GET /api/v1/google-conditional-access/sign-in': { action: 'google-proxy/redirect-to-google-sign-in' },
  'GET /api/v1/google-conditional-access/callback': { action: 'google-proxy/receive-redirect-from-google' },

  //
  //  ╦  ╦╔═╗╔═╗  ╔╦╗╔═╗╔╦╗╔═╗╔╦╗╔═╗╔╦╗╔═╗  ╔═╗╦═╗╔═╗═╗ ╦╦ ╦  ╔═╗╔╗╔╔╦╗╔═╗╔═╗╦╔╗╔╔╦╗╔═╗
  //  ╚╗╔╝╠═╝╠═╝  ║║║║╣  ║ ╠═╣ ║║╠═╣ ║ ╠═╣  ╠═╝╠╦╝║ ║╔╩╦╝╚╦╝  ║╣ ║║║ ║║╠═╝║ ║║║║║ ║ ╚═╗
  //   ╚╝ ╩  ╩    ╩ ╩╚═╝ ╩ ╩ ╩═╩╝╩ ╩ ╩ ╩ ╩  ╩  ╩╚═╚═╝╩ ╚═ ╩   ╚═╝╝╚╝═╩╝╩  ╚═╝╩╝╚╝ ╩ ╚═╝
  'POST /api/vpp/v1/auth': { action: 'vpp-proxy/register-one-fleet-instance-using-vpp', csrf: false },
  'GET /api/vpp/v1/metadata/:storeRegion': { action: 'vpp-proxy/get-vpp-app-metadata' },

  // Well known resources https://datatracker.ietf.org/doc/html/rfc8615
  // =============================================================================================================
  //
  // Service discovery for Apple account-driven enrollment, see
  // https://developer.apple.com/documentation/devicemanagement/implementing-the-simple-authentication-user-enrollment-flow#Send-the-well-known-request
  //
  // TODO(BMAA): Uncomment this when we are ready to dogfood the Apple account-driven enrollment flow.
  // 'GET /.well-known/com.apple.remotemanagement': (req, res)=>{ return res.json({'Servers':[{'Version':'mdm-byod', 'BaseURL':'https://dogfood.fleetdm.com/api/mdm/apple/account_driven_enroll'}]});},
};
