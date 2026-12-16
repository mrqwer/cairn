package disk

import (
	"context"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/config"
	"github.com/mrqwer/cairn/v3/internal/doctor"
)

func TestContainersCheckNamesSettingWhenOff(t *testing.T) {
	r := ContainersCheck(config.Containers{}, lookOnly("podman")).Run(context.Background())
	if r.Status != doctor.OK || !strings.Contains(r.Evidence, "podman") || !strings.Contains(r.Fix, "host.disk.containers.manage = true") {
		t.Fatalf("off: %+v", r)
	}
	if r := ContainersCheck(config.Containers{}, lookOnly()).Run(context.Background()); r.Status != doctor.Skip {
		t.Fatalf("no tool: %+v", r)
	}
	if r := ContainersCheck(config.Containers{Manage: true}, lookOnly("docker")).Run(context.Background()); r.Status != doctor.OK || r.Fix != "" {
		t.Fatalf("on: %+v", r)
	}
}
