// Package geo provides the geospatial utilities for the ODO vehicle
// logbook: great-circle distance (Haversine), Google "encoded polyline"
// encode/decode for compact route storage, and reverse geocoding against
// the Nominatim API with rate limiting and a swappable result cache.
//
// The cache is an interface (GeocodeCache) rather than a direct table
// reference so this package has no dependency on the SQLite store
// (internal-store-schema, ODO-28): the store will implement GeocodeCache
// against the geocode_cache table and inject it into a Geocoder. An
// in-memory implementation (NewMemoryCache) is provided for tests and as
// a reference for the store's keying policy (rounded to 4 decimals).
package geo

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// earthRadiusM is the mean Earth radius in metres (IUGG mean radius,
// 6371 km), used by Haversine.
const earthRadiusM = 6371000.0

// Point is a geographic coordinate in WGS84 degrees.
type Point struct {
	Lat float64
	Lon float64
}

// Haversine returns the great-circle distance between the two coordinates,
// in metres, using the mean Earth radius (see earthRadiusM).
func Haversine(lat1, lon1, lat2, lon2 float64) float64 {
	const toRad = math.Pi / 180
	dLat := (lat2 - lat1) * toRad
	dLon := (lon2 - lon1) * toRad
	a := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(lat1*toRad)*math.Cos(lat2*toRad)*math.Sin(dLon/2)*math.Sin(dLon/2)
	c := 2 * math.Atan2(math.Sqrt(a), math.Sqrt(1-a))
	return earthRadiusM * c
}

// RoundCoord rounds v to the given number of decimal places (half away
// from zero). The cache keys on RoundCoord(lat, 4) / RoundCoord(lon, 4).
func RoundCoord(v float64, decimals int) float64 {
	scaler := math.Pow(10, float64(decimals))
	return math.Round(v*scaler) / scaler
}

// EncodePolyline encodes the points using the Google "encoded polyline"
// algorithm (https://developers.google.com/maps/documentation/utilities/polylinealgorithm).
// Each coordinate is stored at 1e-5 degree resolution (5 decimal places).
func EncodePolyline(points []Point) string {
	var b strings.Builder
	var prevLat, prevLon int64
	for _, p := range points {
		lat := int64(math.Round(p.Lat * 1e5))
		lon := int64(math.Round(p.Lon * 1e5))
		// Each value is the delta from the previous point (absolute for the
		// first), per the Google polyline algorithm.
		b.WriteString(encodePolyDelta(lat - prevLat))
		b.WriteString(encodePolyDelta(lon - prevLon))
		prevLat, prevLon = lat, lon
	}
	return b.String()
}

// DecodePolyline is the inverse of EncodePolyline. It returns an error if
// the string is truncated (a multi-character value runs past the end) or
// contains a character outside the polyline alphabet.
func DecodePolyline(encoded string) ([]Point, error) {
	var points []Point
	var lat, lng int
	var p int // 0 = next value is a latitude, 1 = longitude
	for i := 0; i < len(encoded); {
		value, next, err := decodePolyValue(encoded, i)
		if err != nil {
			return nil, err
		}
		switch p {
		case 0:
			lat += value
			p = 1
		case 1:
			lng += value
			p = 0
			points = append(points, Point{Lat: float64(lat) / 1e5, Lon: float64(lng) / 1e5})
		}
		i = next
	}
	if p == 1 {
		return nil, fmt.Errorf("geo: odd number of coordinate values (trailing latitude without longitude)")
	}
	return points, nil
}

// encodePolyDelta encodes one scaled-coordinate delta (the difference
// between consecutive points) per the Google polyline algorithm: zigzag
// the sign, then emit 5-bit groups with a continuation bit, each offset
// to the 63-126 range.
func encodePolyDelta(delta int64) string {
	var code int64
	if delta < 0 {
		code = ^(delta << 1) // zigzag: -2n-1
	} else {
		code = delta << 1 // zigzag: 2n
	}
	var b strings.Builder
	for code >= 0x20 {
		b.WriteByte(byte((code&0x1f)|0x20) + 0x3f) // continuation char
		code >>= 5
	}
	b.WriteByte(byte(code) + 0x3f) // final char
	return b.String()
}

// decodePolyValue decodes one zigzag value starting at index i, returning
// the value and the index just past the last consumed character.
func decodePolyValue(s string, i int) (int, int, error) {
	var value, shift int
	for {
		if i >= len(s) {
			return 0, 0, fmt.Errorf("geo: truncated polyline (value ends past the string)")
		}
		c := s[i] - 0x3f // back into the 0-63 range
		if c < 0 {
			return 0, 0, fmt.Errorf("geo: invalid polyline character %q (0x%02x)", s[i], s[i])
		}
		value |= int(c&0x1f) << shift
		i++
		if c&0x20 == 0 { // no continuation bit: value complete
			break
		}
		shift += 5
	}
	// Un-zigzag: (code >> 1) ^ -(code & 1)
	return (value >> 1) ^ -(value & 1), i, nil
}

// Place is a reverse-geocoded location.
type Place struct {
	Name     string
	Country  string
	Region   string
	City     string
	Postcode string
	Lat      float64
	Lon      float64
}

// GeocodeCache stores and retrieves reverse-geocode results. Implementations
// key on the already-rounded coordinates (RoundCoord to 4 decimals) passed
// by the caller. The SQLite store (ODO-28) implements this against the
// geocode_cache table.
type GeocodeCache interface {
	// Get returns the cached place and whether an entry existed.
	Get(ctx context.Context, lat, lon float64) (Place, bool)
	// Set stores the place for the given coordinate, replacing any prior value.
	Set(ctx context.Context, lat, lon float64, p Place) error
}

// RateLimiter spaces calls to Wait at least gap apart (a 1 req/s gate when
// gap is one second). Calls that arrive too soon block until their slot.
type RateLimiter struct {
	mu   sync.Mutex
	gap  time.Duration
	last time.Time
}

// NewRateLimiter returns a limiter enforcing a minimum gap between calls.
func NewRateLimiter(gap time.Duration) *RateLimiter {
	if gap < 0 {
		gap = 0
	}
	return &RateLimiter{gap: gap}
}

// Wait blocks until this call may proceed under the rate limit, honouring
// ctx. It is safe for concurrent use.
func (r *RateLimiter) Wait(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	var wait time.Duration
	if next := r.last.Add(r.gap); now.Before(next) {
		wait = next.Sub(now)
		r.last = next // reserve the slot so the next call spaces off it
	} else {
		r.last = now
	}
	if wait <= 0 {
		return nil
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Geocoder reverse-geocodes coordinates via Nominatim, with an optional
// result cache and a rate limiter.
type Geocoder struct {
	Endpoint   string       // Nominatim base URL (no trailing slash)
	UserAgent  string       // required by Nominatim's usage policy
	Cache      GeocodeCache // optional; nil disables caching
	HTTPClient *http.Client // optional; nil uses http.DefaultClient
	limiter    *RateLimiter
}

// Option configures a Geocoder.
type Option func(*Geocoder)

// WithCache sets the result cache (nil to disable).
func WithCache(c GeocodeCache) Option { return func(g *Geocoder) { g.Cache = c } }

// WithEndpoint overrides the Nominatim base URL (useful for tests).
func WithEndpoint(u string) Option {
	return func(g *Geocoder) { g.Endpoint = strings.TrimRight(u, "/") }
}

// WithUserAgent overrides the User-Agent sent to Nominatim.
func WithUserAgent(ua string) Option { return func(g *Geocoder) { g.UserAgent = ua } }

// WithHTTPClient overrides the HTTP client used for the API call.
func WithHTTPClient(c *http.Client) Option { return func(g *Geocoder) { g.HTTPClient = c } }

// WithRateLimit sets the minimum gap between API requests (default 1s).
func WithRateLimit(gap time.Duration) Option {
	return func(g *Geocoder) { g.limiter = NewRateLimiter(gap) }
}

// NewGeocoder returns a Geocoder for the public Nominatim endpoint with a
// 1 req/s rate limit and no cache.
func NewGeocoder(opts ...Option) *Geocoder {
	g := &Geocoder{
		Endpoint:   "https://nominatim.openstreetmap.org",
		UserAgent:  "odo-vehicle-logbook/0.1 (+https://github.com/ImMakingAJarvis/ai-agent-build)",
		HTTPClient: http.DefaultClient,
		limiter:    NewRateLimiter(time.Second),
	}
	for _, o := range opts {
		o(g)
	}
	return g
}

// Geocode is the spec's convenience wrapper: it reverse-geocodes (lat, lon)
// via the public Nominatim endpoint with a 1 req/s limit and no cache.
// For caching or a custom endpoint, construct a Geocoder instead.
func Geocode(lat, lon float64) (Place, error) {
	return NewGeocoder().Geocode(context.Background(), lat, lon)
}

// Geocode reverse-geocodes (lat, lon). It checks the cache first (keyed on
// the coordinates rounded to 4 decimals); on a miss it calls Nominatim
// (rate limited) and stores the result.
func (g *Geocoder) Geocode(ctx context.Context, lat, lon float64) (Place, error) {
	clat, clon := RoundCoord(lat, 4), RoundCoord(lon, 4)
	if g.Cache != nil {
		if p, ok := g.Cache.Get(ctx, clat, clon); ok {
			return p, nil
		}
	}

	if err := g.limiter.Wait(ctx); err != nil {
		return Place{}, err
	}
	p, err := g.fetch(ctx, lat, lon)
	if err != nil {
		return Place{}, err
	}
	if g.Cache != nil {
		// A cache-write failure should not fail the geocode itself: the
		// caller still gets a valid result, and the next call retries the
		// write. (Returning p with a non-nil err would be unreachable by
		// callers, per Go convention.)
		_ = g.Cache.Set(ctx, clat, clon, p)
	}
	return p, nil
}

// fetch performs the Nominatim reverse-geocode API call.
func (g *Geocoder) fetch(ctx context.Context, lat, lon float64) (Place, error) {
	q := url.Values{}
	q.Set("format", "jsonv2")
	q.Set("lat", strconv.FormatFloat(lat, 'f', -1, 64))
	q.Set("lon", strconv.FormatFloat(lon, 'f', -1, 64))
	q.Set("zoom", "14")
	q.Set("addressdetails", "1")
	endpoint := g.Endpoint + "/reverse?" + q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return Place{}, err
	}
	req.Header.Set("User-Agent", g.UserAgent)
	req.Header.Set("Accept", "application/json")

	resp, err := g.HTTPClient.Do(req)
	if err != nil {
		return Place{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		return Place{}, fmt.Errorf("geo: nominatim returned HTTP %d", resp.StatusCode)
	}

	var nr nominatimReverse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&nr); err != nil {
		return Place{}, fmt.Errorf("geo: decoding nominatim response: %w", err)
	}

	p := Place{
		Name:     firstNonEmpty(nr.DisplayName, nr.Name),
		Country:  nr.Address.Country,
		Region:   nr.Address.State,
		City:     firstNonEmpty(nr.Address.City, nr.Address.Town, nr.Address.Village, nr.Address.Suburb),
		Postcode: nr.Address.Postcode,
		Lat:      lat,
		Lon:      lon,
	}
	if p.Name == "" {
		return Place{}, fmt.Errorf("geo: nominatim returned no name for (%s, %s)",
			strconv.FormatFloat(lat, 'f', -1, 64), strconv.FormatFloat(lon, 'f', -1, 64))
	}
	return p, nil
}

// nominatimReverse is the subset of Nominatim's /reverse JSON (jsonv2)
// that Place consumes.
type nominatimReverse struct {
	DisplayName string `json:"display_name"`
	Name        string `json:"name"`
	Lat         string `json:"lat"`
	Lon         string `json:"lon"`
	Address     struct {
		Country  string `json:"country"`
		State    string `json:"state"`
		City     string `json:"city"`
		Town     string `json:"town"`
		Village  string `json:"village"`
		Suburb   string `json:"suburb"`
		Postcode string `json:"postcode"`
	} `json:"address"`
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// memoryCache is a GeocodeCache backed by a map. Coordinates are used as
// given (the caller rounds them to 4 decimals before calling).
type memoryCache struct {
	mu sync.Mutex
	m  map[string]Place
}

func cacheKey(lat, lon float64) string {
	return strconv.FormatFloat(lat, 'f', -1, 64) + "," + strconv.FormatFloat(lon, 'f', -1, 64)
}

// NewMemoryCache returns an in-memory GeocodeCache. It is safe for
// concurrent use and is suitable for tests and as a reference for the
// store's keying policy.
func NewMemoryCache() GeocodeCache {
	return &memoryCache{m: make(map[string]Place)}
}

func (c *memoryCache) Get(_ context.Context, lat, lon float64) (Place, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p, ok := c.m[cacheKey(lat, lon)]
	return p, ok
}

func (c *memoryCache) Set(_ context.Context, lat, lon float64, p Place) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.m[cacheKey(lat, lon)] = p
	return nil
}
