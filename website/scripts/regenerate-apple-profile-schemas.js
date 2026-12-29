module.exports = {


  friendlyName: 'Regenerate Apple profile schemas',


  description: 'Read Apple\'s published payload manifests and declaration definitions, and save the keys the configuration profile generator needs to website/profile-generator/schema/apple-payload-manifests.json and website/profile-generator/schema/apple-ddm-declarations.json.',


  extendedDescription:
`The .mobileconfig and DDM schemas in the profile generator's prompt were maintained by hand, and gave key
names and types only.  That is enough to stop the model inventing a key, and it is not enough to stop it
picking the wrong real one: asked to show a list of users at the login window, it emitted
SHOWOTHERUSERS_MANAGED -- a real key sitting six characters away from SHOWFULLNAME on the same line --
because nothing in the schema said what either key does.

Apple documents what they do, so this reads it from the source rather than leaving it to recall:

  SHOWFULLNAME  If true, the system shows the name and password dialog. If false, the system displays a
                list of users.
  ExcludedPaths  ...relative to the user's home directory... Directory paths need to include a trailing "/".

Both of those are failures the generator's own test cases hit, the second on every model and every run.

Only some keys earn that treatment.  Glossing all 1,840 of them roughly triples the schema, and most of
the additions restate the key name -- allowCamera does not need a sentence explaining that false prevents
the camera.  So the criteria are narrow by design: allowed-value lists and numeric ranges, value formats
documented in prose, and the handful of booleans whose two branches do different things rather than one
being the absence of the other.  See gloss() below.

Every key and every payload also carries a short description, which is a different thing from a gloss.  The
.mobileconfig generator no longer shows the model the whole schema: a fast lookup picks the payload types
a request needs from an index of payload titles, descriptions and key names, and only those go in, with
each key described.  At that size the description Apple writes for every key is affordable, and it is what
tells orientation ("The orientation of the Dock") apart from position-immutable ("locks the position").
Glosses remain for the full-schema rendering the generator falls back to when that lookup fails.

Run this when Apple publishes new payloads or declarations, and read the diff before committing.`,


  inputs: {

    dry: {
      type: 'boolean',
      defaultsTo: false,
      description: 'Parse and report, but do not write the output files.'
    },

    ref: {
      type: 'string',
      defaultsTo: 'release',
      description: 'The branch, tag, or commit of apple/device-management to read.',
      extendedDescription: 'Pass the sourceCommit recorded in the current output files to change how they are built without also picking up whatever Apple has published since.',
    },

  },


  fn: async function ({dry, ref}) {

    let path = require('path');
    let YAML = require('yaml');

    const GITHUB_API_BASE_URL = 'https://api.github.com/repos/apple/device-management';
    const GITHUB_API_HEADERS = {
      'User-Agent': 'Fleet configuration profile generator schema build',
      'Accept': 'application/vnd.github+json',
    };

    // Resolved to a commit up front, so every file below is read from the same snapshot even if Apple
    // publishes mid-run, and so the output can say exactly what it was built from.
    let commit = await sails.helpers.http.get(`${GITHUB_API_BASE_URL}/commits/${encodeURIComponent(ref)}`, {}, GITHUB_API_HEADERS)
    .intercept((err)=>{
      return new Error(`Could not resolve "${ref}" to a commit in apple/device-management.  Full error: ${err.message}`);
    });
    let sourceCommit = commit.sha;
    sails.log(`Reading apple/device-management at ${sourceCommit} (${ref}).`);
    const RAW_BASE_URL = `https://raw.githubusercontent.com/apple/device-management/${sourceCommit}`;

    // Both schemas come from one repo, so they are regenerated together -- their upstream moves as a unit,
    // and a run that refreshed one but not the other would be a state nobody asked for.
    let SCHEMAS_TO_BUILD = [
      {
        label: 'mobileconfig payload manifests',
        directory: 'mdm/profiles',
        outputFilename: 'apple-payload-manifests.json',
        nameFrom: (doc, filename)=>{ return (doc.payload && doc.payload.payloadtype) || filename.replace(/\.yaml$/, ''); },
        // Sized off the current published set, with headroom for Apple adding or retiring payloads.
        minimumPlausibleCount: 100,
        mustInclude: ['com.apple.loginwindow/SHOWFULLNAME', 'com.apple.mobiledevice.passwordpolicy/forcePIN', 'com.apple.applicationaccess/allowCamera'],
        // A profile is installed on one channel, so a payload Apple only accepts on the user channel cannot share a
        // profile with one it only accepts on the device channel.
        recordPlatformsOnlyOnChannels: ['user', 'device'],
        // Real keys Apple's manifests leave out, so without them the generator offers only a lookalike.
        // Each is one Fleet's own profiles already use.  Dropped for a payload once Apple documents the key.
        // FUTURE: read these from usnistgov/macos_security instead (see the commented-out CIS test cases).
        addedKeys: {
          'com.apple.loginwindow': [
            {
              key: 'com.apple.login.mcx.DisableAutoLoginClient',
              type: 'boolean',
              default: false,
              // DisableFDEAutoLogin, the lookalike, only covers Macs with FileVault on.
              description: 'If true, the system turns off automatic login, so users must log in at startup. Unlike DisableFDEAutoLogin, applies whether or not FileVault is on.',
              gloss: 'If true, automatic login is turned off whether or not FileVault is on. DisableFDEAutoLogin only covers FileVault.',
            },
          ],
        },
      },
      {
        label: 'ddm declarations',
        directory: 'declarative/declarations/configurations',
        outputFilename: 'apple-ddm-declarations.json',
        nameFrom: (doc, filename)=>{
          // Declaration YAMLs are named without the com.apple.configuration prefix their type carries.
          return (doc.payload && (doc.payload.declarationtype || doc.payload.payloadtype)) || `com.apple.configuration.${filename.replace(/\.yaml$/, '')}`;
        },
        minimumPlausibleCount: 40,
        mustInclude: ['com.apple.configuration.migration-assistant.settings/ExcludedPaths', 'com.apple.configuration.passcode.settings/MinimumLength'],
        // MDMs deliver declarations to the device channel unless told otherwise, so a declaration Apple only
        // accepts on the user channel does nothing until it is scoped to the user.  Device-only is not recorded:
        // it is nearly every declaration, and a declaration has no other payload to conflict with.
        recordPlatformsOnlyOnChannels: ['user'],
      },
    ];

    let results = [];
    for (let schemaToBuild of SCHEMAS_TO_BUILD) {
      sails.log(`\nReading ${schemaToBuild.label} from apple/device-management...`);

      // The git trees API rather than the contents API, because a listing that comes back short has to be
      // detectable.  The contents API ignores per_page and page -- it answers with the whole directory
      // however it is asked -- and stops at 1,000 files with nothing in the response to say so, which
      // would quietly drop payloads from a file this script then overwrites.  A tree is addressed as
      // `<ref>:<path>` and carries `truncated` for the same failure at its own (much larger) ceiling.
      //
      // GitHub rejects API requests with no User-Agent, so that header is required rather than decorative.
      // No token: this reads a public repo, and needing credentials to regenerate a schema would be a
      // reason not to regenerate it.
      let tree = await sails.helpers.http.get(`${GITHUB_API_BASE_URL}/git/trees/${sourceCommit}:${schemaToBuild.directory}`, {}, GITHUB_API_HEADERS)
      .intercept((err)=>{
        return new Error(
          `Could not list ${schemaToBuild.directory} in apple/device-management.  GitHub rate-limits ` +
          `unauthenticated API requests to 60 an hour, so if this has been run a few times already, wait ` +
          `and try again.  Full error: ${err.message}`
        );
      });

      if(tree.truncated) {
        throw new Error(
          `Refusing to overwrite ${schemaToBuild.outputFilename}: GitHub truncated its listing of ` +
          `${schemaToBuild.directory}, so an unknown number of payloads were never offered to this script.  ` +
          `That directory has outgrown a single tree request and this script needs to walk it in pieces.`
        );
      }

      let filenames = _.filter(_.pluck(tree.tree, 'path'), (name)=>{ return _.endsWith(name, '.yaml'); }).sort();
      sails.log(`  ${filenames.length} file(s) to read.`);

      // Eight at a time against raw.githubusercontent, which is a CDN and does not object to this the way
      // the API would.  Nothing here is worth the complexity the Windows scraper needs -- these are static
      // files rather than rendered pages, and a failure is a plain miss rather than a throttle.
      let entries = [];
      let filesThatFailed = [];
      let CONCURRENCY = 8;
      for (let batch of _.chunk(filenames, CONCURRENCY)) {
        await sails.helpers.flow.simultaneouslyForEach(batch, async (filename)=>{
          let rawYaml;
          for (let attempt = 1; attempt <= 3 && rawYaml === undefined; attempt++) {
            if(attempt > 1) {
              await sails.helpers.flow.pause(1000 * attempt);
            }
            rawYaml = await sails.helpers.http.get(`${RAW_BASE_URL}/${schemaToBuild.directory}/${filename}`).tolerate(()=>{ return undefined; });
          }
          if(rawYaml === undefined) {
            filesThatFailed.push(filename);
            return;
          }
          let doc;
          try {
            doc = YAML.parse(rawYaml);
          } catch (err) {
            filesThatFailed.push(`${filename} (could not be parsed as YAML: ${err.message})`);
            return;
          }
          if(!doc || !_.isArray(doc.payloadkeys)) {
            return;// Not every file in these directories describes a payload -- skip quietly.
          }
          entries.push(_.omit({
            name: schemaToBuild.nameFrom(doc, filename),
            sourceFile: `${schemaToBuild.directory}/${filename}`,
            // What the payload-type lookup reads.  The title separates the six com.apple.MCX payloads from
            // one another, which their shared name cannot.
            title: doc.title,
            description: doc.description ? squash(doc.description, 200) : undefined,
            platforms: supportedPlatforms(doc),
            supportedOS: availabilityBySupportedOS(doc.payload && doc.payload.supportedOS),
            userChannelOnly: _.contains(schemaToBuild.recordPlatformsOnlyOnChannels, 'user') ? platformsOnlyOnChannel(doc, 'user') : undefined,
            deviceChannelOnly: _.contains(schemaToBuild.recordPlatformsOnlyOnChannels, 'device') ? platformsOnlyOnChannel(doc, 'device') : undefined,
            keys: extractKeys(doc.payloadkeys, 0, [], availabilityBySupportedOS(doc.payload && doc.payload.supportedOS)),
          }, _.isUndefined));
        });
      }

      if(filesThatFailed.length > 0) {
        throw new Error(
          `Refusing to overwrite ${schemaToBuild.outputFilename}: ${filesThatFailed.length} file(s) could not ` +
          `be read:\n  ${filesThatFailed.join('\n  ')}`
        );
      }
      if(entries.length < schemaToBuild.minimumPlausibleCount) {
        throw new Error(
          `Refusing to overwrite ${schemaToBuild.outputFilename}: only ${entries.length} entries parsed, below ` +
          `the ${schemaToBuild.minimumPlausibleCount} floor.  Apple has most likely changed the shape of these ` +
          `files, so the parser needs updating rather than the data.`
        );
      }

      for (let [entryName, addedKeys] of _.pairs(schemaToBuild.addedKeys || {})) {
        let entry = _.find(entries, { name: entryName });
        if(!entry) {
          throw new Error(`Refusing to overwrite ${schemaToBuild.outputFilename}: ${entryName}, which keys are added to, did not parse.`);
        }
        for (let addedKey of addedKeys) {
          if(!_.find(entry.keys, { key: addedKey.key })) {
            entry.keys.push(addedKey);
          }
        }
      }

      let missing = [];
      for (let expectedPath of schemaToBuild.mustInclude) {
        let [entryName, keyName] = expectedPath.split('/');
        let entry = _.find(entries, { name: entryName });
        if(!entry || !_.find(entry.keys, { key: keyName })) {
          missing.push(expectedPath);
        }
      }
      if(missing.length > 0) {
        throw new Error(
          `Refusing to overwrite ${schemaToBuild.outputFilename}: ${missing.length} key(s) the profile ` +
          `generator's test cases depend on did not parse:\n  ${missing.join('\n  ')}`
        );
      }

      // Sorted by source file as well as by name so that two runs of this script produce the same file.
      // Entries arrive in whatever order the concurrent fetches finish in, and eight of them share a name
      // -- six payloads are com.apple.MCX -- so a sort on name alone leaves those in arrival order and
      // reshuffles them run to run.  That turns a regeneration into a 900-line diff of moved text, which
      // is the one thing this script asks a human to read.
      let sortedEntries = _.sortByAll(entries, ['name', 'sourceFile']);
      sails.log(`  ${sortedEntries.length} entries, ${_.reduce(sortedEntries, (total, entry)=>{ return total + countKeys(entry.keys); }, 0)} keys.`);
      results.push({schemaToBuild, sortedEntries});
    }

    if(dry) {
      sails.log('\nDry run -- not writing.');
      return;
    }

    for (let {schemaToBuild, sortedEntries} of results) {
      let outputPath = path.resolve(sails.config.appPath, `profile-generator/schema/${schemaToBuild.outputFilename}`);
      await sails.helpers.fs.writeJson.with({
        destination: outputPath,
        json: {
          generatedAt: (new Date()).toISOString(),
          source: `https://github.com/apple/device-management/tree/${sourceCommit}/${schemaToBuild.directory}`,
          sourceCommit,
          entries: sortedEntries,
        },
        force: true
      });
      sails.log(`Wrote ${sortedEntries.length} entries to ${outputPath}.`);
    }

    sails.log('\nRead the diff before committing -- these files are what the generator tells the model is true.');

  }


};


/**
 * Pull the keys worth keeping out of one payload's `payloadkeys`.
 *
 * Apple's manifests carry far more than a generator needs -- enrollment modes, titles, update behaviour --
 * so this keeps the name, the type, whether it is required, whatever constrains the value, the OS versions
 * the key was introduced, deprecated, and removed in, and whether it needs a supervised device, and drops
 * the rest.
 *
 * A key's supportedOS in Apple's YAML lists only what differs from the payload or key it sits in, so it is
 * merged over the lifecycle it inherits, and kept only where that changes something: a key with no
 * supportedOS of its own has its nearest ancestor's.
 *
 * A key's own ancestors are skipped because a few manifests are recursive (home screen folders hold pages
 * that hold folders).  Only ancestors, not every key seen: YAML anchors resolve to shared objects, so a key
 * list reused by sibling arrays, like the Dock's four item arrays, is walked each time.
 *
 * The depth cap is only a backstop, well past Apple's deepest manifest.  The generator's prompt stops nesting
 * on its own, but the asset reference filter and the plist builder need the keys at every depth.
 *
 * @param  {Array} payloadKeys
 * @param  {Number} depth
 * @param  {Array} ancestors  The keys these keys sit in, outermost first.
 * @param  {Dictionary} inheritedSupportedOS  The lifecycle of the payload or key these keys sit in.
 * @returns {Array}
 */
function extractKeys(payloadKeys, depth, ancestors, inheritedSupportedOS) {
  const MAX_DEPTH = 10;
  if(depth > MAX_DEPTH) {
    return [];
  }
  let keys = [];
  for (let payloadKey of payloadKeys || []) {
    // Keys named with a leading underscore are Apple's placeholders for "an element of the array above"
    // rather than keys an admin writes.
    if(!payloadKey.key || _.startsWith(payloadKey.key, '_') || _.contains(ancestors, payloadKey)) {
      continue;
    }

    let range = payloadKey.range || {};
    let extracted = {
      key: payloadKey.key,
      type: String(payloadKey.type || '').replace(/[<>]/g, '') || undefined,
      required: payloadKey.presence === 'required' || undefined,
      allowedValues: _.isArray(payloadKey.rangelist) ? payloadKey.rangelist : undefined,
      min: range.min,
      max: range.max,
      default: payloadKey.default,
      gloss: gloss(payloadKey),
      description: describe(payloadKey, _.without(_.pluck(payloadKeys, 'key'), payloadKey.key)),
    };
    let supportedOS = inheritedSupportedOS;
    let ownSupportedOS = availabilityBySupportedOS(payloadKey.supportedOS);
    if(ownSupportedOS) {
      supportedOS = {};
      for (let platformName of _.union(Object.keys(inheritedSupportedOS || {}), Object.keys(ownSupportedOS))) {
        supportedOS[platformName] = _.extend({}, (inheritedSupportedOS || {})[platformName], ownSupportedOS[platformName]);
      }
      if(!_.isEqual(supportedOS, inheritedSupportedOS)) {
        extracted.supportedOS = supportedOS;
      }
    }
    let nested = extractKeys(payloadKey.subkeys, depth + 1, ancestors.concat([payloadKey]), supportedOS);
    if(nested.length > 0) {
      extracted.subkeys = nested;
    }
    keys.push(_.omit(extracted, _.isUndefined));
  }
  return keys;
}


/**
 * The OS versions something was introduced, deprecated, and removed in, by platform, and whether it only
 * applies to supervised devices there.
 *
 * `introduced: n/a` is kept rather than dropped: on a key, it is how Apple says the key does not exist on a
 * platform its payload does.  Versions are kept as strings, which cannot repair one YAML read as a number: an
 * unquoted 26.0 has already become 26 by the time it gets here.
 *
 * .mobileconfig manifests say `supervised: true`.  Declarations list the enrollment types they work in instead,
 * and one that lists neither device nor user enrollment needs a supervised device.  Their macOS and watchOS
 * entries never list device enrollment, though, even for declarations that work on any enrolled Mac, so
 * those two platforms are not read that way.
 *
 * @param  {Dictionary} supportedOS  Apple's supportedOS, e.g. {iOS: {introduced: '7.0', supervised: true, userenrollment: {...}}}
 * @returns {Dictionary|undefined}  e.g. {iOS: {introduced: '7.0', supervised: true}}
 */
function availabilityBySupportedOS(supportedOS) {
  if(!_.isObject(supportedOS)) {
    return undefined;
  }
  const PLATFORMS_WHOSE_DECLARATIONS_NEVER_LIST_DEVICE_ENROLLMENT = ['macOS', 'watchOS'];
  let availability = {};
  for (let platformName of Object.keys(supportedOS)) {
    let support = supportedOS[platformName] || {};
    let platformAvailability = _.mapValues(_.pick(support, ['introduced', 'deprecated', 'removed']), String);
    let enrollments = support['allowed-enrollments'];
    let declarationNeedsSupervision = _.isArray(enrollments) &&
      !_.contains(PLATFORMS_WHOSE_DECLARATIONS_NEVER_LIST_DEVICE_ENROLLMENT, platformName) &&
      _.intersection(enrollments, ['device', 'user']).length === 0;
    if(support.supervised === true || declarationNeedsSupervision) {
      platformAvailability.supervised = true;
    }
    if(!_.isEmpty(platformAvailability)) {
      availability[platformName] = platformAvailability;
    }
  }
  return _.isEmpty(availability) ? undefined : availability;
}


/**
 * List the platforms a payload is published for, noting when Apple has deprecated or removed it there.
 *
 * Apple marks a platform a payload does not apply to with `introduced: n/a` rather than leaving it out.
 *
 * @param  {Dictionary} doc
 * @returns {Array|undefined}  e.g. ['macOS (deprecated 26.0, removed 27.0)', 'iOS']
 */
function supportedPlatforms(doc) {
  let supportedOS = (doc.payload && doc.payload.supportedOS) || {};
  let platforms = [];
  for (let platformName of Object.keys(supportedOS)) {
    let support = supportedOS[platformName] || {};
    if(!support.introduced || support.introduced === 'n/a') {
      continue;
    }
    let lifecycle = _.compact([
      support.deprecated ? `deprecated ${support.deprecated}` : undefined,
      support.removed ? `removed ${support.removed}` : undefined,
    ]);
    platforms.push(lifecycle.length > 0 ? `${platformName} (${lifecycle.join(', ')})` : platformName);
  }
  return platforms.length > 0 ? platforms : undefined;
}


/**
 * List the platforms where Apple only accepts a payload on one MDM channel.
 *
 * .mobileconfig manifests say which channels a payload installs on.  Declarations list the scopes they apply in
 * instead, where "system" is the device channel.
 *
 * @param  {Dictionary} doc
 * @param  {String} channel  'user' or 'device'
 * @returns {Array|undefined}  e.g. ['macOS']
 */
function platformsOnlyOnChannel(doc, channel) {
  let supportedOS = (doc.payload && doc.payload.supportedOS) || {};
  let platforms = _.filter(Object.keys(supportedOS), (platformName)=>{
    let support = supportedOS[platformName] || {};
    if(!support.introduced || support.introduced === 'n/a') {
      return false;
    }
    let channels = _.isArray(support['allowed-scopes']) ?
      _.map(support['allowed-scopes'], (scope)=>{ return scope === 'system' ? 'device' : scope; }) :
      _.filter(['device', 'user'], (channelName)=>{ return support[`${channelName}channel`] === true; });
    return _.isEqual(channels, [channel]);
  });
  return platforms.length > 0 ? platforms : undefined;
}


/**
 * Decide whether a key needs a sentence of explanation, and produce it.
 *
 * Every gloss is a cost paid on every request, so this is deliberately narrow.  Two things qualify:
 *
 *   - A value format documented in prose.  ExcludedPaths is an `<array>` of `<string>`, which says nothing
 *     about entries being home-relative with a trailing slash -- the detail every model gets wrong.
 *   - A boolean whose documentation describes both branches.  Apple writes both out exactly when the false
 *     branch is not simply the absence of the true one, which is where a key name misleads: SHOWFULLNAME
 *     false shows a list of users, and no amount of staring at the name tells you that.
 *
 * Allowed-value lists and ranges are carried as structured fields instead, so they need no prose.
 *
 * @param  {Dictionary} payloadKey
 * @returns {String|undefined}
 */
function gloss(payloadKey) {
  let type = String(payloadKey.type || '');
  let content = String(payloadKey.content || '');
  if(!content) {
    return undefined;
  }

  const DOCUMENTS_A_VALUE_FORMAT = /relative to|trailing|must be|must include|separated by|e\.g\.|For example|in the form/i;
  const DESCRIBES_BOTH_BRANCHES = [/if\s+`?true/i, /if\s+`?false/i];

  if(/string|array/.test(type) && DOCUMENTS_A_VALUE_FORMAT.test(content)) {
    // Kept by sentence rather than by character count: the constraint is often in the second sentence, and
    // ExcludedPaths' trailing-slash rule is exactly the part a character cap cuts off.
    return sentencesMatching(content, DOCUMENTS_A_VALUE_FORMAT, 260);
  }
  if(/boolean/.test(type) && _.every(DESCRIBES_BOTH_BRANCHES, (branch)=>{ return branch.test(content); })) {
    return squash(content, 150);
  }
  return undefined;
}


/**
 * Describe a key in Apple's words, short enough to give every key of a payload one.
 *
 * The cap leaves room for a third sentence, because that is where Apple says a key reaches further than
 * its name: allowExplicitContent's first is about music and video from the iTunes Store, and its third
 * says explicit podcasts are hidden too.  Cut before it, the only key left that mentions podcasts is the
 * one that turns the Podcasts app off.
 *
 * A list of what each value means is kept whole however long the prose around it runs.  ratingMovies is
 * an integer from 0 to 1000, and the list saying 300 is PG-13 comes after two sentences of prose -- cut
 * to length along with them, it is the part that goes, and nothing else says which number is which.
 *
 * @param  {Dictionary} payloadKey
 * @param  {Array} siblingKeyNames
 * @returns {String|undefined}
 */
function describe(payloadKey, siblingKeyNames) {
  let content = String(payloadKey.content || '');
  if(!content) {
    return undefined;
  }

  // com.apple.applicationaccess has ~210 keys, and at this length it renders to ~42KB.
  const MAX_LENGTH = 300;
  const MAX_VALUE_MEANING_LENGTH = 150;
  // "- `300`: PG-13", "* `random`: Choose a parent at random.", "- `1` or `1.5`: Enables...",
  // "- `AlwaysOn` - automatic downloads are always enabled."
  const VALUE_BULLET = /^\s*[-*]\s+(\S+(?:\s+or\s+\S+)*)(?::|\s+[-–—])\s+(\S.*)$/;

  let lines = content.split('\n');
  let firstBulletIdx = _.findIndex(lines, (line)=>{ return VALUE_BULLET.test(line); });
  let lastBulletIdx = _.findLastIndex(lines, (line)=>{ return VALUE_BULLET.test(line); });
  let listLines = firstBulletIdx === -1 ? [] : _.filter(lines.slice(firstBulletIdx, lastBulletIdx + 1), (line)=>{ return line.trim() !== ''; });
  // Anything else between the first bullet and the last makes this prose with bullets in it, not a list of values.
  if(listLines.length < 2 || !_.every(listLines, (line)=>{ return VALUE_BULLET.test(line); })) {
    return wholeSentences(content, MAX_LENGTH, siblingKeyNames);
  }

  let proseBeforeList = lines.slice(0, firstBulletIdx).join('\n').trim();
  let proseAfterList = lines.slice(lastBulletIdx + 1).join('\n').trim();
  // Not Apple's dashes: flattened onto one line, "300: PG-13 - 200: PG" can be read as pairing PG-13 with 200.
  let valueMeanings = _.map(listLines, (line)=>{
    let [, value, meaning] = line.match(VALUE_BULLET);
    return `${value}=${wholeSentences(meaning, MAX_VALUE_MEANING_LENGTH, siblingKeyNames).replace(/\.$/, '')}`;
  });
  return squash(_.compact([
    proseBeforeList ? wholeSentences(proseBeforeList, MAX_LENGTH, siblingKeyNames) : undefined,
    `${valueMeanings.join('; ')}.`,
    proseAfterList ? wholeSentences(proseAfterList, MAX_LENGTH, siblingKeyNames) : undefined,
  ]).join(' '), Number.MAX_SAFE_INTEGER);
}


/**
 * Join the sentences of `content` that match `regExp`, up to `maxLength`.
 *
 * @param  {String} content
 * @param  {RegExp} regExp
 * @param  {Number} maxLength
 * @returns {String}
 */
function sentencesMatching(content, regExp, maxLength) {
  let sentences = squash(content, Number.MAX_SAFE_INTEGER).split(/(?<=\.)\s+/);
  let kept = [];
  for (let sentence of sentences) {
    if(regExp.test(sentence)) {
      kept.push(sentence.trim());
    }
    if(kept.join(' ').length > maxLength) {
      break;
    }
  }
  return squash((kept.length > 0 ? kept : [_.first(sentences)]).join(' '), maxLength);
}


/**
 * Keep the leading sentences of `content` that fit in `maxLength`, dropping the first one that does not
 * rather than cutting it.
 *
 * A description cut mid-sentence can say something the full text does not.  minLength's "This value is
 * independent of the value for minComplexChars" became "This value is independent of the value for…",
 * which reads as independent of every other key, and the generator stopped adding forcePIN alongside it.
 * Only a first sentence that is too long on its own is cut, since dropping it would leave nothing.
 *
 * A later sentence naming a sibling key is kept too, up to twice `maxLength`, because that is where Apple
 * writes dependencies: enforcedSoftwareUpdateDelay's third sentence says forceDelayedSoftwareUpdates uses
 * its value, and without it the generator set the delay and left the switch that enables it unset.
 *
 * @param  {String} content
 * @param  {Number} maxLength
 * @param  {Array} siblingKeyNames
 * @returns {String}
 */
function wholeSentences(content, maxLength, siblingKeyNames) {
  let sentences = squash(content, Number.MAX_SAFE_INTEGER).split(/(?<=\.)\s+/);
  let kept = [_.first(sentences)];
  let idx = 1;
  for (; idx < sentences.length; idx++) {
    if(kept.concat(sentences[idx]).join(' ').length > maxLength) {
      break;
    }
    kept.push(sentences[idx]);
  }
  for (let sentence of sentences.slice(idx)) {
    let namesASibling = _.any(siblingKeyNames || [], (keyName)=>{ return new RegExp(`\\b${_.escapeRegExp(keyName)}\\b`).test(sentence); });
    if(namesASibling && kept.concat(sentence).join(' ').length <= maxLength * 2) {
      kept.push(sentence);
    }
  }
  return squash(kept.join(' '), kept.length === 1 ? maxLength : maxLength * 2);
}


/**
 * Collapse whitespace and backticks, and cut to `maxLength` on a word boundary.
 *
 * @param  {String} str
 * @param  {Number} maxLength
 * @returns {String}
 */
function squash(str, maxLength) {
  let squashed = String(str).replace(/`/g, '').replace(/\s+/g, ' ').trim();
  if(squashed.length <= maxLength) {
    return squashed;
  }
  return squashed.slice(0, maxLength).replace(/\s+\S*$/, '') + '…';
}


/**
 * Count keys in a tree, for the log line.
 *
 * @param  {Array} keys
 * @returns {Number}
 */
function countKeys(keys) {
  return _.reduce(keys, (total, key)=>{ return total + 1 + (key.subkeys ? countKeys(key.subkeys) : 0); }, 0);
}
