// Package ubuntuvm implements the development Ubuntu QEMU Sidecar. It owns its
// records and runner; it does not read or modify macOS runtime configuration.
package ubuntuvm

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Nwflower/reims-go/internal/driver"
	"github.com/Nwflower/reims-go/internal/plugin"
)

const PluginID = "dev.reims.ubuntu"
const DriverID = "dev.reims.driver.ubuntu"

var capabilities = []string{driver.CapQMP, driver.CapSSH, driver.CapUEFIISO}
var namePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,47}$`)
var sizePattern = regexp.MustCompile(`^[1-9][0-9]{0,3}[GM]$`)

type Config struct {
	CPUs        int    `json:"cpus"`
	Memory      string `json:"memory"`
	DiskSize    string `json:"disk_size"`
	ISO         string `json:"iso"`
	QEMU        string `json:"qemu_path"`
	ImageTool   string `json:"qemu_img_path"`
	OVMFCode    string `json:"ovmf_code"`
	OVMFVars    string `json:"ovmf_vars"`
	Network     bool   `json:"network"`
	SSHPort     int    `json:"ssh_port"`
	Display     string `json:"display"`
	Accelerator string `json:"accelerator"`
}

func defaults() Config {
	return Config{CPUs: 2, Memory: "4G", DiskSize: "32G", Network: true, Display: "sdl", Accelerator: "whpx"}
}

func decodeOptions(base Config, opts map[string]any, creating bool) (Config, error) {
	allowed := map[string]bool{}
	for k := range schema(creating).Properties {
		allowed[k] = true
	}
	for k := range opts {
		if !allowed[k] {
			return base, fmt.Errorf("unknown or immutable setting %q", k)
		}
	}
	raw, err := json.Marshal(opts)
	if err == nil {
		err = json.Unmarshal(raw, &base)
	}
	return base, err
}

func (c Config) validate() error {
	if c.CPUs < 1 || c.CPUs > 128 {
		return errors.New("cpus must be between 1 and 128")
	}
	if !sizePattern.MatchString(c.Memory) || !sizePattern.MatchString(c.DiskSize) {
		return errors.New("memory and disk_size must use a positive integer followed by M or G")
	}
	if c.Display != "sdl" && c.Display != "gtk" && c.Display != "none" {
		return errors.New("display must be sdl, gtk or none")
	}
	if c.Accelerator != "whpx" && c.Accelerator != "tcg" {
		return errors.New("accelerator must be whpx or tcg")
	}
	if c.SSHPort < 0 || c.SSHPort > 65535 || (!c.Network && c.SSHPort != 0) {
		return errors.New("ssh_port must be 0..65535 and requires NAT when nonzero")
	}
	for label, path := range map[string]string{"qemu_path": c.QEMU, "qemu_img_path": c.ImageTool, "ovmf_code": c.OVMFCode, "ovmf_vars": c.OVMFVars, "iso": c.ISO} {
		if label == "iso" && path == "" {
			continue
		}
		st, err := os.Stat(path)
		if !filepath.IsAbs(path) || err != nil || !st.Mode().IsRegular() {
			return fmt.Errorf("%s must name an existing absolute file", label)
		}
	}
	return nil
}

func validName(name string) error {
	if !namePattern.MatchString(name) {
		return errors.New("VM name must use 1..48 ASCII letters, digits, underscores or hyphens")
	}
	upper := strings.ToUpper(name)
	if upper == "CON" || upper == "PRN" || upper == "AUX" || upper == "NUL" || regexp.MustCompile(`^(COM|LPT)[0-9]$`).MatchString(upper) {
		return errors.New("VM name is reserved by Windows")
	}
	return nil
}

func schema(create bool) *plugin.SettingsSchema {
	text := func(s string) plugin.LocalizedText { return plugin.LocalizedText{EnUS: s, ZhCN: s} }
	p := map[string]plugin.SettingProperty{}
	add := func(key, title, typ string, def any, choices ...string) {
		p[key] = plugin.SettingProperty{Type: typ, Title: text(title), Default: def, Enum: choices, Effect: "next_start", Scope: "vm"}
	}
	add("cpus", "CPU", "integer", 2)
	add("memory", "RAM", "string", "4G")
	add("iso", "Ubuntu ISO", "string", "")
	add("network", "NAT", "boolean", true)
	add("ssh_port", "SSH 127.0.0.1 → 22 (0 = off)", "integer", 0)
	add("display", "Display", "string", "sdl", "sdl", "gtk", "none")
	add("accelerator", "Accelerator", "string", "whpx", "whpx", "tcg")
	if create {
		add("disk_size", "QCOW2", "string", "32G")
		for key, title := range map[string]string{"qemu_path": "QEMU x86-64", "qemu_img_path": "qemu-img", "ovmf_code": "OVMF CODE", "ovmf_vars": "OVMF VARS template"} {
			add(key, title, "string", "")
			v := p[key]
			v.Required = true
			p[key] = v
		}
	}
	return &plugin.SettingsSchema{Scope: "vm", Properties: p}
}

// Manifest returns the installable development plugin declaration.
func Manifest() plugin.Manifest {
	return plugin.Manifest{Schema: 1, ID: PluginID, Version: "0.1.0", License: "Apache-2.0", Name: plugin.LocalizedText{EnUS: "Ubuntu QEMU (development)", ZhCN: "Ubuntu QEMU（开发）"},
		Engines: plugin.Engines{PluginAPI: ">=1.3.0 <2.0.0"}, Platforms: []string{"windows-x64"}, Entry: plugin.Entry{Sidecar: "ubuntu-driver.exe"},
		Permissions: []string{"driver:vm", "process:spawn", "vm:control", "fs:plugin_data", "fs:vm_dir"},
		Contributes: plugin.Contributes{GuestDrivers: []plugin.GuestDriverContribution{{ID: DriverID, Name: plugin.LocalizedText{EnUS: "Ubuntu x86-64", ZhCN: "Ubuntu x86-64"}, RuntimeKind: "external", Capabilities: capabilities, VMRoots: []string{"plugins/data/" + PluginID + "/vms"}, CreateSchema: schema(true), SettingsSchema: schema(false), ConsoleEndpoint: "qmp", PasteCombo: "ctrl+v"}}}}
}
