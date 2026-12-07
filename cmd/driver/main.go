// driver is a Reims-Go L3 guest-driver sidecar. Stdout is protocol-only.
package main

import (
	"context"
	"fmt"
	"os"
	"runtime"

	"github.com/Nwflower/reims-go/pkg/pluginsdk"
	"reims-linux/internal/driver"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "--version" {
		fmt.Println("Reims-Linux 0.1.0; Reims-Go f080c634b995; pluginApi " + pluginsdk.PluginAPIVersion)
		return
	}
	if runtime.GOOS != "windows" || runtime.GOARCH != "amd64" {
		fmt.Fprintln(os.Stderr, "Reims-Linux runtime requires Windows x64")
		os.Exit(1)
	}
	s := pluginsdk.New()
	a := driver.Register(s)
	err := s.Serve(context.Background())
	_ = a.Close()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
