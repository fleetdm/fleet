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

    let payloadTypes = _.uniq(_.filter(_.pluck(payloads, 'payloadType'), _.isString));
    // Every entry with the name, since six payload types share com.apple.MCX.
    let payloadTypesOnlyOnMacOSChannel = (channelOnlyField)=>{
      return _.filter(payloadTypes, (payloadType)=>{
        let entries = _.filter(schemaFile.entries, {name: payloadType});
        return entries.length > 0 && _.all(entries, (entry)=>{ return _.contains(entry[channelOnlyField] || [], 'macOS'); });
      });
    };
    let userChannelOnly = payloadTypesOnlyOnMacOSChannel('userChannelOnly');
    let isForMacs = platformsNamed.length === 0 || _.contains(platformsNamed, 'macOS');
    if(userChannelOnly.length === 0 || !isForMacs) {
      return {profileSettings, deliveryNotes};
    }

    let deviceChannelOnly = payloadTypesOnlyOnMacOSChannel('deviceChannelOnly');
    if(deviceChannelOnly.length > 0) {
      // A title where the name has only one, since the six com.apple.MCX payload types each have their own.
      let titlesOf = (names)=>{
        return listed(_.map(names, (name)=>{
          let entries = _.filter(schemaFile.entries, {name});
          return entries.length === 1 && entries[0].title ? entries[0].title : name;
        }));
      };
      return {
        reasonWhyAProfileCouldNotBeGenerated: `On a Mac, Apple installs ${titlesOf(userChannelOnly)} only for one user and ${titlesOf(deviceChannelOnly)} only for the whole Mac, so they can't share a profile. Generate each one on its own.`,
      };
    }

    profileSettings = Object.assign({}, profileSettings, {PayloadScope: 'User'});
    if(!/user channel/i.test(deliveryNotes)) {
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
