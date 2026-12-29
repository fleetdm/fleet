/**
 * ProfileGeneratorRegistration.js
 *
 * @description :: A model definition represents a database table/collection.
 * @docs        :: https://sailsjs.com/docs/concepts/models-and-orm/models
 */

module.exports = {

  attributes: {

    //  ╔═╗╦═╗╦╔╦╗╦╔╦╗╦╦  ╦╔═╗╔═╗
    //  ╠═╝╠╦╝║║║║║ ║ ║╚╗╔╝║╣ ╚═╗
    //  ╩  ╩╚═╩╩ ╩╩ ╩ ╩ ╚╝ ╚═╝╚═╝
    tier: {
      type: 'string',
      description: 'Whether this is a Fleet Free registration, or the usage of a Fleet Premium license.',
      extendedDescription: 'A Fleet Free registration is made by a Fleet server registering.  A Fleet Premium license has one of its own, made on its first request and shared by every Fleet server that sends that license.',
      isIn: ['free', 'premium'],
      defaultsTo: 'free',
    },

    credentialHash: {
      type: 'string',
      description: 'A SHA-256 hash (hex) of the credential requests are counted by: a Fleet Free registration\'s secret, or a Fleet Premium license key\'s header and payload.',
      extendedDescription: 'Only the hash of a secret is stored, since the secret spends AI tokens.  The secret is returned to the Fleet server once, when it registers.  License keys have no ID claim, and their `sub` (the organization) is not unique, so a license is identified by its signed content, without the signature, since the same license can verify under more than one signature encoding.',
      // Named for when this table only held Fleet Free registrations.
      columnName: 'fleetServerSecretHash',
      unique: true,
      required: true,
    },

    fleetServerUrl: {
      type: 'string',
      description: 'The URL of the Fleet server that registered to use the configuration profile generator.',
      extendedDescription: 'Fleet Free only.  Not unique: Fleet servers in development share URLs like http://localhost:8080, and a Fleet server restored from a backup registers again.',
      defaultsTo: '',
    },

    registeredFromIpAddress: {
      type: 'string',
      description: 'The IP address of the client that made this registration.',
      extendedDescription: 'Fleet Free only.  Not used yet.  Recorded so that registrations can be throttled per IP address later without a schema change.',
      defaultsTo: '',
    },

    organization: {
      type: 'string',
      description: 'The organization a Fleet Premium license was issued to, from its `sub`.',
      extendedDescription: 'Fleet Premium only.  Not used by the generator.  Recorded so that support can find a customer\'s usage.',
      defaultsTo: '',
    },

    usageMonth: {
      type: 'string',
      description: 'The UTC month the usage counters on this registration belong to, as YYYY-MM.',
      extendedDescription: 'An empty string until this registration first generates a profile.',
      defaultsTo: '',
    },

    profileGenerationsThisMonth: {
      type: 'number',
      description: 'How many configuration profiles this registration has requested during its usage month.',
      defaultsTo: 0,
    },

    nameAndDescriptionRequestsThisMonth: {
      type: 'number',
      description: 'How many configuration profile names and descriptions this registration has requested during its usage month.',
      defaultsTo: 0,
    },

    //  ╔═╗╔╦╗╔╗ ╔═╗╔╦╗╔═╗
    //  ║╣ ║║║╠╩╗║╣  ║║╚═╗
    //  ╚═╝╩ ╩╚═╝╚═╝═╩╝╚═╝


    //  ╔═╗╔═╗╔═╗╔═╗╔═╗╦╔═╗╔╦╗╦╔═╗╔╗╔╔═╗
    //  ╠═╣╚═╗╚═╗║ ║║  ║╠═╣ ║ ║║ ║║║║╚═╗
    //  ╩ ╩╚═╝╚═╝╚═╝╚═╝╩╩ ╩ ╩ ╩╚═╝╝╚╝╚═╝

  },

};
