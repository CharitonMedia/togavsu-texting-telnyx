# Telnyx texting

A Togavsu marketplace module (`texting-telnyx`) that carries the texting module's texts through Telnyx. It
provides the sms.provider.v1 contract: the messaging profile's numbers, sending a text with pictures, and the
pictures clients send in. Inbound texts and delivery reports reach the texting module as message.received and
message.status events, with Telnyx's reported cost.

- docs/SPEC.md is what the module must do (PRD batch 3, section 10).
- docs/contracts/ holds the contract it provides.
- AGENTS.md is how to build it.
- CONTRIBUTOR-GAPS.md lists what the core doesn't offer yet.

## How it works

Telnyx posts webhooks to the firm's Togavsu web address followed by `/hooks/texting-telnyx/telnyx`. The core
passes each one to the module, which checks its Ed25519 signature with the webhook public key from the Telnyx
portal and refuses it when the signature is wrong or the timestamp is more than 5 minutes off. A webhook that
passes is stored in the module's inbox before Telnyx gets its answer. The worker works the inbox every 15
seconds, and at once when a webhook comes in, so the pictures a client sends are copied before Telnyx's links
expire.

## Pictures clients send

The texting module gets each picture through the media operation. The module keeps its copy until the texting
module calls media_filed for that picture, which it does only once it has saved the bytes, on a matter or in its
own staging. Until then every media call answers with the file, a repeat of the same request id included, so an
answer lost on the way or refused by the core never loses the picture. If media_filed never comes, the copy is
deleted after Days to keep webhooks and picture copies (default 30). After either, media answers `expired`.
media_filed answers ok for a picture it doesn't know, one already confirmed and one already deleted, so the
texting module can repeat it until it gets an answer.

A picture is answered `too_large` when the whole answer, the file in base64 inside the JSON envelope, is bigger
than the core's `modules.contract_call_max_bytes` setting, because that is what the core measures. A file just
under the setting is still too large once it is encoded.

Sending posts one message to Telnyx with the messaging profile id and the core's file share links as
`media_urls`. The module never reads a share link itself: Telnyx reads each one to get the file, as
sms.provider.v1 says for this provider. The module never stores, logs or returns a link. A send is never
repeated on its own: a repeated request id answers the first result, and a 10DLC refusal comes back in
plain words.

## Carrier records

Every text keeps Telnyx's own transmission data, so the firm can show where a text came from and when.
message.received and message.status carry a `carrier_record`: the bytes of Telnyx's webhook, its
`telnyx-signature-ed25519` and `telnyx-timestamp` headers, content-type, date and request id, the time the
module received it, and `signature_verified` true because the module checked the signature on the original
bytes. A send's result carries Telnyx's answer the same way, marked `api_response`. No other header is kept, so
an authorization header or cookie never goes out. message.status also carries `status_at`, Telnyx's time for
that status, or the time the webhook arrived when Telnyx gives none.

Before a record is made, the module replaces every value that could open a file with `[removed]`, in place, and
leaves every other byte as Telnyx sent it. That covers:

- each media url in `media`, in Telnyx's answer to a send (`data.media[N].url`) and in every message webhook
  (`data.payload.media[N].url`): an inbound picture's presigned link or an outbound text's share link;
- any value that holds one of the send's share links;
- any value that holds a core file share link, an address whose path holds `/share/f/`
  (`https://<firm host>/share/f/<token>`, with no query string), anywhere in the body, even when the module
  wasn't given the send's links, as with every webhook; escaped forms count, since each value is read decoded;
- any value about an error (under `errors`, `detail` or `title`) that holds a web address, since Telnyx repeats
  a link it couldn't fetch there;
- any web address with a query string anywhere in the body except the message text, which is how a signed URL
  carries its signature.

The message text (`data.payload.text` in a webhook, `data.text` in a send's answer) holds the words a person
typed, so it follows its own rule: the whole value becomes `[removed]` only when it holds a share link.
Otherwise the words stay as written, even a link with a query string such as a maps link a client texts in,
since that isn't a carrier media address or a share link.

`payload_sha256` is the SHA-256 of the bytes as received, before anything was removed, and `redacted` lists the
JSON path of each value removed, such as `data.payload.media[0].url`, or `[]` when nothing was. Because of the
removal, the stored bytes won't verify against Telnyx's signature when anything was removed; the signature
check on the original bytes, the hash and the list are what prove the original.

The record is null in two cases, and the module log says why without the body: the body is over 256 KiB, or it
isn't JSON the module can read, so its media addresses can't be found. A record waits in the module, already
redacted, only until its event goes out.

## Settings

An admin enters these in Admin, Modules, Telnyx texting, Settings. The setup tab shows them and the inbound
webhook path.

- Telnyx API key (kept sealed in the core)
- Messaging profile id
- Telnyx webhook public key
- How often to work the inbox, in seconds (default 15)
- Days to keep webhooks and picture copies (default 30)

## Running the tests

The acceptance suite needs Postgres: set `TOGAVSU_TEST_DATABASE_URL` to a superuser URL, then run
`go test -race -p 1 ./...`. No test reaches Telnyx.
