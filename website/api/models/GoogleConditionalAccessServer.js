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
      example: 'C01234abc',
      unique: true,
      required: true,
    },

    fleetServerSecret: {
      type: 'string',
      description: 'The randomly generated secret for the Fleet server, used to authenticate requests in both directions.',
    },

    fleetInstanceUrl: {
      type: 'string',
      description: 'The url of the connected Fleet instance (from the Origin header on create or connect).',
      required: true,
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
