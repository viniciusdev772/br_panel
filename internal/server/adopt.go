package server

import (
	"errors"
	"fmt"
	"strings"

	"github.com/viniciusdev772/br_panel/internal/cluster"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/validate"
)

// Adopting an existing BR Panel (docs/adr/0010, cluster/adopt.go): clusterReg is the panel's side.

// InviteName implements cluster.Adopter.
func (c clusterReg) InviteName(hash string) (string, error) { return c.st.InviteName(hash) }

// appOf maps an adopted app after validating every field the same way the app form does; the old
// server is not trusted more than a browser.
func appOf(x cluster.AdoptApp, node string) (store.App, error) {
	a := store.App{Name: x.Name, Repo: x.Repo, Branch: x.Branch, BuildCmd: x.BuildCmd, StartCmd: x.StartCmd, Port: x.Port,
		Domain: x.Domain, AutoDeploy: x.AutoDeploy, Env: x.Env, Replicas: max(x.Replicas, 1), MemoryMB: x.MemoryMB,
		CPUPercent: x.CPUPercent, RateLimit: x.RateLimit, RootDir: x.RootDir, WatchPaths: x.WatchPaths, Kind: x.Kind, Node: node}
	for _, err := range []error{
		validate.Name(a.Name), validate.Repo(a.Repo), validate.Branch(a.Branch),
		validate.Command("Comando de build", a.BuildCmd, false), validate.Command("Comando de início", a.StartCmd, false),
		validate.Port(a.Port), validate.Domain(a.Domain),
		validate.Scale(a.Replicas, a.MemoryMB, a.CPUPercent, a.RateLimit),
	} {
		if err != nil {
			return a, err
		}
	}
	var err error
	if a.RootDir, err = validate.RootDir(a.RootDir); err != nil {
		return a, err
	}
	if a.WatchPaths, err = validate.WatchPaths(a.WatchPaths); err != nil {
		return a, err
	}
	if _, err = validate.ParseEnv(a.Env); err != nil {
		return a, err
	}
	return a, nil
}

// AdoptConflicts implements cluster.Adopter.
func (c clusterReg) AdoptConflicts(apps []cluster.AdoptApp) []string {
	var out []string
	if len(apps) == 0 {
		return nil
	}
	names, domains := map[string]bool{}, map[string]bool{}
	for _, x := range apps {
		switch {
		case names[x.Name]:
			out = append(out, x.Name+": nome repetido no pedido")
			continue
		case c.st.NameTaken(x.Name):
			out = append(out, x.Name+": já existe uma aplicação ou banco com esse nome neste painel")
		}
		names[x.Name] = true
		if _, err := appOf(x, "x"); err != nil {
			out = append(out, x.Name+": "+err.Error())
		}
		if x.Domain != "" {
			if domains[x.Domain] {
				out = append(out, x.Name+": domínio repetido no pedido")
			} else if owner, taken := c.st.DomainOwner(x.Domain); taken {
				out = append(out, fmt.Sprintf("%s: o domínio %s já é da aplicação %s", x.Name, x.Domain, owner))
			} else if c.panelDomain != nil && x.Domain == c.panelDomain() {
				out = append(out, fmt.Sprintf("%s: o domínio %s é o do próprio painel", x.Name, x.Domain))
			}
			domains[x.Domain] = true
		}
	}
	return out
}

// Adopt implements cluster.Adopter: the apps are recorded as deployed on the new server, without
// touching it.
func (c clusterReg) Adopt(name string, apps []cluster.AdoptApp) error {
	var errs []string
	for _, x := range apps {
		a, err := appOf(x, name)
		if err == nil {
			err = c.st.Create(a)
		}
		if err != nil {
			errs = append(errs, x.Name+": "+err.Error())
			continue
		}
		c.st.FinishDeploy(a.Name, true) // it is running there already
		c.st.AddEvent("app", a.Name, "Aplicação adotada do servidor "+name)
	}
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}
