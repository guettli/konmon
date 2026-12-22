package cmd

import (
	"github.com/spf13/cobra"
)

var orphanedCmd = &cobra.Command{
	Use:   "orphaned",
	Short: "List resources which neither a controller nor a GitOps tool manages (created by hand, not in git)",
	Long: `List the resources which neither a controller nor a GitOps tool manages:
created by hand (kubectl apply, a plain helm install, the Rancher UI) and
not in git. Like korphan.

A resource is managed, and not listed, if it has an ownerReference, carries
the marks of Flux, Argo CD or Fleet, was created by the control plane or the
distribution, belongs to a managed Helm release, or is reconciled by an
operator which sets no ownerReference. A Pod or Job without owner is only
listed once it is older than maxDebugPodAge (2h); a finished Job with
ttlSecondsAfterFinished never. 'konmon checks list --all'
and docs/checks.md describe the check and its params.

It is the same as 'konmon check orphaned', with the same flags. The check is
off by default, so 'konmon check' alone does not run it.

To keep a resource which is meant to be there: the annotation
korphan.guettli.github.io/ignore=<reason>, an ignore rule in the config file
('konmon triage orphaned' walks the orphans one by one), or
--check-param orphaned.skipKinds=GROUP/KIND.

Exit codes: 0 no orphans; 1 orphans (a CI gate); 2 no orphans, but some
resource types could not be listed; 3 konmon could not check.

Examples:
  konmon orphaned --context prod
  konmon orphaned -n my-app
  konmon orphaned --group=false   # each object, not one line per Helm release
  konmon orphaned -o json`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		return check(cmd.Context(), cmd, []string{"orphaned"})
	},
}

func init() {
	// The same options as 'konmon check': check() reads checkOpts.
	checkOpts.register(orphanedCmd.Flags())
	checkLoopOpts.register(orphanedCmd.Flags())
	// Only the orphaned check runs.
	_ = orphanedCmd.Flags().MarkHidden("enable-check")
	_ = orphanedCmd.Flags().MarkHidden("disable-check")
	rootCmd.AddCommand(orphanedCmd)
}
