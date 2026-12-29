---
summary: CronJobs which have run but never succeeded, while their newest Job failed
from: [Popeye]
---

The CronJob has been scheduled at least once, it has no `status.lastSuccessfulTime`, and its newest Job failed. The job has probably never worked: a wrong image, command, configuration or permission.

Once the newest Job succeeds, or a new one runs, the finding resolves. Suspended CronJobs are not reported, nor CronJobs whose Jobs are all gone (deleted by the history limits or `ttlSecondsAfterFinished`).

## Fix

Find out why the newest Job failed: `kubectl describe job NAME` and the logs of its Pods (`kubectl logs job/NAME`). To try a fix without waiting for the schedule, run the CronJob by hand: `kubectl create job --from=cronjob/CRONJOB NAME`.
