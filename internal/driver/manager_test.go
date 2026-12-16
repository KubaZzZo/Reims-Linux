package driver

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDesktopToolsMatchBuild(t *testing.T) {
	root := t.TempDir()
	var sums []string
	for _, name := range []string{"reims-manager.exe", "reims-share.exe", "reims-tools.exe", "reims-guest", "reims-share"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
		sums = append(sums, fmt.Sprintf("%X", sha256.Sum256([]byte(name))))
	}
	hashes := strings.Join(sums, ",")
	if err := checkDesktop(root, hashes); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "reims-guest"), []byte("older"), 0600); err != nil {
		t.Fatal(err)
	}
	if checkDesktop(root, hashes) == nil || checkDesktop(root, "") == nil {
		t.Fatal("accepted mismatched tools")
	}
}

func TestManager(t *testing.T) {
	d, _, req := fixture(t)
	if _, err := d.Create(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	var input, output bytes.Buffer
	enc := json.NewEncoder(&input)
	q := managerRequest{Action: "ports", Name: req.Name, SSH: 2233, Ports: "18123:8080"}
	enc.Encode(q)
	q.Ports = "2233:80"
	enc.Encode(q)
	enc.Encode(managerRequest{Action: "delete", Name: req.Name})
	enc.Encode(managerRequest{Action: "list"})
	d.serveManager(&input, &output)
	dec := json.NewDecoder(&output)
	for i := 0; i < 4; i++ {
		var r managerReply
		if err := dec.Decode(&r); err != nil {
			t.Fatal(err)
		}
		if i == 1 || i == 2 {
			if r.Error == "" {
				t.Fatal("accepted rejected action", i)
			}
			continue
		}
		if r.Error != "" || len(r.VMs) != 1 || r.VMs[0].SSH != 2233 || r.VMs[0].Ports != "18123:8080" || !strings.HasSuffix(r.VMs[0].Directory, req.Name) {
			t.Fatal(i, r)
		}
	}
}
