module.exports = {


  friendlyName: 'Generate one name and description',


  description: 'Name and describe the configuration profile an IT admin\'s instructions ask for, for a Fleet server, quickly enough to show while the profile itself is generated.',


  extendedDescription: 'Authenticated and limited like profile generation, but counted separately: a registration or license also stops getting names and descriptions once it reaches its profile limit.',


  inputs: {
    platform: {
      type: 'string',
      isIn: ['apple', 'windows'],
      required: true
    },
    naturalLanguageInstructions: {
      type: 'string',
      required: true
    },
    fleetLicenseKey: {
      type: 'string',
      description: 'The Fleet server\'s license key.  Without a valid Fleet Premium license, the request is authenticated by its registration secret instead.',
    },
  },


  exits: {
    success: {
      outputDescription: '{name, description}',
      outputExample: {name: 'Disable AirDrop', description: 'Prevents AirDrop from being turned on, so files can\'t be shared with nearby devices over it.'},
    },
    invalidInput: {
      description: 'The instructions are too long.',
      responseType: 'badRequest'
    },
    couldNotNameProfile: {
      description: 'The model declined to name and describe a profile for these instructions.',
      responseType: 'badRequest'
    },
    unauthorized: {
      description: 'Neither a valid Fleet Premium license key nor a known registration secret was sent.',
      responseType: 'unauthorized',
    },
    generationLimitReached: {
      description: 'This Fleet server has reached its limit on profile generation, or on names and descriptions, for the month.',
      statusCode: 429,
    },
  },


  fn: async function ({platform, naturalLanguageInstructions, fleetLicenseKey}) {

    // Fleet's wait starts when it sends the request, so the time limit below starts here too.
    let startedAt = Date.now();

    // Counted the same way as for the profile itself.
    const MAX_INSTRUCTIONS_LENGTH = 2000;
    if(Array.from(naturalLanguageInstructions).length > MAX_INSTRUCTIONS_LENGTH) {
      throw {invalidInput: {error: 'invalidInput', reason: `Instructions must be ${MAX_INSTRUCTIONS_LENGTH} characters or fewer.`}};
    }

    let fleetServer = await sails.helpers.profileGenerator.authenticateFleetServer.with({ req: this.req, fleetLicenseKey })
    .intercept('couldNotAuthenticate', ()=>{
      return 'unauthorized';
    });

    // Fleet Free is counted per registration, and Fleet Premium per license.
    let registration = fleetServer.registration;
    let usage = await sails.helpers.profileGenerator.countOneRequest.with({ registrationId: registration.id, requestType: 'nameAndDescription' })
    .intercept('limitReached', (err)=>{
      return {generationLimitReached: {error: 'generationLimitReached', resetsAt: err.raw.resetsAt, limit: err.raw.profileLimit}};
    });
    let fleetServerName = registration.tier === 'premium' ? `the Fleet Premium license of ${registration.organization}` : `Fleet Free registration ${registration.id}`;
    sails.log.info(`Naming and describing a configuration profile for ${fleetServerName} (${usage.nameAndDescriptionRequestsThisMonth} names and descriptions, ${usage.profileGenerationsThisMonth} of ${usage.profileLimit} profiles this month).`);

    // Fleet's limits on a profile's name and description.
    const MAX_NAME_LENGTH = 255;
    const MAX_DESCRIPTION_LENGTH = 1023;

    // An Apple profile becomes a declaration or a .mobileconfig only once it is generated, which happens at the
    // same time as this, so a description that named a key or a payload could contradict the profile it is
    // shown beside.  It describes the effect instead.  A Windows profile is always CSP, so it can name nodes.
    let whatToDescribe = {
      apple: `an Apple configuration profile.  Describe only what the profile does for the people and devices it
reaches.  Never name a key, payload type, declaration type, or file format: whether the profile ends up as
a declaration or a .mobileconfig is decided elsewhere, after you answer.  A limit on failed passcode attempts
erases all data on an iPhone or iPad once it is reached, and only a Mac locks, so when the instructions ask
for one, say that iPhones and iPads are erased, never only that devices lock.`,
      windows: `a Windows CSP configuration profile.  The description may name the CSP node it sets, in backticks, e.g.
\`./Device/Vendor/MSFT/Policy/Config/Storage/RemovableDiskDenyWriteAccess\`.`,
    }[platform];

    let naming = sails.helpers.ai.prompt.with({
      systemPrompt: `Return ONLY a raw JSON object.  Do not include \`\`\`json, \`\`\`, or any markdown formatting.  Do not include any explanation or text before or after the JSON.  Your entire response must be valid JSON.

An IT admin has asked for ${whatToDescribe}

Another model is writing the profile.  You name it and describe it, so the admin has something to read while it is written.

"name" is a short title an IT admin would give the profile, for what it enforces: "Disable AirDrop", "Require 12-character passwords".  Keep it under 60 characters.
"description" is one or two plain sentences saying what the profile changes.  Keep it under 300 characters.

Respond in JSON with this data shape:
{
  "name": "TODO",
  "description": "TODO"
}`,
      prompt: `Here are the instructions from an IT admin:
\`\`\`
${naturalLanguageInstructions}
\`\`\``,
      baseModel: 'claude-haiku-5-5',
      effort: 'low',
      disableThinking: true,
      expectJson: true,
    })
    .tolerate('refused', ()=>{
      return undefined;
    });

    // Fleet waits 10 seconds for this, so a slower answer is given up on and reported as a failure rather than
    // arriving after Fleet has stopped waiting.
    const TIMEOUT_MS = 8000;
    let timeout;
    let result;
    try {
      result = await Promise.race([naming, new Promise((resolve)=>{ timeout = setTimeout(()=>{ resolve('timedOut'); }, Math.max(0, TIMEOUT_MS - (Date.now() - startedAt))); })]);
    } catch(err) {
      // Only a request the AI service never answered is given back, the same as for a profile.
      if(err.llmDidNotAnswer) {
        await sails.helpers.profileGenerator.giveBackOneRequest.with({ registrationId: registration.id, requestType: 'nameAndDescription', usageMonth: usage.usageMonth });
      }
      throw err;
    } finally {
      clearTimeout(timeout);
    }
    if(result === 'timedOut') {
      // Still given back if the AI service turns out never to have answered, after Fleet has its error.
      naming.catch(async (err)=>{
        if(!err.llmDidNotAnswer) {
          return;
        }
        await sails.helpers.profileGenerator.giveBackOneRequest.with({ registrationId: registration.id, requestType: 'nameAndDescription', usageMonth: usage.usageMonth })
        .tolerate((giveBackErr)=>{
          sails.log.warn(`Could not give back a timed-out name and description request for ${fleetServerName}: ${giveBackErr.message}`);
        });
      });
      throw new Error(`Naming and describing a configuration profile took over ${TIMEOUT_MS}ms.`);
    }

    // A refusal is a decline, reported the way the profile endpoint reports one, rather than a failure.
    if(result === undefined) {
      throw {couldNotNameProfile: {error: 'couldNotNameProfile', reason: 'These instructions could not be named and described as a configuration profile.'}};
    }

    if(!_.isObject(result) || !_.isString(result.name) || !_.isString(result.description) || !result.name.trim() || !result.description.trim()) {
      throw new Error(`The model's name and description were not usable: ${require('util').inspect(result, {depth: 2})}`);
    }
    // Cut to Fleet's limits as a backstop, counted in code points like the instructions are.
    return {
      name: Array.from(result.name.trim()).slice(0, MAX_NAME_LENGTH).join(''),
      description: Array.from(result.description.trim()).slice(0, MAX_DESCRIPTION_LENGTH).join(''),
    };

  }


};
