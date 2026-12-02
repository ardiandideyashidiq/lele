package bot

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	tgbot "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/ardiandideyashidiq/lele/internal/media"
	"github.com/ardiandideyashidiq/lele/internal/media/engine"
)

// Runner runs the Telegram bot with bounded concurrency and streaming temp uploads.
type Runner struct {
	cfg     Config
	eng     *engine.Engine
	storage *Storage
	sem     chan struct{}
}

// Run starts the Telegram bot and blocks until ctx is cancelled.
func Run(ctx context.Context, cfg Config, eng *engine.Engine) error {
	r := &Runner{
		cfg:     cfg,
		eng:     eng,
		storage: NewStorage(cfg.AllowedChatsPath(), cfg.EnvAllowedChatIDs),
		sem:     make(chan struct{}, cfg.MaxConcurrency),
	}

	tgHTTP := &http.Client{
		Transport: &http.Transport{
			MaxIdleConns:        16,
			MaxIdleConnsPerHost: 8,
			WriteBufferSize:     128 * 1024,
			ReadBufferSize:      128 * 1024,
		},
	}
	opts := []tgbot.Option{
		tgbot.WithDefaultHandler(r.handleMessage),
		tgbot.WithHTTPClient(0, tgHTTP),
	}
	if cfg.APIURL != "" {
		opts = append(opts, tgbot.WithServerURL(cfg.APIURL))
	}

	b, err := tgbot.New(cfg.Token, opts...)
	if err != nil {
		return err
	}

	b.RegisterHandler(tgbot.HandlerTypeMessageText, "/allowgroup", tgbot.MatchTypePrefix, r.handleAllowGroup)
	b.RegisterHandler(tgbot.HandlerTypeMessageText, "/denygroup", tgbot.MatchTypePrefix, r.handleDenyGroup)
	b.RegisterHandler(tgbot.HandlerTypeMessageText, "/groups", tgbot.MatchTypePrefix, r.handleListGroups)

	slog.Info("lele started", "max_concurrency", cfg.MaxConcurrency)
	b.Start(ctx)
	return nil
}

func (r *Runner) isAdmin(userID int64) bool {
	_, ok := r.cfg.AdminIDs[userID]
	return ok
}

func (r *Runner) isChatAuthorized(msg *models.Message) bool {
	if msg.Chat.Type == models.ChatTypePrivate {
		return len(r.cfg.AdminIDs) == 0 || (msg.From != nil && r.isAdmin(msg.From.ID))
	}
	return r.storage.IsAllowed(msg.Chat.ID)
}

func (r *Runner) handleAllowGroup(ctx context.Context, b *tgbot.Bot, update *models.Update) {
	msg := update.Message
	if msg == nil || msg.From == nil || !r.isAdmin(msg.From.ID) {
		return
	}
	targetID := parseTargetChatID(msg.Text, msg.Chat.ID)
	if err := r.storage.Allow(targetID); err != nil {
		r.reply(ctx, b, msg, fmt.Sprintf("Failed to save allowlist: %v", err))
		return
	}
	r.reply(ctx, b, msg, fmt.Sprintf("Allowed group %d", targetID))
}

func (r *Runner) handleDenyGroup(ctx context.Context, b *tgbot.Bot, update *models.Update) {
	msg := update.Message
	if msg == nil || msg.From == nil || !r.isAdmin(msg.From.ID) {
		return
	}
	targetID := parseTargetChatID(msg.Text, msg.Chat.ID)
	if err := r.storage.Deny(targetID); err != nil {
		r.reply(ctx, b, msg, fmt.Sprintf("Failed to update allowlist: %v", err))
		return
	}
	r.reply(ctx, b, msg, fmt.Sprintf("Removed group %d", targetID))
}

func (r *Runner) handleListGroups(ctx context.Context, b *tgbot.Bot, update *models.Update) {
	msg := update.Message
	if msg == nil || msg.From == nil || !r.isAdmin(msg.From.ID) {
		return
	}
	ids := r.storage.List()
	if len(ids) == 0 {
		r.reply(ctx, b, msg, "No allowed groups.")
		return
	}
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = strconv.FormatInt(id, 10)
	}
	r.reply(ctx, b, msg, "Allowed groups:\n"+strings.Join(parts, "\n"))
}

func (r *Runner) handleMessage(ctx context.Context, b *tgbot.Bot, update *models.Update) {
	msg := update.Message
	if msg == nil || msg.Text == "" || !r.isChatAuthorized(msg) {
		return
	}
	urls := ExtractURLs(msg.Text, r.cfg.MaxLinksPerMessage)
	if len(urls) == 0 {
		return
	}

	for _, u := range urls {
		rawURL := u
		go func() {
			r.sem <- struct{}{}
			defer func() { <-r.sem }()
			r.processURL(ctx, b, msg, rawURL)
		}()
	}
}

func (r *Runner) processURL(ctx context.Context, b *tgbot.Bot, msg *models.Message, rawURL string) {
	statusMsg, _ := b.SendMessage(ctx, &tgbot.SendMessageParams{
		ChatID:          msg.Chat.ID,
		Text:            "🔍 <b>Resolving...</b>",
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

	res, err := r.eng.Resolve(ctx, rawURL)
	if err != nil {
		if err == media.ErrUnsupportedURL {
			return
		}
		slog.Warn("resolve failed", "url", rawURL, "err", err)
		return
	}

	if len(res.Items) == 0 {
		if _, err := b.SendMessage(ctx, &tgbot.SendMessageParams{
			ChatID:          msg.Chat.ID,
			Text:            FormatCaptionHTML(res),
			ParseMode:       models.ParseModeHTML,
			ReplyParameters: &models.ReplyParameters{MessageID: msg.ID},
		}); err != nil {
			slog.Warn("telegram sendMessage failed", "err", err)
		}
		return
	}

	tmpDir, err := os.MkdirTemp("", "lele-*")
	if err != nil {
		slog.Error("mkdirtemp failed", "err", err)
		return
	}
	defer os.RemoveAll(tmpDir)

	makeProgressUpdater := func(phase string) func(done, total int64) {
		started := time.Now()
		var progMu sync.Mutex
		lastEdit := time.Time{}
		lastPct := -1
		return func(done, total int64) {
			if statusMsg == nil {
				return
			}
			pct := 0
			if total > 0 {
				pct = int(done * 100 / total)
			}
			progMu.Lock()
			now := time.Now()
			shouldEdit := lastEdit.IsZero() ||
				(total > 0 && pct-lastPct >= 10 && now.Sub(lastEdit) >= 1200*time.Millisecond) ||
				now.Sub(lastEdit) >= 2*time.Second
			if shouldEdit {
				lastPct = pct
				lastEdit = now
			}
			progMu.Unlock()
			if shouldEdit {
				_, _ = b.EditMessageText(ctx, &tgbot.EditMessageTextParams{
					ChatID:    msg.Chat.ID,
					MessageID: statusMsg.ID,
					Text:      FormatProgressBar(phase, done, total, now.Sub(started)),
					ParseMode: models.ParseModeHTML,
				})
			}
		}
	}

	if err := r.eng.Download(ctx, res, tmpDir, makeProgressUpdater("Downloading")); err != nil {
		slog.Warn("download failed", "url", rawURL, "err", err)
		return
	}

	caption := FormatCaptionHTML(res)
	onUpload := makeProgressUpdater("Uploading")

	if len(res.Items) == 1 {
		r.sendSingle(ctx, b, msg, res.Items[0], caption, onUpload)
		return
	}
	r.sendGroup(ctx, b, msg, res.Items, caption, onUpload)
}

type progressReader struct {
	r       io.Reader
	total   int64
	read    *atomic.Int64
	onProg  func(done, total int64)
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	if n > 0 && p.onProg != nil {
		p.onProg(p.read.Add(int64(n)), p.total)
	}
	return n, err
}

func (r *Runner) sendSingle(ctx context.Context, b *tgbot.Bot, msg *models.Message, item media.MediaItem, caption string, onUpload func(done, total int64)) {
	f, err := os.Open(item.LocalPath)
	if err != nil {
		return
	}
	defer f.Close()

	var total int64
	if st, err := f.Stat(); err == nil {
		total = st.Size()
	}
	var uploaded atomic.Int64
	upload := &models.InputFileUpload{
		Filename: filepath.Base(item.LocalPath),
		Data: &progressReader{
			r:      bufio.NewReaderSize(f, 256*1024),
			total:  total,
			read:   &uploaded,
			onProg: onUpload,
		},
	}
	replyParams := &models.ReplyParameters{MessageID: msg.ID}

	if item.Kind == media.KindImage {
		_, err = b.SendPhoto(ctx, &tgbot.SendPhotoParams{
			ChatID:          msg.Chat.ID,
			Photo:           upload,
			Caption:         caption,
			ParseMode:       models.ParseModeHTML,
			ReplyParameters: replyParams,
		})
	} else {
		_, err = b.SendVideo(ctx, &tgbot.SendVideoParams{
			ChatID:            msg.Chat.ID,
			Video:             upload,
			Caption:           caption,
			ParseMode:         models.ParseModeHTML,
			SupportsStreaming: true,
			ReplyParameters:   replyParams,
		})
	}
	if err != nil {
		slog.Warn("telegram send failed", "err", err)
	}
}

func (r *Runner) sendGroup(ctx context.Context, b *tgbot.Bot, msg *models.Message, items []media.MediaItem, caption string, onUpload func(done, total int64)) {
	var files []*os.File
	defer func() {
		for _, f := range files {
			_ = f.Close()
		}
	}()

	var totalSize int64
	for i, item := range items {
		if i >= 10 {
			break
		}
		if st, err := os.Stat(item.LocalPath); err == nil {
			totalSize += st.Size()
		}
	}
	var uploaded atomic.Int64

	var group []models.InputMedia
	for i, item := range items {
		if i >= 10 {
			break
		}
		f, err := os.Open(item.LocalPath)
		if err != nil {
			continue
		}
		files = append(files, f)
		attach := fmt.Sprintf("attach://media_%02d_%s", i, filepath.Base(item.LocalPath))
		itemCaption := ""
		if i == 0 {
			itemCaption = caption
		}
		pr := &progressReader{
			r:      bufio.NewReaderSize(f, 256*1024),
			total:  totalSize,
			read:   &uploaded,
			onProg: onUpload,
		}
		if item.Kind == media.KindImage {
			group = append(group, &models.InputMediaPhoto{
				Media:           attach,
				Caption:         itemCaption,
				ParseMode:       models.ParseModeHTML,
				MediaAttachment: pr,
			})
		} else {
			group = append(group, &models.InputMediaVideo{
				Media:             attach,
				Caption:           itemCaption,
				ParseMode:         models.ParseModeHTML,
				SupportsStreaming: true,
				MediaAttachment:   pr,
			})
		}
	}
	if len(group) == 0 {
		return
	}
	_, err := b.SendMediaGroup(ctx, &tgbot.SendMediaGroupParams{
		ChatID:          msg.Chat.ID,
		Media:           group,
		ReplyParameters: &models.ReplyParameters{MessageID: msg.ID},
	})
	if err != nil {
		slog.Warn("telegram sendMediaGroup failed", "err", err)
	}
}

func (r *Runner) reply(ctx context.Context, b *tgbot.Bot, msg *models.Message, text string) {
	_, _ = b.SendMessage(ctx, &tgbot.SendMessageParams{
		ChatID:          msg.Chat.ID,
		Text:            text,
		ReplyParameters: &models.ReplyParameters{MessageID: msg.ID},
	})
}

// SendURL executes the full pipeline (resolve -> download -> Telegram upload)
// for a single URL and sends it to chatID, returning any error.
func SendURL(ctx context.Context, cfg Config, eng *engine.Engine, chatID int64, rawURL string) error {
	tgHTTP := &http.Client{
		Transport: &http.Transport{
			MaxIdleConns:        16,
			MaxIdleConnsPerHost: 8,
			WriteBufferSize:     128 * 1024,
			ReadBufferSize:      128 * 1024,
		},
	}
	opts := []tgbot.Option{tgbot.WithHTTPClient(0, tgHTTP)}
	if cfg.APIURL != "" {
		opts = append(opts, tgbot.WithServerURL(cfg.APIURL))
	}
	b, err := tgbot.New(cfg.Token, opts...)
	if err != nil {
		return err
	}

	t0 := time.Now()
	res, err := eng.Resolve(ctx, rawURL)
	tResolve := time.Since(t0)
	if err != nil {
		return fmt.Errorf("resolve (%s): %w", tResolve.Round(time.Millisecond), err)
	}

	if len(res.Items) == 0 {
		t2 := time.Now()
		_, err = b.SendMessage(ctx, &tgbot.SendMessageParams{
			ChatID:    chatID,
			Text:      FormatCaptionHTML(res),
			ParseMode: models.ParseModeHTML,
		})
		if err == nil {
			fmt.Printf("[%s/%s] items=0 resolve=%s send=%s total=%s\n",
				res.Platform, res.Resolver,
				tResolve.Round(time.Millisecond),
				time.Since(t2).Round(time.Millisecond), time.Since(t0).Round(time.Millisecond))
		}
		return err
	}

	tmpDir, err := os.MkdirTemp("", "lele-test-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)

	t1 := time.Now()
	if err := eng.Download(ctx, res, tmpDir, nil); err != nil {
		return fmt.Errorf("download (%s): %w", time.Since(t1).Round(time.Millisecond), err)
	}
	tDownload := time.Since(t1)

	caption := FormatCaptionHTML(res)

	t2 := time.Now()
	if len(res.Items) == 1 {
		item := res.Items[0]
		f, err := os.Open(item.LocalPath)
		if err != nil {
			return err
		}
		defer f.Close()
		upload := &models.InputFileUpload{
			Filename: filepath.Base(item.LocalPath),
			Data:     bufio.NewReaderSize(f, 256*1024),
		}
		if item.Kind == media.KindImage {
			_, err = b.SendPhoto(ctx, &tgbot.SendPhotoParams{ChatID: chatID, Photo: upload, Caption: caption, ParseMode: models.ParseModeHTML})
		} else {
			_, err = b.SendVideo(ctx, &tgbot.SendVideoParams{ChatID: chatID, Video: upload, Caption: caption, ParseMode: models.ParseModeHTML, SupportsStreaming: true})
		}
		if err == nil {
			fmt.Printf("[%s/%s] items=1 resolve=%s download=%s upload=%s total=%s\n",
				res.Platform, res.Resolver,
				tResolve.Round(time.Millisecond), tDownload.Round(time.Millisecond),
				time.Since(t2).Round(time.Millisecond), time.Since(t0).Round(time.Millisecond))
		}
		return err
	}

	var files []*os.File
	defer func() {
		for _, f := range files {
			_ = f.Close()
		}
	}()
	var group []models.InputMedia
	for i, item := range res.Items {
		if i >= 10 {
			break
		}
		f, err := os.Open(item.LocalPath)
		if err != nil {
			continue
		}
		files = append(files, f)
		attach := fmt.Sprintf("attach://media_%02d_%s", i, filepath.Base(item.LocalPath))
		itemCaption := ""
		if i == 0 {
			itemCaption = caption
		}
		if item.Kind == media.KindImage {
			group = append(group, &models.InputMediaPhoto{
				Media:           attach,
				Caption:         itemCaption,
				ParseMode:       models.ParseModeHTML,
				MediaAttachment: bufio.NewReaderSize(f, 256*1024),
			})
		} else {
			group = append(group, &models.InputMediaVideo{
				Media:             attach,
				Caption:           itemCaption,
				ParseMode:         models.ParseModeHTML,
				SupportsStreaming: true,
				MediaAttachment:   bufio.NewReaderSize(f, 256*1024),
			})
		}
	}
	if len(group) == 0 {
		return media.ErrNoMedia
	}
	_, err = b.SendMediaGroup(ctx, &tgbot.SendMediaGroupParams{ChatID: chatID, Media: group})
	if err == nil {
		fmt.Printf("[%s/%s] items=%d resolve=%s download=%s upload=%s total=%s\n",
			res.Platform, res.Resolver, len(group),
			tResolve.Round(time.Millisecond), tDownload.Round(time.Millisecond),
			time.Since(t2).Round(time.Millisecond), time.Since(t0).Round(time.Millisecond))
	}
	return err
}

func parseTargetChatID(text string, fallback int64) int64 {
	fields := strings.Fields(text)
	if len(fields) >= 2 {
		if id, err := strconv.ParseInt(fields[1], 10, 64); err == nil {
			return id
		}
	}
	return fallback
}
