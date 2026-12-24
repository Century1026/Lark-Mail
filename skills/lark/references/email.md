# Email Management Skill

Read, search, send, reply, and manage emails from Lark Mail via the `lark` CLI using IMAP/SMTP with local caching. Use Lark's native Mail API for scheduled delivery: Lark owns the queue and delivers the email even when the CLI is no longer running.

## Setup

Before using mail commands, IMAP credentials must be configured:

```bash
lark mail setup
```

This will prompt for IMAP credentials. See: https://www.larksuite.com/hc/en-US/articles/378111206512-log-in-to-lark-mail-through-a-third-party-email-client

## Running Commands

Ensure `lark` is in your PATH, or use the full path to the binary. Set the config directory if not using the default:

```bash
lark mail <command>
# Or with explicit config:
LARK_CONFIG_DIR=/path/to/.lark lark mail <command>
```

## Commands Reference

### Check Status
```bash
lark mail status
```

Shows connection status and cache freshness. The `freshness` field indicates how stale the cached data is.

### List Mailboxes
```bash
lark mail list
```

### Sync Emails
Fetch new emails from the server into the local cache:

```bash
# Sync INBOX (default)
lark mail sync

# Sync with more parallel connections (faster for large mailboxes)
lark mail sync --workers 20

# Sync and cache full message bodies for later analysis
lark mail sync --include-bodies

# Sync specific mailbox
lark mail sync --mailbox Sent
```

Flags:
- `--mailbox`, `-m`: Mailbox to sync (default: INBOX)
- `--workers`, `-w`: Number of parallel connections (default: 10)
- `--include-bodies`: Also fetch and cache full RFC822 message bodies. Use when you need body-level analysis or plan to inspect many emails.

**Important**:
- Run sync before searching if you need fresh data
- Sync is resumable - if interrupted, running it again only fetches messages not already cached
- `--include-bodies` is intentionally opt-in because it is slower and stores more local data than header-only sync

### Search Emails
Search the local cache (fast, no network calls):

```bash
# List recent emails
lark mail search

# Filter by sender
lark mail search --from alice@example.com

# Filter by subject
lark mail search --subject "Q4 Report"

# Filter by body text (requires prior sync with --include-bodies)
lark mail search --body "sender authentication"

# Filter by date range
lark mail search --since 2025-01-01 --before 2025-01-15

# Combined filters
lark mail search --from boss@example.com --since 2025-01-01 --limit 10

# Search different mailbox
lark mail search --mailbox Sent
```

### View Email Content
```bash
lark mail show --uid <uid>          # decoded text + to/cc + attachment names
lark mail show --uid <uid> --raw    # also include full raw message
```

**Body search note**:
- `--body` only matches messages whose full RFC822 body was cached via `lark mail sync --include-bodies`
- messages synced without `--include-bodies` remain searchable by sender/subject/date only

The UID is obtained from search results.

### Download as .eml
```bash
lark mail fetch --uid <uid>
lark mail fetch --uid <uid> --output ./emails/
```

### Reply to Email
Reply to an email by UID, automatically setting threading headers:

```bash
# Simple reply
lark mail reply --uid 12345 --body "Thanks for the update"

# Reply with attachment
lark mail reply --uid 12345 --body "Please see attached" --attach report.pdf

# Reply from a different mailbox
lark mail reply --mailbox Archive --uid 12345 --body "Will review"

# Reply with body from file
lark mail reply --uid 12345 --body-file reply.txt --attach video.mp4

# Save reply as draft instead of sending
lark mail reply --uid 12345 --body "Will review" --draft
```

The quoted original is the MIME-parsed text/plain part (falling back to stripped text/html), with base64/quoted-printable and charset decoded; each line is prefixed with `> ` (bare `>` for blank lines).

Flags:
- `--uid`: UID of email to reply to (required)
- `--mailbox`, `-m`: Mailbox containing the email (default: INBOX)
- `--body`: Reply body text
- `--body-file`: Read reply body from file
- `--attach`: File path(s) to attach (can be repeated)
- `--cc`: CC email address(es)
- `--draft`: Save as draft instead of sending

### Send Email
Send a new email via SMTP:

```bash
# Simple send
lark mail send --to user@example.com --subject "Hello" --body "Hi there"

# With CC and attachment
lark mail send --to user@example.com --cc other@example.com --subject "Report" --body "See attached" --attach file.pdf

# Thread a reply manually
lark mail send --to user@example.com --subject "Re: Thread" --body "Reply" --in-reply-to "<msgid@server>"
```

Flags:
- `--to`: Recipient email address(es) (required)
- `--subject`: Email subject
- `--body`: Email body text
- `--body-file`: Read body from file
- `--attach`: File path(s) to attach
- `--cc`: CC email address(es)
- `--in-reply-to`: Message-ID for threading
- `--references`: Message-ID chain for threading
- `--no-signature`: Skip the signature (also on `mail reply`)

### Reply quoting
`mail reply` quotes the original the way mail clients do: the HTML part gets an Outlook-style header (From / Sent / To / Cc / Subject) followed by the original message's own HTML, and the inline images it references (sender signatures, logos, pasted screenshots) are re-attached as multipart/related parts, so the thread renders with its images. The text/plain part keeps a `> ` quote. File attachments of the original are not carried over.

### Signature
`mail send` and `mail reply` append a signature automatically when `$LARK_CONFIG_DIR/signature.html` exists. The message is then sent as HTML + plain text:
- `signature.html`: HTML signature, placed after the body (before the quoted original in replies). Do not include a sign-off in `--body`; the signature carries it.
- `signature.txt`: plain-text version (optional; derived from the HTML if missing)
- `signature-assets/<file>`: images referenced from the HTML as `cid:<file>`, sent inline

`mail draft` does not add the signature.

**Note**: SMTP server is derived from the IMAP host (imap.x.com → smtp.x.com) unless smtp_host/smtp_port are set in mail.json.

### Schedule Email (Native Lark delivery)

Use this when the user explicitly asks to send an email later. Lark owns the
server-side delivery queue, so it is **not** a local timer. The command
requires the `mailsend` OAuth scope group once:

```bash
lark auth login --add --scopes mailsend
```

Use the review-first flow by default: create the native draft, let the user
inspect it in Lark Mail, then schedule that exact `draft_id`. Creating a draft
does not send or schedule it. Before the final `send --confirm` command, show
the user the exact recipients, subject, body, attachments, account, and
scheduled time, then obtain explicit approval. Use an ISO 8601 timestamp with
a timezone offset; Lark requires a time at least five minutes in the future.

```bash
lark mail schedule draft --to rebecca@example.com --subject "PR reference letter" \
  --body "Hi Rebecca, attached is the completed support letter." \
  --attach ./PR_Referee_Letter_YingCongSeah.docx

# After the user has reviewed the native Lark draft and explicitly approved:
lark mail schedule send <draft-id> --at 2026-09-02T15:00:00+08:00 --confirm
```

If the user wants revisions after reviewing a native draft, update that same
draft rather than create a competing copy. It remains unsent and unscheduled:

```bash
lark mail schedule update <draft-id> --to rebecca@example.com \
  --subject "PR reference letter" --body "Revised email body" \
  --attach ./Ying_Cong_Seah_Reference_Letter_for_Rebecca_Li_PR_Application.docx
```

The draft output includes `draft_id` and `reference`; scheduled-send output
includes `scheduled_at` and the Unix `send_time`. To cancel before delivery
(which restores the message to Drafts):

```bash
lark mail schedule cancel <draft-id>
```

For a scheduled reply, pass the original message's `MessageID` as
`--in-reply-to`, and include its Message-ID chain with `--references`. The
native Lark draft retains those headers, so delivery stays in the email thread.
Pass those flags to `schedule draft`, not `schedule send`.

### Save Draft
Save an email as a draft in the Drafts folder:

```bash
lark mail draft --to user@example.com --subject "Hello" --body "Hi there"
lark mail draft --subject "Update" --body-file msg.txt   # --to is optional for drafts
lark mail draft --subject "Update" --body-file msg.txt --html-file msg.html   # HTML + plain-text fallback
lark mail draft --to user@example.com --subject "Re: Thread" --body-file msg.txt --attach file.pdf
```

Flags are the same as `send`.

Use `--html-file` for formatted emails (tables, bold, lists). Keep a plain-text
`--body-file` alongside it as the fallback; both go in a multipart/alternative
message.

### Edit Draft
Replace an existing draft by UID while preserving To/Cc/Bcc/Subject by default:

```bash
lark mail update-draft --uid 12345 --body "Updated body text"
lark mail update-draft --uid 12345 --body-file reply.txt
lark mail edit-draft --uid 12345 --body "Updated body" --subject "Updated subject"
```

Notes:
- This appends a replacement draft, then deletes the old draft.
- Original attachments are not preserved automatically; re-supply them with `--attach`.
- The replacement draft gets a new UID and Message-ID.
- Threading headers (In-Reply-To, References, Thread-Topic, Thread-Index) are copied from the old draft, so reply drafts stay in their thread.

### Delete Email
Flag an email as deleted and expunge:

```bash
lark mail delete --uid 12345
lark mail delete --mailbox Archive --uid 12345
```

### Move Email
Move an email to a different mailbox:

```bash
lark mail move --uid 12345 --dest Archive
lark mail move --mailbox INBOX --uid 12345 --dest Trash
```

## Filter Rules & Folders (Open API)

Unlike the IMAP commands above, `mail filter` and `mail folder` use the Lark
Open API (user token) and require the **`mailrules`** scope group
(`mail:user_mailbox.rule:write`, `mail:user_mailbox.folder:write`):

```bash
lark auth login --add --scopes mailrules
```

### Folders

```bash
lark mail folder list
lark mail folder create --name "3rd-party-alerts" [--parent 0]
lark mail folder delete <folder-id>
```

### Filter rules ("auto filters")

```bash
lark mail filter list
lark mail filter delete <rule-id>

# Move matched senders to a folder
lark mail filter create --name "3rd-party alerts" --folder "3rd-party-alerts" \
  --from googleplay-noreply@google.com --from @email.apple.com

# Forward a sender to a Lark chat and/or email
lark mail filter create --name "WhatsApp alerts" \
  --forward-chat 7341233491117391903 --forward-email invoice-hq@glints.com \
  --from @business.whatsapp.com
```

`create` flags:
- `--name` (required), `--from` (required, repeatable)
- `--from` match operator is chosen per entry for low false positives: a full
  address matches **exactly** (`is`), an `@domain` entry matches by **contains**.
  Multiple `--from` are OR'd (any sender matches).
- Actions (at least one required, combinable): `--folder <id|name>` (move),
  `--forward-email <addr>` (repeatable), `--forward-chat <id>` (repeatable).
- `--stop` sets `ignore_the_rest_of_rules`; `--disable` creates it disabled.

**Action types** (as stored by the API): `1` archive · `2` delete · `3`
mark-read · `4` spam · `9` flag · `10` no-notify · `11` move-to-folder · `12`
forward-email · `13` forward-chat. The published docs claim forwarding is
unsupported, but types 12/13 are honoured in practice. `--forward-chat` takes
the mail-rule chat id (as seen in existing rules), which is a distinct id space
from `im` `oc_` chat ids and is not resolvable via `lark chat get`.

## Output Formats

All commands output JSON.

### mail status Output
```json
{
  "configured": true,
  "host": "imap.larksuite.com",
  "port": 993,
  "username": "user@example.com",
  "connection": "ok",
  "cache": {
    "last_sync": "2025-01-14T10:30:00+08:00",
    "freshness": "15 minutes ago",
    "uidvalidity": 12345,
    "last_uid": 4521
  }
}
```

### mail search Output
```json
{
  "mailbox": "INBOX",
  "last_sync": "2025-01-14T10:30:00+08:00",
  "freshness": "15 minutes ago",
  "total_cached": 1523,
  "results": [
    {
      "uid": 4521,
      "message_id": "<abc123@mail.example.com>",
      "date": "2025-01-14T09:15:00+08:00",
      "from_addr": "alice@example.com",
      "from_name": "Alice",
      "subject": "Q4 Report"
    }
  ],
  "count": 1
}
```

### mail show Output
```json
{
  "uid": 4521,
  "from": {
    "email": "alice@example.com",
    "name": "Alice"
  },
  "subject": "Q4 Report",
  "date": "2025-01-14T09:15:00+08:00",
  "message_id": "<abc123@mail.example.com>",
  "to": "Bob <bob@example.com>",
  "cc": "Carol <carol@example.com>",
  "text": "Hi,\n\nPlease find the Q4 report attached...\n\nBest,\nAlice",
  "attachments": ["Q4_Report.pdf"]
}
```
`mail sync --include-bodies` caches messages without attachments or inline images: it reads the BODYSTRUCTURE and downloads only headers plus readable text/plain and text/html parts; skipped parts keep MIME headers synthesized from BODYSTRUCTURE (so `attachments` still lists file names) with an empty body. Use `mail fetch` to get the full .eml with attachments. `mail show` reads from the local cache first (bodies cached by `mail sync --include-bodies` or a previous `mail show`) and only connects to IMAP on a miss, caching the result; `source` says which (`cache` or `server`). `text` is the decoded text/plain body (stripped HTML as fallback), quoted history included. `attachments` lists real attachment file names (inline images are skipped). Pass `--raw` to also get the full raw RFC822 message as `body` (large: includes base64 attachments); only needed for debugging MIME.

### mail sync Output
```json
{
  "mailbox": "INBOX",
  "new_messages": 5,
  "total_cached": 1523,
  "bodies_cached": 1523,
  "message": "synced 5 new messages"
}
```

## Error Handling

Errors return JSON:
```json
{
  "error": true,
  "code": "ERROR_CODE",
  "message": "Description"
}
```

Common error codes:
- `CONNECTION_ERROR` - IMAP connection failed (check credentials)
- `SCOPE_ERROR` - Missing mail permissions. Run `lark auth login --add --scopes mail`
- `SYNC_ERROR` - Failed to sync emails
- `SEARCH_ERROR` - Cache query failed
- `VALIDATION_ERROR` - Missing required fields (e.g., --uid)
- `IO_ERROR` - File system error

## Required Permissions

This skill requires the `mail` scope group. If you see a `SCOPE_ERROR`, the user needs to add mail permissions:

```bash
lark auth login --add --scopes mail
```

To check current permissions:
```bash
lark auth status
```

## Typical Workflow

1. **Check cache freshness**:
   ```bash
   lark mail status
   ```

2. **Sync if needed** (based on freshness):
   ```bash
   lark mail sync
   ```

3. **Search emails**:
   ```bash
   lark mail search --from boss@example.com --since 2025-01-01
   ```

4. **View email details** using UID from search:
   ```bash
   lark mail show --uid 4521
   ```

5. **Download if needed**:
   ```bash
   lark mail fetch --uid 4521
   ```
