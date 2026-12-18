package fleet

import (
	"testing"

	"github.com/oschwald/geoip2-golang"
	"github.com/stretchr/testify/require"
)

func TestParseCity(t *testing.T) {
	var withRegion geoip2.City
	withRegion.Country.IsoCode = "US"
	withRegion.City.Names = map[string]string{"en": "San Francisco"}
	withRegion.Location.Latitude = 37.7749
	withRegion.Location.Longitude = -122.4194
	withRegion.Subdivisions = make([]struct {
		GeoNameID uint              `maxminddb:"geoname_id"`
		IsoCode   string            `maxminddb:"iso_code"`
		Names     map[string]string `maxminddb:"names"`
	}, 2)
	withRegion.Subdivisions[0].IsoCode = "CA"
	withRegion.Subdivisions[1].IsoCode = "SF"

	require.Equal(t, &GeoLocation{
		Source:     PublicIPLocationSource,
		CountryISO: "US",
		CityName:   "San Francisco",
		RegionISO:  new("CA"), // the largest subdivision, not the most specific
		Geometry:   &Geometry{Type: PointGeometryType, Coordinates: []float64{37.7749, -122.4194}},
	}, parseCity(&withRegion))

	// Country-level only, as GeoLite2 returns for some ranges.
	var countryOnly geoip2.City
	countryOnly.Country.IsoCode = "PH"
	countryOnly.Location.Latitude = 14.5955
	countryOnly.Location.Longitude = 120.9721

	require.Equal(t, &GeoLocation{
		Source:     PublicIPLocationSource,
		CountryISO: "PH",
		Geometry:   &Geometry{Type: PointGeometryType, Coordinates: []float64{14.5955, 120.9721}},
	}, parseCity(&countryOnly))

	require.Nil(t, parseCity(nil))
}
