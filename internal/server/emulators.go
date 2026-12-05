package server

import (
	"fmt"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/sysinfo"
	"github.com/viniciusdev772/br_panel/internal/templates"
)

// Emulators (Android, Windows) run a virtual machine inside the container and need the processor's
// hardware virtualization through /dev/kvm. Whether a server has it depends on where it runs: a
// dedicated machine with VT-x/AMD-V on, or a VPS whose provider allows nested virtualization. The
// install checks the chosen server first, so nobody waits for a 6 GB download that cannot start.

// hostOf reads what the install of a template checks about a server ("" = this one): memory,
// cores and, in Virt, the processor and KVM. nil means unknown: the server is offline.
func (s *Server) hostOf(node string) *sysinfo.HostStats {
	if node == "" {
		h := sysinfo.ReadHost(s.cfg.DataDir, runtime.NumCPU())
		return &h
	}
	hub := s.currentHub()
	if hub == nil || !hub.Online(node) {
		return nil
	}
	h := hostWithin(hub.Node(node), s.cfg.DataDir, 3*time.Second)
	return &h
}

// fitHost is what templates.CheckFit needs from the host facts (zero values = unknown).
func fitHost(h *sysinfo.HostStats) templates.Host {
	if h == nil {
		return templates.Host{}
	}
	out := templates.Host{MemMB: int(h.MemTotal >> 20), Cores: h.CPUs}
	if h.Virt != nil {
		out.Arch = h.Virt.Arch
	}
	return out
}

// checkVirt refuses a template the server cannot run, in words a person can act on. An unknown
// server lets the install go on: the first deploy shows Docker's own error.
func checkVirt(t templates.Template, v *sysinfo.Virt, node string) error {
	if v == nil || t.Docker == nil {
		return nil
	}
	where := "Este servidor"
	if node != "" {
		where = "O servidor " + node
	}
	if arch := t.Docker.Arch; len(arch) > 0 && !slices.Contains(arch, v.Arch) {
		return fmt.Errorf("%s tem processador %s, e %s só existe para %s. Instale num servidor %s (Intel ou AMD)",
			where, v.Arch, t.Name, strings.Join(arch, " ou "), strings.Join(arch, " ou "))
	}
	if t.NeedsKVM() && !v.KVM {
		return fmt.Errorf("%s não tem virtualização de hardware (KVM), e %s precisa dela para ligar a máquina virtual. %s Sem KVM, o modelo Desktop Linux no navegador funciona",
			where, t.Name, kvmAdvice(*v))
	}
	return nil
}

// kvmAdvice says, in plain words, what to do about a server without KVM.
func kvmAdvice(v sysinfo.Virt) string {
	switch {
	case v.KVM:
		return "Este servidor tem KVM: emuladores funcionam."
	case v.CPUFlag:
		return "O processador tem virtualização, mas o módulo do sistema não está carregado: rode no servidor \"modprobe kvm_intel\" (Intel) ou \"modprobe kvm_amd\" (AMD) e confira se /dev/kvm apareceu."
	case v.InVM:
		return "O servidor é uma VPS e o provedor não repassa a virtualização para ela (virtualização aninhada desligada). Peça ao provedor para ligar a \"nested virtualization\" ou use um plano que tenha, ou um servidor dedicado."
	default:
		return "A virtualização do processador (Intel VT-x ou AMD-V) está desligada ou não existe: ligue na BIOS do servidor."
	}
}
