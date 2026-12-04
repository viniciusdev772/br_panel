package validate

import (
	"errors"
	"fmt"
	"path"
	"slices"
)

// AllowedDevices are the host devices a container may receive. Only /dev/kvm: it gives a virtual
// machine inside the container (an Android emulator, a Windows guest) the processor's hardware
// virtualization, and it cannot read the host's memory or disks. Never block devices, /dev/mem,
// /dev/fuse, /dev/net/tun (the emulators fall back to user-mode networking without it) nor GPUs.
var AllowedDevices = []string{"/dev/kvm"}

// MaxShmMB is the largest /dev/shm a container may ask for: browsers and remote desktops need 1-2
// GiB (Docker's 64 MiB makes them crash); more would only eat the server's memory.
const MaxShmMB = 4096

// Devices checks the devices of a container app: each one in AllowedDevices, written exactly
// (no "..", no links spelled another way), without duplicates. It returns the list sorted.
func Devices(list []string) ([]string, error) {
	var out []string
	for _, d := range list {
		if path.Clean(d) != d || !slices.Contains(AllowedDevices, d) {
			return nil, fmt.Errorf("dispositivo %q não permitido (permitido: %v)", d, AllowedDevices)
		}
		if !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	slices.Sort(out)
	return out, nil
}

// ShmMB checks the size of /dev/shm in MiB: 0 keeps Docker's default (64 MiB).
func ShmMB(mb int) error {
	if mb < 0 || mb > MaxShmMB {
		return errors.New("o tamanho de /dev/shm vai de 0 a 4096 MB")
	}
	return nil
}
