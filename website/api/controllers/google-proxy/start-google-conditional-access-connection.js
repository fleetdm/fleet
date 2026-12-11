module.exports = {


  friendlyName: 'Start Google conditional access connection',


  description: 'Starts a connection for a Fleet server and returns the secret it authenticates with and the nonce it signs into its proof.',


  extendedDescription: 'The answer is the same whether the Google customer ID is registered or not, and no other connection is changed. The registration is only created when the Fleet server finishes the connection with a proof.',


  inputs: {
    googleCustomerId: {
      type: 'string',
      description: 'The Google Workspace customer ID, with the leading "C".',
    },
  },


  exits: {
    success: { description: 'A pending connection was created, and its secret and nonce have been returned to a Fleet instance.' },
    invalidRequest: { description: 'The Google customer ID is missing or not in canonical form.', statusCode: 400 },
    invalidOrigin: { description: 'The Origin header is missing or not a Fleet server URL in canonical form.', statusCode: 400 },
  },


  fn: async function ({googleCustomerId}) {

    // One form of customer ID only, so a Workspace can't be registered twice under two spellings or an alias such as my_customer.
    if(!googleCustomerId || !/^C[0-9A-Za-z]{6,32}$/.test(googleCustomerId)) {
      throw {invalidRequest: {error: 'invalid_request'}};
    }

    // Its own code, so a Fleet server can tell its admin that the server URL is what has to change.
    if(!this.req.get('origin')) {
      throw {invalidOrigin: {error: 'invalid_origin'}};
    }
    // Fleet servers send their server URL as the Origin, including any path (e.g. when Fleet runs with a URL prefix).
    // They send it without a trailing slash, but accept one so the stored form never has it.
    let fleetInstanceUrl = this.req.get('origin').replace(/\/+$/, '');

    // Device sign-in results are sent to this URL, so only one spelling of each URL is accepted: lowercase ASCII
    // hostname labels, no trailing dot, no IP address, no percent-encoding, and no dot segments in the path.
    // Local development uses Fleet servers on http://localhost.
    if(sails.config.environment !== 'development') {
      let parsedUrl;
      try {
        parsedUrl = new URL(fleetInstanceUrl);
      } catch(unusedErr) {
        throw {invalidOrigin: {error: 'invalid_origin'}};
      }
      let hostnameLabels = parsedUrl.hostname.split('.');
      let canonicalUrl = `https://${parsedUrl.host}${parsedUrl.pathname === '/' ? '' : parsedUrl.pathname}`;
      // The URL parser lowercases the hostname, converts it to punycode, decodes percent-encoding and resolves dot
      // segments, so a header that isn't already in canonical form doesn't match what the parser returns.
      if(parsedUrl.protocol !== 'https:'
        || parsedUrl.username || parsedUrl.password || parsedUrl.search || parsedUrl.hash
        || fleetInstanceUrl !== canonicalUrl
        || hostnameLabels.length < 2
        || !hostnameLabels.every((label)=>/^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/.test(label))
        || /^[0-9]+$/.test(hostnameLabels[hostnameLabels.length - 1])
        || parsedUrl.hostname.endsWith('.localhost')
        // Path segments can't start with a dot, which rules out dot segments.
        || !/^(\/[A-Za-z0-9_~-][A-Za-z0-9._~-]*)*$/.test(parsedUrl.pathname === '/' ? '' : parsedUrl.pathname)
      ) {
        throw {invalidOrigin: {error: 'invalid_origin'}};
      }
    }

    let nowAt = Date.now();
    await GoogleConditionalAccessServer.destroy({status: 'pending', expiresAt: {'<': nowAt}});

    let fleetServerSecret = require('node:crypto').randomBytes(15).toString('hex');
    let nonce = require('node:crypto').randomBytes(16).toString('hex');
    await GoogleConditionalAccessServer.create({
      status: 'pending',
      googleCustomerId,
      fleetServerSecret,
      fleetInstanceUrl,
      nonce,
      expiresAt: nowAt + (10 * 60 * 1000),
    });

    return {
      fleetServerSecret,
      nonce,
    };

  }


};
