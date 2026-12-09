package cli

import "testing"

func TestDriverOptions(t *testing.T) {
	var opts driverOptions
	for _, value := range []string{`iso="D:/Ubuntu installer.iso"`, `network=false`, `ssh_port=0`} {
		if err := opts.Set(value); err != nil {
			t.Fatal(err)
		}
	}
	if opts["iso"] != "D:/Ubuntu installer.iso" || opts["network"] != false || opts["ssh_port"] != float64(0) {
		t.Fatalf("%+v", opts)
	}
	for _, value := range []string{`iso="other"`, "=1", "no-equals", "nested={}", "array=[]", "nil=null", "bad=unquoted"} {
		if err := opts.Set(value); err == nil {
			t.Errorf("accepted %s", value)
		}
	}
}
