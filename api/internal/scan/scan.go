// Package scan descubre servicios locales en las IPs de las cámaras.
package scan

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"time"
)

// Result es el resultado de probar un puerto.
type Result struct {
	Port string
	Open bool
	Err  error
}

// Ports prueba una lista de puertos TCP en la IP indicada.
func Ports(ctx context.Context, ip string, ports []int, timeout time.Duration) []Result {
	out := make([]Result, 0, len(ports))
	for _, port := range ports {
		res := Result{Port: strconv.Itoa(port)}
		d := net.Dialer{Timeout: timeout}
		conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(ip, res.Port))
		if err != nil {
			res.Err = err
		} else {
			res.Open = true
			_ = conn.Close()
		}
		out = append(out, res)
	}
	return out
}

// ParsePorts convierte "554,8554,80" en []int.
func ParsePorts(s string) ([]int, error) {
	var ports []int
	for _, part := range split(s, ',') {
		if part == "" {
			continue
		}
		p, err := strconv.Atoi(part)
		if err != nil || p <= 0 || p > 65535 {
			return nil, fmt.Errorf("puerto inválido: %q", part)
		}
		ports = append(ports, p)
	}
	if len(ports) == 0 {
		return nil, fmt.Errorf("sin puertos para probar")
	}
	return ports, nil
}

func split(s string, sep byte) []string {
	var out []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == sep {
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	return append(out, s[start:])
}
