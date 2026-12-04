package sysinfo

import (
	"bufio"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// DevRoot is where the device nodes live; tests point it at a temporary folder.
var DevRoot = "/dev"

// Virt is what a server offers to run a virtual machine inside a container (an Android emulator,
// Windows): the hardware virtualization of the processor, reached through /dev/kvm.
type Virt struct {
	Arch string `json:"arch"` // amd64, arm64…: the emulators of the catalog are amd64 images
	// KVM: /dev/kvm exists and opens. Only then a container can use hardware virtualization.
	KVM bool `json:"kvm"`
	// CPUFlag: the processor announces vmx (Intel) or svm (AMD). A VPS that shows the flag but has
	// no /dev/kvm only lacks the kvm module (modprobe kvm_intel / kvm_amd).
	CPUFlag bool `json:"cpu_flag"`
	// InVM: the processor says it runs under a hypervisor, so the server is itself a virtual
	// machine (a VPS): KVM there needs the provider to allow nested virtualization.
	InVM bool `json:"in_vm"`
}

// ReadVirt inspects this server.
func ReadVirt() Virt {
	v := Virt{Arch: runtime.GOARCH}
	if f, err := os.OpenFile(filepath.Join(DevRoot, "kvm"), os.O_RDWR, 0); err == nil {
		v.KVM = true
		_ = f.Close()
	}
	f, err := os.Open(filepath.Join(ProcRoot, "cpuinfo"))
	if err != nil {
		return v
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		key, val, ok := strings.Cut(sc.Text(), ":")
		if !ok || strings.TrimSpace(key) != "flags" {
			continue
		}
		for _, fl := range strings.Fields(val) {
			switch fl {
			case "vmx", "svm":
				v.CPUFlag = true
			case "hypervisor":
				v.InVM = true
			}
		}
		break // every processor lists the same flags
	}
	return v
}
