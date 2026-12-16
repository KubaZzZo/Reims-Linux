package driver

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/Nwflower/reims-go/pkg/pluginsdk"
)

type portForward struct {
	host, guest int
	kind        string
}

func parsePort(text string, min int) (int, error) {
	port, err := strconv.Atoi(text)
	if err != nil || port < min || port > 65535 || strconv.Itoa(port) != text {
		return 0, fmt.Errorf("expected decimal port %d–65535", min)
	}
	return port, nil
}

// One source of truth for reservations, inventory and QEMU user networking.
func (s Settings) forwards() ([]portForward, error) {
	var result []portForward
	used := map[int]bool{}
	if s.SSHPort != 0 {
		if s.SSHPort < 1024 || s.SSHPort > 65535 {
			return nil, fmt.Errorf("ssh_port must be 0 (disabled) or 1024–65535")
		}
		result = append(result, portForward{s.SSHPort, 22, "ssh"})
		used[s.SSHPort] = true
	}
	if s.PortForwards == "" {
		return result, nil
	}
	if len(s.PortForwards) > 1024 || strings.Count(s.PortForwards, ",") >= 32 {
		return nil, fmt.Errorf("port_forwards supports up to 32 TCP mappings and 1024 bytes")
	}
	for i, pair := range strings.Split(s.PortForwards, ",") {
		left, right, ok := strings.Cut(strings.TrimSpace(pair), ":")
		if !ok {
			return nil, fmt.Errorf("port_forwards entry %d requires host:guest", i+1)
		}
		host, err := parsePort(left, 1024)
		if err != nil {
			return nil, fmt.Errorf("port_forwards entry %d host: %w", i+1, err)
		}
		guest, err := parsePort(right, 1)
		if err != nil {
			return nil, fmt.Errorf("port_forwards entry %d guest: %w", i+1, err)
		}
		if used[host] {
			return nil, fmt.Errorf("duplicate loopback port %d", host)
		}
		used[host] = true
		result = append(result, portForward{host, guest, "tcp"})
	}
	return result, nil
}

func (s Settings) endpoints() []pluginsdk.VMEndpoint {
	ports, _ := s.forwards()
	var endpoints []pluginsdk.VMEndpoint
	for _, p := range ports {
		endpoints = append(endpoints, pluginsdk.VMEndpoint{Kind: p.kind, Host: "127.0.0.1", Port: p.host})
	}
	return endpoints
}

func (d *Driver) checkPortReservation(r Record) error {
	ports, err := r.Settings.forwards()
	if err != nil || len(ports) == 0 {
		return err
	}
	names, err := d.names()
	if err != nil {
		return err
	}
	used := map[int]bool{}
	for _, p := range ports {
		used[p.host] = true
	}
	for _, name := range names {
		if name == r.Name {
			continue
		}
		peer, err := d.load(name)
		if err != nil {
			return err
		}
		others, err := peer.Settings.forwards()
		if err != nil {
			return fmt.Errorf("VM %s: %w", name, err)
		}
		for _, p := range others {
			if used[p.host] {
				return fmt.Errorf("loopback port %d reserved by VM %s", p.host, name)
			}
		}
	}
	return nil
}
