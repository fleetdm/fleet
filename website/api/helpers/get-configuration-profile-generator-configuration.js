module.exports = {


  friendlyName: 'Get configuration profile generator configuration',


  description: 'Builds and returns the prompts and configuration that the configuration profile generator and related test script uses.',



  inputs: {
    profileType: {
      type: 'string',
      required: true,
      isIn: [
        'mobileconfig',
        'ddm',
        'csp',
        'android',
      ],
    },
    naturalLanguageInstructions: {
      type: 'string',
      required: true,
      description: 'What the IT admin asked for, in their own words.'
    },

    useLighterResponseShape: {
      type: 'boolean',
      defaultsTo: false,
      description: 'Whether or not to request less information back with the generated profile.'
    },

    useApplePayloadTypeLookup: {
      type: 'boolean',
      defaultsTo: false,
      description: 'Whether or not to send a lookup prompt first that narrows the .mobileconfig schema to the payload types this request needs.',
      extendedDescription: 'Without it, the full .mobileconfig schema is provided, without key descriptions.'
    },

    applePayloadTypes: {
      type: ['string'],
      description: 'The payload types to narrow the .mobileconfig schema to, when they are already known, in place of the lookup.',
      extendedDescription: 'An empty array provides the full schema, as a lookup that found nothing does.',
    },

    writeProfilesFromSettings: {
      type: 'boolean',
      defaultsTo: false,
      description: 'Whether to ask for a .mobileconfig\'s payloads, or a Windows profile\'s commands, and their values, rather than the document itself.',
      extendedDescription: 'Only .mobileconfig and Windows profiles are written from settings; every other profile type ignores this.',
    },

    forFleet: {
      type: 'boolean',
      defaultsTo: false,
      description: 'Whether the profile is for Fleet, which adds the rules and limits of Fleet\'s own profile checks.'
    },

  },


  exits: {

    success: {
      outputFriendlyName: 'Configuration profile generator configuration',
    },

  },


  fn: async function ({profileType, naturalLanguageInstructions, useLighterResponseShape, useApplePayloadTypeLookup, applePayloadTypes, writeProfilesFromSettings, forFleet}) {

    let path = require('path');
    let isWrittenFromSettings = writeProfilesFromSettings && (profileType === 'mobileconfig' || profileType === 'csp');

    // Both Apple schemas are generated from apple/device-management by
    // `sails run regenerate-apple-profile-schemas` rather than maintained here by hand.  The
    // hand-maintained versions gave key names and types only, which stops the model inventing a key but
    // not picking the wrong real one -- and they had already drifted, still listing VPPType after Apple
    // removed it.
    //
    // The DDM schema goes in whole: it renders to ~6k tokens.  The .mobileconfig one is looked up first,
    // the way the Windows reference below is.  Whole, it rendered to ~13k tokens of mostly bare key names,
    // and the model still picked keys by what their names suggested -- AutomaticallyInstallAppUpdates
    // under com.apple.appstore, a `position` key read off position-immutable -- because nothing next to a
    // name said what the key does.  Narrowed to the few payload types a request needs, every key can carry
    // Apple's description of it.
    // How the Apple schemas mark availability, for the description of each.
    let availabilityLegend = (whatIsListed)=>{
      return `A ${whatIsListed}'s \`[...]\` gives the platforms it applies to and the OS version each introduced it in,
with the versions Apple deprecated or removed it in where it has, and \`supervised\` where it only applies to
supervised devices.  A key's \`[...]\` says only how the key differs from what it sits in: \`[only iOS]\` means
the key does nothing on any other platform, \`[macOS removed 27.0]\` means it does nothing on macOS 27 or
later, and \`[iOS supervised]\` means it does nothing on an iPhone or iPad that is not supervised.`;
    };

    let appleSchema;
    let appleSchemaDescription;
    let applePayloadTypesProvided = [];
    if(profileType === 'mobileconfig' || profileType === 'ddm') {

      let filename = profileType === 'ddm' ? 'apple-ddm-declarations.json' : 'apple-payload-manifests.json';
      let schemaFilePath = path.resolve(sails.config.appPath, `profile-generator/schema/${filename}`);
      let schemaFile;
      try {
        schemaFile = require(schemaFilePath);
      } catch (err) {
        throw new Error(
          `Could not read the Apple ${profileType} schema at ${schemaFilePath}.  Run ` +
          `\`sails run regenerate-apple-profile-schemas\` to build it.  Full error: ${err.message}`
        );
      }

      // Fleet rejects these declaration types on upload, and cannot deliver the asset declarations the others require.
      // Filtered in a copy, since `require` hands every caller the same cached object.
      if(profileType === 'ddm' && forFleet) {
        const DECLARATION_TYPES_FLEET_REJECTS = [
          'com.apple.configuration.watch.enrollment',
          'com.apple.configuration.account.google',
          'com.apple.management.server-capabilities',
          'com.apple.configuration.management.status-subscriptions',
          'com.apple.configuration.package',
        ];
        schemaFile = Object.assign({}, schemaFile, {
          entries: _.compact(_.map(schemaFile.entries, (entry)=>{
            if(_.contains(DECLARATION_TYPES_FLEET_REJECTS, entry.name)) {
              return undefined;
            }
            let pruned = withoutAssetReferences(entry.keys);
            return pruned.lostARequiredKey ? undefined : Object.assign({}, entry, { keys: pruned.keys });
          })),
        });
      }

      // A nested key renders inside its parent's braces, so no parent can be rendered until every one of
      // its children has been, which is what the recursion below is for: a key's subkeys are rendered on
      // the way to rendering the key that has to quote them.
      //
      // MAX_DEPTH is where nesting stops paying for itself.  Keys at that depth still render, as
      // `Parent{}`, but their contents do not: past three levels the braces describe the shape of Apple's
      // YAML rather than anything the model has to get right.
      const MAX_DEPTH = 3;

      // Where a payload type or declaration applies, when Apple introduced, deprecated, or removed it there,
      // and whether it needs a supervised device, e.g. "iOS 17.0+ supervised, macOS 14.0+ deprecated 26.0".
      let availabilityText = (supportedOS)=>{
        return _.map(_.filter(Object.keys(supportedOS || {}), (platformName)=>{
          return supportedOS[platformName].introduced && supportedOS[platformName].introduced !== 'n/a';
        }), (platformName)=>{
          let versions = supportedOS[platformName];
          return _.compact([
            `${platformName} ${versions.introduced}+`,
            versions.supervised ? 'supervised' : undefined,
            versions.deprecated ? `deprecated ${versions.deprecated}` : undefined,
            versions.removed ? `removed ${versions.removed}` : undefined,
          ]).join(' ');
        }).join(', ');
      };

      // How a key's availability differs from the payload type, declaration, or key it sits in, e.g.
      // "[only iOS]", "[iOS supervised]" or "[macOS removed 27.0]".  Empty for most keys, which have nothing
      // of their own: a key with no supportedOS has its nearest ancestor's.
      let lifecycleMarker = (supportedOS, inheritedSupportedOS)=>{
        if(!supportedOS) {
          return '';
        }
        let platformsAvailableOn = (lifecycle)=>{
          return _.filter(Object.keys(lifecycle || {}), (platformName)=>{
            return lifecycle[platformName].introduced && lifecycle[platformName].introduced !== 'n/a';
          });
        };
        let platformNames = platformsAvailableOn(supportedOS);
        let parts = [];
        if(platformNames.length > 0 && platformNames.length < platformsAvailableOn(inheritedSupportedOS).length) {
          parts.push(`only ${platformNames.join(', ')}`);
        }
        for (let platformName of platformNames) {
          let versions = supportedOS[platformName];
          let inheritedVersions = (inheritedSupportedOS || {})[platformName] || {};
          let changes = _.compact([
            versions.supervised && !inheritedVersions.supervised ? 'supervised' : undefined,
            versions.deprecated && versions.deprecated !== inheritedVersions.deprecated ? `deprecated ${versions.deprecated}` : undefined,
            versions.removed && versions.removed !== inheritedVersions.removed ? `removed ${versions.removed}` : undefined,
          ]);
          if(changes.length > 0) {
            parts.push(`${platformName} ${changes.join(', ')}`);
          }
        }
        return parts.length > 0 ? `[${parts.join('; ')}]` : '';
      };

      let renderKey = (key, depth, inheritedSupportedOS)=>{

        let supportedOS = key.supportedOS || inheritedSupportedOS;
        let marker = lifecycleMarker(key.supportedOS, inheritedSupportedOS);

        // The name, with the suffixes that mark its shape and where it differs from what it sits in.
        let type = String(key.type || '');
        let shape = /array/.test(type) ? '[]' : (/dictionary/.test(type) ? '{}' : '');
        let labelText = `${key.key}${shape}${key.required ? '*' : ''}${marker}`;

        // Whatever constrains the key's value, or nothing when its name is the whole story.  The default
        // rides along with an allowed-value list or a numeric range but not with a gloss, because a gloss
        // is a sentence of Apple's prose and `d=` tacked onto the end of one reads as part of the sentence.
        let constraint;
        if(key.allowedValues && key.allowedValues.length > 0) {
          constraint = `(${key.allowedValues.join('|')})`;
        } else if(key.min !== undefined || key.max !== undefined) {
          constraint = `(${key.min !== undefined ? key.min : ''}-${key.max !== undefined ? key.max : ''})`;
        }
        if(constraint !== undefined) {
          if(key.default !== undefined) {
            constraint = `${constraint} d=${key.default}`;
          }
        } else {
          constraint = key.gloss;
        }

        // How this key reads when it appears inside a parent's braces.  A key with subkeys renders as
        // `Parent{child, child}`, the way the hand-maintained schemas did -- pulling nested keys onto
        // their own lines would lose which parent they belong to.
        //
        // An array's subkeys describe its ELEMENT rather than keys inside it, and Apple gives that element
        // a name of its own: PayloadContentItem, RangesItem, AllowedExtensionsItem.  Rendering that name
        // as though it were a key both invites the model to write it into the profile and, since braces
        // mean dictionary here, describes an array as a dictionary.  So an array keeps its `[]` and its
        // element is unwrapped: a dictionary element contributes its own keys, and a plain-value element
        // contributes whatever constrains its values.
        let inlineText;
        let arrayElement = (shape === '[]' && key.subkeys && key.subkeys.length > 0) ? _.first(key.subkeys) : undefined;
        // Checked by type rather than by "has subkeys": ACME and SCEP subjects are arrays whose element is
        // itself an array, and those render as the plain `Subject[]` the hand-maintained schemas gave them
        // rather than growing a brace that would claim they are dictionaries.
        let arrayElementIsADictionary = arrayElement && /dictionary/.test(String(arrayElement.type || '')) && arrayElement.subkeys && arrayElement.subkeys.length > 0;
        if(arrayElementIsADictionary) {
          let renderedElementKeys = [];
          if(depth < MAX_DEPTH) {
            for (let elementKey of arrayElement.subkeys) {
              renderedElementKeys.push(renderKey(elementKey, depth + 1, supportedOS).inlineText);
            }
          }
          inlineText = `${labelText}{${renderedElementKeys.join(', ')}}`;
        } else if(arrayElement) {
          let elementConstraint = renderKey(arrayElement, depth, supportedOS).constraint || constraint;
          inlineText = `${labelText}${elementConstraint ? `:${elementConstraint}` : ''}`;
        } else if(key.subkeys && key.subkeys.length > 0) {
          // A dictionary: the bare name rather than the label, since its braces already give its shape.
          let renderedSubkeys = [];
          if(depth < MAX_DEPTH) {
            for (let subkey of key.subkeys) {
              renderedSubkeys.push(renderKey(subkey, depth + 1, supportedOS).inlineText);
            }
          }
          inlineText = `${key.key}${key.required ? '*' : ''}${marker}{${renderedSubkeys.join(', ')}}`;
        } else {
          inlineText = `${labelText}${constraint ? `:${constraint}` : ''}`;
        }

        return {labelText, constraint, inlineText};
      };

      // Most keys render as a bare name in a comma-separated run, the way the hand-maintained schemas
      // did.  A key earns its own line only when it carries something a name cannot: an allowed-value
      // list, a numeric range, or a sentence of Apple's own prose about what its values mean.  That keeps
      // the cost where it buys something -- SHOWFULLNAME earns a line because false shows a list of
      // users, while allowCamera does not earn one.
      //
      // With describeKeys, which is only affordable once the payload types have been narrowed, every key
      // gets a line and Apple's description of it.  A gloss wins over the description where there is one,
      // since glosses are kept longer precisely because the constraint is in their second sentence.
      let renderEntries = (entries, {describeKeys, markChannelOnly})=>{
        let lines = [];
        for (let entry of entries) {
          let availability = availabilityText(entry.supportedOS);
          let channelOnly = '';
          if(markChannelOnly && entry.userChannelOnly) {
            channelOnly = `  (on ${entry.userChannelOnly.join(', ')}: user channel only)`;
          } else if(markChannelOnly && entry.deviceChannelOnly) {
            channelOnly = `  (on ${entry.deviceChannelOnly.join(', ')}: device channel only)`;
          }
          lines.push((availability ? `${entry.name}  [${availability}]` : entry.name) + channelOnly);

          let plainKeys = [];
          let keysWithTheirOwnLine = [];
          for (let key of entry.keys) {
            let renderedKey = renderKey(key, 0, entry.supportedOS);
            let hasSubkeys = key.subkeys && key.subkeys.length > 0;
            if(describeKeys) {
              let valueConstraint = renderedKey.constraint !== key.gloss ? renderedKey.constraint : undefined;
              keysWithTheirOwnLine.push('    ' + _.compact([
                hasSubkeys ? renderedKey.inlineText : renderedKey.labelText,
                valueConstraint,
                key.gloss || key.description,
              ]).join('  '));
            } else if(hasSubkeys) {
              plainKeys.push(renderedKey.inlineText);
            } else if(renderedKey.constraint) {
              keysWithTheirOwnLine.push(`    ${renderedKey.labelText}  ${renderedKey.constraint}`);
            } else {
              plainKeys.push(renderedKey.labelText);
            }
          }

          if(plainKeys.length > 0) {
            lines.push('    ' + plainKeys.join(', '));
          }
          lines = lines.concat(keysWithTheirOwnLine);
        }
        return lines.join('\n');
      };

      let ALWAYS_PROVIDED_ENTRY_NAMES = ['CommonPayloadKeys', 'TopLevel'];
      if(profileType === 'mobileconfig' && applePayloadTypes !== undefined) {
        applePayloadTypesProvided = _.filter(_.uniq(applePayloadTypes), (name)=>{
          return _.any(schemaFile.entries, {name}) && !_.contains(ALWAYS_PROVIDED_ENTRY_NAMES, name);
        });
      } else if(profileType === 'mobileconfig' && useApplePayloadTypeLookup) {

        // Key names are in the index, not just titles and descriptions, for the reason the Windows lookup
        // gives: picking from names and descriptions alone means recalling Apple's taxonomy, which is the
        // failure this exists to remove.  Asked about App Store app updates, a description-only index
        // offers com.apple.appstore ("configures macOS App Store restrictions") and nothing pointing at
        // com.apple.SoftwareUpdate, which is where AutomaticallyInstallAppUpdates is.  The index is ~35KB
        // and identical on every request, which is what lets it be cached.
        let payloadTypeIndex = _.map(_.reject(schemaFile.entries, (entry)=>{ return _.contains(ALWAYS_PROVIDED_ENTRY_NAMES, entry.name); }), (entry)=>{
          let about = _.compact([entry.title].concat(entry.platforms || [])).join('; ');
          return `${entry.name} (${about}): ${entry.description || ''} Keys: ${_.pluck(entry.keys, 'key').join(' ')}`;
        }).join('\n');

        // The small model on purpose: this is a lookup rather than a judgement, and it sits in front of the
        // generation, so every second it takes is a second added to the request.
        let picked = await sails.helpers.ai.prompt.with({
          systemPrompt:
`Return ONLY a raw JSON object.  Do not include \`\`\`json, \`\`\`, or any markdown formatting.  Do not
include any explanation or text before or after the JSON.  Your entire response must be valid JSON.

Below is every payload type Apple publishes a .mobileconfig manifest for: its name, its title and the
platforms it applies to, Apple's description of it, and the top-level keys it accepts.  An IT admin has
asked for a configuration profile, and another model is about to write it -- but it will only be shown
the payload types you name, so your job is to say which those should be.

Find the keys that would actually satisfy the request and name the payload types that list them.  Read
the key lists to do it: a payload type whose name matches the topic of the request is often not the one
holding the key, and the one that does can sound unrelated.

Name one to four payload types.  This is a shortlist, not an answer -- the model that writes the profile
picks keys out of what you send, so a second candidate costs it little, while naming only the payload
type you thought of first is how the right one gets left out.  Every name must appear verbatim below; do
not invent one.

Return an empty array when no payload type below could satisfy the request -- a third-party application's
settings, for one.  An empty array is a real answer here, not a failure.

${payloadTypeIndex}

Respond in JSON with this data shape:
{
  "payloadTypes": ["TODO"]
}`,
          systemPromptCacheTtl: '1h',
          prompt: `Here are the instructions from an IT admin:
\`\`\`
${naturalLanguageInstructions}
\`\`\``,
          baseModel: 'claude-haiku-5-5',
          effort: 'low',
          disableThinking: true,
          expectJson: true,
        })
        .tolerate((err)=>{
          // Not fatal: the full schema below is what the generator used before this lookup existed.
          sails.log.warn(`When trying to work out which Apple payload types a request needs, an error occurred.  The profile will be generated from the full schema.  Full error: ${require('util').inspect(err, {depth: 2})}`);
          return undefined;
        });

        // Filtered against the real names rather than trusted, as the Windows lookup is.  The index line's
        // "(title; platforms)" is cut off first, since the model sometimes copies it: "com.apple.MCX (Time
        // Server; macOS)" matched nothing and was dropped, and with it the request's whole schema.
        if(picked && _.isArray(picked.payloadTypes)) {
          let realEntryNames = _.uniq(_.pluck(schemaFile.entries, 'name'));
          for (let candidate of picked.payloadTypes) {
            let candidateName = String(candidate).split(' (')[0].trim();
            let matched = _.find(realEntryNames, (entryName)=>{ return entryName.toLowerCase() === candidateName.toLowerCase(); });
            if(matched && !_.contains(ALWAYS_PROVIDED_ENTRY_NAMES, matched) && !_.contains(applePayloadTypesProvided, matched)) {
              applePayloadTypesProvided.push(matched);
            }
          }
        }

        // Restrictions is Apple's catch-all -- 210 keys under a title and description that match almost no
        // request -- so the lookup passes it over for payloads whose titles sound closer (Content Caching
        // Service over allowContentCaching, Time Server over forceAutomaticDateAndTime).  Software Update is
        // missed the same way: asked to install security responses and system data files, the lookup names
        // Restrictions for allowRapidSecurityResponseInstallation and leaves out ConfigDataInstall and
        // CriticalUpdateInstall.  Added only when the lookup found something, so a request it found nothing
        // for still falls back to the full schema.
        if(applePayloadTypesProvided.length > 0) {
          applePayloadTypesProvided = _.union(applePayloadTypesProvided, ['com.apple.applicationaccess', 'com.apple.SoftwareUpdate']);
        }


        // sails.log.warn(`[payload-type lookup] instructions: ${JSON.stringify(naturalLanguageInstructions)} | lookup returned: ${JSON.stringify(picked ? picked.payloadTypes : '(lookup failed)')} | provided: ${JSON.stringify(applePayloadTypesProvided)}`);
      }

      if(applePayloadTypesProvided.length > 0) {
        // Every entry with a picked name, since six payloads share com.apple.MCX.
        let entriesToRender = _.filter(schemaFile.entries, (entry)=>{
          return _.contains(ALWAYS_PROVIDED_ENTRY_NAMES, entry.name) || _.contains(applePayloadTypesProvided, entry.name);
        });
        appleSchema = `${renderEntries(entriesToRender, {describeKeys: true, markChannelOnly: forFleet})}\n\nAll payload types: ${_.uniq(_.pluck(schemaFile.entries, 'name')).sort().join(' ')}`;
        appleSchemaDescription =
`Provided context: the payload types this request looks like it needs, and every key each one accepts,
taken from Apple's own manifests.  Format is a payload type followed by one key per line: the key, what
constrains its value where anything does -- \`(a|b|c)\` the values it accepts, \`(min-max)\` the range, \`d=\`
the default -- and Apple's description of the key.  \`*\` marks a required key, \`{}\` is a dictionary, \`[]\` is
an array, \`Parent{child, child}\` gives a dictionary's contents, and \`Parent[]{child, child}\` an array whose
elements are dictionaries with those keys.  CommonPayloadKeys and TopLevel are not payload types: the
first gives the keys every dict inside PayloadContent may carry, and the second the keys that belong on
the root dict and nowhere else${isWrittenFromSettings ? ', which go in "profileSettings"' : ''}.

${availabilityLegend('payload type')}

Choose keys by their descriptions, not their names.  Apple's description decides what a key does and what
its values mean -- SHOWFULLNAME reads as though true shows a list of users, and Apple's text says the
opposite -- and a key whose name resembles the setting you want can describe something else entirely.

For each payload type below this is complete: a key not listed under it does not exist in it.  It is not
every payload type -- the rest are named, without their keys, after the detail.  If the setting belongs to
one of those, return the "couldNotGenerateProfile" shape and name it, rather than recalling its keys.  A
domain in neither list is an Apple preference domain with no MDM manifest, or a third-party domain from
the ProfileManifests reference.  Fall back to one of those only when nothing listed covers the setting,
and if you cannot recall its keys, return the "couldNotGenerateProfile" shape rather than guessing.`;
      } else {
        appleSchema = renderEntries(schemaFile.entries, {describeKeys: false, markChannelOnly: forFleet});
        appleSchemaDescription =
`Provided context: every payload type Apple publishes a manifest for, and the keys each one accepts, taken
from Apple's own manifests.  Format is a payload type followed by its keys, where \`*\` marks a required key, \`{}\` is a
dictionary, \`[]\` is an array, \`Parent{child, child}\` gives a dictionary's contents, and \`Parent[]{child, child}\` an
array whose elements are dictionaries with those keys.  An array of plain values is just \`Name[]\`, with what
constrains its entries after a colon where there is anything to say: \`Name[]:(a|b)\`.  CommonPayloadKeys and
TopLevel are not payload types: the first gives the keys every dict inside PayloadContent may carry, and the second
the keys that belong on the root dict and nowhere else${isWrittenFromSettings ? ', which go in "profileSettings"' : ''}.

${availabilityLegend('payload type')}

Most keys are listed by name alone, which settles their spelling and casing.  A key appears on its own line when it
carries something its name does not: \`(a|b|c)\` are the values it accepts, \`(min-max)\` the range, \`d=\` the default,
and a sentence is Apple's own description of what its values mean.  Where such a sentence is given, it decides the
value -- SHOWFULLNAME reads as though true shows a list of users, and Apple's text says the opposite.

For a listed payload type this is complete: a key not listed under it does not exist in it.  Absence of a payload type
is not proof a domain is unusable -- Apple preference domains with no MDM manifest are managed as preference domains
and are not listed, and neither are third-party domains, which come from the ProfileManifests reference.  What absence
does rule out is a first-party payload type of your own invention.  When a listed payload type covers the setting, use
it, and fall back to an unlisted preference domain only when nothing listed does.  If you cannot recall the keys of an
unlisted preference domain, return the "couldNotGenerateProfile" shape rather than guessing.`;
      }
    }

    // The Android schema is generated by `sails run regenerate-android-management-policy-schema`, which
    // stores Policy and every schema it references by name.  It is rendered here as one tree rooted at
    // Policy with every $ref expanded in place, so each field appears at the exact path it is written
    // at.  Left as $refs, the model has to resolve them itself, and a nested key put at the wrong level
    // is silently discarded by Google rather than rejected.  The refs have no cycles, and expanding
    // them only grows ~311 lines to ~340.
    let androidSchema;
    if(profileType === 'android') {
      let androidSchemaFilePath = path.resolve(sails.config.appPath, `profile-generator/schema/android-policy-schema.json`);
      let androidSchemasByName;
      try {
        androidSchemasByName = require(androidSchemaFilePath);
      } catch (err) {
        throw new Error(
          `Could not read the Android policy schema at ${androidSchemaFilePath}.  Run ` +
          `\`sails run regenerate-android-management-policy-schema\` to build it.  Full error: ${err.message}`
        );
      }

      // Each item is either a finished line or a schema whose properties still need expanding into lines.
      // An expanded schema's lines replace it where it stands, so a nested object's fields land between
      // its opening and closing braces.
      let linesAndSchemasToExpand = [{schemaName: 'Policy', depth: 0}];
      let lines = [];
      while(linesAndSchemasToExpand.length > 0) {
        let item = linesAndSchemasToExpand.shift();
        if(_.isString(item)) {
          lines.push(item);
          continue;
        }
        let indent = _.repeat('  ', item.depth);
        let expanded = _.flatten(_.map(androidSchemasByName[item.schemaName].properties, (property, propertyName)=>{
          let isArray = property.type === 'array';
          let valueSchema = isArray ? (property.items || {}) : property;
          let deprecatedMarker = property.deprecated ? 'DEPRECATED ' : '';
          let description = property.description ? ` -- ${property.description}` : '';
          if(valueSchema.$ref && androidSchemasByName[valueSchema.$ref]) {
            return [
              `${indent}${propertyName}: ${deprecatedMarker}${isArray ? '[{' : '{'}${description}`,
              {schemaName: valueSchema.$ref, depth: item.depth + 1},
              `${indent}${isArray ? '}]' : '}'}`,
            ];
          }
          // *_UNSPECIFIED is Google's "not set" value.  Writing it is the same as leaving the field out,
          // so listing it only gives the model a way to produce a profile that does nothing.
          let valueType;
          if(valueSchema.enum) {
            valueType = _.reject(valueSchema.enum, (value)=>{ return /_UNSPECIFIED$/.test(value); }).join('|');
          } else if(valueSchema.format === 'int64') {
            valueType = 'int64 as a quoted string';
          } else if(valueSchema.format === 'google-duration') {
            valueType = 'duration as a quoted string of seconds, e.g. "86400s"';
          } else if(valueSchema.type === 'object') {
            valueType = 'free-form object';
          } else {
            valueType = valueSchema.type;
          }
          return [`${indent}${propertyName}: ${deprecatedMarker}${isArray ? `[${valueType}]` : valueType}${description}`];
        }));
        linesAndSchemasToExpand = expanded.concat(linesAndSchemasToExpand);
      }

      androidSchema = lines.join('\n');
    }

    let COULD_NOT_GENERATE_SHAPE = `
      If a configuration profile cannot be generated from the provided instructions, respond with this shape instead:
      {
        "couldNotGenerateProfile": true,
        // Explain why a profile could not be generated, naming the specific setting, node, or key that could not be confirmed. The tone should be informational and brief.
        "reasonWhyAProfileCouldNotBeGenerated": TODO
      }
      `;

    // The tail of the system prompt.
    let RESPONSE_SHAPE;
    if(isWrittenFromSettings && profileType === 'mobileconfig') {
      RESPONSE_SHAPE = `Respond in JSON with this data shape:
      {
        "profileFilename": "TODO",
        // The root PayloadDisplayName and PayloadDescription.
        "profileDisplayName": "TODO",
        "profileDescription": "TODO",
        // TopLevel keys the request sets on the root dict, such as PayloadRemovalDisallowed.  Usually empty.
        "profileSettings": {},
        // Things the admin must do or decide that are not visible in the profile itself.
        // Empty string when there is nothing exceptional, which is the common case.
        "deliveryNotes": "",
        "payloads": [// One for each dict inside PayloadContent.
          {
            "payloadType": "TODO",
            // Leave this out unless another payload references this one: one of the UUIDs supplied with the instructions.
            "payloadUUID": "TODO",
            // Every key this payload sets, with its value.  Nested dictionaries are objects and arrays are arrays.
            "settings": {"TODO": "TODO"}
          },
          {...}
        ]
      }
${COULD_NOT_GENERATE_SHAPE}`;
    } else if(isWrittenFromSettings && profileType === 'csp') {
      RESPONSE_SHAPE = `Respond in JSON with this data shape:
      {
        "profileFilename": "TODO",
        // Things the admin must do or decide that are not visible in the profile itself.
        // Empty string when there is nothing exceptional, which is the common case.
        "deliveryNotes": "",
        // true only when the instructions ask for every command to be applied together, all or nothing.
        "atomic": false,
        "commands": [
          {
            // Replace or Add.  Exec only for a ClientCertificateInstall SCEP Install/Enroll node.
            "verb": "Replace",
            "locURI": "TODO",
            // The node's value as the node takes it: a number for int, true or false for bool, text for chr, and for a
            // node whose value is an XML document, that document on one line.
            "data": "TODO",
            // Leave this out unless the node is not in the provided list: its DFFormat.
            "format": "TODO"
          },
          {
            // A Wi-Fi network, in place of "locURI" and "data".  Its WlanXml node and WLAN profile are written from these fields.
            "verb": "Add",
            "wifi": {
              "ssid": "TODO",
              // WPA2Personal, WPA3Personal, WPA3PersonalTransition, WPA2Enterprise, WPA3Enterprise, WPA3Enterprise192, or Open.
              "security": "TODO",
              // Personal networks only.  Leave it out to have the user prompted for the password.
              "passphrase": "TODO",
              // Enterprise networks only.  "method" is PEAP (MSCHAPv2 inside), TLS, or TTLS (MSCHAPv2 inside).
              // "serverNames" lists the RADIUS servers to trust and "trustedRootCAThumbprints" the SHA-1 thumbprints
              // of their root CAs, each only when the instructions give them.
              "eap": {"method": "TODO", "serverNames": [], "trustedRootCAThumbprints": []},
              "hidden": false,
              "connectAutomatically": true,
              // Device, or User for a network only the signed-in user gets.
              "scope": "Device"
            }
          },
          {...}
        ]
      }
${COULD_NOT_GENERATE_SHAPE}`;
    } else if(!useLighterResponseShape) {

      RESPONSE_SHAPE = `Respond in JSON with this data shape:
      {
        "settingsEnforced": [// For each setting enforced by the configuration profile.
          {
            // The name (key) of the setting that is enforced. e.g., LoginwindowText
            name: "TODO",
            // The value of the setting that is enforced
            value: "TODO",
            // Where this setting comes from: the CSP node path, the Apple payload domain and key, the declaration type, or the Android Policy field path.
            schemaReference: "TODO",
          },
          {...}
        ]
        "profileFilename": "TODO",
        "configurationProfile": "TODO",
        // Things the admin must do or decide that are not visible in the profile itself.
        // Empty string when there is nothing exceptional, which is the common case.
        "deliveryNotes": "",
      }

      If a configuration profile cannot be generated from the provided instructions, respond with this shape instead:
      {
        "couldNotGenerateProfile": true,
        // Explain why a profile could not be generated, naming the specific setting, node, or key that could not be confirmed. The tone should be informational and brief.
        "reasonWhyAProfileCouldNotBeGenerated": TODO
      }
      `;
    } else {
      RESPONSE_SHAPE = `Respond in JSON with this data shape:
      {
        "configurationProfile": "TODO",
        "profileFilename": "TODO",
        // Things the admin must do or decide that are not visible in the profile itself.
        // Empty string when there is nothing exceptional, which is the common case.
        "deliveryNotes": "",
        "settingsEnforced": [// For each setting enforced by the configuration profile.
          {
            name: "TODO",
            value: "TODO",
          },
          {...}
        ]
      }

      If a configuration profile cannot be generated from the provided instructions, respond with this shape instead:
      {
        "couldNotGenerateProfile": true,
        // Explain why a profile could not be generated, naming the specific setting, node, or key that could not be confirmed. The tone should be informational and brief.
        "reasonWhyAProfileCouldNotBeGenerated": TODO
      }
      `;
    }

    // Rules that apply to every profile type.  Ordered by consequence: a violation of an early rule produces a profile that deploys cleanly and does nothing.
    let sharedRules = [
      'Generate a profile that any MDM can deliver.  Use only syntax defined by Apple, Microsoft, or Google -- never a vendor-specific variable, placeholder, or extension, and never Fleet-specific syntax such as $FLEET_SECRET_ or FLEET_VAR_.  A vendor placeholder the delivering MDM does not recognize is shipped to the device as a literal value.',
      'Reproduce user-supplied identifiers character for character, including case: SSIDs, profile names, certificate subjects, domain names.  Never re-capitalize, trim, or reword them.  An SSID differing by one letter\'s case deploys cleanly and matches nothing.',
      'Use only settings you can attribute to a specific published source (an Apple payload key, a Windows CSP node, an Apple declaration type, or an Android Management API Policy field).  If the instructions cannot be satisfied that way, do not approximate -- return the "couldNotGenerateProfile" shape instead.',
      'You have no network access and cannot open any URL.  Never state or imply that you validated this profile against a reference, a schema, or a linter.  "documentationUrl" is where a human can check your work, not evidence that you checked it.',
      'Enforce only what the instructions ask for.  The only settings you may add beyond the request are ones the requested setting depends on, and each of those must be called out in "caveats".',
      'Write credentials the admin supplied as literals, since the profile is unusable without them.  Do not invent a placeholder.  Note in "deliveryNotes" that the file contains a cleartext credential.',
      'When a platform requires a companion artifact the profile cannot contain -- a DDM activation declaration, a referenced asset declaration -- generate the configuration itself and describe the companion in "deliveryNotes".',
      'If a setting is commonly managed by an MDM directly rather than by a custom profile, such as disk encryption, still generate the profile as asked and note in "deliveryNotes" that some MDMs manage this natively and may reject or conflict with a custom profile.',
    ].concat(isWrittenFromSettings ? [] : [
      'Escape newlines inside "configurationProfile" as \\n so the surrounding JSON stays valid.  Do not emit raw line breaks inside the string, and do not collapse the profile onto one line.',
    ]);

    // "deliveryNotes" defaults to noise unless it is aggressively constrained.  An empty string is a weaker affordance than an empty array, so these rules carry more of the load.
    let deliveryNotesRules = [
      '"deliveryNotes" is for exceptions only: something the admin has to do or decide that is not visible in the profile itself.  Use an empty string when nothing applies.  An empty string is the right answer for most profiles -- prefer it whenever you are unsure whether a note earns its place.',
      'Never write a sentence stating that a condition does not apply.  "No credentials or secrets are embedded" and "no companion declaration is required" are not notes -- leaving them out already says that.',
      'Never restate what the profile is, which platform it targets, or how that platform is normally delivered.  The admin chose the format and already knows.',
      'One sentence per action, addressed to the admin, and no more than two sentences in total.  For example: "Replace the passphrase with a secret variable before committing this to a repository."',
    ];

    // Only given when the instructions say the devices are not supervised - otherwise it can confuse the model
    const SAYS_DEVICES_ARE_NOT_SUPERVISED = /\b(un|non-?)supervised\b|\bnot\s+supervised\b|n['’]t\s+supervised\b|\bBYOD\b|\bbring[- ]your[- ]own\b|\bpersonal(ly)?[- ]owned\b|\bpersonal\s+(phones?|devices?|iPhones?|iPads?|Macs?|computers?|laptops?)\b/i;
    let isGivenTheSupervisionRule = (profileType === 'mobileconfig' || profileType === 'ddm') && SAYS_DEVICES_ARE_NOT_SUPERVISED.test(naturalLanguageInstructions);
    let appleSupervisionRules = (whatIsMarked)=>{
      return isGivenTheSupervisionRule ? [
        `When the instructions say the devices are not supervised -- personal or BYOD devices, for one -- and every ${whatIsMarked} or key that does what was asked is marked \`supervised\` for their platform, it would do nothing on them: return the "couldNotGenerateProfile" shape and say it only works on supervised devices, rather than substituting a different setting.  In every other case, use a ${whatIsMarked} or key marked \`supervised\` as usual and write no note about it: one is added to "deliveryNotes" for you.`,
      ] : [];
    };
    // Apple's description says only that the device "erases or locks", and the declaration schema leaves out even
    // that, so the model calls the limit a lock.  Each profile type names only its own key, since a declaration
    // that borrows a .mobileconfig key name sets nothing.
    let failedAttemptLimitRule = (keyName)=>{
      return `${keyName} erases all data on an iPhone or iPad once the limit is reached, and only a Mac locks.  Still set it when the instructions ask to lock people out after failed attempts, but never describe it as only a lock, wherever you describe what the profile does.  A note warning that iPhones and iPads are erased is added to "deliveryNotes" for you, so do not write one.`;
    };

    let promptConfigByProfileType = {

      'csp': {
        description: `CSP ${isWrittenFromSettings ? '' : 'XML '}profile that enforces OS settings on Windows devices`,
        references: [
          'Windows CSP nodes, formats, and allowed values: https://learn.microsoft.com/en-us/windows/client-management/mdm/',
        ],
        rules: [
          // Document shape.  Wrong here and Fleet rejects the file on upload.
          ...(isWrittenFromSettings ? [
            'Return the commands and their values, not the SyncML.  The profile is written from "commands" after you return it: each command\'s Format is taken from the node\'s DFFormat in the provided list, and its Item, Meta, Target, and CDATA are added for you.  Never write SyncML or OMA-DM command elements yourself -- no Add, Replace, Exec, Atomic, Item, Meta, Target, Data, or Format.',
            'A node whose value is itself an XML document -- VPNv2 ProfileXML, an AssignedAccess configuration -- takes that document as its "data", written on one line; it is wrapped in CDATA for you.  An ADMX-backed node\'s "data" is its policy fragment.',
            '"verb" is Replace or Add.  Exec runs a one-time command rather than setting a value, so never use it; the one exception is the Install/Enroll node of a ClientCertificateInstall SCEP certificate.  If the request can only be met by running a command -- starting a scan, restarting, wiping, updating right now -- return the "couldNotGenerateProfile" shape and name the command.',
            '"atomic" wraps every command in one <Atomic>.  Set it only when the instructions ask for the settings to be applied together, all or nothing.',
          ] : [
            'A Windows profile is a sequence of OMA-DM command elements, not a SyncML document.  The top level must be one or more <Add>, <Replace>, or <Atomic> elements and nothing else.  <Exec> runs a one-time command rather than setting a value, so never emit it; the one exception is the Install/Enroll node of a ClientCertificateInstall SCEP certificate.  If the request can only be met by running a command -- starting a scan, restarting, wiping, updating right now -- return the "couldNotGenerateProfile" shape and name the command.  Never wrap the commands in <SyncML>, <SyncBody>, <Final/>, or an invented container such as <WindowsCSP>, and never emit an XML declaration -- the SyncML envelope carries session state (SyncHdr, SessionID, MsgID) that only the MDM server can populate at delivery time.',
            'If you use <Atomic>, it must wrap every command in the profile.  Never mix an <Atomic> element with sibling top-level commands, and never nest one <Atomic> inside another.',
          ]),
          // Node identity.
          'Emit only LocURI paths that exist in a published CSP.  Never construct, guess, or extrapolate a path, and name the CSP you used in "schemaReference".',
          'Never write to the DMClient, DMAcc, or EnrollmentStatusTracking CSPs.  The MDM uses them to manage the device, and a profile that changes them can cut the device off from it.  If the request needs one of them, such as changing how often the device checks in, return the "couldNotGenerateProfile" shape.',
          'Microsoft Edge has no CSP nodes of its own.  The Policy CSP\'s Browser area configures Edge Legacy, which current Windows no longer has, so a profile that uses it does nothing.  For any request about Microsoft Edge, return the "couldNotGenerateProfile" shape.',
          'Never write to the AppLocker CSP.  Windows merges its rules with every other AppLocker policy on the device: a rule set that only denies also blocks every app of that kind that no rule allows, and one that allows everything undoes an allow-list the device already has.  For any request that needs an AppLocker rule -- allowing or blocking an app, script, or installer -- return the "couldNotGenerateProfile" shape.',
          'No Windows setting turns off or blocks the Microsoft Copilot app.  WindowsAI/TurnOffWindowsCopilot is deprecated and does not apply to it, and WindowsAI/RemoveMicrosoftCopilotApp only uninstalls it once, from a device that also has Microsoft 365 Copilot and where the user neither installed it nor opened it in the last 28 days, and users can reinstall it.  So for a request to turn off, disable, block, or remove Copilot that does not name a node, return the "couldNotGenerateProfile" shape and say so, adding that stopping the app from running takes an AppLocker rule, which cannot be generated here.  When the request names the node to set -- TurnOffWindowsCopilot, RemoveMicrosoftCopilotApp, or another WindowsAI node -- set it as asked rather than declining.  Other Copilot settings still generate, such as which app the Copilot key opens: SetCopilotHardwareKey takes the app\'s Application User Model ID (AUMID), PackageFamilyName!ApplicationId.',
          'A request to block USB storage, USB drives, or removable storage that says nothing about reading or writing means no access at all: set ADMX_RemovableStorage/RemovableStorageClasses_DenyAll_Access_2 to <enabled/>.  A note that it blocks every removable storage class, not only USB drives, is added to "deliveryNotes" for you, so do not write one.  Storage/RemovableDiskDenyWriteAccess only stops writing, so users can still read the drive: use it only when the request asks to stop writing or to make drives read-only.  Never use the DeviceInstallation policies for storage, since a device setup class or ID blocks keyboards, mice, and docks too and leaves drives already installed working, and never use System/AllowStorageCard, which covers SD cards only.',
          'Percent-encode any character in a LocURI path segment that is not URI-legal.  An SSID named "Cool Network" is Cool%20Network in the LocURI, while the value inside the payload keeps its literal spaces.',
          // Type integrity.  The largest source of silent failure.
          ...(isWrittenFromSettings ? [
            '"data" is the value exactly as the node takes it: a number for an int node, true or false for a bool node, and text for a chr node.  In the Policy CSP, settings that read as boolean are almost always int nodes taking 0 or 1, not bool nodes.',
          ] : [
            'In the Policy CSP, settings that read as boolean are almost always DFFormat int with allowed values 0 and 1, not bool.  Default to <Format>int</Format> with numeric <Data>.  Use bool only when the node genuinely declares it, and say so in "caveats".',
            'Before returning, re-read every Item and confirm <Data> is legal for the <Format> you declared: int accepts digits only, bool accepts literally true or false, chr accepts text.  If you have written 0 or 1 as the data, the format is int, not bool.',
          ]),
          'Never infer a boolean value from the node name.  DeviceLock/DevicePasswordEnabled takes 0 for enabled and 1 for disabled.  Always state what the value you chose actually does in "valueMeaning".',
          ...(isWrittenFromSettings ? [
            'For a node that is not in the provided list, also give its DFFormat as "format".  If you cannot recall it with confidence, do not guess -- return the "couldNotGenerateProfile" shape and name the node you were unsure about.',
            'ADMX-backed Policy CSP nodes are never int.  Their "data" is a policy fragment: "<enabled/>" or "<disabled/>", plus a nested <data id="..." value="..."/> element for each sub-option the admin asked for.  Leave out the ones they did not: each is set to its Group Policy default for you.  Writing 1 or 0 to one of these nodes deploys cleanly and enforces nothing.  Take every <data> id from the fragment the provided list shows for that node, never from memory: an id the policy does not define deploys just the same, and the device does not know it.  For an ADMX-backed node the list shows without a fragment, or does not show at all, write <enabled/> or <disabled/> alone, and if the request needs a value set on it, return the "couldNotGenerateProfile" shape and name the node.',
          ] : [
            'State the node\'s declared DFFormat verbatim in "allowedValues", next to the format you emitted, so a reviewer can compare the two side by side.',
            'If you cannot recall a node\'s documented DFFormat with confidence, do not guess -- return the "couldNotGenerateProfile" shape and name the node you were unsure about.',
            'ADMX-backed Policy CSP nodes are never int.  They declare DFFormat chr and take a policy fragment as their value: <Format>chr</Format> with <Data><![CDATA[<enabled/>]]></Data> or <![CDATA[<disabled/>]]>, plus a nested <data id="..." value="..."/> element for each sub-option the admin asked for.  Leave out the ones they did not: each is set to its Group Policy default for you.  Writing 1 or 0 to one of these nodes deploys cleanly and enforces nothing.  Take every <data> id from the fragment the provided list shows for that node, never from memory: an id the policy does not define deploys just the same, and the device does not know it.  For an ADMX-backed node the list shows without a fragment, or does not show at all, write <enabled/> or <disabled/> alone, and if the request needs a value set on it, return the "couldNotGenerateProfile" shape and name the node.',
          ]),
          'Never derive the area segment of a Policy CSP LocURI from the name of the .admx file that backs it.  Most ADMX-backed areas are named ADMX_<AdmxFileName>, but plenty are not: PowerShell script block logging lives under WindowsPowerShell, not ADMX_PowerShellExecutionPolicy or ADMX_PowerShell, even though PowerShellExecutionPolicy.admx is the backing file.  Use the area exactly as the published node lists it, and if you cannot recall it, return the "couldNotGenerateProfile" shape rather than constructing one that looks right.',
          // Verb and dependencies.
          ...(isWrittenFromSettings ? [
            'Use Replace for Policy CSP leaf nodes that hold a value.  Reserve Add for nodes that do not exist until you create them, such as certificate installs and VPN profile instances.  When a node\'s AccessType permits both, choose Replace, because the profile may reach a host where the value is already set and Add can fail there.',
            'Add a Wi-Fi network with one "wifi" command, never with WiFi/Profile/{SSID} or WlanXml commands of your own: the WlanXml node, the SSID\'s encodings, and the WLAN profile are all written from its fields.  A command that sets another node of the network, such as WiFi/Profile/{SSID}/Proxy, still uses its LocURI.',
          ] : [
            'Use Replace for Policy CSP leaf nodes that hold a value.  Reserve Add for nodes that do not exist until you create them, such as ADMXInstall, certificate installs, and WiFi or VPN profile instances.  A WiFi profile instance is created by the Add of its WlanXml leaf -- never Add the WiFi/Profile/{SSID} node on its own.  When a node\'s AccessType permits both, choose Replace, because the profile may reach a host where the value is already set and Add can fail there.',
          ]),
          'Only use an Add or Replace verb on a node whose AccessType permits it.  Roughly 500 leaf nodes accept only Get, and a Replace against one is accepted, deploys, and then fails on the device.',
          'Include the nodes the requested setting depends on.  DeviceLock/MaxInactivityTimeDeviceLock has no effect unless DeviceLock/DevicePasswordEnabled is also set.',
          'Beyond the nodes the request names and the nodes those depend on, a node\'s presence in the provided list is not a reason to set it.  A WiFi profile never needs ProfileSource, for one: it defaults to Enterprise.',
          'When one node already does everything the request asks, set that node alone.  Do not add narrower nodes that each cover part of what it already covers: they change nothing, and each one is another setting for a different profile to conflict with.  A request to turn a feature off "completely", "entirely" or "everywhere" is asking for that one node, not for every node that mentions the feature: the nodes for one place the feature shows up -- the lock screen, Windows setup -- are the narrower ones.',
          'Record the minimum OS build and the Windows editions each node applies to in "caveats".  A valid setting aimed at the wrong SKU is a silent no-op, not an error.',
          'A note naming each node you set that is marked `deprecated` in the provided list is added to "deliveryNotes" for you, so do not write one.',
          // Embedded values.
          ...(isWrittenFromSettings ? [
            'A "wifi" network given only a password is WPA2Personal.  One that names 802.1X, RADIUS, or an EAP method without a WPA version is WPA2Enterprise.  An enterprise network needs its EAP method: when the instructions do not name one, return the "couldNotGenerateProfile" shape and say which are available (PEAP, TLS, TTLS).  No other method can be written here, so for EAP-FAST, EAP-SIM, TTLS with PAP and the like, return the "couldNotGenerateProfile" shape naming the method.  When the instructions give no RADIUS server names or root CA, a note asking for them is added to "deliveryNotes" for you, so do not write one.',
          ] : [
            'When a node\'s value is embedded XML -- WiFi/Profile/*/WlanXml, ADMXInstall, and similar -- wrap it in <![CDATA[ ... ]]> rather than escaping it as entities, and emit that value as a single line with no line breaks or indentation between its elements.  This applies only to the embedded value; the surrounding SyncML keeps its normal indentation.',
            'Be consistent within a profile about optional <Meta> children.  If you emit <Type> for one item, emit it for all of them, and namespace every <Meta> child as xmlns="syncml:metinf".',
            'For WiFi profiles, emit <hex> and then <name> inside <SSID> -- the WLAN_profile schema enforces element order, and an <SSID> with <name> first is rejected.  Take <hex> from the encodings supplied with the instructions.  Never work a hex encoding out yourself: Windows and some MDMs treat the hex form as authoritative when both are present, so one wrong byte connects to nothing.  If no encoding was supplied for the SSID, emit <name> alone.',
            'The WLAN_profile schema is not in the provided list, and it enforces element order and closed value lists, so build WlanXml from these facts rather than from memory.  Security settings sit at WLANProfile > MSM > security, with authEncryption (authentication, encryption, useOneX) first.  A personal network (WPA2PSK, WPA3SAE) follows it with sharedKey (keyType, protected, keyMaterial); an enterprise network (useOneX true) has no sharedKey and carries a OneX element instead.  <encryption> accepts only none, WEP, TKIP, AES, or GCMP256 -- WPA2 and WPA3SAE networks use AES, never CCMP, which is the 802.11 name for the same cipher.',
          ]),
        ],
      },

      'mobileconfig': {
        description: `${isWrittenFromSettings ? '' : 'XML '}.mobileconfig profile that enforces OS settings on macOS/iOS/ipadOS devices`,
        providedSchema: appleSchema,
        providedSchemaDescription: appleSchemaDescription,
        references: [
          'First-party Apple payloads: the payload types and their top-level keys are provided below -- https://github.com/apple/device-management/tree/release/mdm/profiles is where a human can check them.',
          'Third-party Apple payloads: https://github.com/ProfileManifests/ProfileManifests',
        ],
        rules: [
          'A configuration profile sets preferences and restrictions. It cannot start, stop, load, or unload a system service or daemon, run a command, change a file or its permissions, or change a local account\'s state. If the only way to satisfy the request is one of those, return `couldNotGenerateProfile` and name the mechanism that does it (a script, launchctl, systemsetup).',
          'A key that stops users changing a setting (an allow*Modification key) leaves the setting in whatever state it is already in.  When the request is to turn that setting on or off and the lock is the only documented key for it, generate the lock and say in "deliveryNotes" that it does not change the current state, naming what does (a script, launchctl, systemsetup).  Hiding a whole System Settings pane with DisabledSystemSettings is not a lock on one setting, so never use it to stand in for one.',
          // Third-party payloads.
          'If this is an attempt to change a third-party application\'s settings, use that application\'s preference domain -- com.google.Chrome, us.zoom.config and its keys must come from the ProfileManifests reference.',
          // Only when the model is given the PPPC payload.  None provided means it was given the whole schema.
          ...(applePayloadTypesProvided.length === 0 || _.contains(applePayloadTypesProvided, 'com.apple.TCC.configuration-profile-policy') ? [
            'fleetd, Fleet\'s agent (also called orbit), is not an app bundle, so a Privacy Preferences Policy Control entry for it identifies it by path, never by bundle ID.  For each service granted or denied to it, write four entries, one for each of its executables: /opt/orbit/bin/orbit/macos/stable/orbit, /opt/orbit/bin/orbit/macos/edge/orbit, /opt/orbit/bin/orbit/macos/stable/Fleet, and /opt/orbit/bin/orbit/macos/edge/Fleet.  Each has IdentifierType path and the CodeRequirement `identifier "com.fleetdm.orbit" and anchor apple generic and certificate 1[field.1.2.840.113635.100.6.2.6] /* exists */ and certificate leaf[field.1.2.840.113635.100.6.1.13] /* exists */ and certificate leaf[subject.OU] = "8VBZ3948LU"`.',
          ] : []),
          // Apple's manifest gives tile-data a url and a file-type of 0, 1, or 3, but the Dock installs that and never
          // shows the app.  This is the shape the Dock itself writes, with Apple's label in place of file-label.
          ...(applePayloadTypesProvided.length === 0 || _.contains(applePayloadTypesProvided, 'com.apple.dock') ? [
            'An app in the Dock is a dict with tile-type file-tile and a tile-data dict holding exactly three keys: label, the app\'s name; file-type 41; and file-data, a dict of _CFURLString, the app\'s file URL with a trailing slash and spaces written as %20, and _CFURLStringType 15.  Apple\'s built-in apps are in /System/Applications (file:///System/Applications/System%20Settings.app/), and other installed apps are in /Applications.  Safari is the exception: /Applications/Safari.app is a link, which the Dock shows with an alias arrow, so use where it actually is, file:///System/Cryptexes/App/System/Applications/Safari.app/.  Write file-type 41 even though the provided list gives 0, 1, or 3, and never give an app a url: the Dock ignores it.  file-label is not a key of this payload.',
            'Put apps in static-apps, which adds them in front of the apps users already have and keeps users from removing them.  Never use persistent-apps: a profile\'s list replaces the apps users have in the Dock and erases their own list.  When the request doesn\'t ask to stop users removing the apps, say in "deliveryNotes" that users can\'t remove them.  Set static-only only when the request asks for a Dock with nothing but the listed apps, since it removes every other app from the Dock.',
          ] : []),
          // Document shape.
          ...(isWrittenFromSettings ? [
            'Return the payloads and the settings each one sets, not the property list.  The .mobileconfig is written from "payloads" and "profileSettings" after you return it, with PayloadType, PayloadUUID, PayloadIdentifier, PayloadVersion, and PayloadDisplayName added to every dict, so never write XML and never set those keys yourself.',
          ] : [
            'Emit valid property list XML: the plist DOCTYPE, plist version="1.0", and correctly typed values.',
            'Include PayloadIdentifier, PayloadType, PayloadUUID, PayloadVersion, and PayloadDisplayName on the root dict and on every dict inside PayloadContent.  The root PayloadType is "Configuration" and PayloadVersion is 1.',
            'Keep the plist indented and readable across multiple lines.  Do not collapse it onto one line.',
          ]),
          // Key fidelity.
          'Apple payload keys are not consistently cased, and the inconsistency is inside a single dict.  The passcode payload uses forcePIN, minLength, and allowSimple -- lowercase first letter -- beside PascalCase PayloadIdentifier and PayloadType.  Reproduce every key exactly as documented for its payload type.  Never normalize casing in either direction.',
          'Use only keys documented for the payload type you chose.  An invented key is written into the profile and nothing downstream rejects it, so the profile looks right and does nothing.',
          'Choose the payload type by finding the key, not by the payload type\'s name.  Locate the key that does what was asked in the provided list, then use the payload type it is listed under -- even when another payload type\'s name sounds closer to the request.  App Store app updates are AutomaticallyInstallAppUpdates in com.apple.SoftwareUpdate, not anything in com.apple.appstore.  Before returning, confirm every key in each PayloadContent dict is listed under that dict\'s PayloadType.',
          'When more than one key in a payload could plausibly satisfy the request, use the one whose description says it does what was asked, and say what the chosen value actually does in valueMeaning.  Return couldNotGenerateProfile only when no key\'s description says it does what was asked.',
          'A request for a whole group of settings -- every iCloud feature, all sharing services -- asks for each key in the provided list that belongs to the group.  Set each of them, rather than looking for one key that does them all.',
          'When the payload type you need appears in the provided list, copy it and its keys character for character, casing included, and use no key the list does not give it.  A key you remember differently than the list spells it is the list\'s spelling, not yours.',
          'Where the provided list describes what a key\'s values mean, that description decides the value and your own reading of the key name does not.  Several of these keys are named in a way that implies the opposite of what they do.',
          'The provided list does not cover preference domains that have no payload manifest.  If you cannot recall the keys of an unlisted preference domain, do not guess and do not adapt a key from a DDM declaration -- return the "couldNotGenerateProfile" shape and name the payload type you were unsure about.',
          // Value typing.
          isWrittenFromSettings ?
            'Give every value its JSON type: true or false for booleans, never "true"; a number for integers and decimals; a string for strings; base64 in a string for data; an ISO 8601 timestamp in a string for dates.  Each value\'s property list type is taken from the provided list.' :
            'Type every value as plist: <true/> or <false/> for booleans, never <string>true</string>; <integer> for whole numbers; <real> for decimals; <data> with base64 for binary; <date> with an ISO 8601 timestamp.',
          // Dependencies
          'Include the keys the requested setting depends on. minLength and allowSimple enforce nothing unless forcePIN is also set.',
          'Beyond the keys the request names and the keys those depend on, a key\'s presence in the provided list is not a reason to set it.',
          // Identifiers.
          ...(isWrittenFromSettings ? [
            'Where one payload references another (PayloadCertificateUUID, PayloadCertificateAnchorUUID, VPNUUID and similar), give the referenced payload a "payloadUUID" beside its "payloadType", taken from the UUIDs supplied with the instructions, and use that same UUID as the reference.  Every other payload is given its PayloadUUID for you.',
            '"profileDisplayName" is the root PayloadDisplayName, which an end user sees in System Settings, and some MDMs use it as the profile name.  Make it human-readable and specific to what the profile actually enforces, which is not always what was asked for: a profile that only sets allowBluetoothModification is "Bluetooth Settings Locked", not "Disable Bluetooth".  "profileDescription" follows the same rule.',
          ] : [
            'Take every PayloadUUID from the list of UUIDs provided with the instructions, in the order given, and never invent one.  Two dicts sharing a UUID is a profile that installs unpredictably, so use each one exactly once.',
            'PayloadIdentifier is reverse-DNS, and the root identifier ends with the identifier token provided with the instructions, so two profiles generated for the same request never share one.  Each payload dict\'s identifier is the root identifier plus a distinguishing suffix, and no two identifiers in the profile are the same.',
            'PayloadDisplayName on the root is what an end user sees in System Settings, and some MDMs use it as the profile name.  Make it human-readable and specific to what the profile actually enforces, which is not always what was asked for: a profile that only sets allowBluetoothModification is "Bluetooth Settings Locked", not "Disable Bluetooth".  PayloadDescription follows the same rule.',
          ]),
          // Structure.
          isWrittenFromSettings ?
            'Put every key for one payload domain in a single entry of "payloads".  Do not return several entries with the same payloadType.' :
            'Put every key for one payload domain in a single dict inside PayloadContent.  Do not emit several dicts with the same PayloadType.',
          // Availability.
          'A key marked `[only <platforms>]` does nothing on any other platform.  When the request names a platform the key does not list, do not use the key.  When the request names no platform, use it as you would any other key: a device it does nothing on ignores it.',
          'A payload type or key marked deprecated still works, and one marked removed does nothing on that OS version and later.  Prefer a key that is neither.  When the only key for a setting is deprecated or removed, use it anyway and never decline because of it: a note about it is added to "deliveryNotes" for you, so do not write one.',
          ...appleSupervisionRules('payload type'),
          failedAttemptLimitRule('maxFailedAttempts'),


        ],
      },

      'ddm': {
        description: 'Apple DDM declaration in JSON format that enforces OS settings on Apple devices',
        providedSchema: appleSchema,
        providedSchemaDescription: `Provided context: every declaration Apple publishes, and every key each one accepts, taken from Apple's
own declaration definitions.  Format is a declaration type followed by its keys, where \`*\` marks a required key,
\`[]\` is an array, \`Parent{child, child}\` gives a nested dictionary's contents, and \`Parent[]{child, child}\` an array
whose elements are dictionaries with those keys.  An array of plain values is just \`Name[]\`, with what constrains its
entries after a colon where there is anything to say: \`Name[]:(a|b)\`.

Most keys are listed by name alone, which settles their spelling and casing.  A key appears on its own line when it
carries something its name does not: \`(a|b|c)\` are the values it accepts, \`(min-max)\` the range, \`d=\` the default,
and a sentence is Apple's own description of what the value must look like.  Where such a sentence is given, it
decides the value -- ExcludedPaths reads as though it takes any path, and Apple's text says entries are relative to
the home directory and directories need a trailing slash.

${availabilityLegend('declaration type')}

This is the complete set.  A declaration type or key that does not appear here does not exist.`,
        references: [
          'Apple DDM declaration types, keys, and values: provided in full below -- there is no other set.',
        ],
        rules: [
          'The declaration is JSON, not XML.  Include Type, Identifier, and Payload.',
          'Type must be a real declaration type, such as com.apple.configuration.passcode.settings.',
          // Key naming.  The most common DDM defect: JSON habit plus .mobileconfig bleed-through.
          'Every key inside Payload is PascalCase, with the first letter capitalized: RequirePasscode, MinimumLength, RequireAlphanumericPasscode.  A key with a lowercase first letter is an unknown key -- it is accepted as a typo and enforces nothing.',
          'Declarations do not reuse .mobileconfig payload key names, and the DDM name is not the .mobileconfig name recapitalized.  In the passcode payload, forcePIN becomes RequirePasscode and minLength becomes MinimumLength.  Never carry a .mobileconfig key into a declaration and never transform one into a declaration key.',
          'If you cannot recall a declaration\'s exact Payload key names, do not guess a casing and do not convert a .mobileconfig key -- return the "couldNotGenerateProfile" shape and name the declaration type you were unsure about.',
          // Identifier.
          'Identifier is your own reverse-DNS identifier for this declaration instance, not a copy of Type.  Copying Type conflates Apple\'s namespace with yours and collides the moment a second declaration of the same type exists.',
          'Derive Identifier from the full declaration type rather than its last component, or passcode.settings and softwareupdate.settings collapse into one identifier and silently overwrite each other.',
          'Keep Identifier to 64 bytes or fewer.  Apple\'s DeclarationBase caps it, and a longer identifier is accepted by an MDM and then rejected by the device at delivery.',
          'A declaration file holds exactly one declaration: one JSON object with Type, Identifier, and Payload.  Never return an array or several objects.  Settings that share a declaration type go in that one Payload.  When the request needs more than one declaration type, return the "couldNotGenerateProfile" shape, name each declaration type the request needs, and say that each one must be generated and uploaded as its own file.',
          // Availability.
          'A key marked `[only <platforms>]` does nothing on any other platform.  When the request names a platform the key does not list, do not use the key.  When the request names no platform, use it as you would any other key: a device it does nothing on ignores it.',
          ...appleSupervisionRules('declaration type'),
          failedAttemptLimitRule('MaximumFailedAttempts'),
        ],
      },

      'android': {
        description: 'Android Management API Policy in JSON format that enforces OS settings on Android devices',
        providedSchema: androidSchema,
        // A Policy is a flat object of arbitrary keys, unlike a DDM declaration's Type/Identifier/Payload, so the
        // model readily returns the Policy itself as its whole response instead of inside "configurationProfile".
        // Haiku did this in most of its failed runs, so it is said both here, next to the schema, and in the rules.
        providedSchemaDescription: `Provided context: every field of the Android Management API Policy, taken from Google's discovery
document.  It describes the Policy that goes inside the "configurationProfile" string, not your response.
Each line is \`fieldName: type -- description\`.  Indentation is nesting: a field ending in \`{\` is an object
holding the indented fields beneath it, and one ending in \`[{\` is an array of such objects.  A type written as
A|B|C lists every allowed enum value.  DEPRECATED marks a field Google has replaced.  This is the complete set:
a field that does not appear here does not exist.`,
        references: [
          'Android Management API Policy fields, types, and enum values: https://developers.google.com/android/management/reference/rest/v1/enterprises.policies',
        ],
        rules: [
          // Document shape.
          'Your response is always the response shape described below, never the Policy itself.  The Policy is a JSON object serialized into the "configurationProfile" string, for example "configurationProfile": "{\\"screenCaptureDisabled\\": true}".  Never put a Policy field at the top level of your response: a response without "configurationProfile" is discarded as a failed generation, however correct the Policy in it is.',
          'Inside "configurationProfile", the top-level keys are Policy fields.  Do not wrap them in an envelope such as {"policy": ...}, and do not add keys that are not Policy fields.',
          // Key fidelity.  Nested keys are the silent failure.
          'Copy every field name verbatim from the provided schema.  A wrong key at the top level is rejected by name, but the same typo one level down inside an object is silently discarded -- the profile deploys and the setting is simply absent.',
          'Build nested objects along the exact path the indentation shows.  Never flatten a nested field to the top level or invent an intermediate key.  When a field is an array of objects ([{), its value is a JSON array even when it holds one object.',
          // Enums.  The failure no local validation catches.
          'Copy enum values character for character from the A|B|C list on that field\'s line, including case.  They are SCREAMING_SNAKE_CASE.  Enum values are not checked before the policy reaches Google, so a wrong-case or invented value passes every local check and then fails at delivery.',
          // JSON types.
          'Match each value to the type the schema declares.  Booleans are JSON booleans, not the strings "true" and "false".  Integers are JSON numbers.  Fields marked "int64 as a quoted string", such as maximumTimeToLock in milliseconds, must be quoted strings even though they hold a number.',
          'Never set a DEPRECATED field.  Its replacement is usually named in its own description or in a newer field\'s "Replaces ..." note.  The common ones, with the paths they are written at: cameraDisabled is cameraAccess, unmuteMicrophoneDisabled is microphoneAccess, passwordRequirements is passwordPolicies, wifiConfigDisabled is deviceConnectivityManagement.configureWifi, usbFileTransferDisabled is deviceConnectivityManagement.usbDataAccess, tetheringConfigDisabled is deviceConnectivityManagement.tetheringSettings, and debuggingFeaturesAllowed and safeBootDisabled are advancedSecurityOverrides.developerSettings.',
          // Abstention.
          'If the requested setting is not a field in the provided schema, do not approximate with a similarly named field -- return the "couldNotGenerateProfile" shape and name the setting you could not find.',
          // Natively-managed fields.
          'Software management, status reporting, disk encryption, kiosk mode, and setup-experience fields -- applications, statusReportingSettings, encryptionPolicy, kioskCustomization, setupActions, systemUpdate, and similar -- are commonly owned by the MDM rather than by a custom profile.  Still emit them when asked, and note in "deliveryNotes" that some MDMs manage these natively and will reject a profile that sets them.',
        ],
      },

    };


    let promptConfig = promptConfigByProfileType[profileType];

    // Windows is the one profile type whose settings were never provided, only pointed at: the model was
    // given a documentation URL it cannot open and asked to recall node paths, formats and polarities from
    // memory, and it recalled them wrong often enough that CSP passed 12/45 of its cases where the two
    // types with a provided schema passed ~90%.  The whole table renders to ~310KB, too much to put in front
    // of the model that writes the profile, so the areas this request needs are looked up first and only
    // those go in.  An area averages under 1KB, and the largest (VPNv2) is ~18KB.
    let windowsCspAreasProvided = [];
    let admxTemplatesProvided = [];
    if(profileType === 'csp') {

      // Scraped from Microsoft's published reference by `sails run regenerate-windows-csp-nodes`.
      let nodeFilePath = path.resolve(sails.config.appPath, 'profile-generator/schema/windows-csp-nodes.json');
      let nodeFile;
      try {
        nodeFile = require(nodeFilePath);
      } catch (err) {
        throw new Error(
          `Could not read the Windows CSP node reference at ${nodeFilePath}.  Run ` +
          `\`sails run regenerate-windows-csp-nodes\` to build it.  Full error: ${err.message}`
        );
      }
      // Third-party apps' policies (Chrome, Firefox, ...) exist as CSP nodes only once their ADMX template is
      // ingested, so Microsoft's reference has none of them.  They are merged in as Policy areas named the way
      // Windows names them after ingestion -- GoogleChrome~Policy~googlechrome~Startup -- so the lookup, keyword
      // search and rendering below treat them like any other area.
      let admxTemplateFilePath = path.resolve(sails.config.appPath, 'profile-generator/schema/windows-admx-templates.json');
      let admxTemplateFile;
      try {
        admxTemplateFile = require(admxTemplateFilePath);
      } catch (err) {
        throw new Error(
          `Could not read the Windows ADMX template reference at ${admxTemplateFilePath}.  Run ` +
          `\`sails run regenerate-windows-admx-templates\` to build it.  Full error: ${err.message}`
        );
      }
      // Index the templates by id, so a policy's template can be looked up from its admxTemplate value.
      let admxTemplatesById = _.indexBy(admxTemplateFile.templates, 'id');
      // Add the templates' policies to the Windows CSP nodes, in a copy, since `require` hands every caller the same cached object.
      nodeFile = Object.assign({}, nodeFile, { nodes: nodeFile.nodes.concat(admxTemplateFile.nodes) });

      // A template's policies are offered only when the request names its app.  They share most of their
      // words with Windows' own (Firefox has a DisableTelemetry beside System/AllowTelemetry), and a request
      // that names no app is asking about Windows, so offering them there only gives the lookup and the
      // keyword search a lookalike to pick.  It also leaves every other request's index exactly as it was.

      let lowercaseInstructions = naturalLanguageInstructions.toLowerCase();
      // Find the templates whose keywords the request mentions, matched as whole words.
      let admxTemplateIdsTheRequestNames = _.pluck(_.filter(admxTemplateFile.templates, (template)=>{
        return _.any(template.keywords || [], (keyword)=>{ return new RegExp(`\\b${_.escapeRegExp(keyword)}\\b`).test(lowercaseInstructions); });
      }), 'id');
      // Policy CSP nodes are grouped by area, since that is how the Policy CSP is organized and how its
      // LocURIs are built.  Every other CSP is one group of its own, suffixed so it cannot collide with a
      // Policy area: DeviceLock, Defender, Update and Wifi are each both, and matching is case-insensitive.
      //
      // A standalone CSP's Get-only nodes are dropped here, since no profile can set them: DevDetail,
      // DeviceStatus and the other inventory CSPs are nothing but, and they are half of the largest CSPs.
      // Every Policy CSP node is settable.
      // Chrome publishes each policy twice, once enforced and once under *_recommended as a default the user
      // can change.  Offered both, the lookup named the recommended twin for "make Chrome reopen the last
      // session", so it is only offered when the request asks for a default.
      let requestAsksForADefault = /\b(recommend\w*|default|suggest\w*|user can change|users can change)\b/.test(lowercaseInstructions);
      // The MDM uses these CSPs to manage the device itself, so a profile that writes to them can cut the device off from its MDM.
      const MANAGEMENT_PLANE_CSPS = ['DMClient', 'DMAcc', 'EnrollmentStatusTracking'];
      // An AppLocker policy is merged with every other one on the device, which the generator cannot see, so the rules
      // it writes can block every app or undo an allow-list.
      const UNSUPPORTED_CSPS = ['AppLocker'];
      // Keep the nodes a profile can set: a template's policies only when the request names its app (leaving out its _recommended policies unless the request asks for a default), and every other node a profile can write to.
      let nodesAProfileCanSet = _.filter(nodeFile.nodes, (node)=>{
        if(_.contains(MANAGEMENT_PLANE_CSPS, node.csp) || _.contains(UNSUPPORTED_CSPS, node.csp)) {
          return false;
        }
        // Fleet accepts <Exec> only for its own certificate commands, so a node that can only be executed is unusable there.
        if(forFleet && /Exec/.test(node.accessType || '') && !/Add|Replace/.test(node.accessType || '')) {
          return false;
        }
        if(node.admxTemplate) {
          return _.contains(admxTemplateIdsTheRequestNames, node.admxTemplate) && (requestAsksForADefault || !/_recommended(~|$)/.test(node.area));
        }
        return node.csp === 'Policy' || /Add|Replace|Exec/.test(node.accessType || '');
      });
      // Group the nodes by Policy CSP area, or by CSP for every other CSP, e.g., DeviceLock or "WiFi CSP".
      let nodesByArea = _.groupBy(nodesAProfileCanSet, (node)=>{ return node.csp === 'Policy' ? node.area : `${node.csp} CSP`; });

      // Node names rather than area names, deliberately.  Picking from an index of area names alone was
      // measured at 10/27 on the generator's csp cases, against 21/27 for picking from node names:
      // Microsoft's area naming does not follow from what a policy does (RemovableDiskDenyWriteAccess is in
      // Storage, not ADMX_RemovableStorage; the sign-in banner is in LocalPoliciesSecurityOptions, not any
      // of the four areas with "Logon" in the name), so an area-name index asks the model to recall the
      // taxonomy -- which is the failure this whole reference exists to remove.  Given node names it can
      // find the setting and read off the area instead.  Windows' own groups render to ~140KB, identical on
      // every request, which is what lets them be cached.
      //
      // A standalone CSP's interior nodes are left out, since the leaves under them already spell out the
      // path.  Names are deduplicated because a CSP published in both scopes (WiFi) would otherwise list
      // each one twice.
      //
      // A third-party template's group says which app it belongs to, since its area name is built from the
      // template's own category names (Cat_GoogleUpdate~Cat_Applications) and does not always say.  Those
      // groups depend on which apps the request names, so they go after the cached part of the prompt.

      // Build the lookup's index: one line per group, naming the group and every node in it.
      let windowsGroupIndexLines = [];
      let thirdPartyTemplateGroupIndexLines = [];
      _.each(nodesByArea, (nodesInThisArea, areaName)=>{
        let leafNodes = _.filter(nodesInThisArea, (node)=>{ return node.csp === 'Policy' || node.format !== 'node'; });
        // Find the template this group's policies come from, if any, so the group can be labelled with its app.
        let admxTemplate = admxTemplatesById[_.first(nodesInThisArea).admxTemplate];
        let indexLine = `${areaName}${admxTemplate ? ` (${admxTemplate.displayName} template)` : ''}: ${_.uniq(_.pluck(leafNodes, 'name')).sort().join(' ')}`;
        if(admxTemplate) {
          thirdPartyTemplateGroupIndexLines.push(indexLine);
        } else {
          windowsGroupIndexLines.push(indexLine);
        }
      });

      let thirdPartyTemplateGroups;
      if(thirdPartyTemplateGroupIndexLines.length > 0) {
        thirdPartyTemplateGroups =
`Below are more groups, for the third-party applications this request names, in the same format as the
groups above.  Groups marked "(<App> template)" hold a third-party application's own policies, from the ADMX
template that application publishes, rather than anything in Windows.  When the request is about that
application's behavior, name its groups rather than a Windows area that sounds similar.  Groups with
_recommended in their name set a default the user can change; name them only when the request asks for a
default or a recommendation rather than an enforced setting.

${thirdPartyTemplateGroupIndexLines.join('\n')}`;
      }

      // The small model on purpose: this is a lookup rather than a judgement.
      let picked = await sails.helpers.ai.prompt.with({
        systemPrompt:
`Return ONLY a raw JSON object.  Do not include \`\`\`json, \`\`\`, or any markdown formatting.  Do not
include any explanation or text before or after the JSON.  Your entire response must be valid JSON.

Below is every Windows CSP node a profile can set, in groups.  Policy CSP nodes are grouped by the area
they belong to (DeviceLock, Experience, ...); every other CSP is a single group named "<Name> CSP" (WiFi
CSP, Firewall CSP, BitLocker CSP, ...).  An IT admin has asked for a configuration profile, and another
model is about to write it -- but it can only be shown a few groups' worth of nodes, so your job is to say
which groups those should be.  Answer with group names, each called an area below.

Find the nodes that would actually satisfy the request and name the areas holding them.  Read the node
lists to do it: an area's name frequently does not follow from what its nodes do, so an area that sounds
right often is not the one, and the area that is right often sounds unrelated.

Name three to five areas, not one.  This is a shortlist, not an answer -- the model that writes the
profile picks the node out of what you send, so a second and third candidate cost it nothing, while
naming only the area you thought of first is how the right one gets left out.  After the area you are
most confident in, add the ones holding any other node that could plausibly do what was asked, including
ones you half-rejected.  Every area you name must appear verbatim below; do not invent one.

Some of the most common requests belong to a standalone CSP rather than the Policy CSP: provisioning a
Wi-Fi network is the WiFi CSP, a VPN is the VPNv2 CSP, installing a certificate is ClientCertificateInstall
CSP or RootCATrustedCertificates CSP, and turning the firewall on per network profile is the Firewall CSP.
The Policy CSP has adjacent-sounding areas -- Wifi holds AllowWiFi and AllowWiFiDirect -- that allow or
block a feature rather than configure it.  For a request to set something up, name the standalone CSP
first; name the Policy area too only if the request also asks to allow or block the feature.

Microsoft Defender's settings are split between the Policy CSP's Defender area and the Defender CSP, and
many of the newer ones exist only in the Defender CSP.  For a request about Defender, name both.

ApplicationManagement's AllowStore is deprecated, and the policy that turns off the Microsoft Store app is
in ADMX_WindowsStore.  For a request to block or turn off the Store, name ADMX_WindowsStore.

What the sign-in screen shows -- a message or title before sign-in, the last signed-in user's name -- is set
by interactive logon security options, which are in LocalPoliciesSecurityOptions.

Return an empty array, naming nothing, only when no group below could satisfy the request.  An empty
array is a real answer here, not a failure.

${windowsGroupIndexLines.join('\n')}

Respond in JSON with this data shape:
{
  "areas": ["TODO"]
}`,
        systemPromptCacheTtl: '1h',
        uncachedSystemPromptSuffix: thirdPartyTemplateGroups,
        prompt: `Here are the instructions from an IT admin:
\`\`\`
${naturalLanguageInstructions}
\`\`\``,
        baseModel: 'claude-haiku-5-5',
        effort: 'low',
        disableThinking: true,
        expectJson: true,
      })
      .tolerate((err)=>{
        // Not fatal: the generator falls back to the prompt it had before this reference existed, which is
        // worse but still generates.  Failing here would turn a degraded profile into no profile.
        sails.log.warn(`When trying to work out which Windows CSP areas a request touches, an error occurred.  The profile will be generated without the node reference.  Full error: ${require('util').inspect(err, {depth: 2})}`);
        return undefined;
      });

      // Filtered against the real area names rather than trusted: the model invents plausible ones
      // (Telemetry, WinLogon, WindowsStore are all things it has asked for and none of them exist).  An
      // invented name is dropped rather than thrown on, since a dropped name costs detail the model then
      // has to abstain over, while an error would cost the whole profile.
      if(picked && _.isArray(picked.areas)) {
        let realAreaNames = Object.keys(nodesByArea);
        // Loop through the groups the lookup named, and keep each one that really exists.
        for (let candidate of picked.areas) {
          // Cut off the "(<App> template)" label the lookup sometimes copies from the index, leaving just the group name.
          let candidateName = String(candidate).split(' (')[0].trim();
          let matched = _.find(realAreaNames, (areaName)=>{ return areaName.toLowerCase() === candidateName.toLowerCase(); });
          if(matched && !_.contains(windowsCspAreasProvided, matched)) {
            windowsCspAreasProvided.push(matched);
          }
        }
      }

      // A keyword search over every node's name and description, to catch what the lookup misses.  The
      // lookup names about two areas however many it is asked for, and the ones it misses are those whose
      // names sound unrelated to the request even though their descriptions use its words: "security
      // questions for password reset" is ADMX_CredUI, "text messages backed up to the cloud" is Messaging,
      // "enhanced anti-spoofing for Windows Hello face" is PassportForWork CSP.  So up to two of the
      // best-scoring areas the lookup did not name are added, when they score close to the best match.
      // Weighted by rarity, so a word that appears in hundreds of nodes ("security") counts for little.
      const WORDS_THAT_SAY_NOTHING = ['the', 'and', 'for', 'from', 'with', 'without', 'this', 'that', 'these', 'those', 'into', 'over', 'under', 'when', 'where', 'which', 'while', 'what', 'how', 'any', 'all', 'can', 'cannot', 'not', 'only', 'also', 'than', 'then', 'them', 'they', 'their', 'there', 'here', 'has', 'have', 'had', 'was', 'were', 'been', 'being', 'are', 'its', 'let', 'allow', 'enable', 'disable', 'turn', 'off', 'set', 'setting', 'policy', 'configure', 'device', 'user', 'windows', 'microsoft', 'value', 'specify', 'whether', 'determine', 'control', 'option', 'feature', 'stop', 'people', 'machine', 'sure'];
      let wordsOf = (text)=>{
        return _.uniq(_.map(_.filter(String(text || '').replace(/([a-z])([A-Z])/g, '$1 $2').replace(/_/g, ' ').toLowerCase().split(/[^a-z0-9]+/), (word)=>{
          return word.length > 2;
        }), (word)=>{ return word.replace(/(ing|ed|es|s)$/, ''); })).filter((word)=>{ return !_.contains(WORDS_THAT_SAY_NOTHING, word); });
      };
      let wordsByNode = _.map(nodesAProfileCanSet, (node)=>{ return {node, words: wordsOf(`${node.name} ${node.description || ''}`)}; });
      let nodeCountByWord = _.countBy(_.flatten(_.pluck(wordsByNode, 'words')));
      let requestWords = wordsOf(naturalLanguageInstructions);
      let bestScoreByArea = {};
      for (let {node, words} of wordsByNode) {
        let score = _.sum(_.map(_.intersection(requestWords, words), (word)=>{ return Math.log(wordsByNode.length / (1 + nodeCountByWord[word])); }));
        let areaName = node.csp === 'Policy' ? node.area : `${node.csp} CSP`;
        bestScoreByArea[areaName] = Math.max(bestScoreByArea[areaName] || 0, score);
      }
      let areasBySearch = _.sortBy(Object.keys(bestScoreByArea), (areaName)=>{ return -bestScoreByArea[areaName]; });
      let topScore = bestScoreByArea[_.first(areasBySearch)] || 0;
      let bestScoreTheLookupFound = _.max(_.map(windowsCspAreasProvided, (areaName)=>{ return bestScoreByArea[areaName] || 0; }).concat([0]));
      // Added only on a strong match that the lookup's own areas lack.  Every miss this fixes scores 18 or
      // more; a vague request ("Require a password to unlock the device", 9.7) matches nothing in particular,
      // and there the added areas were lookalikes that displaced the right node.  When the lookup already
      // named an area holding an equally good match (speech and typing personalization, in Privacy), the
      // additions -- TextInput, Speech -- were likewise lookalikes and won.
      if(topScore >= 12 && bestScoreTheLookupFound < 0.9 * topScore) {
        let areasAddedBySearch = _.filter(areasBySearch, (areaName)=>{ return !_.contains(windowsCspAreasProvided, areaName) && bestScoreByArea[areaName] >= 0.6 * topScore; }).slice(0, 2);
        windowsCspAreasProvided = windowsCspAreasProvided.concat(areasAddedBySearch);
      }

      // A request that names an app is about that app, so when neither the lookup nor the search above
      // provided any of its template's groups, the template's best match is added rather than leaving the
      // model to recall a third-party path -- which is exactly what it gets wrong.
      // Loop through the templates the request names.
      for (let templateId of admxTemplateIdsTheRequestNames) {
        // Find every group of this template's policies.
        let areasOfThisTemplate = _.uniq(_.pluck(_.filter(nodesAProfileCanSet, {admxTemplate: templateId}), 'area'));
        // Skip a template the lookup or the keyword search already provided a group for.
        if(_.intersection(areasOfThisTemplate, windowsCspAreasProvided).length > 0) {
          continue;
        }
        // Find this template's best-scoring group in the keyword search.
        let bestAreaOfThisTemplate = _.find(areasBySearch, (areaName)=>{ return _.contains(areasOfThisTemplate, areaName) && bestScoreByArea[areaName] > 0; });
        // Add that group to the ones provided to the model.
        if(bestAreaOfThisTemplate) {
          windowsCspAreasProvided.push(bestAreaOfThisTemplate);
        }
      }

      // A PIN rule asked of PassportForWork without a tenant ID is met with the device lock's nodes instead (see the
      // PassportForWork rule), so the model is shown them too.
      if(_.contains(windowsCspAreasProvided, 'PassportForWork CSP') && !_.contains(windowsCspAreasProvided, 'DeviceLock')) {
        windowsCspAreasProvided.push('DeviceLock');
      }

      // A USB storage block needs ADMX_RemovableStorage's deny-all policy (see the USB storage rule), which the lookup
      // leaves out about one time in six, and then the model falls back to Storage's write-only block.
      if(/\b(usb|removable)\b/i.test(naturalLanguageInstructions) && !_.contains(windowsCspAreasProvided, 'ADMX_RemovableStorage')) {
        windowsCspAreasProvided.push('ADMX_RemovableStorage');
      }

      // Record which templates' policies the model is being shown, for the caller.
      admxTemplatesProvided = _.uniq(_.compact(_.map(windowsCspAreasProvided, (areaName)=>{ return _.first(nodesByArea[areaName]).admxTemplate; })));

      if(windowsCspAreasProvided.length > 0) {

        // Rendered in area order, off a copy: windowsCspAreasProvided goes back to the caller in the order
        // the model named the areas, and sorting it in place would throw that away.
        //
        // Value descriptions are the reason this reference exists -- a node like DevicePasswordEnabled takes
        // 0 to mean enabled, and no amount of prose in the prompt stops a model inferring the opposite from
        // the name -- so they are kept, but trimmed to their first clause.  The full sentence is
        // documentation, not a constraint.
        let schemaLines = [];

        // An ADMX-backed policy, Windows' own or a template's, takes a fragment of <data> elements rather than a
        // single value, so its line shows that fragment, with a {placeholder} for each value.  Listing the
        // elements as id=kind instead left the model writing the bare value as <Data>, the way every Policy CSP
        // node above it takes one.  Each placeholder carries the element's label, the text beside it in the
        // Group Policy editor, which is often the only thing saying what an element is for.
        // Create a helper function that renders an ADMX-backed policy's elements as the fragment that enables it, e.g., <enabled/><data id="HomepageLocation" value="{text: Home page URL}"/>.
        let renderAdmxFragment = (elements)=>{
          return '<enabled/>' + _.map(elements, (element)=>{
            let shape;
            // Show an enum's choices as value=label pairs, e.g., {5=Open New Tab Page|1=Restore the last session}.
            if(element.type === 'enum') {
              shape = _.map(element.items, (item)=>{ return `${item.value}=${_.trunc(String(item.label || '').replace(/\s+/g, ' '), {length: 40})}`; }).join('|');
            } else if(element.type === 'decimal' || element.type === 'longDecimal') {
              // Show a number element's allowed range when it has one, e.g., {number 0-100}.
              shape = (element.min !== undefined || element.max !== undefined) ? `number ${element.min !== undefined ? element.min : ''}-${element.max !== undefined ? element.max : ''}` : 'number';
            } else if(element.type === 'list') {
              // Show what names a list's entries take: the request's, their own values, or 1, 2, 3.
              shape = element.explicitValue ? 'list of name,value' : element.namedByValue ? 'list of value,value' : 'list';
            } else if(element.type === 'text' && element.maxLength !== undefined) {
              // Show a text element's length limit when it has one, e.g., {text max 500}.
              shape = `text max ${element.maxLength}`;
            } else {
              // Show any other element by its type, e.g., {text} or {boolean}.
              shape = element.type;
            }
            let label = element.label ? `: ${_.trunc(element.label, {length: 60})}` : '';
            // Return the element as a <data> element with a {placeholder} value, followed by * when it has no default to be filled in with.
            return `<data id="${element.id}" value="{${shape}${label}}"/>${element.defaultValue === undefined ? '*' : ''}`;
          }).join('');
        };

        // Loop through the groups provided to the model, in alphabetical order, and write each one's heading and one line per node into the schema the model is given.
        for (let areaName of _.clone(windowsCspAreasProvided).sort()) {
          // Six names are both a Policy area and a standalone CSP (Accounts, BitLocker, CloudDesktop, Defender,
          // Update, WiFi).  Given the bare area name, the model built the standalone CSP's path for a Policy node
          // (./Device/Vendor/MSFT/Wifi/AllowAutoConnectToWiFiSenseHotspots), so those areas spell theirs out.
          let sharesItsNameWithACsp = !_.endsWith(areaName, ' CSP') && _.any(Object.keys(nodesByArea), (otherName)=>{ return otherName.toLowerCase() === `${areaName} CSP`.toLowerCase(); });
          // Find the template this group's policies come from, if any.
          let admxTemplateOfThisArea = admxTemplatesById[_.first(nodesByArea[areaName]).admxTemplate];
          // Head a template's group with its app's name, e.g., "GoogleChrome~Policy~googlechrome~Startup  (Google Chrome template)".
          if(admxTemplateOfThisArea) {
            schemaLines.push(`${areaName}  (${admxTemplateOfThisArea.displayName} template)`);
          } else {
            // Head any other group with its name, spelling out the Policy CSP path when the name is shared with a standalone CSP.
            schemaLines.push(sharesItsNameWithACsp ? `${areaName}  (Policy CSP area: ./Device/Vendor/MSFT/Policy/Config/${areaName}/<NodeName>)` : areaName);
          }

          for (let node of _.sortBy(nodesByArea[areaName], (node)=>{ return node.csp === 'Policy' ? node.name : node.locUri; })) {
            // A standalone CSP's paths follow no single pattern, so its nodes are listed by full LocURI,
            // which also carries the scope that @User marks on a Policy node.
            let parts = [node.csp === 'Policy' ? node.name : node.locUri, node.format];
            if(node.csp === 'Policy' && !_.contains(node.scopes, 'Device')) {
              parts.push('@User');
            }
            if(node.deprecated) {
              parts.push('deprecated');
            }
            if(node.mustBeWrappedInAtomic) {
              parts.push('atomic');
            }
            if(node.allowedValues && node.allowedValues.length > 0) {
              // Six is enough for every boolean and every small enum.  The handful of nodes with longer
              // value lists are ones whose meaning a line of prompt was never going to settle anyway.
              parts.push(_.map(node.allowedValues.slice(0, 6), (allowedValue)=>{
                let firstClause = String(allowedValue.description || '').trim().replace(/\.$/, '').split(/(?<=[a-z])\.\s/)[0];
                let summarizedDescription = _.trunc(firstClause.replace(/\s+/g, ' '), {length: 52, omission: ''}).trim().replace(/[,;:]$/, '');
                return `${allowedValue.value}${allowedValue.isDefault ? '*' : ''}=${summarizedDescription}`;
              }).join(' '));
            } else if(node.allowedRange !== undefined) {
              parts.push(`range=${node.allowedRange}${node.defaultValue !== undefined ? ` d=${node.defaultValue}` : ''}`);
            } else if(node.defaultValue !== undefined) {
              parts.push(`d=${node.defaultValue}`);
            }
            if(node.dependsOn) {
              // A node that depends on several nodes publishes their LocURIs space-separated, with their values in the same order.
              let dependencyLocUris = node.dependsOn.locUri.trim().split(/\s+/);
              let dependencyValues = node.dependsOn.allowedValue === undefined ? [] : String(node.dependsOn.allowedValue).trim().split(/\s+/);
              let hasOneValuePerDependency = dependencyValues.length === dependencyLocUris.length;
              _.each(dependencyLocUris, (dependencyLocUri, idx)=>{
                let dependencyValue = hasOneValuePerDependency ? dependencyValues[idx] : node.dependsOn.allowedValue;
                parts.push(`needs ${dependencyLocUri.split('/').slice(-2).join('/')}${dependencyValue !== undefined ? `=${dependencyValue}` : ''}`);
              });
            }
            // Add the fragment that enables an ADMX-backed policy, since it takes <data> elements rather than a single value.
            if(node.admxElements) {
              parts.push(renderAdmxFragment(node.admxElements));
            } else if(node.admxBacked) {
              // Its .admx was not in Windows' templates, so which <data> elements it takes is not known.
              parts.push('admx');
            }
            // What the node does, only where its values do not already say: NotifyMalicious and
            // NotifyPasswordReuse both read "0=Disabled 1=Enabled", and MaxDevicePasswordFailedAttempts has no
            // values at all, so nothing told the model that it wipes the device.  First sentence only, since
            // longer lines have pulled the model towards whichever node shares a word with the request.
            let valuesAreGeneric = _.every(node.allowedValues || [], (allowedValue)=>{
              return /^(disabled|enabled|allowed|not allowed|allow|block|blocked|off|on|true|false|disable|enable|not configured)\.?$/i.test(String(allowedValue.description || '').trim());
            });
            if(node.description && valuesAreGeneric) {
              // Microsoft's boilerplate opening goes first: it is a third of the sentence and identical across
              // lookalikes, so a length cap would otherwise cut exactly the words that tell them apart.
              let firstSentence = node.description.split(/(?<=[a-z0-9)]\.)\s+(?=[A-Z])/)[0]
              .replace(/^This (?:policy setting|policy|setting) (?:determines|specifies|controls|allows you to (?:specify|configure)|lets you (?:specify|configure)|configures|enables or disables|allows or disallows)(?: whether(?: or not)?)?\s*/i, '');
              parts.push(`-- ${firstSentence.length <= 140 ? firstSentence : firstSentence.slice(0, 140).replace(/\s+\S*$/, '') + '…'}`);
            }
            schemaLines.push('  ' + parts.join(' '));
          }
        }

        // Every element type encodes its value differently, which is where a fragment goes wrong.
        let someProvidedNodeTakesAdmxValues = _.any(windowsCspAreasProvided, (areaName)=>{
          return _.any(nodesByArea[areaName], (node)=>{ return !_.isEmpty(node.admxElements); });
        });
        promptConfig.providedSchemaDescription =
`Provided context: the Windows CSP nodes this request looks like it needs, straight from Microsoft's
published reference.  Each group is either a Policy CSP area or a whole standalone CSP, named "<Name> CSP".

In a Policy CSP area, a node's LocURI is ./Device/Vendor/MSFT/Policy/Config/<Area>/<NodeName>, or
./User/Vendor/MSFT/Policy/Config/<Area>/<NodeName> for a node marked \`@User\` -- never a shortened form of
that path, and never an area segment you inferred from a policy's name.  In a standalone
CSP, each line starts with the node's full LocURI instead, because those paths follow no single pattern:
Firewall's start ./Vendor/MSFT/Firewall/, WiFi's ./Device/Vendor/MSFT/WiFi/ or ./User/Vendor/MSFT/WiFi/.
Copy them exactly.  A {Braced} segment is a dynamic node: replace it, braces included, with the instance
name the request calls for (an SSID, a VPN profile name, a rule ID), and create the instance with Add.

Format is a group, then one node per line:
  <NodeName or LocURI> <format> [flags] [values, range or default] [dependency] [-- what it does]
\`-- …\` is Microsoft's description of what the node does, given where its values alone do not say; when
two nodes' names both fit the request, it decides between them.  \`*\` marks a value as that node's default.  \`@User\` marks a Policy node that exists only under ./User/, so
its LocURI starts ./User/ -- writing it under ./Device/ deploys cleanly and enforces nothing.  \`atomic\` marks a node Microsoft
documents as requiring an <Atomic> wrapper.  \`deprecated\` marks a node Microsoft has retired; prefer
another node that does the same thing.  \`range=[a-b]\` is the node's allowed numeric range.  \`needs X=Y\`
is a node the setting depends on, which belongs in the profile alongside it.  The format on each line is
the node's declared DFFormat (\`node\` is an interior node that holds children, not a value): ${isWrittenFromSettings ?
  'give a value legal for it' : 'emit it\nverbatim and make <Data> legal for it'}, rather than reasoning about the value's type from its name.

An ADMX-backed node never takes a bare value, 1 or 0 included, but a policy fragment, and its line shows the
fragment that enables it: <enabled/> to apply what the description says, then a <data> element for each
value the policy takes, with a {placeholder} for the value.  ${isWrittenFromSettings ?
  'Copy the fragment into "data", keep a <data>' :
  'Copy the fragment into <Data><![CDATA[...]]></Data>, keep a <data>'}
element for each value the request gives and drop the rest, which are set to their Group Policy defaults
for you, and replace each {placeholder}, braces included, with the value.  A <data> element followed by * has
no default, so keep it whenever the policy is enabled.  To stop applying a policy, the fragment is <disabled/>
alone.  Never write a <data> element its line does not show: nothing catches an id the policy does not define
before the device does.  \`admx\` marks an
ADMX-backed node whose values are not known: its fragment is <enabled/> or <disabled/> alone, and if the
request needs a value set on it, return the "couldNotGenerateProfile" shape and name the node.  Any other
\`chr\` node's ${isWrittenFromSettings ? '"data"' : '<Data>'} is the text the request calls for.${someProvidedNodeTakesAdmxValues ? `

Encode each value by the kind its placeholder names: text as given, within its max length if it shows one;
number as digits within its range; boolean as true or false; a choice (a=label|b=label) as the value
before the = sign -- never the label, and never its position in the list; multiText as its strings joined
by &#xF000;; a list as name/value pairs
joined by &#xF000; -- for a plain list, name the entries 1, 2, 3 (1&#xF000;first&#xF000;2&#xF000;second);
for a list of value,value, name each entry by its own value (first&#xF000;first&#xF000;second&#xF000;second);
for a list of name,value, use the names the request gives.  The fragment is parsed as XML, so write & < > "
inside a value as &amp; &lt; &gt; &quot;.` : ''}

This is authoritative for the groups below and settles their node names, paths, formats and values.  It
is not the whole CSP reference, and what is missing decides between two different answers.  If no node here
enforces what was asked, return the "couldNotGenerateProfile" shape and name what you were looking for,
rather than recalling a node from a group you were not given.  But if a node here does enforce it and the
request merely describes the effect in words the node does not use -- asking to wipe after failed
passcode attempts, where the node sets the failed-attempt threshold that produces that outcome -- then
that is the node, so use it and put what it actually does, and anything the admin should know about the
gap, in "valueMeaning" and "caveats".  Abstaining is for a setting you cannot find, not for one whose
published name is less specific than the request.

Every group that exists, with its node count, is listed after the detail.  Use it only to tell whether
a setting you cannot find lives somewhere that was not provided -- the names alone do not tell you what
is in a group, and a group's name is often not what you would guess.`;

        if(admxTemplatesProvided.length > 0) {
          promptConfig.providedSchemaDescription += `

A group marked "(<App> template)" is a third-party application's policies, from the ADMX template it
publishes, rather than part of Windows.  Its LocURI follows the Policy CSP pattern with the group name as
the area, ~ characters included: ./Device/Vendor/MSFT/Policy/Config/GoogleChrome~Policy~googlechrome~Startup/HomepageLocation,
or under ./User/ for one marked @User.  Each one is an ADMX-backed node, DFFormat chr, and is set with
<Replace>.

These nodes exist only once the template is installed on the device.  The command that installs it is added
to the profile automatically after you return it.`;
        }

        promptConfig.providedSchema = `${schemaLines.join('\n')}\n\nAll groups: ${_.map(Object.keys(nodesByArea).sort(), (areaName)=>{ return `${areaName}(${nodesByArea[areaName].length})`; }).join(' ')}`;

        let generalCspRules = promptConfig.rules;
        // Ahead of the existing rules on purpose.  Several of those tell the model how to decide a format
        // or a polarity from memory -- sound advice when nothing was provided, and a licence to override
        // the provided data if it is left to rank itself against them.
        promptConfig.rules = [
          'Every node name, LocURI, format and allowed value in the provided list is authoritative.  Where the list and your own recollection differ, the list is right and you are wrong -- copy the path, the format and the value from it character for character.  The rules below about choosing a format or working out what a value means apply only to a setting the list does not cover.',
        ];
        if (admxTemplatesProvided.length > 0) {
          // The template is ~250-450KB of XML, far past what a response can hold, so the model cannot write
          // the install command -- and what it writes in trying is a truncated or invented template.
          promptConfig.rules = promptConfig.rules.concat('Never write a ConfigOperations/ADMXInstall item, and never reproduce any part of a template.  The install command for each third-party template a profile uses is added after you return it.');
        }

        // Add the general CSP rules after the initial general rule and initial ADMX rule.
        promptConfig.rules = promptConfig.rules.concat(generalCspRules);

        // Node specific instructions
        if (_.contains(windowsCspAreasProvided, 'DeviceLock')) {
          // Both sets sit in one area under lookalike names, and only one of them is the account password policy.
          let deviceLockRules = ['The DeviceLock area holds two separate sets of password nodes, and they are not interchangeable.  MinimumPasswordLength, PasswordComplexity, PasswordHistorySize, MaximumPasswordAge and MinimumPasswordAge are Windows\' own password policy for user accounts.  Use them for any request about what a password must be -- its length, complexity, history or age -- however it names the password: "password", "account password", "login password" and "device password" all mean this.  They do not depend on DevicePasswordEnabled, so set them without it.  The one node they can need is RelaxMinimumPasswordLengthLimits: Windows holds MinimumPasswordLength to 14 unless that node is also set to 1, so set it when the requested length is above 14 and leave it out otherwise.  Say in "caveats" that they apply only from Windows 11, version 22H2 or 23H2 with KB5053657, and version 24H2.  DevicePasswordEnabled and the nodes that need it (MinDevicePasswordLength, AlphanumericDevicePasswordRequired, MinDevicePasswordComplexCharacters and the rest) are the device lock, whose rules apply to a PIN as well as a password.  Use them for password requirements only when the request names a PIN, the device lock, or Windows 10, which the account nodes do not reach.  A request for something only the device lock has -- requiring a password to unlock the device at all, locking after idle time, wiping the device or forcing BitLocker recovery after failed attempts -- still uses its nodes.  Never set nodes from both sets for the same requirement.  A note saying which set the profile used, and how to ask for the other, is added to "deliveryNotes" for you, so do not write one.'];
          // Microsoft's description of AccountLockoutPolicy leaves out its format, and the device rejects any other.
          // MaxDevicePasswordFailedAttempts is the lookalike: on a PC it forces BitLocker recovery.
          deviceLockRules = deviceLockRules.concat('Locking accounts after failed sign-in attempts, however the request words it ("lock the account after 5 failed attempts", "lockout after 5 attempts", "account lockout"), is AccountLockoutPolicy alone.  Never use MaxDevicePasswordFailedAttempts for it: on a PC that node forces BitLocker recovery, which locks everyone out of the whole device, so use it only when the request asks to wipe the device or force BitLocker recovery.  AccountLockoutPolicy\'s value is exactly AccountLockoutDuration:<minutes>, AccountLockoutThreshold:<attempts>, ResetAccountLockoutCounterAfter:<minutes>, all three in that order and nothing else, e.g. AccountLockoutDuration:15, AccountLockoutThreshold:5, ResetAccountLockoutCounterAfter:15.  Use each number the request gives exactly as given, and fill in any it leaves out from Microsoft\'s security baseline: 10 attempts, a 15-minute duration and a 15-minute reset time.  Windows requires a duration other than 0 to be at least the reset time, so when a number you filled in would break that, raise a filled-in duration to the reset time or lower a filled-in reset time to the duration.  Never change a number the request gives, even when the request\'s own duration is shorter than its reset time.  A threshold of 0 turns account lockout off.  Use a duration of 0, which keeps accounts locked until an administrator unlocks them, only when the request asks for that, and keep its reset time as the request gives it or 15: the reset time is never 0.  A note listing the values and the Windows versions they apply to, or saying which number to change, is added to "deliveryNotes" for you, so do not write one.');
          if (!isWrittenFromSettings) {
            // Written from commands, the builder puts them in this order itself.
            deviceLockRules = deviceLockRules.concat('Write DeviceLock/DevicePasswordEnabled first and DeviceLock/AlphanumericDevicePasswordRequired next, ahead of every other node.  Setting either one resets MinDevicePasswordLength and MinDevicePasswordComplexCharacters, so a value written before them is lost.');
          }

          promptConfig.rules = promptConfig.rules.concat(deviceLockRules);
        }
        if (_.contains(windowsCspAreasProvided, 'PassportForWork CSP')) {
          // {TenantId} is the Entra tenant the device is joined to.  Neither the generator nor Fleet knows it for every
          // host, and the placeholder deploys without complaint and enforces nothing.
          promptConfig.rules = promptConfig.rules.concat('Every PassportForWork node under {TenantId} -- UsePassportForWork, the PINComplexity nodes, EnablePinRecovery and the rest -- applies only to devices joined to that Microsoft Entra tenant, and {TenantId} must be replaced with the tenant\'s ID: a GUID, written without braces.  Use these nodes only when the instructions give the tenant ID.  Otherwise never write one, and never write a placeholder in place of the ID.  Without a tenant ID, a PIN rule the device lock also has -- a minimum length, a numeric or alphanumeric PIN, history, expiration -- uses the device lock\'s nodes, with DevicePasswordEnabled set to 0.  Anything else under {TenantId} returns the "couldNotGenerateProfile" shape, saying that the instructions need to include the Microsoft Entra tenant ID.  PassportForWork nodes outside {TenantId}, such as Biometrics and DynamicLock, need no tenant ID.  Notes about the tenant and the device lock are added to "deliveryNotes" for you, so do not write one.');
        }
        if (_.contains(windowsCspAreasProvided, 'ADMX_W32Time') || _.contains(windowsCspAreasProvided, 'MixedReality')) {
          // Left out, the type is filled in with its default, which deploys cleanly and never uses the server.
          promptConfig.rules = promptConfig.rules.concat('A request that names a time server sets W32TIME_Type to NTP alongside W32TIME_NtpServer, in ADMX_W32Time/W32TIME_POLICY_CONFIGURE_NTPCLIENT or MixedReality/ConfigureNtpClient: its default, NT5DS, syncs with the domain hierarchy and ignores the server.');
        }
        if (_.contains(windowsCspAreasProvided, 'ADMX_ControlPanelDisplay')) {
          // The lock fully holds only with an image set too, which a request to lock the wallpaper rarely gives, and
          // left to itself the model declines rather than generate the lock alone.
          promptConfig.rules = promptConfig.rules.concat('A request to lock the desktop wallpaper or stop users changing it is ADMX_ControlPanelDisplay/CPL_Personalization_NoDesktopBackgroundUI, enabled, under ./User/ -- even when the request names no image, and its being @User is no reason to decline.  Set an image alongside it only when the request gives one, and never invent one.  A note saying the lock needs an image is added to "deliveryNotes" for you, so do not write one.');
        }
        if (_.contains(windowsCspAreasProvided, 'UserRights')) {
          // A UserRights value replaces the right's holders outright, so a malformed one leaves the right with no one.
          promptConfig.rules = promptConfig.rules.concat('Every UserRights node\'s value is the list of accounts and groups that hold that right, and nothing else.  Each entry is a security identifier prefixed with * (*S-1-5-32-544) or an account or group name, and entries are separated by &#xF000;, written as those eight characters: *S-1-5-32-544&#xF000;*S-1-5-32-545.  Never separate entries with a semicolon, comma, space, tab or newline, and never wrap the list in XML, CDATA or <GroupConfiguration>, which belongs to LocalUsersAndGroups/Configure.  Write Windows\' built-in groups as their well-known SIDs rather than their names, which change with the display language: Administrators *S-1-5-32-544, Users *S-1-5-32-545, Guests *S-1-5-32-546, Backup Operators *S-1-5-32-551, Remote Desktop Users *S-1-5-32-555, Authenticated Users *S-1-5-11, Everyone *S-1-1-0, Local account *S-1-5-113.  The list replaces every account that held the right before, so name in "caveats" any account the request leaves out that held it by default.  For AllowLocalLogOn and AllowLogOnThroughRemoteDesktop, also say in "caveats" that a list without Administrators can lock every administrator out of the device.');
        }
        // The URL stays useful as somewhere a human can check the work, but it is no longer where the
        // model is being told to get the settings from.
        promptConfig.references = [
          'Windows CSP nodes, formats, and allowed values: the nodes for this request are provided below -- https://learn.microsoft.com/en-us/windows/client-management/mdm/ is where a human can check them.',
        ];
      }
    }

    // Generated list of UUIDs this profile can use.
    // Note: This is generated here and sent to the LLM to prevent it from adding invalid/placeholder UUIDs
    // Written from settings, every PayloadUUID is added after generation, and these are only for a payload another
    // payload references, which a profile rarely needs more than a few of.
    let suppliedPayloadUuids = [];
    // Two profiles generated from the same request otherwise get the same PayloadIdentifier, and an MDM
    // that keys profiles on it, as Fleet does, rejects the second one.
    let suppliedIdentifierToken = '';
    if(profileType === 'mobileconfig') {
      for (let i = 0; i < (isWrittenFromSettings ? 4 : 10); i++) {
        suppliedPayloadUuids.push((await sails.helpers.strings.uuid()).toUpperCase());
      }
      suppliedIdentifierToken = require('crypto').randomBytes(4).toString('hex');
    }


    // Kept off the public page, which generates for any MDM.  Placed after the type's own rules so they win where the two
    // disagree, e.g. the CSP rules list <Exec> as a valid command.
    let fleetRules = [];
    if(forFleet) {
      let userChannelNoteRule = 'Say in "deliveryNotes" that Fleet delivers it through the Mac\'s user channel, so it reaches one user per Mac -- the user created during setup on a Mac that enrolled automatically, or the user who turned on MDM from My device -- and that it fails on iPhones and iPads, so it should be scoped to Macs with a label.';
      fleetRules = [
        'This profile is for Fleet.  The rules from here on are Fleet\'s, and they override any rule above that they contradict.',
        'Return the "couldNotGenerateProfile" shape for any request to enroll or install a certificate identity: SCEP, ACME, PKCS12, or a Wi-Fi or VPN network that authenticates with a client certificate (EAP-TLS).  Fleet configures those with its own certificate authority integrations.',
        'Return the "couldNotGenerateProfile" shape for any Platform SSO request.  Other single sign-on extensions, such as the Kerberos SSO extension, still generate.',
        'Fleet has its own features for two kinds of settings.  FileVault and BitLocker settings belong to its Disk encryption feature.  OS update settings -- the Policy CSP Update area on Windows, and software update payloads, keys and declarations on Apple -- belong to its OS updates feature.  Still generate the profile as asked, and name the feature in "deliveryNotes", e.g. "Fleet\'s OS updates feature can manage this instead."  For these settings "deliveryNotes" is never empty.',
        'Write credentials the admin supplied as literals, and say in "deliveryNotes" to replace them with a Fleet secret variable ($FLEET_SECRET_<NAME>) so the credential is not stored in the profile.',
      ].concat({
        csp: [
          'Never use <Exec>.  Fleet only accepts <Replace>, <Add>, and <Atomic>, so a request to run something on the device -- reboot it, wipe it, install an app -- returns the "couldNotGenerateProfile" shape.',
        ],
        ddm: [
          'Fleet creates the activation for every declaration it delivers, so never mention activations in "deliveryNotes".',
          'Never write a key that ends in AssetReference, since Fleet cannot deliver the asset declaration it points to.  If the setting needs one, return the "couldNotGenerateProfile" shape rather than describing the asset in "deliveryNotes".',
          `A declaration type marked "(on macOS: user channel only)" does nothing on a Mac unless Fleet delivers it to the user, so add a top-level "PayloadScope": "User" key beside Type, Identifier and Payload.  ${userChannelNoteRule}  When the instructions name only iPhones or iPads, leave "PayloadScope" out and write nothing about the user channel.`,
        ],
        mobileconfig: [
          `A payload type marked "(on macOS: user channel only)" does nothing on a Mac unless Fleet delivers the profile to the user, so set ${isWrittenFromSettings ? '"PayloadScope": "User" in "profileSettings"' : 'PayloadScope to User on the root dict'}.  ${userChannelNoteRule}  When the instructions name only iPhones or iPads, leave PayloadScope out and write nothing about the user channel.`,
          'A Mac installs a profile on one channel, so a payload type marked "(on macOS: device channel only)" cannot share a profile with one marked "(on macOS: user channel only)".  When a setting is in one of each, such as idleTime in com.apple.screensaver and com.apple.screensaver.user, use the device channel one, which applies to every user of the Mac.  When the request needs a payload type of each kind, return the "couldNotGenerateProfile" shape, name them, and say each must be generated as its own profile.',
        ],
      }[profileType] || []);
    }

    let numberedRules = sharedRules.concat(promptConfig.rules, fleetRules, deliveryNotesRules)
      .map((rule, idx)=>`${idx + 1}. ${rule}`)
      .join('\n    ');

    let providedSchema = '';
    if(promptConfig.providedSchema) {
      providedSchema = `
${promptConfig.providedSchemaDescription}
\`\`\`
${promptConfig.providedSchema}
\`\`\`
`;
    }

    let systemPrompt = `Return ONLY a raw JSON object.  Do not include \`\`\`json, \`\`\`, or any markdown formatting.  Do not include any explanation or text before or after the JSON.  Your entire response must be valid JSON.

You generate a ${promptConfig.description} from an IT admin's instructions.

Draw setting names, types, and allowed values from these published references:
${promptConfig.references.map((reference)=>`- ${reference}`).join('\n    ')}
${providedSchema}
When generating the profile:
${numberedRules}

${RESPONSE_SHAPE}`;

    let uuidsToUse = '';
    if(suppliedPayloadUuids.length > 0 && isWrittenFromSettings) {
      uuidsToUse = `
    UUIDs for a payload that another payload references, to give it as "payloadUUID" and repeat as the reference:
    ${suppliedPayloadUuids.map((uuid)=>`- ${uuid}`).join('\n    ')}
`;
    } else if(suppliedPayloadUuids.length > 0) {
      uuidsToUse = `
    Use these UUIDs for PayloadUUID, in the order listed: the first on the root dict, then one per dict inside
    PayloadContent.  Never invent a UUID and never use one twice.  Where one payload references another payload
    (PayloadCertificateUUID, VPNUUID and similar), repeat that payload's UUID from this list exactly.
    ${suppliedPayloadUuids.map((uuid)=>`- ${uuid}`).join('\n    ')}

    Identifier token, the last segment of the root PayloadIdentifier: ${suppliedIdentifierToken}
`;
    }

    // Supplied for the same reason as the UUIDs: a WiFi SSID's <hex> is authoritative over its <name>, and the
    // model's own hex encoding of "CorpNet" came back with a byte inserted or changed in two runs of three.
    // Only quoted strings, since that is how an SSID arrives in the instructions, and double quotes only, so an
    // apostrophe does not open one.
    let hexEncodingsToUse = '';
    if(profileType === 'csp' && !isWrittenFromSettings) {
      let quotedStrings = _.uniq(_.map(naturalLanguageInstructions.match(/["“”][^"“”]+["“”]/g) || [], (quoted)=>{ return quoted.slice(1, -1); }));
      if(quotedStrings.length > 0) {
        hexEncodingsToUse = `
    Uppercase hex encodings of the quoted strings in the instructions, for <hex> inside a WiFi <SSID>:
    ${quotedStrings.map((quoted)=>`- ${JSON.stringify(quoted)}: ${Buffer.from(quoted, 'utf8').toString('hex').toUpperCase()}`).join('\n    ')}
`;
      }
    }

    let userPrompt = `Given these instructions from an IT admin, generate a ${promptConfig.description}.
${uuidsToUse}${hexEncodingsToUse}
    Here are the instructions:
    \`\`\`
    ${naturalLanguageInstructions}
    \`\`\``;

    // Only these profile types' system prompts never vary: DDM and Android always get their whole schema, and
    // a .mobileconfig gets the whole schema whenever the lookup did not narrow it.  Every other system prompt
    // carries the schema narrowed for this one request, so caching it would only pay for writes.  The rule for
    // devices that are not supervised is added for a few requests, so those are not cached either.
    let systemPromptIsTheSameForEveryRequest = !isGivenTheSupervisionRule && (profileType === 'ddm' || profileType === 'android' || (profileType === 'mobileconfig' && applePayloadTypesProvided.length === 0));

    // suppliedPayloadUuids so a caller can check what the model was given.
    // windowsCspAreasProvided so a caller can tell a profile that was written from the wrong areas from one
    // written from the right areas badly -- the two look identical in the generated profile, and the first
    // is a lookup problem while the second is a prompt problem.
    // applePayloadTypesProvided for the same reason: empty means the lookup was off, failed, or found
    // nothing, and the full schema went in.
    // admxTemplatesProvided is every third-party template whose policies the model was shown, which is a
    // superset of the ones the profile ends up using.
    return { systemPrompt, systemPromptIsTheSameForEveryRequest, userPrompt, suppliedPayloadUuids, windowsCspAreasProvided, applePayloadTypesProvided, admxTemplatesProvided };

  }


};


/**
 * A declaration's keys without its asset references, at any depth.
 *
 * Fleet cannot deliver the asset declarations these point to.  A dictionary or array item that requires one goes
 * with it, and so on up, so an optional part such as an app's password items is dropped while the rest of the
 * declaration stays usable.
 *
 * @param  {Array} keys
 * @returns {Dictionary}  {keys, lostARequiredKey}: whether a required key at this level had to go
 */
function withoutAssetReferences(keys) {
  let lostARequiredKey = false;
  let kept = _.compact(_.map(keys || [], (key)=>{
    let goes = /AssetReferences?$/.test(key.key);
    let subkeys;
    if(!goes && key.subkeys) {
      let pruned = withoutAssetReferences(key.subkeys);
      goes = pruned.lostARequiredKey;
      subkeys = pruned.keys;
    }
    if(goes) {
      lostARequiredKey = lostARequiredKey || !!key.required;
      return undefined;
    }
    return subkeys ? Object.assign({}, key, { subkeys }) : key;
  }));
  return { keys: kept, lostARequiredKey };
}
