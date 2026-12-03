package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/viniciusdev772/br_panel/internal/agent"
	"github.com/viniciusdev772/br_panel/internal/cli"
	"github.com/viniciusdev772/br_panel/internal/cluster"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/templates"
)

// `brpanel cluster join` adopts this server into another BR Panel (docs/adr/0010): the apps of
// this panel's database are sent to the main panel, which records them as running here; their
// units keep running untouched. Then this panel is stopped and the agent takes its place.

func clusterMain(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "join" {
		fmt.Fprintln(stderr, "USO: brpanel cluster join --panel HOST:PORTA --pin sha256//… [--data PASTA] [--panel-unit brpanel.service] [--dry-run] (convite pela entrada padrão)")
		return 2
	}
	fs := flag.NewFlagSet("cluster join", flag.ContinueOnError)
	fs.SetOutput(stderr)
	panel := fs.String("panel", "", "HOST:PORTA do painel principal")
	pin := fs.String("pin", "", "pin da chave do painel principal (sha256//…)")
	data := fs.String("data", cli.DefaultData, "pasta de dados do BR Panel desta VPS")
	unit := fs.String("panel-unit", "brpanel.service", "serviço systemd do painel antigo, que será parado e desabilitado")
	dry := fs.Bool("dry-run", false, "só mostra o que seria adotado, sem enviar nada nem parar o painel")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	if *panel == "" || !strings.HasPrefix(*pin, "sha256//") {
		fmt.Fprintln(stderr, "ERRO: informe --panel e --pin (copie o comando de convite do painel principal)")
		return 2
	}
	apps, problems, warnings, err := collectAdoptable(*data)
	if err != nil {
		fmt.Fprintln(stderr, "ERRO:", err)
		return 1
	}
	for _, w := range warnings {
		fmt.Fprintln(stderr, "AVISO:", w)
	}
	if len(problems) > 0 {
		fmt.Fprintln(stderr, "ERRO: este painel tem itens que a adoção ainda não leva. Nada foi enviado nem parado:")
		for _, p := range problems {
			fmt.Fprintln(stderr, "  -", p)
		}
		fmt.Fprintln(stderr, "DICA: exclua ou recrie esses itens no painel principal e rode de novo.")
		return 1
	}
	names := make([]string, len(apps))
	for i, a := range apps {
		names[i] = a.Name
	}
	fmt.Fprintf(stdout, "Aplicações a adotar (%d): %s\n", len(apps), strings.Join(names, ", "))
	if *dry {
		fmt.Fprintln(stdout, "OK: simulação concluída; nada foi enviado.")
		return 0
	}
	// The invitation comes on stdin: never in argv, where other users of the machine could read it.
	token, _ := bufio.NewReader(io.LimitReader(stdin, 256)).ReadString('\n')
	token = strings.TrimSpace(token)
	if token == "" {
		fmt.Fprintln(stderr, "ERRO: o convite não chegou (ele vem pela entrada padrão)")
		return 2
	}
	cfg, err := agent.Adopt(context.Background(), agentDir, *panel, *pin, token, hello(""), apps)
	if err != nil {
		fmt.Fprintln(stderr, "ERRO:", err)
		return 1
	}
	// The panel keeps the apps' units running by itself: stopping it only stops the web interface
	// and the scheduler. Its agent comes up before it goes away.
	if err := installAgentService(); err != nil {
		fmt.Fprintln(stderr, "ERRO:", err, "- as aplicações foram registradas no painel principal mas o agente não subiu; rode `brpanel agent run` ou reinstale o serviço")
		return 1
	}
	if out, err := exec.Command("systemctl", "disable", "--now", *unit).CombinedOutput(); err != nil {
		fmt.Fprintf(stderr, "AVISO: não consegui parar o painel antigo (%s): %v %s\nPare-o à mão: systemctl disable --now %s\n", *unit, err, strings.TrimSpace(string(out)), *unit)
	}
	fmt.Fprintf(stdout, "OK: este servidor entrou no painel como %q com %d aplicações, sem reiniciá-las. O painel antigo foi parado; o Nginx daqui continua atendendo os domínios até você apontar o DNS para o painel principal.\n", cfg.Name, len(apps))
	return 0
}

// collectAdoptable reads the database of the BR Panel in dataDir (a copy of it, so the running
// panel is not disturbed and migrations never touch the original) and returns the apps to adopt,
// what blocks the adoption (problems) and what is lost on the way (warnings).
func collectAdoptable(dataDir string) (apps []cluster.AdoptApp, problems, warnings []string, err error) {
	src := filepath.Join(dataDir, "brpanel.db")
	if _, err := os.Stat(src); err != nil {
		return nil, nil, nil, fmt.Errorf("não achei o banco do BR Panel em %s (use --data)", src)
	}
	tmp, err := os.MkdirTemp("", "brpanel-adopt-")
	if err != nil {
		return nil, nil, nil, err
	}
	defer os.RemoveAll(tmp)
	for _, suffix := range []string{"", "-wal", "-shm"} {
		b, rerr := os.ReadFile(src + suffix)
		if rerr != nil {
			if suffix == "" {
				return nil, nil, nil, rerr
			}
			continue
		}
		if err := os.WriteFile(filepath.Join(tmp, "brpanel.db"+suffix), b, 0o600); err != nil {
			return nil, nil, nil, err
		}
	}
	st, err := store.Open(filepath.Join(tmp, "brpanel.db"))
	if err != nil {
		return nil, nil, nil, fmt.Errorf("lendo o banco: %w", err)
	}
	defer st.Close()
	if dbs := st.ListDatabases(); len(dbs) > 0 {
		var n []string
		for _, d := range dbs {
			n = append(n, d.Name)
		}
		problems = append(problems, "bancos de dados ainda não são adotados: "+strings.Join(n, ", "))
	}
	for _, a := range st.List() {
		switch {
		case a.IsDocker():
			problems = append(problems, a.Name+": aplicação Docker")
			continue
		case a.Repo == "" || strings.HasPrefix(a.Repo, templates.RefPrefix):
			problems = append(problems, a.Name+": aplicação de modelo (n8n, Uptime Kuma…)")
			continue
		case a.Remote():
			continue // already on another server: not this machine's to hand over
		case len(st.ListMounts(a.Name)) > 0:
			problems = append(problems, a.Name+": usa pasta guardada ou arquivo montado")
			continue
		case strings.Contains(a.Env, "${{"):
			problems = append(problems, a.Name+": usa variáveis de banco de dados (${{…}})")
			continue
		}
		if len(st.ListJobs(a.Name)) > 0 {
			warnings = append(warnings, a.Name+": as tarefas agendadas não são levadas; recrie-as no painel principal")
		}
		if len(a.Web.Domains)+len(a.Web.Users) > 0 || a.Web.Maintenance {
			warnings = append(warnings, a.Name+": domínios extras, senha de acesso e página de manutenção não são levados; o Nginx desta VPS continua com eles")
		}
		apps = append(apps, cluster.AdoptApp{Name: a.Name, Repo: a.Repo, Branch: a.Branch, BuildCmd: a.BuildCmd, StartCmd: a.StartCmd,
			Port: a.Port, Domain: a.Domain, AutoDeploy: a.AutoDeploy, Env: a.Env, Replicas: a.Replicas, MemoryMB: a.MemoryMB,
			CPUPercent: a.CPUPercent, RateLimit: a.RateLimit, RootDir: a.RootDir, WatchPaths: a.WatchPaths, Kind: a.Kind})
	}
	return apps, problems, warnings, nil
}
