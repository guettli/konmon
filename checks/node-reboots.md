---
summary: "Nodes which reboot again and again: a kernel panic, a watchdog, the out-of-memory killer of the kernel, a failing disk or power supply, or an automatic update which does not finish"
---

Each reboot restarts all containers of the Node. A Node which reboots once for an update is normal; one which reboots again and again has a problem which a single reboot does not show.

`konmon run` records the boot ID of every Node (`status.nodeInfo.bootID`); a new one is a reboot, at the time konmon saw it. `konmon check` reads them from the database with `--use-db`; without it the check does not run. Virtual kubelets have no boot ID. Reboots while konmon was not running count as one. The reboots are kept for `--retention`.

## Fix

Look at the logs of the previous boots on the Node (`journalctl --list-boots`, `journalctl -b -1`) and at the kernel messages (panic, watchdog, out of memory, disk errors) to find why it rebooted.

## Parameters

- `reboots`: report a Node which rebooted at least this often within `hours`. 0 disables the check.
- `hours`: the time window in which the reboots are counted. 0 disables the check.
