package disk

import (
	"context"

	"github.com/mrqwer/cairn/internal/config"
	"github.com/mrqwer/cairn/internal/doctor"
)

// IDContainers is the doctor id of the container cleanup row.
const IDContainers = "disk.containers"

type containersCheck struct {
	cfg      config.Containers
	lookPath func(string) (string, error)
}

// ContainersCheck reports, as information, that container cleanup is off
// while docker or podman is installed, and names the setting to enable.
func ContainersCheck(cfg config.Containers, lookPath func(string) (string, error)) doctor.Check {
	return containersCheck{cfg, lookPath}
}

func (c containersCheck) ID() string    { return IDContainers }
func (c containersCheck) Title() string { return "Container cleanup" }

func (c containersCheck) Run(context.Context) doctor.Result {
	r := doctor.Result{ID: IDContainers, Title: c.Title()}
	tool := ""
	for _, n := range []string{"docker", "podman"} {
		if _, err := c.lookPath(n); err == nil {
			tool = n
			break
		}
	}
	switch {
	case tool == "":
		r.Status, r.Evidence = doctor.Skip, "docker or podman not installed"
	case c.cfg.Manage:
		r.Status, r.Evidence = doctor.OK, tool+" build cache and dangling images are pruned weekly"
	default:
		r.Status, r.Evidence = doctor.OK, "info: "+tool+" is installed; container cleanup is off (opt-in)"
		r.Fix = "set host.disk.containers.manage = true to prune build cache and dangling images weekly"
	}
	return r
}
