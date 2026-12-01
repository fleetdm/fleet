module.exports = {


  friendlyName: 'Get JSON from Fleet instance',


  description: 'Send a GET request to the REST API of a Fleet instance on the public internet and return the parsed response body.',


  inputs: {
    fleetInstanceUrl: {
      type: 'string',
      required: true,
      description: 'The base URL of the Fleet instance.',
      example: 'https://fleet.example.com',
    },
    path: {
      type: 'string',
      required: true,
      description: 'The API path to request, starting with a slash.',
      example: '/api/v1/fleet/me',
    },
    fleetApiKey: {
      type: 'string',
      required: true,
    },
  },


  exits: {
    success: {
      outputDescription: 'The parsed JSON response body, or an empty dictionary if the body was not a JSON object.',
      outputType: {},
    },
    invalidUrl: {
      description: 'The Fleet instance URL is not an https:// URL of a host on the public internet.',
    },
    requestFailed: {
      description: 'The Fleet instance could not be reached.',
    },
    non200Response: {
      description: 'The Fleet instance returned a non-2xx response.',
      outputFriendlyName: 'Status code',
      outputType: 'number',
    },
  },


  fn: async function ({fleetInstanceUrl, path, fleetApiKey}) {
    let net = require('net');
    let dns = require('dns');
    let https = require('https');

    const MAX_RESPONSE_BYTES = 5 * 1024 * 1024;
    const TIMEOUT_MS = 20000;

    let notPublic = new net.BlockList();
    for(let [prefix, bits] of [
      ['0.0.0.0', 8], ['10.0.0.0', 8], ['100.64.0.0', 10], ['127.0.0.0', 8], ['169.254.0.0', 16], ['172.16.0.0', 12],
      ['192.0.0.0', 24], ['192.168.0.0', 16], ['198.18.0.0', 15], ['224.0.0.0', 4], ['240.0.0.0', 4],
    ]) {
      notPublic.addSubnet(prefix, bits, 'ipv4');
    }
    for(let [prefix, bits] of [['::', 127], ['64:ff9b::', 96], ['fc00::', 7], ['fe80::', 10], ['ff00::', 8]]) {
      notPublic.addSubnet(prefix, bits, 'ipv6');
    }

    let parsedUrl;
    try {
      parsedUrl = new URL(fleetInstanceUrl);
    } catch(unusedErr) {
      throw 'invalidUrl';
    }
    if(parsedUrl.protocol !== 'https:' || parsedUrl.username || parsedUrl.password || fleetInstanceUrl.match(/[?#]/)) {
      throw 'invalidUrl';
    }
    let hostname = parsedUrl.hostname.replace(/^\[|\]$/g, '');
    // Note: The lookup function below is not called for IP addresses, so they are checked here.
    if(net.isIP(hostname) && notPublic.check(hostname, net.isIP(hostname) === 6 ? 'ipv6' : 'ipv4')) {
      throw 'invalidUrl';
    }

    let result = await new Promise((resolve)=>{
      // Note: https.request() never follows redirects, so a 3xx response is reported as a non-2xx response.
      let request = https.request({
        method: 'GET',
        hostname,
        port: parsedUrl.port || 443,
        path: parsedUrl.pathname.replace(/\/+$/, '') + path,
        headers: {
          'Authorization': 'Bearer ' + fleetApiKey,
          'Accept': 'application/json',
        },
        timeout: TIMEOUT_MS,
        // The address check runs on the addresses the socket will actually connect to, so a hostname
        // can't pass this check and then resolve somewhere else when the request is sent.
        lookup: (hostnameToResolve, options, done)=>{
          dns.lookup(hostnameToResolve, {all: true}, (err, addresses)=>{
            if(err) {
              return done(err);
            }
            if(addresses.length === 0 || _.any(addresses, (entry)=>{ return notPublic.check(entry.address, entry.family === 6 ? 'ipv6' : 'ipv4'); })) {
              let notAllowedError = new Error('The hostname resolves to an address that is not on the public internet.');
              notAllowedError.code = 'E_ADDRESS_NOT_ALLOWED';
              return done(notAllowedError);
            }
            if(options && options.all) {
              return done(undefined, addresses);
            }
            return done(undefined, addresses[0].address, addresses[0].family);
          });
        },
      }, (response)=>{
        if(response.statusCode < 200 || response.statusCode > 299) {
          response.resume();
          return resolve({exit: 'non200Response', output: response.statusCode});
        }
        let chunks = [];
        let bytesReceived = 0;
        response.on('data', (chunk)=>{
          bytesReceived += chunk.length;
          if(bytesReceived > MAX_RESPONSE_BYTES) {
            request.destroy();
            return resolve({exit: 'requestFailed'});
          }
          chunks.push(chunk);
        });
        response.on('error', ()=>{
          return resolve({exit: 'requestFailed'});
        });
        response.on('end', ()=>{
          let parsedBody;
          try {
            parsedBody = JSON.parse(Buffer.concat(chunks).toString('utf8'));
          } catch(unusedErr) {
            parsedBody = {};
          }
          return resolve({exit: 'success', output: _.isObject(parsedBody) && !_.isArray(parsedBody) ? parsedBody : {}});
        });
      });
      request.on('timeout', ()=>{
        request.destroy();
        return resolve({exit: 'requestFailed'});
      });
      request.on('error', (err)=>{
        return resolve({exit: err.code === 'E_ADDRESS_NOT_ALLOWED' ? 'invalidUrl' : 'requestFailed'});
      });
      request.end();
    });

    if(result.exit === 'non200Response') {
      throw {non200Response: result.output};
    } else if(result.exit !== 'success') {
      throw result.exit;
    }

    return result.output;

  }


};
