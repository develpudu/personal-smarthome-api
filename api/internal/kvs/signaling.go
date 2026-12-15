// Package kvs implementa el signaling JSON de Kinesis Video Streams WebRTC.
package kvs

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/gorilla/websocket"
)

// SDP es el payload de los mensajes SDP_OFFER / SDP_ANSWER.
type SDP struct {
	Type string `json:"type"`
	SDP  string `json:"sdp"`
}

// ICECandidate es el payload de los mensajes ICE_CANDIDATE.
type ICECandidate struct {
	Candidate        string  `json:"candidate"`
	SDPMid           *string `json:"sdpMid,omitempty"`
	SDPMLineIndex    *uint16 `json:"sdpMLineIndex,omitempty"`
	UsernameFragment *string `json:"usernameFragment,omitempty"`
}

// Incoming es un mensaje recibido del servicio de signaling.
type Incoming struct {
	MessageType    string          `json:"messageType"`
	MessagePayload string          `json:"messagePayload"`
	SenderClientID string          `json:"senderClientId"`
	StatusResponse json.RawMessage `json:"statusResponse"`
	Raw            string          `json:"-"`
}

// Client es la conexión WebSocket de signaling.
type Client struct {
	conn    *websocket.Conn
	writeMu sync.Mutex
}

// Dial abre la conexión WebSocket contra la URL pre-firmada.
func Dial(ctx context.Context, url string) (*Client, error) {
	conn, resp, err := websocket.DefaultDialer.DialContext(ctx, url, nil)
	if err != nil {
		if resp != nil {
			resp.Body.Close()
			return nil, fmt.Errorf("dial signaling (HTTP %d): %w", resp.StatusCode, err)
		}
		return nil, fmt.Errorf("dial signaling: %w", err)
	}
	return &Client{conn: conn}, nil
}

// ReadMessage lee el próximo mensaje del servicio.
func (c *Client) ReadMessage() (Incoming, error) {
	var msg Incoming
	_, data, err := c.conn.ReadMessage()
	if err != nil {
		return msg, err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return msg, nil
	}
	if err := json.Unmarshal(data, &msg); err != nil {
		return msg, fmt.Errorf("mensaje de signaling inválido (%d bytes): %w", len(data), err)
	}
	msg.Raw = string(data)
	if len(msg.Raw) > 300 {
		msg.Raw = msg.Raw[:300] + "…"
	}
	return msg, nil
}

// SendOffer envía una oferta SDP.
func (c *Client) SendOffer(sdp SDP) error { return c.send("SDP_OFFER", sdp) }

// SendICECandidate envía un candidato ICE.
func (c *Client) SendICECandidate(cand ICECandidate) error { return c.send("ICE_CANDIDATE", cand) }

func (c *Client) send(action string, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	msg := map[string]any{
		"action":         action,
		"messagePayload": base64.StdEncoding.EncodeToString(raw),
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return c.conn.WriteJSON(msg)
}

// Close cierra la conexión.
func (c *Client) Close() error { return c.conn.Close() }

// DecodePayload decodifica el messagePayload base64 de un mensaje.
func DecodePayload(msg Incoming, out any) error {
	raw, err := base64.StdEncoding.DecodeString(msg.MessagePayload)
	if err != nil {
		raw, err = base64.RawStdEncoding.DecodeString(msg.MessagePayload)
	}
	if err != nil {
		return fmt.Errorf("payload base64 inválido: %w", err)
	}
	return json.Unmarshal(raw, out)
}
