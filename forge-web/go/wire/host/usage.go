package host

import (
	"errors"
	"fmt"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire"
)

// AppUsage is what one app uses in one environment on a host, summed over its containers.
type AppUsage struct {
	App         string      `json:"app" wire:"required"`
	Environment Environment `json:"environment" wire:"required"`
	Containers  int64       `json:"containers"`
	Running     int64       `json:"running"`
	CPUPercent  float64     `json:"cpu_percent"` // of one core
	MemoryMB    float64     `json:"memory_mb"`
	NetRxMB     float64     `json:"net_rx_mb"` // since its containers started
	NetTxMB     float64     `json:"net_tx_mb"`
	DiskMB      float64     `json:"disk_mb"`
}

// UnmarshalJSON reads the usage with Python's defaults for what is not sent.
func (u *AppUsage) UnmarshalJSON(data []byte) error {
	return wire.Decode(data, u, AppUsage{}, wire.IgnoreExtra)
}

// MarshalJSON writes every field.
func (u AppUsage) MarshalJSON() ([]byte, error) { return wire.Encode(u) }

// Validate checks the usage as the Python model does.
func (u *AppUsage) Validate() error {
	return errors.Join(
		wire.Match("app", u.App, slug),
		wire.OneOf("environment", u.Environment, Environments),
		wire.AtLeast("containers", u.Containers, 0),
		wire.AtLeast("running", u.Running, 0),
		wire.AtLeast("cpu_percent", u.CPUPercent, 0),
		wire.AtLeast("memory_mb", u.MemoryMB, 0),
		wire.AtLeast("net_rx_mb", u.NetRxMB, 0),
		wire.AtLeast("net_tx_mb", u.NetTxMB, 0),
		wire.AtLeast("disk_mb", u.DiskMB, 0),
	)
}

// HostUsage is a host's report of what its apps use (POST /api/host/metrics).
type HostUsage struct {
	Apps       []AppUsage `json:"apps"`
	DiskFreeGB float64    `json:"disk_free_gb"`
}

// UnmarshalJSON reads the report with Python's defaults for what is not sent.
func (u *HostUsage) UnmarshalJSON(data []byte) error {
	return wire.Decode(data, u, HostUsage{}, wire.IgnoreExtra)
}

// MarshalJSON writes every field.
func (u HostUsage) MarshalJSON() ([]byte, error) { return wire.Encode(u) }

// Validate checks the report as the Python model does.
func (u *HostUsage) Validate() error {
	errs := []error{
		wire.Items("apps", len(u.Apps), 0, 1000),
		wire.AtLeast("disk_free_gb", u.DiskFreeGB, 0),
	}
	for i := range u.Apps {
		errs = append(errs, wire.Field(fmt.Sprintf("apps[%d]", i), u.Apps[i].Validate()))
	}
	return errors.Join(errs...)
}
