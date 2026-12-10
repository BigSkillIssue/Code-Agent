//go:build windows

package winworker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

// ServiceName is the worker's Windows service.
const ServiceName = "ForgeWinWorker"

// defaultStopWait is how long a stop waits for the worker; the service control manager waits about 20 s.
const defaultStopWait = 15 * time.Second

// Service is the worker as a Windows service: a thin bridge from the service control manager to Run.
type Service struct {
	Run      func(ctx context.Context) error // the worker, until ctx ends
	StopWait time.Duration                   // how long Stop and Shutdown wait for Run (15 s when 0)
}

// Execute runs the worker for the service control manager: StartPending, Running (accepting Stop and
// Shutdown), and on Stop or Shutdown StopPending, the worker's context ended, then Stopped. It returns
// (false, 1) when the worker ended by itself with an error, else (false, 0).
func (s *Service) Execute(_ []string, requests <-chan svc.ChangeRequest, changes chan<- svc.Status) (bool, uint32) {
	changes <- svc.Status{State: svc.StartPending}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()
	running := svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	changes <- running
	for {
		select {
		case err := <-done:
			changes <- svc.Status{State: svc.StopPending}
			changes <- svc.Status{State: svc.Stopped}
			if err != nil {
				return false, 1
			}
			return false, 0
		case request := <-requests:
			switch request.Cmd {
			case svc.Interrogate:
				changes <- running
			case svc.Stop, svc.Shutdown:
				s.stop(cancel, done, changes)
				return false, 0
			}
		}
	}
}

// stop ends the worker's context and waits for it, at most StopWait.
func (s *Service) stop(cancel context.CancelFunc, done <-chan error, changes chan<- svc.Status) {
	wait := s.StopWait
	if wait <= 0 {
		wait = defaultStopWait
	}
	changes <- svc.Status{State: svc.StopPending, WaitHint: uint32(wait / time.Millisecond)}
	cancel()
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
	}
	changes <- svc.Status{State: svc.Stopped}
}

// IsService reports whether the program was started by the service control manager.
func IsService() (bool, error) {
	return svc.IsWindowsService()
}

// RunService runs the worker as the service ServiceName until the service control manager stops it.
func RunService(run func(ctx context.Context) error) error {
	return svc.Run(ServiceName, &Service{Run: run})
}

// InstallService registers the worker as the automatic service ServiceName that runs this program with
// args, and gives it the work folder work (made with WorkFolderSDDL; an existing one must belong to the
// account or the Administrators). account "" is the virtual account NT SERVICE\ForgeWinWorker (never
// LocalSystem: a direct build would run the products' code as SYSTEM); it needs read access to the token file.
func InstallService(args []string, work, account, password string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if account == "" {
		account, password = `NT SERVICE\`+ServiceName, ""
	}
	manager, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer manager.Disconnect()
	if existing, err := manager.OpenService(ServiceName); err == nil {
		existing.Close()
		return fmt.Errorf("the service %s exists already: run service uninstall first", ServiceName)
	}
	service, err := manager.CreateService(ServiceName, exe, mgr.Config{StartType: mgr.StartAutomatic,
		DisplayName: "Forge Web Windows worker", ServiceStartName: account, Password: password,
		Description: "Takes direct build or signing jobs from a Forge Web server."}, args...)
	if err != nil {
		return err
	}
	defer service.Close()
	// a virtual account's SID exists once its service does, so the folder comes after the service
	if err := prepareWork(work, account); err != nil {
		_ = service.Delete()
		return err
	}
	restart := []mgr.RecoveryAction{{Type: mgr.ServiceRestart, Delay: time.Minute}}
	if err := service.SetRecoveryActions(restart, uint32((24 * time.Hour).Seconds())); err != nil {
		return fmt.Errorf("the service is installed, but it will not restart after a failure: %w", err)
	}
	return nil
}

// prepareWork makes the work folder the account's and the Administrators' only; an existing folder of
// another owner is refused (WorkOwnerProblem).
func prepareWork(work, account string) error {
	sid, _, _, err := windows.LookupSID("", account)
	if err != nil {
		return fmt.Errorf("the account %s cannot be found: %w", account, err)
	}
	if info, err := os.Lstat(work); err == nil {
		if !info.IsDir() || info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			return fmt.Errorf("the work folder %s is no plain folder: pass --work with a folder of its own", work)
		}
		found, err := windows.GetNamedSecurityInfo(work, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
		if err != nil {
			return err
		}
		owner, _, err := found.Owner()
		if err != nil {
			return err
		}
		if problem := WorkOwnerProblem(work, owner.String(), sid.String()); problem != "" {
			return errors.New(problem)
		}
	}
	if err := os.MkdirAll(work, 0o700); err != nil {
		return err
	}
	return applySDDL(work, WorkFolderSDDL(sid.String()))
}

// applySDDL sets the owner and the protected access list of sddl on the folder.
func applySDDL(folder, sddl string) error {
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(folder, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, owner, nil, dacl, nil)
}

// UninstallService stops the service ServiceName, if it runs, and removes it.
func UninstallService() error {
	manager, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer manager.Disconnect()
	service, err := manager.OpenService(ServiceName)
	if err != nil {
		return fmt.Errorf("the service %s is not installed: %w", ServiceName, err)
	}
	defer service.Close()
	_, _ = service.Control(svc.Stop) // a service that does not run cannot be stopped; it goes all the same
	return service.Delete()
}
