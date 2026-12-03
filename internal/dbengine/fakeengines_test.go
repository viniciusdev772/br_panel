package dbengine

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/viniciusdev772/br_panel/internal/docker/dockertest"
)

// remoteDockerImages are the images the fake daemon of a "remote server" already has.
var remoteDockerImages = map[string]dockertest.ImageSpec{
	"postgres:17":            {User: "999:999", ExposedPorts: []string{"5432/tcp"}, Healthcheck: []string{"CMD-SHELL", "true"}, Cmd: []string{"postgres"}},
	"redis:7-alpine":         {User: "999:999", ExposedPorts: []string{"6379/tcp"}, Healthcheck: []string{"CMD-SHELL", "true"}, Cmd: []string{"redis-server"}},
	"valkey/valkey:8-alpine": {User: "999:999", ExposedPorts: []string{"6379/tcp"}, Healthcheck: []string{"CMD-SHELL", "true"}, Cmd: []string{"valkey-server"}},
	"postgres:18":            {User: "999:999", ExposedPorts: []string{"5432/tcp"}, Healthcheck: []string{"CMD-SHELL", "true"}, Cmd: []string{"postgres"}},
	"mariadb:11.8":           {User: "999:999", ExposedPorts: []string{"3306/tcp"}, Healthcheck: []string{"CMD", "true"}, Cmd: []string{"mariadbd"}},
	"mongo:8":                {User: "999:999", ExposedPorts: []string{"27017/tcp"}, Healthcheck: []string{"CMD-SHELL", "true"}, Cmd: []string{"mongod"}},
}

// fakeRedisCLI is a redis-cli that "dumps" the content of <dir>/rdb.content (or RDBDATA) with
// --rdb, so a test can tell which server a dump came from.
func fakeRedisCLI(dir string) string {
	return fmt.Sprintf("#!/bin/sh\nwhile [ $# -gt 0 ]; do if [ \"$1\" = \"--rdb\" ]; then shift; if [ -f '%[1]s/rdb.content' ]; then cat '%[1]s/rdb.content' > \"$1\"; else printf 'RDBDATA' > \"$1\"; fi; exit 0; fi; shift; done\ncat > /dev/null\necho OK\n", dir)
}

// fakeMongoPrograms are the programs of the mongodb-org package: mongosh answers a collection
// listing, mongodump writes <dir>/mongo.content (or MONGODATA), mongorestore copies its archive to
// restored.archive in the database's folder.
func fakeMongoPrograms(dir string) map[string]string {
	return map[string]string{
		"mongod": "#!/bin/sh\nexit 0\n",
		"mongosh": "#!/bin/sh\nwhile [ $# -gt 0 ]; do if [ \"$1\" = \"--file\" ]; then shift; f=$1; fi; shift; done\n" +
			"if grep -q getCollectionNames \"$f\" 2>/dev/null; then echo '[\"clientes\",\"pedidos\"]'; fi\nexit 0\n",
		"mongodump":    fmt.Sprintf("#!/bin/sh\nwhile [ $# -gt 0 ]; do case \"$1\" in --archive=*) a=${1#--archive=};; esac; shift; done\nif [ -f '%[1]s/mongo.content' ]; then cat '%[1]s/mongo.content' > \"$a\"; else printf MONGODATA > \"$a\"; fi\n", dir),
		"mongorestore": "#!/bin/sh\nwhile [ $# -gt 0 ]; do case \"$1\" in --archive=*) a=${1#--archive=};; esac; shift; done\ncp \"$a\" restored.archive\n",
	}
}

// writeFakeBin writes executable scripts into dir.
func writeFakeBin(dir string, progs map[string]string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for name, body := range progs {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			return err
		}
	}
	return nil
}
