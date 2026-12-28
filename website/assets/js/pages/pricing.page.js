parasails.registerPage('pricing', {
  //  ╦╔╗╔╦╔╦╗╦╔═╗╦    ╔═╗╔╦╗╔═╗╔╦╗╔═╗
  //  ║║║║║ ║ ║╠═╣║    ╚═╗ ║ ╠═╣ ║ ║╣
  //  ╩╝╚╝╩ ╩ ╩╩ ╩╩═╝  ╚═╝ ╩ ╩ ╩ ╩ ╚═╝
  data: {
    modal: '',
    selectedFeature: undefined,
    showExpandedTable: false,
  },

  //  ╦  ╦╔═╗╔═╗╔═╗╦ ╦╔═╗╦  ╔═╗
  //  ║  ║╠╣ ║╣ ║  ╚╦╝║  ║  ║╣
  //  ╩═╝╩╚  ╚═╝╚═╝ ╩ ╚═╝╩═╝╚═╝
  beforeMount: function() {
    //...
  },
  mounted: async function(){
    // Tooltips for desktop users are opened by a user hovering their cursor over them.
    $('[data-toggle="tooltip"]').tooltip({
      container: '#pricing',
      trigger: 'hover',
    });
  },

  //  ╦╔╗╔╔╦╗╔═╗╦═╗╔═╗╔═╗╔╦╗╦╔═╗╔╗╔╔═╗
  //  ║║║║ ║ ║╣ ╠╦╝╠═╣║   ║ ║║ ║║║║╚═╗
  //  ╩╝╚╝ ╩ ╚═╝╩╚═╩ ╩╚═╝ ╩ ╩╚═╝╝╚╝╚═╝
  methods: {
    clickOpenMobileTooltip: function(feature){
      this.selectedFeature = feature;
      this.modal = 'mobileTooltip';
    },
    clickToggleFeatureTable: async function() {
      // max-height can't animate to or from "none", so pin it to pixel values on each side of the toggle.
      let tableBody = this.$el.querySelector('[purpose="features-table-body"]');
      if(!this.showExpandedTable) {
        tableBody.style.maxHeight = tableBody.offsetHeight + 'px';
        this.showExpandedTable = true;
        await this.$nextTick();
        tableBody.style.maxHeight = tableBody.scrollHeight + 'px';
        setTimeout(()=>{
          if(this.showExpandedTable) {
            tableBody.style.maxHeight = 'none';
          }
        }, 750);
      } else {
        tableBody.style.maxHeight = tableBody.scrollHeight + 'px';
        void tableBody.offsetHeight;// Forces a reflow so the browser starts the transition from the full height.
        this.showExpandedTable = false;
        await this.$nextTick();
        tableBody.style.maxHeight = '';
        // Collapsing pulls the button far up the page, so bring the table back into view.
        $('html, body').animate({scrollTop: $('#all-features').offset().top - 40}, 700, 'swing');
      }
    },
    clickScrollToFeatureTable: function() {
      // A slow scroll (not a jump) lets visitors see the sections they pass on the way down.
      let targetTop = $('#all-features').offset().top - 40;
      if(window.matchMedia('(prefers-reduced-motion: reduce)').matches) {
        window.scrollTo(0, targetTop);
      } else {
        $('html, body').animate({scrollTop: targetTop}, 1200, 'swing');
      }
    },
    closeModal: function() {
      this.selectedFeature = undefined;
      this.modal = '';
    }
  }
});
