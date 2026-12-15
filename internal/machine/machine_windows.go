package machine

import (
	"fmt"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func regString(root registry.Key, path, name string) string {
	k, err := registry.OpenKey(root, path, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	v, _, _ := k.GetStringValue(name)
	return strings.TrimSpace(v)
}

type memoryStatusEx struct {
	Length, MemoryLoad                  uint32
	TotalPhys, AvailPhys, TotalPageFile uint64
	AvailPageFile, TotalVirtual         uint64
	AvailVirtual, AvailExtendedVirtual  uint64
}

func detect() Specs {
	const nt = `SOFTWARE\Microsoft\Windows NT\CurrentVersion`
	s := Specs{
		OS:  strings.TrimSpace(regString(registry.LOCAL_MACHINE, nt, "ProductName") + " " + regString(registry.LOCAL_MACHINE, nt, "DisplayVersion")),
		CPU: cleanCPU(regString(registry.LOCAL_MACHINE, `HARDWARE\DESCRIPTION\System\CentralProcessor\0`, "ProcessorNameString")),
	}
	if s.OS == "" {
		s.OS = "Windows"
	}
	m := memoryStatusEx{}
	m.Length = uint32(unsafe.Sizeof(m))
	proc := windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx")
	if ok, _, _ := proc.Call(uintptr(unsafe.Pointer(&m))); ok != 0 {
		s.RAMGB = gb(float64(m.TotalPhys))
	}
	return s
}

// otherGPU reads the display adapters' registry entries when nvidia-smi found nothing.
func otherGPU() (string, float64) {
	const class = `SYSTEM\CurrentControlSet\Control\Class\{4d36e968-e325-11ce-bfc1-08002be10318}`
	for i := 0; i < 10; i++ {
		k, err := registry.OpenKey(registry.LOCAL_MACHINE, fmt.Sprintf(`%s\%04d`, class, i), registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		name, _, _ := k.GetStringValue("DriverDesc")
		size, _, err := k.GetIntegerValue("HardwareInformation.qwMemorySize")
		k.Close()
		if name != "" && err == nil && size > 0 {
			return strings.TrimSpace(name), gb(float64(size))
		}
	}
	return "", 0
}
