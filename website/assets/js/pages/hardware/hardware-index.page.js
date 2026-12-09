parasails.registerPage('hardware-index', {
  //  ╦╔╗╔╦╔╦╗╦╔═╗╦    ╔═╗╔╦╗╔═╗╔╦╗╔═╗
  //  ║║║║║ ║ ║╠═╣║    ╚═╗ ║ ╠═╣ ║ ║╣
  //  ╩╝╚╝╩ ╩ ╩╩ ╩╩═╝  ╚═╝ ╩ ╩ ╩ ╩ ╚═╝
  data: {
    searchQuery: '',
    selectedLetter: '',
  },

  computed: {
    searchResults: function() {
      let searchTerms = this.searchQuery.trim().toLowerCase().split(/\s+/).filter((searchTerm)=>searchTerm);
      if (!searchTerms.length) {
        return [];
      }
      // Keep the index order (types, makers, then lines), but within each kind put names that start with the first term first (so "tablet" shows Tablets before Rugged tablets).
      let kindsInDisplayOrder = ['Type', 'Maker', 'Product line'];
      return this.searchIndex
      .map((searchEntry, positionInIndex)=>({ searchEntry, positionInIndex }))
      .filter(({searchEntry})=>searchTerms.every((searchTerm)=>searchEntry.searchableText.includes(searchTerm)))
      .sort((match, otherMatch)=>(kindsInDisplayOrder.indexOf(match.searchEntry.kind) - kindsInDisplayOrder.indexOf(otherMatch.searchEntry.kind)) || (Number(!_.startsWith(match.searchEntry.label.toLowerCase(), searchTerms[0])) - Number(!_.startsWith(otherMatch.searchEntry.label.toLowerCase(), searchTerms[0]))) || (match.positionInIndex - otherMatch.positionInIndex))
      .slice(0, 12)
      .map(({searchEntry})=>searchEntry);
    },
  },

  //  ╦  ╦╔═╗╔═╗╔═╗╦ ╦╔═╗╦  ╔═╗
  //  ║  ║╠╣ ║╣ ║  ╚╦╝║  ║  ║╣
  //  ╩═╝╩╚  ╚═╝╚═╝ ╩ ╚═╝╩═╝╚═╝
  beforeMount: function() {
    let letterFromHash = window.location.hash.replace('#letter-', '');
    this.selectedLetter = this.firstLettersOfMakers.includes(letterFromHash) ? letterFromHash : this.firstLettersOfMakers[0];
  },
  mounted: async function() {
    //…
  },

  //  ╦╔╗╔╔╦╗╔═╗╦═╗╔═╗╔═╗╔╦╗╦╔═╗╔╗╔╔═╗
  //  ║║║║ ║ ║╣ ╠╦╝╠═╣║   ║ ║║ ║║║║╚═╗
  //  ╩╝╚╝ ╩ ╚═╝╩╚═╩ ╩╚═╝ ╩ ╩╚═╝╝╚╝╚═╝
  methods: {

    clickLetter: function(letter) {
      this.selectedLetter = letter;
      window.history.replaceState({}, '', '#letter-' + letter);
    },
  }
});
