# End-to-end tests

The E2E suite has two complementary layers:

- `commands/commands_test.go` executes every visible API leaf command against a deterministic HTTP
  harness, including multipart uploads, downloads, SSE, auth, discovery, and the expected error for
  the server-declared operation that is intentionally not implemented. The test derives the current
  leaf inventory from the Cobra tree and fails when a command is added, removed, or moved without
  updating its E2E case. It runs on every pull request through the normal `go test ./...` CI job and
  needs no secrets. Hosted-extension commands for connections, packages, functions, sinks, sources,
  Kafka Connect resources, and agent providers remain covered by this layer.
- `core.sh` exercises the CLI directly against a real Helm-installed Managed Agents
  stack with a workspace `x-api-key`. It validates deployment and cross-service behavior, including
  policy guardrail lifecycle and pricing reads. The proprietary hosted provider topology is not
  part of this repository's E2E suite.

Run the exhaustive command layer locally with:

```bash
go test ./tests/e2e/commands -run TestEveryLeafCommandE2E -count=1
```

`core.sh` covers extension discovery, environment and agent lifecycle, multipart file upload,
session creation, deterministic Harness execution, event polling, SSE replay, core Trigger
lifecycle and session history, Guardrail lifecycle, seeded Model Price reads, and cleanup.
Policy and pricing extension discovery is required. The suite also verifies that hosted-extension
calls fail with an extension-unavailable error when the engine does not advertise the hosted
extension group (`cloud.sn.io`).

Session cleanup uses `POST /v1/sessions/{id}/archive` and verifies that the response contains the
matching session ID and a nonempty `archived_at`. Failure cleanup also uses archive. The Session
DELETE command is covered by the deterministic HTTP harness.

For local deployments, use matching Registry and Harness image revisions and the corresponding
chart and deterministic fixture. Preload backend images into Kind. The chart values require
the `Never` pull policy so the cluster needs no registry credentials.

The official `charts/orca-managed-agents` Chart deploys the engine's internal Registry, Harness,
and AI Gateway. Harness uses the Chart's `in-memory` sandbox runtime and the upstream Kind fixture
as its Anthropic endpoint. The fixture returns marker-based deterministic responses and makes no
real model request. PostgreSQL is used for the transcript store to keep the CLI suite smaller than
Managed Agents' own Kafka/OpenSandbox conformance suite.

Run this suite separately on a trusted test deployment. Pull requests run the deterministic
command tests without deployment credentials.

Real-service tests isolate each lifecycle scenario. A failed scenario stops at its first failed
command, records the scenario name, and allows every remaining scenario to run. After all tests
finish, the suite prints the combined failure count and exits unsuccessfully when that count is
non-zero.

To run the scenarios against an already reachable direct deployment with the deterministic fixture
and seeded model prices:

```bash
go build -o ./ork ./cmd/ork
unset ORCA_ACCESS_TOKEN
ORCA_BIN="$PWD/ork" \
ORCA_REGISTRY_URL=http://localhost:8080 \
ORCA_API_KEY=... \
ORCA_E2E_EXPECT_EXECUTION=true \
tests/e2e/core.sh
```
