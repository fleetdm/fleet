parasails.registerPage('hardware-index', {
  //  ╦╔╗╔╦╔╦╗╦╔═╗╦    ╔═╗╔╦╗╔═╗╔╦╗╔═╗
  //  ║║║║║ ║ ║╠═╣║    ╚═╗ ║ ╠═╣ ║ ║╣
  //  ╩╝╚╝╩ ╩ ╩╩ ╩╩═╝  ╚═╝ ╩ ╩ ╩ ╩ ╚═╝
  data: {
    query: '',
    selectedLetter: '',
    debugMode: false,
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
    // Prototype: debug mode (red review tags and placeholders) is remembered per browser and applies to every hardware page.
    try {
      this.debugMode = window.localStorage.getItem('hardwareDebugMode') === 'on';
    } catch (unusedErr) { /* Storage can be blocked; debug mode just starts off. */ }
    document.documentElement.classList.toggle('hardware-debug', this.debugMode);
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

    clickToggleDebugMode: function() {
      this.debugMode = !this.debugMode;
      document.documentElement.classList.toggle('hardware-debug', this.debugMode);
      try {
        window.localStorage.setItem('hardwareDebugMode', this.debugMode ? 'on' : 'off');
      } catch (unusedErr) { /* Storage can be blocked; the toggle still works on this page. */ }
    },

    clickLetter: function(letter) {
      this.selectedLetter = letter;
      window.history.replaceState({}, '', '#letter-' + letter);
    },
  }
});
