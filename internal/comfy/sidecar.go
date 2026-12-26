package comfy

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Lord-ZuzurNC/AIvalon/internal/imageclient"
	"github.com/Lord-ZuzurNC/AIvalon/internal/imagegen"
	"github.com/Lord-ZuzurNC/AIvalon/internal/machine"
	"github.com/Lord-ZuzurNC/AIvalon/internal/procgroup"
)

const sidecarLog = "comfyui.log"

type Sidecar struct {
	dir         string
	backend     imagegen.GPUBackend
	command     func(string, ...string) *exec.Cmd
	idleTimeout time.Duration

	mu      sync.Mutex
	process *sidecarProcess
	timer   *time.Timer
}

type sidecarProcess struct {
	cmd     *exec.Cmd
	baseURL string
	exited  chan struct{}
	waitErr error // published by closing exited
	ready   chan struct{}
	initErr error // published by closing ready
}

// NewSidecar uses the installed backend when present. An empty fallback detects the GPU on demand.
func NewSidecar(dir string, backend imagegen.GPUBackend) *Sidecar {
	return &Sidecar{dir: dir, backend: backend, command: exec.Command, idleTimeout: 10 * time.Minute}
}

func (s *Sidecar) Ensure(ctx context.Context) (baseURL string, err error) {
	p, err := s.ensure(ctx)
	if err != nil {
		return "", err
	}
	return p.baseURL, nil
}

func (s *Sidecar) ensure(ctx context.Context) (*sidecarProcess, error) {
	s.mu.Lock()
	if err := ctx.Err(); err != nil {
		s.mu.Unlock()
		return nil, err
	}
	p := s.process
	if p != nil {
		select {
		case <-p.exited:
			s.stopLocked()
			p = nil
		default:
		}
	}
	if p == nil {
		var err error
		p, err = s.startLocked()
		if err != nil {
			s.mu.Unlock()
			return nil, fmt.Errorf("starting ComfyUI (see %s): %w", sidecarLog, err)
		}
	}
	s.mu.Unlock()

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-p.ready:
		if p.initErr != nil {
			return nil, p.initErr
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.process != p {
			return nil, fmt.Errorf("ComfyUI stopped (see %s)", sidecarLog)
		}
		select {
		case <-p.exited:
			return nil, p.exitError()
		default:
			s.touchLocked()
			return p, nil
		}
	}
}

func (s *Sidecar) startLocked() (*sidecarProcess, error) {
	dir, err := filepath.Abs(s.dir)
	if err != nil {
		return nil, err
	}
	backend := s.backend
	state, err := readState(dir)
	if err == nil {
		backend = state.Backend
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	} else if backend == "" {
		backend = imagegen.DetectBackend(machine.Detect())
	}
	if err := os.MkdirAll(filepath.Join(dir, "user"), 0700); err != nil {
		return nil, err
	}
	if err := s.SweepOutputs(); err != nil {
		return nil, err
	}
	log, err := os.OpenFile(filepath.Join(dir, sidecarLog), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return nil, err
	}
	defer log.Close()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	address := listener.Addr().String()
	_, port, _ := net.SplitHostPort(address)
	args := []string{"ComfyUI/main.py", "--listen", "127.0.0.1", "--port", port,
		"--disable-auto-launch", "--base-directory", dir, "--output-directory", "output",
		"--temp-directory", "temp", "--user-directory", "user", "--disable-all-custom-nodes", "--offline",
		"--disable-metadata"} // keep private scene prompts and workflows out of saved PNGs
	if backend == imagegen.BackendCPU {
		args = append(args, "--cpu")
	}

	cmd := s.command(filepath.Join(dir, venvPython()), args...)
	cmd.Dir = dir
	cmd.SysProcAttr = procgroup.SysProcAttr()
	cmd.Stdout, cmd.Stderr = log, log
	cmd.Env = append(cmd.Environ(), "XDG_CACHE_HOME="+filepath.Join(dir, "user", "cache"),
		"TORCHINDUCTOR_CACHE_DIR="+filepath.Join(dir, "user", "torchinductor"),
		"TRITON_CACHE_DIR="+filepath.Join(dir, "user", "triton"))
	listener.Close()
	if err := cmd.Start(); err != nil {
		return nil, err
	}

	p := &sidecarProcess{cmd: cmd, baseURL: "http://" + address, ready: make(chan struct{}), exited: make(chan struct{})}
	s.process = p
	go func() {
		p.waitErr = cmd.Wait()
		close(p.exited)
	}()
	go s.awaitReady(p)
	return p, nil
}

func (p *sidecarProcess) exitError() error {
	if p.waitErr == nil {
		return fmt.Errorf("ComfyUI exited (see %s)", sidecarLog)
	}
	return fmt.Errorf("ComfyUI exited (see %s): %w", sidecarLog, p.waitErr)
}

func (s *Sidecar) awaitReady(p *sidecarProcess) {
	defer close(p.ready)
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	client := imageclient.ComfyClient{BaseURL: p.baseURL}
	for {
		select {
		case <-p.exited:
			p.initErr = p.exitError()
			return
		case <-ctx.Done():
			p.initErr = fmt.Errorf("timed out waiting for ComfyUI (see %s): %w", sidecarLog, ctx.Err())
			s.mu.Lock()
			if s.process == p {
				s.stopLocked()
			}
			s.mu.Unlock()
			return
		case <-ticker.C:
			probe, stop := context.WithTimeout(ctx, time.Second)
			healthy := client.Healthy(probe)
			stop()
			if healthy {
				s.mu.Lock()
				if s.process == p {
					s.touchLocked()
				}
				s.mu.Unlock()
				return
			}
		}
	}
}

func (s *Sidecar) Touch() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.process != nil {
		s.touchLocked()
	}
}

func (s *Sidecar) touchLocked() {
	if s.timer != nil {
		s.timer.Stop()
	}
	var timer *time.Timer
	timer = time.AfterFunc(s.idleTimeout, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.timer == timer {
			s.stopLocked()
		}
	})
	s.timer = timer
}

func (s *Sidecar) Stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopLocked()
}

func (s *Sidecar) stopLocked() {
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	p := s.process
	s.process = nil
	if p == nil {
		return
	}
	select {
	case <-p.exited:
		return
	default:
	}
	procgroup.Terminate(p.cmd.Process)
	select {
	case <-p.exited:
	case <-time.After(2 * time.Second):
		procgroup.Kill(p.cmd.Process)
		<-p.exited
	}
}

// SweepOutputs removes AIvalon's PNGs even when a job never received an output name.
func (s *Sidecar) SweepOutputs() error {
	root, err := os.OpenRoot(s.dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	output, err := root.OpenRoot("output")
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer output.Close()
	entries, err := fs.ReadDir(output.FS(), ".")
	if err != nil {
		return err
	}
	var removeErr error
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() && strings.HasPrefix(name, "aivalon_") && strings.HasSuffix(name, ".png") {
			if err := output.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
				removeErr = errors.Join(removeErr, err)
			}
		}
	}
	return removeErr
}

// RemoveOutput removes the returned PNG from the managed output directory.
func (s *Sidecar) RemoveOutput(output imageclient.Output) error {
	file, err := filepath.Localize(output.Filename)
	if err != nil || filepath.Base(file) != file || !strings.EqualFold(filepath.Ext(file), ".png") {
		return errors.New("invalid ComfyUI output filename")
	}
	folder := "."
	if output.Subfolder != "" {
		folder, err = filepath.Localize(filepath.ToSlash(output.Subfolder))
		if err != nil {
			return fmt.Errorf("invalid ComfyUI output subfolder: %w", err)
		}
	}
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return err
	}
	defer root.Close()
	outputRoot, err := root.OpenRoot("output")
	if err != nil {
		return err
	}
	defer outputRoot.Close()
	err = outputRoot.Remove(filepath.Join(folder, file))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
