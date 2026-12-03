package bot

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ardiandideyashidiq/lele/internal/media"
)

func TestStorageAllowDenyPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "allowed_chats.json")
	s := NewStorage(path, map[int64]struct{}{-1001: {}})

	if !s.IsAllowed(-1001) {
		t.Fatal("expected env chat ID to be allowed")
	}
	if s.IsAllowed(-1002) {
		t.Fatal("expected -1002 to be denied initially")
	}
	if err := s.Allow(-1002); err != nil {
		t.Fatalf("Allow failed: %v", err)
	}

	reloaded := NewStorage(path, nil)
	if !reloaded.IsAllowed(-1002) {
		t.Fatal("expected -1002 to persist across reload")
	}
	if err := reloaded.Deny(-1002); err != nil {
		t.Fatalf("Deny failed: %v", err)
	}
	if reloaded.IsAllowed(-1002) {
		t.Fatal("expected -1002 to be removed")
	}
}

func TestExtractURLs(t *testing.T) {
	text := "check https://x.com/u/status/1, and https://youtu.be/abc12345678! dup https://x.com/u/status/1"
	got := ExtractURLs(text, 10)
	if len(got) != 2 || got[0] != "https://x.com/u/status/1" || got[1] != "https://youtu.be/abc12345678" {
		t.Fatalf("unexpected URLs: %+v", got)
	}
}

func TestFormatCaptionHTMLAndProgress(t *testing.T) {
	res := &media.MediaResult{
		Platform:    media.PlatformYouTube,
		SourceURL:   "https://youtu.be/abc",
		Author:      "Creator <1>",
		Caption:     "Title",
		Description: strings.Repeat("Long description line.\n", 8),
		Stats:       media.MediaStats{Likes: 1500, Comments: 42, Views: 2_300_000},
	}
	out := FormatCaptionHTML(res)
	if !strings.Contains(out, "<b>Creator &lt;1&gt;</b>") {
		t.Fatalf("missing escaped author: %s", out)
	}
	if !strings.Contains(out, "<blockquote expandable>") {
		t.Fatalf("expected expandable blockquote: %s", out)
	}
	if !strings.Contains(out, "❤️ 1.5K") || !strings.Contains(out, "👁️ 2.3M") {
		t.Fatalf("missing formatted stats: %s", out)
	}
	if len(out) > maxTelegramCaption {
		t.Fatalf("caption too long: %d", len(out))
	}

	bar := FormatProgressBar("Downloading", 4*1024*1024, 8*1024*1024, 2*time.Second)
	if !strings.Contains(bar, "[██████░░░░░░] 50%") || !strings.Contains(bar, "2.0 MB/s") {
		t.Fatalf("unexpected progress bar: %s", bar)
	}
	upBar := FormatProgressBar("Uploading", 6*1024*1024, 8*1024*1024, 2*time.Second)
	if !strings.Contains(upBar, "⬆️ <b>Uploading</b>") || !strings.Contains(upBar, "3.0 MB/s") {
		t.Fatalf("unexpected upload progress bar: %s", upBar)
	}
}

func TestParseBangCommand(t *testing.T) {
	tests := []struct {
		in       string
		wantBody string
		wantHelp bool
		wantOK   bool
	}{
		{"https://x.com/u/status/1", "", false, false},
		{"hello world", "", false, false},
		{"/help", "", false, false},
		{"!", "", true, true},
		{"  !  ", "", true, true},
		{"!help", "", true, true},
		{"!HELP", "", true, true},
		{"! help", "", true, true},
		{"!https://x.com/u/status/1", "https://x.com/u/status/1", false, true},
		{"! https://x.com/u/status/1", "https://x.com/u/status/1", false, true},
	}
	for _, tc := range tests {
		body, isHelp, ok := parseBangCommand(tc.in)
		if body != tc.wantBody || isHelp != tc.wantHelp || ok != tc.wantOK {
			t.Errorf("parseBangCommand(%q) = (%q, %v, %v), want (%q, %v, %v)",
				tc.in, body, isHelp, ok, tc.wantBody, tc.wantHelp, tc.wantOK)
		}
	}
}

func TestParseLKCommandAndArgs(t *testing.T) {
	cmd, ok := parseLKCommand("analyze")
	if !ok || cmd.action != lkActionAnalyze {
		t.Fatalf("expected analyze, got %+v ok=%v", cmd, ok)
	}
	args, produces := buildLKArgs(cmd, "in.img", "out.img")
	if produces || strings.Join(args, " ") != "in.img --analyze-policies" {
		t.Fatalf("unexpected analyze args: %v produces=%v", args, produces)
	}

	cmd, ok = parseLKCommand("sign wrap")
	if !ok || cmd.action != lkActionSign || cmd.signMode != "wrap" {
		t.Fatalf("expected sign wrap, got %+v ok=%v", cmd, ok)
	}
	args, produces = buildLKArgs(cmd, "in.img", "out.img")
	if !produces || strings.Join(args, " ") != "in.img --cert-bypass wrap -o out.img" {
		t.Fatalf("unexpected sign args: %v produces=%v", args, produces)
	}

	cmd, ok = parseLKCommand("patch fastboot --evil;rm dm_verity")
	if !ok || cmd.action != lkActionPatch || len(cmd.categories) != 2 {
		t.Fatalf("expected 2 safe categories, got %+v ok=%v", cmd, ok)
	}
	args, produces = buildLKArgs(cmd, "in.img", "out.img")
	if !produces || strings.Join(args, " ") != "in.img -o out.img --category fastboot --category dm_verity" {
		t.Fatalf("unexpected patch args: %v produces=%v", args, produces)
	}

	if _, ok := parseLKCommand("https://x.com/u/status/1"); ok {
		t.Fatal("URL should not match lkpatcher command")
	}
}
