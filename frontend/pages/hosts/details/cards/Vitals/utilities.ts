/* eslint-disable import/prefer-default-export */
import { IGeoLocation, LocationSource } from "interfaces/host";

const joinLocation = (geo: IGeoLocation, country?: string) => {
  const parts = [geo.city_name, geo.region_iso];
  if (geo.country_iso !== "US") {
    parts.push(country);
  }
  return parts.filter(Boolean).join(", ");
};

export const getCityCountryLocation = (hostGeolocation: IGeoLocation) =>
  joinLocation(hostGeolocation, hostGeolocation.country_iso);

const countryNames = new Intl.DisplayNames(["en"], { type: "region" });

const getCountryName = (iso: string) => {
  try {
    return countryNames.of(iso);
  } catch {
    // Malformed codes throw a RangeError.
    return iso;
  }
};

// Google Maps doesn't resolve a bare country code like "PH" to the country,
// so the search spells the country out while the label keeps the code.
const getLocationSearchText = (geo: IGeoLocation) =>
  joinLocation(geo, geo.country_iso && getCountryName(geo.country_iso));

/** Returns undefined when there's nothing to link to. GeoIP coordinates are an
 * area's center point, so IP-based locations search for the location text. */
export const buildGoogleMapsLinkFromGeo = (
  loc: IGeoLocation
): string | undefined => {
  if (loc.source === LocationSource.Device) {
    const [lat, lng] = loc.geometry?.coordinates ?? [];
    return lat != null && lng != null
      ? `https://www.google.com/maps?q=${lat},${lng}`
      : undefined;
  }

  const query = getLocationSearchText(loc);
  return query
    ? `https://www.google.com/maps?q=${encodeURIComponent(query)}`
    : undefined;
};
