module.exports = {


  friendlyName: 'Add ADMX data defaults to Windows profile',


  description: 'Add a <data> element, set to its Group Policy default, for each element an enabled ADMX-backed policy in a generated Windows CSP profile leaves out.',


  extendedDescription:
`Windows needs a <data> element for every element of an enabled ADMX-backed policy, optional ones included, and
rejects the policy with a 500 without one: Firefox's HomepageURL fails without HomepageLocked.  A request names the
values the admin cares about, so the rest are set to the value the Group Policy editor starts each one at, which is
what enabling the policy there writes.  An element with no such value -- a required text box, a drop-down without a
default item -- can only come from the request, so its absence is reported rather than filled.`,


  inputs: {

    profile: {
      type: 'string',
      required: true,
      description: 'The generated Windows CSP profile.'
    },

  },


  exits: {

    success: {
      outputFriendlyName: 'Profile with ADMX data defaults',
      outputDescription: '{profile, deliveryNotes: [sentence]}',
      outputType: 'ref',
    },

  },


  fn: async function ({profile}) {

    let path = require('path');
    let schemaDir = path.resolve(sails.config.appPath, 'profile-generator/schema');
    let nodes = require(path.join(schemaDir, 'windows-csp-nodes.json')).nodes.concat(require(path.join(schemaDir, 'windows-admx-templates.json')).nodes);
    // A policy takes the same elements in either scope, so the scope is left out of the comparison.
    let comparableLocUri = (locUri)=>{ return String(locUri).trim().replace(/^\.\/(?:Device|User)\/Vendor\//i, './Vendor/').toLowerCase(); };
    let nodesByLocUri = _.indexBy(_.filter(nodes, (node)=>{ return !_.isEmpty(node.admxElements); }), (node)=>{ return comparableLocUri(node.locUri); });
    let escapeXml = (text)=>{ return String(text).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;'); };

    let defaultsSet = [];
    let elementsWithoutADefault = [];
    let profileWithDefaults = String(profile).replace(/<Item\b[^>]*>[\s\S]*?<\/Item\s*>/g, (item)=>{
      let locUri = (item.match(/<LocURI\b[^>]*>\s*([\s\S]*?)\s*<\/LocURI\s*>/) || [])[1] || '';
      let node = nodesByLocUri[comparableLocUri(locUri)];
      if(!node) {
        return item;
      }
      return item.replace(/(<Data\b[^>]*>)([\s\S]*?)(<\/Data\s*>)/, (dataElement, openingTag, data, closingTag)=>{
        let cdata = data.match(/^(\s*<!\[CDATA\[)([\s\S]*?)(\s*\]\]>\s*)$/);
        let fragment = cdata ? cdata[2] : data.replace(/&lt;/g, '<').replace(/&gt;/g, '>').replace(/&quot;/g, '"').replace(/&apos;/g, '\'').replace(/&amp;/g, '&');
        if(!/<enabled\s*\/>/i.test(fragment)) {
          return dataElement;
        }
        let dataIdsGiven = _.compact(_.map(fragment.match(/<data\b(?:[^>"']|"[^"]*"|'[^']*')*>/gi) || [], (given)=>{
          let idMatch = given.match(/\sid\s*=\s*(?:"([^"]*)"|'([^']*)')/i) || [];
          return idMatch[1] || idMatch[2];
        }));
        // A fragment with an id the policy doesn't define fails whatever is added, and is already noted.
        if(_.difference(dataIdsGiven, _.pluck(node.admxElements, 'id')).length > 0) {
          return dataElement;
        }
        let policyName = locUri.split('/').slice(-2).join('/');
        let added = '';
        for (let element of node.admxElements) {
          if(_.contains(dataIdsGiven, element.id)) {
            continue;
          }
          if(element.defaultValue === undefined) {
            elementsWithoutADefault.push(`${policyName}: ${element.id}`);
            continue;
          }
          added += `<data id="${element.id}" value="${escapeXml(element.defaultValue)}"/>`;
          defaultsSet.push({element, value: element.defaultValue});
        }
        if(!added) {
          return dataElement;
        }
        if(cdata) {
          return openingTag + cdata[1] + cdata[2] + added + cdata[3] + closingTag;
        }
        // Outside CDATA the fragment's markup is escaped, so what is added to it is escaped once more.
        let trailingSpace = data.match(/\s*$/)[0];
        return openingTag + data.slice(0, data.length - trailingSpace.length) + added.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;') + trailingSpace + closingTag;
      });
    });

    let deliveryNotes = [];
    // An unchecked box and an empty value change nothing, so only defaults that set something are named.
    let defaultsThatSetSomething = _.uniq(_.map(_.filter(defaultsSet, ({element, value})=>{
      return value !== '' && !(element.type === 'boolean' && value === 'false');
    }), ({element, value})=>{
      let item = element.type === 'enum' ? _.find(element.items, {value}) : undefined;
      return `${element.id} = ${item && item.label ? item.label : value}`;
    }));
    if(defaultsThatSetSomething.length > 1) {
      deliveryNotes.push(`Windows rejects an ADMX policy that leaves out any of its values, so the ones not asked for are set to their Group Policy defaults: ${defaultsThatSetSomething.join(', ')}.`);
    } else if(defaultsThatSetSomething.length === 1) {
      deliveryNotes.push(`Windows rejects an ADMX policy that leaves out any of its values, so the one not asked for is set to its Group Policy default: ${defaultsThatSetSomething[0]}.`);
    }
    elementsWithoutADefault = _.uniq(elementsWithoutADefault);
    if(elementsWithoutADefault.length > 0) {
      deliveryNotes.push(`Add the <data> element${elementsWithoutADefault.length > 1 ? 's' : ''} ${elementsWithoutADefault.join(', ')}: ${elementsWithoutADefault.length > 1 ? 'they have' : 'it has'} no default, and the device rejects an ADMX policy that leaves one out.`);
    }

    return { profile: profileWithDefaults, deliveryNotes };

  }


};
