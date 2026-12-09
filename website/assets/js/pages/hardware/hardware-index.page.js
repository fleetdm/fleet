parasails.registerPage('hardware-index', {
  //  ╦╔╗╔╦╔╦╗╦╔═╗╦    ╔═╗╔╦╗╔═╗╔╦╗╔═╗
  //  ║║║║║ ║ ║╠═╣║    ╚═╗ ║ ╠═╣ ║ ║╣
  //  ╩╝╚╝╩ ╩ ╩╩ ╩╩═╝  ╚═╝ ╩ ╩ ╩ ╩ ╚═╝
  data: {
    query: '',
    selectedLetter: '',
  },

  computed: {
    results: function() {
      let terms = this.query.trim().toLowerCase().split(/\s+/).filter((term)=>term);
      if (!terms.length) {
        return [];
      }
      // Keep the index order (types, makers, then lines), but within each kind put names that start with the first term first (so "tablet" shows Tablets before Rugged tablets).
      let kinds = ['Type', 'Maker', 'Product line'];
      return this.searchIndex
      .map((entry, index)=>({ entry, index }))
      .filter(({entry})=>terms.every((term)=>entry.text.includes(term)))
      .sort((a, b)=>(kinds.indexOf(a.entry.kind) - kinds.indexOf(b.entry.kind)) || (Number(!_.startsWith(a.entry.label.toLowerCase(), terms[0])) - Number(!_.startsWith(b.entry.label.toLowerCase(), terms[0]))) || (a.index - b.index))
      .slice(0, 12)
      .map(({entry})=>entry);
    },
  },

  //  ╦  ╦╔═╗╔═╗╔═╗╦ ╦╔═╗╦  ╔═╗
  //  ║  ║╠╣ ║╣ ║  ╚╦╝║  ║  ║╣
  //  ╩═╝╩╚  ╚═╝╚═╝ ╩ ╚═╝╩═╝╚═╝
  beforeMount: function() {
    let letterFromHash = window.location.hash.replace('#letter-', '');
    this.selectedLetter = this.letters.includes(letterFromHash) ? letterFromHash : this.letters[0];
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
