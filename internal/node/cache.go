package node

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/viniciusdev772/br_panel/internal/buildcache"
)

// PathCache runs one operation on the build cache of that server (<data>/cache, see buildcache).
const PathCache = "/v1/cache"

// Operations of PathCache.
const (
	CacheEnsure = "ensure" // create the folders and hand them to Owner
	CacheInfo   = "info"   // sizes per tool
	CachePrune  = "prune"  // delete what nobody used for Days days
	CacheClear  = "clear"  // delete everything
)

// MaxCacheDays bounds CacheReq.Days (the same limit the panel's own form has).
const MaxCacheDays = 3650

// CacheReq is the body of PathCache.
type CacheReq struct {
	Op string `json:"op"`
	// DataDir is the panel's data folder on that server: the cache is <DataDir>/cache.
	DataDir string `json:"data_dir"`
	// Owner is the apps' account that must be able to write to the cache (CacheEnsure only).
	Owner string `json:"owner,omitempty"`
	// Days is the age limit of CachePrune.
	Days int `json:"days,omitempty"`
}

// CacheReply is the answer of PathCache.
type CacheReply struct {
	Dir   string            `json:"dir,omitempty"`
	Total int64             `json:"total"`
	Items []buildcache.Item `json:"items,omitempty"`
	Files int               `json:"files,omitempty"` // removed by CachePrune
	Freed int64             `json:"freed,omitempty"` // bytes freed by CachePrune and CacheClear
	Err   string            `json:"err,omitempty"`
}

// Validate checks the request: nothing in it reaches a shell, and the folder is always the one
// called "cache" inside DataDir.
func (q CacheReq) Validate() error {
	switch q.Op {
	case CacheEnsure, CacheInfo, CachePrune, CacheClear:
	default:
		return fmt.Errorf("operação de cache inválida: %q", q.Op)
	}
	if !filepath.IsAbs(q.DataDir) || filepath.Clean(q.DataDir) != q.DataDir || q.DataDir == "/" {
		return errors.New("pasta de dados inválida")
	}
	if q.Days < 0 || q.Days > MaxCacheDays {
		return errors.New("dias fora do limite")
	}
	if q.Owner != "" && (!runtimeUserRe.MatchString(q.Owner) || q.Owner == "root") {
		return fmt.Errorf("usuário inválido: %q", q.Owner)
	}
	return nil
}

// CacheManager is implemented by the nodes that keep a build cache (Local and Remote).
type CacheManager interface {
	CacheOp(ctx context.Context, q CacheReq) (CacheReply, error)
}

// CacheOp implements CacheManager on this machine.
func (Local) CacheOp(_ context.Context, q CacheReq) (CacheReply, error) {
	if err := q.Validate(); err != nil {
		return CacheReply{}, err
	}
	c := buildcache.New(q.DataDir)
	rep := CacheReply{Dir: c.Dir}
	switch q.Op {
	case CacheEnsure:
		if err := c.Ensure(q.Owner); err != nil {
			return rep, err
		}
	case CachePrune:
		files, freed, err := c.Prune(time.Duration(q.Days) * 24 * time.Hour)
		rep.Files, rep.Freed = files, freed
		if err != nil {
			return rep, err
		}
	case CacheClear:
		freed, err := c.Clear()
		rep.Freed = freed
		if err != nil {
			return rep, err
		}
	}
	rep.Items = c.Items()
	rep.Total = c.Total()
	return rep, nil
}

// CacheOp implements CacheManager.
func (r *Remote) CacheOp(ctx context.Context, q CacheReq) (CacheReply, error) {
	var rep CacheReply
	if err := r.call(ctx, PathCache, q, &rep); err != nil {
		return CacheReply{}, err
	}
	if rep.Err != "" {
		return rep, errors.New(rep.Err)
	}
	return rep, nil
}
