package stambhadriver

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Nwflower/reims-go/internal/driver"
	rt "github.com/Nwflower/reims-go/internal/runtime"
)

const (
	stambhaInstallTool               = "bin/stela-dev.exe"
	stockRestoreCompleteMarker       = "INSTALL protocol complete; restart into recoveryOS (Stela)"
	developmentRestoreCompleteMarker = "DEVELOPMENT INSTALL protocol complete; TSS enabled, FDR offline/unprovisioned; installed boot remains unqualified"
)

type stambhaInstall struct {
	BootVolume         string `json:"boot_volume"`
	LogOffset          int64  `json:"log_offset"`
	Started            bool   `json:"started"`
	DevelopmentRestore bool   `json:"development_restore,omitempty"`
}

type stambhaInstallReceipt struct {
	Build              string `json:"build"`
	Installer          string `json:"installer"`
	BootVolume         string `json:"boot_volume"`
	Disk               string `json:"disk"`
	DevelopmentRestore bool   `json:"development_restore"`
}

func (d *StambhaDriver) installRuntime() (rt.Installed, error) {
	cfg := d.config()
	inst, err := resolveStambhaRuntime(&cfg)
	if err != nil {
		return rt.Installed{}, err
	}
	tool := filepath.Join(inst.Dir, stambhaInstallTool)
	if info, err := os.Stat(tool); err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return rt.Installed{}, errors.New("import an ARM64 runtime with IPSW installation support")
	}
	return inst, nil
}

func (d *StambhaDriver) validateRestoreSource(profile stambhaProfile) error {
	if profile.BootVolume != "" || profile.USBImage != "" || profile.Disk != "" || profile.StelaArgs != "" {
		return errors.New("choose an IPSW for a fresh installation or supply your own boot media and disk")
	}
	if !strings.EqualFold(filepath.Ext(profile.RestoreIPSW), ".ipsw") {
		return errors.New("select a macOS 27.2.1 IPSW file")
	}
	if info, err := os.Stat(profile.RestoreIPSW); err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return errors.New("the selected IPSW is not a readable file")
	}
	_, err := d.installRuntime()
	return err
}

func (d *StambhaDriver) prepareRestore(ctx context.Context, dir string, profile *stambhaProfile, stdout, stderr io.Writer) error {
	inst, err := d.installRuntime()
	if err != nil {
		return err
	}
	ipsw, err := filepath.Abs(profile.RestoreIPSW)
	if err != nil {
		return err
	}

	output := filepath.Join(dir, "install")
	ctx, cancel := context.WithTimeout(ctx, time.Hour)
	defer cancel()
	args := []string{"hosted-install", "--ipsw", ipsw, "--efi", filepath.Join(inst.Dir, stambhaEFIPath), "--output", output}
	if profile.DevelopmentRestore {
		args = append(args, "--development-restore")
	}
	cmd := exec.CommandContext(ctx, filepath.Join(inst.Dir, stambhaInstallTool), args...)
	cfg := d.config()
	cmd.Dir = dir
	cmd.Env = applyStambhaEnv(rt.BuildChildEnv(&cfg, inst), filepath.Dir(filepath.Join(inst.Dir, stambhaQEMUPath)), stambhaProfile{}, "")
	cmd.Stdout, cmd.Stderr = stdout, stderr
	stambhaHideConsole(cmd)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("prepare ARM installation media (see the VM task log): %w", err)
	}

	raw, err := os.ReadFile(filepath.Join(output, "install.json"))
	if err != nil {
		return err
	}
	var installed stambhaInstallReceipt
	if err := json.Unmarshal(raw, &installed); err != nil {
		return err
	}
	if installed.Build != "26B131" || installed.Installer != "installer.raw" ||
		installed.BootVolume != "installed-boot" || installed.Disk != "system.raw" ||
		installed.DevelopmentRestore != profile.DevelopmentRestore {
		return errors.New("unexpected ARM macOS installation media")
	}

	profile.USBImage = filepath.Join(output, installed.Installer)
	profile.Disk = filepath.Join(output, installed.Disk)
	profile.MediaBus = "nvme"
	profile.Restore = &stambhaInstall{
		BootVolume:         filepath.Join(output, installed.BootVolume),
		DevelopmentRestore: profile.DevelopmentRestore,
	}
	profile.RestoreIPSW = ""
	profile.DevelopmentRestore = false
	return nil
}

// completeRestore admits only the terminal completion marker matching the
// persisted restore mode from the VM's current attempt. Its Preboot can then
// select recoveryOS or macOS without reattaching the installer or re-erasing
// the virtual disk.
func completeRestore(dir string, profile *stambhaProfile) error {
	if profile.Restore == nil || !profile.Restore.Started {
		return nil
	}
	log, err := os.Open(filepath.Join(dir, "serial.log"))
	if err != nil {
		return fmt.Errorf("read ARM macOS installation progress: %w", err)
	}
	defer log.Close()
	if _, err := log.Seek(profile.Restore.LogOffset, io.SeekStart); err != nil {
		return err
	}
	scanner := bufio.NewScanner(log)
	scanner.Buffer(make([]byte, 64<<10), 4<<20)
	expectedMarker := stockRestoreCompleteMarker
	if profile.Restore.DevelopmentRestore {
		expectedMarker = developmentRestoreCompleteMarker
	}
	fdrDenied := false
	for scanner.Scan() {
		if strings.Contains(scanner.Text(), "DeviceAuth get SCRT failed") {
			fdrDenied = true
		}
		if strings.TrimSpace(scanner.Text()) == expectedMarker {
			profile.BootVolume = profile.Restore.BootVolume
			profile.USBImage = ""
			profile.Restore = nil
			profile.RestoreIPSW = ""
			profile.DevelopmentRestore = false
			profile.GuestNet = true
			return driver.WriteVMRecord(dir, stambhaProfileName, profile)
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if fdrDenied {
		return errors.New("Apple denied device provisioning (FDR DeviceAuth). The ARM installation could not finish.")
	}
	return errors.New("ARM macOS installation did not finish; check the serial log before retrying")
}

func beginRestore(dir string, profile *stambhaProfile) error {
	info, err := os.Stat(filepath.Join(dir, "serial.log"))
	if err == nil {
		profile.Restore.LogOffset = info.Size()
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	profile.Restore.Started = true
	return driver.WriteVMRecord(dir, stambhaProfileName, profile)
}
