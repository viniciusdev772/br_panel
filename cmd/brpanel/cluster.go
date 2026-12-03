package main

import (
	"bufio"
	"context"
	"encoding/json"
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
	"github.com/viniciusdev772/br_panel/internal/secretbox"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// `brpanel cluster join` adopts this server into another BR Panel (docs/adr/0010): everything
// this panel's database manages (apps of every kind, databases, scheduled tasks, extra domains,
// access passwords, maintenance pages, storage, backup destinations) is sent to the main panel,
// which records it as running here; their units and containers keep running untouched. Then this
// panel is stopped and the agent takes its place.

func clusterMain(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "join" {
		fmt.Fprintln(stderr, "USO: brpanel cluster join --panel HOST:PORTA --pin sha256//… [--data PASTA] [--panel-unit brpanel.service] [--keep-nginx=false] [--dry-run] (convite pela entrada padrão)")
		return 2
	}
	fs := flag.NewFlagSet("cluster join", flag.ContinueOnError)
	fs.SetOutput(stderr)
	panel := fs.String("panel", "", "HOST:PORTA do painel principal")
	pin := fs.String("pin", "", "pin da chave do painel principal (sha256//…)")
	data := fs.String("data", cli.DefaultData, "pasta de dados do BR Panel desta VPS")
	unit := fs.String("panel-unit", "brpanel.service", "serviço systemd do painel antigo, que será parado e desabilitado")
	keepNginx := fs.Bool("keep-nginx", true, "manter o Nginx desta VPS atendendo os domínios (padrão); com --keep-nginx=false ele é parado e desabilitado ao final, o que tira os sites do ar se o DNS ainda apontar para cá")
	dry := fs.Bool("dry-run", false, "só mostra o que seria adotado, sem enviar nada nem parar o painel")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	if *panel == "" || !strings.HasPrefix(*pin, "sha256//") {
		fmt.Fprintln(stderr, "ERRO: informe --panel e --pin (copie o comando de convite do painel principal)")
		return 2
	}
	bundle, warnings, err := collectAdoptable(*data)
	if err != nil {
		fmt.Fprintln(stderr, "ERRO:", err)
		return 1
	}
	for _, w := range warnings {
		fmt.Fprintln(stderr, "AVISO:", w)
	}
	fmt.Fprintf(stdout, "A adotar: %d aplicações (%s), %d bancos (%s)\n", len(bundle.Apps), strings.Join(appNames(bundle), ", "), len(bundle.Databases), strings.Join(dbNames(bundle), ", "))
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
	ctx := context.Background()
	// First half: the main panel judges the bundle without spending the invitation, and says
	// which folders it uses, so what cannot work is found before anything is sent or stopped.
	plan, err := agent.AdoptCheck(ctx, *panel, *pin, token, hello(""), bundle)
	if err != nil {
		fmt.Fprintln(stderr, "ERRO:", err)
		return 1
	}
	principalData := plan.Roots[0]
	if err := bridgeCheck(principalData, *data); err != nil {
		fmt.Fprintln(stderr, "ERRO:", err, "Nada foi enviado nem parado.")
		return 1
	}
	cfg, err := agent.AdoptAll(ctx, agentDir, *panel, *pin, token, hello(""), bundle)
	if err != nil {
		fmt.Fprintln(stderr, "ERRO:", err)
		return 1
	}
	// The main panel looks for files under its own data folder; here they live in --data, so its
	// path becomes a link to ours. Nothing is moved, nothing restarts.
	if err := bridgeApply(principalData, *data); err != nil {
		fmt.Fprintln(stderr, "ERRO:", err, "- o painel principal já registrou tudo; crie o link à mão (ln -s) e rode `brpanel agent run`")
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
	if !*keepNginx {
		if out, err := exec.Command("systemctl", "disable", "--now", "nginx").CombinedOutput(); err != nil {
			fmt.Fprintf(stderr, "AVISO: não consegui parar o Nginx: %v %s\n", err, strings.TrimSpace(string(out)))
		}
	}
	fmt.Fprintf(stdout, "OK: este servidor entrou no painel como %q com %d aplicações e %d bancos, sem reiniciá-los. O painel antigo foi parado.\n", cfg.Name, len(bundle.Apps), len(bundle.Databases))
	if *keepNginx {
		fmt.Fprintln(stdout, "DICA: o Nginx desta VPS continua atendendo os domínios. Depois de apontar o DNS para o painel principal e republicar as aplicações lá, desligue-o com: systemctl disable --now nginx (ou rode de novo com --keep-nginx=false).")
	}
	return 0
}

func appNames(b cluster.AdoptBundle) []string {
	n := make([]string, len(b.Apps))
	for i, a := range b.Apps {
		n[i] = a.Name
	}
	return n
}

func dbNames(b cluster.AdoptBundle) []string {
	n := make([]string, len(b.Databases))
	for i, d := range b.Databases {
		n[i] = d.Name
	}
	return n
}

func rawJSON(v any, zero bool) json.RawMessage {
	if zero {
		return nil
	}
	b, _ := json.Marshal(v)
	return b
}

// collectAdoptable reads the database of the BR Panel in dataDir (a copy of it, so the running
// panel is not disturbed and migrations never touch the original) and returns what to hand over
// and what is lost on the way (warnings).
func collectAdoptable(dataDir string) (b cluster.AdoptBundle, warnings []string, err error) {
	src := filepath.Join(dataDir, "brpanel.db")
	if _, err := os.Stat(src); err != nil {
		return b, nil, fmt.Errorf("não achei o banco do BR Panel em %s (use --data)", src)
	}
	tmp, err := os.MkdirTemp("", "brpanel-adopt-")
	if err != nil {
		return b, nil, err
	}
	defer os.RemoveAll(tmp)
	for _, suffix := range []string{"", "-wal", "-shm"} {
		raw, rerr := os.ReadFile(src + suffix)
		if rerr != nil {
			if suffix == "" {
				return b, nil, rerr
			}
			continue
		}
		if err := os.WriteFile(filepath.Join(tmp, "brpanel.db"+suffix), raw, 0o600); err != nil {
			return b, nil, err
		}
	}
	st, err := store.Open(filepath.Join(tmp, "brpanel.db"))
	if err != nil {
		return b, nil, fmt.Errorf("lendo o banco: %w", err)
	}
	defer st.Close()
	// The key that seals registry passwords, S3 keys and the environment of releases. It is only
	// read: a panel that never had one has nothing sealed (and Open would create it).
	sealed := false
	if _, err := os.Stat(filepath.Join(dataDir, secretbox.KeyFile)); err == nil {
		box, err := secretbox.Open(dataDir)
		if err != nil {
			return b, nil, err
		}
		st.UseKey(box)
		sealed = true
	}
	set, err := st.LoadSettings()
	if err != nil {
		return b, nil, fmt.Errorf("lendo as configurações: %w", err)
	}
	b.DataDir, b.UnitDir = dataDir, set.UnitDir

	regs, tgts := map[string]bool{}, map[string]bool{}
	for _, d := range st.ListDatabases() {
		if d.Node != "" {
			continue // already on another server: not this machine's to hand over
		}
		tgt := st.DatabaseBackupTarget(d.Name)
		b.Databases = append(b.Databases, cluster.AdoptDatabase{Name: d.Name, Kind: d.Kind, Port: d.Port, Username: d.Username, Password: d.Password,
			DBName: d.DBName, Public: d.Public, BackupSchedule: d.BackupSchedule, Runtime: d.Runtime, Image: d.Image, BackupTarget: tgt})
		if tgt != "" {
			tgts[tgt] = true
		}
	}
	for _, a := range st.List() {
		if a.Remote() {
			continue
		}
		x := cluster.AdoptApp{Name: a.Name, Repo: a.Repo, Branch: a.Branch, BuildCmd: a.BuildCmd, StartCmd: a.StartCmd,
			Port: a.Port, Domain: a.Domain, AutoDeploy: a.AutoDeploy, Env: a.Env, Replicas: a.Replicas, MemoryMB: a.MemoryMB,
			CPUPercent: a.CPUPercent, RateLimit: a.RateLimit, RootDir: a.RootDir, WatchPaths: a.WatchPaths, Kind: a.Kind,
			Runtime: a.Runtime, PortOff: a.PortOff, ActiveN: a.ActiveN,
			Docker:    rawJSON(a.Docker, a.Docker.Source == "" && !a.IsDocker()),
			Web:       rawJSON(a.Web, len(a.Web.Domains) == 0 && len(a.Web.Users) == 0 && !a.Web.Maintenance && a.Web.MaintTitle == "" && a.Web.MaintText == "" && a.Web.MaxBodyMB == 0 && a.Web.ReadTimeout == 0),
			AutoScale: rawJSON(a.AutoScale, a.AutoScale == (store.AutoScale{})),
			VolumeBkp: st.VolumeBackup(a.Name), BackupTgt: st.AppBackupTarget(a.Name), DeployTok: st.DeployTokenHash(a.Name)}
		if x.VolumeBkp == "off" {
			x.VolumeBkp = ""
		}
		for _, m := range st.ListMounts(a.Name) {
			x.Mounts = append(x.Mounts, cluster.AdoptMount{Name: m.Name, Kind: m.Kind, Source: m.Source, Target: m.Target, Content: m.Content})
		}
		for _, j := range st.ListJobs(a.Name) {
			x.Jobs = append(x.Jobs, cluster.AdoptJob{Name: j.Name, Schedule: j.Schedule, Command: j.Command, Service: j.Service, Enabled: j.Enabled, Timeout: j.Timeout})
		}
		if a.IsDocker() {
			for _, r := range st.ListReleases(a.Name, 0) {
				if r.Status != store.ReleaseActive && r.Status != store.ReleaseRetired {
					continue
				}
				if sealed && r.Snapshot.Env == "" && a.Env != "" {
					warnings = append(warnings, fmt.Sprintf("%s: a versão %d não pôde ser aberta com a chave do painel; voltar para ela perde as variáveis dela", a.Name, r.Seq))
				}
				x.Releases = append(x.Releases, cluster.AdoptRelease{Seq: r.Seq, Created: r.Created.Unix(), Finished: unixOrZero(r), Reason: r.Reason, Commit: r.Commit,
					CommitMsg: r.CommitMsg, Image: r.Image, ImageID: r.ImageID, Status: r.Status, Owner: r.Owner, PortOff: r.PortOff, Stride: r.Stride,
					Instances: r.Instances, Active: r.ID == a.ActiveRelease, Snapshot: rawJSON(r.Snapshot, false)})
			}
			if a.Docker.Registry != "" {
				regs[a.Docker.Registry] = true
			}
		}
		if x.BackupTgt != "" {
			tgts[x.BackupTgt] = true
		}
		b.Apps = append(b.Apps, x)
	}
	for name := range regs {
		g, ok := st.GetRegistry(name)
		if !ok {
			continue // the main panel then refuses, naming the missing registry
		}
		if g.Password == "" {
			warnings = append(warnings, "registro "+name+": a senha não pôde ser lida (chave do painel perdida); cadastre-a de novo no painel principal")
		}
		b.Registries = append(b.Registries, cluster.AdoptRegistry{Name: g.Name, Server: g.Server, Username: g.Username, Password: g.Password})
	}
	for name := range tgts {
		t, ok := st.BackupTargetByName(name)
		if !ok {
			continue
		}
		if t.Broken {
			warnings = append(warnings, "destino de backup "+name+": a chave secreta não pôde ser lida; ele não vai junto")
			continue
		}
		b.Targets = append(b.Targets, cluster.AdoptTarget{Name: t.Name, Endpoint: t.Endpoint, Region: t.Region, Bucket: t.Bucket, Prefix: t.Prefix,
			AccessKey: t.AccessKey, SecretKey: t.SecretKey, PathStyle: t.PathStyle, Keep: t.Keep})
	}
	warnings = append(warnings, "não vão junto: histórico de eventos, métricas e execuções de tarefas, usuários e senha de login deste painel, canais de aviso, GitHub App e tokens da CLI (configure-os no painel principal)")
	return b, warnings, nil
}

func unixOrZero(r store.Release) int64 {
	if r.Finished.IsZero() {
		return 0
	}
	return r.Finished.Unix()
}
