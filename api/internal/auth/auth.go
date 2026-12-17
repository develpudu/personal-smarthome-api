// Package auth administra el token H-AccessToken de Personal Smarthome.
//
// La renovación es reactiva: el token se usa mientras funcione y solo se
// invalida cuando el BFF lo rechaza. El claim exp es informativo, nunca
// descarta un token que todavía pueda servir.
package auth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ErrNoToken indica que no hay token disponible (falta configurarlo o venció).
var ErrNoToken = errors.New("no hay token disponible")

// Source provee el token actual y permite invalidarlo cuando el BFF lo rechaza.
type Source interface {
	Token(ctx context.Context) (string, error)
	Invalidate()
	Describe() string
	// Expiry devuelve el vencimiento del token actual según su claim exp,
	// sin realizar llamadas de red. Cero si se desconoce.
	Expiry() time.Time
}

// StaticSource devuelve siempre el mismo token (modo manual).
type StaticSource struct {
	token   string
	invalid atomic.Bool
}

// NewStatic crea un source con un token fijo.
func NewStatic(token string) *StaticSource { return &StaticSource{token: token} }

// Token devuelve el token fijo.
func (s *StaticSource) Token(context.Context) (string, error) {
	if s.invalid.Load() || s.token == "" {
		return "", ErrNoToken
	}
	return s.token, nil
}

// Invalidate marca el token fijo como rechazado.
func (s *StaticSource) Invalidate() { s.invalid.Store(true) }

// Describe identifica el source.
func (s *StaticSource) Describe() string { return "static" }

// Expiry decodifica exp del token.
func (s *StaticSource) Expiry() time.Time { return Expiry(s.token) }

// MemorySource guarda un token inyectado en caliente (POST /auth/token).
type MemorySource struct {
	mu    sync.RWMutex
	token string
}

// NewMemory crea un source vacío.
func NewMemory() *MemorySource { return &MemorySource{} }

// Set reemplaza el token.
func (m *MemorySource) Set(token string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.token = token
}

// Token devuelve el token inyectado.
func (m *MemorySource) Token(context.Context) (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.token == "" {
		return "", ErrNoToken
	}
	return m.token, nil
}

// Invalidate descarta el token inyectado.
func (m *MemorySource) Invalidate() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.token = ""
}

// Describe identifica el source.
func (m *MemorySource) Describe() string { return "memory" }

// Expiry decodifica exp del token inyectado.
func (m *MemorySource) Expiry() time.Time {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return Expiry(m.token)
}

// SessionCookieSource obtiene un token fresco desde /api/auth/session
// usando la cookie de sesión de NextAuth (httpOnly).
type SessionCookieSource struct {
	webURL string
	cookie string
	http   *http.Client

	mu      sync.Mutex
	cached  string
	invalid bool
}

// NewSessionCookie crea el source. webURL es el origen de la web, por ejemplo
// https://web.smarthome.personal.com.ar. cookie puede ser el valor solo o un
// Cookie header completo (varias cookies separadas por "; ").
func NewSessionCookie(webURL, cookie string) *SessionCookieSource {
	cookie = strings.TrimSpace(cookie)
	if cookie != "" && !strings.Contains(cookie, "=") {
		cookie = "__Secure-next-auth.session-token=" + cookie
	}
	return &SessionCookieSource{
		webURL: strings.TrimRight(webURL, "/"),
		cookie: cookie,
		http:   &http.Client{Timeout: 20 * time.Second},
	}
}

// Token devuelve el token cacheado o consulta la sesión si fue invalidado.
func (s *SessionCookieSource) Token(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cached != "" && !s.invalid {
		return s.cached, nil
	}
	token, err := s.fetch(ctx)
	if err != nil {
		return "", err
	}
	s.cached = token
	s.invalid = false
	return token, nil
}

// Invalidate fuerza a consultar la sesión en el próximo Token.
func (s *SessionCookieSource) Invalidate() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.invalid = true
}

// Describe identifica el source.
func (s *SessionCookieSource) Describe() string { return "session-cookie" }

// Expiry decodifica exp del token cacheado (no hace red).
func (s *SessionCookieSource) Expiry() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return Expiry(s.cached)
}

func (s *SessionCookieSource) fetch(ctx context.Context) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.webURL+"/api/auth/session", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Cookie", s.cookie)
	req.Header.Set("Accept", "application/json")

	resp, err := s.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("no se pudo consultar la sesión: %w", err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("sesión: HTTP %d", resp.StatusCode)
	}
	var out struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", fmt.Errorf("sesión: respuesta inválida: %w", err)
	}
	if out.Token == "" {
		return "", fmt.Errorf("%w: la cookie de sesión no devolvió token (¿vencida o incompleta? si NextAuth la dividió, incluí .0, .1, ... separadas por \"; \")", ErrNoToken)
	}
	return out.Token, nil
}

// FallbackSource prioriza el token inyectado en memoria y cae al primario.
type FallbackSource struct {
	memory  *MemorySource
	primary Source
}

// NewFallback combina un MemorySource con el source primario.
func NewFallback(memory *MemorySource, primary Source) *FallbackSource {
	return &FallbackSource{memory: memory, primary: primary}
}

// Token usa memoria si tiene token; si no, el primario.
func (f *FallbackSource) Token(ctx context.Context) (string, error) {
	if token, err := f.memory.Token(ctx); err == nil {
		return token, nil
	}
	return f.primary.Token(ctx)
}

// Invalidate invalida ambos sources.
func (f *FallbackSource) Invalidate() {
	f.memory.Invalidate()
	f.primary.Invalidate()
}

// Describe identifica el source.
func (f *FallbackSource) Describe() string { return "fallback(" + f.primary.Describe() + ")" }

// Expiry devuelve el vencimiento del token vigente.
func (f *FallbackSource) Expiry() time.Time {
	if exp := f.memory.Expiry(); !exp.IsZero() {
		return exp
	}
	return f.primary.Expiry()
}

// ChainSource prueba varios sources en orden y devuelve el primero que
// entregue un token. Sirve para combinar memoria -> cookie de sesión -> token
// manual: si la cookie no sirve, el token manual sigue funcionando.
type ChainSource struct {
	sources []Source
}

// NewChain arma la cadena en el orden indicado.
func NewChain(sources ...Source) *ChainSource {
	return &ChainSource{sources: sources}
}

// Token devuelve el primer token disponible.
func (c *ChainSource) Token(ctx context.Context) (string, error) {
	var errs []error
	for _, src := range c.sources {
		token, err := src.Token(ctx)
		if err == nil {
			return token, nil
		}
		errs = append(errs, err)
	}
	if len(errs) == 0 {
		return "", ErrNoToken
	}
	return "", errors.Join(errs...)
}

// Invalidate invalida todos los sources de la cadena.
func (c *ChainSource) Invalidate() {
	for _, src := range c.sources {
		src.Invalidate()
	}
}

// Describe identifica la cadena.
func (c *ChainSource) Describe() string {
	names := make([]string, 0, len(c.sources))
	for _, src := range c.sources {
		names = append(names, src.Describe())
	}
	return "chain(" + strings.Join(names, ">") + ")"
}

// Expiry devuelve el primer vencimiento conocido.
func (c *ChainSource) Expiry() time.Time {
	for _, src := range c.sources {
		if exp := src.Expiry(); !exp.IsZero() {
			return exp
		}
	}
	return time.Time{}
}

// Expiry decodifica el claim exp de un JWT sin validar la firma.
func Expiry(token string) time.Time {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return time.Time{}
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return time.Time{}
	}
	var claims struct {
		Exp int64 `json:"exp"`
	}
	if json.Unmarshal(payload, &claims) != nil || claims.Exp == 0 {
		return time.Time{}
	}
	return time.Unix(claims.Exp, 0)
}
