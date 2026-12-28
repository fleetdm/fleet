import { LocationSource } from "interfaces/host";

import { getCityCountryLocation } from "./utilities";

describe("getCityCountryLocation", () => {
  describe("for the US", () => {
    it("shows city, and region but leaves out country", () => {
      const label = getCityCountryLocation({
        source: LocationSource.PublicIp,
        city_name: "1",
        region_iso: "2",
        country_iso: "US",
      });

      expect(label).toEqual("1, 2");
    });
    it("shows only city if region is missing", () => {
      const label = getCityCountryLocation({
        source: LocationSource.PublicIp,
        city_name: "1",
        country_iso: "US",
      });

      expect(label).toEqual("1");
    });
  });

  describe("for countries other than US", () => {
    it("shows city, region, and country", () => {
      const label = getCityCountryLocation({
        source: LocationSource.PublicIp,
        city_name: "1",
        region_iso: "2",
        country_iso: "3",
      });

      expect(label).toEqual("1, 2, 3");
    });

    it("leaves out region if missing", () => {
      const label = getCityCountryLocation({
        source: LocationSource.PublicIp,
        city_name: "1",
        country_iso: "3",
      });

      expect(label).toEqual("1, 3");
    });
  });
});
