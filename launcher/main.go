// instant-boot captures a VM during the Nix build and restores a fresh
// copy for each invocation. Firecracker opens the memory file MAP_PRIVATE.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
)

type machine struct {
	dir    string
	exited chan struct{}
}

// Set by the linker only for the build-time capture tool.
var captureBinary string

func (vm machine) dial(_, _ string) (net.Conn, error) {
	path := filepath.Join(vm.dir, "api.sock")
	deadline := time.Now().Add(10 * time.Second)
	for {
		conn, err := net.Dial("unix", path)
		if err == nil || time.Now().After(deadline) ||
			(!errors.Is(err, syscall.ENOENT) && !errors.Is(err, syscall.ECONNREFUSED)) {
			return conn, err
		}
		select {
		case <-vm.exited:
			return nil, errors.New("Firecracker exited before opening its API socket")
		case <-time.After(time.Millisecond):
		}
	}
}

func (vm machine) api(method, path string, body map[string]any) error {
	client := http.Client{
		Transport: &http.Transport{Dial: vm.dial, DisableKeepAlives: true},
		Timeout:   time.Minute,
	}
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(method, "http://localhost"+path, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	response, err := client.Do(req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusNoContent {
		message, _ := io.ReadAll(response.Body)
		return fmt.Errorf("%s: %s: %s", path, response.Status, message)
	}
	return nil
}

func (vm machine) capture(snapshot string, timeout int) error {
	deadline := time.Now().Add(time.Duration(timeout) * time.Second)
	for {
		console, err := os.ReadFile(filepath.Join(vm.dir, "console"))
		if err != nil {
			return err
		}
		if bytes.HasSuffix(bytes.TrimSpace(console), []byte("INSTANT_BOOT_READY")) {
			break
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("program not ready within %ds", timeout)
		}
		select {
		case <-vm.exited:
			return errors.New("VM stopped during startup")
		case <-time.After(10 * time.Millisecond):
		}
	}
	if err := vm.api("PATCH", "/vm", map[string]any{"state": "Paused"}); err != nil {
		return err
	}
	return vm.api("PUT", "/snapshot/create", map[string]any{
		"snapshot_type": "Full",
		"snapshot_path": filepath.Join(snapshot, "state"),
		"mem_file_path": filepath.Join(snapshot, "memory"),
	})
}

func (vm machine) restore(snapshot string, stop <-chan os.Signal) (int, error) {
	err := vm.api("PUT", "/snapshot/load", map[string]any{
		"snapshot_path": filepath.Join(snapshot, "state"),
		"mem_backend": map[string]string{
			"backend_type": "File",
			"backend_path": filepath.Join(snapshot, "memory"),
		},
		"resume_vm": true,
	})
	if err != nil {
		return 1, err
	}
	conn, err := net.Dial("unix", filepath.Join(vm.dir, "guest.sock"))
	if err != nil {
		return 1, err
	}
	return attach(conn, stop)
}

func run() (code int, err error) {
	kvm, err := os.OpenFile("/dev/kvm", os.O_RDWR, 0)
	if err != nil {
		return 1, err
	}
	kvm.Close()
	args := []string{"--enable-pci", "--api-sock", "api.sock", "--level", "Error"}
	var binary, snapshot string
	var timeout int
	if captureBinary != "" {
		if len(os.Args) != 4 {
			return 1, errors.New("usage: capture OUTPUT CONFIG TIMEOUT")
		}
		binary, snapshot = captureBinary, os.Args[1]
		args = append(args, "--config-file", os.Args[2])
		timeout, err = strconv.Atoi(os.Args[3])
	} else {
		if len(os.Args) != 1 {
			return 1, errors.New("set program arguments in mkInstantBoot before capture")
		}
		snapshot, err = assets()
		binary = filepath.Join(snapshot, "firecracker")
	}
	if err != nil {
		return 1, err
	}

	dir, err := os.MkdirTemp("", "instant-")
	if err != nil {
		return 1, err
	}
	defer os.RemoveAll(dir)
	logPath := filepath.Join(dir, "console")
	log, err := os.Create(logPath)
	if err != nil {
		return 1, err
	}
	defer log.Close()
	cmd := exec.Command(binary, args...)
	cmd.Dir, cmd.Stdout, cmd.Stderr = dir, log, log
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGINT)
	defer signal.Stop(stop)
	if err := cmd.Start(); err != nil {
		return 1, err
	}
	vm := machine{dir: dir, exited: make(chan struct{})}
	go func() {
		cmd.Wait()
		close(vm.exited)
	}()
	defer func() {
		cmd.Process.Kill()
		<-vm.exited
		if err != nil {
			log.Seek(0, io.SeekStart)
			io.Copy(os.Stderr, log)
		}
	}()
	if captureBinary != "" {
		return 0, vm.capture(snapshot, timeout)
	}
	return vm.restore(snapshot, stop)
}

func main() {
	code, err := run()
	if err != nil {
		fmt.Fprintln(os.Stderr, "instant-boot:", err)
		os.Exit(1)
	}
	os.Exit(code)
}
