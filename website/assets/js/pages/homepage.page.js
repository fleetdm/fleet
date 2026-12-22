parasails.registerPage('homepage', {
  //  ╦╔╗╔╦╔╦╗╦╔═╗╦    ╔═╗╔╦╗╔═╗╔╦╗╔═╗
  //  ║║║║║ ║ ║╠═╣║    ╚═╗ ║ ╠═╣ ║ ║╣
  //  ╩╝╚╝╩ ╩ ╩╩ ╩╩═╝  ╚═╝ ╩ ╩ ╩ ╩ ╚═╝
  data: {
    modal: undefined,
    quotesWithVideoLinks: [],
    // For the hero "Get a demo" email form
    syncing: false,
    heroFormData: {
      submittedFromPage: '/',

      // Calculated attribution metrics
      attribution: {
        maxScrollPositionOnPage: 0,
        timeOnPage: 0,
        primaryBuyingSituation: ''
      }
    },
    heroFormErrors: {},
    heroCloudError: '',
    heroFormRules: {
      emailAddress: {isEmail: true, required: true},
    },

    // For the newsletter signup form. Separate syncing state, so submitting one form doesn't spin the other's button.
    newsletterSyncing: false,
    newsletterFormData: {},
    newsletterFormErrors: {},
    newsletterCloudError: '',
    newsletterCloudSuccess: false,
    newsletterSuccessTimeout: undefined,
    newsletterFormRules: {
      emailAddress: {isEmail: true, required: true},
    },

    // For the testimonials veil
    testimonialsVisibleHeight: 600,
    testimonialsHeightIncrement: 560,// « Roughly one to two rows of cards.
    allTestimonialsVisible: false,
    animationDelayInMs: 2000,
    // For MDM comparison table
    comparisonModeForIt: 'intune',
    comparisonModeFriendlyNames: {
      intune: 'Intune',
      jamf: 'Jamf Pro',
      omnissa: 'Workspace ONE',
      ivanti: 'Ivanti',
      tanium: 'Tanium',
      ansible: 'Ansible',
      puppet: 'Puppet',
      chef: 'Chef',
      rapid: 'Rapid 7',
      crowdstrike: 'Crowdstrike',
      qualys: 'Qualys',
      tenable: 'Tenable',
      defender: 'Defender',
      patchmypc: 'PatchMyPC',
    }
  },

  //  ╦  ╦╔═╗╔═╗╔═╗╦ ╦╔═╗╦  ╔═╗
  //  ║  ║╠╣ ║╣ ║  ╚╦╝║  ║  ║╣
  //  ╩═╝╩╚  ╚═╝╚═╝ ╩ ╚═╝╩═╝╚═╝
  beforeMount: function() {
    if(window.location.hash === '#unsubscribed'){
      this.modal = 'unsubscribed';
      window.location.hash = '';
    }
    for(let quote of this.testimonialsWithVideoLinks) {
      this.quotesWithVideoLinks.push({
        modalId: _.kebabCase(quote.quoteAuthorName),
        embedId: quote.videoIdForEmbed,
      });
    }
  },
  mounted: async function() {
    this.animateTicker('bottom-cta-ticker-option');
    $('[data-toggle="tooltip"]').tooltip({
      container: '#homepage',
      trigger: 'hover focus',
    });
    // If every testimonial already fits, skip the veil and the "Show more" button.
    let masonry = this.$el.querySelector('[purpose="testimonials-masonry"]');
    if(masonry && masonry.scrollHeight <= this.testimonialsVisibleHeight) {
      this.allTestimonialsVisible = true;
    }
    // Vue replaces the page's DOM on mount, so a browser that already tried the /#newsletter jump (e.g. Firefox) can be left at the top.
    if(window.location.hash === '#newsletter') {
      this.$el.querySelector('#newsletter').scrollIntoView();
    }

    // Register (throttled) scroll listener to track scroll depth
    let isScrollTrackingThrottled = false;
    addEventListener('scroll', () => {
      if (isScrollTrackingThrottled) {
        return;
      }
      isScrollTrackingThrottled = true;
      this.recalculateMaxScrollDepth();
      setTimeout(() => { isScrollTrackingThrottled = false; }, 500);
    });
    this.recalculateMaxScrollDepth(); // Calculate initial, in case user lands part-way through the page

    // Track time-on-page
    let pageTimerId = this.startPageTimer();
    addEventListener('visibilitychange', () => {
      clearInterval(pageTimerId);
      if (!document.hidden) {
        pageTimerId = this.startPageTimer();
      }
    });
    // Pull primaryBuyingSituation from page attributes
    this.heroFormData.attribution.primaryBuyingSituation = this.primaryBuyingSituation;
  },

  //  ╦╔╗╔╔╦╗╔═╗╦═╗╔═╗╔═╗╔╦╗╦╔═╗╔╗╔╔═╗
  //  ║║║║ ║ ║╣ ╠╦╝╠═╣║   ║ ║║ ║║║║╚═╗
  //  ╩╝╚╝ ╩ ╚═╝╩╚═╩ ╩╚═╝ ╩ ╩╚═╝╝╚╝╚═╝
  methods: {
    submittedHeroEmailForm: async function(report) {
      // Same tracking and routing as the <demo-request-form> component. The visitor only gave a work email, so the server's enrichment fills in the rest.
      this.syncing = true;
      if(typeof window.lintrk !== 'undefined') { window.lintrk('track', { conversion_id: 18587089 }); }// eslint-disable-line camelcase
      if(report.icp){
        if(typeof gtag !== 'undefined'){ gtag('event','fleet_website__contact_forms__demo__icp'); }
        window.uetq = window.uetq || [];
        window.uetq.push('event', 'fleet_website__contact_forms__demo__icp', {});
        if(typeof window.lintrk !== 'undefined') { window.lintrk('track', { conversion_id: 27493081 }); } // eslint-disable-line camelcase
      } else {
        if(typeof gtag !== 'undefined'){ gtag('event','fleet_website__contact_forms__demo'); }
      }
      if(typeof gtag !== 'undefined'){
        gtag('event', 'conversion', {
          'send_to': 'AW-10788733823/aNrhCNSYrPobEP-GvJgo',
          'value': 1.0,
          'currency': 'USD'
        });
      }//ﬁ
      if(typeof qualified !== 'undefined') {
        qualified('saveFormData', { email: this.heroFormData.emailAddress });
        qualified('showFormExperience', 'experience-1772126772950');
      }
      this.goto(report.eventUrl);
    },
    submittedNewsletterForm: function() {
      this.newsletterCloudSuccess = true;
      this.newsletterFormData = {};
      clearTimeout(this.newsletterSuccessTimeout);
      this.newsletterSuccessTimeout = setTimeout(()=>{
        this.newsletterCloudSuccess = false;
      }, 10000);
    },
    animateTicker: function(tickerOptionPurpose) {
      let tickerOptionSelector = `[purpose="${tickerOptionPurpose}"]`;
      setInterval(()=>{
        let currentTickerOption = $(`${tickerOptionSelector}.visible`);
        if (currentTickerOption.length === 0) {
          $(tickerOptionSelector).first().addClass('visible');
          return;
        }
        // [?]:https://api.jquery.com/nextAll/#nextAll-selector
        let nextTickerOption = currentTickerOption.nextAll(tickerOptionSelector).first();
        // If we've reached the end of the list, pick the first option to be the next ticker option
        if (nextTickerOption.length === 0) {
          nextTickerOption = $(tickerOptionSelector).first();
        }
        currentTickerOption.removeClass('visible').addClass('animating-out');
        nextTickerOption.addClass('visible');
        setTimeout(()=>{
          currentTickerOption.removeClass('animating-out');
        }, 1000);
      }, this.animationDelayInMs);
    },
    clickShowMoreTestimonials: function() {
      // Measured on each click, since the masonry's height changes with the viewport width.
      let fullHeight = this.$el.querySelector('[purpose="testimonials-masonry"]').scrollHeight;
      let nextHeight = this.testimonialsVisibleHeight + this.testimonialsHeightIncrement;
      if(nextHeight >= fullHeight) {
        // Animate to the full height first, then drop the max-height so later resizes can't clip cards.
        this.testimonialsVisibleHeight = fullHeight;
        setTimeout(()=>{
          this.allTestimonialsVisible = true;
        }, 400);
      } else {
        this.testimonialsVisibleHeight = nextHeight;
      }
    },
    clickOpenVideoModal: function(modalName) {
      this.modal = _.kebabCase(modalName);
    },
    clickSwitchComparisonTableColumn: async function(option){
      this.comparisonModeForIt = option;
      await setTimeout(()=>{
        $('[data-toggle="tooltip"]').tooltip({
          container: '#homepage',
          trigger: 'hover focus',
        });
      }, 250);
    },
    closeModal: function() {
      this.modal = undefined;
    },
    recalculateMaxScrollDepth: function() {
      const currentScrollPx = window.scrollY;
      const viewportHeightPx = window.innerHeight;
      const totalHeightPx = document.documentElement.scrollHeight; // The total scroll height of the page, in px

      const scrollPercent = ((currentScrollPx + viewportHeightPx) / totalHeightPx) * 100;
      this.heroFormData.attribution.maxScrollPositionOnPage = Math.floor(Math.max(scrollPercent, this.heroFormData.attribution.maxScrollPositionOnPage));
    },
    startPageTimer: function () {
      return setInterval(() => {
        this.heroFormData.attribution.timeOnPage++;
      }, 1000);
    }
  }
});
