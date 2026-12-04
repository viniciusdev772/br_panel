package validate

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

var (
	jobNameRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,39}$`)
	jobServiceRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,62}$`)
)

// MaxJobCommand is the longest command of a scheduled task.
const MaxJobCommand = 2000

// JobName checks the name of a scheduled task: it is typed in the CLI and shown in events.
func JobName(n string) error {
	if !jobNameRe.MatchString(n) {
		return errors.New("o nome da tarefa usa letras minúsculas, números, - e _ (até 40 caracteres)")
	}
	return nil
}

// JobCommand checks the shell command of a task (run with `sh -c`, so it may span lines).
func JobCommand(c string) error {
	switch {
	case strings.TrimSpace(c) == "":
		return errors.New("o comando da tarefa é obrigatório")
	case len(c) > MaxJobCommand:
		return fmt.Errorf("o comando da tarefa passa de %d caracteres; coloque a lógica num script do repositório", MaxJobCommand)
	case strings.ContainsRune(c, 0):
		return errors.New("o comando da tarefa tem um caractere inválido")
	}
	return nil
}

// JobService checks the compose service a task runs in ("" = the main service).
func JobService(s string) error {
	if s != "" && !jobServiceRe.MatchString(s) {
		return errors.New("serviço do compose inválido")
	}
	return nil
}

// JobTimeout checks the time limit of a run, in seconds.
func JobTimeout(s int) error {
	if s < 1 || s > 3600 {
		return errors.New("o tempo limite da tarefa fica entre 1 e 3600 segundos")
	}
	return nil
}
