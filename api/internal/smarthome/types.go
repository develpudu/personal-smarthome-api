package smarthome

import (
	"encoding/json"
	"fmt"
)

// Device es un dispositivo de la cuenta tal como lo devuelve device-list.
type Device struct {
	MAC          string       `json:"mac"`
	Nickname     string       `json:"nickname"`
	ProductModel string       `json:"product_model"`
	Category     string       `json:"device_category"`
	ConnState    int          `json:"conn_state"`
	Firmware     FlexString   `json:"firmware_ver"`
	UserRole     FlexString   `json:"user_role"`
	Params       DeviceParams `json:"device_params"`
}

// DeviceParams agrupa los parámetros de red reportados por el dispositivo.
type DeviceParams struct {
	IP   FlexString `json:"ip"`
	SSID FlexString `json:"ssid"`
	RSSI FlexString `json:"rssi"`
}

// Online indica si el dispositivo está conectado según el BFF.
func (d Device) Online() bool { return d.ConnState == 1 }

// IP devuelve la IP local reportada por el dispositivo (puede estar vacía).
func (d Device) IP() string { return d.Params.IP.String() }

// FlexString acepta strings o números en el JSON.
type FlexString string

func (f *FlexString) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		*f = FlexString(s)
		return nil
	}
	var n json.Number
	if err := json.Unmarshal(b, &n); err == nil {
		*f = FlexString(n.String())
		return nil
	}
	if string(b) == "null" {
		*f = ""
		return nil
	}
	return fmt.Errorf("FlexString: valor inesperado %s", string(b))
}

func (f FlexString) String() string { return string(f) }
