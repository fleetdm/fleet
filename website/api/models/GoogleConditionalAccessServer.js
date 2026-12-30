/**
 * GoogleConditionalAccessServer.js
 *
 * @description :: A model definition represents a database table/collection.
 * @docs        :: https://sailsjs.com/docs/concepts/models-and-orm/models
 */

module.exports = {

  attributes: {

    //  ╔═╗╦═╗╦╔╦╗╦╔╦╗╦╦  ╦╔═╗╔═╗
    //  ╠═╝╠╦╝║║║║║ ║ ║╚╗╔╝║╣ ╚═╗
    //  ╩  ╩╚═╩╩ ╩╩ ╩ ╩ ╚╝ ╚═╝╚═╝

    googleCustomerId: {
      type: 'string',
      description: 'The Google Workspace customer ID for this registration, stored with the leading "C".',
      extendedDescription: 'Only one connected registration can exist per customer ID (a partial unique index in the database, where status is "connected"). Any number of pending connections can.',
      example: 'C01234abc',
      required: true,
    },

    fleetServerSecret: {
      type: 'string',
      description: 'The randomly generated secret for the Fleet server, used to authenticate requests in both directions.',
      unique: true,
      required: true
    },

    fleetInstanceUrl: {
      type: 'string',
      description: 'The url of the Fleet instance (from the Origin header on create or connect).',
      required: true,
    },

    status: {
      type: 'string',
      description: 'Whether the Fleet server has proven the Google Workspace admin\'s approval yet.',
      extendedDescription: 'Pending connections are unverified, so every lookup that acts on a registration must filter on status "connected".',
      isIn: ['pending', 'connected'],
      defaultsTo: 'connected',
    },

    nonce: {
      type: 'string',
      description: 'For a pending connection, a random value the Fleet server signs into its proof, so a proof can\'t be reused for another connection.',
    },

    expiresAt: {
      type: 'number',
      description: 'For a pending connection, a JS timestamp (epoch ms) of the moment it can no longer be finished.',
      example: 1502844074211,
    },

    serviceAccountClientId: {
      type: 'string',
      description: 'The client ID of the Fleet server\'s Google service account, from the proof checked on connect. Empty for registrations created before connecting required a proof.',
      example: '112233445566778899000',
    },

    //  ╔═╗╔╦╗╔╗ ╔═╗╔╦╗╔═╗
    //  ║╣ ║║║╠╩╗║╣  ║║╚═╗
    //  ╚═╝╩ ╩╚═╝╚═╝═╩╝╚═╝


    //  ╔═╗╔═╗╔═╗╔═╗╔═╗╦╔═╗╔╦╗╦╔═╗╔╗╔╔═╗
    //  ╠═╣╚═╗╚═╗║ ║║  ║╠═╣ ║ ║║ ║║║║╚═╗
    //  ╩ ╩╚═╝╚═╝╚═╝╚═╝╩╩ ╩ ╩ ╩╚═╝╝╚╝╚═╝

  },

};
