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

Examples:
  konmon volumes
  konmon volumes -n my-app
  konmon volumes -o json

```
konmon volumes [flags]
```

### Options

```
      --context string                      Kubeconfig context to use. Default: current context.
  -h, --help                                help for volumes
      --kubeconfig string                   Path of the kubeconfig file. Default: $KUBECONFIG or ~/.kube/config, or the in-cluster config.
  -n, --namespace strings                   Only show volumes of PersistentVolumeClaims in these namespaces. Comma-separated, glob patterns allowed.
  -o, --output string                       Output format: table or json. (default "table")
      --volume-stats-node-selector string   Label selector of the Nodes whose kubelets are asked. (default "liqo.io/type!=virtual-node,type!=virtual-kubelet")
```

### Options inherited from parent commands

```
      --db string          Path of the SQLite database. (default "konmon.db")
      --log-level string   Log level: debug, info, warn, error. (default "info")
```

### SEE ALSO

* [konmon](konmon.md)	 - Kubernetes Condition Monitor

