module.exports = {


  friendlyName: 'Generate one profile',


  description: 'Generate a configuration profile from an IT admin\'s instructions, for a Fleet server.',


  extendedDescription: 'A Fleet Free registration and a Fleet Premium license are each limited per UTC month, counting each request once it is sent to the AI service, and giving it back if the AI service never answers.  Generation runs the profile generator CLI.',


  inputs: {

    platform: {
      type: 'string',
      isIn: ['apple', 'windows', 'android'],
      required: true,
    },

    naturalLanguageInstructions: {
      type: 'string',
      required: true,
    },

    fleetLicenseKey: {
      type: 'string',
      description: 'The Fleet server\'s license key.  Without a valid Fleet Premium license, the request is authenticated by its registration secret instead.',
    },

  },


  exits: {

    success: {
      description: 'A configuration profile was generated for a Fleet server.',
    },

    invalidInput: {
      description: 'The instructions are too long.',
      responseType: 'badRequest',
    },

    couldNotGenerateProfile: {
      description: 'A configuration profile could not be generated using the provided instructions.',
      responseType: 'badRequest',
    },

    unauthorized: {
      description: 'Neither a valid Fleet Premium license key nor a known registration secret was sent.',
      responseType: 'unauthorized',
    },

    generationLimitReached: {
      description: 'This Fleet server\'s registration or license has reached its limit on profile generation for the month.',
      statusCode: 429,
    },

    atCapacity: {
      description: 'This server is already running as many generations as it allows.  Fleet shows this as the AI service being unavailable, not as the limit.',
      statusCode: 503,
    },

  },


  fn: async function ({platform, naturalLanguageInstructions, fleetLicenseKey}) {

    // Fleet waits 9.5 seconds, network included, so the generation has to finish before then.
    const BUDGET_MS = 9000;
    let deadline = Date.now() + BUDGET_MS;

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
    let usage = await sails.helpers.profileGenerator.countOneRequest.with({ registrationId: registration.id, requestType: 'profile' })
    .intercept('limitReached', (err)=>{
      return {generationLimitReached: {error: 'generationLimitReached', resetsAt: err.raw.resetsAt, limit: err.raw.profileLimit}};
    });
    let giveBack = async ()=>{
      await sails.helpers.profileGenerator.giveBackOneRequest.with({ registrationId: registration.id, requestType: 'profile', usageMonth: usage.usageMonth });
    };
    let fleetServerName = registration.tier === 'premium' ? `the Fleet Premium license of ${registration.organization}` : `Fleet Free registration ${registration.id}`;
    sails.log.info(`Generating a configuration profile for ${fleetServerName} (${usage.profileGenerationsThisMonth} of ${usage.profileLimit} profiles this month).`);

    let generation = await sails.helpers.profileGenerator.runCli.with({
      request: {kind: 'profile', platform, instructions: naturalLanguageInstructions},
      deadline,
    })
    .tolerate('atCapacity', ()=>{
      return 'atCapacity';
    });
    if(generation === 'atCapacity') {
      // Not counted, so a busy server never uses up a Fleet server's monthly limit.
      await giveBack();
      throw {atCapacity: {error: 'atCapacity'}};
    }

    switch(generation.outcome) {
      case 'generated':
        return generation.result;
      case 'couldNotGenerate':
      case 'refused':
        throw {couldNotGenerateProfile: {
          error: 'couldNotGenerateProfile',
          reason: generation.reason || 'These instructions could not be turned into a configuration profile.',
        }};
      default:
        // Only a request the model never answered is given back, timeouts included.  An answer that could not be
        // used still cost a generation, and a caller could write instructions that produce one on purpose.
        if(generation.modelAnswered === false) {
          await giveBack();
        }
        throw new Error(`The profile generator CLI did not generate a profile for ${fleetServerName}: ${generation.outcome} ${generation.errorCategory || generation.reason || ''}`);
    }

  }


};
