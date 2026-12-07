module.exports = {


  friendlyName: 'Generate configuration profile',


  description: 'Generate a configuration profile from an IT admin\'s instructions.',


  extendedDescription: 'Builds the prompts, generates with the model this profile type is generated with in production, checks that what came back is a profile of the requested type, and adds the ADMX install commands a Windows profile needs.',


  inputs: {

    profileType: {
      type: 'string',
      isIn: ['mobileconfig', 'ddm', 'csp', 'android'],
      description: 'The kind of profile to generate.  Pass this or a platform, not both.',
    },

    platform: {
      type: 'string',
      isIn: ['apple', 'windows'],
      description: 'The platform to generate a profile for, leaving the kind of profile to be decided.  Pass this or a profileType, not both.',
      extendedDescription: 'A Windows profile is always a CSP profile.  An Apple one is a declaration or a .mobileconfig, whichever Apple publishes the settings in.',
    },

    forFleet: {
      type: 'boolean',
      defaultsTo: false,
      description: 'Whether Fleet is asking, rather than someone using the profile generator page.',
    },

    naturalLanguageInstructions: {
      type: 'string',
      required: true,
      description: 'What the IT admin asked for, in their own words.'
    },

    baseModel: {
      type: 'string',
      description: 'Generate with this model instead of the one this profile type is generated with in production.',
      extendedDescription: 'For measuring other models against the profile generator\'s test cases.',
    },

    effort: {
      type: 'string',
      description: 'Generate at this effort level instead of the one this profile type is generated with in production.',
    },

    disableThinking: {
      type: 'boolean',
      description: 'true to generate with thinking off, false to generate with it on, instead of the way this profile type is generated in production.',
    },

    useLighterResponseShape: {
      type: 'boolean',
      defaultsTo: true,
      description: 'Whether or not to request less information back with the generated profile.',
    },

    useApplePayloadTypeLookup: {
      type: 'boolean',
      defaultsTo: true,
      description: 'Whether or not to narrow the .mobileconfig schema to the payload types this request needs before generating.',
    },

    writeProfilesFromSettings: {
      type: 'boolean',
      defaultsTo: true,
      description: 'Whether to have the model return a .mobileconfig\'s payloads, or a Windows profile\'s commands, and their values, and write the document from them, rather than have it write the document.',
    },

  },


  exits: {

    success: {
      outputFriendlyName: 'Generation result',
      outputDescription: '{profileType, couldNotGenerateProfile, reasonWhyAProfileCouldNotBeGenerated?, contentDidNotMatchProfileType, generatedProfile?: {profile, profileFilename, deliveryNotes, items, additionalProfiles}, rawResult, generatedWith: {baseModel, effort, disableThinking}, windowsCspAreasProvided, applePayloadTypesProvided, admxTemplatesProvided, route?, timings: {routingMs, configurationMs, generationMs}}',
    },

  },


  fn: async function ({profileType, platform, forFleet, naturalLanguageInstructions, baseModel, effort, disableThinking, useLighterResponseShape, useApplePayloadTypeLookup, writeProfilesFromSettings}) {

    if(!profileType === !platform) {
      throw new Error('Pass either a profileType or a platform to generate a configuration profile for, not both.');
    }

    let startedAt = Date.now();
    let route;
    if(platform === 'windows') {
      profileType = 'csp';
    } else if(platform === 'apple') {
      route = await sails.helpers.routeAppleConfigurationProfileRequest.with({ naturalLanguageInstructions, forFleet });
      if(route.couldNotGenerateProfile) {
        return {
          profileType: undefined,
          couldNotGenerateProfile: true,
          reasonWhyAProfileCouldNotBeGenerated: withoutLinks(route.reasonWhyAProfileCouldNotBeGenerated),
          contentDidNotMatchProfileType: false,
          route,
          timings: { routingMs: Date.now() - startedAt, configurationMs: 0, generationMs: 0 },
        };
      }
      profileType = route.profileType;
    }
    let routedAt = Date.now();

    // Each profile type is generated with the cheapest configuration measured to clear the test suite's 95% bar
    // and its latency budget.  Sonnet 5.5 at low effort was the only model to clear both for every type when
    // models were compared.  Haiku 5.5 with thinking off costs a tenth as much for Android, but it only just
    // cleared the bar there and later fell below it, and it falls well short on every other type.  Turning
    // Sonnet's thinking off roughly halves the slowest Windows and .mobileconfig generations without losing
    // accuracy; DDM declarations are short enough that thinking does not make them slow.
    const GENERATION_SETTINGS_BY_PROFILE_TYPE = {
      mobileconfig: { baseModel: 'claude-sonnet-5-5', effort: 'low', disableThinking: true },
      ddm: { baseModel: 'claude-sonnet-5-5', effort: 'low', disableThinking: false },
      csp: { baseModel: 'claude-sonnet-5-5', effort: 'low', disableThinking: true },
      android: { baseModel: 'claude-sonnet-5-5', effort: 'low', disableThinking: true },
    };

    let productionSettings = GENERATION_SETTINGS_BY_PROFILE_TYPE[profileType];
    let generatedWith = {
      baseModel: baseModel || productionSettings.baseModel,
      effort: effort || productionSettings.effort,
      disableThinking: disableThinking !== undefined ? disableThinking : productionSettings.disableThinking,
    };

    let generatorConfiguration = await sails.helpers.getConfigurationProfileGeneratorConfiguration.with({
      profileType,
      naturalLanguageInstructions,
      useLighterResponseShape,
      useApplePayloadTypeLookup,
      // The router already worked out which payload types a .mobileconfig needs, so the lookup would only
      // ask the same question again.
      applePayloadTypes: useApplePayloadTypeLookup && route && route.profileType === 'mobileconfig' ? route.applePayloadTypes : undefined,
      writeProfilesFromSettings,
      forFleet,
    });
    let configuredAt = Date.now();

    // A refusal is the model declining to answer at all, which the admin sees the same way as the model
    // declining to write this particular profile.
    let generate = async ()=>{
      return await sails.helpers.ai.prompt.with({
        systemPrompt: generatorConfiguration.systemPrompt,
        systemPromptCacheTtl: generatorConfiguration.systemPromptIsTheSameForEveryRequest ? '1h' : undefined,
        prompt: generatorConfiguration.userPrompt,
        baseModel: generatedWith.baseModel,
        effort: generatedWith.effort,
        disableThinking: generatedWith.disableThinking,
        expectJson: true,
      })
      .tolerate('refused', ()=>{
        return { couldNotGenerateProfile: true };
      });
    };
    // A rate limit or an overloaded API usually clears within a second, and one retry fits in the latency
    // budget where a second would not.  Only early on, though: one that starts after about 4 seconds, with a
    // generation taking up to 5, would finish after Fleet has stopped waiting.
    let rawResult = await generate()
    .catch(async (err)=>{
      let isWorthRetrying = err.statusCode === 429 || err.statusCode >= 500;
      if(!isWorthRetrying || Date.now() - startedAt > 4000) {
        throw err;
      }
      sails.log.warn(`Generating a ${profileType} profile failed with a ${err.statusCode} from the LLM API, so it is being retried once.`);
      await new Promise((resolve)=>{ setTimeout(resolve, 1000); });
      return await generate();
    });
    let generatedAt = Date.now();

    let result = {
      profileType,
      couldNotGenerateProfile: false,
      reasonWhyAProfileCouldNotBeGenerated: undefined,
      contentDidNotMatchProfileType: false,
      generatedProfile: undefined,
      rawResult,
      generatedWith,
      windowsCspAreasProvided: generatorConfiguration.windowsCspAreasProvided,
      applePayloadTypesProvided: generatorConfiguration.applePayloadTypesProvided,
      admxTemplatesProvided: generatorConfiguration.admxTemplatesProvided,
      route,
      // The configuration step's time is its lookups' time, so this splits a slow generation into slow
      // routing, a slow lookup, or a slow generation.
      timings: { routingMs: routedAt - startedAt, configurationMs: configuredAt - routedAt, generationMs: generatedAt - configuredAt },
    };

    let applePlatformsNamed = ()=>{
      return route ? route.platformsNamed : sails.helpers.getApplePlatformsNamed.with({ naturalLanguageInstructions });
    };

    // What the model returned, with the document written from its settings where it returned settings, so
    // rawResult stays exactly what the model said.
    let response = rawResult;
    if(writeProfilesFromSettings && (profileType === 'mobileconfig' || profileType === 'csp') && _.isObject(rawResult) && !rawResult.couldNotGenerateProfile) {
      let settingsResponse = rawResult;
      if(profileType === 'mobileconfig' && forFleet && _.isArray(rawResult.payloads)) {
        let withUserScope = sails.helpers.addUserPayloadScopeToMobileconfigSettings.with({
          payloads: rawResult.payloads,
          profileSettings: _.isPlainObject(rawResult.profileSettings) ? rawResult.profileSettings : {},
          deliveryNotes: _.isString(rawResult.deliveryNotes) ? rawResult.deliveryNotes : '',
          platformsNamed: applePlatformsNamed(),
        });
        settingsResponse = withUserScope.reasonWhyAProfileCouldNotBeGenerated ?
          { couldNotGenerateProfile: true, reasonWhyAProfileCouldNotBeGenerated: withUserScope.reasonWhyAProfileCouldNotBeGenerated } :
          _.extend({}, rawResult, withUserScope);
      }
      response = settingsResponse.couldNotGenerateProfile ? settingsResponse : _.extend({}, settingsResponse, profileType === 'mobileconfig' ? mobileconfigWrittenFromPayloadSettings(settingsResponse) : windowsProfileWrittenFromCommands(settingsResponse));
    }

    // A response missing any of these is not a usable profile, whatever else it holds.
    if(!_.isObject(response) ||
        response.couldNotGenerateProfile ||
        !response.configurationProfile ||
        !response.profileFilename ||
        !response.settingsEnforced) {
      result.couldNotGenerateProfile = true;
      result.reasonWhyAProfileCouldNotBeGenerated = _.isObject(response) && response.reasonWhyAProfileCouldNotBeGenerated ? withoutLinks(response.reasonWhyAProfileCouldNotBeGenerated) : undefined;
      return result;
    }

    let profile = withDoubleEscapedLineBreaksRepaired(response.configurationProfile, profileType);

    // The type is promised to whoever asked for it, so content of another type is a failed generation rather
    // than a profile: a .mobileconfig handed back as a declaration is rejected by an MDM, or worse, accepted.
    if(!doesContentMatchProfileType(profile, profileType)) {
      // The instructions themselves stay out of the log: admins put passwords and enrollment tokens in them.
      sails.log.warn(`A generated ${profileType} profile did not look like one, so it was treated as a failed generation.  The instructions were ${naturalLanguageInstructions.length} characters long.`);
      result.couldNotGenerateProfile = true;
      result.contentDidNotMatchProfileType = true;
      return result;
    }

    // The reference leaves these CSPs out and the prompt refuses them, but a model can still write one from memory.
    // Read outside CDATA, where a value such as a sign-in message can quote a LocURI.
    let cspAProfileMustNotWrite = profileType === 'csp' ? (profile.replace(/<!\[CDATA\[[\s\S]*?\]\]>/g, '<![CDATA[]]>').match(/<LocURI\b[^>]*>[^<]*?(?:\/MSFT|\.\/SyncML)\/(AppLocker|DMClient|DMAcc|EnrollmentStatusTracking)\b/i) || [])[1] : undefined;
    if(cspAProfileMustNotWrite) {
      result.couldNotGenerateProfile = true;
      result.reasonWhyAProfileCouldNotBeGenerated = /^AppLocker$/i.test(cspAProfileMustNotWrite) ?
        'AppLocker rules can\'t be generated here. Windows merges them with every other AppLocker policy on the device, so they can block apps the request didn\'t name or undo an allow-list the device already has.' :
        `The ${cspAProfileMustNotWrite} CSP can't be written here. The MDM uses it to manage the device, and a profile that changes it can cut the device off.`;
      return result;
    }

    // The model writes the same Identifier whenever it is asked for the same declaration type, and an MDM that keys
    // declarations on Identifier, as Fleet does, rejects the second.  So every Identifier but one the admin named ends
    // in a random segment.  The model cannot count bytes either, so one that leaves no room for the segment within the
    // 64 Apple allows is derived from the type instead: the longest declaration type is 59 bytes on its own.
    if(profileType === 'ddm') {
      let declaration = JSON.parse(profile);
      let {Type, Identifier} = declaration;
      let identifierFits = _.isString(Identifier) && Identifier !== '' && Buffer.byteLength(Identifier, 'utf8') <= 64;
      // A word such as "passcode", the type itself, or the start of a longer name such as the type can be in the
      // instructions without the admin naming it as the Identifier.  A sentence's closing period still ends a name.
      let wasIdentifierNamedByAdmin = identifierFits && Identifier !== Type && _.contains(Identifier, '.') &&
        new RegExp(`(?:^|[^\\w.-])${_.escapeRegExp(Identifier)}(?![\\w-]|\\.[\\w-])`).test(naturalLanguageInstructions);
      if(!wasIdentifierNamedByAdmin) {
        let identifierToken = require('crypto').randomBytes(4).toString('hex');
        let identifierStem = Identifier;
        if(!identifierFits || Buffer.byteLength(`${Identifier}.${identifierToken}`, 'utf8') > 64) {
          let identifierPrefix = 'com.example.';
          let typeSegment = Type
          .replace(/^com\.apple\.(configuration\.)?/, '')
          .replace(/[^A-Za-z0-9.-]/g, '')
          .slice(0, 64 - identifierPrefix.length - '.'.length - identifierToken.length)
          .replace(/^\.+|\.+$/g, '') || 'declaration';
          identifierStem = `${identifierPrefix}${typeSegment}`;
        }
        profile = JSON.stringify(Object.assign({Type, Identifier: `${identifierStem}.${identifierToken}`}, _.omit(declaration, ['Type', 'Identifier'])), null, 2);
      }
    }

    result.generatedProfile = {
      profile,
      profileFilename: response.profileFilename,
      deliveryNotes: response.deliveryNotes,
      items: response.settingsEnforced,
      additionalProfiles: [],
    };

    if(profileType === 'ddm' && forFleet && _.isString(result.generatedProfile.profile)) {
      let withUserScope = await sails.helpers.addUserPayloadScopeToDeclaration.with({
        profile: result.generatedProfile.profile,
        deliveryNotes: result.generatedProfile.deliveryNotes || '',
        platformsNamed: applePlatformsNamed(),
      });
      result.generatedProfile.profile = withUserScope.profile;
      result.generatedProfile.deliveryNotes = withUserScope.deliveryNotes;
    }

    if(profileType === 'mobileconfig' || profileType === 'ddm') {
      let wasWrittenFromPayloads = profileType === 'mobileconfig' && writeProfilesFromSettings && _.isArray(rawResult.payloads);
      let lifecycleNotes = sails.helpers.addLifecycleNotesToAppleProfile.with({
        profileType,
        profile: result.generatedProfile.profile,
        platformsNamed: applePlatformsNamed(),
        mobileconfigAlternative: route ? route.mobileconfigAlternative : [],
        payloads: wasWrittenFromPayloads ? rawResult.payloads : undefined,
        profileSettings: wasWrittenFromPayloads && _.isPlainObject(rawResult.profileSettings) ? rawResult.profileSettings : undefined,
        deliveryNotes: result.generatedProfile.deliveryNotes || '',
      });
      result.generatedProfile.deliveryNotes = _.compact([result.generatedProfile.deliveryNotes].concat(lifecycleNotes)).join(' ');

      // Apple's schema says only that the device "erases or locks", so the model describes the failed-attempt limit
      // as a lock.  Said whatever platforms the instructions name, since a profile reaches every Apple host it is
      // scoped to, and first, since it is the one note that costs data.
      let maxFailedAttempts;
      if(profileType === 'ddm') {
        let declaration = JSON.parse(result.generatedProfile.profile);
        maxFailedAttempts = declaration.Type === 'com.apple.configuration.passcode.settings' && _.isPlainObject(declaration.Payload) ? declaration.Payload.MaximumFailedAttempts : undefined;
      } else {
        maxFailedAttempts = (String(result.generatedProfile.profile).match(/<key>maxFailedAttempts<\/key>\s*<integer>\s*(\d+)\s*<\/integer>/) || [])[1];
      }
      if(maxFailedAttempts !== undefined) {
        result.generatedProfile.deliveryNotes = _.compact([
          `iPhones and iPads erase all of their data after ${maxFailedAttempts} failed passcode attempts. Macs lock instead.`,
          result.generatedProfile.deliveryNotes,
        ]).join(' ');
      }
    }

    if(profileType === 'csp') {
      let withAdmxDataDefaults = await sails.helpers.addAdmxDataDefaultsToWindowsProfile.with({ profile: result.generatedProfile.profile });
      result.generatedProfile.profile = withAdmxDataDefaults.profile;
      result.generatedProfile.deliveryNotes = _.compact([result.generatedProfile.deliveryNotes].concat(notesOnWindowsNodesThatMayDoNothing(result.generatedProfile.profile), withAdmxDataDefaults.deliveryNotes)).join(' ');
      let withAdmxInstalls = await sails.helpers.addAdmxInstallCommandsToWindowsProfile.with({ profile: result.generatedProfile.profile });
      result.generatedProfile.profile = withAdmxInstalls.profile;
      result.generatedProfile.additionalProfiles = withAdmxInstalls.admxInstallProfiles || [];
      result.generatedProfile.deliveryNotes = _.compact([result.generatedProfile.deliveryNotes].concat(withAdmxInstalls.deliveryNotes)).join(' ');
      result.generatedProfile.deliveryNotes = await sails.helpers.addChromeHomepageNoteToWindowsProfile.with({
        profile: result.generatedProfile.profile,
        deliveryNotes: result.generatedProfile.deliveryNotes,
      });

      // The DeviceLock area holds two sets of password nodes under lookalike names, and nothing in the profile
      // tells the admin which one they got or that the other exists.
      const ACCOUNT_PASSWORD_POLICY_NODES = ['minimumpasswordlength', 'passwordcomplexity', 'passwordhistorysize', 'maximumpasswordage', 'minimumpasswordage'];
      // Only the device lock nodes that have an account policy lookalike.  DevicePasswordEnabled, the idle lock and
      // the failed-attempt limit have none, so a profile of those alone leaves the admin nothing to choose between.
      const DEVICE_LOCK_PASSWORD_NODES = ['mindevicepasswordlength', 'mindevicepasswordcomplexcharacters', 'alphanumericdevicepasswordrequired', 'devicepasswordhistory', 'devicepasswordexpiration'];
      let deviceLockNodesSet = _.map(String(result.generatedProfile.profile).match(/\/Policy\/Config\/DeviceLock\/[^/<\s]+(?=\s*<\/LocURI>)/gi) || [], (locUriEnd)=>{
        return locUriEnd.split('/').pop().toLowerCase();
      });
      let setsAccountPasswordPolicy = _.intersection(deviceLockNodesSet, ACCOUNT_PASSWORD_POLICY_NODES).length > 0;
      let setsDeviceLockPassword = _.intersection(deviceLockNodesSet, DEVICE_LOCK_PASSWORD_NODES).length > 0;
      const ACCOUNT_PASSWORD_POLICY_REACH = 'apply only on Windows 11, version 22H2 or 23H2 with KB5053657, and version 24H2 and later';
      const DEVICE_LOCK_PASSWORD_EFFECT = 'apply to a PIN as well as a password, and applying them makes every local account change its password at next sign-in';
      let passwordPolicyNote;
      if(setsAccountPasswordPolicy && setsDeviceLockPassword) {
        passwordPolicyNote = `This profile sets both Windows' password policy for user accounts and the device lock's password settings. The account settings ${ACCOUNT_PASSWORD_POLICY_REACH}. The device lock settings ${DEVICE_LOCK_PASSWORD_EFFECT}.`;
      } else if(setsAccountPasswordPolicy) {
        passwordPolicyNote = `These are Windows' password policy settings for user accounts, which ${ACCOUNT_PASSWORD_POLICY_REACH}. To cover Windows 10 or set rules for a PIN, ask for the device lock's password settings instead.`;
      } else if(setsDeviceLockPassword && /\bPINs?\b/i.test(naturalLanguageInstructions)) {
        // A PIN asked for without a tenant ID gets the device lock, and nothing else tells the admin the Windows Hello
        // for Business rules exist.  Which of the two wins isn't stated: Microsoft's PassportForWork CSP page says its
        // values take precedence, and its Windows Hello for Business configuration page says the strictest applies.
        passwordPolicyNote = `These are the device lock's password settings, which ${DEVICE_LOCK_PASSWORD_EFFECT}. For a Windows Hello for Business PIN policy on devices joined to Microsoft Entra, ask again with your Entra tenant ID.`;
      } else if(setsDeviceLockPassword) {
        passwordPolicyNote = `These are the device lock's password settings, which ${DEVICE_LOCK_PASSWORD_EFFECT}. To set the password policy for user accounts instead, ask for an account password policy.`;
      }

      // Nothing in a PassportForWork profile says it does nothing on a device outside the tenant it names.
      let passportForWorkTenantIds = _.uniq(Array.from(String(result.generatedProfile.profile).matchAll(/\/Vendor\/MSFT\/PassportForWork\/([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})\//gi), (match)=>{ return match[1].toLowerCase(); }));
      let tenantNote;
      if(passportForWorkTenantIds.length > 0) {
        tenantNote = `These Windows Hello for Business settings apply only to devices joined to the Microsoft Entra tenant ${passportForWorkTenantIds.join(' or ')}, so scope this profile to those devices.`;
      }
      result.generatedProfile.deliveryNotes = _.compact([result.generatedProfile.deliveryNotes, passwordPolicyNote, tenantNote]).join(' ');

      let commandItems = String(result.generatedProfile.profile).match(/<Item>[\s\S]*?<\/Item>/g) || [];
      let dataSetAt = (locUriPattern)=>{
        let itemsAtLocUri = _.filter(commandItems, (item)=>{
          return locUriPattern.test((item.match(/<LocURI>\s*([\s\S]*?)\s*<\/LocURI>/) || [])[1] || '');
        });
        return _.map(itemsAtLocUri, (item)=>{
          return ((item.match(/<Data>([\s\S]*?)<\/Data>/) || [])[1] || '').replace(/^\s*<!\[CDATA\[([\s\S]*)\]\]>\s*$/, '$1');
        });
      };
      let setsNode = (locUriPattern, dataPattern)=>{
        return _.any(dataSetAt(locUriPattern), (data)=>{ return dataPattern.test(data); });
      };
      // Asked to block USB storage, an admin doesn't expect CD/DVD drives and phones to go too.
      if(setsNode(/\/Policy\/Config\/ADMX_RemovableStorage\/RemovableStorageClasses_DenyAll_Access_[12]$/i, /<enabled\s*\/>/i)) {
        result.generatedProfile.deliveryNotes = _.compact([
          result.generatedProfile.deliveryNotes,
          'This blocks all removable storage, not only USB drives: CD/DVD drives, floppy and tape drives, and phones and cameras connected as storage are blocked too.',
        ]).join(' ');
      }
      // Microsoft documents that the wallpaper lock only holds once an image is set too, and a request to lock
      // the wallpaper rarely names one, so the lock is generated alone and the admin is told what it still needs.
      let locksWallpaperWithoutAnImage = setsNode(/\/Policy\/Config\/ADMX_ControlPanelDisplay\/CPL_Personalization_NoDesktopBackgroundUI$/i, /<enabled\s*\/>/i) &&
        !setsNode(/\/Policy\/Config\/ADMX_Desktop\/Wallpaper$/i, /<enabled\s*\/>/i) &&
        !setsNode(/\/Personalization\/DesktopImageUrl$/i, /\S/);
      if(locksWallpaperWithoutAnImage) {
        result.generatedProfile.deliveryNotes = _.compact([
          result.generatedProfile.deliveryNotes,
          'Users can still change the wallpaper until an image is set too: enable ADMX_Desktop/Wallpaper with the path of a .bmp or .jpg already on each host, or, on Windows Enterprise and Education, set Personalization/DesktopImageUrl to an https URL.',
        ]).join(' ');
      }

      // Instructions rarely give all three lockout values, so the admin is shown the ones the profile ended up with.
      // Microsoft's description of the node leaves out its format, and the device rejects a value in any other.
      let accountLockoutNotes = _.map(dataSetAt(/\/Policy\/Config\/DeviceLock\/AccountLockoutPolicy$/i), (data)=>{
        let lockoutValues = (data.trim().match(/^AccountLockoutDuration:(\d+),\s*AccountLockoutThreshold:(\d+),\s*ResetAccountLockoutCounterAfter:(\d+)$/) || []).slice(1).map(Number);
        let [duration, threshold, resetAfter] = lockoutValues;
        let isWithinWindowsRanges = lockoutValues.length === 3 && threshold <= 999 && duration <= 99999 && resetAfter >= 1 && resetAfter <= 99999;
        if(!isWithinWindowsRanges) {
          return 'Check the value of AccountLockoutPolicy: Windows takes AccountLockoutDuration:<minutes>, AccountLockoutThreshold:<attempts>, ResetAccountLockoutCounterAfter:<minutes>, with 0 to 999 attempts, a reset time of 1 to 99999 minutes, and a duration of either 0, which keeps accounts locked until an administrator unlocks them, or 1 to 99999 minutes and at least the reset time.';
        }
        // The model keeps a duration and reset time the request gives, and which one to change is the admin's call:
        // a longer lockout and a shorter count window trade off differently.  Rejected even with a threshold of 0.
        if(duration > 0 && duration < resetAfter) {
          return `Change AccountLockoutPolicy before deploying it: Windows rejects a lockout duration (${duration} minutes) shorter than the reset time (${resetAfter} minutes), so raise AccountLockoutDuration to at least ${resetAfter} or lower ResetAccountLockoutCounterAfter to at most ${duration}.`;
        }
        let reach = setsAccountPasswordPolicy ? 'Account lockout has the same Windows requirement.' : `Account lockout settings ${ACCOUNT_PASSWORD_POLICY_REACH}.`;
        if(threshold === 0) {
          return `Account lockout is off, so accounts don't lock however many failed sign-in attempts there are. ${reach}`;
        }
        return `Accounts lock ${duration === 0 ? 'until an administrator unlocks them' : `for ${duration} minutes`} after ${threshold} failed sign-in attempts, and the count of failed attempts goes back to 0 after ${resetAfter} minutes without one. Values the instructions left out were filled in from Microsoft's security baseline. ${reach} Removing this profile doesn't turn account lockout off, because Windows rejects the removal. To turn it off, set AccountLockoutThreshold to 0 in this profile instead.`;
      });
      result.generatedProfile.deliveryNotes = _.compact([result.generatedProfile.deliveryNotes].concat(accountLockoutNotes)).join(' ');

      // Microsoft's description says the device is wiped, but a PC goes into BitLocker recovery instead.  First, since
      // it locks everyone out of the device rather than one account.
      let maxFailedUnlockAttempts = _.find(dataSetAt(/\/Policy\/Config\/DeviceLock\/MaxDevicePasswordFailedAttempts$/i), (data)=>{
        return /^\s*0*[1-9]\d*\s*$/.test(data);
      });
      if(maxFailedUnlockAttempts !== undefined) {
        result.generatedProfile.deliveryNotes = _.compact([
          `After ${Number(maxFailedUnlockAttempts)} failed attempts to unlock it, a Windows PC restarts into BitLocker recovery and can't be used until someone enters its recovery key. A PC without BitLocker isn't affected. To lock only the account instead, ask for an account lockout policy.`,
          result.generatedProfile.deliveryNotes,
        ]).join(' ');
      }
    }

    return result;

  }


};


/**
 * The configurationProfile and settingsEnforced of a .mobileconfig response, written from the payloads and
 * settings it holds instead.
 *
 * A response with an unusable payload or value is a failed generation, with the reason when there is one, even when
 * the model also wrote a document of its own: a profile missing part of what the model chose is not the profile that
 * was asked for.
 *
 * @param  {Dictionary} rawResult  {payloads, profileSettings, profileFilename, profileDisplayName, profileDescription}
 * @returns {Dictionary}  {configurationProfile, settingsEnforced}, {couldNotGenerateProfile, reasonWhyAProfileCouldNotBeGenerated}, or {}
 */
function mobileconfigWrittenFromPayloadSettings(rawResult) {
  let isUsablePayload = (payload)=>{
    return _.isPlainObject(payload) && _.isString(payload.payloadType) && _.isPlainObject(payload.settings);
  };
  if(!_.isArray(rawResult.payloads) || rawResult.payloads.length === 0 || !_.every(rawResult.payloads, isUsablePayload)) {
    return {};
  }
  let filenameStem = _.kebabCase(String(rawResult.profileFilename || '').replace(/\.mobileconfig$/i, '')) || 'profile';
  let built = sails.helpers.buildMobileconfigFromPayloadSettings.with({
    payloads: rawResult.payloads,
    profileSettings: _.isPlainObject(rawResult.profileSettings) ? rawResult.profileSettings : {},
    // A random last segment, so two profiles generated for the same request never share a PayloadIdentifier: an MDM
    // that keys profiles on it, as Fleet does, rejects the second.
    profileIdentifier: `com.example.${filenameStem}.${require('crypto').randomBytes(4).toString('hex')}`,
    profileDisplayName: _.isString(rawResult.profileDisplayName) && rawResult.profileDisplayName.trim() !== '' ? rawResult.profileDisplayName : filenameStem,
    profileDescription: _.isString(rawResult.profileDescription) ? rawResult.profileDescription : '',
  });
  if(built.unusableValues.length > 0) {
    return { couldNotGenerateProfile: true, reasonWhyAProfileCouldNotBeGenerated: built.unusableValues.join(' ') };
  }
  return { configurationProfile: built.profile, settingsEnforced: built.settingsEnforced };
}


/**
 * The configurationProfile and settingsEnforced of a Windows response, written from the commands it holds instead.
 *
 * Like a .mobileconfig, a response with an unusable command is a failed generation, with the reason it could not be
 * written.
 *
 * @param  {Dictionary} rawResult  {commands, atomic}
 * @returns {Dictionary}  {configurationProfile, settingsEnforced, deliveryNotes}, {couldNotGenerateProfile, reasonWhyAProfileCouldNotBeGenerated}, or {}
 */
function windowsProfileWrittenFromCommands(rawResult) {
  if(!_.isArray(rawResult.commands) || rawResult.commands.length === 0 || !_.every(rawResult.commands, _.isPlainObject)) {
    return {};
  }
  let built = sails.helpers.buildWindowsProfileFromCommands.with({ commands: rawResult.commands, atomic: rawResult.atomic === true });
  if(built.unusableCommands.length > 0) {
    return { couldNotGenerateProfile: true, reasonWhyAProfileCouldNotBeGenerated: built.unusableCommands.join(' ') };
  }
  return {
    configurationProfile: built.profile,
    settingsEnforced: built.settingsEnforced,
    deliveryNotes: _.compact([rawResult.deliveryNotes].concat(built.deliveryNotes)).join(' '),
  };
}


/**
 * Notes on the nodes a Windows profile sets that deploy cleanly and may still do nothing, which nothing else in the
 * profile says: a node Microsoft deprecated, the Store policy, which Windows Pro ignores, and a <data> id that the
 * policy's ADMX template does not define or that no template Windows ships can confirm.
 *
 * Read from the profile rather than from the commands, so a profile the model wrote itself gets them too.
 *
 * @param  {String} profile  The profile's SyncML commands.
 * @returns {Array} sentences
 */
function notesOnWindowsNodesThatMayDoNothing(profile) {
  let path = require('path');
  let nodes = require(path.resolve(sails.config.appPath, 'profile-generator/schema/windows-csp-nodes.json')).nodes;
  // Compared as the profile builder compares them: without the ./Device or ./User scope the reference writes only for
  // some CSPs, without case, and with a {Braced} segment matching any one segment.
  let comparableLocUri = (locUri)=>{ return String(locUri).trim().replace(/^\.\/(?:Device|User)\/Vendor\//i, './Vendor/').toLowerCase(); };
  let deprecatedNodePatterns = _.map(_.filter(nodes, 'deprecated'), (node)=>{
    return new RegExp('^' + _.escapeRegExp(comparableLocUri(node.locUri)).replace(/\\\{[^}]+?\\\}/g, '[^/]+') + '$');
  });
  let itemsSet = _.map(String(profile).match(/<Item\b[^>]*>[\s\S]*?<\/Item\s*>/g) || [], (item)=>{
    return {
      locUri: (item.match(/<LocURI\b[^>]*>\s*([\s\S]*?)\s*<\/LocURI\s*>/) || [])[1] || '',
      data: ((item.match(/<Data\b[^>]*>([\s\S]*?)<\/Data\s*>/) || [])[1] || '').replace(/^\s*<!\[CDATA\[([\s\S]*)\]\]>\s*$/, '$1').replace(/&lt;/g, '<').replace(/&gt;/g, '>'),
    };
  });

  let notes = [];
  let deprecatedNodeNames = _.uniq(_.map(_.filter(itemsSet, (item)=>{
    return _.any(deprecatedNodePatterns, (pattern)=>{ return pattern.test(comparableLocUri(item.locUri)); });
  }), (item)=>{ return item.locUri.split('/').slice(-2).join('/'); }));
  if(deprecatedNodeNames.length > 0) {
    let listedNames = deprecatedNodeNames.length <= 2 ? deprecatedNodeNames.join(' and ') : `${_.initial(deprecatedNodeNames).join(', ')}, and ${_.last(deprecatedNodeNames)}`;
    notes.push(`Microsoft has deprecated ${listedNames}, so ${deprecatedNodeNames.length === 1 ? 'it' : 'they'} may have no effect on current versions of Windows.`);
  }
  // Microsoft's editions table leaves Pro out, and the reference does not carry editions.
  if(_.any(itemsSet, (item)=>{ return /\/ADMX_WindowsStore\/RemoveWindowsStore_[12]$/i.test(item.locUri) && /<enabled\s*\/>/i.test(item.data); })) {
    notes.push('Turning off the Microsoft Store works only on Windows Enterprise, Education, and IoT Enterprise. On Windows Pro, the Store stays available, and blocking it there takes an AppLocker rule.');
  }
  let admxBackedNodesByLocUri = _.indexBy(_.filter(nodes, 'admxBacked'), (node)=>{ return comparableLocUri(node.locUri); });
  let dataIdsIn = (fragment)=>{
    return _.compact(_.map(fragment.match(/<data\b(?:[^>"']|"[^"]*"|'[^']*')*>/gi) || [], (dataElement)=>{
      let idMatch = dataElement.match(/\sid\s*=\s*(?:"([^"]*)"|'([^']*)'|&quot;(.*?)&quot;)/i) || [];
      return idMatch[1] || idMatch[2] || idMatch[3];
    }));
  };
  let unknownDataIds = [];
  let uncheckedDataIds = [];
  for (let item of itemsSet) {
    let node = admxBackedNodesByLocUri[comparableLocUri(item.locUri)];
    if(!node) {
      continue;
    }
    for (let dataId of dataIdsIn(item.data)) {
      let nodeAndId = `${item.locUri.split('/').slice(-2).join('/')}: ${dataId}`;
      if(!node.admxElements) {
        uncheckedDataIds.push(nodeAndId);
      } else if(!_.contains(_.pluck(node.admxElements, 'id'), dataId)) {
        unknownDataIds.push(nodeAndId);
      }
    }
  }
  unknownDataIds = _.uniq(unknownDataIds);
  if(unknownDataIds.length > 0) {
    notes.push(`Check the <data> id${unknownDataIds.length > 1 ? 's' : ''} ${unknownDataIds.join(', ')}: not in Windows' ADMX templates, so the device will reject ${unknownDataIds.length > 1 ? 'their policies' : 'its policy'}.`);
  }
  uncheckedDataIds = _.uniq(uncheckedDataIds);
  if(uncheckedDataIds.length > 0) {
    notes.push(`Check the <data> id${uncheckedDataIds.length > 1 ? 's' : ''} ${uncheckedDataIds.join(', ')}: ${uncheckedDataIds.length > 1 ? 'their policies aren\'t' : 'its policy isn\'t'} in Windows' ADMX templates, so ${uncheckedDataIds.length > 1 ? 'they' : 'it'} couldn't be checked.`);
  }
  return notes;
}


/**
 * A generated profile whose line breaks came back as the two characters \n rather than as line breaks.
 *
 * The prompt asks for line breaks escaped as \n inside the JSON response, and the model sometimes escapes them
 * twice, which leaves backslash-n sequences in the profile itself: a declaration that is no longer JSON, or a
 * plist with stray text between its elements.  Only a profile with no real line break in it is touched, and a
 * JSON profile only when it does not already parse, since a single-line value can legitimately hold a \n.  In
 * XML, only a \n beside markup is a line break: one inside a value, as in C:\Program Files\nodejs, is text.
 *
 * @param  {String} content
 * @param  {String} profileType
 * @returns {String}
 */
function withDoubleEscapedLineBreaksRepaired(content, profileType) {
  if(!_.isString(content) || /\n/.test(content) || !/\\n/.test(content)) {
    return content;
  }
  if(profileType === 'ddm' || profileType === 'android') {
    try {
      JSON.parse(content);
      return content;
    } catch (unusedErr) {
      // Not JSON as written, so see whether it is once its line breaks are real ones.
    }
    try {
      return JSON.stringify(JSON.parse(content.replace(/\\n/g, '\n')), null, 2);
    } catch (unusedErr) {
      return content;
    }
  }
  return content.replace(/>\\n/g, '>\n').replace(/\\n(?=[ \t]*<)/g, '\n');
}


/**
 * A decline reason without its links.
 *
 * Every page that shows a decline already links to the OS settings docs, so a reason links nowhere else.  Done here
 * rather than asked of the model: a prompt rule about how to word a decline made the Android model decline requests
 * it can meet.
 *
 * @param  {String} reason
 * @returns {String}
 */
function withoutLinks(reason) {
  if(!_.isString(reason)) {
    return reason;
  }
  return reason
  .replace(/\[([^\]]+)\]\((?:https?:\/\/|www\.)[^)]*\)/gi, '$1')
  .replace(/\s*\(?(?:https?:\/\/|www\.)[^\s)]+\)?/gi, '')
  .replace(/\s+([.,;:])/g, '$1')
  .replace(/\s{2,}/g, ' ')
  .trim();
}


/**
 * Whether generated content is the kind of document its profile type promises.
 *
 * Deliberately shallow: an MDM validates the document itself, and this only has to tell one profile type
 * from another.
 *
 * @param  {String} content
 * @param  {String} profileType
 * @returns {Boolean}
 */
function doesContentMatchProfileType(content, profileType) {
  let parsedAsJson;
  try {
    parsedAsJson = JSON.parse(content);
  } catch (unusedErr) {
    parsedAsJson = undefined;
  }
  let isAPropertyList = /<plist[\s>]/.test(content);
  switch (profileType) {
    case 'mobileconfig': return isAPropertyList;
    case 'ddm': return _.isObject(parsedAsJson) && !_.isArray(parsedAsJson) && _.isString(parsedAsJson.Type);
    // A declaration is a JSON object too.
    case 'android': return _.isPlainObject(parsedAsJson) && !(_.isString(parsedAsJson.Type) && _.startsWith(parsedAsJson.Type, 'com.apple.'));
    case 'csp': return /^\s*<(?:Add|Replace|Exec|Atomic|Delete)[\s>]/.test(content);
    default: return false;
  }
}
