package resolvers

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"

	"github.com/ardiandideyashidiq/lele/internal/media"
	"github.com/ardiandideyashidiq/lele/internal/media/extractors"
	"github.com/ardiandideyashidiq/lele/internal/media/registry"
)

var (
	ghRepoRe = regexp.MustCompile(`(?i)^https?://(?:www\.)?github\.com/([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+?)(?:\.git)?(?:/(?:tree|blob|commits|releases|issues|pull|wiki)?.*)?$`)
	ghReserved = map[string]bool{
		"settings": true, "notifications": true, "explore": true, "marketplace": true,
		"sponsors": true, "topics": true, "login": true, "signup": true, "orgs": true,
		"users": true, "features": true, "pricing": true, "about": true, "search": true,
	}
)

// GitHubResolver resolves GitHub repository links into an OpenGraph preview card
// with neatly organized metadata (stars, forks, issues, language, license, latest commit, topics).
type GitHubResolver struct{}

func (GitHubResolver) Name() string            { return "github-api" }
func (GitHubResolver) Platform() media.Platform { return media.PlatformGitHub }
func (GitHubResolver) CanHandle(rawURL string) bool {
	m := ghRepoRe.FindStringSubmatch(rawURL)
	if len(m) < 3 {
		return false
	}
	return !ghReserved[strings.ToLower(m[1])]
}

func (GitHubResolver) Resolve(ctx context.Context, rctx *registry.ResolveContext, rawURL string) (*media.MediaResult, error) {
	m := ghRepoRe.FindStringSubmatch(rawURL)
	if len(m) < 3 {
		return nil, media.ErrUnsupportedURL
	}
	owner, repo := m[1], m[2]
	if ghReserved[strings.ToLower(owner)] {
		return nil, media.ErrUnsupportedURL
	}

	headers := map[string]string{
		"Accept":     "application/vnd.github+json",
		"User-Agent": "lele-bot/0.3",
	}
	if tok := strings.TrimSpace(os.Getenv("GITHUB_TOKEN")); tok != "" {
		headers["Authorization"] = "Bearer " + tok
	}

	repoURL := fmt.Sprintf("https://api.github.com/repos/%s/%s", owner, repo)
	resp, err := rctx.Client.Get(ctx, repoURL, headers)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == 403 || resp.StatusCode == 429 {
		return nil, media.ErrRateLimited
	}
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("github api HTTP %d", resp.StatusCode)
	}

	var info struct {
		FullName        string   `json:"full_name"`
		Description     string   `json:"description"`
		HTMLURL         string   `json:"html_url"`
		Homepage        string   `json:"homepage"`
		Language        string   `json:"language"`
		DefaultBranch   string   `json:"default_branch"`
		StargazersCount int64    `json:"stargazers_count"`
		ForksCount      int64    `json:"forks_count"`
		OpenIssuesCount int64    `json:"open_issues_count"`
		Topics          []string `json:"topics"`
		License         *struct {
			SPDXID string `json:"spdx_id"`
			Name   string `json:"name"`
		} `json:"license"`
	}
	if err := json.Unmarshal(resp.Body, &info); err != nil {
		return nil, err
	}
	if info.FullName == "" {
		info.FullName = owner + "/" + repo
	}

	// Fetch latest commit (best-effort; do not fail if unavailable).
	var latestCommitLine string
	commitsURL := fmt.Sprintf("https://api.github.com/repos/%s/%s/commits?per_page=1", owner, repo)
	if cResp, cErr := rctx.Client.Get(ctx, commitsURL, headers); cErr == nil && cResp.StatusCode == 200 {
		var commits []struct {
			SHA    string `json:"sha"`
			Commit struct {
				Message string `json:"message"`
				Author  struct {
					Name string `json:"name"`
					Date string `json:"date"`
				} `json:"author"`
			} `json:"commit"`
		}
		if json.Unmarshal(cResp.Body, &commits) == nil && len(commits) > 0 {
			c := commits[0]
			sha := c.SHA
			if len(sha) > 7 {
				sha = sha[:7]
			}
			msg := strings.TrimSpace(strings.SplitN(c.Commit.Message, "\n", 2)[0])
			if len(msg) > 80 {
				msg = msg[:80] + "…"
			}
			dateStr := c.Commit.Author.Date
			if len(dateStr) >= 10 {
				dateStr = dateStr[:10]
			}
			latestCommitLine = fmt.Sprintf("🔖 Latest: %s — %s (%s)", sha, msg, dateStr)
		}
	}

	var metaLines []string
	var techParts []string
	if info.Language != "" {
		techParts = append(techParts, "💻 "+info.Language)
	}
	if info.License != nil && info.License.SPDXID != "" && info.License.SPDXID != "NOASSERTION" {
		techParts = append(techParts, "⚖️ "+info.License.SPDXID)
	}
	if len(techParts) > 0 {
		metaLines = append(metaLines, strings.Join(techParts, " · "))
	}
	if latestCommitLine != "" {
		metaLines = append(metaLines, latestCommitLine)
	}
	if len(info.Topics) > 0 {
		limit := len(info.Topics)
		if limit > 6 {
			limit = 6
		}
		tags := make([]string, limit)
		for i := 0; i < limit; i++ {
			tags[i] = "#" + strings.ReplaceAll(info.Topics[i], "-", "_")
		}
		metaLines = append(metaLines, "🏷️ "+strings.Join(tags, " "))
	}
	if hp := strings.TrimSpace(info.Homepage); strings.HasPrefix(hp, "http") {
		metaLines = append(metaLines, "🔗 "+hp)
	}

	ogImage := fmt.Sprintf("https://opengraph.githubassets.com/1/%s/%s", owner, repo)
	canonical := info.HTMLURL
	if canonical == "" {
		canonical = rawURL
	}

	return &media.MediaResult{
		Platform:    media.PlatformGitHub,
		SourceURL:   canonical,
		Resolver:    "github-api",
		Title:       info.FullName,
		Author:      info.FullName,
		Caption:     extractors.CleanCaption(info.Description),
		Description: strings.Join(metaLines, "\n"),
		Stats: media.MediaStats{
			Likes:    info.StargazersCount,
			Shares:   info.ForksCount,
			Comments: info.OpenIssuesCount,
		},
		Items: []media.MediaItem{{
			Kind:     media.KindImage,
			URL:      ogImage,
			Filename: fmt.Sprintf("github_%s_%s.png", owner, repo),
		}},
	}, nil
}
