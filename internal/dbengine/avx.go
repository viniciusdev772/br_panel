package dbengine

import (
	"context"
	"errors"
	"fmt"
)

// errNoAVX explains why MongoDB cannot run on a machine: version 5.0 and newer need the AVX
// instruction set on x86-64.
var errNoAVX = errors.New("a CPU deste servidor não tem AVX, exigido pelo MongoDB 5.0 ou mais novo; use PostgreSQL, MariaDB ou Redis, ou outro servidor")

// checkAVX asks the server behind r whether it can run MongoDB. A machine that is not x86-64 (arm64
// builds do not need AVX) or whose cpuinfo cannot be read passes: the installer checks again.
func (r runner) checkAVX(ctx context.Context) error {
	out, err := r.sh(ctx, nil, `[ "$(uname -m)" = x86_64 ] && [ -r /proc/cpuinfo ] && ! grep -qw avx /proc/cpuinfo && echo noavx; exit 0`)
	if err != nil {
		return fmt.Errorf("verificar a CPU: %w", err)
	}
	if out == "noavx" {
		return errNoAVX
	}
	return nil
}
