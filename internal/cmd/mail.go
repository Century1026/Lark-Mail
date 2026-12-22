package cmd

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/yjwong/lark-cli/internal/mail"
	"github.com/yjwong/lark-cli/internal/output"
)

var mailCmd = &cobra.Command{
	Use:   "mail",
	Short: "Email commands (IMAP)",
	Long:  "Read and search emails via IMAP with local caching",
	PersistentPreRun: func(cmd *cobra.Command, args []string) {
		// local patch: IMAP mail does not need Lark OAuth
	},
}

// --- mail setup ---

var mailSetupCmd = &cobra.Command{
	Use:   "setup",
	Short: "Configure IMAP credentials",
	Long: `Configure IMAP credentials for accessing Lark Mail.

See: https://www.larksuite.com/hc/en-US/articles/378111206512-log-in-to-lark-mail-through-a-third-party-email-client

To get your IMAP credentials:
1. Open Lark on desktop or web
2. Go to Mail > Settings (gear icon) > Mail settings
3. Select "Third-party email client"
4. Enable IMAP and generate a dedicated password

This command will prompt for:
- IMAP server host (e.g., imap.larksuite.com)
- Port (usually 993 for SSL)
- Username (your Lark email address)
- Password (dedicated password from step 4)`,
	Run: func(cmd *cobra.Command, args []string) {
		reader := bufio.NewReader(os.Stdin)

		fmt.Println("Lark Mail IMAP Setup")
		fmt.Println("====================")
		fmt.Println()
		fmt.Println("See: https://www.larksuite.com/hc/en-US/articles/378111206512")
		fmt.Println()
		fmt.Println("To get your IMAP credentials:")
		fmt.Println("1. Open Lark on desktop or web")
		fmt.Println("2. Go to Mail > Settings (gear icon) > Mail settings")
		fmt.Println("3. Select \"Third-party email client\"")
		fmt.Println("4. Enable IMAP and generate a dedicated password")
		fmt.Println()

		creds := &mail.Credentials{
			UseSSL: true,
		}

		// Host
		fmt.Print("IMAP Host [imap.larksuite.com]: ")
		host, _ := reader.ReadString('\n')
		host = strings.TrimSpace(host)
		if host == "" {
			host = "imap.larksuite.com"
		}
		creds.Host = host

		// Port
		fmt.Print("IMAP Port [993]: ")
		portStr, _ := reader.ReadString('\n')
		portStr = strings.TrimSpace(portStr)
		if portStr == "" {
			creds.Port = 993
		} else {
			port, err := strconv.Atoi(portStr)
			if err != nil {
				output.Fatalf("VALIDATION_ERROR", "invalid port: %s", portStr)
			}
			creds.Port = port
		}

		// SSL
		fmt.Print("Use SSL? [Y/n]: ")
		sslStr, _ := reader.ReadString('\n')
		sslStr = strings.TrimSpace(strings.ToLower(sslStr))
		creds.UseSSL = sslStr != "n" && sslStr != "no"

		// Username
		fmt.Print("Username (email address): ")
		username, _ := reader.ReadString('\n')
		username = strings.TrimSpace(username)
		if username == "" {
			output.Fatalf("VALIDATION_ERROR", "username is required")
		}
		creds.Username = username

		// Password
		fmt.Print("Password (app-specific password): ")
		password, _ := reader.ReadString('\n')
		password = strings.TrimSpace(password)
		if password == "" {
			output.Fatalf("VALIDATION_ERROR", "password is required")
		}
		creds.Password = password

		// Test connection
		fmt.Println()
		fmt.Print("Testing connection... ")

		if err := mail.TestConnection(creds); err != nil {
			fmt.Println("FAILED")
			output.Fatal("CONNECTION_ERROR", err)
		}
		fmt.Println("OK")

		// Save credentials
		if err := mail.SaveCredentials(creds); err != nil {
			output.Fatal("SAVE_ERROR", err)
		}

		fmt.Println()
		fmt.Println("Credentials saved successfully!")
		fmt.Println("Run 'lark mail sync' to fetch your emails.")

		output.JSON(map[string]interface{}{
			"success": true,
			"message": "IMAP credentials configured successfully",
		})
	},
}

// --- mail status ---

var mailStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "Show mail configuration and cache status",
	Run: func(cmd *cobra.Command, args []string) {
		result := map[string]interface{}{
			"configured": mail.HasCredentials(),
		}

		if mail.HasCredentials() {
			creds, err := mail.LoadCredentials()
			if err == nil {
				result["host"] = creds.Host
				result["port"] = creds.Port
				result["username"] = creds.Username
				result["use_ssl"] = creds.UseSSL
			}

			// Test connection
			if err := mail.TestConnection(creds); err != nil {
				result["connection"] = "failed"
				result["connection_error"] = err.Error()
			} else {
				result["connection"] = "ok"
			}
		}

		// Cache status
		cache, err := mail.OpenCache()
		if err == nil {
			defer cache.Close()

			// Get INBOX state as default
			state, _ := cache.GetMailboxState("INBOX")
			if state != nil {
				result["cache"] = map[string]interface{}{
					"last_sync":   state.LastSync.Format(time.RFC3339),
					"freshness":   formatFreshness(state.LastSync),
					"uidvalidity": state.UIDValidity,
					"last_uid":    state.LastUID,
				}
			} else {
				result["cache"] = map[string]interface{}{
					"last_sync": nil,
					"freshness": "never synced",
				}
			}
		}

		output.JSON(result)
	},
}

// --- mail list ---

var mailListCmd = &cobra.Command{
	Use:   "list",
	Short: "List mailboxes/folders",
	Run: func(cmd *cobra.Command, args []string) {
		client, err := mail.Connect()
		if err != nil {
			output.Fatal("CONNECTION_ERROR", err)
		}
		defer client.Close()

		mailboxes, err := client.ListMailboxes()
		if err != nil {
			output.Fatal("IMAP_ERROR", err)
		}

		output.JSON(map[string]interface{}{
			"mailboxes": mailboxes,
			"count":     len(mailboxes),
		})
	},
}

// --- mail sync ---

var (
	mailSyncMailbox string
	mailSyncWorkers int
	mailSyncBodies  bool
	mailSyncSince   string
)

var mailSyncCmd = &cobra.Command{
	Use:   "sync",
	Short: "Sync emails from server to local cache",
	Long: `Fetch new emails from the IMAP server and store metadata in the local cache.

On first sync, fetches all email headers using parallel connections for speed.
On subsequent syncs, only fetches new messages.
The cache is used for fast local searching with 'lark mail search'.

Examples:
  lark mail sync
  lark mail sync --workers 20
  lark mail sync --include-bodies`,
	Run: func(cmd *cobra.Command, args []string) {
		opts := &mail.SyncOptions{
			Workers:       mailSyncWorkers,
			IncludeBodies: mailSyncBodies,
			Progress:      os.Stderr,
		}

		if mailSyncSince != "" {
			t, err := time.Parse("2006-01-02", mailSyncSince)
			if err != nil {
				output.Fatal("VALIDATION_ERROR", fmt.Errorf("invalid --since date %q: expected YYYY-MM-DD", mailSyncSince))
			}
			opts.BodiesSince = &t
		}

		result, err := mail.Sync(mailSyncMailbox, opts)
		if err != nil {
			output.Fatal("SYNC_ERROR", err)
		}

		output.JSON(result)
	},
}

// --- mail search ---

var (
	mailSearchMailbox string
	mailSearchFrom    string
	mailSearchSubject string
	mailSearchBody    string
	mailSearchSince   string
	mailSearchBefore  string
	mailSearchLimit   int
)

var mailSearchCmd = &cobra.Command{
	Use:   "search",
	Short: "Search emails in local cache",
	Long: `Search cached email metadata locally (no network calls).

The search uses the local cache which is updated by 'lark mail sync'.
Body search requires syncing with '--include-bodies' first.
Results include cache freshness information so you know if data is stale.

Examples:
  lark mail search
  lark mail search --from alice@example.com
  lark mail search --subject "Q4 Report" --since 2025-01-01
  lark mail search --body "sender authentication"
  lark mail search --mailbox INBOX --limit 20`,
	Run: func(cmd *cobra.Command, args []string) {
		opts, err := mail.ParseSearchOptions(
			mailSearchFrom, mailSearchSubject, mailSearchBody,
			mailSearchSince, mailSearchBefore,
			mailSearchLimit,
		)
		if err != nil {
			output.Fatal("VALIDATION_ERROR", err)
		}

		result, err := mail.Search(mailSearchMailbox, opts)
		if err != nil {
			output.Fatal("SEARCH_ERROR", err)
		}

		output.JSON(result)
	},
}

// --- mail show ---

var (
	mailShowMailbox string
	mailShowUID     uint32
	mailShowRaw     bool
)

var mailShowCmd = &cobra.Command{
	Use:   "show",
	Short: "Show email content",
	Long: `Fetch and display the full content of an email by UID.

The UID can be obtained from search results.

By default only the decoded text body, To/Cc and attachment file names are
returned. Use --raw to also get the full raw message.

Examples:
  lark mail show --uid 12345
  lark mail show --uid 12345 --raw
  lark mail show --mailbox INBOX --uid 12345`,
	Run: func(cmd *cobra.Command, args []string) {
		if mailShowUID == 0 {
			output.Fatalf("VALIDATION_ERROR", "--uid is required")
		}

		var body []byte
		var envelope *mail.Envelope
		source := "server"

		// Prefer the local cache (filled by `mail sync --include-bodies`).
		cache, cacheErr := mail.OpenCache()
		if cacheErr == nil {
			defer cache.Close()
			if cached, err := cache.GetMessageBody(mailShowMailbox, mailShowUID); err == nil && cached != nil && len(cached.Body) > 0 {
				body = cached.Body
				source = "cache"
				if env, err := cache.GetEnvelope(mailShowMailbox, mailShowUID); err == nil && env != nil {
					envelope = &mail.Envelope{
						UID:       mail.UID(env.UID),
						MessageID: env.MessageID,
						Date:      env.Date.Unix(),
						FromAddr:  env.FromAddr,
						FromName:  env.FromName,
						Subject:   env.Subject,
					}
				}
			}
		}

		if body == nil {
			client, err := mail.Connect()
			if err != nil {
				output.Fatal("CONNECTION_ERROR", err)
			}
			defer client.Close()

			if _, err = client.SelectMailbox(mailShowMailbox); err != nil {
				output.Fatal("IMAP_ERROR", err)
			}

			body, envelope, err = client.FetchMessage(mail.UID(mailShowUID))
			if err != nil {
				output.Fatal("IMAP_ERROR", err)
			}
			if cacheErr == nil && len(body) > 0 {
				_ = cache.UpsertMessageBody(mailShowMailbox, mailShowUID, body)
			}
		}

		parsed := mail.ParseMessage(body)
		result := map[string]interface{}{
			"uid":    mailShowUID,
			"text":   parsed.Text,
			"source": source,
		}
		if parsed.To != "" {
			result["to"] = parsed.To
		}
		if parsed.Cc != "" {
			result["cc"] = parsed.Cc
		}
		if len(parsed.Attachments) > 0 {
			result["attachments"] = parsed.Attachments
		}
		if mailShowRaw {
			result["body"] = string(body)
		}

		if envelope != nil {
			result["from"] = map[string]string{
				"email": envelope.FromAddr,
				"name":  envelope.FromName,
			}
			result["subject"] = envelope.Subject
			result["date"] = time.Unix(envelope.Date, 0).Format(time.RFC3339)
			result["message_id"] = envelope.MessageID
		}

		output.JSON(result)
	},
}

// --- mail fetch ---

var (
	mailFetchMailbox string
	mailFetchUID     uint32
	mailFetchOutput  string
)

var mailFetchCmd = &cobra.Command{
	Use:   "fetch",
	Short: "Download email as .eml file",
	Long: `Fetch an email by UID and save it as a .eml file.

Examples:
  lark mail fetch --uid 12345
  lark mail fetch --uid 12345 -o /path/to/output/`,
	Run: func(cmd *cobra.Command, args []string) {
		if mailFetchUID == 0 {
			output.Fatalf("VALIDATION_ERROR", "--uid is required")
		}

		client, err := mail.Connect()
		if err != nil {
			output.Fatal("CONNECTION_ERROR", err)
		}
		defer client.Close()

		_, err = client.SelectMailbox(mailFetchMailbox)
		if err != nil {
			output.Fatal("IMAP_ERROR", err)
		}

		body, envelope, err := client.FetchMessage(mail.UID(mailFetchUID))
		if err != nil {
			output.Fatal("IMAP_ERROR", err)
		}

		// Build filename
		date := time.Now().Format("2006-01-02")
		subject := "email"
		if envelope != nil {
			if envelope.Date != 0 {
				date = time.Unix(envelope.Date, 0).Format("2006-01-02")
			}
			if envelope.Subject != "" {
				subject = sanitizeFilename(envelope.Subject)
				if len(subject) > 60 {
					subject = subject[:60]
				}
			}
		}

		filename := fmt.Sprintf("%s %s.eml", date, subject)
		outpath := filepath.Join(mailFetchOutput, filename)

		if err := os.MkdirAll(mailFetchOutput, 0755); err != nil {
			output.Fatal("IO_ERROR", err)
		}

		if err := os.WriteFile(outpath, body, 0644); err != nil {
			output.Fatal("IO_ERROR", err)
		}

		output.JSON(map[string]interface{}{
			"success":  true,
			"uid":      mailFetchUID,
			"filename": filename,
			"path":     outpath,
			"size":     len(body),
		})
	},
}

func sanitizeFilename(s string) string {
	replacer := strings.NewReplacer(
		"/", "-",
		"\\", "-",
		":", "-",
		"*", "",
		"?", "",
		"\"", "",
		"<", "",
		">", "",
		"|", "",
		"\n", " ",
		"\r", "",
	)
	return strings.TrimSpace(replacer.Replace(s))
}

func formatFreshness(t time.Time) string {
	if t.IsZero() {
		return "never synced"
	}

	d := time.Since(t)

	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		mins := int(d.Minutes())
		if mins == 1 {
			return "1 minute ago"
		}
		return fmt.Sprintf("%d minutes ago", mins)
	case d < 24*time.Hour:
		hours := int(d.Hours())
		if hours == 1 {
			return "1 hour ago"
		}
		return fmt.Sprintf("%d hours ago", hours)
	default:
		days := int(d.Hours() / 24)
		if days == 1 {
			return "1 day ago"
		}
		return fmt.Sprintf("%d days ago", days)
	}
}

// --- mail send ---

var (
	mailSendTo          []string
	mailSendCC          []string
	mailSendSubject     string
	mailSendBody        string
	mailSendBodyFile    string
	mailSendInReplyTo   string
	mailSendReferences  []string
	mailSendAttachments []string
	mailSendNoSignature bool
)

var mailSendCmd = &cobra.Command{
	Use:   "send",
	Short: "Send an email via SMTP",
	Long: `Send an email via SMTP using stored credentials.

The SMTP server is derived from the IMAP host (imap.x.com -> smtp.x.com) unless
smtp_host/smtp_port are set in mail.json. Uses the same username/password as IMAP.

Examples:
  lark mail send --to user@example.com --subject "Hello" --body "Hi there"
  lark mail send --to user@example.com --cc other@example.com --subject "Re: Thread" --body-file msg.txt --attach file.pdf
  lark mail send --to user@example.com --subject "Re: Old Thread" --body "Reply" --in-reply-to "<msgid@server>" --attach video.mp4`,
	Run: func(cmd *cobra.Command, args []string) {
		if len(mailSendTo) == 0 {
			output.Fatalf("VALIDATION_ERROR", "--to is required")
		}
		if mailSendSubject == "" {
			output.Fatalf("VALIDATION_ERROR", "--subject is required")
		}

		body := mailSendBody
		if mailSendBodyFile != "" {
			data, err := os.ReadFile(mailSendBodyFile)
			if err != nil {
				output.Fatal("IO_ERROR", fmt.Errorf("reading body file: %w", err))
			}
			body = string(data)
		}
		if body == "" {
			output.Fatalf("VALIDATION_ERROR", "--body or --body-file is required")
		}

		opts := &mail.SendOptions{
			To:          mailSendTo,
			CC:          mailSendCC,
			Subject:     mailSendSubject,
			Body:        body,
			InReplyTo:   mailSendInReplyTo,
			References:  mailSendReferences,
			Attachments: mailSendAttachments,
		}
		if !mailSendNoSignature {
			applySignature(opts, body, "")
		}

		result, err := mail.Send(opts)
		if err != nil {
			output.Fatal("SEND_ERROR", err)
		}

		output.JSON(result)
	},
}

// --- mail delete ---

var (
	mailDeleteMailbox string
	mailDeleteUID     uint32
)

var mailDeleteCmd = &cobra.Command{
	Use:   "delete",
	Short: "Delete an email by UID",
	Long: `Flag an email as \Deleted and expunge it.

Examples:
  lark mail delete --uid 12345
  lark mail delete --mailbox Archive --uid 12345`,
	Run: func(cmd *cobra.Command, args []string) {
		if mailDeleteUID == 0 {
			output.Fatalf("VALIDATION_ERROR", "--uid is required")
		}

		client, err := mail.Connect()
		if err != nil {
			output.Fatal("CONNECTION_ERROR", err)
		}
		defer client.Close()

		_, err = client.SelectMailbox(mailDeleteMailbox)
		if err != nil {
			output.Fatal("IMAP_ERROR", err)
		}

		if err := client.DeleteMessage(mail.UID(mailDeleteUID)); err != nil {
			output.Fatal("IMAP_ERROR", err)
		}

		output.JSON(map[string]interface{}{
			"success": true,
			"message": "message deleted",
			"uid":     mailDeleteUID,
			"mailbox": mailDeleteMailbox,
		})
	},
}

// --- mail move ---

var (
	mailMoveMailbox string
	mailMoveUID     uint32
	mailMoveDest    string
)

var mailMoveCmd = &cobra.Command{
	Use:   "move",
	Short: "Move an email to another mailbox",
	Long: `Move an email by UID to a different mailbox/folder.

Examples:
  lark mail move --uid 12345 --dest Archive
  lark mail move --mailbox INBOX --uid 12345 --dest Trash`,
	Run: func(cmd *cobra.Command, args []string) {
		if mailMoveUID == 0 {
			output.Fatalf("VALIDATION_ERROR", "--uid is required")
		}
		if mailMoveDest == "" {
			output.Fatalf("VALIDATION_ERROR", "--dest is required")
		}

		client, err := mail.Connect()
		if err != nil {
			output.Fatal("CONNECTION_ERROR", err)
		}
		defer client.Close()

		_, err = client.SelectMailbox(mailMoveMailbox)
		if err != nil {
			output.Fatal("IMAP_ERROR", err)
		}

		if err := client.MoveMessage(mail.UID(mailMoveUID), mailMoveDest); err != nil {
			output.Fatal("IMAP_ERROR", err)
		}

		output.JSON(map[string]interface{}{
			"success": true,
			"message": fmt.Sprintf("message moved to %s", mailMoveDest),
			"uid":     mailMoveUID,
			"from":    mailMoveMailbox,
			"to":      mailMoveDest,
		})
	},
}

// --- mail reply ---

var (
	mailReplyMailbox     string
	mailReplyUID         uint32
	mailReplyBody        string
	mailReplyBodyFile    string
	mailReplyCC          []string
	mailReplyAttachments []string
	mailReplyAsDraft     bool
	mailReplyNoSignature bool
)

// applySignature appends the configured signature (signature.html in the
// config dir) to an outgoing message. Without one, the message is unchanged.
func applySignature(opts *mail.SendOptions, text, quoted string) {
	sig, err := mail.LoadSignature()
	if err != nil {
		output.Fatal("SIGNATURE_ERROR", err)
	}
	if sig != nil {
		sig.Apply(opts, text, quoted, "")
	}
}

var mailReplyCmd = &cobra.Command{
	Use:   "reply",
	Short: "Reply to an email by UID",
	Long: `Reply to an email, automatically setting threading headers (In-Reply-To, References, Subject).

By default sends the reply via SMTP. Use --draft to save as a draft instead.

Examples:
  lark mail reply --uid 12345 --body "Thanks for the update"
  lark mail reply --mailbox Archive --uid 12345 --body-file reply.txt --attach report.pdf
  lark mail reply --uid 12345 --body "Will review" --draft`,
	Run: func(cmd *cobra.Command, args []string) {
		if mailReplyUID == 0 {
			output.Fatalf("VALIDATION_ERROR", "--uid is required")
		}

		body := mailReplyBody
		if mailReplyBodyFile != "" {
			data, err := os.ReadFile(mailReplyBodyFile)
			if err != nil {
				output.Fatal("IO_ERROR", fmt.Errorf("reading body file: %w", err))
			}
			body = string(data)
		}
		if body == "" {
			output.Fatalf("VALIDATION_ERROR", "--body or --body-file is required")
		}

		// Connect and fetch threading info + body from the original message
		client, err := mail.Connect()
		if err != nil {
			output.Fatal("CONNECTION_ERROR", err)
		}

		_, err = client.SelectMailbox(mailReplyMailbox)
		if err != nil {
			client.Close()
			output.Fatal("IMAP_ERROR", err)
		}

		msgID, refs, subject, fromAddr, err := client.FetchThreadingInfo(mail.UID(mailReplyUID))
		if err != nil {
			client.Close()
			output.Fatal("IMAP_ERROR", err)
		}

		// Fetch original message body for quoting
		origBody, origEnvelope, err := client.FetchMessage(mail.UID(mailReplyUID))
		client.Close()
		if err != nil {
			output.Fatal("IMAP_ERROR", err)
		}

		// Build quoted reply body
		quotedOriginal := mail.ExtractAndQuoteBody(origBody, origEnvelope, fromAddr)
		fullBody := body + "\n\n" + quotedOriginal

		// Build References: existing refs + the message we're replying to
		var newRefs []string
		newRefs = append(newRefs, refs...)
		if msgID != "" {
			inReplyTo := "<" + msgID + ">"
			newRefs = append(newRefs, inReplyTo)

			// Extract Lark thread prefix from References chain for threading in Lark UI
			larkThreadPrefix := mail.ExtractLarkThreadPrefix(newRefs)

			// Build subject
			replySubject := subject
			if !strings.HasPrefix(strings.ToLower(subject), "re:") {
				replySubject = "Re: " + subject
			}

			// Default recipient is the original sender
			to := []string{fromAddr}

			opts := &mail.SendOptions{
				To:               to,
				CC:               mailReplyCC,
				Subject:          replySubject,
				Body:             fullBody,
				InReplyTo:        inReplyTo,
				References:       newRefs,
				Attachments:      mailReplyAttachments,
				LarkThreadPrefix: larkThreadPrefix,
			}
			// Quote the original as HTML (with its inline images), like a
			// mail client does; the plain-text part keeps the "> " quote.
			var sig *mail.Signature
			if !mailReplyNoSignature {
				sig, err = mail.LoadSignature()
				if err != nil {
					output.Fatal("SIGNATURE_ERROR", err)
				}
			}
			quotedHTML, quotedImages := mail.QuoteOriginalHTML(origBody, origEnvelope, fromAddr)
			if sig != nil || quotedHTML != "" {
				sig.Apply(opts, body, quotedOriginal, quotedHTML)
				opts.InlineImages = append(opts.InlineImages, quotedImages...)
			}

			if mailReplyAsDraft {
				result, err := mail.SaveDraft(opts)
				if err != nil {
					output.Fatal("DRAFT_ERROR", err)
				}
				output.JSON(result)
			} else {
				result, err := mail.Send(opts)
				if err != nil {
					output.Fatal("SEND_ERROR", err)
				}
				output.JSON(result)
			}
		} else {
			output.Fatalf("IMAP_ERROR", "could not extract Message-ID from original email")
		}
	},
}

// --- mail draft ---

var (
	mailDraftTo          []string
	mailDraftCC          []string
	mailDraftSubject     string
	mailDraftBody        string
	mailDraftBodyFile    string
	mailDraftHTMLFile    string
	mailDraftInReplyTo   string
	mailDraftReferences  []string
	mailDraftAttachments []string
)

var mailDraftCmd = &cobra.Command{
	Use:   "draft",
	Short: "Save an email as a draft via IMAP",
	Long: `Build a MIME message and save it as a draft in your Drafts folder via IMAP APPEND.

The draft can then be reviewed, edited, and sent from your mail client.
--to is optional for drafts, so you can save one before choosing recipients.

Examples:
  lark mail draft --to user@example.com --subject "Hello" --body "Hi there"
  lark mail draft --subject "Update" --body-file update.txt   # no recipients yet
  lark mail draft --subject "Update" --body-file update.txt --html-file update.html
  lark mail draft --to user@example.com --subject "Re: Thread" --body-file msg.txt --attach file.pdf
  lark mail draft --to user@example.com --cc other@example.com --subject "Re: Old" --body-file reply.txt --in-reply-to "<msgid@server>" --attach video.mp4`,
	Run: func(cmd *cobra.Command, args []string) {
		if mailDraftSubject == "" {
			output.Fatalf("VALIDATION_ERROR", "--subject is required")
		}

		body := mailDraftBody
		if mailDraftBodyFile != "" {
			data, err := os.ReadFile(mailDraftBodyFile)
			if err != nil {
				output.Fatal("IO_ERROR", fmt.Errorf("reading body file: %w", err))
			}
			body = string(data)
		}
		if body == "" {
			output.Fatalf("VALIDATION_ERROR", "--body or --body-file is required")
		}

		htmlBody := ""
		if mailDraftHTMLFile != "" {
			data, err := os.ReadFile(mailDraftHTMLFile)
			if err != nil {
				output.Fatal("IO_ERROR", fmt.Errorf("reading html file: %w", err))
			}
			htmlBody = string(data)
		}

		opts := &mail.SendOptions{
			To:          mailDraftTo,
			CC:          mailDraftCC,
			Subject:     mailDraftSubject,
			Body:        body,
			HTMLBody:    htmlBody,
			InReplyTo:   mailDraftInReplyTo,
			References:  mailDraftReferences,
			Attachments: mailDraftAttachments,
		}

		result, err := mail.SaveDraft(opts)
		if err != nil {
			output.Fatal("DRAFT_ERROR", err)
		}

		output.JSON(result)
	},
}

// --- mail update-draft ---

var (
	mailUpdateDraftMailbox     string
	mailUpdateDraftUID         uint32
	mailUpdateDraftBody        string
	mailUpdateDraftBodyFile    string
	mailUpdateDraftTo          []string
	mailUpdateDraftCC          []string
	mailUpdateDraftBCC         []string
	mailUpdateDraftSubject     string
	mailUpdateDraftKeepHeaders bool
	mailUpdateDraftAttachments []string
)

var mailUpdateDraftCmd = &cobra.Command{
	Use:     "update-draft",
	Aliases: []string{"edit-draft"},
	Short:   "Replace an existing draft's body in-place",
	Long: `Replace an existing draft's body while preserving its To/Cc/Bcc/Subject.

This fetches the existing draft by UID, appends a new draft with the same
recipients/subject but the new body, then deletes the old draft.

Note: original attachments are NOT preserved automatically; re-supply via
--attach if needed. The new draft gets a fresh Message-ID.

Examples:
  lark mail update-draft --uid 12345 --body "Updated body text"
  lark mail update-draft --uid 12345 --body-file new.txt
  lark mail update-draft --uid 12345 --body "New body" --subject "New subject"`,
	Run: func(cmd *cobra.Command, args []string) {
		if mailUpdateDraftUID == 0 {
			output.Fatalf("VALIDATION_ERROR", "--uid is required")
		}

		body := mailUpdateDraftBody
		if mailUpdateDraftBodyFile != "" {
			data, err := os.ReadFile(mailUpdateDraftBodyFile)
			if err != nil {
				output.Fatal("IO_ERROR", fmt.Errorf("reading body file: %w", err))
			}
			body = string(data)
		}
		if body == "" {
			output.Fatalf("VALIDATION_ERROR", "--body or --body-file is required")
		}

		opts := &mail.UpdateDraftOptions{
			UID:         mailUpdateDraftUID,
			Mailbox:     mailUpdateDraftMailbox,
			Body:        body,
			To:          mailUpdateDraftTo,
			CC:          mailUpdateDraftCC,
			BCC:         mailUpdateDraftBCC,
			Subject:     mailUpdateDraftSubject,
			KeepHeaders: mailUpdateDraftKeepHeaders,
			Attachments: mailUpdateDraftAttachments,
		}

		result, err := mail.UpdateDraft(opts)
		if err != nil {
			output.Fatal("DRAFT_ERROR", err)
		}

		output.JSON(result)
	},
}

func init() {
	// mail delete flags
	mailDeleteCmd.Flags().StringVarP(&mailDeleteMailbox, "mailbox", "m", "INBOX", "Mailbox")
	mailDeleteCmd.Flags().Uint32Var(&mailDeleteUID, "uid", 0, "Email UID (required)")

	// mail move flags
	mailMoveCmd.Flags().StringVarP(&mailMoveMailbox, "mailbox", "m", "INBOX", "Source mailbox")
	mailMoveCmd.Flags().Uint32Var(&mailMoveUID, "uid", 0, "Email UID (required)")
	mailMoveCmd.Flags().StringVar(&mailMoveDest, "dest", "", "Destination mailbox (required)")

	// mail reply flags
	mailReplyCmd.Flags().StringVarP(&mailReplyMailbox, "mailbox", "m", "INBOX", "Mailbox containing the email to reply to")
	mailReplyCmd.Flags().Uint32Var(&mailReplyUID, "uid", 0, "UID of email to reply to (required)")
	mailReplyCmd.Flags().StringVar(&mailReplyBody, "body", "", "Reply body text")
	mailReplyCmd.Flags().StringVar(&mailReplyBodyFile, "body-file", "", "Read reply body from file")
	mailReplyCmd.Flags().StringSliceVar(&mailReplyCC, "cc", nil, "CC email address(es)")
	mailReplyCmd.Flags().StringSliceVar(&mailReplyAttachments, "attach", nil, "File path(s) to attach")
	mailReplyCmd.Flags().BoolVar(&mailReplyAsDraft, "draft", false, "Save as draft instead of sending")
	mailReplyCmd.Flags().BoolVar(&mailReplyNoSignature, "no-signature", false, "Do not append the signature from signature.html")

	// mail draft flags
	mailDraftCmd.Flags().StringSliceVar(&mailDraftTo, "to", nil, "Recipient email address(es)")
	mailDraftCmd.Flags().StringSliceVar(&mailDraftCC, "cc", nil, "CC email address(es)")
	mailDraftCmd.Flags().StringVar(&mailDraftSubject, "subject", "", "Email subject")
	mailDraftCmd.Flags().StringVar(&mailDraftBody, "body", "", "Email body text")
	mailDraftCmd.Flags().StringVar(&mailDraftBodyFile, "body-file", "", "Read email body from file")
	mailDraftCmd.Flags().StringVar(&mailDraftHTMLFile, "html-file", "", "Read an HTML version of the body from file (sent alongside the plain-text body)")
	mailDraftCmd.Flags().StringVar(&mailDraftInReplyTo, "in-reply-to", "", "Message-ID to reply to (for threading)")
	mailDraftCmd.Flags().StringSliceVar(&mailDraftReferences, "references", nil, "Message-ID chain for threading")
	mailDraftCmd.Flags().StringSliceVar(&mailDraftAttachments, "attach", nil, "File path(s) to attach")

	// mail send flags
	mailSendCmd.Flags().StringSliceVar(&mailSendTo, "to", nil, "Recipient email address(es)")
	mailSendCmd.Flags().StringSliceVar(&mailSendCC, "cc", nil, "CC email address(es)")
	mailSendCmd.Flags().StringVar(&mailSendSubject, "subject", "", "Email subject")
	mailSendCmd.Flags().StringVar(&mailSendBody, "body", "", "Email body text")
	mailSendCmd.Flags().StringVar(&mailSendBodyFile, "body-file", "", "Read email body from file")
	mailSendCmd.Flags().StringVar(&mailSendInReplyTo, "in-reply-to", "", "Message-ID to reply to (for threading)")
	mailSendCmd.Flags().StringSliceVar(&mailSendReferences, "references", nil, "Message-ID chain for threading")
	mailSendCmd.Flags().StringSliceVar(&mailSendAttachments, "attach", nil, "File path(s) to attach")
	mailSendCmd.Flags().BoolVar(&mailSendNoSignature, "no-signature", false, "Do not append the signature from signature.html")

	// mail sync flags
	mailSyncCmd.Flags().StringVarP(&mailSyncMailbox, "mailbox", "m", "INBOX", "Mailbox to sync")
	mailSyncCmd.Flags().IntVarP(&mailSyncWorkers, "workers", "w", 10, "Number of parallel connections for initial sync")
	mailSyncCmd.Flags().BoolVar(&mailSyncBodies, "include-bodies", false, "Fetch and cache full RFC822 message bodies for local analysis")
	mailSyncCmd.Flags().StringVar(&mailSyncSince, "since", "", "Only cache bodies for messages on or after this date (YYYY-MM-DD). Requires --include-bodies")

	// mail search flags
	mailSearchCmd.Flags().StringVarP(&mailSearchMailbox, "mailbox", "m", "INBOX", "Mailbox to search")
	mailSearchCmd.Flags().StringVar(&mailSearchFrom, "from", "", "Filter by sender address")
	mailSearchCmd.Flags().StringVar(&mailSearchSubject, "subject", "", "Filter by subject")
	mailSearchCmd.Flags().StringVar(&mailSearchBody, "body", "", "Filter by message body text (requires prior sync with --include-bodies)")
	mailSearchCmd.Flags().StringVar(&mailSearchSince, "since", "", "Emails since date (YYYY-MM-DD)")
	mailSearchCmd.Flags().StringVar(&mailSearchBefore, "before", "", "Emails before date (YYYY-MM-DD)")
	mailSearchCmd.Flags().IntVar(&mailSearchLimit, "limit", 50, "Maximum results")

	// mail show flags
	mailShowCmd.Flags().StringVarP(&mailShowMailbox, "mailbox", "m", "INBOX", "Mailbox")
	mailShowCmd.Flags().Uint32Var(&mailShowUID, "uid", 0, "Email UID (required)")
	mailShowCmd.Flags().BoolVar(&mailShowRaw, "raw", false, "Also include the full raw RFC822 message (with attachments) as \"body\"")

	// mail fetch flags
	mailFetchCmd.Flags().StringVarP(&mailFetchMailbox, "mailbox", "m", "INBOX", "Mailbox")
	mailFetchCmd.Flags().Uint32Var(&mailFetchUID, "uid", 0, "Email UID (required)")
	mailFetchCmd.Flags().StringVarP(&mailFetchOutput, "output", "o", ".", "Output directory")

	// Register subcommands
	mailCmd.AddCommand(mailSetupCmd)
	mailCmd.AddCommand(mailStatusCmd)
	mailCmd.AddCommand(mailListCmd)
	mailCmd.AddCommand(mailSyncCmd)
	mailCmd.AddCommand(mailSearchCmd)
	mailCmd.AddCommand(mailShowCmd)
	mailCmd.AddCommand(mailFetchCmd)
	mailCmd.AddCommand(mailSendCmd)
	mailCmd.AddCommand(mailDraftCmd)
	mailCmd.AddCommand(mailDeleteCmd)
	mailCmd.AddCommand(mailMoveCmd)
	mailCmd.AddCommand(mailReplyCmd)

	// mail update-draft flags
	mailUpdateDraftCmd.Flags().StringVarP(&mailUpdateDraftMailbox, "mailbox", "m", "Drafts", "Drafts mailbox name")
	mailUpdateDraftCmd.Flags().Uint32Var(&mailUpdateDraftUID, "uid", 0, "UID of the draft to update (required)")
	mailUpdateDraftCmd.Flags().StringVar(&mailUpdateDraftBody, "body", "", "New body text")
	mailUpdateDraftCmd.Flags().StringVar(&mailUpdateDraftBodyFile, "body-file", "", "Read new body from file")
	mailUpdateDraftCmd.Flags().StringSliceVar(&mailUpdateDraftTo, "to", nil, "Override To recipient(s)")
	mailUpdateDraftCmd.Flags().StringSliceVar(&mailUpdateDraftCC, "cc", nil, "Override Cc recipient(s)")
	mailUpdateDraftCmd.Flags().StringSliceVar(&mailUpdateDraftBCC, "bcc", nil, "Override Bcc recipient(s)")
	mailUpdateDraftCmd.Flags().StringVar(&mailUpdateDraftSubject, "subject", "", "Override subject")
	mailUpdateDraftCmd.Flags().BoolVar(&mailUpdateDraftKeepHeaders, "keep-headers", true, "Preserve existing To/Cc/Bcc/Subject if not overridden")
	mailUpdateDraftCmd.Flags().StringSliceVar(&mailUpdateDraftAttachments, "attach", nil, "Attachment file path(s) for new draft (original attachments not preserved)")
	mailCmd.AddCommand(mailUpdateDraftCmd)
}
