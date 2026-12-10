package graphics

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

func TestInventoryFiltersAndStableFields(t *testing.T) {
	physical := RawAdapter{Name: `\\.\DISPLAY2`, Description: "NVIDIA GeForce RTX 4050 Laptop GPU", HardwareID: `PCI\VEN_10de&DEV_28a1&SUBSYS_12345678`, DriverVersion: "32.0.15.7000", Active: true}
	intel := RawAdapter{Name: `\\.\DISPLAY1`, Description: "Intel Iris Xe", HardwareID: `PCI\VEN_8086&DEV_9A49&SUBSYS_12345678`, DriverVersion: "31.0.1", Active: true}
	for _, tc := range []struct {
		name   string
		change func(*RawAdapter)
	}{
		{"inactive", func(a *RawAdapter) { a.Active = false }},
		{"disconnected", func(a *RawAdapter) { a.Disconnected = true }},
		{"remote", func(a *RawAdapter) { a.Remote = true }},
		{"mirroring", func(a *RawAdapter) { a.Mirroring = true }},
		{"virtual-pci", func(a *RawAdapter) { a.HardwareID = `PCI\VEN_15AD&DEV_0405` }},
		{"software", func(a *RawAdapter) { a.HardwareID = `ROOT\BasicDisplay` }},
		{"malformed", func(a *RawAdapter) { a.HardwareID = `PCI\VEN_10DE&DEV_28A1junk` }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := physical
			tc.change(&a)
			got, err := Inventory([]RawAdapter{a, intel, intel})
			if err != nil || len(got) != 1 || got[0].VendorID != "8086" || got[0].DriverVersion != intel.DriverVersion {
				t.Fatalf("inventory %+v %v", got, err)
			}
		})
	}
	a, err := Inventory([]RawAdapter{intel, physical})
	if err != nil {
		t.Fatal(err)
	}
	b, err := Inventory([]RawAdapter{physical, intel, physical})
	if err != nil || !reflect.DeepEqual(a, b) || a[0].HardwareID != `PCI\VEN_10DE&DEV_28A1&SUBSYS_12345678` || a[0].DeviceID != "28A1" {
		t.Fatalf("unstable/incorrect fields: %+v %+v %v", a, b, err)
	}
	if _, err := Inventory(make([]RawAdapter, 65)); err == nil {
		t.Fatal("unbounded inventory accepted")
	}
	physical.Description = strings.Repeat("x", 1025)
	if got, err := Inventory([]RawAdapter{physical}); err == nil || len(got) != 0 {
		t.Fatal("oversize adapter identity trusted")
	}
}

func TestPoCCandidateFailsConservatively(t *testing.T) {
	a := Adapter{Description: "NVIDIA GeForce RTX 4050 Laptop GPU", VendorID: "10DE", DriverVersion: "32.0.1"}
	h := Host{Adapters: []Adapter{a}}
	if !h.PoCVirGLCandidate() {
		t.Fatal("PoC GPU missing")
	}
	h.Error = "incomplete enumeration"
	if h.PoCVirGLCandidate() {
		t.Fatal("incomplete inventory trusted")
	}
	h.Error = ""
	h.Adapters[0].DriverVersion = ""
	if h.PoCVirGLCandidate() {
		t.Fatal("missing driver trusted")
	}
	h.Adapters[0] = Adapter{Description: "NVIDIA GeForce RTX 5090", VendorID: "10DE", DriverVersion: "32.0.1"}
	if h.PoCVirGLCandidate() {
		t.Fatal("unvalidated model trusted")
	}
}

func TestHybridRenderOnlyNVIDIAIsEligible(t *testing.T) {
	// Neither device name is a desktop DISPLAYn attachment. The independent
	// present/started PnP inventory contains both hybrid graphics devices.
	adapters, err := Inventory([]RawAdapter{
		{Name: `PCI\VEN_8086&DEV_9A49\attached`, HardwareID: `PCI\VEN_8086&DEV_9A49`, Description: "Intel Iris Xe Graphics", DriverVersion: "31.0.1", Active: true},
		{Name: `PCI\VEN_10DE&DEV_28A1\render-only`, HardwareID: `PCI\VEN_10DE&DEV_28A1`, Description: "NVIDIA GeForce RTX 4050 Laptop GPU", DriverVersion: "32.0.1", Active: true},
	})
	if err != nil || len(adapters) != 2 || !(Host{Adapters: adapters}).PoCVirGLCandidate() {
		t.Fatalf("render-only device rejected: %+v %v", adapters, err)
	}
}

func TestCancelledDetectionDoesNotEnumerate(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if h := Detect(ctx); h.Error == "" || len(h.Adapters) != 0 {
		t.Fatalf("cancelled inventory %+v", h)
	}
}
