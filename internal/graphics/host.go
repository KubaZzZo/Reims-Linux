// Package graphics keeps host inventory separate from runtime declarations and
// guest rendering evidence. An installed adapter never proves an API works.
package graphics

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

type Adapter struct {
	Name          string `json:"name"`
	Description   string `json:"description"`
	HardwareID    string `json:"hardware_id"`
	VendorID      string `json:"vendor_id"`
	DeviceID      string `json:"device_id"`
	DriverVersion string `json:"driver_version"`
}

type Host struct {
	Source   string    `json:"source"`
	Adapters []Adapter `json:"adapters"`
	Error    string    `json:"error,omitempty"`
}

// RawAdapter is intentionally platform independent so disconnected, virtual,
// duplicate and malformed inventory can be tested without a Windows machine.
type RawAdapter struct {
	Name, Description, HardwareID, DriverVersion string
	// Active means present and started, including a render-only hybrid GPU.
	// It does not mean attached to the Windows desktop.
	Active, Disconnected, Remote, Mirroring bool
}

var pciID = regexp.MustCompile(`(?i)^PCI\\VEN_([0-9A-F]{4})&DEV_([0-9A-F]{4})(?:&|$)`)

func Inventory(raw []RawAdapter) ([]Adapter, error) {
	if len(raw) > 64 {
		return nil, fmt.Errorf("display adapter enumeration exceeded 64 entries")
	}
	var out []Adapter
	seen := map[string]bool{}
	for _, a := range raw {
		if len(a.Name) > 1024 || len(a.Description) > 1024 || len(a.HardwareID) > 1024 || len(a.DriverVersion) > 256 {
			return nil, fmt.Errorf("display adapter identity exceeds bounded field size")
		}
		id := pciID.FindStringSubmatch(a.HardwareID)
		if !a.Active || a.Disconnected || a.Remote || a.Mirroring || len(id) != 3 {
			continue
		}
		// Software/virtual PCI adapters are not GPU acceleration candidates.
		vendor := strings.ToUpper(id[1])
		if vendor != "10DE" && vendor != "8086" && vendor != "1002" {
			continue
		}
		key := strings.ToUpper(a.HardwareID) + "|" + strings.ToUpper(a.Name)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, Adapter{a.Name, a.Description, strings.ToUpper(a.HardwareID), vendor, strings.ToUpper(id[2]), strings.TrimSpace(a.DriverVersion)})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].HardwareID == out[j].HardwareID {
			return out[i].Name < out[j].Name
		}
		return out[i].HardwareID < out[j].HardwareID
	})
	return out, nil
}

// PoCVirGLCandidate recognizes only the model with recorded hardware GLX
// evidence in docs/poc-results.md. Driver presence is required, but its version
// is inventory, not a claim that this installed driver has been validated.
func (h Host) PoCVirGLCandidate() bool {
	if h.Error != "" {
		return false
	}
	for _, a := range h.Adapters {
		if a.VendorID == "10DE" && a.DriverVersion != "" && strings.EqualFold(a.Description, "NVIDIA GeForce RTX 4050 Laptop GPU") {
			return true
		}
	}
	return false
}

type Detector func(context.Context) Host
