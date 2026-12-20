package cmd

import (
	"fmt"
	"strings"

	"github.com/Misaka19327/MisakaMailClient/internal/imapclient"
	"github.com/Misaka19327/MisakaMailClient/internal/message"
	"github.com/Misaka19327/MisakaMailClient/internal/output"

	"github.com/spf13/cobra"
)

var readSaveAttachments string
var readFolder string
var readHTML bool

var readCmd = &cobra.Command{
	Use:   "read <seq>",
	Short: "Read a message (headers, body, and attachments)",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		seq, err := parseSeq(args[0])
		if err != nil {
			return err
		}
		acc, err := resolveAccount()
		if err != nil {
			return err
		}
		pwd, err := accountPassword(acc)
		if err != nil {
			return err
		}
		conn, err := imapclient.Dial(acc.IMAP, acc.Email, pwd)
		if err != nil {
			return err
		}
		defer conn.Close()
		folder, err := conn.ResolveFolder(readFolder)
		if err != nil {
			return err
		}
		raw, err := conn.FetchRaw(folder, seq)
		if err != nil {
			return err
		}
		pm, err := message.Parse(raw)
		if err != nil {
			return err
		}
		var saved []message.SavedAttachment
		if readSaveAttachments != "" {
			saved, err = message.SaveAttachments(raw, readSaveAttachments)
			if err != nil {
				return fmt.Errorf("save attachments: %w", err)
			}
		}
		if jsonMode {
			result := map[string]interface{}{"account": acc.Email, "folder": folder, "message": pm}
			if saved != nil {
				result["saved_attachments"] = saved
			}
			return output.PrintJSON(result)
		}
		printMessageText(pm, readHTML)
		if len(saved) > 0 {
			fmt.Println("\nSaved attachments:")
			for _, s := range saved {
				fmt.Printf("  - %s -> %s (%d bytes)\n", s.Filename, s.Path, s.Size)
			}
		}
		return nil
	},
}

func printMessageText(pm *message.ParsedMessage, preferHTML bool) {
	fmt.Printf("Subject:    %s\n", pm.Subject)
	if pm.FromName != "" {
		fmt.Printf("From:       %s <%s>\n", pm.FromName, pm.From)
	} else {
		fmt.Printf("From:       %s\n", pm.From)
	}
	fmt.Printf("To:         %s\n", strings.Join(pm.To, ", "))
	if len(pm.Cc) > 0 {
		fmt.Printf("Cc:         %s\n", strings.Join(pm.Cc, ", "))
	}
	fmt.Printf("Date:       %s\n", pm.Date)
	if pm.MessageID != "" {
		fmt.Printf("Message-ID: %s\n", pm.MessageID)
	}
	fmt.Println("\n----------")
	// With --html, prefer the raw HTML body (falling back to text when the
	// message has no HTML part); otherwise prefer text and fall back to HTML.
	body := pm.TextBody
	if preferHTML {
		body = pm.HTMLBody
		if body == "" {
			body = pm.TextBody
		}
	} else if body == "" {
		body = pm.HTMLBody
	}
	fmt.Println(body)
	fmt.Println("----------")
	if len(pm.Attachments) > 0 {
		fmt.Println("Attachments:")
		for _, a := range pm.Attachments {
			fmt.Printf("  - %s (%s, %d bytes)\n", a.Filename, a.MimeType, a.Size)
		}
	}
}

func init() {
	rootCmd.AddCommand(readCmd)
	readCmd.Flags().StringVar(&readSaveAttachments, "save-attachments", "", "directory to save attachments into")
	readCmd.Flags().StringVar(&readFolder, "folder", "", "mailbox to read from (default INBOX; \"sent\" resolves to the Sent folder, or pass any folder name)")
	readCmd.Flags().BoolVar(&readHTML, "html", false, "print the raw HTML body instead of the plain-text body")
}
