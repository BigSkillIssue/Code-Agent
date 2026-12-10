package winworker_test

// UW08 review round 1, the fixes the orchestrator decided: the sandbox's result is read only after the sandbox
// is stopped (1), a device session refuses a control folder that became a link (2), UnzipApp limits its
// entries as Unpack does (3), Counted counts only plain TRX files (4), the service's work folder gets an ACL
// of its own and a foreign owner is refused (6), and more Windows device names are reserved (7, through
// SafeParts; badPart itself in review_internal_test.go).

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/winworker"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/devicewire"
)

// TestTheResultIsReadAfterTheStop: the sandbox could swap .out or .exit for a link until it is stopped, so
// both are read after the stop commands ran. The stand-in leaves "before the stop" and exit 0 and stays up;
// the stop command rewrites them to "after the stop" and 5.
func TestTheResultIsReadAfterTheStop(t *testing.T) {
	m := newMachine(t)
	sandbox := m.runner(30 * time.Second)
	job, err := sandbox.Prepare(context.Background(), strings.Repeat("7", 32))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("SANDBOX_MODE", "linger")
	t.Setenv("SANDBOX_AFTER_STOP", job)
	code, output, err := sandbox.Run(context.Background(), []string{"dotnet", "test"}, job)
	if err != nil || code != 5 || output != "after the stop" {
		t.Errorf("Run = %d, %q, %v; want 5, \"after the stop\": .exit and .out are read before the sandbox is stopped",
			code, output, err)
	}
	if exists(m.pid) {
		t.Errorf("the sandbox was not stopped")
	}
}

func linkedControl(t *testing.T, link func(target, at string)) {
	t.Helper()
	outside := t.TempDir()
	sandbox := winworker.NewSandboxRunner(t.TempDir())
	device := winworker.NewWindowsDevice(sandbox, deviceOffer)
	device.AnswerTimeout, device.Poll = 300*time.Millisecond, 10*time.Millisecond
	if err := os.MkdirAll(device.Folder(), 0o755); err != nil {
		t.Fatal(err)
	}
	link(outside, device.Control())
	_, err := device.Act(context.Background(), devicewire.DeviceAction{Seq: 7, Kind: devicewire.Screenshot})
	var found *winworker.DeviceProblem
	if !errors.As(err, &found) {
		t.Errorf("Act through a linked control folder = %v (%T), want a *DeviceProblem", err, err)
	}
	if left, _ := os.ReadDir(outside); len(left) != 0 {
		t.Errorf("Act wrote %d entries outside the session's folder (%s)", len(left), left[0].Name())
	}
	device.Close()
	left, err := os.ReadDir(outside)
	if err != nil || len(left) != 0 {
		t.Errorf("after Close, outside the session's folder: %v, %v; want it untouched", left, err)
	}
}

func TestActAndCloseRefuseALinkedControlFolder(t *testing.T) {
	symlinksWork(t)
	linkedControl(t, func(target, at string) {
		if err := os.Symlink(target, at); err != nil {
			t.Fatal(err)
		}
	})
}

func TestUnzipAppLimitsItsEntries(t *testing.T) {
	dir := t.TempDir()
	archive := makeZip(t, filepath.Join(dir, "app.zip"), func(w *zip.Writer) {
		for i := range winworker.MaxEntries + 1 {
			w.CreateHeader(&zip.FileHeader{Name: fmt.Sprintf("app/d/%d", i), Method: zip.Store})
		}
	})
	_, err := winworker.UnzipApp(archive, filepath.Join(dir, "publish"), filepath.Join(dir, "icon.ico"))
	if err == nil {
		t.Fatalf("UnzipApp took %d entries", winworker.MaxEntries+1)
	}
	isSourceError(t, err, fmt.Sprintf("the published app cannot be unpacked: it has more than %d entries", winworker.MaxEntries))
}

func TestCountedSkipsWhatIsNotAPlainFile(t *testing.T) {
	symlinksWork(t)
	dir := t.TempDir()
	host := filepath.Join(dir, "host.xml") // a file of this machine, outside the results
	writeFile(t, host, `<a><Counters passed="41" failed="0"/></a>`)
	results := filepath.Join(dir, "results")
	writeFile(t, filepath.Join(results, "a.trx"), trx(3, 2, 1))
	if err := os.Symlink(host, filepath.Join(results, "x.trx")); err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Join(results, "folder.trx"), 0o755)
	passed, failed, err := winworker.Counted(results)
	if err != nil || passed != 2 || failed != 1 {
		t.Errorf("Counted = %d, %d, %v; want 2, 1: only the plain TRX file counts", passed, failed, err)
	}
	writeFile(t, host, "TOKEN=abc") // not XML: still nothing read through the link
	if _, _, err := winworker.Counted(results); err != nil {
		t.Errorf("Counted read through the link: %v", err)
	}
}

func TestSafePartsRefusesMoreReservedNames(t *testing.T) {
	for _, name := range []string{"app/COM\u00b9", "app/com\u00b2.dll", "app/LPT\u00b3.txt", "app/lpt\u00b9",
		"app/CONIN$", "app/conin$.log", "app/CONOUT$", "app/x/Conout$.txt"} {
		if _, err := winworker.SafeParts(name); err == nil {
			t.Errorf("SafeParts(%q) passed: a reserved device name on Windows", name)
		}
	}
	if _, err := winworker.SafeParts("app/CONINx.txt"); err != nil {
		t.Errorf("CONINx.txt is no device name: %v", err)
	}
	dir := t.TempDir()
	archive := tarGz(t, filepath.Join(dir, "s.tar.gz"), entry{name: "src/CONOUT$.cs", body: "x"})
	isSourceError(t, winworker.Unpack(archive, filepath.Join(dir, "src")), unpackFailed)
}

const administrators = "S-1-5-32-544"

func TestWorkFolderSDDL(t *testing.T) {
	const account = "S-1-5-80-1234-5678"
	want := "O:BAG:BAD:P(A;OICI;FA;;;BA)(A;OICI;FA;;;S-1-5-80-1234-5678)"
	if got := winworker.WorkFolderSDDL(account); got != want {
		t.Errorf("WorkFolderSDDL = %q, want %q: the service's account and the Administrators only, nothing inherited", got, want)
	}
}

func TestWorkFolderWithAForeignOwnerIsRefused(t *testing.T) {
	const account = "S-1-5-80-1234-5678"
	work := `C:\forge\work`
	for _, owner := range []string{account, administrators} {
		if problem := winworker.WorkOwnerProblem(work, owner, account); problem != "" {
			t.Errorf("owner %s: %q, want none", owner, problem)
		}
	}
	for _, owner := range []string{"S-1-5-21-1-2-3-1001", "S-1-5-18", "S-1-1-0"} {
		problem := winworker.WorkOwnerProblem(work, owner, account)
		if !strings.Contains(problem, work) || !strings.Contains(problem, owner) || !strings.Contains(problem, "--work") {
			t.Errorf("owner %s: %q, want a refusal naming the folder, its owner and --work", owner, problem)
		}
	}
}
