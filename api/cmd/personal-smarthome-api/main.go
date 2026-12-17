// personal-smarthome-api: puente entre Personal Smarthome y consumidores locales.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/develpudu/personal-smarthome-api/api/internal/auth"
	"github.com/develpudu/personal-smarthome-api/api/internal/config"
	"github.com/develpudu/personal-smarthome-api/api/internal/scan"
	"github.com/develpudu/personal-smarthome-api/api/internal/smarthome"
	"github.com/develpudu/personal-smarthome-api/api/internal/stream"
)

// version se inyecta en build con -ldflags "-X main.version=...".
var version = "dev"

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	cmd := "devices"
	if len(args) > 0 {
		cmd = args[0]
		args = args[1:]
	}
	switch cmd {
	case "devices":
		return runDevices(args)
	case "scan":
		return runScan(args)
	case "stream":
		return runStream(args)
	case "version":
		fmt.Println("personal-smarthome-api", version)
		return nil
	case "help", "-h", "--help":
		usage()
		return nil
	default:
		usage()
		return fmt.Errorf("comando desconocido %q", cmd)
	}
}

func usage() {
	fmt.Print(`uso: personal-smarthome-api <comando>

comandos:
  devices [--json] [--category Camera]   lista los dispositivos de la cuenta
  scan [--ports 554,8554,80] [--timeout]  prueba puertos en la IP local de cada cámara
  stream [--mac MAC ...] [--rtsp :8554] [--http :8080]
                                         transmite las cámaras por RTSP + snapshot
  version                                muestra la versión

El token se toma de SMARTHOME_TOKEN o SMARTHOME_SESSION_COOKIE (o de .env).
`)
}

func newLogger() *slog.Logger {
	level := slog.LevelInfo
	if os.Getenv("SMARTHOME_DEBUG") != "" {
		level = slog.LevelDebug
	}
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
}

func loadClient() (config.Config, *smarthome.Client, auth.Source, *auth.MemorySource, error) {
	cfg := config.Load()
	memory := auth.NewMemory()

	sources := []auth.Source{memory}
	if cfg.SessionCookie != "" {
		sources = append(sources, auth.NewSessionCookie(cfg.WebURL, cfg.SessionCookie))
	}
	if cfg.Token != "" {
		sources = append(sources, auth.NewStatic(cfg.Token))
	}
	if len(sources) == 1 {
		return cfg, nil, nil, memory, errors.New("falta SMARTHOME_TOKEN o SMARTHOME_SESSION_COOKIE (exportalo o ponelo en .env)")
	}
	src := auth.NewChain(sources...)
	return cfg, smarthome.NewClient(cfg.BaseURL, src, cfg.DeviceUID), src, memory, nil
}

func signalContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt)
}

func runDevices(args []string) error {
	fs := flag.NewFlagSet("devices", flag.ExitOnError)
	asJSON := fs.Bool("json", false, "salida JSON")
	category := fs.String("category", "", "filtra por categoría (Camera, Sensor, Gateway)")
	_ = fs.Parse(args)

	cfg, client, _, _, err := loadClient()
	if err != nil {
		return err
	}
	_ = cfg

	ctx, stop := signalContext()
	defer stop()

	printTokenExpiry(client)
	devices, err := client.Devices(ctx)
	if err != nil {
		return err
	}
	if *category != "" {
		filtered := devices[:0]
		for _, d := range devices {
			if d.Category == *category {
				filtered = append(filtered, d)
			}
		}
		devices = filtered
	}

	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(devices)
	}
	printDevices(devices)
	return nil
}

func printTokenExpiry(client *smarthome.Client) {
	exp := client.TokenExpiry()
	if exp.IsZero() {
		return
	}
	if time.Now().After(exp) {
		fmt.Fprintf(os.Stderr, "atención: el token expiró (%s)\n", exp.Format(time.RFC3339))
		return
	}
	fmt.Fprintf(os.Stderr, "token válido hasta %s\n", exp.Format("2006-01-02 15:04:05"))
}

func printDevices(devices []smarthome.Device) {
	if len(devices) == 0 {
		fmt.Println("sin dispositivos")
		return
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tCATEGORY\tMODEL\tMAC\tIP\tONLINE\tRSSI")
	for _, d := range devices {
		online := "no"
		if d.Online() {
			online = "sí"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			d.Nickname, d.Category, d.ProductModel, d.MAC, d.IP(), online, d.Params.RSSI)
	}
	_ = w.Flush()
}

func runScan(args []string) error {
	fs := flag.NewFlagSet("scan", flag.ExitOnError)
	portsStr := fs.String("ports", "554,8554,80,8000", "puertos TCP a probar")
	timeout := fs.Duration("timeout", 800*time.Millisecond, "timeout por puerto")
	_ = fs.Parse(args)

	ports, err := scan.ParsePorts(*portsStr)
	if err != nil {
		return err
	}

	_, client, _, _, err := loadClient()
	if err != nil {
		return err
	}
	ctx, stop := signalContext()
	defer stop()

	devices, err := client.Devices(ctx)
	if err != nil {
		return err
	}
	found := false
	for _, d := range devices {
		if d.Category != "Camera" || d.IP() == "" {
			continue
		}
		found = true
		fmt.Printf("%s (%s) %s\n", d.Nickname, d.MAC, d.IP())
		for _, res := range scan.Ports(ctx, d.IP(), ports, *timeout) {
			state := "cerrado"
			if res.Open {
				state = "ABIERTO"
			}
			fmt.Printf("  %s:%-5s %s\n", d.IP(), res.Port, state)
		}
	}
	if !found {
		fmt.Println("no hay cámaras con IP local reportada")
	}
	return nil
}

type macList []string

func (m *macList) String() string { return strings.Join(*m, ",") }

func (m *macList) Set(v string) error {
	*m = append(*m, v)
	return nil
}

func runStream(args []string) error {
	fs := flag.NewFlagSet("stream", flag.ExitOnError)
	var macs macList
	fs.Var(&macs, "mac", "MAC de la cámara (repetible). Sin --mac se transmiten todas")
	rtspAddr := fs.String("rtsp", ":8554", "dirección del servidor RTSP (TCP)")
	httpAddr := fs.String("http", ":8080", "dirección HTTP (snapshot y health)")
	ffmpegPath := fs.String("ffmpeg", "ffmpeg", "binario ffmpeg")
	snapshotTTL := fs.Duration("snapshot-ttl", time.Second, "caché del snapshot")
	_ = fs.Parse(args)

	cfg, client, authSrc, tokenSink, err := loadClient()
	if err != nil {
		return err
	}

	ctx, stop := signalContext()
	defer stop()

	printTokenExpiry(client)
	devices, err := client.Devices(ctx)
	if err != nil {
		return err
	}

	selected := selectCameras(devices, macs)
	if len(selected) == 0 {
		return errors.New("no se encontraron cámaras con ese filtro")
	}

	svc := stream.New(client, stream.Options{
		RTSPAddr:    *rtspAddr,
		HTTPAddr:    *httpAddr,
		FFmpegPath:  *ffmpegPath,
		SnapshotTTL: *snapshotTTL,
		ICEMode:     cfg.ICEMode,
		AuthSource:  authSrc,
		TokenSink:   tokenSink,
		LocalAPIKey: cfg.LocalAPIKey,
	}, newLogger())

	for _, d := range selected {
		if err := svc.AddCamera(d); err != nil {
			return fmt.Errorf("cámara %s: %w", d.Nickname, err)
		}
	}
	return svc.Run(ctx)
}

func selectCameras(devices []smarthome.Device, macs []string) []smarthome.Device {
	want := make(map[string]bool, len(macs))
	for _, mac := range macs {
		want[stream.Slug(mac)] = true
	}
	var out []smarthome.Device
	for _, d := range devices {
		if d.Category != "Camera" {
			continue
		}
		if len(want) > 0 && !want[stream.Slug(d.MAC)] {
			continue
		}
		out = append(out, d)
	}
	return out
}
