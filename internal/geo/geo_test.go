package geo

import (
	"context"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func approx(a, b, tol float64) bool { return math.Abs(a-b) <= tol }

func TestHaversineSamePointIsZero(t *testing.T) {
	if d := Haversine(48.8566, 2.3522, 48.8566, 2.3522); d != 0 {
		t.Fatalf("same point should be 0, got %f", d)
	}
}

func TestHaversineOneDegreeArc(t *testing.T) {
	// On a sphere of R = 6371000 m a 1-degree meridian arc is R*Pi/180 at
	// every latitude; a 1-degree longitude arc is R*Pi/180*cos(lat).
	const want = earthRadiusM * math.Pi / 180 // ~111194.93 m
	for _, tc := range [][2]float64{{0, 1}, {0, 0}, {1, 0}, {55, 56}} {
		latDelta := Haversine(tc[0], tc[1], tc[0]+1, tc[1])
		if !approx(latDelta, want, 2) {
			t.Errorf("lat 1 deg at (%f,%f): got %f, want ~%f", tc[0], tc[1], latDelta, want)
		}
		lonWant := want * math.Cos(tc[0]*math.Pi/180)
		lonDelta := Haversine(tc[0], tc[1], tc[0], tc[1]+1)
		if !approx(lonDelta, lonWant, 2) {
			t.Errorf("lon 1 deg at (%f,%f): got %f, want ~%f", tc[0], tc[1], lonDelta, lonWant)
		}
	}
}

func TestHaversineLondonToParis(t *testing.T) {
	// London (51.5074, -0.1278) to Paris (48.8566, 2.3522) ≈ 343.6 km.
	d := Haversine(51.5074, -0.1278, 48.8566, 2.3522)
	if d < 330000 || d > 356000 {
		t.Errorf("London-Paris distance out of range: %f m", d)
	}
	// Symmetry.
	if d2 := Haversine(48.8566, 2.3522, 51.5074, -0.1278); !approx(d, d2, 0.001) {
		t.Errorf("haversine not symmetric: %f vs %f", d, d2)
	}
}

func TestPolylineRoundTrip(t *testing.T) {
	pts := []Point{
		{Lat: 37.7749, Lon: -122.4194},
		{Lat: 37.78, Lon: -122.41},
		{Lat: 0, Lon: 0},
		{Lat: -33.8688, Lon: 151.2093}, // Sydney
		{Lat: 51.5074, Lon: -0.1278},   // London
	}
	enc := EncodePolyline(pts)
	got, err := DecodePolyline(enc)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(got) != len(pts) {
		t.Fatalf("got %d points, want %d", len(got), len(pts))
	}
	for i := range pts {
		if !approx(got[i].Lat, pts[i].Lat, 1e-5) || !approx(got[i].Lon, pts[i].Lon, 1e-5) {
			t.Errorf("point %d: got (%f,%f) want (%f,%f)",
				i, got[i].Lat, got[i].Lon, pts[i].Lat, pts[i].Lon)
		}
	}
}

func TestPolylineKnownValues(t *testing.T) {
	// Hand-verified against the algorithm: 0 -> "?", 0.01 -> "o}@", -0.01 -> "n}@".
	if s := EncodePolyline([]Point{{0, 0}}); s != "??" {
		t.Errorf("encode (0,0) = %q, want \"??\"", s)
	}
	// A point encodes lat THEN lon, so a zero lon appends "?" (value 0).
	if s := EncodePolyline([]Point{{Lat: 0.01, Lon: 0}}); s != "o}@?" {
		t.Errorf("encode (0.01,0) = %q, want \"o}@?\"", s)
	}
	if s := EncodePolyline([]Point{{Lat: -0.01, Lon: 0}}); s != "n}@?" {
		t.Errorf("encode (-0.01,0) = %q, want \"n}@?\"", s)
	}
	// Decode the same vectors.
	for enc, want := range map[string]Point{"??": {0, 0}, "o}@?": {0.01, 0}, "n}@?": {-0.01, 0}} {
		got, err := DecodePolyline(enc)
		if err != nil {
			t.Errorf("decode %q: %v", enc, err)
			continue
		}
		if len(got) != 1 || !approx(got[0].Lat, want.Lat, 1e-9) || !approx(got[0].Lon, want.Lon, 1e-9) {
			t.Errorf("decode %q = %v, want %v", enc, got, want)
		}
	}
}

func TestPolylineReferenceVector(t *testing.T) {
	// Reference vector verified against an independent from-scratch
	// implementation of the Google polyline algorithm (see the ODO-32
	// build log): these two points must encode to exactly this string.
	pts := []Point{{36.57620, -118.39516}, {36.57698, -118.396795}}
	const want = "gxf~Ev`sqU{CfI"
	if s := EncodePolyline(pts); s != want {
		t.Errorf("encode = %q, want reference %q", s, want)
	}
	got, err := DecodePolyline(want)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	for i := range pts {
		if !approx(got[i].Lat, pts[i].Lat, 1e-5) || !approx(got[i].Lon, pts[i].Lon, 1e-5) {
			t.Errorf("point %d: got (%f,%f) want (%f,%f)", i, got[i].Lat, got[i].Lon, pts[i].Lat, pts[i].Lon)
		}
	}
}

func TestPolylineDifferential(t *testing.T) {
	// Consecutive points exercise the differential (delta) encoding.
	pts := []Point{{1, 1}, {1, 2}, {1, 3}, {1, 4}}
	enc := EncodePolyline(pts)
	got, err := DecodePolyline(enc)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	for i := range pts {
		if got[i] != pts[i] {
			t.Errorf("point %d: got %v want %v", i, got[i], pts[i])
		}
	}
}

func TestPolylineDecodeErrors(t *testing.T) {
	// Truncated: a multi-char value with a continuation that never ends.
	if _, err := DecodePolyline("o}"); err == nil {
		t.Error("expected error for truncated polyline, got nil")
	}
	// Trailing latitude without a longitude (odd number of values).
	// "?" is a complete lat (0); with no following lng it is odd.
	if _, err := DecodePolyline("?"); err == nil {
		t.Error("expected error for trailing latitude, got nil")
	}
	// Invalid character (ASCII 51 = '3' is below the 63-126 alphabet).
	if _, err := DecodePolyline("3?"); err == nil {
		t.Error("expected error for invalid character, got nil")
	}
}

func TestRoundCoord(t *testing.T) {
	cases := []struct {
		in   float64
		dec  int
		want float64
	}{
		{37.774901, 4, 37.7749},
		{-122.41945, 4, -122.4195},
		{1.00004, 3, 1.0},
		{0.123456, 2, 0.12},
		{-0.123456, 2, -0.12},
	}
	for _, c := range cases {
		if got := RoundCoord(c.in, c.dec); !approx(got, c.want, 1e-12) {
			t.Errorf("RoundCoord(%v, %d) = %v, want %v", c.in, c.dec, got, c.want)
		}
	}
}

// fakeCache is a scriptable GeocodeCache for the cache-hit tests.
type fakeCache struct {
	m    map[string]Place
	hits int
}

func (f *fakeCache) Get(_ context.Context, lat, lon float64) (Place, bool) {
	f.hits++
	p, ok := f.m[cacheKey(lat, lon)]
	return p, ok
}

func (f *fakeCache) Set(_ context.Context, lat, lon float64, p Place) error {
	if f.m == nil {
		f.m = make(map[string]Place)
	}
	f.m[cacheKey(lat, lon)] = p
	return nil
}

func TestGeocodeCacheHitSkipsAPI(t *testing.T) {
	calls := 0
	// A server that fails the test if it is ever hit.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		http.Error(w, "should not be called", http.StatusInternalServerError)
	}))
	defer srv.Close()

	cached := Place{Name: "Cached Place", City: "Cachetown", Lat: 37.7749, Lon: -122.4194}
	cache := &fakeCache{m: map[string]Place{cacheKey(37.7749, -122.4194): cached}}
	g := NewGeocoder(WithEndpoint(srv.URL), WithCache(cache), WithRateLimit(0))

	// Query slightly off the rounded key; should still hit the cache.
	p, err := g.Geocode(context.Background(), 37.774901, -122.41941)
	if err != nil {
		t.Fatalf("geocode: %v", err)
	}
	if p != cached {
		t.Errorf("got %+v, want cached %+v", p, cached)
	}
	if calls != 0 {
		t.Errorf("API was called %d times, want 0 (cache hit)", calls)
	}
}

func TestGeocodeCacheMissFetchesAndStores(t *testing.T) {
	var gotUA string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUA = r.Header.Get("User-Agent")
		if r.URL.Query().Get("lat") == "" || r.URL.Query().Get("lon") == "" {
			http.Error(w, "missing lat/lon", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"display_name": "San Francisco, CA, USA",
			"address": {"city": "San Francisco", "state": "California",
				"country": "United States", "postcode": "94103"}
		}`))
	}))
	defer srv.Close()

	cache := &fakeCache{}
	g := NewGeocoder(WithEndpoint(srv.URL), WithCache(cache),
		WithUserAgent("test-agent/1.0"), WithRateLimit(0))

	p, err := g.Geocode(context.Background(), 37.7749, -122.4194)
	if err != nil {
		t.Fatalf("geocode: %v", err)
	}
	if p.Name != "San Francisco, CA, USA" {
		t.Errorf("name = %q", p.Name)
	}
	if p.City != "San Francisco" || p.Region != "California" || p.Country != "United States" {
		t.Errorf("address = %+v", p)
	}
	if gotUA != "test-agent/1.0" {
		t.Errorf("User-Agent = %q, want test-agent/1.0", gotUA)
	}
	// The result must have been stored, keyed by the rounded coordinate.
	if _, ok := cache.m[cacheKey(37.7749, -122.4194)]; !ok {
		t.Errorf("cache was not populated; m = %v", cache.m)
	}
	// A second call is a cache hit (no second API request).
	reqs := 0
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqs++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"display_name":"x","address":{"city":"x"}}`))
	}))
	defer srv2.Close()
	g2 := NewGeocoder(WithEndpoint(srv2.URL), WithCache(cache), WithRateLimit(0))
	if _, err := g2.Geocode(context.Background(), 37.7749, -122.4194); err != nil {
		t.Fatalf("second geocode: %v", err)
	}
	if reqs != 0 {
		t.Errorf("second call hit the API %d times, want 0 (cache hit)", reqs)
	}
}

func TestGeocodeNoNameIsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"address":{"country":"Nowhere"}}`))
	}))
	defer srv.Close()
	g := NewGeocoder(WithEndpoint(srv.URL), WithRateLimit(0))
	if _, err := g.Geocode(context.Background(), 0, 0); err == nil {
		t.Error("expected error when Nominatim returns no name")
	}
}

func TestGeocodeHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusNotFound)
	}))
	defer srv.Close()
	g := NewGeocoder(WithEndpoint(srv.URL), WithRateLimit(0))
	if _, err := g.Geocode(context.Background(), 0, 0); err == nil {
		t.Error("expected error on HTTP 404")
	}
}

func TestRateLimiterSpacing(t *testing.T) {
	const gap = 50 * time.Millisecond
	r := NewRateLimiter(gap)
	ctx := context.Background()

	start := time.Now()
	if err := r.Wait(ctx); err != nil { // first call: no wait
		t.Fatal(err)
	}
	if err := r.Wait(ctx); err != nil { // second: waits ~gap
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed < gap {
		t.Errorf("two calls spaced %v apart, want >= %v", elapsed, gap)
	}
}

func TestRateLimiterContextCancel(t *testing.T) {
	r := NewRateLimiter(time.Hour) // absurd gap: the second wait must be cancellable
	ctx, cancel := context.WithCancel(context.Background())
	if err := r.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := r.Wait(ctx); err == nil {
		t.Error("expected context error, got nil")
	} else if err != context.Canceled {
		t.Errorf("expected context.Canceled, got %v", err)
	}
}

func TestMemoryCache(t *testing.T) {
	ctx := context.Background()
	c := NewMemoryCache()
	if _, ok := c.Get(ctx, 1, 2); ok {
		t.Error("empty cache reported a hit")
	}
	want := Place{Name: "P", City: "C"}
	if err := c.Set(ctx, 1, 2, want); err != nil {
		t.Fatal(err)
	}
	got, ok := c.Get(ctx, 1, 2)
	if !ok || got != want {
		t.Errorf("get after set = (%v, %v), want (%v, true)", got, ok, want)
	}
	// Different key: no hit.
	if _, ok := c.Get(ctx, 1, 3); ok {
		t.Error("wrong key reported a hit")
	}
}
