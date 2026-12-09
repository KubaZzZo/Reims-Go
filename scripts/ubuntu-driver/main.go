// Command ubuntu-driver is an opt-in L3 development driver and VM runner.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"github.com/Nwflower/reims-go/internal/ubuntuvm"
	"github.com/Nwflower/reims-go/pkg/pluginsdk"
)

func main() {
	var err error
	switch {
	case len(os.Args) == 2 && os.Args[1] == "manifest":
		err = json.NewEncoder(os.Stdout).Encode(ubuntuvm.Manifest())
	case len(os.Args) == 3 && os.Args[1] == "run":
		err = ubuntuvm.RunVM(context.Background(), os.Args[2])
	default:
		var exe string
		exe, err = os.Executable()
		if err == nil {
			err = ubuntuvm.Serve(context.Background(), pluginsdk.New(), exe)
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
