/**
 * GoogleConditionalAccessPendingConnection.js
 *
 * @description :: A Fleet server's started Google conditional access connection, before it proves the Google Workspace admin's approval.
 * @docs        :: https://sailsjs.com/docs/concepts/models-and-orm/models
 */

module.exports = {

  attributes: {

    //  ╔═╗╦═╗╦╔╦╗╦╔╦╗╦╦  ╦╔═╗╔═╗
    //  ╠═╝╠╦╝║║║║║ ║ ║╚╗╔╝║╣ ╚═╗
    //  ╩  ╩╚═╩╩ ╩╩ ╩ ╩ ╚╝ ╚═╝╚═╝

    googleCustomerId: {
      type: 'string',
      description: 'The Google Workspace customer ID the Fleet server is connecting, stored with the leading "C".',
      example: 'C01234abc',
      required: true,
    },

    fleetServerSecret: {
      type: 'string',
      description: 'The randomly generated secret for the Fleet server. It becomes the registration\'s secret once the proof is checked.',
      unique: true,
      required: true,
    },

    fleetInstanceUrl: {
      type: 'string',
      description: 'The url of the Fleet instance (from the Origin header on connect).',
      required: true,
    },

    nonce: {
      type: 'string',
      description: 'A random value the Fleet server signs into its proof, so a proof can\'t be reused for another connection.',
      required: true,
    },

    expiresAt: {
      type: 'number',
      description: 'A JS timestamp (epoch ms) representing the moment this pending connection can no longer be finished.',
      example: 1502844074211,
      required: true,
    },

  },

};
