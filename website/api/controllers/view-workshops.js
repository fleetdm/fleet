module.exports = {


  friendlyName: 'View workshops',


  description: 'Display "Workshops" page.',


  exits: {

    success: {
      viewTemplatePath: 'pages/workshops'
    }

  },


  fn: async function () {

    // Retrieve the single platform record from the database.
    let platformRecords = await Platform.find();
    let platformRecord = platformRecords[0];
    if(!platformRecord) {
      throw new Error(`Consistency violation: when a user visited the workshops page, no platform record was found.`);
    }

    // Check the workshopDetailsLastUpdatedAt timestamp on the platform record
    let nowAt = Date.now();
    let twoHoursAgoAt = nowAt - (1000 * 60 * 60 * 2);
    let eventDetailsWereUpdatedLessThanTwoHoursAgo = (twoHoursAgoAt > platformRecord.workshopDetailsLastUpdatedAt);

    // Get the event details from the platform record.
    let eventDetails = platformRecord.workshopDetails;

    let futureWorkshops = [];

    // If the platform record was updated in the past two hours, use the event details stored in the website's database.
    // Cached details saved before the page needed a topic for each event are treated as stale.
    if(eventDetails.length > 0 && eventDetails[0].topic && !eventDetailsWereUpdatedLessThanTwoHoursAgo) {
      futureWorkshops = eventDetails;
    } else {// Otherwise, fetch fresh data from the EventBrite API
      let futureGitopsEvents = await sails.helpers.http.get.with({
        url: `https://www.eventbriteapi.com/v3/organizations/${sails.config.custom.eventbriteOrgId}/events/?show_series_parent=true&page_size=200&time_filter=current_future&status=live&expand=venue`,
        headers: {
          authorization: `Bearer ${sails.config.custom.eventbriteApiToken}`
        },
      }).tolerate((err)=>{
        sails.log.warn(`When a user visited the gitops workshop page, a list of future workshops could not be obtained from the Eventbrite API. Full error: ${require('util').inspect(err)}`);
        return {
          events: [],
        };
      });

      let eventsToGetDetailsFor = futureGitopsEvents.events;

      // Tags are not included in the organization events response, so we'll get them from the destination events endpoint.
      // Events tagged with "partners" are excluded from the workshops page.
      let idsOfEventsToExclude = [];
      await sails.helpers.flow.simultaneouslyForEach(_.chunk(_.pluck(eventsToGetDetailsFor, 'id'), 50), async (eventIds)=>{
        let eventTagsResponse = await sails.helpers.http.get.with({
          url: `https://www.eventbriteapi.com/v3/destination/events/?event_ids=${eventIds.join(',')}&expand=tags&page_size=50`,
          headers: {
            authorization: `Bearer ${sails.config.custom.eventbriteApiToken}`
          },
        }).tolerate((err)=>{
          sails.log.warn(`When a user visited the workshops page, tags for events could not be obtained from the Eventbrite API. Full error: ${require('util').inspect(err)}`);
          return {
            events: [],
          };
        });
        for(let eventWithTags of eventTagsResponse.events) {
          if(_.any(eventWithTags.tags, (tag)=>{ return tag.prefix === 'OrganizerTag' && tag.display_name.toLowerCase() === 'partners'; })) {
            idsOfEventsToExclude.push(eventWithTags.id);
          }
        }
      });
      eventsToGetDetailsFor = _.filter(eventsToGetDetailsFor, (event)=>{
        return !_.contains(idsOfEventsToExclude, event.id);
      });

      await sails.helpers.flow.simultaneouslyForEach(eventsToGetDetailsFor, async (event)=>{
        // Determine if this event is a GitOps, Apple administrator, Windows administrator, or Linux administrator workshop.
        let lowercaseEventName = event.name.text.toLowerCase();
        let workshopTopic = _.contains(lowercaseEventName, 'gitops') ? 'GitOps' : _.contains(lowercaseEventName, 'apple administrator') ? 'Apple administrator' :  _.contains(lowercaseEventName, 'windows administrator') ? 'Windows administrator' : _.contains(lowercaseEventName, 'linux') ? 'Linux administrator' : undefined;
        // If it is not one of those types of events, skip it.
        if(!workshopTopic) {
          return;
        }
        // Include the workshop level (e.g., "GitOps level 2") so different levels of the same workshop can be told apart.
        let workshopLevelMatch = lowercaseEventName.match(/\blevel\s*(\d+)\b/);
        let eventType = workshopLevelMatch ? `${workshopTopic} level ${workshopLevelMatch[1]}` : workshopTopic;

        // Convert the ISO timestamps that represent the start and end time of the event into a formatted string.
        // Create new Date objects from the start and end times.
        let eventStartsOn = new Date(event.start.utc);
        let eventEndsOn = new Date(event.end.utc);
        // Get a JS timestamp of when this event starts (used to sort the final list of events.)
        let eventStartsAt = eventStartsOn.getTime();
        let eventTimeZone = event.start.timezone;
        let formattedDateString = new Intl.DateTimeFormat('en-US', {
          timeZone: eventTimeZone,
          month: 'short',
          day: 'numeric',
        }).format(eventStartsOn);
        // ex: 2026-02-03T13:00:00 »»» Feb 3

        // Create a new Intl.DateTimeFormat object using the start Date object, and use the formatToParts() method to get an abbreviated timezone string.
        let partsOfTimezone = new Intl.DateTimeFormat('en-US', {
          timeZone: event.start.timezone,
          timeZoneName: 'short'
        }).formatToParts(eventStartsOn);// [?]: https://developer.mozilla.org/en-US/docs/Web/JavaScript/Reference/Global_Objects/Intl/DateTimeFormat/formatToParts

        // Get the value of the timeZoneName object in the partsOfTimezone array/
        let shortenedTimeZone = _.find(partsOfTimezone, {type: 'timeZoneName'});
        let abbreviatedTimeZoneString = shortenedTimeZone.value;

        let startTime =  new Intl.DateTimeFormat('en-US', {
          timeZone: eventTimeZone,
          hour: 'numeric',
          minute: 'numeric',
          hour12: true
        })
        .format(eventStartsOn)
        .replace(':00 ', '')
        .toLowerCase();

        let endTime =  new Intl.DateTimeFormat('en-US', {
          timeZone: eventTimeZone,
          hour: 'numeric',
          minute: 'numeric',
          hour12: true
        })
        .format(eventEndsOn)
        .replace(':00 ', '')
        .toLowerCase();
        let eventTimeDetailsString = `${formattedDateString} from ${startTime} to ${endTime} ${abbreviatedTimeZoneString}`;
        let eventDetails = {
          eventbriteLink: event.url,
          eventTime: eventTimeDetailsString,
          startsAt: eventStartsAt,
          type: eventType,
          topic: workshopTopic,
          level: workshopLevelMatch ? Number(workshopLevelMatch[1]) : undefined,
          track: workshopTopic.split(' ')[0].toLowerCase(),
          month: new Intl.DateTimeFormat('en-US', {timeZone: eventTimeZone, month: 'short'}).format(eventStartsOn),
          day: new Intl.DateTimeFormat('en-US', {timeZone: eventTimeZone, day: 'numeric'}).format(eventStartsOn),
          timeRange: `${startTime} – ${endTime} ${abbreviatedTimeZoneString}`,
        };
        let venueCountry;
        let venueState;

        // The venue for each event is included in the events response (expand=venue).
        if(event.venue && event.venue.address) {
          eventDetails.workshopCity = event.venue.address.city;
          eventDetails.workshopAddress = event.venue.name;
          venueCountry = event.venue.address.country;
          venueState = event.venue.address.region;
        } else {
          // If the event is missing a venue, set the address to 'TBA' and use the event name instead of the city name.
          eventDetails.workshopCity = event.name.text;
          eventDetails.workshopAddress = 'TBA';
        }

        // Determine the region this event is filtered by on the workshops page.
        // Events outside of these regions are only listed when no region is selected.
        if(venueCountry === 'CA' || _.contains(['America/Vancouver', 'America/Edmonton', 'America/Regina', 'America/Winnipeg', 'America/Toronto', 'America/Montreal', 'America/Halifax', 'America/St_Johns'], eventTimeZone)) {
          eventDetails.region = 'Canada';
        } else if(venueCountry === 'IN' || _.contains(['Asia/Kolkata', 'Asia/Calcutta'], eventTimeZone)) {
          eventDetails.region = 'India';
        } else if(_.startsWith(eventTimeZone, 'Europe/')) {
          eventDetails.region = 'Europe';
        } else if(_.contains(['AU', 'NZ'], venueCountry) || _.startsWith(eventTimeZone, 'Australia/') || eventTimeZone === 'Pacific/Auckland') {
          eventDetails.region = 'Australia & NZ';
        } else if(_.startsWith(eventTimeZone, 'Africa/') || _.contains(['Asia/Dubai', 'Asia/Riyadh', 'Asia/Qatar', 'Asia/Kuwait', 'Asia/Bahrain', 'Asia/Muscat', 'Asia/Jerusalem', 'Asia/Tel_Aviv', 'Asia/Amman', 'Asia/Beirut', 'Asia/Baghdad', 'Asia/Tehran'], eventTimeZone)) {
          eventDetails.region = 'Middle East & Africa';
        } else if(_.startsWith(eventTimeZone, 'Asia/')) {
          eventDetails.region = 'Asia';
        } else if(_.contains(['MX', 'GT', 'BZ', 'SV', 'HN', 'NI', 'CR', 'PA', 'CO', 'VE', 'EC', 'PE', 'BO', 'CL', 'AR', 'UY', 'PY', 'BR', 'DO', 'PR', 'CU'], venueCountry) || _.startsWith(eventTimeZone, 'America/Argentina/') || _.contains(['America/Mexico_City', 'America/Monterrey', 'America/Cancun', 'America/Guatemala', 'America/El_Salvador', 'America/Costa_Rica', 'America/Panama', 'America/Bogota', 'America/Caracas', 'America/Guayaquil', 'America/Lima', 'America/La_Paz', 'America/Santiago', 'America/Buenos_Aires', 'America/Montevideo', 'America/Asuncion', 'America/Sao_Paulo', 'America/Santo_Domingo', 'America/Puerto_Rico'], eventTimeZone)) {
          eventDetails.region = 'Latin America';
        } else if(venueCountry === 'US' && _.contains(['CT', 'DC', 'DE', 'FL', 'GA', 'IN', 'KY', 'MA', 'MD', 'ME', 'MI', 'NC', 'NH', 'NJ', 'NY', 'OH', 'PA', 'RI', 'SC', 'VA', 'VT', 'WV'], venueState)) {
          eventDetails.region = 'US East';
        } else if(venueCountry === 'US' && _.contains(['AL', 'AR', 'IA', 'IL', 'KS', 'LA', 'MN', 'MO', 'MS', 'ND', 'NE', 'OK', 'SD', 'TN', 'TX', 'WI'], venueState)) {
          eventDetails.region = 'US Central';
        } else if(venueCountry === 'US' && _.contains(['AK', 'AZ', 'CA', 'CO', 'HI', 'ID', 'MT', 'NM', 'NV', 'OR', 'UT', 'WA', 'WY'], venueState)) {
          eventDetails.region = 'US West';
        } else if(!venueCountry || venueCountry === 'US') {
          // If the venue is missing or has no state, fall back to the event's time zone abbreviation.
          // Other countries share these abbreviations, so they are only used for US venues.
          if(/^E[SD]T$/.test(abbreviatedTimeZoneString)) {
            eventDetails.region = 'US East';
          } else if(/^C[SD]T$/.test(abbreviatedTimeZoneString)) {
            eventDetails.region = 'US Central';
          } else if(/^(M|P|AK)[SD]T$|^HST$/.test(abbreviatedTimeZoneString)) {
            eventDetails.region = 'US West';
          }
        }

        futureWorkshops.push(eventDetails);
      });


      // Update the plaform record with the latest workshop event details
      await Platform.updateOne({id: platformRecord.id}).set({workshopDetails: futureWorkshops, workshopDetailsLastUpdatedAt: Date.now()});
    }



    // Sort the events that will be displayed on the page.
    futureWorkshops = _.sortBy(futureWorkshops, 'startsAt');
    // Respond with view.
    return {
      futureWorkshops
    };

  }


};
