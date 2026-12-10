//go:build !windows

package winworker

import (
	"context"
	"errors"
)

// ServiceName is the worker's Windows service.
const ServiceName = "ForgeWinWorker"

// errNoService says that services are Windows' own.
var errNoService = errors.New("a service exists on Windows only")

// IsService reports whether the program was started as a Windows service: never here.
func IsService() (bool, error) { return false, nil }

// RunService runs the worker as a Windows service: not here.
func RunService(func(ctx context.Context) error) error { return errNoService }

// InstallService registers the worker as a Windows service: not here.
func InstallService([]string, string, string, string) error { return errNoService }

// UninstallService removes the worker's Windows service: not here.
func UninstallService() error { return errNoService }
