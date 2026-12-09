package ubuntuvm

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"testing"

	"github.com/Nwflower/reims-go/internal/testutil/socketdir"
	"github.com/Nwflower/reims-go/pkg/pluginsdk"
)

// Exercise the actual SDK framing and registered methods, including feature
// negotiation. QEMU and the host process job remain deterministic test doubles.
func TestSidecarHandshakeAndLifecycleRPC(t *testing.T) {
	e, _, opts := testEngine(t)
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	srv := pluginsdk.NewWithIO(inR, outW)
	done := make(chan error, 1)
	go func() { done <- serveEngine(context.Background(), srv, e) }()
	t.Cleanup(func() {
		_ = inW.Close()
		if err := <-done; err != nil {
			t.Error(err)
		}
		_ = outR.Close()
		_ = outW.Close()
	})
	reader := bufio.NewReader(outR)
	id := 0
	call := func(method string, params any, wantError bool) json.RawMessage {
		t.Helper()
		id++
		raw, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fmt.Fprintf(inW, "Content-Length: %d\r\n\r\n%s", len(raw), raw); err != nil {
			t.Fatal(err)
		}
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		size, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "Content-Length:")))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := reader.ReadString('\n'); err != nil {
			t.Fatal(err)
		}
		raw = make([]byte, size)
		if _, err := io.ReadFull(reader, raw); err != nil {
			t.Fatal(err)
		}
		var response struct {
			ID     int             `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  json.RawMessage `json:"error"`
		}
		if err := json.Unmarshal(raw, &response); err != nil {
			t.Fatal(err)
		}
		if response.ID != id || (len(response.Error) > 0) != wantError {
			t.Fatalf("%s: %s", method, raw)
		}
		return response.Result
	}
	root := socketdir.New(t)
	init := map[string]any{"pluginId": PluginID, "pluginApi": pluginsdk.PluginAPIVersion, "dataDir": root}
	result := call("plugin/initialize", init, false)
	if !strings.Contains(string(result), DriverID) {
		t.Fatalf("handshake lacks driver: %s", result)
	}
	call("driver/list", nil, true) // Never spawn through a host without ref support.
	init["features"] = []string{"host.vm.spawn.ref"}
	call("plugin/initialize", init, false)
	call("driver/list", nil, false)
	create := map[string]any{"driver_id": DriverID, "name": "ubuntu", "options": opts}
	call("driver/validateCreate", create, false)
	call("driver/create", create, false)
	ref := map[string]any{"name": "ubuntu", "ref": pluginsdk.VMRef{DriverID: DriverID, Name: "ubuntu"}}
	call("driver/show", ref, false)
	call("driver/phase", ref, false)
	call("driver/logs", ref, false)
	set := map[string]any{"name": "ubuntu", "changes": map[string]any{"cpus": 4}}
	call("driver/validateSet", set, false)
	call("driver/set", set, false)
	for i := 0; i < 2; i++ { // restart uses the same stop/start lifecycle.
		call("driver/start", ref, false)
		call("driver/stop", ref, false)
	}
	call("driver/start", ref, false)
	ref["force"] = true
	call("driver/stop", ref, false)
	call("driver/delete", ref, false)
	if got := string(call("driver/list", nil, false)); !strings.Contains(got, `"vms":null`) && !strings.Contains(got, `"vms":[]`) {
		t.Fatal(got)
	}
	ref["ref"] = pluginsdk.VMRef{DriverID: "builtin.driver.reims-macos", Name: "ubuntu"}
	call("driver/show", ref, true)
}
