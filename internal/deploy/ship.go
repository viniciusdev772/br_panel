package deploy

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/node"
)

// ShipImage streams a ready release image (brpanel/<app>:rN) from server fromNode to server
// toNode ("" or node.LocalName = this panel server) without rebuilding and without an
// intermediate file on disk (docs/adr/0011).
//
// It verifies that source and destination share the same CPU architecture (returning a clear
// error when they differ so callers can fall back to building), skips the transfer when toNode
// already has the same image ID, streams export -> import through the panel, checks that the
// imported image ID matches the source, and logs the transferred size and elapsed time.
func (d *Deployer) ShipImage(ctx context.Context, log io.Writer, fromNode, toNode, ref string) error {
	if fromNode == node.LocalName {
		fromNode = ""
	}
	if toNode == node.LocalName {
		toNode = ""
	}
	if fromNode == toNode {
		return nil
	}
	if log == nil {
		log = io.Discard
	}
	if !strings.HasPrefix(ref, docker.ReservedRepo) {
		return fmt.Errorf("apenas imagens de versão do painel (brpanel/...) podem ser enviadas: %q", ref)
	}

	srcDK, err := d.clientAt(ctx, fromNode)
	if err != nil {
		return fmt.Errorf("Docker de origem (%s): %w", serverLabel(fromNode), err)
	}
	dstDK, err := d.clientAt(ctx, toNode)
	if err != nil {
		return fmt.Errorf("Docker de destino (%s): %w", serverLabel(toNode), err)
	}

	srcID, srcArch, err := srcDK.ImageMeta(ctx, ref)
	if err != nil {
		return fmt.Errorf("ler imagem %s em %s: %w", ref, serverLabel(fromNode), err)
	}
	if srcID == "" {
		return fmt.Errorf("imagem %s em %s não informou ID", ref, serverLabel(fromNode))
	}

	dstVer, err := dstDK.Version(ctx)
	if err != nil {
		return fmt.Errorf("consultar arquitetura do Docker em %s: %w", serverLabel(toNode), err)
	}
	if srcArch != "" && dstVer.Arch != "" && normalizeArch(srcArch) != normalizeArch(dstVer.Arch) {
		return fmt.Errorf("arquitetura incompatível: a imagem %s em %s é %s, mas %s é %s",
			ref, serverLabel(fromNode), srcArch, serverLabel(toNode), dstVer.Arch)
	}

	// Skip transfer if destination already has the exact same image ID under ref.
	if dstID, _, err := dstDK.ImageMeta(ctx, ref); err == nil && dstID == srcID {
		fmt.Fprintf(log, "imagem %s já existe em %s (mesmo ID); envio dispensado\n", ref, serverLabel(toNode))
		return nil
	}
	// If destination already has the image by ID (under another tag), just tag it without shipping.
	if ok, err := dstDK.ImageExists(ctx, srcID); err == nil && ok {
		if repo, tag, ok := strings.Cut(ref, ":"); ok && repo != "" && tag != "" {
			if err := dstDK.TagImage(ctx, srcID, repo, tag); err == nil {
				fmt.Fprintf(log, "imagem já existe em %s (mesmo ID); etiquetada como %s sem reenviar\n", serverLabel(toNode), ref)
				return nil
			}
		}
	}

	// Open the streaming export on the source server.
	srcStream, err := d.exportImageStream(ctx, fromNode, srcDK, ref)
	if err != nil {
		return fmt.Errorf("exportar imagem %s de %s: %w", ref, serverLabel(fromNode), err)
	}
	defer srcStream.Close()

	cr := &countingReader{r: srcStream}
	start := time.Now()
	fmt.Fprintf(log, "enviando imagem pronta %s de %s para %s…\n", ref, serverLabel(fromNode), serverLabel(toNode))

	if err := d.importImageStream(ctx, toNode, dstDK, ref, cr); err != nil {
		return fmt.Errorf("importar imagem %s em %s: %w", ref, serverLabel(toNode), err)
	}

	gotID, _, err := dstDK.ImageMeta(ctx, ref)
	if err != nil {
		return fmt.Errorf("conferir imagem %s em %s após envio: %w", ref, serverLabel(toNode), err)
	}
	if gotID != srcID {
		return fmt.Errorf("ID da imagem %s em %s não confere após o envio (origem %s, destino %s)",
			ref, serverLabel(toNode), srcID, gotID)
	}

	elapsed := time.Since(start).Round(10 * time.Millisecond)
	fmt.Fprintf(log, "imagem %s enviada para %s (%s em %s)\n", ref, serverLabel(toNode), formatShipBytes(cr.n), elapsed)
	return nil
}

func (d *Deployer) exportImageStream(ctx context.Context, fromNode string, srcDK *docker.Client, ref string) (io.ReadCloser, error) {
	if fromNode == "" {
		return srcDK.ExportImage(ctx, ref)
	}
	srv := d.nodeByName(fromNode)
	di, ok := srv.(node.DockerImages)
	if !ok {
		return nil, fmt.Errorf("o agente do servidor %s não suporta envio de imagem pronta: atualize-o", fromNode)
	}
	return di.DockerImageExport(ctx, ref)
}

func (d *Deployer) importImageStream(ctx context.Context, toNode string, dstDK *docker.Client, ref string, r io.Reader) error {
	if toNode == "" {
		return dstDK.ImportImage(ctx, r)
	}
	srv := d.nodeByName(toNode)
	di, ok := srv.(node.DockerImages)
	if !ok {
		return fmt.Errorf("o agente do servidor %s não suporta recebimento de imagem pronta: atualize-o", toNode)
	}
	return di.DockerImageImport(ctx, ref, r)
}

func (d *Deployer) nodeByName(name string) node.Node {
	if name == "" {
		return d.Server
	}
	if d.Servers != nil {
		if n := d.Servers(name); n != nil {
			return n
		}
	}
	return offline(name)
}

func normalizeArch(a string) string {
	switch strings.ToLower(strings.TrimSpace(a)) {
	case "x86_64", "amd64":
		return "amd64"
	case "aarch64", "arm64":
		return "arm64"
	default:
		return strings.ToLower(strings.TrimSpace(a))
	}
}

type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

func formatShipBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit && exp < 4; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}
