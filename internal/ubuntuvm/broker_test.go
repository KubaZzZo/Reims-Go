package ubuntuvm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Nwflower/reims-go/internal/driver"
	"github.com/Nwflower/reims-go/internal/plugin"
)

// Intercept runner and QEMU invocations before testing parses their arguments.
// Every inherited helper mode either exits here or selects the single Sidecar
// test explicitly. A runner can never fall through to the package test suite.
func TestMain(m *testing.M) {
	if os.Getenv("REIMS_TEST_UBUNTU_SIDECAR") != "1" {
		os.Exit(m.Run())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if len(os.Args) == 3 && os.Args[1] == "run" {
		if err := RunVM(ctx, os.Args[2]); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	if len(os.Args) > 2 && os.Args[1] == "-name" {
		if err := os.WriteFile("helper-ready", nil, 0o600); err != nil {
			os.Exit(1)
		}
		for ctx.Err() == nil {
			if _, err := os.Stat("helper-release"); err == nil {
				os.Exit(0)
			}
			time.Sleep(10 * time.Millisecond)
		}
		os.Exit(1)
	}
	if len(os.Args) == 2 && os.Args[1] == "-test.run=^TestHelperUbuntuSidecar$" {
		os.Exit(m.Run())
	}
	os.Exit(2)
}

// The process boundary, SDK, permissions, registry and runner locks are real.
// This transport replaces QMP with local markers so no QEMU or guest is needed.
func helperRuntimeQuery(_ context.Context, dir, command string) (json.RawMessage, error) {
	if command != "query-status" {
		return nil, os.WriteFile(filepath.Join(dir, "helper-powerdown"), nil, 0o600)
	}
	if _, err := os.Stat(filepath.Join(dir, "helper-ready")); err != nil {
		return nil, err
	}
	return json.RawMessage(`{"status":"running"}`), nil
}

func waitHelperFile(t *testing.T, ctx context.Context, path string) {
	t.Helper()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		if _, err := os.Stat(path); err == nil {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("waiting for %s: %v", filepath.Base(path), ctx.Err())
		case <-tick.C:
		}
	}
}

func TestBrokerLifecycleInventoryReentryAndCleanup(t *testing.T) {
	e, _, opts := testEngine(t)
	layout := plugin.NewPluginsLayout(filepath.Dir(e.root))
	e.root = filepath.Join(layout.DataDir(PluginID), "vms")
	if err := os.MkdirAll(e.root, 0o700); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	opts["qemu_path"] = exe
	for _, name := range []string{"first", "peer"} {
		if err := e.create(context.Background(), driver.CreateRequest{Name: name, Options: opts}); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("REIMS_TEST_UBUNTU_SIDECAR", "1")
	t.Setenv("REIMS_TEST_UBUNTU_RUNTIME", "1")
	t.Setenv("REIMS_TEST_UBUNTU_EXE", exe)
	reg := plugin.NewRegistry(nil)
	broker := plugin.NewBroker(layout, reg, nil)
	sup := plugin.NewSidecarSupervisor(plugin.SidecarOptions{
		PluginID: PluginID, ExePath: exe, Args: []string{"-test.run=^TestHelperUbuntuSidecar$"},
		DataDir: layout.DataDir(PluginID), Broker: broker, Registry: reg,
	})
	t.Cleanup(func() {
		// Authorize reenters inventory, so terminate jobs before stopping Sidecar.
		for _, name := range []string{"first", "peer"} {
			ref := plugin.VMRef{DriverID: DriverID, Name: name}
			if err := broker.StopManagedVMProcessByRef(PluginID, ref); err != nil {
				t.Error(err)
			}
			if broker.IsManagedVMRunningForPlugin(PluginID, ref) {
				t.Errorf("helper job %s survived cleanup", name)
			}
		}
		sup.Stop()
	})
	if err := reg.Register(plugin.PluginDef{
		Manifest: Manifest(), Source: plugin.SourceBuiltin, Desired: true,
		Activate: func(_ context.Context, sc *plugin.Scope) error {
			reg.RegisterGuestDriver(sc, DriverID, driver.NewSidecarDriver(Manifest().Contributes.GuestDrivers[0], sup))
			return nil
		},
	}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	reg.Reconcile(ctx)
	router := driver.NewRouter(reg, nil)
	reg.SetInUseChecker(router.PluginInUseChecker())
	reg.SetBusyChecker(router.PluginBusyChecker())
	registered, found := reg.GuestDriver(DriverID)
	d, ok := registered.(driver.Driver)
	if !found || !ok {
		t.Fatal("Sidecar driver was not registered")
	}
	for _, name := range []string{"first", "peer"} {
		if _, err := d.Start(ctx, driver.StartRequest{Ref: driver.VMRef{DriverID: DriverID, Name: name}}); err != nil {
			t.Fatal(err)
		}
		if !broker.IsManagedVMRunningForPlugin(PluginID, plugin.VMRef{DriverID: DriverID, Name: name}) {
			t.Fatalf("Broker did not track runner for %s", name)
		}
	}
	stopped := make(chan error, 1)
	go func() { stopped <- d.Stop(ctx, "first", false, io.Discard, io.Discard) }()
	waitHelperFile(t, ctx, filepath.Join(e.root, "first", "helper-powerdown"))
	listCtx, listCancel := context.WithTimeout(ctx, time.Second)
	defer listCancel()
	vms, err := router.ListAllVMs(listCtx)
	if err != nil || len(vms) != 2 {
		t.Fatalf("inventory during graceful stop: %+v %v", vms, err)
	}
	for _, vm := range vms {
		if vm.State != "starting" {
			t.Errorf("snapshot must conservatively expose live runner %s: %s", vm.Name, vm.State)
		}
	}
	select {
	case err := <-stopped:
		t.Fatalf("graceful stop completed before guest release: %v", err)
	default:
	}
	if err := os.WriteFile(filepath.Join(e.root, "first", "helper-release"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-stopped:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(errors.New("graceful stop did not finish"))
	}
}
