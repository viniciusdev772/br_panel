package node

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/viniciusdev772/br_panel/internal/volume"
)

// Storage of an app on a server (docs/adr/0010): the folders kept for it ("volumes"), the files
// mounted into it and the mount points inside its checkout. The panel decides what exists; the
// server does the file work, as root, on paths the agent's policy has already confined to
// <data>/volumes/<app>/<name>, <data>/files/<app>/<id> and the app's own checkout.
//
// Backups and moves travel as a tar.gz stream through the tunnel: the panel never needs the
// folder's files, only to connect the two ends (and to keep the archive of a backup).
const (
	// PathVolumeArchive streams a volume folder as tar.gz. The answer is the archive itself; its
	// SHA-256 (of the bytes sent) or the error comes after it, in the trailers below.
	PathVolumeArchive = "/v1/volume/archive"
	// PathVolumeExtract takes a tar.gz stream as the body and unpacks it into <dir>.restore, a
	// staging folder next to the volume (the query says where and who owns it). The answer is the
	// SHA-256 of what was received: the panel compares it with the sender's before PathVolumeSwap.
	PathVolumeExtract = "/v1/volume/extract"
	// PathVolumeSwap puts the staging folder in place of the volume.
	PathVolumeSwap = "/v1/volume/swap"
	// PathVolumePrepare creates the folder of a volume with the app's owner.
	PathVolumePrepare = "/v1/volume/prepare"
	// PathMountFile writes the file of a "file" mount.
	PathMountFile = "/v1/mount/file"
	// PathMountPoint creates the destination of a mount (systemd refuses a missing BindPaths=).
	PathMountPoint = "/v1/mount/point"
	// PathBindCheck says whether the source of a "bind" mount is a folder on the server.
	PathBindCheck = "/v1/mount/bind"
)

// The trailers of PathVolumeArchive, set once the stream ended.
const (
	VolumeSumTrailer = "X-Volume-Sum"
	VolumeErrTrailer = "X-Volume-Error"
)

// RestoreSuffix names the staging folder PathVolumeExtract fills, next to the volume.
const RestoreSuffix = ".restore"

// Owner says who gets what the server creates. User is an account name (systemd apps); IDs, with
// UID and GID, is a numeric owner (the user of a container image, which has no name on the host).
type Owner struct {
	User string `json:"user,omitempty"`
	IDs  bool   `json:"ids,omitempty"`
	UID  int    `json:"uid,omitempty"`
	GID  int    `json:"gid,omitempty"`
}

// VolumePrep is the body of PathVolumePrepare.
type VolumePrep struct {
	Path  string `json:"path"`
	Owner Owner  `json:"owner"`
}

// MountFileReq is the body of PathMountFile.
type MountFileReq struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	Owner   Owner  `json:"owner"`
}

// MountPointReq is the body of PathMountPoint.
type MountPointReq struct {
	Path string `json:"path"`
	File bool   `json:"file,omitempty"`
}

// BindCheckReq is the body of PathBindCheck; Docker applies the stricter rules of container binds.
type BindCheckReq struct {
	Source string `json:"source"`
	Docker bool   `json:"docker,omitempty"`
}

// VolumeArchiveReq is the body of PathVolumeArchive. Numeric keeps the uid/gid of every entry
// (Docker apps); without it the archive is owner-neutral and the restore gives the files to the
// app's account on the receiving server.
type VolumeArchiveReq struct {
	Dir     string `json:"dir"`
	Numeric bool   `json:"numeric,omitempty"`
}

// VolumeExtractReq is the (query) description of PathVolumeExtract. Dir is the volume itself; the
// archive lands in Dir+RestoreSuffix. Numeric restores the owners the archive recorded and gives
// root-owned entries to Owner's ids; otherwise everything goes to Owner.User.
type VolumeExtractReq struct {
	Dir     string
	Numeric bool
	Owner   Owner
}

// ExtractReply is the answer of PathVolumeExtract.
type ExtractReply struct {
	SHA256 string `json:"sha256,omitempty"`
	Err    string `json:"err,omitempty"`
}

// Storage is implemented by the nodes that keep storage for apps (Local and Remote). It is
// separate from Node so that fakes of Node keep compiling.
type Storage interface {
	PrepareVolume(path string, o Owner) error
	PrepareFile(path, content string, o Owner) error
	PrepareMountPoint(path string, file bool) error
	// CheckBind reports an error unless source is a folder of the server.
	CheckBind(source string, docker bool) error
	// VolumeArchive writes the volume as tar.gz to w and returns the SHA-256 of the bytes written.
	VolumeArchive(ctx context.Context, req VolumeArchiveReq, w io.Writer) (string, error)
	// VolumeExtract unpacks a tar.gz from r into the staging folder and returns the SHA-256 of
	// the bytes read. Nothing replaces the volume until VolumeSwap.
	VolumeExtract(ctx context.Context, req VolumeExtractReq, r io.Reader) (string, error)
	// VolumeSwap replaces the volume folder with its staging folder.
	VolumeSwap(dir string) error
}

// ---- Local ----

// ownerIDs resolves an Owner to numeric ids; ok is false for "nobody in particular".
func ownerIDs(o Owner) (uid, gid int, ok bool, err error) {
	if o.IDs {
		if o.UID < 0 || o.GID < 0 {
			return 0, 0, false, errors.New("uid/gid inválido")
		}
		return o.UID, o.GID, true, nil
	}
	if o.User == "" {
		return 0, 0, false, nil
	}
	u, err := user.Lookup(o.User)
	if err != nil {
		return 0, 0, false, fmt.Errorf("usuário %q: %w", o.User, err)
	}
	uid, _ = strconv.Atoi(u.Uid)
	gid, _ = strconv.Atoi(u.Gid)
	return uid, gid, true, nil
}

// PrepareVolume implements Storage with the modes the panel's own server uses: the folder 0750 and
// owned by the app, its parent traversable but not listable (the app reaches the folder by its
// real path, $VOLUME_<NAME>).
func (Local) PrepareVolume(path string, o Owner) error {
	if err := os.MkdirAll(path, 0o750); err != nil {
		return err
	}
	if err := os.Chmod(filepath.Dir(path), 0o711); err != nil {
		return err
	}
	uid, gid, ok, err := ownerIDs(o)
	if err != nil || !ok {
		return err
	}
	if o.IDs {
		if uid == 0 && gid == 0 {
			return nil // root owns it already
		}
		return volume.ChownTreeIDs(path, uid, gid) // a container's folder keeps its files too
	}
	return os.Chown(path, uid, gid)
}

// PrepareFile implements Storage: 0600, readable by the app that owns it.
func (Local) PrepareFile(path, content string, o Owner) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		return err
	}
	uid, gid, ok, err := ownerIDs(o)
	if err != nil || !ok {
		return err
	}
	if o.IDs && uid == 0 && gid == 0 {
		return nil
	}
	return os.Chown(path, uid, gid)
}

// PrepareMountPoint implements Storage.
func (Local) PrepareMountPoint(path string, file bool) error { return MakeMountPoint(path, file) }

// MakeMountPoint creates the destination of a mount before its unit starts: systemd refuses to
// start when a BindPaths= destination is missing, and git does not create it either.
func MakeMountPoint(path string, file bool) error {
	fi, err := os.Stat(path)
	if err == nil {
		if file && fi.IsDir() {
			return fmt.Errorf("%q é uma pasta; escolha um nome de arquivo", path)
		}
		if !file && !fi.IsDir() {
			return fmt.Errorf("%q já existe e não é uma pasta", path)
		}
		return nil
	}
	if !os.IsNotExist(err) {
		return err
	}
	if file {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		return os.WriteFile(path, nil, 0o600)
	}
	return os.MkdirAll(path, 0o755)
}

// NoSymlinks refuses target when any component below base (target included) is a symbolic link:
// the checkout belongs to the repository, and a committed link would make root create a mount
// point somewhere else.
func NoSymlinks(base, target string) error {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return err
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("%q está fora de %q", target, base)
	}
	p := base
	for _, seg := range strings.Split(filepath.ToSlash(rel), "/") {
		p = filepath.Join(p, seg)
		fi, err := os.Lstat(p)
		if os.IsNotExist(err) {
			return nil // nothing below exists yet, so nothing can redirect
		}
		if err != nil {
			return err
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%q é um atalho no repositório; o caminho não pode passar por ele", seg)
		}
	}
	return nil
}

// CheckBind implements Storage.
func (Local) CheckBind(source string, _ bool) error {
	fi, err := os.Stat(source)
	if err != nil {
		return fmt.Errorf("a pasta %q não existe", source)
	}
	if !fi.IsDir() {
		return fmt.Errorf("%q não é uma pasta", source)
	}
	return nil
}

// ctxWriter stops a long copy when its context ends.
type ctxWriter struct {
	ctx context.Context
	w   io.Writer
}

func (c ctxWriter) Write(b []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.w.Write(b)
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(b []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(b)
}

// VolumeArchive implements Storage.
func (Local) VolumeArchive(ctx context.Context, req VolumeArchiveReq, w io.Writer) (string, error) {
	fi, err := os.Lstat(req.Dir)
	if err != nil {
		return "", errors.New("a pasta ainda não existe; faça um deploy antes")
	}
	if !fi.IsDir() {
		return "", errors.New("o volume não é uma pasta")
	}
	h := sha256.New()
	out := io.MultiWriter(ctxWriter{ctx, w}, h)
	archive := volume.Archive
	if req.Numeric {
		archive = volume.ArchiveNumeric
	}
	if err := archive(req.Dir, out); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// VolumeExtract implements Storage.
func (Local) VolumeExtract(ctx context.Context, req VolumeExtractReq, r io.Reader) (sum string, err error) {
	tmp := req.Dir + RestoreSuffix
	if err := os.RemoveAll(tmp); err != nil {
		return "", err
	}
	// The parent is root's and traversable, like PrepareVolume leaves it.
	if err := os.MkdirAll(filepath.Dir(req.Dir), 0o711); err != nil {
		return "", err
	}
	if err := os.Chmod(filepath.Dir(req.Dir), 0o711); err != nil {
		return "", err
	}
	if err := os.Mkdir(tmp, 0o750); err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(tmp)
		}
	}()
	h := sha256.New()
	tee := io.TeeReader(ctxReader{ctx, r}, h)
	if req.Numeric {
		err = volume.ExtractNumeric(tee, tmp)
	} else {
		err = volume.Extract(tee, tmp)
	}
	if err != nil {
		return "", err
	}
	// The checksum covers every byte the sender wrote, padding after the archive included.
	if _, err = io.Copy(io.Discard, tee); err != nil {
		return "", err
	}
	uid, gid, ok, oerr := ownerIDs(req.Owner)
	if oerr != nil {
		return "", oerr
	}
	switch {
	case req.Numeric && ok:
		// What the archive left to root (a backup made before ids were kept) goes to the image user.
		err = volume.ChownRootOwnedIDs(tmp, uid, gid)
	case !req.Numeric && ok:
		err = volume.ChownTreeIDs(tmp, uid, gid)
	}
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// VolumeSwap implements Storage. The old folder is kept until the new one is in place, and put
// back if the rename fails.
func (Local) VolumeSwap(dir string) error {
	tmp := dir + RestoreSuffix
	if fi, err := os.Lstat(tmp); err != nil || !fi.IsDir() {
		return errors.New("não há cópia para colocar no lugar da pasta")
	}
	old := dir + ".old"
	if err := os.RemoveAll(old); err != nil {
		return err
	}
	if err := os.Rename(dir, old); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.Rename(tmp, dir); err != nil {
		_ = os.Rename(old, dir)
		return err
	}
	if err := os.Chmod(filepath.Dir(dir), 0o711); err != nil {
		return err
	}
	return os.RemoveAll(old)
}
