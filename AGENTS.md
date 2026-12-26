# Build rules for this repository

This repository is one Togavsu marketplace module, Telnyx texting (`texting-telnyx`). Build lanes build it;
Claude Code checks every pull request before it merges. docs/SPEC.md is this module's part of the approved
batch 3 PRD and wins over every other source on what it states.

## Ground rules

- **Public kit only.** Build only from github.com/CharitonMedia/togavsu's public kit (pkg/modulekit,
  cmd/togavsu-module, pkg/modulekit/coretest), its public API and its docs (docs/modules/MODULE-KIT.md,
  CORE-CHANGES.md, CORE-CHANGES-2.md), at the version go.mod pins. Never import the core's internal packages
  and never copy core code.
- **Gaps.** When the kit or the API lacks something you need, list it in CONTRIBUTOR-GAPS.md and in the PR body
  under "Contributor gaps" with what you needed and why, and hold that part back in package/pending.yaml with
  the CORE item it waits on. Never work around a gap inside the module.
- **This repository only.** Never push, open pull requests or write to any other repository.
- **Self-contained.** Own schema `mod_texting_telnyx`, links to core records by id with ON DELETE RESTRICT, no
  copied core records, every file a core file record, other modules only through core-brokered contracts.
- **Contracts.** This module provides sms.provider.v1. docs/contracts/ holds identical copies of the batch 3
  contract files; never edit them. A change lands in the core first and the copies follow. A test fails when a
  copy changes.
- **Agent endpoints.** Every screen action is also a JSON endpoint under /m/texting-telnyx/api/, listed in
  /m/texting-telnyx/api/openapi.json and the help guide.
- **Settings.** Every value a firm might change is a module setting checked by settings.CheckModule, with a
  label, help text and the default docs/SPEC.md names. Limits Telnyx fixes stay constants.
- **Credentials** come only at runtime from settings or the core's secret store, never from code, tests,
  fixtures, logs or commits. Tests build fake keys at runtime. The Telnyx API key is never stored, logged,
  shown or returned by the module, and the CORE-44 share links send carries are never stored, logged or
  repeated.
- **Outside services** (Telnyx) are fakes or local test servers in every test, and test helpers refuse any
  other host.
- **Time.** Stored times are timestamptz, provider timestamps pass through as ISO strings, "today" is the
  firm's time zone, date-only values stay dates.
- **Synthetic data only:** the fixture firm (Example Law LLC, attorney Jordan Testwell, matter 2026-0001 Sample
  v. Placeholder, client Avery Sample, staff Riley Placeholder, county Testcounty). Never a real client name,
  number or message.
- **Reference material** (the full PRD and the working code this module is rebuilt from) is read-only
  background. Build fresh and clean, keep every working idea, and don't copy reference files into this
  repository.

## Layout and CI

The batch 2 provider module layout (see CharitonMedia/togavsu-phone-zoom): go.mod, cmd/texting-telnyx/ with
serve and package subcommands, package/togavsu-module.yaml, package/pending.yaml, package/migrations/, pages/,
internal/telnyx (Telnyx's webhook signature and message shapes), internal/faketelnyx (the Telnyx fake every
test uses), an acceptance/ suite on coretest, and a Dockerfile that builds on Ubuntu 26.04 and ships a `scratch`
image. Author Chariton Media, version 1.0.0. CI runs gofmt, go vet, go test -race -timeout 0 against Postgres 17,
togavsu-module check -installable -strict package and a docker build. Extra CI steps go in scripts/ci/extra.sh,
which CI runs when it exists. You can't change .forgejo/, AGENTS.md or docs/SPEC.md; propose a change in the PR
body under "Proposed change".

## Done

Done means every acceptance criterion in docs/SPEC.md passes in the acceptance suite, failure paths included, or
is listed as pending with the CORE item it waits on. Never skip, disable or weaken a test to get green, and set no
time limit or timeout that docs/SPEC.md doesn't state.
