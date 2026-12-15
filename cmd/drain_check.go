package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/signal"
	"slices"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/guettli/konmon/internal/checks"
	"github.com/guettli/konmon/internal/watch"
)

// drainChecks are the checks drain-check runs, with their node param.
var drainChecks = []struct{ name, title string }{
	{"pdb-blocks-drain", "PodDisruptionBudgets"},
	{"node-loss-capacity", "Room for its Pods on the other Nodes"},
}

var drainCheckOpts checkOptions

var drainCheckCmd = &cobra.Command{
	Use:   "drain-check NODE",
	Short: "Tell whether draining a Node is safe: PodDisruptionBudgets and room for its Pods elsewhere",
	Long: `List the cluster once and tell whether draining the Node (or losing it)
interrupts the workload. It runs two checks for the Node:

  pdb-blocks-drain     PodDisruptionBudgets which make 'kubectl drain' hang
  node-loss-capacity   Pods which fit on no other Node: requests, taints,
                       node affinity, local or zonal volumes, Pod
                       (anti-)affinity and topology spread

It is the same as
  konmon check pdb-blocks-drain node-loss-capacity \
    --check-param pdb-blocks-drain.node=NODE --check-param node-loss-capacity.node=NODE
with a verdict at the end. node-loss-capacity also runs in 'konmon check' and
'konmon run' for every Node: whether the cluster survives the loss of any one.
Nothing is changed in the cluster.

Exit codes: 0 the drain is safe; 1 it is not (findings); 2 not everything
could be listed; 3 konmon could not check.

Examples:
  konmon drain-check worker-3
  konmon drain-check worker-3 --context prod -o json`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return drainCheck(cmd.Context(), cmd, args[0])
	},
}

func init() {
	drainCheckOpts.register(drainCheckCmd.Flags())
	// The checks need all Pods; findings are of Nodes and budgets anyway.
	_ = drainCheckCmd.Flags().MarkHidden("namespace")
	_ = drainCheckCmd.Flags().MarkHidden("min-severity")
	rootCmd.AddCommand(drainCheckCmd)
}

func drainCheck(ctx context.Context, cmd *cobra.Command, node string) error {
	o := drainCheckOpts
	if len(o.filter.namespaces) > 0 {
		return errors.New("drain-check looks at all namespaces: --namespace is not supported")
	}
	only := make([]string, 0, len(drainChecks))
	o.checks.params = append([]string{}, o.checks.params...)
	for _, c := range drainChecks {
		only = append(only, c.name)
		o.checks.params = append(o.checks.params, c.name+".node="+node)
	}
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	run, err := runChecks(ctx, &o, only)
	if err != nil {
		if ctx.Err() != nil {
			return errInterrupted
		}
		return err
	}
	for _, c := range drainChecks {
		if !slices.ContainsFunc(run.engine.Checks(), func(d *checks.Definition) bool { return d.Name == c.name }) {
			return fmt.Errorf("check %s is disabled (--disable-check or the config)", c.name)
		}
	}
	found := slices.ContainsFunc(run.listed.Items, func(it watch.Item) bool {
		return it.GVR.Group == "" && it.GVR.Resource == "nodes" && it.Obj.GetName() == node
	})
	if !found {
		if len(run.listed.Failed) > 0 {
			return fmt.Errorf("node %q not found, but not everything could be listed: %w", node, errors.Join(run.listed.Failed...))
		}
		return fmt.Errorf("node %q not found", node)
	}
	notes := describeListing(run.listed).notes(run.uncovered)
	if run.ignored > 0 {
		notes = append(notes, plural(run.ignored, "finding")+" hidden by ignore rules (--config, --ignore-finding-regex)")
	}
	a := assessDrain(run.findings, func(f *checks.Finding) string { return levelLine(f, o.filter.line(f, run.now)) })
	complete := !a.failed && len(notes) == 0 && len(run.listed.Failed) == 0
	out := cmd.OutOrStdout()
	if o.filter.output == "json" {
		result := drainCheckResult{
			Node: node, Safe: len(a.problems) == 0 && complete, Complete: complete,
			Problems: append([]string{}, a.problems...), Notes: append([]string{}, notes...), Findings: []jsonFinding{},
		}
		for _, f := range run.findings {
			result.Findings = append(result.Findings, toJSONFinding(f))
		}
		sortJSONFindings(result.Findings)
		if err := writeJSON(out, result); err != nil {
			return err
		}
	} else {
		cluster, _ := o.kube.describe()
		_, _ = fmt.Fprintf(out, "Cluster: %s\n\n", cluster)
		a.print(out, node, notes)
	}
	switch {
	case len(a.problems) > 0:
		return errFindings
	case !complete:
		return errIncomplete
	}
	return nil
}

type drainCheckResult struct {
	Node string `json:"node"`
	// Safe: no problem, and everything could be checked.
	Safe     bool          `json:"safe"`
	Complete bool          `json:"complete"`
	Problems []string      `json:"problems"`
	Notes    []string      `json:"notes"`
	Findings []jsonFinding `json:"findings"`
}

// drainAssessment is the outcome of the checks of drain-check.
type drainAssessment struct {
	sections []drainSection
	// problems: why the drain is not safe.
	problems []string
	// failed: a check failed (an error, a timeout).
	failed bool
}

type drainSection struct {
	title string
	lines []string
}

func assessDrain(findings []*checks.Finding, line func(*checks.Finding) string) drainAssessment {
	var a drainAssessment
	for _, c := range drainChecks {
		sec := drainSection{title: c.title}
		problem := false
		for _, f := range findings {
			switch {
			case f.Check == c.name:
				sec.lines = append(sec.lines, line(f))
				problem = true
			case f.Check == checks.ErrorCheck && f.Key == c.name:
				sec.lines = append(sec.lines, "could not check: "+f.Message)
				a.failed = true
			}
		}
		if problem {
			switch c.name {
			case "pdb-blocks-drain":
				a.problems = append(a.problems, "kubectl drain hangs on PodDisruptionBudgets")
			case "node-loss-capacity":
				a.problems = append(a.problems, "Pods stay unscheduled")
			}
		}
		a.sections = append(a.sections, sec)
	}
	return a
}

// print prints the findings per check and the verdict.
func (a drainAssessment) print(w io.Writer, node string, notes []string) {
	for _, sec := range a.sections {
		if len(sec.lines) == 0 {
			_, _ = fmt.Fprintf(w, "%s: ok\n", sec.title)
			continue
		}
		_, _ = fmt.Fprintf(w, "%s:\n", sec.title)
		for _, l := range sec.lines {
			_, _ = fmt.Fprintf(w, "  %s\n", l)
		}
	}
	for _, n := range notes {
		_, _ = fmt.Fprintf(w, "Note: %s\n", n)
	}
	_, _ = fmt.Fprintln(w)
	switch {
	case len(a.problems) > 0:
		_, _ = fmt.Fprintf(w, "Draining %s is not safe: %s.\n", node, strings.Join(a.problems, ", and "))
	case a.failed:
		_, _ = fmt.Fprintf(w, "Whether draining %s is safe is not known: a check failed.\n", node)
	case len(notes) > 0:
		_, _ = fmt.Fprintf(w, "Draining %s looks safe, but not everything could be checked.\n", node)
	default:
		_, _ = fmt.Fprintf(w, "Draining %s is safe: no budget blocks it and its Pods fit elsewhere.\n", node)
	}
}
