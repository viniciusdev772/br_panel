package deploy

import "github.com/viniciusdev772/br_panel/internal/store"

// idleOffset picks the port block a docker deploy starts its n new instances on while the live
// block keeps serving (blue/green by port block).
//
// The candidates are offset 0 and offset Stride. A candidate qualifies when its n ports fit in the
// app's reservation (off+n <= Slots) and the absolute range [Port+off, Port+off+n) does not touch
// the live block [Port+PortOff, Port+PortOff+ActiveN). The first qualifying candidate wins; the
// first deploy (ActiveN == 0) therefore gets 0. The check is on absolute ports, not on colors:
// after the replica count or the stride was edited, the live block can sit anywhere and a
// color-based rule would overlap it.
//
// ok is false when no candidate qualifies (the stride was grown past the live block, or n does
// not fit): the deploy then has to run as recreate, with off 0, and say so in its log. A
// recreate-strategy app always gets (0, true): replacing in place is what it asked for.
func idleOffset(a store.App, n int) (off int, ok bool) {
	if !a.IsDocker() || !a.Docker.IsBlueGreen() {
		return 0, true
	}
	n = max(n, 1)
	liveLo, liveHi := a.InstancePort(0), a.InstancePort(0)+a.ActiveN // [liveLo, liveHi)
	for _, cand := range []int{0, a.Stride()} {
		if cand+n > a.Slots() {
			continue
		}
		lo, hi := a.Port+cand, a.Port+cand+n
		if a.ActiveN > 0 && lo < liveHi && liveLo < hi {
			continue
		}
		return cand, true
	}
	return 0, false
}
