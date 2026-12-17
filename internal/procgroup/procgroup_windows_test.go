package procgroup

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestWindowsProcessTreeStops(t *testing.T) {
	switch os.Getenv("AIVALON_TEST_PROCESS_TREE") {
	case "leaf":
		time.Sleep(time.Minute)
		return
	case "parent":
		child := exec.Command(os.Args[0], "-test.run=^TestWindowsProcessTreeStops$")
		child.Env = append(os.Environ(), "AIVALON_TEST_PROCESS_TREE=leaf")
		if err := child.Start(); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(os.Getenv("AIVALON_TEST_CHILD_PID"), []byte(strconv.Itoa(child.Process.Pid)), 0600); err != nil {
			child.Process.Kill()
			t.Fatal(err)
		}
		child.Wait()
		return
	}

	pidFile := filepath.Join(t.TempDir(), "child.pid")
	parent := exec.Command(os.Args[0], "-test.run=^TestWindowsProcessTreeStops$")
	parent.Env = append(os.Environ(), "AIVALON_TEST_PROCESS_TREE=parent", "AIVALON_TEST_CHILD_PID="+pidFile)
	parent.SysProcAttr = SysProcAttr()
	if err := parent.Start(); err != nil {
		t.Fatal(err)
	}
	defer parent.Wait()
	defer Kill(parent.Process)

	deadline := time.Now().Add(5 * time.Second)
	var pid uint64
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(pidFile)
		if err == nil {
			pid, _ = strconv.ParseUint(string(data), 10, 32)
			if pid > 0 {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if pid == 0 {
		t.Fatal("child did not start")
	}
	handle, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(handle)
	defer windows.TerminateProcess(handle, 1)
	Terminate(parent.Process)
	if status, err := windows.WaitForSingleObject(handle, 5000); err != nil || status != windows.WAIT_OBJECT_0 {
		t.Fatalf("child did not exit: wait status %d, error %v", status, err)
	}
}
