package auth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func jwtWithExp(exp int64) string {
	h := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`))
	p := base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf(`{"exp":%d}`, exp)))
	return h + "." + p + ".firma"
}

func TestSessionCookieSourceCacheEInvalidacion(t *testing.T) {
	var calls atomic.Int32
	token := jwtWithExp(2000000000)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/api/auth/session" {
			t.Errorf("path = %q", r.URL.Path)
		}
		if got := r.Header.Get("Cookie"); got != "sid=abc" {
			t.Errorf("cookie = %q", got)
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"token": token})
	}))
	defer srv.Close()

	src := NewSessionCookie(srv.URL, "sid=abc")
	ctx := context.Background()

	got, err := src.Token(ctx)
	if err != nil || got != token {
		t.Fatalf("Token() = %q, %v", got, err)
	}
	if exp := src.Expiry(); !exp.Equal(time.Unix(2000000000, 0)) {
		t.Fatalf("Expiry() = %v", exp)
	}

	// cacheado: no vuelve a pedir
	if _, err := src.Token(ctx); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatalf("llamadas = %d, se esperaba 1", calls.Load())
	}

	// invalidado: vuelve a pedir
	src.Invalidate()
	if _, err := src.Token(ctx); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatalf("llamadas = %d, se esperaba 2", calls.Load())
	}
}

func TestSessionCookieSinToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	src := NewSessionCookie(srv.URL, "sid=vacia")
	if _, err := src.Token(context.Background()); !errors.Is(err, ErrNoToken) {
		t.Fatalf("err = %v, se esperaba ErrNoToken", err)
	}
}

func TestTokenVencidoSigueDisponible(t *testing.T) {
	// El token se usa aunque exp ya haya pasado: la renovación es reactiva.
	expired := jwtWithExp(1000)
	src := NewStatic(expired)
	got, err := src.Token(context.Background())
	if err != nil || got != expired {
		t.Fatalf("Token() = %q, %v", got, err)
	}
}

func TestChainSource(t *testing.T) {
	primary := NewStatic("primario")
	memory := NewMemory()
	src := NewChain(memory, primary)
	ctx := context.Background()

	if got, _ := src.Token(ctx); got != "primario" {
		t.Fatalf("Token() = %q", got)
	}
	memory.Set("inyectado")
	if got, _ := src.Token(ctx); got != "inyectado" {
		t.Fatalf("Token() = %q", got)
	}
	src.Invalidate()
	if _, err := src.Token(ctx); err == nil {
		t.Fatal("se esperaba error tras invalidar todos los sources")
	}
}

func TestChainSourceCaeAlSiguiente(t *testing.T) {
	// Un source que falla no debe impedir el token manual.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	src := NewChain(NewSessionCookie(srv.URL, "sid=vacia"), NewStatic("manual"))
	if got, err := src.Token(context.Background()); err != nil || got != "manual" {
		t.Fatalf("Token() = %q, %v", got, err)
	}
}
