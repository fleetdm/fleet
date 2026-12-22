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
    },
    heroFormErrors: {},
    heroCloudError: '',
    heroEmailFocused: false,
    // The question above the form. One wording is picked per page load, in beforeMount.
    heroWording: 'compare',
    heroWordings: {
      compare: 'Want to see how Fleet compares to',
      replace: 'Thinking about replacing',
    },
    heroTool: '',// « The visitor's own choice: '', 'other', or one of the comparisonTools.
    browsingHeroTools: false,
    reminderDismissed: false,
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
    comparisonTools: ['intune', 'jamf', 'omnissa', 'ivanti', 'patchmypc'],
    comparisonModeForIt: 'intune',
    selectedTools: [],
    showPinnedDemo: false,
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
    },
    // From testimonials.yml. No published quote names Ivanti or PatchMyPC, so those two match what each tool does.
    comparisonQuotes: {
      intune: {
        quote: 'I’m spending about 20 hours a week less on managing PCs than I was with Intune.',
        name: 'Mason Peressini',
        title: 'IT Manager and CPE, Reed College',
        image: 'mason-peressini-120x120@2x.png',
      },
      jamf: {
        quote: 'Thanks for a great run Jamf... Foursquare has officially completed the migration to Fleet as our new device management platform.',
        name: 'Mike Meyer',
        title: 'Senior systems engineer & Technical lead, Foursquare',
        image: 'mike-meyer-120x120@2x.png',
      },
      omnissa: {
        quote: 'This is not just production osquery, but actually a way bigger opportunity than even something like Airwatch or Jamf.',
        name: 'Eric Tan',
        title: 'CIO & CSO, Flock Safety',
        image: 'testimonial-author-eric-tan-99x99@2x.png',
      },
      ivanti: {
        quote: 'Fleet enabled us to consolidate our patchwork of endpoint tools with a single platform, eliminating complexity and cutting licensing costs.',
        name: 'Dan Jackson',
        title: 'Sr Manager Systems Engineering, Fastly',
        image: 'dan-jackson-120x120@2x.png',
      },
      patchmypc: {
        quote: 'I was surprised at just how quickly a patch policy could be created and deployed.',
        name: 'Brian LaShomb',
        title: 'Senior Client Platform Engineer, Epic Games',
        image: 'testimonial-author-brian-lashomb-100x100@2x.png',
      },
    },
  },

  computed: {
    heroToolName: function() {
      // Never name a tool in someone's request that they didn't pick.
      let isWritingEmail = this.heroEmailFocused || this.heroFormData.emailAddress;
      if(this.heroTool === 'other' || (!this.heroTool && isWritingEmail)) {
        return 'what you use now';
      }
      return this.comparisonModeFriendlyNames[this.comparisonModeForIt];
    },
    hasUnfinishedRequest: function() {
      return !!this.heroFormData.emailAddress && !this.reminderDismissed && !this.syncing;
    },
    selectedToolsMessage: function() {
      if(this.selectedTools.length > 2) {
        return 'Compare the tools you selected.';
      }
      return `Compare with ${this.selectedTools.map((tool)=>this.comparisonModeFriendlyNames[tool]).join(' and ')}.`;
    },
  },
  watch: {
    'heroFormData.emailAddress': function() {
      this.reminderDismissed = false;
    },
    heroToolName: function() {
      // The question is centered, so a longer or shorter name would make it jump. Glide it instead.
      if(window.matchMedia('(prefers-reduced-motion: reduce)').matches) {
        return;
      }
      let previousLeft = this.$refs.heroQuestionLead.getBoundingClientRect().left;
      this.$nextTick(()=>{
        let distance = previousLeft - this.$refs.heroQuestionLead.getBoundingClientRect().left;
        if(distance) {
          this.$refs.heroQuestion.animate([{transform: `translateX(${distance}px)`}, {transform: 'none'}], {duration: 420, easing: 'cubic-bezier(0.16, 1, 0.3, 1)'});
        }
      });
    },
  },

  //  ╦  ╦╔═╗╔═╗╔═╗╦ ╦╔═╗╦  ╔═╗
  //  ║  ║╠╣ ║╣ ║  ╚╦╝║  ║  ║╣
  //  ╩═╝╩╚  ╚═╝╚═╝ ╩ ╚═╝╩═╝╚═╝
  beforeMount: function() {
    this.comparisonModeForIt = _.sample(this.comparisonTools);
    this.heroWording = _.sample(_.keys(this.heroWordings));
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
    this.comparisonTimer = setInterval(this.rotateSuggestion, 3500);
    window.addEventListener('scroll', this.updatePinnedDemo, {passive: true});
    window.addEventListener('resize', this.updatePinnedDemo);
    window.addEventListener('keydown', this.handleReminderKeydown);
    this.demoObserver = new window.ResizeObserver(this.updatePinnedDemo);
    this.demoObserver.observe(this.$el);
    this.updatePinnedDemo();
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
  },

  //  ╦╔╗╔╔╦╗╔═╗╦═╗╔═╗╔═╗╔╦╗╦╔═╗╔╗╔╔═╗
  //  ║║║║ ║ ║╣ ╠╦╝╠═╣║   ║ ║║ ║║║║╚═╗
  //  ╩╝╚╝ ╩ ╚═╝╩╚═╩ ╩╚═╝ ╩ ╩╚═╝╝╚╝╚═╝
  beforeDestroy: function() {
    clearInterval(this.comparisonTimer);
    window.removeEventListener('scroll', this.updatePinnedDemo);
    window.removeEventListener('resize', this.updatePinnedDemo);
    window.removeEventListener('keydown', this.handleReminderKeydown);
    this.demoObserver.disconnect();
  },
  methods: {
    rotateSuggestion: function() {
      let question = this.$refs.heroQuestion;
      if (document.hidden || window.matchMedia('(prefers-reduced-motion: reduce)').matches || this.heroFormData.emailAddress || question.matches(':hover') || question.parentElement.matches(':focus-within')) {
        return;
      }
      let bounds = question.getBoundingClientRect();
      if (bounds.top < 0 || bounds.bottom > window.innerHeight || this.$refs.comparisonDemo.getBoundingClientRect().top < window.innerHeight) {
        return;
      }
      let next = this.comparisonTools.indexOf(this.comparisonModeForIt) + 1;
      this.comparisonModeForIt = this.comparisonTools[next % this.comparisonTools.length];
    },
    changeHeroTool: function() {
      if(this.heroTool === 'other') {
        clearInterval(this.comparisonTimer);
      } else {
        this.clickSwitchComparisonTableColumn(this.heroTool);
        if(!this.browsingHeroTools) {
          this.scrollToComparison();
        }
      }
    },
    handleHeroToolKeydown: function(event) {
      // A closed native select can fire change on every keystroke. Wait for Enter before leaving the hero.
      this.browsingHeroTools = ['ArrowUp', 'ArrowDown', 'Home', 'End', 'PageUp', 'PageDown'].includes(event.key) || (event.key.length === 1 && event.key !== ' ');
      let isMenuOpen = window.CSS.supports('selector(:open)') && event.target.matches(':open');
      if(event.key === 'Enter' && !isMenuOpen && this.comparisonTools.includes(this.heroTool)) {
        event.preventDefault();
        this.scrollToComparison();
      }
    },
    scrollToComparison: function() {
      let comparison = this.$refs.comparisonDemo;
      comparison.focus({preventScroll: true});
      comparison.scrollIntoView({behavior: window.matchMedia('(prefers-reduced-motion: reduce)').matches ? 'instant' : 'smooth'});
    },
    returnToHeroForm: function() {
      // The hero form still holds the email they typed.
      this.$refs.heroEmail.focus({preventScroll: true});
      window.scrollTo({top: 0, behavior: window.matchMedia('(prefers-reduced-motion: reduce)').matches ? 'instant' : 'smooth'});
    },
    dismissReminder: async function() {
      let hadFocus = this.$el.querySelector('[purpose="pinned-demo"]').contains(document.activeElement);
      this.reminderDismissed = true;
      if(hadFocus) {
        await this.$nextTick();
        this.$refs.pinnedDemoLink.focus({preventScroll: true});
      }
    },
    handleReminderKeydown: function(event) {
      if(event.key === 'Escape' && this.showPinnedDemo && this.hasUnfinishedRequest && !this.modal) {
        this.dismissReminder();
      }
    },
    updatePinnedDemo: function() {
      // Leave a small buffer on reversal to avoid flicker at either boundary.
      let passed = this.$refs.comparisonDemo.getBoundingClientRect().bottom <= (this.showPinnedDemo ? 12 : 0);
      let remaining = this.$refs.closingCta.getBoundingClientRect().top - window.innerHeight;
      this.showPinnedDemo = passed && remaining > (this.showPinnedDemo ? 0 : 16);
    },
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
      clearInterval(this.comparisonTimer);
      this.comparisonModeForIt = option;
      this.heroTool = option;
      this.selectedTools = _.union(this.selectedTools, [option]);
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
  }
});
