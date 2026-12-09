package ubuntuvm

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Nwflower/reims-go/internal/driver"
	"github.com/Nwflower/reims-go/internal/filelock"
	"github.com/Nwflower/reims-go/internal/plugin"
	"github.com/Nwflower/reims-go/internal/testutil/socketdir"
	"github.com/Nwflower/reims-go/pkg/drivertest"
	"github.com/Nwflower/reims-go/pkg/pluginsdk"
)

func TestHelperUbuntuSidecar(t *testing.T) {
	if os.Getenv("REIMS_TEST_UBUNTU_SIDECAR") != "1" {
		return
	}
	srv := pluginsdk.New()
	e := newEngine("", srv, os.Getenv("REIMS_TEST_UBUNTU_EXE"))
	if os.Getenv("REIMS_TEST_UBUNTU_RUNTIME") == "1" {
		e.query = helperRuntimeQuery
	}
	if err := serveEngine(context.Background(), srv, e); err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

type testHost struct {
	t         *testing.T
	locks     map[string]*os.File
	pids      map[int]string
	spawns    int
	pidStops  int
	refStops  int
	fail      bool
	failSpawn bool
}

func TestStartWithRealBrokerInventoryReentry(t *testing.T) {
	e, _, opts := testEngine(t)
	ctx := context.Background()
	layout := plugin.NewPluginsLayout(filepath.Dir(e.root))
	e.root = filepath.Join(layout.DataDir(PluginID), "vms")
	if err := os.MkdirAll(e.root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := e.create(ctx, driver.CreateRequest{Name: "reentry", Options: opts}); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("REIMS_TEST_UBUNTU_SIDECAR", "1")
	t.Setenv("REIMS_TEST_UBUNTU_EXE", filepath.Join(e.root, "missing-safe-executable"))
	reg := plugin.NewRegistry(nil)
	broker := plugin.NewBroker(layout, reg, nil)
	sup := plugin.NewSidecarSupervisor(plugin.SidecarOptions{
		PluginID: PluginID, ExePath: exe, Args: []string{"-test.run=^TestHelperUbuntuSidecar$"},
		DataDir: layout.DataDir(PluginID), Broker: broker, Registry: reg,
	})
	t.Cleanup(sup.Stop)
	if err := reg.Register(plugin.PluginDef{
		Manifest: plugin.Manifest{ID: PluginID, Version: "1.0.0", Permissions: []string{"driver:vm", "process:spawn"}, Contributes: plugin.Contributes{GuestDrivers: []plugin.GuestDriverContribution{{ID: DriverID}}}},
		Source:   plugin.SourceBuiltin, Desired: true,
		Activate: func(_ context.Context, sc *plugin.Scope) error {
			reg.RegisterGuestDriver(sc, DriverID, driver.NewSidecarDriver(plugin.GuestDriverContribution{ID: DriverID}, sup))
			sc.OnDispose(sup.Stop)
			return nil
		},
	}); err != nil {
		t.Fatal(err)
	}
	reg.Reconcile(ctx)
	router := driver.NewRouter(reg, nil)
	reg.SetInUseChecker(router.PluginInUseChecker())
	_, err = router.ListAllVMs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	callCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	registered, found := reg.GuestDriver(DriverID)
	guestDriver, ok := registered.(driver.Driver)
	if !found || !ok {
		t.Fatal("Sidecar guest driver was not registered")
	}
	_, err = guestDriver.Start(callCtx, driver.StartRequest{Ref: driver.VMRef{DriverID: DriverID, Name: "reentry"}})
	if err == nil || !strings.Contains(err.Error(), "executable not found") {
		t.Fatalf("expected Broker to deny the safe placeholder executable after successful inventory reentry, got %v", err)
	}
	if !sup.IsRunning() {
		t.Fatal("Sidecar stopped before test cleanup")
	}
}

func (h *testHost) SpawnVMProcessWithRef(_ context.Context, ref pluginsdk.VMRef, _ string, args []string, _ string, _ []string) (int, error) {
	h.spawns++
	if ref.DriverID != DriverID {
		return 0, errors.New("foreign ref")
	}
	if h.failSpawn {
		return 0, errors.New("spawn rejected")
	}
	dir := args[1]
	f, err := os.OpenFile(filepath.Join(dir, "run.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return 0, err
	}
	ok, err := filelock.TryLock(f)
	if !ok || err != nil {
		f.Close()
		return 0, errors.New("already locked")
	}
	h.locks[ref.Name] = f
	pid := os.Getpid() + h.spawns
	if h.pids == nil {
		h.pids = map[int]string{}
	}
	h.pids[pid] = ref.Name
	return pid, nil
}

func (h *testHost) StopVMProcess(_ context.Context, pid int) error {
	h.pidStops++
	name := h.pids[pid]
	if name == "" {
		return nil
	}
	delete(h.pids, pid)
	return h.releaseRunner(name)
}

func (h *testHost) StopVMProcessByRef(_ context.Context, ref pluginsdk.VMRef) error {
	h.refStops++
	return h.releaseRunner(ref.Name)
}

func (h *testHost) releaseRunner(name string) error {
	if f := h.locks[name]; f != nil {
		filelock.Unlock(f)
		f.Close()
		delete(h.locks, name)
	}
	return nil
}

func testEngine(t *testing.T) (*engine, *testHost, map[string]any) {
	t.Helper()
	root := socketdir.New(t)
	file := filepath.Join(root, "local fixture")
	if err := os.WriteFile(file, []byte("firmware fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := &testHost{t: t, locks: map[string]*os.File{}, pids: map[int]string{}}
	e := newEngine(filepath.Join(root, "vms"), h, file)
	e.socketLimit = 4096 // All QMP operations below use the in-memory transport.
	if err := os.MkdirAll(e.root, 0o700); err != nil {
		t.Fatal(err)
	}
	e.image = func(_ context.Context, _ Config, dir string) error {
		return os.WriteFile(filepath.Join(dir, "system.qcow2"), []byte("test disk"), 0o600)
	}
	e.query = func(ctx context.Context, dir, command string) (json.RawMessage, error) {
		if h.fail {
			return nil, errors.New("QMP connection refused")
		}
		switch command {
		case "query-status":
			return json.RawMessage(`{"status":"running"}`), nil
		case "system_powerdown", "quit":
			return json.RawMessage(`{}`), h.StopVMProcessByRef(ctx, pluginsdk.VMRef{DriverID: DriverID, Name: filepath.Base(dir)})
		}
		return nil, errors.New("unexpected QMP command")
	}
	t.Cleanup(func() {
		for name := range h.locks {
			_ = h.StopVMProcessByRef(context.Background(), pluginsdk.VMRef{Name: name})
		}
	})
	opts := map[string]any{"qemu_path": file, "qemu_img_path": file, "ovmf_code": file, "ovmf_vars": file, "accelerator": "tcg", "display": "none"}
	return e, h, opts
}

type suite struct {
	e    *engine
	id   string
	opts map[string]any
}

func (s suite) ID() string             { return s.id }
func (s suite) Capabilities() []string { return capabilities }
func convert[T any](value any) T {
	raw, _ := json.Marshal(value)
	var out T
	_ = json.Unmarshal(raw, &out)
	return out
}
func (s suite) List(ctx context.Context) ([]drivertest.VMInfo, error) {
	v, err := s.e.list(ctx)
	return convert[[]drivertest.VMInfo](v), err
}
func (s suite) Show(ctx context.Context, name string) (drivertest.VMInfo, error) {
	v, err := s.e.show(ctx, name)
	v.DriverID = s.id
	return convert[drivertest.VMInfo](v), err
}
func (s suite) ValidateCreate(_ context.Context, req drivertest.CreateRequest) []drivertest.ValidationIssue {
	_, err := validateCreate(driver.CreateRequest{Name: req.Name, Options: s.opts})
	if err != nil {
		return []drivertest.ValidationIssue{{Field: "options", Message: err.Error()}}
	}
	return nil
}
func (s suite) Create(ctx context.Context, req drivertest.CreateRequest) error {
	return s.e.create(ctx, driver.CreateRequest{Name: req.Name, Options: s.opts})
}
func (s suite) Start(ctx context.Context, name string) error { return s.e.start(ctx, name) }
func (s suite) Stop(ctx context.Context, name string, force bool) error {
	return s.e.stop(ctx, name, force)
}
func (s suite) Delete(ctx context.Context, name string, keep bool) error {
	return s.e.delete(ctx, name, keep)
}
func (s suite) Phase(ctx context.Context, name string) (string, error) {
	vm, err := s.e.show(ctx, name)
	return vm.Phase, err
}
func (s suite) ReadLogs(ctx context.Context, name string, serial bool) (string, error) {
	out, err := s.e.dispatch(ctx, "logs", json.RawMessage(fmtRequest(name, serial)))
	if err != nil {
		return "", err
	}
	return out.(map[string]any)["content"].(string), nil
}
func fmtRequest(name string, serial bool) []byte {
	b, _ := json.Marshal(map[string]any{"name": name, "serial": serial})
	return b
}

func TestUbuntuContract(t *testing.T) {
	e, _, opts := testEngine(t)
	drivertest.Run(t, drivertest.Config{Driver: suite{e, DriverID, opts}, Settle: time.Second})
}

func TestLifecycleSettingsFailuresAndIsolation(t *testing.T) {
	e, h, opts := testEngine(t)
	ctx := context.Background()
	if err := e.create(ctx, driver.CreateRequest{Name: "ubuntu", Options: opts}); err != nil {
		t.Fatal(err)
	}
	peer := filepath.Join(t.TempDir(), "ubuntu")
	if err := driver.WriteOwnerDriver(peer, driver.BuiltinReimsMacOSDriverID); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(peer, "vm.toml"), []byte("macOS unchanged"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := e.start(ctx, "ubuntu"); err != nil {
		t.Fatal(err)
	}
	if err := e.start(ctx, "ubuntu"); err == nil || h.spawns != 1 {
		t.Fatal("duplicate start spawned again")
	}
	if err := e.set(ctx, driver.SetRequest{Name: "ubuntu", Changes: map[string]any{"cpus": 4}}, false); err == nil {
		t.Fatal("changed running VM")
	}
	if err := e.delete(ctx, "ubuntu", false); err == nil {
		t.Fatal("deleted running VM")
	}
	// A new engine represents a Sidecar restart and recovers via lock/QMP.
	recovered := newEngine(e.root, h, e.exe)
	recovered.query = e.query
	if vm, err := recovered.show(ctx, "ubuntu"); err != nil || vm.State != "running" {
		t.Fatalf("recover %+v %v", vm, err)
	}
	if err := recovered.stop(ctx, "ubuntu", false); err != nil {
		t.Fatal(err)
	}
	if err := e.set(ctx, driver.SetRequest{Name: "ubuntu", Changes: map[string]any{"cpus": 4, "memory": "8G", "iso": "", "network": false, "ssh_port": 0}}, false); err != nil {
		t.Fatal(err)
	}
	if vm, err := e.show(ctx, "ubuntu"); err != nil || vm.CPUs != 4 || vm.Memory != "8G" || vm.Network {
		t.Fatalf("settings %+v %v", vm, err)
	}
	if err := e.start(ctx, "ubuntu"); err != nil {
		t.Fatal(err)
	}
	h.fail = true
	if err := e.stop(ctx, "ubuntu", true); err != nil {
		t.Fatal(err)
	}
	if err := driver.WriteVMRecord(filepath.Join(e.root, "ubuntu"), "exit.json", exitRecord{Error: "QEMU crashed"}); err != nil {
		t.Fatal(err)
	}
	if vm, _ := e.show(ctx, "ubuntu"); vm.State != "broken" {
		t.Fatal("abnormal exit lost")
	}
	if err := e.delete(ctx, "ubuntu", false); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(filepath.Join(peer, "vm.toml")); err != nil || string(raw) != "macOS unchanged" {
		t.Fatal("peer changed")
	}
}

func TestValidationPortConflictAndKeepFiles(t *testing.T) {
	e, h, opts := testEngine(t)
	ctx := context.Background()
	for _, name := range []string{"../escape", "CON", "com1", "", "a/b"} {
		if err := e.create(ctx, driver.CreateRequest{Name: name, Options: opts}); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	for _, changes := range []map[string]any{{"cpus": 0}, {"cpus": 1.5}, {"memory": "-1G"}, {"ssh_port": -1}, {"display": "vnc"}, {"iso": "missing.iso"}, {"anything": true}} {
		if c, err := decodeOptions(defaults(), changes, true); err == nil && c.validate() == nil {
			t.Errorf("accepted %+v", changes)
		}
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	opts["ssh_port"] = l.Addr().(*net.TCPAddr).Port
	if err := e.create(ctx, driver.CreateRequest{Name: "port", Options: opts}); err != nil {
		t.Fatal(err)
	}
	if err := e.start(ctx, "port"); err == nil || !strings.Contains(err.Error(), "port conflict") || h.spawns != 0 {
		t.Fatalf("port conflict: %v", err)
	}
	if err := e.delete(ctx, "port", true); err != nil {
		t.Fatal(err)
	}
	if vms, err := e.list(ctx); err != nil || len(vms) != 0 {
		t.Fatalf("keep-files list %+v %v", vms, err)
	}
	if _, err := os.Stat(filepath.Join(e.root, "port", "system.qcow2")); err != nil {
		t.Fatal(err)
	}
}

func TestManifestAndQEMUArguments(t *testing.T) {
	m := Manifest()
	if err := plugin.ValidateManifest(m, "dev", false); err != nil {
		t.Fatalf("manifest: %v", err)
	}
	if m.InferTier(false) != plugin.TierL3 || m.Contributes.GuestDrivers[0].ID != DriverID {
		t.Fatal("wrong declaration")
	}
	for _, permission := range []string{"driver:vm", "process:spawn", "vm:control"} {
		found := false
		for _, p := range m.Permissions {
			if p == permission {
				found = true
			}
		}
		if !found {
			t.Errorf("manifest lacks %s", permission)
		}
	}
	c := defaults()
	c.Network = true
	c.SSHPort = 2222
	c.ISO = `D:/a,b/Ubuntu ISO.iso`
	c.OVMFCode = `D:/firmware/CODE.fd`
	args := Arguments(c, `D:/data/ubuntu`)
	all := strings.Join(args, " ")
	for _, part := range []string{"virtio-blk-pci", "virtio-net-pci", "hostfwd=tcp:127.0.0.1:2222-:22", "unix:qmp.sock", "pflash0=code,pflash1=vars", "virtio-vga"} {
		if !strings.Contains(all, part) {
			t.Errorf("missing %s", part)
		}
	}
	for i, arg := range args {
		if arg == "-blockdev" {
			var node map[string]any
			if err := json.Unmarshal([]byte(args[i+1]), &node); err != nil {
				t.Fatal(err)
			}
		}
	}
	c.Network = false
	c.ISO = ""
	all = strings.Join(Arguments(c, "vm"), " ")
	if strings.Contains(all, "hostfwd") || strings.Contains(all, "ide-cd") || !strings.Contains(all, "-nic none") {
		t.Fatal(all)
	}
}

func TestIncompleteCreateAndFailedStartCleanup(t *testing.T) {
	e, h, opts := testEngine(t)
	ctx := context.Background()
	e.image = func(context.Context, Config, string) error { return errors.New("image tool failed") }
	if err := e.create(ctx, driver.CreateRequest{Name: "incomplete", Options: opts}); err == nil {
		t.Fatal("image failure lost")
	}
	if vm, err := e.show(ctx, "incomplete"); err != nil || vm.State != "broken" {
		t.Fatalf("incomplete VM: %+v %v", vm, err)
	}
	if err := e.start(ctx, "incomplete"); err == nil || h.spawns != 0 {
		t.Fatalf("incomplete VM spawned: %v", err)
	}
	if err := os.WriteFile(filepath.Join(e.root, "incomplete", "system.qcow2"), []byte("disk"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.fail = true
	startCtx, cancel := context.WithCancel(ctx)
	cancel()
	if err := e.start(startCtx, "incomplete"); err == nil || len(h.locks) != 0 {
		t.Fatalf("cancelled start left process running: %v", err)
	}
	if err := e.delete(ctx, "incomplete", false); err != nil {
		t.Fatal(err)
	}
	e.root = filepath.Join(e.root, strings.Repeat("x", 110))
	e.socketLimit = 107
	if err := e.create(ctx, driver.CreateRequest{Name: "long", Options: opts}); err == nil || !strings.Contains(err.Error(), "QMP socket path") {
		t.Fatalf("long path accepted: %v", err)
	}
}

func TestStartFailureCleanupIsScopedToConfirmedSpawn(t *testing.T) {
	e, h, opts := testEngine(t)
	ctx := context.Background()
	for _, name := range []string{"startup-fails", "readiness-fails", "existing"} {
		if err := e.create(ctx, driver.CreateRequest{Name: name, Options: opts}); err != nil {
			t.Fatal(err)
		}
	}
	// An unsuccessful reverse spawn call does not grant ownership of a
	// separately broker-owned process, so it must not trigger PID or ref cleanup.
	existingPID, err := h.SpawnVMProcessWithRef(ctx, pluginsdk.VMRef{DriverID: DriverID, Name: "existing"}, e.exe, []string{"run", filepath.Join(e.root, "existing")}, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	spawnsBeforeFailure, pidStopsBeforeFailure, refStopsBeforeFailure := h.spawns, h.pidStops, h.refStops
	h.failSpawn = true
	if err := e.start(ctx, "startup-fails"); err == nil {
		t.Fatal("spawn failure was lost")
	}
	if h.spawns != spawnsBeforeFailure+1 {
		t.Fatalf("failed start did not attempt host spawn: before=%d after=%d", spawnsBeforeFailure, h.spawns)
	}
	if h.pidStops != pidStopsBeforeFailure || h.refStops != refStopsBeforeFailure {
		t.Fatalf("failed spawn requested cleanup: PID stops %d->%d, ref stops %d->%d", pidStopsBeforeFailure, h.pidStops, refStopsBeforeFailure, h.refStops)
	}
	if h.pids[existingPID] != "existing" || h.locks["existing"] == nil {
		t.Fatal("failed spawn disturbed the existing broker-owned process")
	}
	h.failSpawn = false
	// Once spawn succeeds, an explicit failed readiness status must stop the
	// exact returned PID and release its runner lock.
	e.query = func(_ context.Context, _, command string) (json.RawMessage, error) {
		if command == "query-status" {
			return json.RawMessage(`{"status":"unexpected"}`), nil
		}
		return nil, errors.New("unexpected QMP call")
	}
	pidStopsBeforeReadinessFailure, refStopsBeforeReadinessFailure := h.pidStops, h.refStops
	if err := e.start(ctx, "readiness-fails"); err == nil {
		t.Fatal("failed readiness was accepted")
	}
	if h.pidStops != pidStopsBeforeReadinessFailure+1 || h.refStops != refStopsBeforeReadinessFailure {
		t.Fatalf("readiness failure cleanup scope: PID stops %d->%d, ref stops %d->%d", pidStopsBeforeReadinessFailure, h.pidStops, refStopsBeforeReadinessFailure, h.refStops)
	}
	if h.pids[existingPID] != "existing" || h.locks["existing"] == nil {
		t.Fatal("readiness cleanup disturbed another VM process")
	}
	if len(h.locks) != 1 || len(h.pids) != 1 {
		t.Fatalf("failed readiness left runner state: locks=%v pids=%v", h.locks, h.pids)
	}
}
