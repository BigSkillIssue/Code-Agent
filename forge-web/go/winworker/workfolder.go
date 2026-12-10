package winworker

import "fmt"

// administratorsSID is the well-known SID of the local Administrators group.
const administratorsSID = "S-1-5-32-544"

// WorkFolderSDDL is the security descriptor of the service's work folder: owned by the Administrators, full
// access for them and the service's account only, nothing inherited from above (a folder under ProgramData
// would otherwise let every user read the jobs and the log).
func WorkFolderSDDL(accountSID string) string {
	return "O:BAG:BAD:P(A;OICI;FA;;;BA)(A;OICI;FA;;;" + accountSID + ")"
}

// WorkOwnerProblem says why an existing work folder is refused ("" when its owner is the service's account
// or the Administrators): whoever owns it can change its access again, so another user could read the
// jobs or plant files there.
func WorkOwnerProblem(work, ownerSID, accountSID string) string {
	if ownerSID == accountSID || ownerSID == administratorsSID {
		return ""
	}
	return fmt.Sprintf("the work folder %s belongs to %s, neither the service's account nor the Administrators: "+
		"pass --work with a folder of its own", work, ownerSID)
}
