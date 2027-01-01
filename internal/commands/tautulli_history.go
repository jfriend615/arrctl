package commands

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jfriend615/arrctl/internal/api"
	"github.com/jfriend615/arrctl/internal/output"
	"github.com/spf13/cobra"
)

const (
	maxTVHistoryLimit = 100
	maxTVHistoryDays  = 3650
)

// These types are the complete output. Tautulli rows also carry user names, IP
// addresses, machine IDs and session details, which must not be passed through.
type recentEpisode struct {
	Series          string `json:"series"`
	Season          int64  `json:"season"`
	Episode         int64  `json:"episode"`
	Title           string `json:"title"`
	LastPlayedAt    string `json:"last_played_at"`
	PercentComplete int64  `json:"percent_complete"`
	Watched         bool   `json:"watched"`
	RatingKey       int64  `json:"rating_key,omitempty"`
	SeriesRatingKey int64  `json:"series_rating_key,omitempty"`
}

type topSeries struct {
	Series          string `json:"series"`
	Plays           int64  `json:"plays"`
	DurationSeconds int64  `json:"duration_seconds"`
	LastPlayedAt    string `json:"last_played_at"`
	SeriesRatingKey int64  `json:"series_rating_key,omitempty"`
}

type tvHistoryOptions struct {
	userID string
	days   int
	limit  int
}

func (o *tvHistoryOptions) validate() error {
	// An integer flag would read 012345 as octal and select a different user.
	id, err := strconv.ParseUint(o.userID, 10, 63)
	if err != nil || id == 0 {
		return errors.New("--user-id is required and must be a positive decimal Plex user ID")
	}
	o.userID = strconv.FormatUint(id, 10)
	if o.days < 1 || o.days > maxTVHistoryDays {
		return fmt.Errorf("--days must be between 1 and %d", maxTVHistoryDays)
	}
	if o.limit < 1 || o.limit > maxTVHistoryLimit {
		return fmt.Errorf("--limit must be between 1 and %d", maxTVHistoryLimit)
	}
	return nil
}

func tautulliRecentTVCmd() *cobra.Command {
	return tvHistoryCmd("recent-tv", "Show one user's recently played TV episodes", 30, 25, func(cmd *cobra.Command, c *api.Client, opts tvHistoryOptions) error {
		episodes, err := fetchRecentTV(cmd.Context(), c, opts, time.Now())
		if err != nil {
			return exitErr(2, err)
		}
		if len(episodes) == 0 {
			return noTVHistory(cmd)
		}
		rows := make([][]string, 0, len(episodes))
		for _, e := range episodes {
			rows = append(rows, output.ToStrings(e.LastPlayedAt, e.Series, fmt.Sprintf("S%02dE%02d", e.Season, e.Episode), e.Title, fmt.Sprintf("%d%%", e.PercentComplete)))
		}
		return render(episodes, []string{"Last Played", "Series", "Episode", "Title", "Progress"}, rows)
	})
}

func tautulliTopTVCmd() *cobra.Command {
	return tvHistoryCmd("top-tv", "Show one user's most played TV series", 365, 10, func(cmd *cobra.Command, c *api.Client, opts tvHistoryOptions) error {
		series, err := fetchTopTV(cmd.Context(), c, opts)
		if err != nil {
			return exitErr(2, err)
		}
		if len(series) == 0 {
			return noTVHistory(cmd)
		}
		rows := make([][]string, 0, len(series))
		for _, s := range series {
			rows = append(rows, output.ToStrings(s.Series, s.Plays, fmt.Sprintf("%.1f", float64(s.DurationSeconds)/3600), s.LastPlayedAt))
		}
		return render(series, []string{"Series", "Plays", "Hours", "Last Played"}, rows)
	})
}

func tvHistoryCmd(use, short string, days, limit int, run func(*cobra.Command, *api.Client, tvHistoryOptions) error) *cobra.Command {
	var opts tvHistoryOptions
	cmd := &cobra.Command{
		Use:   use,
		Short: short,
		Long:  short + ".\n\nRead-only. Requires Tautulli v2.12.0 or later.",
		Args: func(cmd *cobra.Command, args []string) error {
			if err := cobra.NoArgs(cmd, args); err != nil {
				return exitErr(2, err)
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := opts.validate(); err != nil {
				return exitErr(2, err)
			}
			c, _, err := serviceClient("tautulli")
			if err != nil {
				return exitErr(2, err)
			}
			if err := requireUserScopedStats(cmd.Context(), c); err != nil {
				return exitErr(2, err)
			}
			return run(cmd, c, opts)
		},
	}
	cmd.Flags().StringVar(&opts.userID, "user-id", "", "Numeric Plex user ID (required)")
	cmd.Flags().IntVar(&opts.days, "days", days, fmt.Sprintf("Only include plays from the last N days (max %d)", maxTVHistoryDays))
	cmd.Flags().IntVar(&opts.limit, "limit", limit, fmt.Sprintf("Maximum number of results (max %d)", maxTVHistoryLimit))
	cmd.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error {
		return exitErr(2, err)
	})
	return cmd
}

func noTVHistory(cmd *cobra.Command) error {
	if !quiet {
		fmt.Fprintln(cmd.ErrOrStderr(), "No TV history found")
	}
	return exitErr(1, nil)
}

// requireUserScopedStats rejects servers older than v2.12.0. They silently
// ignore get_home_stats' user_id and would return the whole household's plays.
func requireUserScopedStats(ctx context.Context, c *api.Client) error {
	var info struct {
		Version string `json:"tautulli_version"`
	}
	if err := tautulliData(ctx, c, "get_tautulli_info", nil, &info); err != nil {
		return err
	}
	var major, minor int
	if _, err := fmt.Sscanf(info.Version, "v%d.%d.", &major, &minor); err != nil {
		return fmt.Errorf("cannot confirm Tautulli supports per-user stats: unrecognized version %q", info.Version)
	}
	if major < 2 || (major == 2 && minor < 12) {
		return fmt.Errorf("Tautulli v2.12.0 or later is required for per-user stats (server is %s)", info.Version)
	}
	return nil
}

func fetchRecentTV(ctx context.Context, c *api.Client, opts tvHistoryOptions, now time.Time) ([]recentEpisode, error) {
	var history struct {
		Data []map[string]any `json:"data"`
	}
	err := tautulliData(ctx, c, "get_history", map[string]string{
		"user_id":          opts.userID,
		"media_type":       "episode",
		"after":            now.AddDate(0, 0, -opts.days).Format("2006-01-02"),
		"grouping":         "1",
		"include_activity": "0",
		"order_column":     "date",
		"order_dir":        "desc",
		"length":           strconv.Itoa(opts.limit),
	}, &history)
	if err != nil {
		return nil, err
	}
	if history.Data == nil {
		return nil, errors.New("Tautulli history response has no data array")
	}
	episodes := make([]recentEpisode, 0, len(history.Data))
	for _, r := range history.Data {
		if normalizeString(r["user_id"]) != opts.userID {
			return nil, errors.New("Tautulli returned history for a different user")
		}
		playedAt := toInt64(r["date"])
		if playedAt <= 0 {
			return nil, errors.New("Tautulli returned a history row without a valid date")
		}
		episodes = append(episodes, recentEpisode{
			Series:          firstNonEmpty(r["grandparent_title"], "Unknown"),
			Season:          toInt64(r["parent_media_index"]),
			Episode:         toInt64(r["media_index"]),
			Title:           firstNonEmpty(r["title"], "Unknown"),
			LastPlayedAt:    formatUnixTimeUTC(playedAt),
			PercentComplete: toInt64(r["percent_complete"]),
			Watched:         toFloat64(r["watched_status"]) >= 1,
			RatingKey:       toInt64(r["rating_key"]),
			SeriesRatingKey: toInt64(r["grandparent_rating_key"]),
		})
	}
	return episodes, nil
}

func fetchTopTV(ctx context.Context, c *api.Client, opts tvHistoryOptions) ([]topSeries, error) {
	// A request for one stat_id returns the single card rather than the dashboard array.
	var stats struct {
		StatID string           `json:"stat_id"`
		Rows   []map[string]any `json:"rows"`
	}
	err := tautulliData(ctx, c, "get_home_stats", map[string]string{
		"user_id":     opts.userID,
		"stat_id":     "top_tv",
		"stats_type":  "plays",
		"time_range":  strconv.Itoa(opts.days),
		"grouping":    "1",
		"stats_count": strconv.Itoa(opts.limit),
	}, &stats)
	if err != nil {
		return nil, err
	}
	if stats.StatID != "top_tv" {
		return nil, errors.New("Tautulli response did not contain only top_tv stats")
	}
	if stats.Rows == nil {
		return nil, errors.New("Tautulli top_tv response has no rows array")
	}
	series := make([]topSeries, 0, len(stats.Rows))
	for _, r := range stats.Rows {
		plays, playedAt := toInt64(r["total_plays"]), toInt64(r["last_play"])
		if plays <= 0 || playedAt <= 0 {
			return nil, errors.New("Tautulli returned a top_tv row without a valid play count or date")
		}
		series = append(series, topSeries{
			Series:          firstNonEmpty(r["title"], "Unknown"),
			Plays:           plays,
			DurationSeconds: toInt64(r["total_duration"]),
			LastPlayedAt:    formatUnixTimeUTC(playedAt),
			SeriesRatingKey: toInt64(r["grandparent_rating_key"]),
		})
	}
	return series, nil
}

func tautulliData[T any](ctx context.Context, c *api.Client, command string, params map[string]string, data *T) error {
	var resp struct {
		Response struct {
			Result  string `json:"result"`
			Message string `json:"message"`
			Data    *T     `json:"data"`
		} `json:"response"`
	}
	resp.Response.Data = data
	if err := c.Tautulli(ctx, command, params, &resp); err != nil {
		return err
	}
	if resp.Response.Result != "success" {
		return fmt.Errorf("tautulli api error: %s", firstNonEmpty(resp.Response.Message, "unknown error"))
	}
	return nil
}

func formatUnixTimeUTC(timestamp int64) string {
	return time.Unix(timestamp, 0).UTC().Format(time.RFC3339)
}
