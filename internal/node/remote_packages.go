package node

import (
	"context"
	"fmt"
	"io"
	"strings"
)

// InstallPackages implements Node. The output comes back when apt finishes.
func (r *Remote) InstallPackages(ctx context.Context, log io.Writer, names []string) error {
	fmt.Fprintf(log, "$ apt-get install %s   (servidor %s)\n", strings.Join(names, " "), r.name)
	var rep Reply
	if err := r.call(ctx, PathPackages, PackagesReq{Names: names}, &rep); err != nil {
		return err
	}
	_, _ = io.WriteString(log, rep.Out)
	return replyErr(rep)
}
