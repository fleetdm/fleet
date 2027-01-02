// Runs started by this process that haven't exited yet.
let runningCount = 0;

module.exports = {


  friendlyName: 'Run CLI',


  description: 'Generate a configuration profile, or a profile\'s name and description, with the profile generator CLI.',


  extendedDescription: 'The CLI is built from a pinned Fleet release into .tools/profile-generator.  The request goes on stdin and nothing else is passed in, except the provider key, so the CLI never sees the website\'s other secrets.  Its stderr is only logged, never returned.',


  inputs: {

    request: {
      type: {},
      required: true,
      description: 'The CLI\'s request: {kind, platform, instructions}.',
    },

    deadline: {
      type: 'number',
      required: true,
      description: 'When the caller stops waiting, as a JS timestamp.  The CLI is told to give up shortly before, and killed at it.',
    },

  },


  exits: {

    success: {
      outputDescription: 'The CLI\'s result: {outcome, result, reason, errorCategory, modelAnswered}.  A run that produced nothing usable is reported as a failure the model didn\'t answer.',
    },

    atCapacity: {
      description: 'As many runs as this server allows are already going.',
    },

  },


  fn: async function ({request, deadline}) {

    const path = require('path');
    const {spawn} = require('child_process');

    // Each run takes up to about 70 MB, so the cap keeps a burst from exhausting the dyno's memory.
    const maxConcurrentRuns = sails.config.custom.profileGeneratorMaxConcurrentRuns || 4;
    // Room for the CLI to report a timeout itself before it is killed.
    const SELF_TIMEOUT_MARGIN_MS = 300;
    // The CLI rejects a request over 64 KiB; checking here keeps one from ever starting a process.
    const MAX_REQUEST_BYTES = 64 * 1024;
    const MAX_STDOUT_BYTES = 5 * 1024 * 1024;
    const STDERR_TAIL_BYTES = 4096;

    let requestBody = JSON.stringify(request);
    if(Buffer.byteLength(requestBody) > MAX_REQUEST_BYTES) {
      return {outcome: 'invalidInput', reason: 'The request is too large.'};
    }
    if(!sails.config.custom.anthropicSecret) {
      throw new Error('The profile generator CLI can\'t run: sails.config.custom.anthropicSecret is not set.');
    }
    // Overridable so tests can run a fake CLI.
    let cliPath = sails.config.custom.profileGeneratorCliPath || path.resolve(sails.config.appPath, '.tools/profile-generator');
    if(!await sails.helpers.fs.exists(cliPath)) {
      throw new Error(`The profile generator CLI is missing from ${cliPath}.  Build it with \`go build -o website/.tools/profile-generator ./cmd/profile-generator\`.`);
    }

    let timeLeftMs = deadline - Date.now();
    if(timeLeftMs <= SELF_TIMEOUT_MARGIN_MS) {
      return {outcome: 'failed', errorCategory: 'timeout', modelAnswered: false};
    }
    if(runningCount >= maxConcurrentRuns) {
      throw 'atCapacity';
    }

    runningCount++;
    try {
      return await new Promise((resolve)=>{
        let child = spawn(cliPath, ['--timeout', `${timeLeftMs - SELF_TIMEOUT_MARGIN_MS}ms`], {
          env: {ANTHROPIC_API_KEY: sails.config.custom.anthropicSecret},
          stdio: ['pipe', 'pipe', 'pipe'],
        });

        let stdout = [];
        let stdoutBytes = 0;
        let stdoutTooLarge = false;
        let stderrTail = '';
        let killed = false;
        // A process that fails to start emits both 'error' and 'close'.
        let finished = false;

        child.stdout.on('data', (chunk)=>{
          stdoutBytes += chunk.length;
          if(stdoutBytes > MAX_STDOUT_BYTES) {
            stdoutTooLarge = true;
            child.kill('SIGKILL');
            return;
          }
          stdout.push(chunk);
        });
        child.stderr.on('data', (chunk)=>{
          stderrTail = (stderrTail + chunk.toString()).slice(-STDERR_TAIL_BYTES);
        });
        // A write to a CLI that has already exited would otherwise be an unhandled error.
        child.stdin.on('error', ()=>{});

        let killTimer = setTimeout(()=>{
          killed = true;
          child.kill('SIGKILL');
        }, timeLeftMs);

        let finish = (exitDescription)=>{
          if(finished) {
            return;
          }
          finished = true;
          clearTimeout(killTimer);
          let result;
          try {
            result = JSON.parse(Buffer.concat(stdout).toString());
          } catch(unusedErr) {
            result = undefined;
          }
          if(!_.isObject(result) || !_.isString(result.outcome) || stdoutTooLarge) {
            sails.log.warn(`The profile generator CLI produced no usable result (${killed ? 'killed at the deadline' : exitDescription}).  Last of its log: ${stderrTail}`);
            resolve({outcome: 'failed', errorCategory: killed ? 'timeout' : 'unreadable', modelAnswered: false});
            return;
          }
          if(result.outcome === 'failed') {
            sails.log.warn(`The profile generator CLI failed with ${result.errorCategory}.  Last of its log: ${stderrTail}`);
          }
          resolve(result);
        };
        child.on('error', (err)=>{ finish(`could not start: ${err.message}`); });
        child.on('close', (code, signal)=>{ finish(signal ? `exited on ${signal}` : `exited with ${code}`); });

        child.stdin.end(requestBody);
      });
    } finally {
      runningCount--;
    }

  }


};
