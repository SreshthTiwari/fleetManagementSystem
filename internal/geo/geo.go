// Package geo holds small spherical-earth helpers.
package geo

import "math"

const earthRadiusM = 6371008.8

func rad(d float64) float64 { return d * math.Pi / 180 }
func deg(r float64) float64 { return r * 180 / math.Pi }

// HaversineM returns the great-circle distance in metres.
func HaversineM(lat1, lon1, lat2, lon2 float64) float64 {
	dLat, dLon := rad(lat2-lat1), rad(lon2-lon1)
	a := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(rad(lat1))*math.Cos(rad(lat2))*math.Sin(dLon/2)*math.Sin(dLon/2)
	return 2 * earthRadiusM * math.Asin(math.Min(1, math.Sqrt(a)))
}

// BearingDeg is the initial bearing from point 1 to point 2 in [0,360).
func BearingDeg(lat1, lon1, lat2, lon2 float64) float64 {
	y := math.Sin(rad(lon2-lon1)) * math.Cos(rad(lat2))
	x := math.Cos(rad(lat1))*math.Sin(rad(lat2)) -
		math.Sin(rad(lat1))*math.Cos(rad(lat2))*math.Cos(rad(lon2-lon1))
	return math.Mod(deg(math.Atan2(y, x))+360, 360)
}

// MoveToward advances from (lat,lon) toward (tlat,tlon) by at most distM metres
// and reports whether the target was reached. Uses a local equirectangular
// approximation, which is accurate to well under a metre at city scale.
func MoveToward(lat, lon, tlat, tlon, distM float64) (nlat, nlon float64, arrived bool) {
	d := HaversineM(lat, lon, tlat, tlon)
	if d <= distM || d < 1e-6 {
		return tlat, tlon, true
	}
	f := distM / d
	return lat + (tlat-lat)*f, lon + (tlon-lon)*f, false
}

// Offset moves a point by (northM, eastM) metres.
func Offset(lat, lon, northM, eastM float64) (float64, float64) {
	return lat + deg(northM/earthRadiusM), lon + deg(eastM/(earthRadiusM*math.Cos(rad(lat))))
}

// BBox is a lat/lon rectangle.
type BBox struct{ MinLat, MinLon, MaxLat, MaxLon float64 }

// SanFrancisco is the default simulation region.
var SanFrancisco = BBox{MinLat: 37.70, MinLon: -122.51, MaxLat: 37.81, MaxLon: -122.38}

func (b BBox) Contains(lat, lon float64) bool {
	return lat >= b.MinLat && lat <= b.MaxLat && lon >= b.MinLon && lon <= b.MaxLon
}
