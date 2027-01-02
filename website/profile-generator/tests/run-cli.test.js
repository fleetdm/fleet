/**
 * How the website runs the profile generator CLI, checked with fake CLIs: small shell scripts standing in for
 * the real binary, so nothing here calls a model.
 */
const assert = require('assert');
const fs = require('fs');
const os = require('os');
const path = require('path');


describe('running the profile generator CLI', function() {

  let originalConfig;
  let request = { kind: 'profile', platform: 'apple', instructions: 'Turn off AirDrop' };

  // A fake CLI: a shell script with this body.
  let writeFakeCli = (body)=>{
    let cliPath = path.join(fs.mkdtempSync(path.join(os.tmpdir(), 'fake-profile-generator-')), 'profile-generator');
    fs.writeFileSync(cliPath, `#!/bin/sh\n${body}\n`, { mode: 0o755 });
    return cliPath;
  };
  let run = (body, timeLeftMs = 9000)=>{
    sails.config.custom.profileGeneratorCliPath = writeFakeCli(body);
    return sails.helpers.profileGenerator.runCli.with({ request, deadline: Date.now() + timeLeftMs });
  };

  before(function() {
    originalConfig = _.pick(sails.config.custom, 'profileGeneratorCliPath', 'profileGeneratorMaxConcurrentRuns', 'anthropicSecret');
    sails.config.custom.anthropicSecret = 'sk-ant-for-tests';
  });

  after(function() {
    _.extend(sails.config.custom, originalConfig);
  });

  afterEach(function() {
    delete process.env.WEBSITE_SECRET_FOR_TESTS;
    sails.config.custom.profileGeneratorMaxConcurrentRuns = originalConfig.profileGeneratorMaxConcurrentRuns;
  });

  it('sends the request on stdin with the provider key and nothing else from the website\'s environment', async function() {
    process.env.WEBSITE_SECRET_FOR_TESTS = 'must-not-reach-the-cli';
    let result = await run(`request=$(cat)
printf '{"outcome":"generated","modelAnswered":true,"result":{"request":%s,"key":"%s","leaked":"%s","args":"%s"}}' "$request" "$ANTHROPIC_API_KEY" "$WEBSITE_SECRET_FOR_TESTS" "$*"`);
    assert.strictEqual(result.outcome, 'generated');
    assert.deepStrictEqual(result.result.request, request);
    assert.strictEqual(result.result.key, 'sk-ant-for-tests');
    assert.strictEqual(result.result.leaked, '');
    let [flag, timeout] = result.result.args.split(' ');
    assert.strictEqual(flag, '--timeout');
    let timeoutMs = Number(timeout.replace(/ms$/, ''));
    assert.ok(timeoutMs > 8500 && timeoutMs <= 8700, `--timeout ${timeout} for a 9-second deadline`);
  });

  it('kills a CLI still running at the deadline, and reports it as a timeout the model didn\'t answer', async function() {
    let startedAt = Date.now();
    let result = await run('cat > /dev/null; exec sleep 10', 600);
    assert.deepStrictEqual(result, { outcome: 'failed', errorCategory: 'timeout', modelAnswered: false });
    assert.ok(Date.now() - startedAt < 2000, `answered after ${Date.now() - startedAt}ms`);
  });

  it('reports output it can\'t read as a failure the model didn\'t answer', async function() {
    for (let body of ['echo not json', 'exit 3', 'echo \'{"no":"outcome"}\'']) {
      assert.deepStrictEqual(await run(body), { outcome: 'failed', errorCategory: 'unreadable', modelAnswered: false }, body);
    }
  });

  it('reads the result whatever the exit code, and never returns stderr', async function() {
    let result = await run(`cat > /dev/null
echo 'secret detail from the log' >&2
echo '{"outcome":"failed","errorCategory":"rate_limited","modelAnswered":false}'
exit 1`);
    assert.deepStrictEqual(result, { outcome: 'failed', errorCategory: 'rate_limited', modelAnswered: false });
    assert.ok(!JSON.stringify(result).includes('secret detail'));
  });

  it('rejects a request over 64 KiB without starting the CLI', async function() {
    let marker = path.join(fs.mkdtempSync(path.join(os.tmpdir(), 'fake-profile-generator-')), 'started');
    sails.config.custom.profileGeneratorCliPath = writeFakeCli(`touch ${marker}`);
    let result = await sails.helpers.profileGenerator.runCli.with({ request: _.extend({}, request, { instructions: 'a'.repeat(70 * 1024) }), deadline: Date.now() + 9000 });
    assert.strictEqual(result.outcome, 'invalidInput');
    assert.ok(!fs.existsSync(marker));
  });

  it('turns away a run over the cap on concurrent runs', async function() {
    sails.config.custom.profileGeneratorMaxConcurrentRuns = 1;
    sails.config.custom.profileGeneratorCliPath = writeFakeCli('cat > /dev/null; sleep 1; echo \'{"outcome":"refused","modelAnswered":true}\'');
    let runOne = ()=>{
      return sails.helpers.profileGenerator.runCli.with({ request, deadline: Date.now() + 9000 })
      .tolerate('atCapacity', ()=>{ return 'atCapacity'; });
    };
    let results = await Promise.all([runOne(), runOne()]);
    assert.deepStrictEqual(_.map(results, (result)=>{ return result.outcome || result; }).sort(), ['atCapacity', 'refused']);
    // The slot is free again once the first run is over.
    assert.strictEqual((await runOne()).outcome, 'refused');
  });

  it('fails when the CLI is missing', async function() {
    sails.config.custom.profileGeneratorCliPath = path.join(os.tmpdir(), 'no-such-profile-generator');
    await assert.rejects(sails.helpers.profileGenerator.runCli.with({ request, deadline: Date.now() + 9000 }), /missing/);
  });

});
