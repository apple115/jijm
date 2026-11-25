package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"jijm/internal/core"
	"jijm/internal/workflow"
)

const workflowUsage = `jijm-host workflow submit [--settings PATH] PLAN.json
jijm-host workflow status [--settings PATH] ID

A trusted local plan has one final step. Each step starts in a private Git
worktree containing its verified dependencies. Commit there and exit successfully,
or publish from a live worker using git update-ref "$JIJM_CANDIDATE_REF" HEAD.
An observed completed TUI turn also offers its committed HEAD.
The host checks the pinned commit in a clean worktree. A step
with no worker merges and checks its inputs. Checks must be repeatable.
Example:
{"id":"change-42","repo":"/absolute/repo","base":"HEAD","steps":[
 {"id":"implement","worker":["jijm-codex","Implement the change and commit the finished candidate."],"check":["go","test","./..."]},
 {"id":"accept","needs":["implement"],"check":["go","build","./..."]}]}
Submit again with the same ID and plan to recover the original attempt.
Status JSON includes id, output and dependencies (step -> prerequisites).
worker_observation reports the last hc evidence independently of execution state.
freshness is last_observed, reconciling, offline, stale or unconfirmed. Timestamps
are Unix milliseconds; missing times are unknown. candidate_source is git_offer,
worker_head or verified_inputs. check records the result for its exact commit;
delivered identifies the version with a delivery receipt.
pending_review (待核对) preserves an uncertain dispatch until evidence returns.
`

func workflowCommand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprint(stdout, workflowUsage)
		return 0
	}
	op := args[0]
	fs := flag.NewFlagSet("workflow "+op, flag.ContinueOnError)
	fs.SetOutput(stderr)
	var common commonFlags
	common.register(fs)
	if err := fs.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if (op != "submit" && op != "status") || fs.NArg() != 1 {
		fmt.Fprint(stderr, workflowUsage)
		return 2
	}
	if err := common.apply(); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	root, err := core.WorkflowDir()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	var result any
	if op == "submit" {
		var plan workflow.Plan
		if err = readPlan(fs.Arg(0), &plan); err == nil {
			result, err = workflow.Submit(ctx, root, plan)
		}
	} else {
		result, err = workflow.Report(root, fs.Arg(0))
	}
	if err == nil {
		err = json.NewEncoder(stdout).Encode(result)
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}
func readPlan(path string, p *workflow.Plan) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	d := json.NewDecoder(f)
	d.DisallowUnknownFields()
	if err = d.Decode(p); err != nil {
		return err
	}
	var extra json.RawMessage
	if err = d.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("expected exactly one workflow plan")
	}
	return nil
}
