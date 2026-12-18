module.exports = {


  friendlyName: 'Download sitemap',


  description: 'Download sitemap file (returning a stream).',


  extendedDescription: `Notes:
  • Sitemap building inspired by https://github.com/sailshq/sailsjs.com/blob/b53c6e6a90c9afdf89e5cae00b9c9dd3f391b0e7/api/controllers/documentation/refresh.js#L112-L180 and https://github.com/sailshq/sailsjs.com/blob/b53c6e6a90c9afdf89e5cae00b9c9dd3f391b0e7/api/helpers/get-pages-for-sitemap.js
  • Why escape XML?  See http://stackoverflow.com/questions/3431280/validation-problem-entityref-expecting-what-should-i-do and https://github.com/sailshq/sailsjs.com/blob/b53c6e6a90c9afdf89e5cae00b9c9dd3f391b0e7/api/controllers/documentation/refresh.js#L161-L172
  `,


  exits: {
    success: { outputFriendlyName: 'Sitemap (XML)', outputType: 'string' },
    badConfig: { responseType: 'badConfig' },
  },


  fn: async function ({}) {

    if (sails.config.environment === 'staging') {
      // This explicit check for staging allows for the sitemap to still be developed/tested locally,
      // and for the real thing to be served in production, while explicitly preventing the "whoops,
      // i deployed staging and search engine crawlers got fixated on the wrong sitemap" dilemma.
      throw new Error('Since this is the staging environment, prevented sitemap.xml from being served to avoid search engine accidents.');
    }

    if (!_.isObject(sails.config.builtStaticContent)) {
      throw {badConfig: 'builtStaticContent'};
    } else if (!_.isArray(sails.config.builtStaticContent.queries)) {
      throw {badConfig: 'builtStaticContent.queries'};
    } else if (!_.isArray(sails.config.builtStaticContent.markdownPages)) {
      throw {badConfig: 'builtStaticContent.markdownPages'};
    } else if (!_.isArray(sails.config.builtStaticContent.policies)) {
      throw {badConfig: 'builtStaticContent.policies'};
    } else if (!_.isArray(sails.config.builtStaticContent.appLibrary)) {
      throw {badConfig: 'builtStaticContent.appLibrary'};
    } else if (!_.isArray(sails.config.builtStaticContent.integrations) || !_.isArray(sails.config.builtStaticContent.integrationCategories)) {
      throw {badConfig: 'builtStaticContent.integrations'};
    } else if (!_.isObject(sails.config.builtStaticContent.hardware)) {
      throw {badConfig: 'builtStaticContent.hardware'};
    }

    // Start with sitemap.xml preamble + the root relative URLs of other webpages that aren't being generated from markdown
    let sitemapXml = '<?xml version="1.0" encoding="UTF-8"?><urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">';
    // - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - -
    //  ╦ ╦╔═╗╔╗╔╔╦╗   ╔═╗╔═╗╔╦╗╔═╗╔╦╗  ╔═╗╔═╗╔═╗╔═╗╔═╗
    //  ╠═╣╠═╣║║║ ║║───║  ║ ║ ║║║╣  ║║  ╠═╝╠═╣║ ╦║╣ ╚═╗
    //  ╩ ╩╩ ╩╝╚╝═╩╝   ╚═╝╚═╝═╩╝╚═╝═╩╝  ╩  ╩ ╩╚═╝╚═╝╚═╝
    let HAND_CODED_HTML_PAGES = [
      '/',//« home page
      '/pricing',
      '/compare',
      '/contact',
      '/support',
      '/integrations',
      '/hardware',
      '/logos',// « brand usage guidelines
      '/articles',// « overview page (individual article pages are dynamic)
      '/releases',// « article category page
      '/success-stories',// « article category page
      '/securing',// « article category page
      '/engineering',// « article category page
      '/guides',// « article category page
      '/announcements',// « article category page
      '/deploy',// « article category page
      '/podcasts',// « article category page
      '/whitepapers',// « article category page
      '/webinars',// « article category page
      '/newsletters',// « article category page
      '/industry-news',// « article category page
      // Product category pages:
      '/orchestration',
      '/device-management',
      '/software-management',
      '/infrastructure-as-code',
      '/endpoint-governance',
      '/ai',
      '/deployment',
      '/arch-linux-management',
      '/omarchy',
      '/capex-savings',
      '/security-and-control',
      '/linux',
      '/europe',
      '/pharma',
      '/aviation',
      '/windows',
      '/apple',
      '/cybersecurity',
      // Other stuff:
      // > Note: /handbook overview page is already included amongst the markdown pages
      // > Note: Same for /docs
      '/transparency',// « default transparency link, pointed at by Fleet Desktop
      '/reports',// « overview page (all subpages are dynamic)
      '/policies',// « overview page (all subpages are dynamic)
      '/tables',// « overview page (all subpages are dynamic)
      '/software-catalog',// « overview page (all subpages are dynamic)
      '/reports/state-of-device-management',// « 2021 research
      '/mdm-commands',// « overview page (all subpages are dynamic)
      '/scripts',// « overview page (all subpages are dynamic)
      '/os-settings',
      '/fast-track',
      '/customers',
      '/workshops',
      '/download',


      // Landing pages:
      '/lp/patch-faster',
      '/lp/replace-jamf',
      '/lp/replace-workspace-one',
      '/lp/autonomous-endpoint-management',
      '/lp/apple-mdm',
      '/lp/on-premise',
      '/lp/open-source',
      '/lp/open-by-design',
      '/lp/windows-mdm',
      '/lp/android-mdm',
      // FUTURE: Do something smarter to get hand-coded HTML pages from routes.js, like how rebuild-cloud-sdk works, to avoid this manual duplication.
      // See also https://github.com/sailshq/sailsjs.com/blob/b53c6e6a90c9afdf89e5cae00b9c9dd3f391b0e7/api/helpers/get-pages-for-sitemap.js#L27
    ];
    for (let url of HAND_CODED_HTML_PAGES) {
      let trimmedRootRelativeUrl = _.trimRight(url,'/');// « really only necessary for home page; run on everything as a failsafe against accidental dupes due to trailing slashes in the list above
      sitemapXml += `<url><loc>${_.escape(sails.config.custom.baseUrl+trimmedRootRelativeUrl)}</loc></url>`;
    }//∞
    //  ╔╦╗╦ ╦╔╗╔╔═╗╔╦╗╦╔═╗  ╔═╗╔═╗╦═╗   ╔═╗ ╦ ╦╔═╗╦═╗╦ ╦  ╔═╗╔═╗╔═╗╔═╗╔═╗
    //   ║║╚╦╝║║║╠═╣║║║║║    ╠═╝║╣ ╠╦╝───║═╬╗║ ║║╣ ╠╦╝╚╦╝  ╠═╝╠═╣║ ╦║╣ ╚═╗
    //  ═╩╝ ╩ ╝╚╝╩ ╩╩ ╩╩╚═╝  ╩  ╚═╝╩╚═   ╚═╝╚╚═╝╚═╝╩╚═ ╩   ╩  ╩ ╩╚═╝╚═╝╚═╝
    let vitals = _.where(sails.config.builtStaticContent.queries, {kind: 'built-in'});
    let queries = _.where(sails.config.builtStaticContent.queries, {kind: 'query'});
    let policies = _.where(sails.config.builtStaticContent.policies, {kind: 'policy'});
    for (let query of queries) {
      sitemapXml +=`<url><loc>${_.escape(sails.config.custom.baseUrl+`/reports/${query.slug}`)}</loc></url>`;// note we omit lastmod for some sitemap entries. This is ok, to mix w/ other entries that do have lastmod. Why? See https://docs.google.com/document/d/1SbpSlyZVXWXVA_xRTaYbgs3750jn252oXyMFLEQxMeU/edit
    }//∞
    for (let query of vitals) {
      sitemapXml +=`<url><loc>${_.escape(sails.config.custom.baseUrl+`/vitals/${query.slug}`)}</loc></url>`;// note we omit lastmod for some sitemap entries. This is ok, to mix w/ other entries that do have lastmod. Why? See https://docs.google.com/document/d/1SbpSlyZVXWXVA_xRTaYbgs3750jn252oXyMFLEQxMeU/edit
    }//∞
    for (let query of policies) {
      sitemapXml +=`<url><loc>${_.escape(sails.config.custom.baseUrl+`/policies/${query.slug}`)}</loc></url>`;// note we omit lastmod for some sitemap entries. This is ok, to mix w/ other entries that do have lastmod. Why? See https://docs.google.com/document/d/1SbpSlyZVXWXVA_xRTaYbgs3750jn252oXyMFLEQxMeU/edit
    }//∞
    //  ╔╦╗╦ ╦╔╗╔╔═╗╔╦╗╦╔═╗  ╔═╗╔═╗╔═╗╔═╗╔═╗  ╔═╗╦═╗╔═╗╔╦╗  ╔╦╗╔═╗╦═╗╦╔═╔╦╗╔═╗╦ ╦╔╗╔
    //   ║║╚╦╝║║║╠═╣║║║║║    ╠═╝╠═╣║ ╦║╣ ╚═╗  ╠╣ ╠╦╝║ ║║║║  ║║║╠═╣╠╦╝╠╩╗ ║║║ ║║║║║║║
    //  ═╩╝ ╩ ╝╚╝╩ ╩╩ ╩╩╚═╝  ╩  ╩ ╩╚═╝╚═╝╚═╝  ╚  ╩╚═╚═╝╩ ╩  ╩ ╩╩ ╩╩╚═╩ ╩═╩╝╚═╝╚╩╝╝╚╝
    // (includes data table documentation pages; i.e. `/tables/*`)
    for (let pageInfo of sails.config.builtStaticContent.markdownPages) {
      sitemapXml +=`<url><loc>${_.escape(sails.config.custom.baseUrl+pageInfo.url)}</loc><lastmod>${_.escape(new Date(pageInfo.lastModifiedAt).toJSON())}</lastmod></url>`;
    }//∞
    //  ╔═╗╔╦╗╦ ╦╔═╗╦═╗  ╔╦╗╦ ╦╔╗╔╔═╗╔╦╗╦╔═╗  ╔═╗╔═╗╔═╗╔═╗╔═╗
    //  ║ ║ ║ ╠═╣║╣ ╠╦╝   ║║╚╦╝║║║╠═╣║║║║║    ╠═╝╠═╣║ ╦║╣ ╚═╗
    //  ╚═╝ ╩ ╩ ╩╚═╝╩╚═  ═╩╝ ╩ ╝╚╝╩ ╩╩ ╩╩╚═╝  ╩  ╩ ╩╚═╝╚═╝╚═╝
    for (let appPage of sails.config.builtStaticContent.appLibrary) {
      sitemapXml +=`<url><loc>${_.escape(sails.config.custom.baseUrl+`/software-catalog/${appPage.identifier}`)}</loc></url>`;// note we omit lastmod for some sitemap entries. This is ok, to mix w/ other entries that do have lastmod. Why? See https://docs.google.com/document/d/1SbpSlyZVXWXVA_xRTaYbgs3750jn252oXyMFLEQxMeU/edit
    }//∞
    for (let category of sails.config.builtStaticContent.integrationCategories) {
      sitemapXml +=`<url><loc>${_.escape(sails.config.custom.baseUrl+category.url)}</loc></url>`;
    }
    sitemapXml +=`<url><loc>${_.escape(sails.config.custom.baseUrl+'/integrate/build-anything')}</loc></url>`;
    for (let integration of sails.config.builtStaticContent.integrations) {
      sitemapXml +=`<url><loc>${_.escape(sails.config.custom.baseUrl+integration.url)}</loc></url>`;
    }
    for (let script of sails.config.builtStaticContent.scripts) {
      sitemapXml +=`<url><loc>${_.escape(sails.config.custom.baseUrl+`/scripts/${script.slug}`)}</loc></url>`;// note we omit lastmod for some sitemap entries. This is ok, to mix w/ other entries that do have lastmod. Why? See https://docs.google.com/document/d/1SbpSlyZVXWXVA_xRTaYbgs3750jn252oXyMFLEQxMeU/edit
    }//∞
    for (let command of sails.config.builtStaticContent.mdmCommands) {
      sitemapXml +=`<url><loc>${_.escape(sails.config.custom.baseUrl+`/mdm-commands/${command.slug}`)}</loc></url>`;// note we omit lastmod for some sitemap entries. This is ok, to mix w/ other entries that do have lastmod. Why? See https://docs.google.com/document/d/1SbpSlyZVXWXVA_xRTaYbgs3750jn252oXyMFLEQxMeU/edit
    }//∞
    for (let formFactor of _.where(sails.config.builtStaticContent.hardware.formFactors, {hasPage: true})) {
      sitemapXml +=`<url><loc>${_.escape(sails.config.custom.baseUrl+formFactor.url)}</loc></url>`;
    }//∞
    for (let maker of _.where(sails.config.builtStaticContent.hardware.makers, {hasPage: true})) {
      sitemapXml +=`<url><loc>${_.escape(sails.config.custom.baseUrl+maker.url)}</loc></url>`;
    }//∞
    for (let productLine of _.values(sails.config.builtStaticContent.hardware.productLines)) {
      sitemapXml +=`<url><loc>${_.escape(sails.config.custom.baseUrl+`/hardware/${productLine.key}`)}</loc></url>`;
    }//∞
    // - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - -
    sitemapXml += '</urlset>';

    // Set MIME type for content-type response header.
    this.res.type('text/xml');

    // Respond with XML.
    return sitemapXml;
  }


};
