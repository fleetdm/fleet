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

    atCapacity: {
      description: 'This server is already running as many generations as it allows.  Fleet shows this as the AI service being unavailable, not as the limit.',
      statusCode: 503,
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
    // Fleet waits 10 seconds for this, so a slower answer is given up on and reported as a failure rather than
    // arriving after Fleet has stopped waiting.
    const BUDGET_MS = 8000;

    let naming = await sails.helpers.profileGenerator.runCli.with({
      request: {kind: 'nameAndDescription', platform, instructions: naturalLanguageInstructions},
      deadline: startedAt + BUDGET_MS,
    })
    .tolerate('atCapacity', ()=>{
      return 'atCapacity';
    });
    let giveBack = async ()=>{
      await sails.helpers.profileGenerator.giveBackOneRequest.with({ registrationId: registration.id, requestType: 'nameAndDescription', usageMonth: usage.usageMonth });
    };
    if(naming === 'atCapacity') {
      // Not counted, so a busy server never uses up a Fleet server's monthly limit.
      await giveBack();
      throw {atCapacity: {error: 'atCapacity'}};
    }

    // A refusal is a decline, reported the way the profile endpoint reports one, rather than a failure.
    if(naming.outcome === 'refused' || naming.outcome === 'couldNotGenerate') {
      throw {couldNotNameProfile: {error: 'couldNotNameProfile', reason: 'These instructions could not be named and described as a configuration profile.'}};
    }
    if(naming.outcome !== 'generated') {
      // Only a request the model never answered is given back, timeouts included, the same as for a profile.
      if(naming.modelAnswered === false) {
        await giveBack();
      }
      throw new Error(`The profile generator CLI did not name and describe a profile for ${fleetServerName}: ${naming.outcome} ${naming.errorCategory || naming.reason || ''}`);
    }

    let result = naming.result;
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
