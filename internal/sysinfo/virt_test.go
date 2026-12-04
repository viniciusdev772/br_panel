package sysinfo

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestReadVirt(t *testing.T) {
	oldProc, oldDev := ProcRoot, DevRoot
	defer func() { ProcRoot, DevRoot = oldProc, oldDev }()
	for _, c := range []struct {
		name    string
		cpuinfo string
		kvm     bool
		want    Virt
	}{
		{"VPS com KVM aninhado", "processor\t: 0\nflags\t\t: fpu vme vmx hypervisor sse\n\nprocessor\t: 1\nflags\t\t: fpu vme vmx hypervisor sse\n", true,
			Virt{KVM: true, CPUFlag: true, InVM: true}},
		{"VPS sem virtualização aninhada", "flags\t\t: fpu sse hypervisor\n", false, Virt{InVM: true}},
		{"servidor dedicado AMD", "flags\t\t: fpu svm sse\n", true, Virt{KVM: true, CPUFlag: true}},
		{"flag sem o módulo kvm", "flags\t\t: vmx\n", false, Virt{CPUFlag: true}},
		{"ARM sem flags", "Features\t: fp asimd\n", false, Virt{}},
		{"palavra parecida não conta", "flags\t\t: vmxnet svmx\n", false, Virt{}},
	} {
		ProcRoot, DevRoot = t.TempDir(), t.TempDir()
		if err := os.WriteFile(filepath.Join(ProcRoot, "cpuinfo"), []byte(c.cpuinfo), 0o600); err != nil {
			t.Fatal(err)
		}
		if c.kvm {
			if err := os.WriteFile(filepath.Join(DevRoot, "kvm"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		got := ReadVirt()
		c.want.Arch, c.want.KVMGroup = runtime.GOARCH, -1
		if c.kvm && runtime.GOOS == "linux" {
			c.want.KVMGroup = os.Getegid() // the fake device belongs to whoever made it
		}
		if got != c.want {
			t.Errorf("%s: %+v, queria %+v", c.name, got, c.want)
		}
	}
}
