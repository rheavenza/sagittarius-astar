package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/clitorhea/sagittarius-astar.git/internal/llm"
	"github.com/clitorhea/sagittarius-astar.git/internal/logger"
	"github.com/clitorhea/sagittarius-astar.git/internal/sandbox"
	"github.com/clitorhea/sagittarius-astar.git/internal/tools"
	"github.com/clitorhea/sagittarius-astar.git/internal/workspace"
)

// outcome is the result of executing one tool call.
type outcome struct {
	result string
	err    error
	denied bool
}

// content is what goes into the tool message for the model.
func (o outcome) content() string {
	if o.err != nil {
		return "Error: " + o.err.Error()
	}
	return o.result
}

func deniedOutcome(msg string) outcome { return outcome{result: msg, denied: true} }

// deniedBy is deniedOutcome with the front-end's reason, if it gave one.
func deniedBy(rep ApprovalReply, msg string) outcome {
	if rep.Reason != "" {
		msg = rep.Reason
	}
	return deniedOutcome(msg)
}

const deniedToolMsg = "The user denied this tool call. Do not retry it without asking the user."

// ask emits an approval request and waits for the answer (or cancellation).
func (t *turn) ask(ctx context.Context, req *ApprovalRequest) (ApprovalReply, bool) {
	if t.sub && t.worker == nil {
		return ApprovalReply{}, false // explore subagents can't reach the user
	}
	// Parallel workers would otherwise put several requests in front of
	// the user at once; front-ends show one at a time.
	t.a.askMu.Lock()
	defer t.a.askMu.Unlock()
	if ctx.Err() != nil {
		return ApprovalReply{}, false
	}
	t.emit(ApprovalEvent{Req: req})
	select {
	case rep := <-req.reply:
		return rep, rep.Approved
	case <-ctx.Done():
		return ApprovalReply{}, false
	}
}

// execute applies the approval policy and runs one tool call.
//
// Policy by permission mode (see Mode):
//   - file writes ask, except inside the workspace in accept-edits/auto mode;
//   - run_command and run_checks ask, except in auto mode (destructive
//     commands still ask);
//   - MCP tools ask unless their server is trusted, the tool is always
//     allowed (Agent.AllowTool), or in auto mode;
//   - web_fetch and reads outside the workspace ask unless in auto mode;
//     web_fetch to public addresses may also be always allowed
//     (Agent.AllowTool); private-network fetches always ask;
//   - other read-only tools run directly.
func (t *turn) execute(ctx context.Context, call llm.ToolCall) outcome {
	a := t.a
	auto := a.AutoApprove()

	if t.planMode {
		risk, known := tools.RiskOf(call.Name)
		if !known || risk >= tools.RiskWrite {
			return deniedOutcome("Plan mode is active: only read-only tools may be used. Finish investigating and present your plan; changes are made after the user approves it with /go.")
		}
	}

	if a.mcp != nil && a.mcp.IsMCPTool(call.Name) {
		asked := !auto && !a.mcp.IsTrusted(call.Name) && !a.ToolAllowed(call.Name)
		if asked {
			req := newRequest(&ApprovalRequest{Kind: ApproveTool, Call: call, Title: "MCP tool " + call.Name, Risk: tools.RiskExternal, Allowable: true})
			if rep, ok := t.ask(ctx, req); !ok {
				return deniedBy(rep, deniedToolMsg)
			}
		}
		t.ensureCheckpoint()
		t.emit(ToolStartEvent{Call: call, Auto: !asked})
		res, err := a.mcp.Call(ctx, call.Name, call.Args)
		return outcome{result: res, err: err}
	}

	risk, known := tools.RiskOf(call.Name)
	if !known {
		return outcome{err: fmt.Errorf("unknown tool: %s", call.Name)}
	}

	if t.worker != nil {
		if ok, why := workerAllowed(call.Name, call.Args); !ok {
			return deniedOutcome(why)
		}
		if risk == tools.RiskRead {
			if need, reason := tools.NeedsApproval(call, a.workspaceRoot); need {
				return deniedOutcome("Workers read only inside the workspace (" + reason + ").")
			}
		}
	} else if t.sub {
		if risk != tools.RiskRead || call.Name == "explore" || call.Name == "todo_write" || call.Name == "job" || call.Name == moreToolsName {
			return deniedOutcome("Explore subagents may only use local read-only tools.")
		}
		if need, reason := tools.NeedsApproval(call, a.workspaceRoot); need {
			return deniedOutcome("Explore subagents cannot ask the user for approval (" + reason + "). Stay inside the workspace.")
		}
	}
	switch call.Name {
	case "explore":
		return t.explore(ctx, call)
	case "delegate":
		if !t.lead {
			return deniedOutcome("delegate is only available in lead mode.")
		}
		return t.delegate(ctx, call)
	case "read_output":
		t.emit(ToolStartEvent{Call: call, Auto: true})
		return t.a.readOutput(call)
	case "todo_write":
		t.emit(ToolStartEvent{Call: call, Auto: true})
		return writeTodos(call)
	case "job":
		t.emit(ToolStartEvent{Call: call, Auto: true})
		return t.a.runJobTool(call)
	case moreToolsName:
		t.emit(ToolStartEvent{Call: call, Auto: true})
		return t.a.runMoreTools(call)
	}

	switch risk {
	case tools.RiskExec:
		if t.worker.trustedCommand(call) {
			auto = true // destructive commands still ask (runCommand / runChecks)
		}
		if call.Name == "run_checks" {
			return t.runChecks(ctx, call, auto)
		}
		return t.runCommand(ctx, call, auto)
	case tools.RiskWrite:
		return t.write(ctx, call)
	}

	// A fetch into the local machine or a private network (localhost, LAN,
	// tailnet, cloud metadata) always asks, even in auto mode; only an
	// approved call may reach one.
	private, why := false, ""
	isFetch := call.Name == "web_fetch" || call.Name == "web_scrape"
	if isFetch {
		u, _ := call.Args["url"].(string)
		private, why = tools.PrivateURL(ctx, u)
	}
	execCtx := ctx
	asked := false
	if (!auto && !(isFetch && a.ToolAllowed(call.Name))) || private {
		if need, reason := tools.NeedsApproval(call, a.workspaceRoot); need {
			asked = true
			title := call.Name + " — " + reason
			if private {
				title = "⚠ " + title + " (" + why + ")"
				if auto {
					title += " — confirmation required even in auto mode"
				}
			}
			req := newRequest(&ApprovalRequest{Kind: ApproveTool, Call: call, Title: title, Risk: risk, Allowable: isFetch && !private})
			if rep, ok := t.ask(ctx, req); !ok {
				return deniedBy(rep, deniedToolMsg)
			}
			if private {
				execCtx = tools.WithPrivateNetwork(ctx)
			}
		}
	}
	t.emit(ToolStartEvent{Call: call, Auto: !asked})
	res, _, err := tools.Execute(execCtx, call)
	return outcome{result: res, err: err}
}

// write prepares a file change, asks for approval with a diff, commits it and
// runs the post-edit check.
func (t *turn) write(ctx context.Context, call llm.ToolCall) outcome {
	_, pw, err := tools.Execute(ctx, call)
	if pw == nil {
		if err == nil || errors.Is(err, tools.ErrWriteConfirmationRequired) {
			err = fmt.Errorf("%s: failed to prepare write", call.Name)
		}
		return outcome{err: err}
	}
	if t.worker != nil && !t.worker.owns(pw.Path) {
		return deniedOutcome(fmt.Sprintf("You don't own %s. You may only change: %s. If the task needs this file changed, say so in your report.",
			t.a.relPath(pw.Path), t.worker.ownedList(t.a)))
	}
	if t.lead {
		if big, n := leadEditTooLarge(pw.Original, pw.Content); big {
			return deniedOutcome(fmt.Sprintf("Lead mode: this edit changes %d lines; you may only make edits of up to %d lines yourself. Delegate it to a worker with delegate.", n, leadEditMaxLines))
		}
	}

	mode := t.a.Mode()
	auto := (mode == ModeAcceptEdits || mode == ModeAuto || t.worker.trusted()) &&
		t.a.workspaceRoot != "" && workspace.IsInside(t.a.workspaceRoot, pw.Path)
	if !auto {
		title := call.Name + ": " + pw.Path
		if mode != ModeDefault {
			title += " (outside the workspace)"
		}
		req := newRequest(&ApprovalRequest{Kind: ApproveWrite, Call: call, Title: title, Write: pw, Risk: tools.RiskWrite})
		if rep, ok := t.ask(ctx, req); !ok {
			return deniedBy(rep, "The user rejected this file change. Do not retry it without asking the user.")
		}
	}

	t.ensureCheckpoint()
	if cp := t.a.checkpoints; cp != nil {
		cp.RecordWrite(pw.Path, pw.Original, pw.Existed)
	}
	t.emit(ToolStartEvent{Call: call, Auto: auto, Write: pw})
	if err := tools.CommitWrite(*pw); err != nil {
		return outcome{err: err}
	}
	result := "Successfully wrote " + pw.Path
	if len(pw.Notes) > 0 {
		result += " (" + strings.Join(pw.Notes, "; ") + ")"
	}
	if check := tools.PostEditCheck(ctx, pw.Path, t.a.postEditChecks); check != "" {
		result += "\n\n" + check
	}
	return outcome{result: result}
}

// runCommand handles approval (with editing), the sudo password fallback,
// stdin wiring and execution for run_command.
func (t *turn) runCommand(ctx context.Context, call llm.ToolCall, auto bool) outcome {
	a := t.a
	original, _ := call.Args["command"].(string)
	if strings.TrimSpace(original) == "" {
		return outcome{err: fmt.Errorf("run_command: missing 'command' argument")}
	}
	command := original
	if a.Restricted() && sandbox.UsesSudo(command) {
		return outcome{err: sandbox.ErrPrivileged}
	}

	background, _ := call.Args["background"].(bool)
	if background && sandbox.UsesSudo(command) {
		return outcome{err: fmt.Errorf("run_command: background commands can't use sudo; run it in the foreground")}
	}
	title := "run_command"
	if background {
		title = "run_command in the background"
	}
	if auto {
		if bad, reason := tools.DangerousCommand(command); bad {
			auto = false
			title = "⚠ destructive command (" + reason + ") — confirmation required even in auto mode"
		} else if sandbox.NeedsPassword(command) && a.cachedSudoPassword() != "" {
			// Without a graphical askpass dialog the cached password would run
			// this as root with nobody seeing it.
			auto = false
			title = "⚠ sudo command — confirmation required even in auto mode (the cached sudo password would be reused)"
		}
	}
	if !auto {
		req := newRequest(&ApprovalRequest{Kind: ApproveCommand, Call: call, Title: title, Command: command, Risk: tools.RiskExec})
		rep, ok := t.ask(ctx, req)
		if !ok {
			return deniedBy(rep, "Command skipped by user.")
		}
		if c := strings.TrimSpace(rep.Command); c != "" {
			command = c
		}
	}

	// Checked after the approval: an answer from outside restricts the turn,
	// and the command may have been edited.
	if a.Restricted() {
		if sandbox.UsesSudo(command) {
			return outcome{err: sandbox.ErrPrivileged}
		}
		ctx = sandbox.WithoutPrivileges(ctx)
	}

	if background {
		if sandbox.UsesSudo(command) {
			return outcome{err: fmt.Errorf("run_command: background commands can't use sudo")}
		}
		run := call
		run.Args = make(map[string]any, len(call.Args))
		for k, v := range call.Args {
			run.Args[k] = v
		}
		run.Args["command"] = command
		return t.startJob(ctx, run, command, auto)
	}

	password := ""
	if sandbox.NeedsPassword(command) {
		password = a.cachedSudoPassword()
		if password == "" {
			req := newRequest(&ApprovalRequest{Kind: ApproveSudoPassword, Call: call, Title: "sudo password", Command: command, Risk: tools.RiskExec})
			rep, ok := t.ask(ctx, req)
			if !ok {
				return deniedBy(rep, "Command cancelled by user (sudo password not provided).")
			}
			password = rep.Password
			a.setSudoPassword(password)
		}
	}

	// Copy args so an edited command doesn't rewrite the call stored in history.
	run := call
	run.Args = make(map[string]any, len(call.Args))
	for k, v := range call.Args {
		run.Args[k] = v
	}
	run.Args["command"] = command

	t.ensureCheckpoint()
	pipeR, pipeW := io.Pipe()
	defer pipeW.Close()
	t.emit(ToolStartEvent{Call: run, Command: command, Stdin: pipeW, Auto: auto})
	if password != "" {
		// io.Pipe writes block until read; never block the agent on it.
		go func() { _, _ = fmt.Fprintln(pipeW, password) }()
	}

	out, err := tools.RunCommand(ctx, run, password, pipeR)
	_ = pipeR.Close()

	if password != "" && sudoAuthFailed(out, err) {
		a.setSudoPassword("")
		t.emit(NoticeEvent{Level: NoticeWarn, Text: "Sudo authentication failed; cached password cleared."})
		logger.L.Warn("agent: sudo authentication failed, password cache cleared")
	}
	if err == nil && command != original {
		out = fmt.Sprintf("Note: the user edited the command before running it. Executed:\n%s\n\n%s", command, out)
	}
	return outcome{result: out, err: err}
}

func sudoAuthFailed(out string, err error) bool {
	s := strings.ToLower(out)
	if err != nil {
		s += " " + strings.ToLower(err.Error())
	}
	return strings.Contains(s, "incorrect password") || strings.Contains(s, "sorry, try again")
}

// runChecks runs the project's configured checks (or the named subset) after
// one approval covering all of them.
func (t *turn) runChecks(ctx context.Context, call llm.ToolCall, auto bool) outcome {
	pc := t.a.projectChecks
	if len(pc.Checks) == 0 {
		return outcome{err: fmt.Errorf("run_checks: this project has no checks configured (.aig/config.json)")}
	}
	checks, err := pc.Select(tools.CheckNames(call))
	if err != nil {
		return outcome{err: fmt.Errorf("run_checks: %w", err)}
	}

	var lines []string
	reason := ""
	for _, c := range checks {
		lines = append(lines, c.Name+": "+c.Command)
		if bad, why := tools.DangerousCommand(c.Command); bad && reason == "" {
			reason = c.Name + " " + why
		}
	}
	title := "run_checks in " + pc.Root
	if auto && reason != "" {
		auto = false
		title = "⚠ destructive check (" + reason + ") — confirmation required even in auto mode"
	}
	if !auto {
		req := newRequest(&ApprovalRequest{Kind: ApproveTool, Call: call, Title: title, Command: strings.Join(lines, "\n"), Risk: tools.RiskExec})
		if rep, ok := t.ask(ctx, req); !ok {
			return deniedBy(rep, "Checks skipped by user.")
		}
	}

	t.ensureCheckpoint()
	t.emit(ToolStartEvent{Call: call, Command: strings.Join(lines, " · "), Auto: auto})
	if t.a.Restricted() {
		ctx = sandbox.WithoutPrivileges(ctx)
	}
	results := tools.RunProjectChecks(ctx, pc, checks)
	return outcome{result: tools.FormatCheckResults(results, len(checks))}
}
