package cli

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/Nwflower/reims-go/internal/driver"
)

type restartServiceStub struct{ stops, starts int }

func (s *restartServiceStub) Stop(context.Context, driver.VMRef, bool, io.Writer, io.Writer) error {
	s.stops++
	return nil
}
func (s *restartServiceStub) Start(context.Context, driver.VMRef, io.Writer, io.Writer) (driver.StartResult, error) {
	s.starts++
	return driver.StartResult{}, nil
}

func TestExplicitCurrentDataRootCanHandoff(t *testing.T) {
	root := t.TempDir()
	t.Setenv("REIMS_GO_DATA_ROOT", root)
	if !canHandoffDataRoot(root) || !canHandoffDataRoot(filepath.Join(root, ".")) {
		t.Fatal("显式指定相同数据目录不应绕过管理器")
	}
	other := filepath.Join(root, "other")
	if err := os.Mkdir(other, 0700); err != nil {
		t.Fatal(err)
	}
	if canHandoffDataRoot(other) {
		t.Fatal("不应将其他数据目录交给当前管理器")
	}
}

func TestRestartPreflightsBridgeBeforeStoppingAndPreservesWindowHandoff(t *testing.T) {
	vm := driver.VMInfo{DriverID: driver.BuiltinReimsMacOSDriverID, Name: "mac", DriverData: map[string]any{"network_mode": "bridge"}}
	service := &restartServiceStub{}
	if err := restartVM(context.Background(), service, vm, func() error { t.Fatal("unexpected handoff"); return nil }, false); err == nil {
		t.Fatal("expected bridged VM direct restart to be rejected")
	}
	if service.stops != 0 || service.starts != 0 {
		t.Fatalf("bridge preflight happened after lifecycle mutation: %+v", service)
	}
	called := false
	if err := restartVM(context.Background(), service, vm, func() error { called = true; return nil }, true); err != nil {
		t.Fatal(err)
	}
	if !called || service.stops != 1 || service.starts != 0 {
		t.Fatalf("window handoff ordering: called=%v service=%+v", called, service)
	}
}

func TestDirectBridgeStartAndResumeAreRejected(t *testing.T) {
	for _, mode := range []string{"bridge", "nat", "off"} {
		err := requireDirectNetwork(driver.VMInfo{DriverID: driver.BuiltinReimsMacOSDriverID, DriverData: map[string]any{"network_mode": mode}})
		if (err != nil) != (mode == "bridge") {
			t.Errorf("直接启动 %s: %v", mode, err)
		}
	}
	if err := requireDirectNetwork(driver.VMInfo{DriverID: "example.other", DriverData: map[string]any{"network_mode": "bridge"}}); err != nil {
		t.Fatalf("不应限制其他驱动自己的桥接实现: %v", err)
	}
}
