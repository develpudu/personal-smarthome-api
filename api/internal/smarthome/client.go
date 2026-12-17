// Package smarthome es el cliente del BFF de Personal Smarthome.
// Todo lo específico de la API del proveedor queda aislado acá.
package smarthome

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/develpudu/personal-smarthome-api/api/internal/auth"
)

// ErrUnauthorized indica token inválido o vencido.
var ErrUnauthorized = errors.New("token inválido o vencido (renovalo desde la web de Smarthome)")

// Client habla con el BFF usando el header H-AccessToken.
type Client struct {
	baseURL   string
	auth      auth.Source
	deviceUID string
	http      *http.Client
}

// NewClient crea un cliente. El deviceUID identifica a este terminal
// frente al BFF, igual que hace la web con su cookie deviceUID.
// Si viene vacío se genera uno aleatorio (el BFF puede rechazarlo con
// PhoneInfoNotExist en endpoints que requieren un terminal registrado).
func NewClient(baseURL string, authSrc auth.Source, deviceUID string) *Client {
	if deviceUID == "" {
		deviceUID = newUUID()
	}
	return &Client{
		baseURL:   strings.TrimRight(baseURL, "/"),
		auth:      authSrc,
		deviceUID: deviceUID,
		http:      &http.Client{Timeout: 30 * time.Second},
	}
}

// TokenExpiry devuelve el vencimiento informativo del token actual.
func (c *Client) TokenExpiry() time.Time { return c.auth.Expiry() }

// Devices lista los dispositivos de la cuenta.
func (c *Client) Devices(ctx context.Context) ([]Device, error) {
	var devices []Device
	if err := c.post(ctx, "/hualai/device/device-list", nil, &devices); err != nil {
		return nil, err
	}
	return devices, nil
}

// WebRTCData son los datos de signaling que entrega el BFF para una cámara.
type WebRTCData struct {
	WSSSignURL string `json:"wss_sign_url"`
	ClientID   string `json:"client_id"`
	ICEURI     ICEURI `json:"ice_uri"`
}

// ICEURI contiene los servidores ICE que da el proveedor.
type ICEURI struct {
	STUNURI     string       `json:"stun_uri"`
	TURNURIList []TURNServer `json:"turn_uri_list"`
}

// TURNServer es un servidor TURN con credenciales efímeras.
type TURNServer struct {
	URIs     StringList `json:"uris"`
	Username string     `json:"username"`
	Password string     `json:"password"`
}

// StringList acepta un string o un array de strings en el JSON.
type StringList []string

func (l *StringList) UnmarshalJSON(b []byte) error {
	var one string
	if err := json.Unmarshal(b, &one); err == nil {
		*l = StringList{one}
		return nil
	}
	var many []string
	if err := json.Unmarshal(b, &many); err != nil {
		return err
	}
	*l = many
	return nil
}

// DeviceWebRTC pide al BFF la URL de signaling y los servidores ICE
// para abrir el stream de una cámara.
func (c *Client) DeviceWebRTC(ctx context.Context, mac string) (WebRTCData, error) {
	var data WebRTCData
	err := c.post(ctx, "/hualai/device/get-device-webrtc", map[string]any{"device_mac": mac}, &data)
	return data, err
}

func (c *Client) post(ctx context.Context, path string, payload map[string]any, out any) error {
	if payload == nil {
		payload = map[string]any{}
	}
	payload["request_id"] = newUUID()
	payload["terminal_id"] = c.deviceUID
	payload["phone_id"] = c.deviceUID

	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	token, err := c.auth.Token(ctx)
	if err != nil {
		return err
	}
	err = c.doPost(ctx, path, body, token, out)
	if errors.Is(err, ErrUnauthorized) {
		// El token dejó de servir: renovar y reintentar una sola vez.
		c.auth.Invalidate()
		if newToken, terr := c.auth.Token(ctx); terr == nil && newToken != token {
			return c.doPost(ctx, path, body, newToken, out)
		}
	}
	return err
}

func (c *Client) doPost(ctx context.Context, path string, body []byte, token string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("H-AccessToken", token)

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("no se pudo contactar el BFF: %w", err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return fmt.Errorf("leyendo respuesta: %w", err)
	}

	var env struct {
		Code    json.RawMessage `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return fmt.Errorf("respuesta inesperada (HTTP %d): %s", resp.StatusCode, truncate(string(raw), 200))
	}

	code := codeString(env.Code)
	if resp.StatusCode == http.StatusUnauthorized || code == "401" {
		return ErrUnauthorized
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, truncate(string(raw), 200))
	}
	if code != "1" {
		return fmt.Errorf("el BFF devolvió code=%s: %s", code, env.Message)
	}
	if out != nil && len(env.Data) > 0 && string(env.Data) != "null" {
		return json.Unmarshal(env.Data, out)
	}
	return nil
}

func codeString(raw json.RawMessage) string {
	s := strings.TrimSpace(string(raw))
	s = strings.Trim(s, `"`)
	if s == "" {
		return "?"
	}
	return s
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func newUUID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "unknown-device"
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}
