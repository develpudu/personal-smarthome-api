package smarthome

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeSource struct {
	mu            sync.Mutex
	token         string
	nextToken     string
	calls         atomic.Int32
	invalidations atomic.Int32
}

func (f *fakeSource) Token(context.Context) (string, error) {
	f.calls.Add(1)
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.token, nil
}

func (f *fakeSource) Invalidate() {
	f.invalidations.Add(1)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.nextToken != "" {
		f.token = f.nextToken
	}
}

func (f *fakeSource) Describe() string  { return "fake" }
func (f *fakeSource) Expiry() time.Time { return time.Time{} }

func TestClientRenuevaYReintentaUnaVez(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Header.Get("H-AccessToken") != "nuevo" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"code":"401","message":"unauthorized"}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": "1",
			"data": []map[string]any{{"mac": "AA", "nickname": "Patio"}},
		})
	}))
	defer srv.Close()

	src := &fakeSource{token: "viejo", nextToken: "nuevo"}
	client := NewClient(srv.URL, src, "uid")

	devices, err := client.Devices(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(devices) != 1 || devices[0].Nickname != "Patio" {
		t.Fatalf("devices = %+v", devices)
	}
	if requests.Load() != 2 {
		t.Fatalf("requests = %d, se esperaban 2", requests.Load())
	}
	if src.invalidations.Load() != 1 {
		t.Fatalf("invalidaciones = %d", src.invalidations.Load())
	}
}

func TestClientNoReintentaSiElTokenNoCambia(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"code":"401"}`))
	}))
	defer srv.Close()

	src := &fakeSource{token: "igual"}
	client := NewClient(srv.URL, src, "uid")

	if err := func() error { _, err := client.Devices(context.Background()); return err }(); err == nil {
		t.Fatal("se esperaba error")
	}
	if requests.Load() != 1 {
		t.Fatalf("requests = %d, se esperaba 1", requests.Load())
	}
}
