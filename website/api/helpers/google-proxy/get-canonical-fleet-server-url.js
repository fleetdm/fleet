module.exports = {


  friendlyName: 'Get canonical Fleet server URL',


  description: 'Returns the URL a Fleet server sent as its Origin header, if the header is already in canonical form.',


  extendedDescription: 'Fleet servers send their server URL as the Origin, including any path (e.g. when Fleet runs with a URL prefix). Device sign-in results are sent to this URL, so only one spelling of each URL is accepted: lowercase ASCII hostname labels, no trailing dot, no IP address, no percent-encoding, and no dot segments in the path.',


  inputs: {
    origin: {
      type: 'string',
      description: 'The raw value of the Origin header.',
      required: true,
    },
  },


  exits: {
    success: {
      outputFriendlyName: 'Canonical Fleet server URL',
      outputType: 'string',
    },
    invalidOrigin: {
      description: 'The Origin header is not a canonical HTTPS URL for a public hostname.',
    },
  },


  fn: async function ({origin}) {

    // Fleet servers send their URL without a trailing slash, but accept one so the stored form never has it.
    let fleetServerUrl = origin.replace(/\/+$/, '');

    // Local development uses Fleet servers on http://localhost.
    if(sails.config.environment === 'development') {
      return fleetServerUrl;
    }

    let parsedUrl;
    try {
      parsedUrl = new URL(fleetServerUrl);
    } catch(unusedErr) {
      throw 'invalidOrigin';
    }

    let hostnameLabels = parsedUrl.hostname.split('.');
    let canonicalUrl = `https://${parsedUrl.host}${parsedUrl.pathname === '/' ? '' : parsedUrl.pathname}`;
    // The URL parser lowercases the hostname, converts it to punycode, decodes percent-encoding and resolves dot
    // segments, so a header that isn't already in canonical form doesn't match what the parser returns.
    if(parsedUrl.protocol !== 'https:'
      || parsedUrl.username || parsedUrl.password || parsedUrl.search || parsedUrl.hash
      || fleetServerUrl !== canonicalUrl
      || hostnameLabels.length < 2
      || !hostnameLabels.every((label)=>/^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/.test(label))
      || /^[0-9]+$/.test(hostnameLabels[hostnameLabels.length - 1])
      || parsedUrl.hostname.endsWith('.localhost')
      // Path segments can't start with a dot, which rules out dot segments.
      || !/^(\/[A-Za-z0-9_~-][A-Za-z0-9._~-]*)*$/.test(parsedUrl.pathname === '/' ? '' : parsedUrl.pathname)
    ) {
      throw 'invalidOrigin';
    }

    return fleetServerUrl;

  }


};
