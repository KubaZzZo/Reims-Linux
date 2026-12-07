package poc

import "fmt"

// ResolveGraphics selects the tested responsive desktop configuration only
// when every pinned profile setting matches. It is a pre-launch policy, never
// a runtime failure fallback. Explicit modes are preserved for existing VMs.
func ResolveGraphics(c Config, requested, display string) (string, error) {
	if display == "" {
		display = "sdl"
	}
	if display != "sdl" && display != "none" {
		return "", fmt.Errorf("display 必须为 sdl 或 none")
	}
	switch requested {
	case "auto":
		if display == "sdl" && c.Profile == "winq-emu-alpha10" && c.Version == "11.0.0" && c.CPU == "host" && c.IRQChip == "on" && c.Firmware.Layout == "split" {
			return "virgl", nil
		}
		return "2d", nil
	case "2d", "virgl", "venus":
		return requested, nil
	default:
		return "", fmt.Errorf("gpu 必须为 auto、2d、virgl 或 venus")
	}
}
