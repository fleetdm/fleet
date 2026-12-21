module.exports = {


  friendlyName: 'Add user payload scope to .mobileconfig settings',


  description: 'Set "PayloadScope": "User", and add a note about it, on a generated .mobileconfig with a payload Apple only accepts on the macOS user channel.',


  extendedDescription:
`Fleet installs a profile on a Mac's device channel unless its PayloadScope says "User", and these payloads do
nothing there.  Fleet fails a User-scoped profile on iOS and iPadOS, so a request that names only those
platforms is left alone.  A payload Apple only accepts on the device channel cannot be installed alongside
one, so a profile with one of each is a failed generation.  The prompt asks for all of this too, and this
covers the runs that leave it out.`,


  sync: true,


  inputs: {

    payloads: {
      type: [{}],
      required: true,
      description: 'The payloads the .mobileconfig is written from: [{payloadType, settings}].',
    },

    profileSettings: {
      type: {},
      defaultsTo: {},
      description: 'The keys the .mobileconfig sets on its root dict.',
    },

    deliveryNotes: {
      type: 'string',
      defaultsTo: '',
      description: 'The delivery notes the model wrote.'
    },

    platformsNamed: {
      type: ['string'],
      defaultsTo: [],
      description: 'The Apple platforms the instructions name, e.g. ["iOS"].  With none, the profile is taken to be for Macs.'
    },

  },


  exits: {

    success: {
      outputFriendlyName: 'Settings with user payload scope',
      outputDescription: '{profileSettings, deliveryNotes}, or {reasonWhyAProfileCouldNotBeGenerated} when the payloads need different channels.',
      outputType: 'ref',
    },

  },


  fn: function ({payloads, profileSettings, deliveryNotes, platformsNamed}) {

    let path = require('path');
    let schemaFile = require(path.resolve(sails.config.appPath, 'profile-generator/schema/apple-payload-manifests.json'));

    // What holds each payload to one channel on macOS, by title where there is one.  Six payload types share
    // com.apple.MCX, each with its own keys, so a payload's settings say which of them it is, and one setting from an
    // entry that is only on the channel holds the whole payload to it.  With no setting recognized, every entry with
    // the name has to agree.
    let titlesOnlyOnMacOSChannel = (channelOnlyField)=>{
      let isOnlyOnTheChannel = (entry)=>{ return _.contains(entry[channelOnlyField] || [], 'macOS'); };
      return _.uniq(_.flatten(_.map(_.filter(payloads, (payload)=>{ return _.isString(payload.payloadType); }), (payload)=>{
        let entries = _.filter(schemaFile.entries, {name: payload.payloadType});
        let settingNames = _.isPlainObject(payload.settings) ? Object.keys(payload.settings) : [];
        let entriesWithTheseSettings = _.filter(entries, (entry)=>{
          return _.any(entry.keys, (key)=>{ return _.contains(settingNames, key.key); });
        });
        let entriesHoldingIt = entriesWithTheseSettings.length > 0 ?
          _.filter(entriesWithTheseSettings, isOnlyOnTheChannel) :
          (entries.length > 0 && _.all(entries, isOnlyOnTheChannel) ? entries : []);
        if(entriesHoldingIt.length === 0) {
          return [];
        }
        return entriesHoldingIt.length === 1 && entriesHoldingIt[0].title ? [entriesHoldingIt[0].title] : [payload.payloadType];
      })));
    };
    let userChannelOnly = titlesOnlyOnMacOSChannel('userChannelOnly');
    let isForMacs = platformsNamed.length === 0 || _.contains(platformsNamed, 'macOS');
    if(userChannelOnly.length === 0 || !isForMacs) {
      return {profileSettings, deliveryNotes};
    }

    let deviceChannelOnly = titlesOnlyOnMacOSChannel('deviceChannelOnly');
    if(deviceChannelOnly.length > 0) {
      return {
        reasonWhyAProfileCouldNotBeGenerated: `On a Mac, Apple installs ${listed(userChannelOnly)} only for one user and ${listed(deviceChannelOnly)} only for the whole Mac, so they can't share a profile. Generate each one on its own.`,
      };
    }

    profileSettings = Object.assign({}, profileSettings, {PayloadScope: 'User'});
    // The model is asked to write this note too, and can name the channel without saying who gets the profile or
    // that it needs a label.
    let notesSayWhoGetsItAndHowToScopeIt = /user channel/i.test(deliveryNotes) && /one user/i.test(deliveryNotes) && /\blabel/i.test(deliveryNotes);
    if(!notesSayWhoGetsItAndHowToScopeIt) {
      deliveryNotes = _.compact([deliveryNotes, 'Fleet delivers this profile through the Mac\'s user channel, so it reaches one user per Mac: the user created during setup on a Mac that enrolled automatically, or the user who turned on MDM from My device. It fails on iPhones and iPads, so scope it to Macs with a label.']).join(' ');
    }
    return {profileSettings, deliveryNotes};

  }


};


/**
 * Names joined the way a sentence lists them: "a", "a and b", "a, b, and c".
 *
 * @param  {Array} names
 * @returns {String}
 */
function listed(names) {
  if(names.length <= 2) {
    return names.join(' and ');
  }
  return `${_.initial(names).join(', ')}, and ${_.last(names)}`;
}
