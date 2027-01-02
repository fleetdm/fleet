module.exports = {


  friendlyName: 'View microsoft conditional access error',


  description: 'Display "Microsoft conditional access error" page.',


  exits: {

    success: {
      viewTemplatePath: 'pages/microsoft-proxy/microsoft-conditional-access-error'
    }

  },


  fn: async function () {

    // Respond with view.
    return {};

  }


};
