package build

import "fmt"

var (
	Version   = "dev"
	Commit    = "unknown"
	BuildTime = "unknown"
)

func Info() string {
	return fmt.Sprintf("version=%s commit=%s build_time=%s", Version, Commit, BuildTime)
}
