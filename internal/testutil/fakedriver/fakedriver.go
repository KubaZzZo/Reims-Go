// Package fakedriver is a test-only guest driver Sidecar. A test binary starts
// itself as the Sidecar (and as the VM process it spawns) so driver, plugin and
// app tests exercise the real JSON-RPC protocol, Broker and per-VM jobs without
// shipping an executable.
//
// Two modes exist. "hosted" keeps VMs entirely in the Sidecar and pushes state
// with `host/vm.reportState`. "process" spawns a real helper process per VM
// through `host/vm.spawn` and tracks it with `host/vm.isRunning`.
package fakedriver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Nwflower/reims-go/pkg/drivertest"
	"github.com/Nwflower/reims-go/pkg/pluginsdk"
)

// Environment variables that configure the Sidecar process.
const (
	EnvMode     = "REIMS_FAKE_DRIVER_MODE"   // "hosted" or "process"
	EnvDriverID = "REIMS_FAKE_DRIVER_ID"     // default "test.driver.<mode>"
	EnvRoot     = "REIMS_FAKE_DRIVER_ROOT"   // when set, each VM gets <root>/<name>
	EnvVMTest   = "REIMS_FAKE_DRIVER_VMTEST" // test function the VM process runs
	EnvVMRun    = "REIMS_FAKE_DRIVER_VMRUN"  // set in the VM process
	EnvVMStop   = "REIMS_FAKE_DRIVER_VMSTOP" // stop file the VM process watches
)

type vm struct {
	name  string
	state string
	ready *bool
	pid   int
	snaps map[string]bool
	disk  uint64
}

type engine struct {
	mu       sync.Mutex
	srv      *pluginsdk.Server
	driverID string
	mode     string
	root     string
	vmTest   string
	stopFile string
	vms      map[string]*vm
}

func (e *engine) hosted() bool { return e.mode == "hosted" || e.consoleServed() }

// consoleServed is true for the mode whose driver serves its own console.
func (e *engine) consoleServed() bool {
	return e.mode == "hosted-console" || e.mode == "hosted-screenshot"
}

func (e *engine) ref(name string) pluginsdk.VMRef {
	return pluginsdk.VMRef{DriverID: e.driverID, Name: name}
}

func (e *engine) dir(name string) string {
	if e.root == "" {
		return ""
	}
	return filepath.Join(e.root, name)
}

func (e *engine) info(v *vm) drivertest.VMInfo {
	info := drivertest.VMInfo{
		Name: v.name, DriverID: e.driverID, State: v.state, CPUs: 2, Memory: "2G",
		Directory: e.dir(v.name), GuestOS: &drivertest.GuestOSInfo{Family: "linux", Distro: "fake"},
	}
	if v.ready != nil {
		r := *v.ready
		info.Ready = &r
	}
	if v.state == "running" {
		info.Endpoints = []drivertest.VMEndpoint{{Kind: "wsl", Distro: v.name, Ready: v.ready != nil && *v.ready}}
		if !e.hosted() && v.pid > 0 {
			pid := v.pid
			info.PID = &pid
		}
	}
	return info
}

// refresh drops a process VM whose host-spawned job is gone.
func (e *engine) refresh(v *vm) {
	if e.hosted() || v.state != "running" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if running, err := e.srv.IsVMProcessRunningByRef(ctx, e.ref(v.name)); err == nil && !running {
		v.state, v.ready, v.pid = "stopped", nil, 0
	}
}

func (e *engine) get(name string) (*vm, error) {
	v, ok := e.vms[name]
	if !ok {
		return nil, fmt.Errorf("VM %q not found", name)
	}
	return v, nil
}

func (e *engine) report(v *vm) {
	if !e.hosted() {
		return
	}
	info := e.info(v)
	eps := make([]pluginsdk.VMEndpoint, 0, len(info.Endpoints))
	for _, ep := range info.Endpoints {
		eps = append(eps, pluginsdk.VMEndpoint{Kind: ep.Kind, Host: ep.Host, Port: ep.Port, Distro: ep.Distro, Ready: ep.Ready})
	}
	go func() {
		_ = e.srv.ReportVMState(context.Background(), pluginsdk.VMStateReport{
			Ref: e.ref(v.name), State: info.State, Ready: info.Ready, Endpoints: eps,
			GuestOS: &pluginsdk.GuestOSInfo{Family: "linux", Distro: "fake"},
		})
	}()
}

func (e *engine) list() []drivertest.VMInfo {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := []drivertest.VMInfo{}
	for _, v := range e.vms {
		e.refresh(v)
		out = append(out, e.info(v))
	}
	return out
}

func (e *engine) show(name string) (drivertest.VMInfo, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	v, err := e.get(name)
	if err != nil {
		return drivertest.VMInfo{}, err
	}
	e.refresh(v)
	return e.info(v), nil
}

func validate(req drivertest.CreateRequest) []drivertest.ValidationIssue {
	if strings.TrimSpace(req.Name) == "" {
		return []drivertest.ValidationIssue{{Field: "name", Message: "name is required"}}
	}
	return nil
}

func (e *engine) create(req drivertest.CreateRequest) (string, error) {
	if issues := validate(req); len(issues) > 0 {
		return "", errors.New(issues[0].Message)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, ok := e.vms[req.Name]; ok {
		return "", fmt.Errorf("VM %q exists", req.Name)
	}
	if dir := e.dir(req.Name); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", err
		}
	}
	e.vms[req.Name] = &vm{name: req.Name, state: "stopped", snaps: map[string]bool{}, disk: 1 << 30}
	return e.dir(req.Name), nil
}

func (e *engine) start(name string) error {
	e.mu.Lock()
	v, err := e.get(name)
	if err != nil {
		e.mu.Unlock()
		return err
	}
	e.refresh(v)
	if v.state == "running" {
		e.mu.Unlock()
		return nil
	}
	if !e.hosted() {
		exe, _ := os.Executable()
		test := e.vmTest
		if test == "" {
			test = "TestHelperFakeVM"
		}
		pid, err := e.srv.SpawnVMProcessWithRef(context.Background(), e.ref(name), exe,
			[]string{"-test.run=^" + test + "$"}, "", []string{EnvVMRun + "=1", EnvVMStop + "=" + e.stopFile})
		if err != nil {
			e.mu.Unlock()
			return err
		}
		v.pid = pid
	}
	notReady := false
	v.state, v.ready = "running", &notReady
	e.report(v)
	e.mu.Unlock()
	time.AfterFunc(60*time.Millisecond, func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		if v.state == "running" {
			ready := true
			v.ready = &ready
			e.report(v)
		}
	})
	return nil
}

func (e *engine) stop(name string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	v, err := e.get(name)
	if err != nil {
		return err
	}
	if !e.hosted() && v.state == "running" {
		_ = e.srv.StopVMProcessByRef(context.Background(), e.ref(name))
	}
	v.state, v.ready, v.pid = "stopped", nil, 0
	e.report(v)
	return nil
}

func (e *engine) delete(name string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, err := e.get(name); err != nil {
		return err
	}
	delete(e.vms, name)
	if dir := e.dir(name); dir != "" {
		_ = os.RemoveAll(dir)
	}
	return nil
}

func (e *engine) snapshot(name, op, snap string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	v, err := e.get(name)
	if err != nil {
		return err
	}
	if v.state != "stopped" {
		return errors.New("stop the VM first")
	}
	switch op {
	case "create":
		v.snaps[snap] = true
	case "restore":
		if !v.snaps[snap] {
			return fmt.Errorf("no restore point %q", snap)
		}
	case "delete":
		delete(v.snaps, snap)
	default:
		return fmt.Errorf("unknown snapshot operation %q", op)
	}
	return nil
}

func (e *engine) snapshots(name string) ([]drivertest.DiskSnapshot, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	v, err := e.get(name)
	if err != nil {
		return nil, err
	}
	out := []drivertest.DiskSnapshot{}
	for s := range v.snaps {
		out = append(out, drivertest.DiskSnapshot{ID: s, Name: s})
	}
	return out, nil
}

func (e *engine) clone(src, dst string) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	v, err := e.get(src)
	if err != nil {
		return "", err
	}
	if v.state != "stopped" {
		return "", errors.New("stop the source VM before cloning")
	}
	if _, ok := e.vms[dst]; ok {
		return "", fmt.Errorf("VM %q exists", dst)
	}
	if dir := e.dir(dst); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", err
		}
	}
	e.vms[dst] = &vm{name: dst, state: "stopped", snaps: map[string]bool{}, disk: v.disk}
	return e.dir(dst), nil
}

func (e *engine) resize(name string) (drivertest.DiskResizeResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	v, err := e.get(name)
	if err != nil {
		return drivertest.DiskResizeResult{}, err
	}
	old := v.disk
	v.disk += 1 << 30
	return drivertest.DiskResizeResult{Path: name + ".vhdx", OldVirtualBytes: old, NewVirtualBytes: v.disk}, nil
}

// Capabilities lists what the fake driver of a mode declares in its manifest.
func Capabilities(mode string) []string {
	if mode == "hosted-screenshot" {
		return []string{"hosted", "console_screenshot"}
	}
	if mode == "hosted-console" {
		return []string{"hosted", "console", "snapshot", "cow_clone", "resize"}
	}
	if mode == "hosted" {
		return []string{"hosted", "snapshot", "cow_clone", "resize"}
	}
	return []string{"snapshot", "cow_clone", "resize", "affinity"}
}

// MaybeServe runs the Sidecar and exits when it is configured; otherwise it
// returns at once. Call it from a Test function. The configuration comes from
// the arguments after "--" (mode, driver ID, VM root, VM test name, stop file;
// "-" skips one) or, for what they leave out, from the environment. Arguments
// let one test process start several differently configured Sidecars.
func MaybeServe() {
	args := []string{}
	for i, a := range os.Args {
		if a == "--" {
			args = os.Args[i+1:]
			break
		}
	}
	pick := func(i int, env string) string {
		if i < len(args) && args[i] != "-" {
			return args[i]
		}
		return os.Getenv(env)
	}
	mode := pick(0, EnvMode)
	if mode == "" {
		return
	}
	driverID := pick(1, EnvDriverID)
	if driverID == "" {
		driverID = "test.driver." + mode
	}
	srv := pluginsdk.New()
	e := &engine{srv: srv, driverID: driverID, mode: mode, root: pick(2, EnvRoot),
		vmTest: pick(3, EnvVMTest), stopFile: pick(4, EnvVMStop), vms: map[string]*vm{}}
	type req struct {
		Name     string `json:"name"`
		Snapshot string `json:"snapshot"`
		CloneTo  string `json:"clone_name"`
	}
	handle := func(method string, fn func(r req, raw json.RawMessage) (any, error)) {
		srv.Handle(method, func(_ context.Context, raw json.RawMessage) (any, error) {
			var r req
			_ = json.Unmarshal(raw, &r)
			return fn(r, raw)
		})
	}
	handle("driver/list", func(req, json.RawMessage) (any, error) { return map[string]any{"vms": e.list()}, nil })
	handle("driver/show", func(r req, _ json.RawMessage) (any, error) { return e.show(r.Name) })
	handle("driver/validateCreate", func(_ req, raw json.RawMessage) (any, error) {
		var c drivertest.CreateRequest
		_ = json.Unmarshal(raw, &c)
		return map[string]any{"issues": validate(c)}, nil
	})
	handle("driver/create", func(_ req, raw json.RawMessage) (any, error) {
		var c drivertest.CreateRequest
		_ = json.Unmarshal(raw, &c)
		dir, err := e.create(c)
		return map[string]any{"directory": dir}, err
	})
	handle("driver/start", func(r req, _ json.RawMessage) (any, error) { return map[string]any{}, e.start(r.Name) })
	handle("driver/stop", func(r req, _ json.RawMessage) (any, error) { return map[string]any{}, e.stop(r.Name) })
	handle("driver/delete", func(r req, _ json.RawMessage) (any, error) { return map[string]any{}, e.delete(r.Name) })
	handle("driver/snapshot.list", func(r req, _ json.RawMessage) (any, error) {
		s, err := e.snapshots(r.Name)
		return map[string]any{"snapshots": s}, err
	})
	for _, op := range []string{"create", "restore", "delete"} {
		op := op
		handle("driver/snapshot."+op, func(r req, _ json.RawMessage) (any, error) {
			return map[string]any{}, e.snapshot(r.Name, op, r.Snapshot)
		})
	}
	handle("driver/clone", func(r req, _ json.RawMessage) (any, error) {
		dir, err := e.clone(r.Name, r.CloneTo)
		return map[string]any{"directory": dir}, err
	})
	handle("driver/disk.resize", func(r req, _ json.RawMessage) (any, error) { return e.resize(r.Name) })
	handle("driver/disk.compact", func(r req, _ json.RawMessage) (any, error) {
		return drivertest.DiskCompactResult{Path: r.Name + ".vhdx"}, nil
	})
	handle("driver/logs", func(req, json.RawMessage) (any, error) { return map[string]any{"content": "log"}, nil })
	handle("driver/phase", func(r req, _ json.RawMessage) (any, error) {
		// A test makes a VM report another phase by writing it to <vm dir>/phase.
		if dir := e.dir(r.Name); dir != "" {
			if raw, err := os.ReadFile(filepath.Join(dir, "phase")); err == nil {
				return map[string]any{"phase": strings.TrimSpace(string(raw))}, nil
			}
		}
		return map[string]any{"phase": "normal"}, nil
	})
	if e.consoleServed() {
		e.serveConsole(srv)
	}
	_ = srv.Serve(context.Background())
	os.Exit(0)
}

// MaybeRunVM is the VM process the "process" mode spawns: it runs until the
// stop file named in EnvVMStop exists (or for a minute) and exits. Call it from
// the Test function named by EnvVMTest.
func MaybeRunVM() {
	if os.Getenv(EnvVMRun) == "" {
		return
	}
	stop := os.Getenv(EnvVMStop)
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		if stop != "" {
			if _, err := os.Stat(stop); err == nil {
				os.Exit(0)
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	os.Exit(4)
}
