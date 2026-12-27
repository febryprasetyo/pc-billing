package youtube

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	ErrNoAPIKey      = errors.New("kunci API YouTube belum diisi di PC")
	ErrQuotaExceeded = errors.New("kuota pencarian YouTube hari ini sudah habis (maks 100/hari)")
	ErrEmptyQuery    = errors.New("kata kunci pencarian tidak boleh kosong")
)

const defaultBaseURL = "https://www.googleapis.com/youtube/v3"

// VideoResult represents a single YouTube search result for the phone UI.
type VideoResult struct {
	VideoID   string `json:"video_id"`
	Title     string `json:"title"`
	Channel   string `json:"channel"`
	Thumbnail string `json:"thumbnail"`
	Duration  string `json:"duration"`
}

// SearchClient queries YouTube Data API v3.
type SearchClient struct {
	httpClient *http.Client
	baseURL    string
}

// NewSearchClient creates a SearchClient with a sensible HTTP timeout.
func NewSearchClient() *SearchClient {
	return &SearchClient{
		httpClient: &http.Client{Timeout: 10 * time.Second},
		baseURL:    defaultBaseURL,
	}
}

// Search executes a safeSearch=strict query and enriches results with video durations.
func (c *SearchClient) Search(ctx context.Context, apiKey, query string) ([]VideoResult, error) {
	if strings.TrimSpace(apiKey) == "" {
		return nil, ErrNoAPIKey
	}
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, ErrEmptyQuery
	}

	params := url.Values{}
	params.Set("part", "snippet")
	params.Set("type", "video")
	params.Set("maxResults", "10")
	params.Set("safeSearch", "strict")
	params.Set("q", q)
	params.Set("key", apiKey)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/search?"+params.Encode(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("gagal menghubungi YouTube: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusForbidden {
		var errBody struct {
			Error struct {
				Errors []struct {
					Reason string `json:"reason"`
				} `json:"errors"`
			} `json:"error"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&errBody)
		for _, e := range errBody.Error.Errors {
			if e.Reason == "quotaExceeded" || e.Reason == "dailyLimitExceeded" {
				return nil, ErrQuotaExceeded
			}
		}
		return nil, fmt.Errorf("akses API YouTube ditolak (status 403)")
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("pencarian YouTube gagal (status %d)", resp.StatusCode)
	}

	var searchData struct {
		Items []struct {
			ID struct {
				VideoID string `json:"videoId"`
			} `json:"id"`
			Snippet struct {
				Title        string `json:"title"`
				ChannelTitle string `json:"channelTitle"`
				Thumbnails   struct {
					Medium struct {
						URL string `json:"url"`
					} `json:"medium"`
					Default struct {
						URL string `json:"url"`
					} `json:"default"`
				} `json:"thumbnails"`
			} `json:"snippet"`
		} `json:"items"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&searchData); err != nil {
		return nil, err
	}

	results := make([]VideoResult, 0, len(searchData.Items))
	ids := make([]string, 0, len(searchData.Items))
	for _, it := range searchData.Items {
		if !ValidateVideoID(it.ID.VideoID) {
			continue
		}
		thumb := it.Snippet.Thumbnails.Medium.URL
		if thumb == "" {
			thumb = it.Snippet.Thumbnails.Default.URL
		}
		results = append(results, VideoResult{
			VideoID:   it.ID.VideoID,
			Title:     html.UnescapeString(it.Snippet.Title),
			Channel:   html.UnescapeString(it.Snippet.ChannelTitle),
			Thumbnail: thumb,
		})
		ids = append(ids, it.ID.VideoID)
	}

	if len(ids) == 0 {
		return results, nil
	}

	durations, _ := c.fetchDurations(ctx, apiKey, ids)
	for i := range results {
		if d, ok := durations[results[i].VideoID]; ok {
			results[i].Duration = d
		}
	}
	return results, nil
}

func (c *SearchClient) fetchDurations(ctx context.Context, apiKey string, ids []string) (map[string]string, error) {
	params := url.Values{}
	params.Set("part", "contentDetails")
	params.Set("id", strings.Join(ids, ","))
	params.Set("key", apiKey)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/videos?"+params.Encode(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("videos.list status %d", resp.StatusCode)
	}

	var data struct {
		Items []struct {
			ID             string `json:"id"`
			ContentDetails struct {
				Duration string `json:"duration"`
			} `json:"contentDetails"`
		} `json:"items"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return nil, err
	}

	out := make(map[string]string, len(data.Items))
	for _, it := range data.Items {
		out[it.ID] = FormatISO8601Duration(it.ContentDetails.Duration)
	}
	return out, nil
}

var isoDurRe = regexp.MustCompile(`^PT(?:(\d+)H)?(?:(\d+)M)?(?:(\d+)S)?$`)

// FormatISO8601Duration converts YouTube durations like "PT3M20S" to "3:20".
func FormatISO8601Duration(iso string) string {
	m := isoDurRe.FindStringSubmatch(iso)
	if m == nil {
		return ""
	}
	h, _ := strconv.Atoi(m[1])
	min, _ := strconv.Atoi(m[2])
	sec, _ := strconv.Atoi(m[3])
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, min, sec)
	}
	return fmt.Sprintf("%d:%02d", min, sec)
}
