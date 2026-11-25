package app

import (
	"os"
	"path/filepath"

	"github.com/egoist/mygo"
)

// diagramPagePath locates the packaged page. Under go run and go test
// PathResources is the project's resources directory; in an app it is
// Contents/Resources.
func diagramPagePath() string {
	dir, err := mygo.App.Path(mygo.PathResources)
	if err != nil || dir == "" {
		return ""
	}
	path := filepath.Join(dir, "pele", "index.html")
	if _, err := os.Stat(path); err != nil {
		return ""
	}
	return path
}
