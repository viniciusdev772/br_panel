package execx

import (
	"bytes"
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunLogsCommandAndOutput(t *testing.T) {
	var log strings.Builder
	if err := Run(context.Background(), &log, "echo", "olá", "mundo"); err != nil {
		t.Fatal(err)
	}
	if got := log.String(); got != "$ echo olá mundo\nolá mundo\n" {
		t.Errorf("log: %q", got)
	}
}

func TestRunDoesNotUseShell(t *testing.T) {
	var log strings.Builder
	if err := Run(context.Background(), &log, "echo", "a; echo injetado"); err != nil {
		t.Fatal(err)
	}
	if strings.Count(log.String(), "injetado") != 2 { // once in the echoed command line, once as echo's literal argument
		t.Errorf("o argumento deve ser literal, não interpretado: %q", log.String())
	}
}

func TestRunReportsFailure(t *testing.T) {
	var log strings.Builder
	if err := Run(context.Background(), &log, "sh", "-c", "echo falhou >&2; exit 3"); err == nil {
		t.Error("esperava erro")
	}
	if !strings.Contains(log.String(), "falhou") {
		t.Errorf("stderr deve ir para o log: %q", log.String())
	}
	if err := Run(context.Background(), &log, "programa-que-nao-existe-xyz"); err == nil {
		t.Error("esperava erro de execução")
	}
}

func TestRunOptsDirEnvStdinCapture(t *testing.T) {
	dir := t.TempDir()
	var log strings.Builder
	var out bytes.Buffer
	o := Opts{Dir: dir, Env: []string{"SO_ESTA=sim"}, Stdin: strings.NewReader("entrada\n"), Capture: &out}
	err := RunOpts(context.Background(), &log, o, "sh", "-c", `pwd; echo "$SO_ESTA:${HOME-semhome}"; cat; echo erro >&2`)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Fields(out.String())
	if len(got) != 3 || got[1] != "sim:semhome" || got[2] != "entrada" {
		t.Fatalf("saída capturada: %q", out.String())
	}
	if st1, st2 := statOf(t, dir), statOf(t, got[0]); st1 != st2 {
		t.Errorf("diretório de trabalho: %q", got[0])
	}
	if strings.Contains(log.String(), "entrada") || strings.Contains(log.String(), "sim:") {
		t.Errorf("a saída capturada não vai para o log: %q", log.String())
	}
	if !strings.Contains(log.String(), "erro") || !strings.HasPrefix(log.String(), "$ sh -c ") {
		t.Errorf("stderr e a linha de comando vão para o log: %q", log.String())
	}
}

func statOf(t *testing.T, p string) string {
	t.Helper()
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return real
}

func TestRunOptsZeroValueInheritsEnvAndLogsOutput(t *testing.T) {
	t.Setenv("BRP_EXECX_TEST", "herdado")
	var log strings.Builder
	if err := RunOpts(context.Background(), &log, Opts{}, "sh", "-c", `echo "$BRP_EXECX_TEST"`); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(log.String(), "herdado\n") {
		t.Errorf("log: %q", log.String())
	}
	var out bytes.Buffer
	err := RunOpts(context.Background(), &log, Opts{Capture: &out}, "sh", "-c", "echo x; exit 4")
	if err == nil || strings.TrimSpace(out.String()) != "x" {
		t.Errorf("falha deve ser devolvida e a saída capturada mesmo assim: %v %q", err, out.String())
	}
}

func TestRunOptsEmptyEnvIsNotInherited(t *testing.T) {
	t.Setenv("BRP_EXECX_TEST", "vazou")
	var out bytes.Buffer
	if err := RunOpts(context.Background(), io.Discard, Opts{Env: []string{}, Capture: &out}, "/bin/sh", "-c", `echo "[${BRP_EXECX_TEST}]"`); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out.String()) != "[]" {
		t.Errorf("env vazio não pode herdar nada: %q", out.String())
	}
}
