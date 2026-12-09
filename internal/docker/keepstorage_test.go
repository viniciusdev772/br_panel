package docker

import "testing"

func TestKeepStorageForTotal(t *testing.T) {
	const gb = uint64(1) << 30
	for _, c := range []struct {
		total uint64
		want  int
	}{{0, 1}, {3 * gb, 1}, {53 * gb, 10}, {100 * gb, 20}, {2000 * gb, 20}} {
		if got := KeepStorageForTotal(c.total); got != c.want {
			t.Errorf("KeepStorageForTotal(%d GB) = %d, quero %d", c.total/gb, got, c.want)
		}
	}
}
