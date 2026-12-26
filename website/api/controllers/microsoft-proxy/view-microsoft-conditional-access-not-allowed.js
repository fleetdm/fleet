module.exports = {


  friendlyName: 'View microsoft conditional access not allowed',


  description: 'Display "Microsoft conditional access not allowed" page.',


  exits: {

    success: {
      viewTemplatePath: 'pages/microsoft-proxy/microsoft-conditional-access-not-allowed'
    }

  },


  fn: async function () {

    // Respond with view.
    return {};

  }


};
