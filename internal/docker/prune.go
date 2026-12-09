package docker

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// PruneSpec selects what Prune removes. Pruning is done panel-side, object by object, and not with
// the Engine's own prune calls: `images/prune?dangling=false` would delete every retired
// `brpanel/<app>:rN` image (an unreferenced tag has no container), which are the rollback targets,
// and a label filter cannot protect a re-tagged `image` source because it carries the upstream's
// labels.
type PruneSpec struct {
	// Images removes dangling images; with AllImages every image that nothing uses, except the
	// protected ones below.
	Images, AllImages bool
	// BuildCache trims the BuildKit cache older than UntilHours, keeping a reserve.
	BuildCache bool
	// Containers removes stopped containers that belong to the panel (label brpanel.managed=1),
	// never databases.
	Containers bool
	// Volumes removes Docker volumes nothing uses. Only an explicit manual request sets it; the
	// scheduler never does.
	Volumes bool
	// UntilHours is the minimum age of what is removed (0 = anything).
	UntilHours int
	// KeepStorageGB is how much build cache stays, most recently used first, so the layers of the
	// last deploy (a base image, apt) survive a cleanup. 0 = sized from the disk this client sees
	// (right for the panel's own daemon only; callers of another server's daemon set it).
	KeepStorageGB int

	// KeepImage, KeepContainer and KeepVolume let the caller protect what only it knows about (an
	// image referenced by a release row in the retention window, the container of the active
	// release). They are consulted on top of the built-in protections.
	KeepImage     func(ImageSummary) bool
	KeepContainer func(ContainerSummary) bool
	KeepVolume    func(VolumeInfo) bool

	// Now is the clock (tests).
	Now func() time.Time
}

// PruneResult is what a Prune removed.
type PruneResult struct {
	Images, Containers, Volumes int
	ImageBytes                  int64 // sum of the removed images' sizes (shared layers may count twice)
	BuildCacheBytes             int64
	Notes                       []string // what was skipped and why
}

// Empty reports that nothing was removed.
func (r PruneResult) Empty() bool {
	return r.Images == 0 && r.Containers == 0 && r.Volumes == 0 && r.BuildCacheBytes == 0
}

// Summary is one pt-BR line for the activity feed and the flash message.
func (r PruneResult) Summary() string {
	if r.Empty() {
		return "nada a limpar"
	}
	var p []string
	if r.Images > 0 {
		p = append(p, fmt.Sprintf("%d imagem(ns) (até %s)", r.Images, FormatBytes(r.ImageBytes)))
	}
	if r.BuildCacheBytes > 0 {
		p = append(p, "cache de build "+FormatBytes(r.BuildCacheBytes))
	}
	if r.Containers > 0 {
		p = append(p, fmt.Sprintf("%d contêiner(es) parado(s)", r.Containers))
	}
	if r.Volumes > 0 {
		p = append(p, fmt.Sprintf("%d volume(s)", r.Volumes))
	}
	return "removido: " + strings.Join(p, ", ")
}

// FormatBytes writes a size the way the panel shows it (1.5 GB).
func FormatBytes(n int64) string {
	const k = 1024.0
	f := float64(n)
	switch {
	case f >= k*k*k:
		return fmt.Sprintf("%.1f GB", f/(k*k*k))
	case f >= k*k:
		return fmt.Sprintf("%.1f MB", f/(k*k))
	case f >= k:
		return fmt.Sprintf("%.0f kB", f/k)
	}
	return fmt.Sprintf("%d B", n)
}

// ReservedRepo is the image namespace of the panel's releases: nothing under it is ever pruned.
const ReservedRepo = "brpanel/"

// IsReleaseImage reports whether an image carries a brpanel/ tag (a release or rollback target).
func IsReleaseImage(i ImageSummary) bool {
	for _, t := range i.RepoTags {
		if strings.HasPrefix(t, ReservedRepo) {
			return true
		}
	}
	return false
}

// OwnedVolume reports whether a volume belongs to a panel app: labelled brpanel.* or created by
// the compose project of one (brp-<app>).
func OwnedVolume(v VolumeInfo) bool {
	if _, ok := v.Labels["brpanel.app"]; ok {
		return true
	}
	if _, ok := v.Labels["brpanel.managed"]; ok {
		return true
	}
	return strings.HasPrefix(v.Labels["com.docker.compose.project"], "brp-")
}

func isDangling(i ImageSummary) bool {
	for _, t := range i.RepoTags {
		if t != "" && t != "<none>:<none>" {
			return false
		}
	}
	return true
}

// Prune removes what the spec asks for and returns what it did. A conflict (409: something still
// uses the object) is not an error: that object is simply left alone. An error from the daemon
// itself ends the run with what was done so far.
func (c *Client) Prune(ctx context.Context, spec PruneSpec, log io.Writer) (PruneResult, error) {
	if log == nil {
		log = io.Discard
	}
	now := time.Now
	if spec.Now != nil {
		now = spec.Now
	}
	var cutoff time.Time
	if spec.UntilHours > 0 {
		cutoff = now().Add(-time.Duration(spec.UntilHours) * time.Hour)
	}
	var res PruneResult
	if spec.Containers { // first: it frees the images they held
		if err := c.pruneContainers(ctx, spec, cutoff, &res, log); err != nil {
			return res, err
		}
	}
	if spec.Images || spec.AllImages {
		if err := c.pruneImages(ctx, spec, cutoff, &res, log); err != nil {
			return res, err
		}
	}
	if spec.BuildCache {
		if err := c.pruneBuildCache(ctx, spec, &res, log); err != nil {
			return res, err
		}
	}
	if spec.Volumes {
		if err := c.pruneVolumes(ctx, spec, cutoff, &res, log); err != nil {
			return res, err
		}
	}
	return res, nil
}

func (c *Client) pruneImages(ctx context.Context, spec PruneSpec, cutoff time.Time, res *PruneResult, log io.Writer) error {
	var filters map[string][]string
	if !spec.AllImages {
		filters = map[string][]string{"dangling": {"true"}}
	}
	imgs, err := c.ListImages(ctx, filters)
	if err != nil {
		return err
	}
	// GET /images/json does not count containers (Containers is -1), and removing one tag of an
	// image that has several succeeds even while a container runs from it: the images in use are
	// taken from the containers themselves, stopped ones included.
	used, err := c.ImagesInUse(ctx)
	if err != nil {
		return err
	}
	sort.Slice(imgs, func(a, b int) bool { return imgs[a].ID < imgs[b].ID })
	for _, im := range imgs {
		switch {
		case IsReleaseImage(im):
			continue // rollback targets
		case !spec.AllImages && !isDangling(im):
			continue
		case spec.KeepImage != nil && spec.KeepImage(im):
			continue
		case used[im.ID] > 0:
			continue
		case !cutoff.IsZero() && time.Unix(im.Created, 0).After(cutoff):
			continue
		}
		var targets []string
		for _, t := range im.RepoTags {
			if t != "" && t != "<none>:<none>" {
				targets = append(targets, t)
			}
		}
		if len(targets) == 0 {
			targets = []string{im.ID}
		}
		gone := false
		for _, t := range targets {
			dels, err := c.RemoveImage(ctx, t, false)
			if err != nil {
				if IsConflict(err) || IsNotFound(err) {
					res.Notes = append(res.Notes, "imagem "+t+" em uso, mantida")
					continue
				}
				return err
			}
			for _, d := range dels {
				if d.Deleted != "" {
					gone = true
				}
			}
			fmt.Fprintf(log, "imagem removida: %s\n", t)
		}
		if gone {
			res.Images++
			res.ImageBytes += im.Size
		}
	}
	return nil
}

// ImagesInUse counts the containers (running or not) of each image ID. GET /images/json leaves
// ImageSummary.Containers at -1 ("not calculated"), so this is the way to know.
func (c *Client) ImagesInUse(ctx context.Context) (map[string]int, error) {
	list, err := c.ListContainers(ctx, ListOpts{All: true})
	if err != nil {
		return nil, err
	}
	out := map[string]int{}
	for _, ct := range list {
		if ct.ImageID != "" {
			out[ct.ImageID]++
		}
	}
	return out, nil
}

func (c *Client) pruneContainers(ctx context.Context, spec PruneSpec, cutoff time.Time, res *PruneResult, log io.Writer) error {
	list, err := c.ListContainers(ctx, ListOpts{All: true, Filters: map[string][]string{
		"label":  {"brpanel.managed=1"},
		"status": {"exited", "dead", "created"},
	}})
	if err != nil {
		return err
	}
	for _, ct := range list {
		if ct.State == "running" || ct.State == "restarting" || ct.State == "paused" {
			continue
		}
		if ct.Labels["brpanel.kind"] == "db" {
			continue // a stopped database is the owner's choice, never garbage
		}
		if spec.KeepContainer != nil && spec.KeepContainer(ct) {
			continue
		}
		if !cutoff.IsZero() {
			when := time.Unix(ct.Created, 0)
			if info, err := c.InspectContainer(ctx, ct.ID); err == nil {
				if f := info.State.Finished(); !f.IsZero() {
					when = f
				}
			}
			if when.After(cutoff) {
				continue
			}
		}
		if err := c.RemoveContainer(ctx, ct.ID, false, false); err != nil {
			if IsConflict(err) || IsNotFound(err) {
				continue
			}
			return err
		}
		res.Containers++
		fmt.Fprintf(log, "contêiner removido: %s\n", ct.Name())
	}
	return nil
}

func (c *Client) pruneBuildCache(ctx context.Context, spec PruneSpec, res *PruneResult, log io.Writer) error {
	q := url.Values{}
	if spec.UntilHours > 0 {
		q.Set("filters", filtersJSON(map[string][]string{"until": {strconv.Itoa(spec.UntilHours) + "h"}}))
	}
	keep := int64(spec.KeepStorageGB)
	if keep <= 0 {
		keep = 20
		if info, err := c.Info(ctx); err == nil && info.DockerRootDir != "" {
			keep = int64(KeepStorageGB(info.DockerRootDir))
		}
	}
	q.Set("keep-storage", strconv.FormatInt(keep<<30, 10))
	var out struct {
		CachesDeleted  []string `json:"CachesDeleted"`
		SpaceReclaimed int64    `json:"SpaceReclaimed"`
	}
	pctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	if err := c.do(pctx, request{method: http.MethodPost, path: "/build/prune", query: q}, &out); err != nil {
		return err
	}
	res.BuildCacheBytes += out.SpaceReclaimed
	if out.SpaceReclaimed > 0 {
		fmt.Fprintf(log, "cache de build: %s liberados\n", FormatBytes(out.SpaceReclaimed))
	}
	return nil
}

func (c *Client) pruneVolumes(ctx context.Context, spec PruneSpec, cutoff time.Time, res *PruneResult, log io.Writer) error {
	vols, err := c.ListVolumes(ctx, nil)
	if err != nil {
		return err
	}
	for _, v := range vols {
		switch {
		case OwnedVolume(v):
			continue
		case spec.KeepVolume != nil && spec.KeepVolume(v):
			continue
		case v.UsageData != nil && v.UsageData.RefCount > 0:
			continue
		}
		if !cutoff.IsZero() {
			if t, err := time.Parse(time.RFC3339, v.CreatedAt); err == nil && t.After(cutoff) {
				continue
			}
		}
		if err := c.RemoveVolume(ctx, v.Name, false); err != nil {
			if IsConflict(err) || IsNotFound(err) {
				continue // in use
			}
			return err
		}
		res.Volumes++
		fmt.Fprintf(log, "volume removido: %s\n", v.Name)
	}
	return nil
}

// DiskFree returns the free and total bytes of the filesystem that holds path (or its nearest
// existing parent); (0, 0) when it cannot be read.
func DiskFree(path string) (free, total uint64) {
	for path != "" && path != "/" {
		if _, err := os.Stat(path); err == nil {
			break
		}
		path = filepath.Dir(path)
	}
	if path == "" {
		path = "/"
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, 0
	}
	return uint64(st.Bavail) * uint64(st.Bsize), uint64(st.Blocks) * uint64(st.Bsize)
}
