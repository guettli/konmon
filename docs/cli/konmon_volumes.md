## konmon volumes

Show how full the volumes of PersistentVolumeClaims are, the fullest first

### Synopsis

Show the size, used and free space and the free inodes of the volumes of
PersistentVolumeClaims, the fullest first: sorted by free space or free
inodes in percent, whichever is lower.
The numbers come from the kubelets (needs get on nodes/proxy), like those of
the check pvc-almost-full, so only mounted volumes have numbers; the others
are counted below the table.

A volume of a provisioner which makes a directory on the node's filesystem
(local-path, OpenEBS LocalPV hostpath) is marked "(node fs)": its numbers
are those of the node's disk, which all such volumes of the node share. It
is not added to the total.

With --db the numbers come from the database of konmon run instead of the
kubelets (no access to nodes/proxy needed), with the growth of every volume
(a line through the hourly samples of the last 3 days) and the day it is
full at that growth; --sort full puts the soonest full first.

With --min-free only the volumes with less free space or inodes are shown,
for scripts and CI. Exit code 1: there is one; 2: there is none, but some
kubelet could not be asked; 3: konmon could not check (as for any error).

Examples:
  konmon volumes
  konmon volumes -n my-app
  konmon volumes --min-free 20%   # exit code 1 if a volume has less than 20% free
  konmon volumes --db konmon.db --sort full   # the growth, from konmon run
  konmon volumes -o json

```
konmon volumes [flags]
```

### Options

```
      --context string                      Kubeconfig context to use. Default: current context.
  -h, --help                                help for volumes
      --kubeconfig string                   Path of the kubeconfig file. Default: $KUBECONFIG or ~/.kube/config, or the in-cluster config.
      --min-free string                     Only show volumes and node disks with less free space or inodes than this percentage (e.g. 20%), and exit with 1 if there is one. The total still covers all volumes.
  -n, --namespace strings                   Only show volumes of PersistentVolumeClaims in these namespaces. Comma-separated, glob patterns allowed.
  -o, --output string                       Output format: table or json. (default "table")
      --sort string                         Order: free (the fullest first) or full (the soonest full first, by the growth; needs --db). (default "free")
      --volume-stats-node-selector string   Label selector of the Nodes whose kubelets are asked. (default "liqo.io/type!=virtual-node,type!=virtual-kubelet")
```

### Options inherited from parent commands

```
      --db string          Path of the SQLite database. (default "konmon.db")
      --log-level string   Log level: debug, info, warn, error. (default "info")
```

### SEE ALSO

* [konmon](konmon.md)	 - Kubernetes Condition Monitor

