// Package config carga la configuración desde variables de entorno,
// con soporte opcional de un archivo .env en el directorio actual.
package config

import (
	"bufio"
	"os"
	"strings"
)

// DefaultBaseURL es el BFF de Personal Smarthome.
const DefaultBaseURL = "https://web.smarthome.personal.com.ar/bffapi/smart-home"

// DefaultWebURL es el origen de la web de Smarthome.
const DefaultWebURL = "https://web.smarthome.personal.com.ar"

// Config es la configuración del binario.
type Config struct {
	Token         string
	SessionCookie string
	WebURL        string
	BaseURL       string
	DeviceUID     string
	ICEMode       string
	LocalAPIKey   string
}

// Load lee .env (si existe) y luego las variables de entorno.
// Las variables de entorno ya definidas tienen prioridad sobre .env.
func Load() Config {
	loadDotEnv(".env")

	cfg := Config{
		Token:         os.Getenv("SMARTHOME_TOKEN"),
		SessionCookie: os.Getenv("SMARTHOME_SESSION_COOKIE"),
		WebURL:        os.Getenv("SMARTHOME_WEB_URL"),
		BaseURL:       os.Getenv("SMARTHOME_BASE_URL"),
		DeviceUID:     os.Getenv("SMARTHOME_DEVICE_UID"),
		ICEMode:       strings.ToLower(os.Getenv("SMARTHOME_ICE_MODE")),
		LocalAPIKey:   os.Getenv("SMARTHOME_LOCAL_API_KEY"),
	}
	if cfg.WebURL == "" {
		cfg.WebURL = DefaultWebURL
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = DefaultBaseURL
	}
	return cfg
}

func loadDotEnv(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.Trim(strings.TrimSpace(value), `"'`)
		if key != "" && os.Getenv(key) == "" {
			_ = os.Setenv(key, value)
		}
	}
}
