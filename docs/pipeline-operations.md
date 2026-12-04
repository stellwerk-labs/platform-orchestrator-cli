# Pipeline operations

These commands are part of the next coordinated release candidate. Use matching
Control Plane, Data Plane and native Runner versions. Job Runners do not execute
native pipeline controls.

## Read progress and choose a pipeline

```sh
octl get deployment-pipeline DEPLOYMENT_UUID
octl get pipeline-choices PROJECT ENVIRONMENT
```

`pipeline-choices` returns the Data Plane's catalogue, including Runner
compatibility, installed-tool requirements and the applicable default policy.
An incompatible choice includes its reason. Admission rechecks compatibility.

An explicit published version UUID keeps its existing meaning. To select a
builtin, provide its ID and positive version separated by `@`:

```sh
octl deploy PROJECT ENVIRONMENT --pipeline-version default@2
octl deploy PROJECT ENVIRONMENT --pipeline-version default@1
```

The first selects the default with the state guard and requires a capable native
agent. The second explicitly selects the earlier default without that step.
The same selector works for plan-only deploys, Score deploys and rollbacks.
Eligibility and project policy remain server decisions. Omitting the flag uses
the server's directional default.

## Approve, deny, cancel and retry a task

Read `get deployment-pipeline` before deciding. Approval and denial bind to its
exact `progress.subject`; a repair binds to `progress.failed_step` and
`progress.revision`.

```sh
octl deployments approve DEPLOYMENT_UUID --subject SUBJECT --request-key DECISION_KEY
octl deployments deny DEPLOYMENT_UUID --subject SUBJECT --request-key DECISION_KEY
octl deployments cancel DEPLOYMENT_UUID --request-key CANCEL_KEY
octl deployments repair DEPLOYMENT_UUID --failed-step STEP --revision REVISION --request-key REPAIR_KEY
```

Choose a distinct stable request key for each intent. Reuse that key and the
identical flags when retrying after a lost response. A key is scoped to the
organization, Deployment and actor across actions; changing the action or its
authority under the same key conflicts. The CLI never approves a newly fetched
subject on your behalf.

Submission prints a receipt, initially `pending`. It means the request was
accepted, not that the site applied it. Read the receipt using its `id`:

```sh
octl get deployment-control DEPLOYMENT_UUID CONTROL_UUID
```

A resolved result names `applied` or `refused`; refusal prints the receipt and
returns a nonzero exit status. Even an applied cancellation does not prove that
a process stopped or that infrastructure effects were undone. Expiry or silence
leaves uncertainty. Read pipeline progress for the deployment outcome.

Controls require `deployment_read` and `deployment_write` on the environment.

## Apply a saved Plan or plan again

Inspect the saved Plan and its `plan.subject` from `get deployment-pipeline`.

```sh
octl deployments apply-plan PLAN_DEPLOYMENT_UUID --subject SUBJECT --request-key APPLY_KEY
octl deployments replan PLAN_DEPLOYMENT_UUID --request-key REPLAN_KEY
```

Applying creates the single bound Apply Deployment through ordinary admission.
Replanning creates a new manual Plan without changing or applying the old one.
Both return the created Deployment's `id`, not completion. Preserve the request
key when retrying the same action. Changed state, policy or tool compatibility
may require a fresh Plan.

## Revoke a workload binding after a plugin purge

```sh
octl delete plugin-workload-binding BINDING_UUID
```

This explicitly revokes the named IAM binding and all tokens issued for it. It
requires `plugin_workload_binding_write`. The principal is retained, and plugin
purge does not revoke the binding automatically. Use the binding UUID from the
installation's identity output or the binding diagnostic.

## Preview job Runner retirement

```sh
octl get job-runner-retirement
```

A human user with `platform_settings_read` can read all organizations' job
Runners and environments that are not native-first. An environment with a
`runner_id` needs hand-over; one with `runner_id: null` adopts its selected
native agent on its next deploy. `truncated: true` means the bounded preview
omits rows. The command does not retire Runners or change settings.

## Acknowledge retained unknown outcomes

`octl deployments acknowledge-outcome DEPLOYMENT_UUID --reason TEXT` applies to
eligible retained ordinary work as well as plugin-dispatched work, including
older non-head ownership. Confirm that the Runner can no longer change the
environment first. The dispatch window must have closed and Runner stop evidence
must be absent. The operation releases retained ownership and wakes environment
deletion; it preserves deployment status and history and starts nothing itself.
It requires an attributable user with `deployment.outcome.acknowledge`, using the
environment permission with organization fallback. Organization tokens and the
system user are refused. Repeating an identical reason replays the recorded
acknowledgement; a changed reason conflicts.
