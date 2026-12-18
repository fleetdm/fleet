/**
 * What Fleet's server can rely on from the profile generator's endpoints over HTTP, checked without calling a
 * model: the CLI run is stubbed, and each request goes through the registered route as a
 * Sails virtual request, so routing, input validation, status codes and response bodies are all the real ones.
 */
const assert = require('assert');
const crypto = require('crypto');


describe('profile generator endpoints over HTTP', function() {

  let originalRunCliHelper;
  let originalLicensePublicKey;
  let originalRoute;
  // Fleet servers authenticate with a license key signed by a key pair made for these tests.
  let licenseSigningKeys = crypto.generateKeyPairSync('ec', { namedCurve: 'P-256' });
  let premiumLicenseKey = require('jsonwebtoken').sign(
    { iss: 'Fleet Device Management Inc.', sub: 'http-contract-tests', tier: 'premium', devices: 10 },
    licenseSigningKeys.privateKey,
    { algorithm: 'ES256', expiresIn: '1h' }
  );
  // The configuration generator page's route checks a CSRF token against a secret kept in the session.
  // Virtual requests have no session of their own, so ones that want a valid token get this secret.
  let csrfTokens = new (require('csrf'))();
  let csrfSecret = csrfTokens.secretSync();
  // What the stubbed CLI run does: a result, or a function that throws or returns one.
  let stubbedOutcome;
  let stubCalls;

  // Mimics a Sails helper call closely enough for .intercept() and .tolerate() the way the actions use them.
  let stubbedHelper = ()=>{
    return {
      with(inputs) {
        stubCalls.push(inputs);
        let outcome = Promise.resolve().then(()=>{ return _.isFunction(stubbedOutcome) ? stubbedOutcome() : stubbedOutcome; });
        outcome.intercept = (handler)=>{ return outcome.catch((err)=>{ throw handler(err); }); };
        outcome.tolerate = (exitName, handler)=>{
          return outcome.catch((err)=>{
            if(err.exit !== exitName) {
              throw err;
            }
            return handler(err);
          });
        };
        return outcome;
      },
    };
  };

  before(function() {
    originalRunCliHelper = sails.helpers.profileGenerator.runCli;
    sails.helpers.profileGenerator.runCli = stubbedHelper();
    originalLicensePublicKey = sails.config.custom.licenseKeyGeneratorPublicKey;
    sails.config.custom.licenseKeyGeneratorPublicKey = licenseSigningKeys.publicKey.export({ type: 'spki', format: 'pem' });
    originalRoute = sails.router.route;
    sails.router.route = function(req, res) {
      if(req && req.headers && req.headers['x-test-csrf-session']) {
        req.session = { csrfSecret };
      }
      return originalRoute.call(this, req, res);
    };
  });

  after(async function() {
    // Every request with the license key counts on a usage row for it.
    await ProfileGeneratorRegistration.destroy({ tier: 'premium', credentialHash: crypto.createHash('sha256').update(premiumLicenseKey.split('.').slice(0, 2).join('.')).digest('hex') });
    sails.helpers.profileGenerator.runCli = originalRunCliHelper;
    sails.config.custom.licenseKeyGeneratorPublicKey = originalLicensePublicKey;
    sails.router.route = originalRoute;
  });

  beforeEach(function() {
    stubCalls = [];
    stubbedOutcome = undefined;
  });

  // A request with no marketingAttribution cookie makes the custom hook set one, which a virtual response
  // cannot do, so every request carries one.
  let post = (url, data, headers)=>{
    return new Promise((resolve)=>{
      sails.request({ method: 'POST', url, data, headers: _.extend({ cookie: 'marketingAttribution=%7B%7D' }, headers) }, (err, res, body)=>{
        resolve(err ? { status: err.status, body: err.body } : { status: res.statusCode, body });
      });
    });
  };
  let requestProfile = (data)=>{ return post('/api/profile-generator/v1/profile', _.extend({ fleetLicenseKey: premiumLicenseKey }, data)); };
  let requestNameAndDescription = (data)=>{ return post('/api/profile-generator/v1/name-and-description', _.extend({ fleetLicenseKey: premiumLicenseKey }, data)); };
  let generatedResult = { outcome: 'generated', modelAnswered: true, result: { profileType: 'ddm', profile: '{}', profileFilename: 'x.json', deliveryNotes: '', items: [], additionalProfiles: [] } };

  it('sends the CLI a profile request with the platform and instructions', async function() {
    stubbedOutcome = generatedResult;
    let response = await requestProfile({ platform: 'apple', naturalLanguageInstructions: 'Turn off AirDrop' });
    assert.strictEqual(response.status, 200);
    assert.deepStrictEqual(stubCalls[0].request, { kind: 'profile', platform: 'apple', instructions: 'Turn off AirDrop' });
  });

  it('generates Android profiles, but doesn\'t name and describe them', async function() {
    stubbedOutcome = { outcome: 'generated', modelAnswered: true, result: { profileType: 'android', profile: '{"cameraDisabled":true}', profileFilename: 'disable-camera.json', deliveryNotes: '', items: [], additionalProfiles: [] } };
    let response = await requestProfile({ platform: 'android', naturalLanguageInstructions: 'Disable the camera' });
    assert.strictEqual(response.status, 200);
    assert.strictEqual(response.body.profileType, 'android');
    let naming = await requestNameAndDescription({ platform: 'android', naturalLanguageInstructions: 'Disable the camera' });
    assert.strictEqual(naming.status, 400);
    assert.strictEqual(stubCalls.length, 1);
  });

  it('no longer has the generator page or its routes', async function() {
    // With a valid CSRF token, so the 404 is from the route being gone rather than the 403 every token-less POST gets.
    for (let url of ['/api/v1/get-llm-generated-configuration-profile', '/api/v1/get-llm-generated-configuration-profile-name-and-description']) {
      let response = await post(url, { platform: 'apple', naturalLanguageInstructions: 'Turn off AirDrop' }, { 'x-test-csrf-session': '1', 'x-csrf-token': csrfTokens.create(csrfSecret) });
      assert.strictEqual(response.status, 404, url);
    }
    let page = await new Promise((resolve)=>{
      sails.request({ method: 'GET', url: '/configuration-generator', headers: { cookie: 'marketingAttribution=%7B%7D' } }, (err, res)=>{ resolve(err ? err.status : res.statusCode); });
    });
    assert.strictEqual(page, 404);
    assert.strictEqual(stubCalls.length, 0);
  });

  it('is a 400 for a platform it does not know', async function() {
    let response = await requestProfile({ platform: 'linux', naturalLanguageInstructions: 'Turn off the camera' });
    assert.strictEqual(response.status, 400);
    assert.strictEqual(stubCalls.length, 0);
  });

  it('counts instructions in code points: 2,000 are accepted and 2,001 are a 400', async function() {
    stubbedOutcome = generatedResult;
    let accepted = await requestProfile({ platform: 'apple', naturalLanguageInstructions: '😀'.repeat(2000) });
    assert.strictEqual(accepted.status, 200);
    assert.strictEqual(accepted.body.profileType, 'ddm');
    let rejected = await requestProfile({ platform: 'apple', naturalLanguageInstructions: '😀'.repeat(2001) });
    assert.strictEqual(rejected.status, 400);
    assert.strictEqual(rejected.body.error, 'invalidInput');
    assert.strictEqual(stubCalls.length, 1);
  });

  it('names the profile type first in a generated profile', async function() {
    stubbedOutcome = generatedResult;
    let response = await requestProfile({ platform: 'apple', naturalLanguageInstructions: 'Require a passcode' });
    assert.strictEqual(response.status, 200);
    assert.strictEqual(Object.keys(response.body)[0], 'profileType');
    assert.strictEqual(response.body.profileFilename, 'x.json');
  });

  it('is a 400 with the reason when the model declines', async function() {
    stubbedOutcome = { outcome: 'couldNotGenerate', reason: 'This request needs two profiles.', modelAnswered: true };
    let response = await requestProfile({ platform: 'apple', naturalLanguageInstructions: 'Turn off AirDrop' });
    assert.strictEqual(response.status, 400);
    assert.deepStrictEqual(response.body, { error: 'couldNotGenerateProfile', reason: 'This request needs two profiles.' });

    for (let declined of [{ outcome: 'couldNotGenerate', modelAnswered: true }, { outcome: 'refused', modelAnswered: true }]) {
      stubbedOutcome = declined;
      response = await requestProfile({ platform: 'apple', naturalLanguageInstructions: 'Turn off AirDrop' });
      assert.strictEqual(response.status, 400);
      assert.strictEqual(response.body.error, 'couldNotGenerateProfile');
      assert.ok(response.body.reason, `a ${declined.outcome} with no reason from the model still gets one`);
    }
  });

  it('is a 500, not a decline, when generation fails or produces the wrong kind of profile', async function() {
    for (let failure of [
      ()=>{ throw new Error('The profile generator CLI is missing.'); },
      { outcome: 'failed', errorCategory: 'rate_limited', modelAnswered: false },
      { outcome: 'failed', errorCategory: 'wrong_profile_type', modelAnswered: true },
      { outcome: 'invalidInput', reason: 'The request is too large.' },
    ]) {
      stubbedOutcome = failure;
      let response = await requestProfile({ platform: 'windows', naturalLanguageInstructions: 'Block removable storage' });
      assert.strictEqual(response.status, 500);
    }
  });

  it('is a 503 when the server is already running as many generations as it allows', async function() {
    stubbedOutcome = ()=>{ throw { exit: 'atCapacity' }; };
    let response = await requestProfile({ platform: 'apple', naturalLanguageInstructions: 'Turn off AirDrop' });
    assert.strictEqual(response.status, 503);
    response = await requestNameAndDescription({ platform: 'apple', naturalLanguageInstructions: 'Turn off AirDrop' });
    assert.strictEqual(response.status, 503);
  });

  it('names and describes a profile, ignoring the forFleet that Fleet also sends', async function() {
    stubbedOutcome = { outcome: 'generated', modelAnswered: true, result: { name: 'Disable AirDrop', description: 'Turns AirDrop off.' } };
    let response = await requestNameAndDescription({ platform: 'apple', forFleet: true, naturalLanguageInstructions: 'Turn off AirDrop' });
    assert.strictEqual(response.status, 200);
    assert.deepStrictEqual(response.body, { name: 'Disable AirDrop', description: 'Turns AirDrop off.' });
    assert.deepStrictEqual(stubCalls[0].request, { kind: 'nameAndDescription', platform: 'apple', instructions: 'Turn off AirDrop' });
  });

  it('is a 400 decline when the model refuses to name and describe a profile', async function() {
    stubbedOutcome = { outcome: 'refused', modelAnswered: true };
    let response = await requestNameAndDescription({ platform: 'apple', naturalLanguageInstructions: 'Turn off AirDrop' });
    assert.strictEqual(response.status, 400);
    assert.strictEqual(response.body.error, 'couldNotNameProfile');
    assert.ok(response.body.reason);
  });

  it('is a 500 when the name or description comes back blank', async function() {
    for (let blank of [{ name: 'Disable AirDrop', description: '   ' }, { name: ' ', description: 'Turns AirDrop off.' }]) {
      stubbedOutcome = { outcome: 'generated', modelAnswered: true, result: blank };
      let response = await requestNameAndDescription({ platform: 'apple', naturalLanguageInstructions: 'Turn off AirDrop' });
      assert.strictEqual(response.status, 500);
    }
  });

  it('is a 500 when naming and describing takes too long', async function() {
    stubbedOutcome = { outcome: 'failed', errorCategory: 'timeout', modelAnswered: false };
    let startedAt = Date.now();
    let response = await requestNameAndDescription({ platform: 'apple', naturalLanguageInstructions: 'Turn off AirDrop' });
    assert.strictEqual(response.status, 500);
    // The CLI helper kills a run at this deadline, so Fleet always gets an answer before its own 10 seconds.
    assert.ok(stubCalls[0].deadline <= Date.now() + 8000 && stubCalls[0].deadline >= startedAt + 8000, `deadline ${stubCalls[0].deadline - startedAt}ms after the request`);
  });

  it('cuts a name and description to Fleet\'s limits, counted in code points', async function() {
    stubbedOutcome = { outcome: 'generated', modelAnswered: true, result: { name: '😀'.repeat(300), description: '😀'.repeat(1100) } };
    let response = await requestNameAndDescription({ platform: 'windows', naturalLanguageInstructions: 'Block removable storage' });
    assert.strictEqual(response.status, 200);
    assert.strictEqual(Array.from(response.body.name).length, 255);
    assert.strictEqual(Array.from(response.body.description).length, 1023);
  });

  it('is a 400 when instructions for a name and description are too long', async function() {
    let response = await requestNameAndDescription({ platform: 'apple', naturalLanguageInstructions: 'a'.repeat(2001) });
    assert.strictEqual(response.status, 400);
    assert.strictEqual(response.body.error, 'invalidInput');
    assert.strictEqual(stubCalls.length, 0);
  });

});
