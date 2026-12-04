package detect

import (
	"errors"
	"os"
	"strings"
	"syscall"
)

// openRegular opens dir/name for reading only when it is a regular file that lives inside dir.
// The checkout is hostile and the reader is root, so:
//   - a symbolic link is never followed out of dir (os.Root), which keeps "package.json ->
//     /dev/watchdog" or "-> /etc/shadow" from being opened at all;
//   - the name itself must be a regular file (no link, FIFO, socket or device): a FIFO left in the
//     source folder by a build would block the open forever, and a link is refused like the
//     Dockerfile generator already does (AutoReadFiles);
//   - the open is non-blocking and the opened file is checked again, so a swap between the two
//     checks cannot hang the panel either.
func openRegular(dir, name string) (*os.File, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	fi, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, errors.New("não é um arquivo comum: " + name)
	}
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	if fi, err = f.Stat(); err != nil || !fi.Mode().IsRegular() {
		_ = f.Close()
		return nil, errors.New("não é um arquivo comum: " + name)
	}
	return f, nil
}

// clipText keeps a value read from the repository short and on one line before it is shown to a
// person or stored: at most n bytes, no control characters.
func clipText(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
	if len(s) > n {
		s = strings.ToValidUTF8(s[:n], "") + "…"
	}
	return s
}
