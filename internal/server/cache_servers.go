package server

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/deploy"
)

// The build cache of the other servers (docs/adr/0010): each server keeps its own <data>/cache and
// the cache screens, `cache prune` and `cache clear` cover them all. Total and Items of cacheInfo
// stay this server's own; Servers has one entry per other server.

// remoteCacheTimeout bounds one round of questions to the other servers.
const remoteCacheTimeout = 3 * time.Minute

// remoteCaches runs op (node.CacheInfo, CachePrune or CacheClear) on the cache of every other server.
func (s *Server) remoteCaches(ctx context.Context, op string, days int) []deploy.ServerCache {
	ctx, cancel := context.WithTimeout(ctx, remoteCacheTimeout)
	defer cancel()
	return s.dep.RemoteCaches(ctx, op, days)
}

// remoteSummary is the sentence added to the result message of a prune or a clear.
func remoteSummary(list []deploy.ServerCache, prune bool) string {
	var parts []string
	for _, sc := range list {
		switch {
		case sc.Err != "":
			parts = append(parts, sc.Node+": falhou ("+sc.Err+")")
		case prune:
			parts = append(parts, sc.Node+": "+strconv.Itoa(sc.Files)+" arquivos, "+humanBytes(sc.Freed))
		default:
			parts = append(parts, sc.Node+": "+humanBytes(sc.Freed))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return " Outros servidores: " + strings.Join(parts, "; ") + "."
}
