module.exports = {


  friendlyName: 'Remove one Google conditional access customer',


  description: 'Deletes the Google conditional access registration or pending connection for a provided Google customer ID.',


  inputs: {
    googleCustomerId: {
      type: 'string',
      required: true,
    },
    fleetServerSecret: {
      type: 'string',
      required: true,
    },
  },


  exits: {
    success: {
      description: 'The Google conditional access registration or pending connection has been deleted.'
    },
    customerNotFound: {
      description: 'A Google conditional access registration or pending connection could not be found using the provided information.',
      responseType: 'notFound',
    },
  },


  fn: async function ({googleCustomerId, fleetServerSecret}) {

    // Google's device APIs use the customer ID without the leading "C", so accept either form and match it with one.
    googleCustomerId = 'C' + googleCustomerId.replace(/^C/, '');

    let destroyedRegistration = await GoogleConditionalAccessServer.destroyOne({googleCustomerId, fleetServerSecret});
    // Fleet servers also cancel connections they started but won't finish.
    let destroyedPendingConnection = await GoogleConditionalAccessPendingConnection.destroyOne({googleCustomerId, fleetServerSecret});
    if(!destroyedRegistration && !destroyedPendingConnection) {
      throw 'customerNotFound';
    }

    // All done.
    return;

  }


};
