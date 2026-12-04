# rc-cli — wizard MVP (prototype fork)

This fork's `wizard-mvp` branch carries a prototype of the guided
`rc wizard` workflow. It is not on upstream `main` yet.

## Try it out

```sh
git clone --branch wizard-mvp https://github.com/lasomethingsomething/rc-cli.git
cd rc-cli
go run ./scripts/build.go --output ~/rc-wizard --version wizard-mvp --commit $(git rev-parse --short HEAD)
```

Run it interactively on a terminal — it asks for the path to the app that
needs to be profiled (enter for the current directory):

```sh
~/rc-wizard wizard
```

or flag-driven:

```sh
~/rc-wizard wizard --task profile --dir /path/to/go/workload --language go --next local
~/rc-wizard wizard --task extension --namespace acme --name logging --dir .
```

## What the wizard does

The wizard walks a workflow in stages. The profile track asks for the path to
the app (enter for the current directory), chooses a language, generates a
Profile from the workload's declarations, validates it, and picks a
fulfillment. The extension track scaffolds a new extension definition — asking
for the interface types to declare (enter for `service`, up to three), which
also seeds the placeholder condition and interface fields — and validates it;
the same operations are also available as `rc extension scaffold
--interface-types service,http` and `rc extension validate`. It can then
generate local bindings for the scaffolded extension in one language (Go,
built into rc) via the built-in `rc bindings generate` pipeline, writing them
to `<extension>/bindings/go` unless `--bindings-out` says otherwise — skip it
and re-run with `--bindings-language go` later if you prefer.

The `local` fulfillment clones [rc-demos](https://github.com/runtimeconditions/rc-demos)
next to the workload when missing and runs its dev binder
(`portable-profile/scripts/run-dev.sh`) with `PROFILE=` set to the generated
Profile. The dev binder only fulfills Conditions that declare env configuration
(rc-demos#14), so the wizard first repairs the generated Profile in place:
unconfigured Conditions with a known kind and interface get default env
configuration (for example `REDIS_URL` for a `cache`/`key_value` Condition)
plus the `env-configuration` extension, and the Profile is re-validated.
Conditions with no known default are still skipped, with the reason printed.
Stage 2 regenerates the Profile on every run, so the repair is reapplied
automatically — never edit the generated file by hand.

Known limitation: workloads importing the `runtimeconditions.io/x/rc/env`
bindings currently fail profiling, because the published binding manifests pin
a module-zip SHA-256 that the Go proxy does not serve (rc-cli#23). The fix is
tracked in extensions#83; until it ships, workloads that declare their
configuration inline in source (like the `env.KeyValueConfiguration` argument
in rc-demos' `apps/request-logger-http/conditions.go`) cannot be profiled yet.
