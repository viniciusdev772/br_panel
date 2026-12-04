package validate

import "testing"

func TestDevices(t *testing.T) {
	ok, err := Devices([]string{"/dev/kvm", "/dev/kvm"})
	if err != nil || len(ok) != 1 || ok[0] != "/dev/kvm" {
		t.Fatalf("kvm: %v %v", ok, err)
	}
	if got, err := Devices(nil); err != nil || got != nil {
		t.Errorf("vazio: %v %v", got, err)
	}
	for _, bad := range []string{"/dev/sda", "/dev/mem", "/dev/net/tun", "/dev/fuse", "/dev/../dev/kvm", "/dev//kvm", "/dev/kvm/", "dev/kvm",
		"/var/run/docker.sock", "/dev/kvm:/dev/mem", "/dev/kvm\n", "", "/dev/dri/renderD128"} {
		if _, err := Devices([]string{bad}); err == nil {
			t.Errorf("%q deveria ser recusado", bad)
		}
	}
}

func TestGroupAdd(t *testing.T) {
	for _, ok := range [][]string{nil, {"992"}, {"108", "36"}} {
		if err := GroupAdd(ok); err != nil {
			t.Errorf("%v: %v", ok, err)
		}
	}
	for _, bad := range [][]string{{"0"}, {"root"}, {"kvm"}, {"-1"}, {"992 "}, {"0992"}, {"1", "2", "3"}, {"99999999999"}, {""}, {"992;id"}} {
		if GroupAdd(bad) == nil {
			t.Errorf("%q deveria ser recusado", bad)
		}
	}
}

func TestShmMB(t *testing.T) {
	for _, v := range []int{0, 64, 1024, MaxShmMB} {
		if err := ShmMB(v); err != nil {
			t.Errorf("%d: %v", v, err)
		}
	}
	for _, v := range []int{-1, MaxShmMB + 1, 1 << 30} {
		if ShmMB(v) == nil {
			t.Errorf("%d deveria ser recusado", v)
		}
	}
}
