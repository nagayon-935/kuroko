package hook

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestResultLogRotation(t *testing.T) {
	dir := filepath.Join(t.TempDir(), ".kuroko")
	path := filepath.Join(dir, "hooks.log")
	if err := AppendResult(dir, Result{Session: "first"}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("log permissions: %v, %v", info, err)
	}
	if err := os.Truncate(path, maxLogSize); err != nil {
		t.Fatal(err)
	}
	if err := AppendResult(dir, Result{Session: "at-limit"}); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil || len(before) <= maxLogSize {
		t.Fatalf("log rotated at exactly 1 MiB: size=%d, err=%v", len(before), err)
	}
	if err := os.WriteFile(path+".1", []byte("previous generation"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	const count = 16
	var wg sync.WaitGroup
	for i := range count {
		wg.Go(func() {
			if err := AppendResult(dir, Result{Session: fmt.Sprint(i), OutputTail: "one\ntwo"}); err != nil {
				t.Errorf("append: %v", err)
			}
		})
	}
	wg.Wait()
	for _, name := range []string{path, path + ".1"} {
		info, err := os.Stat(name)
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("permissions after rotation: %v, %v", info, err)
		}
	}
	rotated, err := os.ReadFile(path + ".1")
	if err != nil || !bytes.Equal(rotated, before) {
		t.Fatalf("wrong previous generation, err=%v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := bytes.Split(data, []byte{'\n'})
	if len(lines) != count+1 || len(lines[count]) != 0 {
		t.Fatalf("invalid JSONL: %d lines", len(lines))
	}
	seen := make(map[string]bool)
	for _, line := range lines[:count] {
		var r Result
		if err := json.Unmarshal(line, &r); err != nil || seen[r.Session] || r.OutputTail != "one\ntwo" {
			t.Fatalf("invalid or duplicate record: %q, %v", line, err)
		}
		seen[r.Session] = true
	}
}
