package ubuntuvm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/Nwflower/reims-go/internal/driver"
	"github.com/Nwflower/reims-go/pkg/pluginsdk"
)

// Serve connects the installable plugin to the public L3 SDK.
func Serve(ctx context.Context, srv *pluginsdk.Server, exe string) error {
	e := newEngine("", srv, exe)
	return serveEngine(ctx, srv, e)
}

func serveEngine(ctx context.Context, srv *pluginsdk.Server, e *engine) error {
	for _, method := range []string{"list", "show", "validateCreate", "create", "validateSet", "set", "start", "stop", "delete", "logs", "phase"} {
		srv.Handle("driver/"+method, func(ctx context.Context, raw json.RawMessage) (any, error) {
			init := srv.InitInfo()
			if init.DataDir == "" || !init.HasFeature("host.vm.spawn.ref") {
				return nil, errors.New("host must provide a data directory and host.vm.spawn.ref")
			}
			return e.call(ctx, filepath.Join(init.DataDir, "vms"), method, raw)
		})
	}
	srv.SetCapability("guestDrivers", []string{DriverID})
	return srv.Serve(ctx)
}

// Each request owns its engine view. Inventory must never wait for a lifecycle
// operation: the host's permission checks synchronously reenter driver/list.
// The file lock still serializes all mutations, including other Sidecars.
func (e *engine) call(ctx context.Context, root, method string, raw json.RawMessage) (any, error) {
	request := *e
	request.root = root
	timeout := 45 * time.Second
	if method == "start" {
		timeout = 20 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if method == "list" || method == "show" || method == "phase" || method == "logs" {
		unlock, acquired, err := request.tryLock()
		if err != nil {
			return nil, err
		}
		if acquired {
			defer unlock()
		} else {
			// Atomic config/owner records and the runner's independent run.lock
			// provide a local snapshot without QMP or lifecycle dependencies.
			request.query = nil
		}
	} else {
		unlock, err := request.lock(ctx)
		if err != nil {
			return nil, err
		}
		defer unlock()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return request.dispatch(ctx, method, raw)
}

func issues(err error) any {
	var out []driver.ValidationIssue
	if err != nil {
		out = append(out, driver.ValidationIssue{Field: "options", Message: err.Error()})
	}
	return map[string]any{"issues": out}
}

func (e *engine) dispatch(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	var req struct {
		Name   string           `json:"name"`
		Ref    *pluginsdk.VMRef `json:"ref"`
		Force  bool             `json:"force"`
		Keep   bool             `json:"keep_files"`
		Serial bool             `json:"serial"`
	}
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
	}
	if req.Ref != nil && (req.Ref.DriverID != DriverID || req.Ref.Name != req.Name) {
		return nil, errors.New("VM reference mismatch")
	}
	switch method {
	case "list":
		vms, err := e.list(ctx)
		return map[string]any{"vms": vms}, err
	case "show":
		return e.show(ctx, req.Name)
	case "phase":
		vm, err := e.show(ctx, req.Name)
		return map[string]any{"phase": vm.Phase}, err
	case "create", "validateCreate":
		var create driver.CreateRequest
		if err := json.Unmarshal(raw, &create); err != nil {
			return nil, err
		}
		if method == "validateCreate" {
			_, err := validateCreate(create)
			return issues(err), nil
		}
		if err := e.create(ctx, create); err != nil {
			return nil, err
		}
		dir, err := e.dir(create.Name)
		return map[string]any{"directory": dir}, err
	case "set", "validateSet":
		var set driver.SetRequest
		if err := json.Unmarshal(raw, &set); err != nil {
			return nil, err
		}
		err := e.set(ctx, set, method == "validateSet")
		if method == "validateSet" {
			return issues(err), nil
		}
		return map[string]any{}, err
	case "start":
		return map[string]any{}, e.start(ctx, req.Name)
	case "stop":
		return map[string]any{}, e.stop(ctx, req.Name, req.Force)
	case "delete":
		return map[string]any{}, e.delete(ctx, req.Name, req.Keep)
	case "logs":
		vm, err := e.show(ctx, req.Name)
		if err != nil {
			return nil, err
		}
		files := []string{"process.log", "qemu.log"}
		if req.Serial {
			files = []string{"serial.log"}
		}
		var text string
		for _, name := range files {
			part, err := readTail(filepath.Join(vm.Directory, name))
			if err != nil {
				return nil, err
			}
			text += fmt.Sprintf("[%s]\n%s\n", name, part)
		}
		return map[string]any{"content": text}, nil
	}
	return nil, errors.New("unsupported driver method")
}

func readTail(path string) (string, error) {
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", err
	}
	size := min(st.Size(), 256<<10)
	b := make([]byte, size)
	_, err = f.ReadAt(b, st.Size()-size)
	return string(b), err
}
