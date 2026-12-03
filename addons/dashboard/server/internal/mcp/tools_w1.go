package mcp

// The W1 tools (spec 5.4): a plan, then the write with its token; operations follow (ops.go)

const gWrite = "write" // any of deploy, rollback, power (change_plan, operation_cancel)

func (a planArgs) appName() string  { return a.App }
func (a writeArgs) appName() string { return a.App }

func w1Tools() []*Tool {
	return []*Tool{
		{Name: "change_plan", Title: "Plan a change", Grant: gWrite, AppArg: true, NeedHost: true, ReadOnly: true, Budget: 6000,
			Desc: "The plan of a write (deploy, rollback, restart, stop, start) of one app: what goes live (a commit of the " +
				"folder mcp.conf names, resolved to its full sha; or a release), what changes (settings, build files, " +
				"uncommitted files that are NOT deployed), the escalations that make it wait for a person, and a " +
				"confirm_token (300 s, single use) for the commit call in commit_call. It changes nothing." + descUntrusted,
			Args: planArgs{}, Data: planData{}, Run: runChangePlan},
		{Name: "deploy", Title: "Deploy", Grant: gDeploy, AppArg: true, NeedHost: true, Budget: 2000,
			Desc: "Deploy the plan's commit (host, app, commit and confirm_token of change_plan). Answers at once with an " +
				"operation_id; follow it with operation_status. Routine deploys run after your client's prompt; others wait " +
				"for a person to run `tando mcp approve`.",
			Args: deployArgs{}, Data: startedData{}, Run: runDeployTool},
		{Name: "rollback", Title: "Roll back", Grant: gRollback, AppArg: true, NeedHost: true, Destruct: true, Budget: 2000,
			Desc: "Roll the app back to the plan's release (host, app, release and confirm_token of change_plan). Answers " +
				"at once with an operation_id; follow it with operation_status. Nothing is restored in the database.",
			Args: rollbackArgs{}, Data: startedData{}, Run: runRollbackTool},
		{Name: "app_power", Title: "Restart, stop or start", Grant: gPower, AppArg: true, NeedHost: true, Destruct: true, Budget: 2000,
			Desc: "Restart, stop or start the app (host, app, action and confirm_token of change_plan); 4 an hour per app. " +
				"stop always waits for a person to run `tando mcp approve`.",
			Args: powerArgs{}, Data: startedData{}, Run: runPowerTool},
		{Name: "operation_cancel", Title: "Cancel an operation", Grant: gWrite, AllHosts: true, Destruct: true, Idem: true, Budget: 3000,
			Desc: "Cancel a write before its activation runs on the server (awaiting_approval, prepare, build, stage, " +
				"waiting, upload); from queued on it is too late (then: rollback). Answers when the child has ended.",
			Args: opCancelArgs{}, Data: opStatusData{}, Run: runOpCancel},
	}
}
