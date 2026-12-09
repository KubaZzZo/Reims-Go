package ubuntuvm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	"github.com/Nwflower/reims-go/internal/driver"
	"github.com/Nwflower/reims-go/internal/filelock"
)

func jsonArg(value any) string {
	b, _ := json.Marshal(value) // only fixed keys and scalar values are passed
	return string(b)
}

// Arguments uses JSON block nodes so commas and spaces in user paths cannot
// become QEMU options. The writable firmware copy belongs to this instance.
func Arguments(c Config, dir string) []string {
	args := []string{"-name", filepath.Base(dir), "-machine", "q35", "-accel", c.Accelerator, "-smp", strconv.Itoa(c.CPUs), "-m", c.Memory,
		"-qmp", "unix:qmp.sock,server=on,wait=off", "-display", c.Display, "-device", "virtio-vga", "-device", "qemu-xhci", "-device", "usb-kbd", "-device", "usb-tablet",
		"-serial", "file:serial.log", "-D", "qemu.log", "-boot", "menu=on"}
	addDisk := func(id, path, format string, ro bool) {
		args = append(args, "-blockdev", jsonArg(map[string]any{"driver": "file", "node-name": id + "-file", "filename": path, "read-only": ro}),
			"-blockdev", jsonArg(map[string]any{"driver": format, "node-name": id, "file": id + "-file", "read-only": ro}))
	}
	addDisk("code", c.OVMFCode, "raw", true)
	addDisk("vars", filepath.Join(dir, "OVMF_VARS.fd"), "raw", false)
	args = append(args, "-machine", "pflash0=code,pflash1=vars")
	addDisk("system", filepath.Join(dir, "system.qcow2"), "qcow2", false)
	args = append(args, "-device", "virtio-blk-pci,drive=system")
	if c.ISO != "" {
		addDisk("install", c.ISO, "raw", true)
		args = append(args, "-device", "ide-cd,drive=install,bootindex=1")
	}
	if c.Network {
		netdev := "user,id=nat"
		if c.SSHPort != 0 {
			netdev += fmt.Sprintf(",hostfwd=tcp:127.0.0.1:%d-:22", c.SSHPort)
		}
		args = append(args, "-netdev", netdev, "-device", "virtio-net-pci,netdev=nat")
	} else {
		args = append(args, "-nic", "none")
	}
	return args
}

type exitRecord struct {
	Error string `json:"error,omitempty"`
}

// RunVM is the host-spawned runner mode. Its OS lock outlives the Sidecar and
// GUI, and QEMU remains a child in the host's per-instance process job.
func RunVM(ctx context.Context, dir string) error {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, "run.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	ok, err := filelock.TryLock(f)
	if err != nil || !ok {
		return fmt.Errorf("VM instance already locked: %v", err)
	}
	defer filelock.Unlock(f)
	if err := driver.WriteVMRecord(dir, "runner.json", map[string]int{"pid": os.Getpid()}); err != nil {
		return err
	}
	if err := driver.WriteVMRecord(dir, "exit.json", exitRecord{Error: "runner exited without a clean QEMU result"}); err != nil {
		return err
	}
	c, err := readConfig(dir)
	if err != nil {
		return err
	}
	if err := c.validate(); err != nil {
		return err
	}
	if err := removeIfPresent(filepath.Join(dir, "qmp.sock")); err != nil {
		return err
	}
	log, err := os.OpenFile(filepath.Join(dir, "process.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer log.Close()
	cmd := exec.CommandContext(ctx, c.QEMU, Arguments(c, dir)...)
	cmd.Dir, cmd.Stdout, cmd.Stderr = dir, log, log
	_, _ = fmt.Fprintf(log, "\nQEMU start %s\n", time.Now().UTC().Format(time.RFC3339))
	err = cmd.Run()
	record := exitRecord{}
	if err != nil {
		record.Error = err.Error()
		_, _ = fmt.Fprintln(log, "QEMU exit:", err)
	}
	writeErr := driver.WriteVMRecord(dir, "exit.json", record)
	return errors.Join(err, writeErr)
}

func removeIfPresent(path string) error {
	err := os.Remove(path)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}
