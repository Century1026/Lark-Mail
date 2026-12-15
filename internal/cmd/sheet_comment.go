package cmd

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/yjwong/lark-cli/internal/api"
	"github.com/yjwong/lark-cli/internal/browser"
	"github.com/yjwong/lark-cli/internal/output"
)

var sheetCommentCmd = &cobra.Command{
	Use:   "comment",
	Short: "Add or list cell-anchored comments on a spreadsheet",
	Long: `Add or list comments anchored to a spreadsheet cell.

The Lark Open API only creates whole-document comments, so these commands use
the Lark web app's own comment endpoint. They run inside a signed-in Lark tab of
a browser with remote debugging on (Chrome on 9222 or Dia on 9223, or set
LARK_CDP_PORT). The CLI never reads or stores the browser's cookies; the tab
makes the request. Comments are posted as the user signed in to that browser.`,
}

var (
	sheetCommentSheet    string
	sheetCommentCell     string
	sheetCommentText     string
	sheetCommentDryRun   bool
	sheetCommentNoNotify bool
)

var sheetCommentAddCmd = &cobra.Command{
	Use:   "add <spreadsheet_token>",
	Short: "Post a comment anchored to one cell",
	Long: `Post a comment anchored to a single cell, like the Comment button in the web app.

Mention people with @{Display Name}. The name must match exactly one person.
Use --dry-run to resolve mentions and print the exact comment without posting it.

Examples:
  lark sheet comment add T4mH... --sheet qY2J6z --cell G1 --text "@{Abdul Mateen} this column is the minimum floor"
  lark sheet comment add T4mH... --sheet qY2J6z --cell H1 --text "..." --dry-run`,
	Args: cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		token := args[0]
		if strings.TrimSpace(sheetCommentText) == "" {
			output.Fatal("INVALID_ARGS", fmt.Errorf("--text is required"))
		}
		cell, err := browser.NormalizeCell(sheetCommentCell)
		if err != nil {
			output.Fatal("INVALID_ARGS", err)
		}

		client := api.NewClient()
		sheetID, err := lookupSheetID(client, token, resolveSheetID(client, token, sheetCommentSheet))
		if err != nil {
			output.Fatal("API_ERROR", err)
		}
		cellText, err := readCellText(client, token, sheetID, cell)
		if err != nil {
			output.Fatal("API_ERROR", err)
		}

		sess, err := browser.OpenWebSession(token)
		if err != nil {
			output.Fatal("BROWSER_ERROR", err)
		}
		defer sess.Close()

		users := map[string]browser.MentionUser{}
		for _, name := range browser.MentionNames(sheetCommentText) {
			u, err := sess.ResolveMention(token, name)
			if err != nil {
				output.Fatal("MENTION_ERROR", err)
			}
			users[name] = u
		}
		content, err := browser.BuildCommentContent(sheetCommentText, users)
		if err != nil {
			output.Fatal("INVALID_ARGS", err)
		}

		req := browser.SheetCommentRequest{
			SpreadsheetToken: token,
			SheetID:          sheetID,
			Cell:             cell,
			CellText:         cellText,
			Content:          content,
			Notify:           !sheetCommentNoNotify,
		}

		mentioned := make([]string, 0, len(users))
		for _, u := range users {
			mentioned = append(mentioned, u.Name)
		}
		if sheetCommentDryRun {
			output.JSON(map[string]any{
				"dry_run":    true,
				"cell":       cell,
				"sheet":      sheetID,
				"quote":      strings.TrimSpace(cell + " " + cellText),
				"mentions":   mentioned,
				"text":       sheetCommentText,
				"posting_as": "the user signed in to " + sess.Origin,
			})
			return
		}

		revision := func() (int, error) {
			d, err := client.GetSheetData(token, sheetID+"!"+cell+":"+cell, "")
			if err != nil {
				return 0, err
			}
			return d.Revision, nil
		}
		id, err := sess.AddSheetComment(req, revision)
		if err != nil {
			output.Fatal("API_ERROR", err)
		}
		output.JSON(map[string]any{
			"success":    true,
			"comment_id": id,
			"cell":       cell,
			"sheet":      sheetID,
			"mentions":   mentioned,
		})
	},
}

var sheetCommentListCmd = &cobra.Command{
	Use:   "list <spreadsheet_token>",
	Short: "List cell comments, with the cell each one is anchored to",
	Args:  cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		token := args[0]
		sheetID := ""
		if sheetCommentSheet != "" {
			var err error
			sheetID, err = lookupSheetID(api.NewClient(), token, sheetCommentSheet)
			if err != nil {
				output.Fatal("API_ERROR", err)
			}
		}
		sess, err := browser.OpenWebSession(token)
		if err != nil {
			output.Fatal("BROWSER_ERROR", err)
		}
		defer sess.Close()
		comments, err := sess.ListSheetComments(token, sheetID)
		if err != nil {
			output.Fatal("API_ERROR", err)
		}
		output.JSON(map[string]any{"count": len(comments), "comments": comments})
	},
}

// readCellText returns the displayed text of one cell, used as the comment's quote.
func readCellText(client *api.Client, token, sheetID, cell string) (string, error) {
	data, err := client.GetSheetData(token, sheetID+"!"+cell+":"+cell, "FormattedValue")
	if err != nil {
		return "", err
	}
	if data == nil || data.ValueRange == nil || len(data.ValueRange.Values) == 0 || len(data.ValueRange.Values[0]) == 0 {
		return "", nil
	}
	return flattenCellValue(data.ValueRange.Values[0][0]), nil
}

// flattenCellValue renders a cell value (string, number, or rich-text segments) as plain text.
func flattenCellValue(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case []any:
		var b strings.Builder
		for _, seg := range t {
			if m, ok := seg.(map[string]any); ok {
				if s, ok := m["text"].(string); ok {
					b.WriteString(s)
				}
			}
		}
		return b.String()
	default:
		return fmt.Sprint(t)
	}
}

func init() {
	sheetCmd.AddCommand(sheetCommentCmd)
	sheetCommentCmd.AddCommand(sheetCommentAddCmd)
	sheetCommentCmd.AddCommand(sheetCommentListCmd)

	sheetCommentAddCmd.Flags().StringVar(&sheetCommentSheet, "sheet", "", "Sheet (tab) ID or title (default: first sheet)")
	sheetCommentAddCmd.Flags().StringVar(&sheetCommentCell, "cell", "", "Cell to anchor to, like G1 (required)")
	sheetCommentAddCmd.Flags().StringVar(&sheetCommentText, "text", "", "Comment text; mention people as @{Display Name} (required)")
	sheetCommentAddCmd.Flags().BoolVar(&sheetCommentDryRun, "dry-run", false, "Resolve mentions and show the comment without posting")
	sheetCommentAddCmd.Flags().BoolVar(&sheetCommentNoNotify, "no-notify", false, "Post without notifying mentioned people")
	_ = sheetCommentAddCmd.MarkFlagRequired("cell")
	sheetCommentListCmd.Flags().StringVar(&sheetCommentSheet, "sheet", "", "Only comments on this sheet (tab) ID or title")
}
