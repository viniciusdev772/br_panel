package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/viniciusdev772/br_panel/internal/node"
)

// dataDirOK accepts the panel's data folder as the panel sent it when the server joined: exactly
// one of the roots, and never the shared systemd folder.
func (p Policy) dataDirOK(dir string) error {
	if !p.isRoot(dir) || unitRoot(dir) {
		return errors.New("pasta de dados fora das pastas do BR Panel")
	}
	return nil
}

// runtimeOK is the policy of PathRuntime: a runtime of the closed list, installed under the data
// folder and checked as the apps' account.
func (p Policy) runtimeOK(q node.RuntimeReq) error {
	if err := q.Validate(); err != nil {
		return err
	}
	if q.Name == node.RuntimeNode {
		if err := p.dataDirOK(q.DataDir); err != nil {
			return err
		}
		if q.User != "" {
			return userOK(q.User)
		}
	}
	return nil
}

// cacheOK is the policy of PathCache: the cache folder of the panel's data folder, nothing else.
func (p Policy) cacheOK(q node.CacheReq) error {
	if err := q.Validate(); err != nil {
		return err
	}
	if err := p.dataDirOK(q.DataDir); err != nil {
		return err
	}
	if q.Owner != "" {
		return userOK(q.Owner)
	}
	return nil
}

// registerRuntimes serves the runtime installs and the build cache of this server (docs/adr/0010).
func registerRuntimes(mux *http.ServeMux, n node.Node, p Policy) {
	var installMu sync.Mutex // one install at a time: nvm and apt both lock their own state
	serve := func(path string, h func(r *http.Request) (any, error)) {
		mux.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
			r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
			out, err := h(r)
			if err != nil {
				http.Error(w, err.Error(), http.StatusForbidden)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(out)
		})
	}
	serve(node.PathRuntime, func(r *http.Request) (any, error) {
		var in node.RuntimeReq
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			return nil, errors.New("pedido inválido")
		}
		if err := p.runtimeOK(in); err != nil {
			return nil, err
		}
		rt, ok := n.(node.Runtimer)
		if !ok {
			return nil, errors.New("este servidor não instala runtimes")
		}
		installMu.Lock()
		defer installMu.Unlock()
		ctx, cancel := context.WithTimeout(r.Context(), 25*time.Minute)
		defer cancel()
		var out limitedBuf
		err := rt.InstallRuntime(ctx, &out, in)
		rep := node.Reply{Out: out.String()}
		if err != nil {
			rep.Err = err.Error()
		}
		return rep, nil
	})
	serve(node.PathCache, func(r *http.Request) (any, error) {
		var in node.CacheReq
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			return nil, errors.New("pedido inválido")
		}
		if err := p.cacheOK(in); err != nil {
			return nil, err
		}
		cm, ok := n.(node.CacheManager)
		if !ok {
			return nil, errors.New("este servidor não guarda cache de build")
		}
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
		defer cancel()
		rep, err := cm.CacheOp(ctx, in)
		if err != nil {
			rep.Err = err.Error()
		}
		return rep, nil
	})
}

// limitedBuf keeps the last 64 KiB of an install's output: the reply is one JSON body.
type limitedBuf struct{ b []byte }

func (l *limitedBuf) Write(p []byte) (int, error) {
	l.b = append(l.b, p...)
	if len(l.b) > 64<<10 {
		l.b = l.b[len(l.b)-64<<10:]
	}
	return len(p), nil
}

func (l *limitedBuf) String() string { return string(l.b) }
