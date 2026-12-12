package fit

import (
	"context"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
)

const stateJSON = `{"devices":[{"name":"cpu","present":true,"ram_total_mb":100000},
{"name":"gpu","present":true,"vram_total_mb":24000},{"name":"igpu","present":true,"ram_total_mb":100000}],
"leases":[{"device":"gpu","vram_mb":22000},{"device":"cpu","ram_mb":800},{"device":"igpu","ram_mb":200}]}`

func TestResourcedReadings(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/state" {
			t.Errorf("path = %s", r.URL.Path)
		}
		w.Write([]byte(stateJSON))
	}))
	defer srv.Close()
	got, err := Resourced{URL: srv.URL + "/"}.Readings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(got.FreeVRAMGB-2000/1024.0) > 1e-9 || math.Abs(got.FreeRAMGB-99000/1024.0) > 1e-9 {
		t.Fatalf("readings = %+v", got)
	}
}

func TestResourcedErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no", http.StatusInternalServerError)
	}))
	defer srv.Close()
	if _, err := (Resourced{URL: srv.URL}).Readings(context.Background()); err == nil {
		t.Fatal("want error on 500")
	}
}
