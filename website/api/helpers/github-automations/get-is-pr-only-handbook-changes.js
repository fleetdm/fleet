module.exports = {


  friendlyName: 'Get "Is PR only handbook changes"',


  description: 'Checks each file in a GitHub pull request, and returns true if the PR only changes files in the handbook folder',


  inputs: {
    prNumber: { type: 'number', example: 382, required: true },
    changedPaths: { type: ['string'], description: 'The paths of the files changed by this PR, if already known.  If excluded, they are looked up with the GitHub API.' },
  },

  exits: {

    success: {
      outputFriendlyName: 'Is PR only handbook changes',
      outputDescription: 'Whether the provided pull request only makes changes to the handbook',
      outputType: 'boolean',
    },

  },


  fn: async function ({prNumber, changedPaths}) {

    require('assert')(sails.config.custom.githubAccessToken);

    let owner = 'fleetdm';
    let repo = 'fleet';
    let baseHeaders = {
      'User-Agent': 'Fleet labels',
      'Authorization': `token ${sails.config.custom.githubAccessToken}`
    };

    // [?] https://docs.github.com/en/rest/reference/pulls#list-pull-requests-files
    if (!changedPaths) {
      changedPaths = _.pluck(await sails.helpers.http.get(`https://api.github.com/repos/${owner}/${repo}/pulls/${prNumber}/files`, {
        per_page: 100,//eslint-disable-line camelcase
      }, baseHeaders).retry(['requestFailed', {name: 'TimeoutError'}, {raw: {statusCode: 500}}, {raw: {statusCode: 502}}, {raw: {statusCode: 503}}, {raw: {statusCode: 504}}]), 'filename');// (don't worry, it's the whole path, not the filename)
    }
    // Return false if there are no changed files
    if(changedPaths.length === 0) {
      return false;
    }
    // Check the path of each file that this PR makes changes to.
    let isHandbookOnlyPR = _.all(changedPaths, (changedPath)=>{
      return changedPath.match(/^handbook\//);
    });//∞

    return isHandbookOnlyPR;

  }


};

