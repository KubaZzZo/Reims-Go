package app

import (
	"context"
	"errors"

	"github.com/Nwflower/reims-go/internal/driver"
	"github.com/Nwflower/reims-go/internal/vmstart"
)

// ApplyDriverVMSettings validates external-driver settings through the same
// lifecycle used by CLI. macOS keeps its existing typed settings entrypoint.
func (a *App) ApplyDriverVMSettings(driverID, name string, changes map[string]any) error {
	if err := a.requireWritableDataRoot(); err != nil {
		return err
	}
	if driverID == "" || driverID == driver.BuiltinReimsMacOSDriverID {
		return errors.New("an external driver is required")
	}
	a.mu.Lock()
	svc := a.lifecycleSvc
	a.mu.Unlock()
	if svc == nil {
		return errors.New("driver lifecycle is not initialized")
	}
	_, vm, err := svc.Resolve(context.Background(), driverID, name)
	if err != nil {
		return err
	}
	err = a.withComputerUseVM(a.baseCtx(), vm.Directory, func(ctx context.Context) error {
		w := vmstart.LineWriter(func(line string) { a.emitVMLogForDriver(driverID, name, line) })
		return svc.Set(ctx, vm.Ref(), changes, w, w)
	})
	if err == nil {
		a.wakePoll()
		a.emitStateChanged()
	}
	return err
}
