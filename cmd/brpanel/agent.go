package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"github.com/viniciusdev772/br_panel/internal/agent"
	"github.com/viniciusdev772/br_panel/internal/cli"
	"github.com/viniciusdev772/br_panel/internal/node"
)

// The same binary is the agent of the other servers (docs/adr/0010): the panel serves its own
// executable to them, so both always run the same version. `brpanel agent …` never starts a panel.

const (
	agentDir = "/var/lib/brpanel-agent"
	// agentBinary is where the install script puts the program; the update replaces this file.
	agentBinary = "/usr/local/bin/brpanel-agent"
	agentUnit   = "/etc/systemd/system/brpanel-agent.service"
)

const agentUnitText = `[Unit]
Description=BR Panel - agente deste servidor
After=network-online.target
Wants=network-online.target

[Service]
ExecStart=/usr/local/bin/brpanel-agent agent run
Restart=always
RestartSec=5
OOMScoreAdjust=` + agentOOMScore + `

[Install]
WantedBy=multi-user.target
`

// agentOOMScore keeps the agent away from the kernel's out-of-memory killer (-1000 = never; this
// leaves room for it to go when nothing else is left).
const agentOOMScore = "-500"

func agentMain(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "USO: brpanel agent join --panel HOST:PORTA --pin sha256//… (convite pela entrada padrão) | brpanel agent run | brpanel agent status")
		return 2
	}
	switch args[0] {
	case "join":
		return agentJoin(args[1:], stdin, stdout, stderr)
	case "run":
		return agentRun(stderr)
	case "status":
		cfg, _, err := agent.Load(agentDir)
		if err != nil {
			fmt.Fprintln(stderr, "ERRO:", err)
			return 1
		}
		fmt.Fprintf(stdout, "OK: servidor %q ligado ao painel em %s\n", cfg.Name, cfg.Panel)
		return 0
	}
	fmt.Fprintf(stderr, "ERRO: comando do agente desconhecido %q\n", args[0])
	return 2
}

func hello(name string) node.Hello {
	host, _ := os.Hostname()
	return node.Hello{Name: name, Version: cli.Version, OS: runtime.GOOS, Arch: runtime.GOARCH, Hostname: host}
}

func agentJoin(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("agent join", flag.ContinueOnError)
	fs.SetOutput(stderr)
	panel := fs.String("panel", "", "HOST:PORTA do painel")
	pin := fs.String("pin", "", "pin da chave do painel (sha256//…)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *panel == "" || !strings.HasPrefix(*pin, "sha256//") {
		fmt.Fprintln(stderr, "ERRO: informe --panel e --pin (copie o comando de convite do painel)")
		return 2
	}
	// The invitation comes on stdin: never in argv, where other users of the machine could read it.
	token, _ := bufio.NewReader(io.LimitReader(stdin, 256)).ReadString('\n')
	token = strings.TrimSpace(token)
	if token == "" {
		fmt.Fprintln(stderr, "ERRO: o convite não chegou (ele vem pela entrada padrão)")
		return 2
	}
	cfg, err := agent.Join(context.Background(), agentDir, *panel, *pin, token, hello(""))
	if err != nil {
		fmt.Fprintln(stderr, "ERRO:", err)
		return 1
	}
	if err := installAgentService(); err != nil {
		fmt.Fprintln(stderr, "ERRO:", err)
		return 1
	}
	fmt.Fprintf(stdout, "OK: este servidor entrou no painel como %q. Ele já aparece em Servidores.\n", cfg.Name)
	return 0
}

// installAgentService writes the agent's unit and (re)starts it.
func installAgentService() error {
	if err := os.WriteFile(agentUnit, []byte(agentUnitText), 0o644); err != nil {
		return fmt.Errorf("gravando o serviço do agente: %w", err)
	}
	for _, a := range [][]string{{"daemon-reload"}, {"enable", "--now", "brpanel-agent.service"}, {"restart", "brpanel-agent.service"}} {
		if out, err := exec.Command("systemctl", a...).CombinedOutput(); err != nil {
			return fmt.Errorf("systemctl %s: %v %s", a[0], err, out)
		}
	}
	return nil
}

func agentRun(stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	// When the server runs out of memory (an emulator's virtual machine), the kernel should stop
	// a container, not the agent: without it the panel loses the server and cannot even stop that
	// container. Set here too, for agents installed with an older unit file.
	_ = os.WriteFile("/proc/self/oom_score_adj", []byte(agentOOMScore), 0o644)
	run := func(name string, args ...string) error { return exec.Command(name, args...).Run() }
	err := agent.RunWith(ctx, agentDir, func(cfg agent.Config) http.Handler {
		for _, r := range cfg.Roots { // the panel's folders must exist here too
			_ = os.MkdirAll(r, 0o711)
		}
		_ = os.MkdirAll(filepath.Join(agentDir), 0o700)
		host, _, _ := net.SplitHostPort(cfg.Panel)
		restart := func() { // Restart=always in the unit also covers a failed restart
			_ = exec.Command("systemctl", "restart", "brpanel-agent.service").Run()
		}
		return agent.Handler(node.Local{}, agent.Policy{Roots: cfg.Roots, Hello: hello(cfg.Name), PanelHost: host,
			Update: agent.UpdateFuncGuarded(cfg, agentBinary, restart, func() error { return agent.ArmRollback(agentBinary, agent.RollbackAfter, run) })})
	}, func() { agent.ConfirmUpdate(agentBinary, run) })
	if err != nil {
		fmt.Fprintln(stderr, "ERRO:", err)
		return 1
	}
	return 0
}
