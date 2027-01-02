module.exports = {


  friendlyName: 'View microsoft conditional access done',


  description: 'Display "Microsoft conditional access done" page.',


  exits: {

    success: {
      viewTemplatePath: 'pages/microsoft-proxy/microsoft-conditional-access-done'
    }

  },


  fn: async function () {

    // Respond with view.
    return {};

  }


};
