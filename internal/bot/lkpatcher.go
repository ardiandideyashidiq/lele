package bot

import (
	"bytes"
	"context"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	tgbot "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

const (
	lkCommandTimeout    = 60 * time.Second
	lkMaxOutputChars    = 3800
	tgStandardFileLimit = 20 * 1024 * 1024 // 20 MiB standard Telegram Bot API download limit
)

type lkAction string

const (
	lkActionAnalyze    lkAction = "analyze"
	lkActionPartitions lkAction = "partitions"
	lkActionPatch      lkAction = "patch"
	lkActionSign       lkAction = "sign"
)

type lkCommand struct {
	action     lkAction
	categories []string // for !patch
	signMode   string   // "override" or "wrap" for !sign
}

func isValidCategory(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

// parseLKCommand parses the text after "!" for lkpatcher subcommands:
// !analyze, !partitions, !patch [category...], !sign [override|wrap].
func parseLKCommand(body string) (lkCommand, bool) {
	fields := strings.Fields(body)
	if len(fields) == 0 {
		return lkCommand{}, false
	}
	switch strings.ToLower(fields[0]) {
	case "analyze":
		return lkCommand{action: lkActionAnalyze}, true
	case "partitions":
		return lkCommand{action: lkActionPartitions}, true
	case "patch":
		var cats []string
		for _, f := range fields[1:] {
			if isValidCategory(f) {
				cats = append(cats, f)
			}
		}
		return lkCommand{action: lkActionPatch, categories: cats}, true
	case "sign":
		mode := "override"
		if len(fields) > 1 {
			m := strings.ToLower(fields[1])
			if m == "override" || m == "wrap" {
				mode = m
			}
		}
		return lkCommand{action: lkActionSign, signMode: mode}, true
	default:
		return lkCommand{}, false
	}
}

func findTargetDocument(msg *models.Message) *models.Document {
	if msg == nil {
		return nil
	}
	if msg.Document != nil {
		return msg.Document
	}
	if msg.ReplyToMessage != nil && msg.ReplyToMessage.Document != nil {
		return msg.ReplyToMessage.Document
	}
	return nil
}

func buildLKArgs(cmd lkCommand, inPath, outPath string) ([]string, bool) {
	switch cmd.action {
	case lkActionAnalyze:
		return []string{inPath, "--analyze-policies"}, false
	case lkActionPartitions:
		return []string{inPath, "--list-partitions"}, false
	case lkActionPatch:
		args := []string{inPath, "-o", outPath}
		for _, c := range cmd.categories {
			args = append(args, "--category", c)
		}
		return args, true
	case lkActionSign:
		mode := cmd.signMode
		if mode == "" {
			mode = "override"
		}
		return []string{inPath, "--cert-bypass", mode, "-o", outPath}, true
	default:
		return nil, false
	}
}

func (r *Runner) handleLKCommand(ctx context.Context, b *tgbot.Bot, msg *models.Message, cmd lkCommand) {
	doc := findTargetDocument(msg)
	if doc == nil {
		r.reply(ctx, b, msg, fmt.Sprintf("Attach an LK image or reply to one with !%s", cmd.action))
		return
	}

	maxSize := tgStandardFileLimit
	if r.cfg.APIURL != "" && r.cfg.MaxUploadBytes > 0 {
		maxSize = int(r.cfg.MaxUploadBytes)
	}
	if doc.FileSize > int64(maxSize) {
		r.reply(ctx, b, msg, fmt.Sprintf("File is too large (%d MB).", doc.FileSize/(1024*1024)))
		return
	}

	statusMsg, _ := b.SendMessage(ctx, &tgbot.SendMessageParams{
		ChatID:          msg.Chat.ID,
		Text:            fmt.Sprintf("⚙️ <b>Running lkpatcher (%s)...</b>", html.EscapeString(string(cmd.action))),
		ParseMode:       models.ParseModeHTML,
		ReplyParameters: &models.ReplyParameters{MessageID: msg.ID},
	})
	if statusMsg != nil {
		defer func() {
			_, _ = b.DeleteMessage(ctx, &tgbot.DeleteMessageParams{
				ChatID:    msg.Chat.ID,
				MessageID: statusMsg.ID,
			})
		}()
	}

	tmpDir, err := os.MkdirTemp("", "lele-lk-*")
	if err != nil {
		slog.Error("lkpatcher mkdirtemp failed", "err", err)
		return
	}
	defer os.RemoveAll(tmpDir)

	origName := filepath.Base(doc.FileName)
	if origName == "" || origName == "." || origName == "/" {
		origName = "lk.img"
	}
	inPath := filepath.Join(tmpDir, origName)
	outPrefix := "patched-"
	if cmd.action == lkActionSign {
		outPrefix = "signed-"
	}
	outPath := filepath.Join(tmpDir, outPrefix+origName)

	if err := downloadTelegramFile(ctx, b, doc.FileID, inPath, int64(maxSize)); err != nil {
		r.reply(ctx, b, msg, fmt.Sprintf("Failed to download file from Telegram: %v", err))
		return
	}

	cmdParts := strings.Fields(r.cfg.LKPatcherCmd)
	if len(cmdParts) == 0 {
		cmdParts = []string{"lkpatcher"}
	}
	lkArgs, producesFile := buildLKArgs(cmd, inPath, outPath)
	allArgs := append(cmdParts[1:], lkArgs...)

	runCtx, cancel := context.WithTimeout(ctx, lkCommandTimeout)
	defer cancel()

	var combined bytes.Buffer
	execCmd := exec.CommandContext(runCtx, cmdParts[0], allArgs...)
	execCmd.Stdout = &combined
	execCmd.Stderr = &combined
	runErr := execCmd.Run()

	outText := strings.TrimSpace(combined.String())
	if runErr != nil {
		if outText == "" {
			outText = runErr.Error()
		}
		if len(outText) > lkMaxOutputChars {
			outText = outText[:lkMaxOutputChars] + "\n... (truncated)"
		}
		_, _ = b.SendMessage(ctx, &tgbot.SendMessageParams{
			ChatID:          msg.Chat.ID,
			Text:            fmt.Sprintf("❌ <b>lkpatcher failed:</b>\n<pre>%s</pre>", html.EscapeString(outText)),
			ParseMode:       models.ParseModeHTML,
			ReplyParameters: &models.ReplyParameters{MessageID: msg.ID},
		})
		return
	}

	if !producesFile {
		if outText == "" {
			outText = "(no output)"
		}
		if len(outText) > lkMaxOutputChars {
			outText = outText[:lkMaxOutputChars] + "\n... (truncated)"
		}
		_, _ = b.SendMessage(ctx, &tgbot.SendMessageParams{
			ChatID:          msg.Chat.ID,
			Text:            fmt.Sprintf("<pre>%s</pre>", html.EscapeString(outText)),
			ParseMode:       models.ParseModeHTML,
			ReplyParameters: &models.ReplyParameters{MessageID: msg.ID},
		})
		return
	}

	f, err := os.Open(outPath)
	if err != nil {
		r.reply(ctx, b, msg, fmt.Sprintf("lkpatcher succeeded but output file is missing: %v", err))
		return
	}
	defer f.Close()

	caption := fmt.Sprintf("✅ <b>lkpatcher %s</b>", html.EscapeString(string(cmd.action)))
	if cmd.action == lkActionSign {
		caption = fmt.Sprintf("✅ <b>lkpatcher sign (%s)</b>", html.EscapeString(cmd.signMode))
	}
	if _, err := b.SendDocument(ctx, &tgbot.SendDocumentParams{
		ChatID:          msg.Chat.ID,
		Document:        &models.InputFileUpload{Filename: filepath.Base(outPath), Data: f},
		Caption:         caption,
		ParseMode:       models.ParseModeHTML,
		ReplyParameters: &models.ReplyParameters{MessageID: msg.ID},
	}); err != nil {
		slog.Warn("telegram sendDocument failed", "err", err)
	}
}

func downloadTelegramFile(ctx context.Context, b *tgbot.Bot, fileID, dstPath string, maxBytes int64) error {
	tgFile, err := b.GetFile(ctx, &tgbot.GetFileParams{FileID: fileID})
	if err != nil {
		return err
	}
	dlURL := b.FileDownloadLink(tgFile)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, dlURL, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	out, err := os.Create(dstPath)
	if err != nil {
		return err
	}
	defer out.Close()

	var reader io.Reader = resp.Body
	if maxBytes > 0 {
		reader = io.LimitReader(resp.Body, maxBytes+1)
	}
	n, err := io.Copy(out, reader)
	if err != nil {
		return err
	}
	if maxBytes > 0 && n > maxBytes {
		return fmt.Errorf("file exceeds max allowed size (%d bytes)", maxBytes)
	}
	return nil
}
