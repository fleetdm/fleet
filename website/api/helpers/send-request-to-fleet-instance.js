module.exports = {


  friendlyName: 'Send request to Fleet instance',


  description: 'Send an HTTP request to a customer\'s Fleet server and return the parsed response data.',


  extendedDescription:
  'Use this helper instead of `sails.helpers.http` for every request this website sends to a customer\'s Fleet server.\n'+
  '\n'+
  'When `sails.config.custom.fleetInstanceEgressProxyUrl` is set, the request is sent through that forward proxy, so it '+
  'reaches the customer\'s Fleet server from a fixed set of IP addresses that the customer can allow in their firewall. '+
  'Requests to `https://` URLs are tunneled through the proxy (HTTP CONNECT), so the proxy can see the hostname of the '+
  'Fleet server, but not the path, headers (including the API token), or body of the request.\n'+
  '\n'+
  'This helper has the same exits and response handling as `sails.helpers.http.get()` and `sails.helpers.http.post()`, '+
  'so `.retry()`, `.intercept()`, and `.tolerate()` can be used the same way.',


  inputs: {

    url: {
      type: 'string',
      required: true,
      description: 'The fully-qualified URL of an API endpoint on the customer\'s Fleet server.',
      example: 'https://fleet.example.com/api/v1/fleet/me',
    },

    method: {
      type: 'string',
      description: 'The HTTP method to use.',
      defaultsTo: 'GET',
      isIn: ['GET', 'POST'],
    },

    headers: {
      type: {},
      description: 'Headers to include in the request.',
      defaultsTo: {},
    },

    body: {
      type: {},
      description: 'Optional data to send as JSON in the body of the request.',
    },

  },


  exits: {

    success: {
      description: 'The Fleet server responded with a 2xx status code.',
      outputFriendlyName: 'Data',
      outputDescription: 'The response body parsed as JSON. If the body is not valid JSON, the raw string. If the body is empty, `null`.',
      outputType: 'ref',
    },

    non200Response: {
      description: 'The Fleet server responded with a non-2xx status code.',
      outputFriendlyName: 'Server response',
      outputDescription: 'A dictionary representing the response from the server, including the status code, headers, and raw body.',
      outputType: {
        statusCode: 'number',
        headers: {},
        body: 'string',
      },
    },

    requestFailed: {
      description: 'The request could not be sent, or no response was received.',
      extendedDescription: 'This includes failures to connect to the static egress proxy, if one is configured.',
      outputType: 'ref',
    },

  },


  fn: async function ({url, method, headers, body}) {

    // Note: This is the same HTTP client that `sails.helpers.http` uses. That helper cannot set a proxy for an individual
    // request, so this helper uses the client directly.
    let request = require('@sailshq/request');

    let requestOptions = {
      method: method,
      url: url,
      headers: {},
    };

    if(body !== undefined) {
      requestOptions.body = JSON.stringify(body);
      requestOptions.headers['Content-Type'] = 'application/json';
    }

    // Headers passed in to this helper override the defaults set above.
    _.extend(requestOptions.headers, headers);

    // If a static egress proxy is configured, send this request through it.
    // > If one is not configured (e.g. in development), the request is sent directly to the Fleet server.
    if(sails.config.custom.fleetInstanceEgressProxyUrl) {
      requestOptions.proxy = sails.config.custom.fleetInstanceEgressProxyUrl;
    }

    let serverResponse;
    try {
      serverResponse = await new Promise((resolve, reject)=>{
        request(requestOptions, (err, httpResponse)=>{
          if(err) {
            return reject(err);
          }
          return resolve({
            statusCode: httpResponse.statusCode,
            headers: httpResponse.headers || {},
            body: httpResponse.body || '',
          });
        });
      });
    } catch(err) {
      // The request failed. (e.g. The Fleet server or the proxy could not be reached.)
      throw {requestFailed: err};
    }

    if(serverResponse.statusCode >= 300 || serverResponse.statusCode <= 199) {
      throw {non200Response: serverResponse};
    }

    // If there is no response body, return `null`.
    if(serverResponse.body === '') {
      return null;
    }

    // Otherwise, parse the response body as JSON. If it cannot be parsed, return the raw string.
    let responseData;
    try {
      responseData = JSON.parse(serverResponse.body);
    } catch(unusedErr) {
      responseData = serverResponse.body;
    }

    return responseData;

  }


};
