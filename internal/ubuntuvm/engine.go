package ubuntuvm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Nwflower/reims-go/internal/driver"
	"github.com/Nwflower/reims-go/internal/filelock"
	"github.com/Nwflower/reims-go/internal/qmp"
	"github.com/Nwflower/reims-go/pkg/pluginsdk"
)

type processHost interface {
	SpawnVMProcessWithRef(context.Context, pluginsdk.VMRef, string, []string, string, []string) (int, error)
	StopVMProcessByRef(context.Context, pluginsdk.VMRef) error
}

type processHostByPID interface {
	StopVMProcess(context.Context, int) error
}

type engine struct {
	root string
	host processHost
	exe  string
	// Tests using an in-memory QMP transport can lift the OS address limit.
	socketLimit int
	// injected only by tests; the production runner always invokes QEMU.
	image func(context.Context, Config, string) error
	query func(context.Context, string, string) (json.RawMessage, error)
}

func newEngine(root string, host processHost, exe string) *engine {
	return &engine{root: root, host: host, exe: exe, socketLimit: 107, image: createImage, query: queryQMP}
}

func readConfig(dir string) (Config, error) {
	var c Config
	raw, err := os.ReadFile(filepath.Join(dir, "ubuntu.json"))
	if err == nil {
		err = json.Unmarshal(raw, &c)
	}
	return c, err
}

func createImage(ctx context.Context, c Config, dir string) error {
	cmd := exec.CommandContext(ctx, c.ImageTool, "create", "-f", "qcow2", filepath.Join(dir, "system.qcow2"), c.DiskSize)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("qemu-img create: %w: %s", err, out)
	}
	return nil
}

func queryQMP(ctx context.Context, dir, command string) (json.RawMessage, error) {
	c, err := qmp.Dial(ctx, "unix", filepath.Join(dir, "qmp.sock"))
	if err != nil {
		return nil, err
	}
	defer c.Close()
	return c.QueryContext(ctx, command, nil, 5*time.Second)
}

func (e *engine) dir(name string) (string, error) {
	if err := validName(name); err != nil {
		return "", err
	}
	dir := filepath.Join(e.root, name)
	if st, err := os.Lstat(dir); err == nil && st.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("VM directory must not be a symlink")
	}
	return dir, nil
}

func (e *engine) lock(ctx context.Context) (func(), error) {
	if err := os.MkdirAll(e.root, 0o700); err != nil {
		return nil, err
	}
	return filelock.Acquire(ctx, filepath.Join(e.root, ".operations.lock"), 50*time.Millisecond)
}

func (e *engine) tryLock() (func(), bool, error) {
	if err := os.MkdirAll(e.root, 0o700); err != nil {
		return nil, false, err
	}
	f, err := os.OpenFile(filepath.Join(e.root, ".operations.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, false, err
	}
	acquired, err := filelock.TryLock(f)
	if err != nil || !acquired {
		_ = f.Close()
		return nil, false, err
	}
	return func() { filelock.Unlock(f); _ = f.Close() }, true, nil
}

func running(dir string) (bool, error) {
	f, err := os.OpenFile(filepath.Join(dir, "run.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return false, err
	}
	defer f.Close()
	locked, err := filelock.TryLock(f)
	if locked {
		filelock.Unlock(f)
	}
	return !locked, err
}

func (e *engine) show(ctx context.Context, name string) (driver.VMInfo, error) {
	dir, err := e.dir(name)
	if err != nil {
		return driver.VMInfo{}, err
	}
	c, err := readConfig(dir)
	if err != nil {
		return driver.VMInfo{}, err
	}
	if driver.ReadOwnerDriver(dir) != DriverID {
		return driver.VMInfo{}, errors.New("VM ownership mismatch")
	}
	state := "stopped"
	for _, name := range []string{"system.qcow2", "OVMF_VARS.fd"} {
		if st, err := os.Stat(filepath.Join(dir, name)); err != nil || !st.Mode().IsRegular() {
			state = "broken"
		}
	}
	live, err := running(dir)
	if err != nil {
		return driver.VMInfo{}, err
	}
	if live {
		state = "starting"
		var raw json.RawMessage
		var qerr error
		if e.query != nil {
			raw, qerr = e.query(ctx, dir, "query-status")
		}
		if qerr == nil {
			var status struct {
				Status string `json:"status"`
			}
			if json.Unmarshal(raw, &status) == nil {
				switch status.Status {
				case "running":
					state = "running"
				case "paused", "suspended":
					state = "paused"
				case "prelaunch", "inmigrate":
					state = "starting"
				case "shutdown":
					state = "stopping"
				default:
					state = "broken"
				}
			}
		}
	} else if raw, rerr := os.ReadFile(filepath.Join(dir, "exit.json")); rerr == nil {
		var exit exitRecord
		if json.Unmarshal(raw, &exit) != nil || exit.Error != "" {
			state = "broken"
		}
	}
	phase := driver.PhaseNormal
	if c.ISO != "" {
		phase = driver.PhaseInstaller
	}
	data := map[string]any{}
	raw, _ := json.Marshal(c)
	_ = json.Unmarshal(raw, &data)
	vm := driver.VMInfo{Name: name, DriverID: DriverID, State: state, Directory: dir, CPUs: c.CPUs, Memory: c.Memory, DiskSummary: c.DiskSize, DiskPath: filepath.Join(dir, "system.qcow2"), Network: c.Network, SSHPort: c.SSHPort, Capabilities: append([]string(nil), capabilities...), GuestOS: &driver.GuestOSInfo{Family: "linux", Distro: "Ubuntu", Arch: "x86_64"}, Phase: phase, DriverData: data}
	if live {
		var runner struct {
			PID int `json:"pid"`
		}
		if raw, err := os.ReadFile(filepath.Join(dir, "runner.json")); err == nil && json.Unmarshal(raw, &runner) == nil && runner.PID > 0 {
			vm.PID = &runner.PID
		}
	}
	return vm, nil
}

func (e *engine) list(ctx context.Context) ([]driver.VMInfo, error) {
	entries, err := os.ReadDir(e.root)
	if os.IsNotExist(err) {
		return []driver.VMInfo{}, nil
	}
	if err != nil {
		return nil, err
	}
	var out []driver.VMInfo
	for _, entry := range entries {
		if !entry.IsDir() && entry.Type()&os.ModeSymlink == 0 {
			continue
		}
		dir := filepath.Join(e.root, entry.Name())
		if driver.ReadOwnerDriver(dir) != DriverID {
			continue
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("owned VM %q must not be a symlink", entry.Name())
		}
		vm, err := e.show(ctx, entry.Name())
		if err != nil {
			vm = driver.VMInfo{Name: entry.Name(), DriverID: DriverID, Directory: dir, State: "broken", Capabilities: capabilities}
			live, lockErr := running(dir)
			if lockErr != nil {
				return nil, fmt.Errorf("inspect owned VM %q: %w", entry.Name(), lockErr)
			}
			if live {
				vm.State = "starting"
			}
		}
		out = append(out, vm)
	}
	return out, nil
}

func validateCreate(req driver.CreateRequest) (Config, error) {
	if err := validName(req.Name); err != nil {
		return Config{}, err
	}
	if req.DriverID != "" && req.DriverID != DriverID {
		return Config{}, errors.New("foreign driver")
	}
	if req.Dir != "" {
		return Config{}, errors.New("Ubuntu instances use the plugin data directory; omit dir")
	}
	c, err := decodeOptions(defaults(), req.Options, true)
	if err == nil {
		err = c.validate()
	}
	return c, err
}

func (e *engine) create(ctx context.Context, req driver.CreateRequest) error {
	c, err := validateCreate(req)
	if err != nil {
		return err
	}
	dir, err := e.dir(req.Name)
	if err != nil {
		return err
	}
	// QEMU binds a relative socket, but clients dial the absolute path. AF_UNIX
	// sockaddr_un has 108 bytes including its terminating NUL on Windows.
	if len(filepath.Join(dir, "qmp.sock")) > e.socketLimit {
		return errors.New("QMP socket path exceeds 107 bytes; use a shorter data root or VM name")
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		return err
	}
	// Failed creates retain their owned directory for diagnosis; no other VM
	// is removed automatically and a retry must use a new name or delete it.
	if err := driver.WriteOwnerDriver(dir, DriverID); err != nil {
		return err
	}
	if err := driver.WriteVMRecord(dir, "ubuntu.json", c); err != nil {
		return err
	}
	in, err := os.Open(c.OVMFVars)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(filepath.Join(dir, "OVMF_VARS.fd"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	if err := errors.Join(copyErr, out.Close()); err != nil {
		return err
	}
	return e.image(ctx, c, dir)
}

func (e *engine) set(ctx context.Context, req driver.SetRequest, validateOnly bool) error {
	vm, err := e.show(ctx, req.Name)
	if err != nil {
		return err
	}
	live, err := running(vm.Directory)
	if err != nil {
		return err
	}
	if live {
		return errors.New("shut down the VM before changing settings")
	}
	c, err := readConfig(vm.Directory)
	if err != nil {
		return err
	}
	c, err = decodeOptions(c, req.Changes, false)
	if err == nil {
		err = c.validate()
	}
	if err != nil || validateOnly {
		return err
	}
	return driver.WriteVMRecord(vm.Directory, "ubuntu.json", c)
}

func (e *engine) start(ctx context.Context, name string) error {
	startCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	ctx = startCtx
	if err := ctx.Err(); err != nil {
		return err
	}
	vm, err := e.show(ctx, name)
	if err != nil {
		return err
	}
	live, err := running(vm.Directory)
	if err != nil {
		return err
	}
	if live {
		return errors.New("VM already running")
	}
	for _, name := range []string{"system.qcow2", "OVMF_VARS.fd"} {
		if st, err := os.Stat(filepath.Join(vm.Directory, name)); err != nil || !st.Mode().IsRegular() {
			return fmt.Errorf("incomplete VM: %s is missing; delete and create the VM again", name)
		}
	}
	c, err := readConfig(vm.Directory)
	if err != nil {
		return err
	}
	if err := c.validate(); err != nil {
		return err
	}
	if c.Network && c.SSHPort > 0 {
		listener, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", c.SSHPort))
		if err != nil {
			return fmt.Errorf("SSH port conflict: %w", err)
		}
		_ = listener.Close()
	}
	if err := removeIfPresent(filepath.Join(vm.Directory, "exit.json")); err != nil {
		return err
	}
	pid, err := e.host.SpawnVMProcessWithRef(ctx, pluginsdk.VMRef{DriverID: DriverID, Name: name}, e.exe, []string{"run", vm.Directory}, vm.Directory, nil)
	if err != nil {
		// The host may reject a duplicate ref or return an ambiguous transport
		// error after spawning. Never stop by ref here: that could terminate a
		// process owned by an earlier request. The bounded call leaves cleanup
		// to the host's VM process manager, which owns the process record.
		return err
	}
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		vm, err := e.show(startCtx, name)
		if err == nil && vm.State == "running" {
			return nil
		}
		if err == nil && vm.State == "broken" {
			err = errors.New("QEMU failed to start; inspect process.log")
		}
		if err != nil || startCtx.Err() != nil {
			// Spawn succeeded, and this lifecycle request still owns the
			// operation lock. Clean up only the process returned by that spawn.
			return errors.Join(err, startCtx.Err(), e.cleanupStart(pid))
		}
		select {
		case <-startCtx.Done():
		case <-tick.C:
		}
	}
}

func (e *engine) cleanupStart(pid int) error {
	if pid <= 0 {
		return nil
	}
	host, ok := e.host.(processHostByPID)
	if !ok {
		return errors.New("host does not support process cleanup by PID")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return host.StopVMProcess(ctx, pid)
}

func (e *engine) stop(ctx context.Context, name string, force bool) error {
	vm, err := e.show(ctx, name)
	if err != nil {
		return err
	}
	live, err := running(vm.Directory)
	if err != nil || !live {
		return err
	}
	command := "system_powerdown"
	if force {
		command = "quit"
	}
	_, err = e.query(ctx, vm.Directory, command)
	if err != nil && !force {
		return err
	}
	if err != nil {
		if stopErr := e.host.StopVMProcessByRef(ctx, pluginsdk.VMRef{DriverID: DriverID, Name: name}); stopErr != nil {
			return errors.Join(err, stopErr)
		}
	}
	wait, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		live, err = running(vm.Directory)
		if err != nil || !live {
			return err
		}
		select {
		case <-wait.Done():
			return fmt.Errorf("shutdown timed out; VM is still running: %w", wait.Err())
		case <-tick.C:
		}
	}
}

func (e *engine) delete(ctx context.Context, name string, keep bool) error {
	dir, err := e.dir(name)
	if err != nil {
		return err
	}
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		return nil
	}
	if driver.ReadOwnerDriver(dir) != DriverID {
		return errors.New("refusing deletion of foreign VM")
	}
	live, err := running(dir)
	if err != nil {
		return err
	}
	if live {
		return errors.New("shut down the VM before deleting")
	}
	if keep {
		return removeIfPresent(filepath.Join(dir, driver.OwnerMarkerFile))
	}
	// dir is resolved from the validated single-segment name under e.root.
	absRoot, err := filepath.Abs(e.root)
	if err != nil {
		return err
	}
	absDir, err := filepath.Abs(dir)
	if err != nil || !strings.EqualFold(filepath.Dir(absDir), absRoot) {
		return errors.New("VM directory escapes instance root")
	}
	return os.RemoveAll(absDir)
}
