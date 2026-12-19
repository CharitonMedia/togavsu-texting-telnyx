# Telnyx texting module specification

Module id `texting-telnyx`, repository CharitonMedia/togavsu-texting-telnyx. This is this module's part of the Togavsu features PRD, batch 3, copied unchanged: section 10 in full, then the parts of sections 2 and 3 that apply to this module. Where this file and any other source differ, this file wins.

## 10. Telnyx texting (texting-telnyx)

### 10.1 Purpose

A carrier-direct texting provider for firms that don't use Zoom Phone, or that want texting on a different number. Telnyx is the default carrier-direct choice. Reason: Telnyx sells business texting directly at published per-message prices, and signs its webhooks with Ed25519, so the module checks them with a public key and holds no shared secret for inbound.

### 10.2 Behavior

- **Settings:** API key (secret), messaging profile id, and the Telnyx webhook public key. The settings page shows the inbound webhook address to paste into the messaging profile.
- **Numbers:** the messaging profile's phone numbers from the Telnyx API.
- **Send:** POST /v2/messages with from, to, text and media_urls (the share links), plus the messaging profile id.
- **Inbound and status:** Telnyx webhooks message.received, message.sent and message.finalized arrive at /m/texting-telnyx/hooks/telnyx, are checked against the telnyx-signature-ed25519 and telnyx-timestamp headers (refused when the timestamp is more than 5 minutes off), stored in the module's inbox table, and processed every 15 seconds into message.received and message.status, with Telnyx's reported cost.
- **Media:** Telnyx media links expire, so the processor fetches each inbound file into its own staging when the webhook arrives and serves it to texting through the media operation, then deletes it once texting confirms it's filed or after 30 days.
- **Registration:** a 10DLC refusal from Telnyx is passed through in plain words, the same as Zoom's.

### 10.3 Manifest

id texting-telnyx, name "Telnyx texting", version 1.0.0, author Chariton Media, license "Same as Togavsu", price Included, network host api.telnyx.com, inbound webhook /hooks/telnyx, scopes contracts:provide, files:read, settings:read, provides sms.provider.v1.

### 10.4 Acceptance

- **MOD-TEL-01** Against the Telnyx fake, a correctly signed message.received becomes one message.received event; a wrong signature or a timestamp 6 minutes old is refused and stored nowhere.
- **MOD-TEL-02** send posts one message with the media link and the profile id, and message.finalized becomes message.status delivered with the fake's cost.
- **MOD-TEL-03** An inbound picture is fetched when the webhook arrives and served through media after the fake's link has expired.
- **MOD-TEL-04** No table, log, page or response holds the API key.


---

The parts of sections 2 and 3 below apply to this module. They are copied unchanged; bullets that cover only the core or other modules are left out.

## 2. Fixed decisions (the parts that apply)

- **Repos.** Core work lands in CharitonMedia/togavsu. Module work lands in CharitonMedia/togavsu-documents, togavsu-lawpay-docuseal, togavsu-client-portal and togavsu-phone-zoom. Two new repos are made from the batch 2 module repo layout and CI: CharitonMedia/togavsu-texting and CharitonMedia/togavsu-texting-telnyx. Images publish to ghcr.io/charitonmedia/togavsu-{id}.
- **Versions.** Each upgraded module takes the next minor version after the one on its main branch when its lane starts, because every change here is additive and old callers keep working. texting and texting-telnyx start at 1.0.0. Author Chariton Media. Price free, license "Same as Togavsu".
- **Public kit only.** Every module change is built only from the public kit (pkg/modulekit, cmd/togavsu-module, pkg/modulekit/coretest), the public API and the docs. A gap goes into docs/modules/CONTRIBUTOR-GAPS.md and gets fixed in the core, never worked around inside a module.
- **Self-contained modules.** No module reads core tables. Each keeps its own schema, mod_{id} with hyphens as underscores, links to core records by id, and stores every file as a core file record. Modules reach each other only through core-brokered service contracts (CORE-31), never by calling another module's address.
- **Access comes from the core.** Roles, attorney-only rules and client scope are decided in the core's service layer for every page, API call, MCP tool, module call, sync push and text. Every signed-in staff, attorney and admin user reaches every matter; a client reaches only their matters' shared items.
- **No legal rule is hard-coded.** Where a choice depends on a state's rules or a firm's practice (where installment money goes, whether a reconciliation can be signed with a difference, who signs off, whether consent must be recorded before a first text), it's a firm setting with a stated default, and the attorney or admin chooses. Patrick's words, Dec 7, 2026: "just leave it as an option - every state is different. We give the attorney options and choices."
- **Provider choice is a firm setting.** The texting carrier is picked on the texting module's settings page from the provider modules installed. Calendar accounts and the DocuSeal edition are admin settings.
- **The admin page holds everything a firm might change.** Every tunable in this batch is a setting in the core's settings registry (core features) or a module setting checked by settings.CheckModule (modules), with a label, help text and the default named here. Limits an outside service fixes stay constants.
- **Endpoints for agents.** Every action on every new screen is also an /api/v1 endpoint (core) or an /m/{id}/api/ endpoint (modules) and an MCP tool where the core's MCP covers that area. Core endpoints are added to the OpenAPI spec and docs/api. Modules serve /m/{id}/api/openapi.json and list their endpoints in their help guide.
- **Credentials at runtime only.** LawPay keys, Google service account keys, Microsoft app secrets, DocuSeal tokens, Zoom and Telnyx keys are entered by the firm admin at runtime and held in the core's sealed secret store or as secret settings. None appears in a table other than the secret store, a log, a page, an event or a response. The build creates no service credential and never touches client data.
- **Outside services are faked in every test.** No test, CI job or default setting reaches LawPay, Google, Microsoft, DocuSeal, Zoom, Telnyx or a bank. Each fake is built from the service's published API reference and serves only test hosts.
- **Time.** Every stored time is timestamptz. Provider timestamps pass through as ISO strings. Date-only values stay dates. "Today" is computed in the firm's time zone.
- **Release stays private.** Images and packages stay private and nothing is published until Patrick says so.

## 3. Sources and precedence (the parts that apply)

- **This PRD.** It wins over every other source on what it states.
- **Core PRD** (togavsu-core-prd.md), docs/payments/lawpay.md, docs/modules/CORE-CHANGES.md, MODULE-KIT.md and CONTRIBUTOR-GAPS.md on main.
- **Batch 1 and batch 2 PRDs** (togavsu-initial-modules-prd.md, togavsu-modules-batch2-prd.md) for every shared rule this PRD doesn't restate, and the batch 2 contract rules in togavsu-phone docs/contracts/README.md for every new contract.
- **Unified's working code** on Render-1 at /mnt/claude-workspace/nolan-pms/nolan-pms-unified, for the behavior each feature copies:
  - texting: the Zoom webhook receiver (x-zm-signature check, inbox table, 15-second processor, matcher) and the Zoom Phone SMS plan behind the empty zoom_sms_messages table
- **Vendor API references:** 8am (LawPay) at api.8am.com, Google Calendar API v3, Microsoft Graph v1.0 calendar and subscription APIs, DocuSeal's API reference, Zoom Phone API and webhooks, Telnyx Messaging API v2.

Criterion ids: CU3 for core update 3, PLN for payment plans and autopay, CAL for calendar sync, TRC for trust reconciliation, MOD-TXT for texting, MOD-ZSM for Zoom texting, MOD-TEL for Telnyx, MOD-SIG for signing, MOD-TPL for conditional templates, MOD-CPT for the client portal changes. Shared and cross-feature criteria are B3-ALL and B3-INT.

---

## Module notes (not part of the PRD)

These record how the module answers where sms.provider.v1 and the PRD leave the choice open.

- **A send whose answer was lost.** When Telnyx may have taken a text but its answer never came back (the connection dropped after the request left, Telnyx answered 5xx or an unreadable body, or the module couldn't save its receipt), the send answers `unavailable` with "Telnyx may have taken this text, but its answer didn't come back. It won't be sent again for this request." The receipt is kept for the sender and `request_id`, so every repeat gets the same answer and nothing is posted again. If Telnyx did take the text, its message.sent and message.finalized webhooks still become message.status events. A send Telnyx refused, or one whose connection was never made, keeps no receipt, so the consumer may try the same `request_id` again.
- **A 10DLC refusal at send time.** sms.provider.v1 sends a carrier refusal that comes after Telnyx accepts a text as message.status `failed`. When Telnyx refuses the text at POST /v2/messages itself (Telnyx error 40010, or "10DLC" in its words), the send answers `invalid_input` with the plain words "Telnyx hasn't approved texting for this number yet. Finish its 10DLC business texting registration in Telnyx, then send the text again. Telnyx said: ...". The contract has no code of its own for this: `unavailable` means safe to retry, which a refusal isn't, and `not_allowed` is about the viewer's access. The module never sends the text again on its own.
