# Contributor gaps at core 5c8791867e70

| Gap | CORE item | Status and module behavior | Evidence |
| --- | --- | --- | --- |
| sms.provider.v1 has no way for texting to say it has filed an inbound picture | CORE-40 (contracts) | Open. PRD 10.2 deletes a staged picture "once texting confirms it's filed or after 30 days". The contract has no operation or event for that confirmation, so the module deletes copies only after `retention_days` (default 30). A proposed contract change is in the PR body; the binding files are not edited. | docs/contracts/sms.provider.v1.md lists only numbers, send and media, and the events message.received and message.status. |
| A module can't learn the firm's public web address | CORE-07 (inbound webhooks) | Open. PRD 10.2 has the settings page show the inbound webhook address. The core serves the hook at `/hooks/texting-telnyx/telnyx` under its own address, but no setting or API a module can read gives that address, and the frame proxy sends no forwarded host. The setup tab shows the path, with an example, and says to put the firm's Togavsu address in front of it. | `GET /api/v1/settings/{key}` has no core address key at this revision; `firm.website` is the firm's own site, not Togavsu's. |

## Notes for reviewers

- **Where settings are saved.** PRD 10.3 grants `contracts:provide`, `files:read` and `settings:read` only, so
  the module can't write its own settings (`module_settings:write` is not in the manifest). The admin enters the
  API key, profile id and public key in the core's Admin, Modules, Telnyx texting, Settings form, which keeps
  the key sealed and shows it only as redacted. The setup tab is read-only and says where to change each value.
- **Inbound media hosts.** Telnyx's MMS reference serves inbound pictures from media.telnyx.com. The manifest
  lists two network hosts, api.telnyx.com (numbers and sends) and media.telnyx.com (inbound pictures), where
  PRD 10.3 names only api.telnyx.com. The module fetches a picture only over HTTPS on port 443 from one of those
  two hosts, never sends the API key with it, and refuses a redirect to any other host. A link on any other host
  is marked expired. The tests use this allowlist as shipped: the Telnyx fake serves pictures as
  https://media.telnyx.com/... and its client sends that one host to the fake.
- **Ed25519 webhook check.** The kit has `VerifyProviderHMAC` for HMAC providers and nothing for Ed25519. The
  module checks Telnyx's signature with Go's standard crypto/ed25519 in internal/telnyx. A kit helper would let
  other Ed25519 providers share it; nothing is held back for it.
- **10DLC refusal at send time.** sms.provider.v1 sends a carrier refusal that comes after Telnyx accepts the
  text as message.status `failed`. When Telnyx refuses at the POST itself, the send answers `invalid_input` with
  the same plain words, and the module never sends it again.
