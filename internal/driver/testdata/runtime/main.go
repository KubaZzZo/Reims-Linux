// Synthetic runtime for host registration/create and process-ownership tests.
// It only speaks a tiny QMP fixture protocol; it never executes QEMU or guests.
// This executable is never part of the distributed plugin package.
package main

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"strings"
)

func main() {
	args := os.Args[1:]
	switch strings.Join(args, " ") {
	case "--version":
		fmt.Println("QEMU emulator version 10.0.50")
	case "-accel help":
		fmt.Println("whpx")
	case "-display help":
		fmt.Println("sdl none")
	case "-device help":
		fmt.Println("virtio-vga virtio-vga-gl")
	case "-device virtio-vga-gl,help":
		fmt.Println("blob venus hostmem")
	default:
		if len(args) == 5 && args[0] == "create" && args[1] == "-f" && args[2] == "qcow2" {
			b := make([]byte, 4096)
			copy(b, "QFI\xfb")
			binary.BigEndian.PutUint32(b[4:8], 3)
			binary.BigEndian.PutUint64(b[24:32], 16<<30)
			if err := os.WriteFile(args[3], b, 0600); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			return
		}
		if len(args) == 3 && args[0] == "info" && args[1] == "--output=json" {
			fmt.Println(`{"format":"qcow2","virtual-size":17179869184}`)
			return
		}
		for i, arg := range args {
			if arg == "-qmp" && i+1 < len(args) && len(args) > 1 && args[0] == "-accel" {
				serve(args[i+1])
				return
			}
		}
		fmt.Fprintln(os.Stderr, "synthetic runtime refuses VM launch")
		os.Exit(2)
	}
}

func serve(arg string) {
	address, ok := strings.CutPrefix(arg, "unix:")
	if !ok {
		os.Exit(3)
	}
	address, ok = strings.CutSuffix(address, ",server=on,wait=off")
	if !ok {
		os.Exit(3)
	}
	address = strings.ReplaceAll(address, ",,", ",")
	listener, err := net.Listen("unix", address)
	if err != nil {
		os.Exit(4)
	}
	defer listener.Close()
	for {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		enc := json.NewEncoder(conn)
		dec := json.NewDecoder(conn)
		_ = enc.Encode(map[string]any{"QMP": map[string]any{}})
		shutdown := false
		for {
			var req struct {
				Execute string `json:"execute"`
				ID      int    `json:"id"`
			}
			if err := dec.Decode(&req); err != nil {
				break
			}
			result := map[string]any{}
			switch req.Execute {
			case "qmp_capabilities":
			case "query-status":
				result["status"] = "running"
			case "system_powerdown":
				shutdown = true
			default:
				conn.Close()
				os.Exit(5)
			}
			if err := enc.Encode(map[string]any{"id": req.ID, "return": result}); err != nil {
				break
			}
			if shutdown {
				break
			}
		}
		conn.Close()
		if shutdown {
			return
		}
	}
}
