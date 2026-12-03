package docker

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
)

// SetLiveRestore turns live-restore on or off in the content of daemon.json, unlike
// MergeDaemonConfig overriding what the file says: the admin asked for it on the screen. Every
// other key stays as written. changed is false when the file already says so (merged is then
// existing, byte for byte). live-restore is applied by a reload; no restart is needed.
func SetLiveRestore(existing []byte, on bool) (merged []byte, changed bool, err error) {
	cur := map[string]any{}
	if len(bytes.TrimSpace(existing)) > 0 {
		dec := json.NewDecoder(bytes.NewReader(existing))
		dec.UseNumber()
		if err := dec.Decode(&cur); err != nil {
			return nil, false, fmt.Errorf("daemon.json inválido: %w (corrija o arquivo ou apague-o; o painel não altera um arquivo que não consegue ler)", err)
		}
		if dec.More() {
			return nil, false, errors.New("daemon.json inválido: há conteúdo depois do objeto JSON")
		}
		if cur == nil {
			cur = map[string]any{}
		}
	}
	if v, ok := cur["live-restore"].(bool); ok && v == on {
		return existing, false, nil
	}
	cur["live-restore"] = on
	out, err := json.MarshalIndent(cur, "", "  ")
	if err != nil {
		return nil, false, err
	}
	return append(out, '\n'), true, nil
}
