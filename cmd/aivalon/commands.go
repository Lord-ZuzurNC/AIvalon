package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Lord-ZuzurNC/AIvalon/internal/procgroup"
	"github.com/Lord-ZuzurNC/AIvalon/internal/web"
)

type command int

const (
	invalid command = iota
	start
	check
	stop
	restart
	open
	version
	help
	uninstall
)

const usage = `Usage: aivalon [command]
  (no flag)        Start AIvalon or reuse the running version
  -c, --check      Show AIvalon and llama-server status
  -s, --stop       Stop AIvalon
  -r, --restart    Stop AIvalon and start it again
  -o, --open       Open the running instance or start AIvalon
  -u, --uninstall [--all] [-y|--yes]
                   Remove the app, keeping data. --all deletes the entire
                   install folder. -y or --yes skips confirmation.
  -v, --version    Print the version
  -h, --help       Show this help
`

func parseCommand(args []string) command {
	if len(args) == 0 {
		return start
	}
	if args[0] == "-u" || args[0] == "--uninstall" {
		var all, yes bool
		for _, arg := range args[1:] {
			switch {
			case arg == "--all" && !all:
				all = true
			case (arg == "-y" || arg == "--yes") && !yes:
				yes = true
			default:
				return invalid
			}
		}
		return uninstall
	}
	if len(args) != 1 {
		return invalid
	}
	switch args[0] {
	case "-c", "--check":
		return check
	case "-s", "--stop":
		return stop
	case "-r", "--restart":
		return restart
	case "-o", "--open":
		return open
	case "-v", "--version":
		return version
	case "-h", "--help":
		return help
	default:
		return invalid
	}
}

func browserEnabled() bool { return os.Getenv("AIVALON_OPEN_BROWSER") == "1" }

func handleRunning(cmd command, currentVersion string, i *instance, stopRunning func() error, browse func(string)) (bool, error) {
	switch {
	case cmd == open:
		browse(i.URL)
		return false, nil
	case cmd == start && i.Version == currentVersion:
		fmt.Printf("AIvalon is already running at %s (pid %d)\n", i.URL, i.PID)
		if browserEnabled() {
			browse(i.URL)
		}
		return false, nil
	case cmd == start:
		fmt.Printf("Stopping AIvalon %s (pid %d) to start %s\n", i.Version, i.PID, currentVersion)
	}
	err := stopRunning()
	return cmd != stop && err == nil, err
}

func run(args []string) int {
	cmd := parseCommand(args)
	switch cmd {
	case uninstall:
		if err := runUninstall(slices.Contains(args, "--all"), slices.Contains(args, "-y") || slices.Contains(args, "--yes")); err != nil {
			return commandError(err)
		}
		return 0
	case invalid:
		fmt.Fprint(os.Stderr, usage)
		return 2
	case help:
		fmt.Print(usage)
		return 0
	case version:
		fmt.Println(web.AppVersion)
		return 0
	}

	return runInstanceCommand(cmd, instancePath())
}

func runInstanceCommand(cmd command, path string) int {
	fileInfo, _ := os.Lstat(path)
	i, err := readInstance(path)
	if cmd == check && errors.Is(err, errInvalidInstance) {
		fmt.Fprintln(os.Stderr, "Stale AIvalon instance file (invalid record)")
		if current, err := os.Lstat(path); err == nil && fileInfo != nil && os.SameFile(fileInfo, current) {
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				fmt.Fprintf(os.Stderr, "Removing instance file: %v\n", err)
			}
		}
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		fmt.Fprintf(os.Stderr, "Reading AIvalon instance file: %v\n", err)
	}
	if i != nil {
		alive := processRunning(i.PID)
		var status *instanceStatus
		if alive {
			status, _ = i.status()
		}
		switch {
		case status != nil:
			if cmd == check {
				printStatus(i.URL, status)
				return 0
			}
			i.Version = status.Version
			proceed, err := handleRunning(cmd, web.AppVersion, i, func() error { return stopInstance(path, i, true) }, openBrowser)
			if err != nil {
				return commandError(err)
			}
			if !proceed {
				return 0
			}
		case cmd == check || !alive:
			fmt.Fprintf(os.Stderr, "Stale AIvalon instance file (pid %d)\n", i.PID)
			i.remove(path)
		case cmd == stop || cmd == restart:
			if err := stopInstance(path, i, false); err != nil {
				return commandError(err)
			}
			if cmd == stop {
				return 0
			}
		case !portOpen(i.Addr):
			// Shutdown closes the HTTP listener before stopping llama and
			// closing the DB. Another launch can arrive in that interval.
			if !waitUntil(time.Now().Add(10*time.Second), func() bool { return !processRunning(i.PID) }) {
				return commandError(fmt.Errorf("AIvalon (pid %d) is still exiting or unresponsive", i.PID))
			}
			if err := waitForLlama(i.Llama); err != nil {
				return commandError(err)
			}
		}
	}

	if cmd == check || cmd == stop {
		if legacyAIvalon(addr) {
			if cmd == check {
				return commandError(legacyMessage(addr))
			}
			if err := stopLegacy(addr); err != nil {
				return commandError(err)
			}
		} else {
			fmt.Println("AIvalon is not running.")
		}
		if cmd == check {
			return 1
		}
		return 0
	}

	listener, err := net.Listen("tcp", addr)
	if addressInUse(err) && legacyAIvalon(addr) {
		if err := stopLegacy(addr); err != nil {
			return commandError(err)
		}
		listener, err = net.Listen("tcp", addr)
	}
	if err != nil {
		return commandError(fmt.Errorf("cannot listen on AIVALON_ADDR=%q: %w", addr, err))
	}
	return serve(listener)
}

func commandError(err error) int {
	fmt.Fprintln(os.Stderr, err)
	return 1
}

func printStatus(url string, status *instanceStatus) {
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintf(w, "AIvalon PID\t%d\nURL\t%s\nVersion\t%s\nUptime\t%s\n",
		status.PID, url, status.Version, time.Since(status.StartedAt).Truncate(time.Second))
	if llama := status.Llama; llama != nil {
		health, owner := "not healthy", "external"
		if llama.Healthy {
			health = "healthy"
		}
		if llama.Spawned {
			owner = "spawned-by-aivalon"
		}
		pid := "unknown"
		if llama.PID > 0 {
			pid = fmt.Sprint(llama.PID)
		}
		fmt.Fprintf(w, "llama-server PID\t%s\nllama-server port\t%d\nllama-server status\t%s (%s)\n",
			pid, llama.Port, health, owner)
		if children := childPIDs(llama.PID); len(children) > 0 {
			var list []string
			for _, child := range children {
				entry := fmt.Sprint(child)
				if ports := listeningPorts(child); len(ports) > 0 {
					entry += " (port " + strings.Trim(fmt.Sprint(ports), "[]") + ")"
				}
				list = append(list, entry)
			}
			fmt.Fprintf(w, "llama-server workers\t%s\n", strings.Join(list, ", "))
		}
	} else {
		fmt.Fprintln(w, "llama-server\t—")
	}
	w.Flush()
}

func legacyAIvalon(address string) bool {
	base := httpURL(address)
	if base == "" {
		return false
	}
	resp, err := localClient.Get(base + "/about")
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	return err == nil && (resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusServiceUnavailable) &&
		(bytes.Contains(body, []byte("<title>AIvalon</title>")) ||
			bytes.Contains(body, []byte(" · AIvalon</title>")))
}

func legacyMessage(address string) error {
	return fmt.Errorf("An older AIvalon is running at %s. Stop it with %s, then launch again",
		httpURL(address), legacyStopHint(address))
}

func stopLegacy(address string) error {
	pid := legacyPID(address)
	if pid == 0 {
		return legacyMessage(address)
	}
	fmt.Printf("Stopping older AIvalon (pid %d)\n", pid)
	if err := signalProcess(pid, false); err != nil {
		return fmt.Errorf("stopping older AIvalon: %w", err)
	}
	if !waitUntil(time.Now().Add(10*time.Second), func() bool {
		return !processRunning(pid) && !portOpen(address)
	}) {
		return fmt.Errorf("older AIvalon (pid %d) did not release %s within 10 seconds", pid, address)
	}
	fmt.Printf("Stopped AIvalon (pid %d).\n", pid)
	return nil
}

func stopInstance(path string, i *instance, verified bool) error {
	deadline := time.Now().Add(10 * time.Second)
	resp, err := i.request(http.MethodPost, shutdownPath)
	graceful := err == nil && resp.StatusCode == http.StatusAccepted
	if resp != nil {
		resp.Body.Close()
	}
	llama := i.Llama
	if !graceful && processRunning(i.PID) {
		if !verified && !isAivalonProcess(i.PID) {
			return fmt.Errorf("cannot verify that pid %d belongs to AIvalon", i.PID)
		}
		ownedLlama := llama != nil && llama.Spawned && llama.PID > 0 && ownsSidecar(i.PID, llama.PID)
		if err := signalProcess(i.PID, false); err != nil {
			return fmt.Errorf("stopping AIvalon (pid %d): %w", i.PID, err)
		}
		if ownedLlama {
			if p, err := os.FindProcess(llama.PID); err == nil {
				procgroup.Terminate(p)
				p.Release()
			}
		}
		if !waitUntil(time.Now().Add(5*time.Second), func() bool { return !processRunning(i.PID) }) {
			if verified || isAivalonProcess(i.PID) {
				if err := signalProcess(i.PID, true); err != nil {
					return fmt.Errorf("killing AIvalon (pid %d): %w", i.PID, err)
				}
			}
		}
	}
	if !waitUntil(deadline, func() bool { return !processRunning(i.PID) && !portOpen(i.Addr) }) {
		return fmt.Errorf("AIvalon (pid %d) did not stop or release %s", i.PID, i.Addr)
	}
	if err := waitForLlama(llama); err != nil {
		return err
	}
	i.remove(path)
	fmt.Printf("Stopped AIvalon (pid %d).\n", i.PID)
	return nil
}

func waitForLlama(llama *llamaInstance) error {
	if llama == nil || !llama.Spawned || llama.Port <= 0 {
		return nil
	}
	v4, v6 := fmt.Sprintf("127.0.0.1:%d", llama.Port), fmt.Sprintf("[::1]:%d", llama.Port)
	if !waitUntil(time.Now().Add(10*time.Second), func() bool { return !portOpen(v4) && !portOpen(v6) }) {
		return fmt.Errorf("spawned llama-server did not release port %d", llama.Port)
	}
	return nil
}

func waitUntil(deadline time.Time, done func() bool) bool {
	for !done() {
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(100 * time.Millisecond)
	}
	return true
}

func portOpen(address string) bool {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return false
	}
	switch host {
	case "", "0.0.0.0":
		host = "127.0.0.1"
	case "::":
		host = "::1"
	}
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, port), 200*time.Millisecond)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}
