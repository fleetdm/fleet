parasails.registerPage('workshops', {
  //  ╦╔╗╔╦╔╦╗╦╔═╗╦    ╔═╗╔╦╗╔═╗╔╦╗╔═╗
  //  ║║║║║ ║ ║╠═╣║    ╚═╗ ║ ╠═╣ ║ ║╣
  //  ╩╝╚╝╩ ╩ ╩╩ ╩╩═╝  ╚═╝ ╩ ╩ ╩ ╩ ╚═╝
  data: {
    slideCount: 6,// number of unique slides in the carousel
    position: 6,// The starting position of the carousel indicator
    animate: true,// Toggled off for the silent (no-transition) snap-back.
    sliding: false,// set to prevent clicks while the carousel is mid-transition.
    selectedTrack: 'all',// The track the list of upcoming workshops is filtered by.
    selectedRegion: 'all',// The region the list of upcoming workshops is filtered by.
  },

  //  ╔═╗╔═╗╔╦╗╔═╗╦ ╦╔╦╗╔═╗╔╦╗
  //  ║  ║ ║║║║╠═╝║ ║ ║ ║╣  ║║
  //  ╚═╝╚═╝╩ ╩╩  ╚═╝ ╩ ╚═╝═╩╝
  computed: {
    activeDot: function() {
      // Controls what carousel indicator is highlighted, regardless of which copy we're in.
      return ((this.position % this.slideCount) + this.slideCount) % this.slideCount;
    },

    filteredWorkshops: function() {
      return this.futureWorkshops.filter((workshop)=>{
        return (this.selectedTrack === 'all' || workshop.track === this.selectedTrack)
        && (this.selectedRegion === 'all' || workshop.region === this.selectedRegion);
      });
    },

    regionOptions: function() {
      // Regions with no upcoming workshops are left out of the dropdown.
      let numberOfWorkshopsByRegion = _.countBy(this.futureWorkshops, 'region');
      return ['US East', 'US Central', 'US West', 'Canada', 'Latin America', 'Europe', 'Middle East & Africa', 'India', 'Asia', 'Australia & NZ'].filter((regionName)=>{
        return numberOfWorkshopsByRegion[regionName];
      }).map((regionName)=>{
        return { name: regionName, numberOfWorkshops: numberOfWorkshopsByRegion[regionName] };
      });
    },
  },

  //  ╦╔╗╔╔╦╗╔═╗╦═╗╔═╗╔═╗╔╦╗╦╔═╗╔╗╔╔═╗
  //  ║║║║ ║ ║╣ ╠╦╝╠═╣║   ║ ║║ ║║║║╚═╗
  //  ╩╝╚╝ ╩ ╚═╝╩╚═╩ ╩╚═╝ ╩ ╩╚═╝╝╚╝╚═╝
  methods: {
    clickCarouselIndicator: function(direction) {
      if (this.sliding) { return; }
      this.sliding = true;
      if(direction === 'previous') {
        this.position -= 1;
      } else if (direction === 'next') {
        this.position += 1;

      }
    },

    clickSelectTrack: function(track) {
      this.selectedTrack = track;
    },

    clickSelectRegion: function(region) {
      this.selectedRegion = region;
    },

    clickViewDates: function(track) {
      this.selectedTrack = track;
      this.selectedRegion = 'all';
    },

    clickGoToSlide: function(dotIndex) {
      if (this.sliding || this.activeDot === dotIndex) { return; }
      this.sliding = true;
      this.position = this.slideCount + dotIndex;// Jump within the middle copy.
    },

    handleTransitionEnd: function() {
      this.sliding = false;
      // If a slide left the middle copy, snap back a copy-width (no animation) so
      // we can keep going forever with photos still peeking on both sides.
      if (this.position < this.slideCount || this.position >= this.slideCount * 2) {
        this.animate = false;
        this.position = (this.slideCount + this.activeDot);
        this.$nextTick(() => {
          window.requestAnimationFrame(() => {
            window.requestAnimationFrame(() => {
              this.animate = true;
            });
          });
        });
      }
    },
  }
});
