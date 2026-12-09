package ubuntuvm

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"testing"
)

func TestArgumentsMachineAndDevices(t *testing.T) {
	c := defaults()
	c.OVMFCode = `D:/firmware,a/OVMF CODE.fd`
	c.ISO = `D:/images,a/Ubuntu ISO.iso`
	c.SSHPort = 2222
	dir := `D:/data,a/ubuntu`
	values := map[string][]string{}
	args := Arguments(c, dir)
	for i := 0; i < len(args); i += 2 {
		if i+1 == len(args) {
			t.Fatalf("option without value: %q", args[i])
		}
		values[args[i]] = append(values[args[i]], args[i+1])
	}
	for option, want := range map[string][]string{
		"-machine": {"q35,pflash0=code,pflash1=vars"},
		"-accel":   {"whpx"},
		"-qmp":     {"unix:qmp.sock,server=on,wait=off"},
		"-netdev":  {"user,id=nat,hostfwd=tcp:127.0.0.1:2222-:22"},
		"-device":  {"virtio-vga", "qemu-xhci", "usb-kbd", "usb-tablet", "virtio-blk-pci,drive=system", "ide-cd,drive=install,bootindex=1", "virtio-net-pci,netdev=nat"},
	} {
		if !reflect.DeepEqual(values[option], want) {
			t.Errorf("%s = %q, want %q", option, values[option], want)
		}
	}
	nodes := map[string]map[string]any{}
	for _, value := range values["-blockdev"] {
		var node map[string]any
		if err := json.Unmarshal([]byte(value), &node); err != nil {
			t.Fatal(err)
		}
		id := node["node-name"].(string)
		if nodes[id] != nil {
			t.Fatalf("duplicate block node %q", id)
		}
		nodes[id] = node
	}
	for id, disk := range map[string]struct {
		path, format string
		readOnly     bool
	}{
		"code":    {c.OVMFCode, "raw", true},
		"vars":    {filepath.Join(dir, "OVMF_VARS.fd"), "raw", false},
		"system":  {filepath.Join(dir, "system.qcow2"), "qcow2", false},
		"install": {c.ISO, "raw", true},
	} {
		wantFile := map[string]any{"driver": "file", "node-name": id + "-file", "filename": disk.path, "read-only": disk.readOnly}
		wantFormat := map[string]any{"driver": disk.format, "node-name": id, "file": id + "-file", "read-only": disk.readOnly}
		if !reflect.DeepEqual(nodes[id+"-file"], wantFile) || !reflect.DeepEqual(nodes[id], wantFormat) {
			t.Errorf("%s block graph = %#v / %#v", id, nodes[id+"-file"], nodes[id])
		}
	}
}
