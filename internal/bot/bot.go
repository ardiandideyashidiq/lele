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
	cfg       Config
	eng       *engine.Engine
	storage   *Storage
	sem       chan struct{}
	fileCache *fileIDCache
}

// Run starts the Telegram bot and blocks until ctx is cancelled.
func Run(ctx context.Context, cfg Config, eng *engine.Engine) error {
	r := &Runner{
		cfg:       cfg,
		eng:       eng,
		storage:   NewStorage(cfg.AllowedChatsPath(), cfg.EnvAllowedChatIDs),
		sem:       make(chan struct{}, cfg.MaxConcurrency),
		fileCache: newFileIDCache(24 * time.Hour),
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

	b.RegisterHandler(tgbot.HandlerTypeMessageText, "!allowgroup", tgbot.MatchTypePrefix, r.handleAllowGroup)
	b.RegisterHandler(tgbot.HandlerTypeMessageText, "!denygroup", tgbot.MatchTypePrefix, r.handleDenyGroup)
	b.RegisterHandler(tgbot.HandlerTypeMessageText, "!groups", tgbot.MatchTypePrefix, r.handleListGroups)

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

const helpMessageHTML = "<b>lele</b> — social media downloader &amp; LK patcher\n\n" +
	"<b>Media:</b>\n" +
	"• <code>! &lt;url&gt;</code> — download media from a link (up to 10 links per message)\n" +
	"• <code>!</code> or <code>!help</code> — show this help message\n\n" +
	"<b>LK Patcher</b> (reply to an <code>lk.img</code> or attach with caption):\n" +
	"• <code>!analyze</code> — analyze security policies\n" +
	"• <code>!partitions</code> — list partitions in LK image\n" +
	"• <code>!patch [category...]</code> — patch LK image\n" +
	"• <code>!sign [override|wrap]</code> — re-sign with cert bypass\n\n" +
	"<b>Admin commands:</b>\n" +
	"• <code>!allowgroup [chat_id]</code> — allow this group (or a specific chat ID)\n" +
	"• <code>!denygroup [chat_id]</code> — remove a group from the allowlist\n" +
	"• <code>!groups</code> — list allowed groups"

// parseBangCommand checks whether text starts with the "!" prefix.
// It returns (body, isHelp, ok), where ok is false if text does not start with "!".
func parseBangCommand(text string) (body string, isHelp bool, ok bool) {
	trimmed := strings.TrimSpace(text)
	if !strings.HasPrefix(trimmed, "!") {
		return "", false, false
	}
	body = strings.TrimSpace(trimmed[1:])
	if body == "" || strings.EqualFold(body, "help") || strings.HasPrefix(strings.ToLower(body), "help ") {
		return "", true, true
	}
	return body, false, true
}

func (r *Runner) handleMessage(ctx context.Context, b *tgbot.Bot, update *models.Update) {
	msg := update.Message
	if msg == nil || !r.isChatAuthorized(msg) {
		return
	}
	text := msg.Text
	if text == "" {
		text = msg.Caption
	}
	if text == "" {
		return
	}
	body, isHelp, ok := parseBangCommand(text)
	if !ok {
		return
	}
	if isHelp {
		_, _ = b.SendMessage(ctx, &tgbot.SendMessageParams{
			ChatID:          msg.Chat.ID,
			Text:            helpMessageHTML,
			ParseMode:       models.ParseModeHTML,
			ReplyParameters: &models.ReplyParameters{MessageID: msg.ID},
		})
		return
	}
	if lkCmd, ok := parseLKCommand(body); ok {
		go func() {
			r.sem <- struct{}{}
			defer func() { <-r.sem }()
			r.handleLKCommand(ctx, b, msg, lkCmd)
		}()
		return
	}
	urls := ExtractURLs(body, r.cfg.MaxLinksPerMessage)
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
	if cached, ok := r.fileCache.Get(rawURL); ok {
		if r.sendCached(ctx, b, msg, cached) {
			return
		}
		r.fileCache.Delete(rawURL)
	}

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

	// startProgress runs Telegram EditMessageText on a background ticker so
	// download/upload I/O loops never block on Telegram API round-trips.
	startProgress := func(phase string) (func(done, total int64), func()) {
		if statusMsg == nil {
			return func(int64, int64) {}, func() {}
		}
		started := time.Now()
		var curDone, curTotal atomic.Int64
		stop := make(chan struct{})
		doneCh := make(chan struct{})

		go func() {
			defer close(doneCh)
			ticker := time.NewTicker(1200 * time.Millisecond)
			defer ticker.Stop()
			var lastSentDone int64 = -1
			for {
				select {
				case <-stop:
					return
				case <-ctx.Done():
					return
				case <-ticker.C:
					d := curDone.Load()
					t := curTotal.Load()
					if d == lastSentDone || (d == 0 && t == 0) {
						continue
					}
					lastSentDone = d
					_, _ = b.EditMessageText(ctx, &tgbot.EditMessageTextParams{
						ChatID:    msg.Chat.ID,
						MessageID: statusMsg.ID,
						Text:      FormatProgressBar(phase, d, t, time.Since(started)),
						ParseMode: models.ParseModeHTML,
					})
				}
			}
		}()

		update := func(done, total int64) {
			curDone.Store(done)
			if total > 0 {
				curTotal.Store(total)
			}
		}
		var stopOnce sync.Once
		finish := func() {
			stopOnce.Do(func() {
				close(stop)
				<-doneCh
			})
		}
		return update, finish
	}

	onDownload, stopDownloadProg := startProgress("Downloading")
	dlErr := r.eng.Download(ctx, res, tmpDir, onDownload)
	stopDownloadProg()
	if dlErr != nil {
		slog.Warn("download failed", "url", rawURL, "err", dlErr)
		return
	}

	caption := FormatCaptionHTML(res)
	onUpload, stopUploadProg := startProgress("Uploading")
	defer stopUploadProg()

	if len(res.Items) == 1 {
		if ids := r.sendSingle(ctx, b, msg, res.Items[0], caption, onUpload); len(ids) > 0 {
			r.fileCache.Set(rawURL, caption, ids)
		}
		return
	}
	if ids := r.sendGroup(ctx, b, msg, res.Items, caption, onUpload); len(ids) > 0 {
		r.fileCache.Set(rawURL, caption, ids)
	}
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

func extractFileID(m *models.Message, fallbackKind media.MediaKind) (cachedFileID, bool) {
	if m == nil {
		return cachedFileID{}, false
	}
	if m.Video != nil && m.Video.FileID != "" {
		return cachedFileID{kind: media.KindVideo, fileID: m.Video.FileID}, true
	}
	if len(m.Photo) > 0 {
		best := m.Photo[len(m.Photo)-1]
		if best.FileID != "" {
			return cachedFileID{kind: media.KindImage, fileID: best.FileID}, true
		}
	}
	return cachedFileID{kind: fallbackKind}, false
}

func (r *Runner) sendCached(ctx context.Context, b *tgbot.Bot, msg *models.Message, cached cachedMedia) bool {
	replyParams := &models.ReplyParameters{MessageID: msg.ID}
	if len(cached.items) == 1 {
		item := cached.items[0]
		ref := &models.InputFileString{Data: item.fileID}
		var err error
		if item.kind == media.KindImage {
			_, err = b.SendPhoto(ctx, &tgbot.SendPhotoParams{
				ChatID:          msg.Chat.ID,
				Photo:           ref,
				Caption:         cached.caption,
				ParseMode:       models.ParseModeHTML,
				ReplyParameters: replyParams,
			})
		} else {
			_, err = b.SendVideo(ctx, &tgbot.SendVideoParams{
				ChatID:            msg.Chat.ID,
				Video:             ref,
				Caption:           cached.caption,
				ParseMode:         models.ParseModeHTML,
				SupportsStreaming: true,
				ReplyParameters:   replyParams,
			})
		}
		return err == nil
	}

	group := make([]models.InputMedia, 0, len(cached.items))
	for i, item := range cached.items {
		itemCaption := ""
		if i == 0 {
			itemCaption = cached.caption
		}
		if item.kind == media.KindImage {
			group = append(group, &models.InputMediaPhoto{
				Media:     item.fileID,
				Caption:   itemCaption,
				ParseMode: models.ParseModeHTML,
			})
		} else {
			group = append(group, &models.InputMediaVideo{
				Media:             item.fileID,
				Caption:           itemCaption,
				ParseMode:         models.ParseModeHTML,
				SupportsStreaming: true,
			})
		}
	}
	if len(group) == 0 {
		return false
	}
	_, err := b.SendMediaGroup(ctx, &tgbot.SendMediaGroupParams{
		ChatID:          msg.Chat.ID,
		Media:           group,
		ReplyParameters: replyParams,
	})
	return err == nil
}

func (r *Runner) sendSingle(ctx context.Context, b *tgbot.Bot, msg *models.Message, item media.MediaItem, caption string, onUpload func(done, total int64)) []cachedFileID {
	f, err := os.Open(item.LocalPath)
	if err != nil {
		return nil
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

	var sent *models.Message
	if item.Kind == media.KindImage {
		sent, err = b.SendPhoto(ctx, &tgbot.SendPhotoParams{
			ChatID:          msg.Chat.ID,
			Photo:           upload,
			Caption:         caption,
			ParseMode:       models.ParseModeHTML,
			ReplyParameters: replyParams,
		})
	} else {
		sent, err = b.SendVideo(ctx, &tgbot.SendVideoParams{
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
		return nil
	}
	if id, ok := extractFileID(sent, item.Kind); ok {
		return []cachedFileID{id}
	}
	return nil
}

func (r *Runner) sendGroup(ctx context.Context, b *tgbot.Bot, msg *models.Message, items []media.MediaItem, caption string, onUpload func(done, total int64)) []cachedFileID {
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
		return nil
	}
	sent, err := b.SendMediaGroup(ctx, &tgbot.SendMediaGroupParams{
		ChatID:          msg.Chat.ID,
		Media:           group,
		ReplyParameters: &models.ReplyParameters{MessageID: msg.ID},
	})
	if err != nil {
		slog.Warn("telegram sendMediaGroup failed", "err", err)
		return nil
	}
	ids := make([]cachedFileID, 0, len(sent))
	for i, m := range sent {
		kind := media.KindVideo
		if i < len(items) {
			kind = items[i].Kind
		}
		if id, ok := extractFileID(m, kind); ok {
			ids = append(ids, id)
		}
	}
	if len(ids) != len(group) {
		return nil
	}
	return ids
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
